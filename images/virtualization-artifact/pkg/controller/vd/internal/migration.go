/*
Copyright 2025 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

     http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package internal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/component-base/featuregate"
	"k8s.io/utils/ptr"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/common/object"
	pvcspec "github.com/deckhouse/virtualization-controller/pkg/common/pvc"
	commonvd "github.com/deckhouse/virtualization-controller/pkg/common/vd"
	"github.com/deckhouse/virtualization-controller/pkg/common/vdmigration"
	commonvmop "github.com/deckhouse/virtualization-controller/pkg/common/vmop"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/kvbuilder"
	"github.com/deckhouse/virtualization-controller/pkg/controller/reconciler"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service/volumemode"
	vdsupplements "github.com/deckhouse/virtualization-controller/pkg/controller/vd/internal/supplements"
	"github.com/deckhouse/virtualization-controller/pkg/eventrecord"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vdcondition"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmopcondition"
)

const (
	migrationHandlerName = "MigrationHandler"

	// finalizeMigrationRequeueAfter is a delay before rechecking whether the PersistentVolumeClaim
	// to be deleted is released: neither the virt-launcher Pod deletion nor the volume detach
	// triggers the VirtualDisk reconciliation.
	finalizeMigrationRequeueAfter = 5 * time.Second
	quotaOverrideRequeueAfter     = 30 * time.Second

	targetPVCRole = "target"
	sourcePVCRole = "source"
)

// errWouldDeleteLastPersistentVolumeClaim means the other claim of the migration pair is already
// gone: deleting this one would destroy the only copy of the disk data.
var errWouldDeleteLastPersistentVolumeClaim = errors.New("the other PersistentVolumeClaim of the migration pair is already deleted")

type storageClassValidator interface {
	IsStorageClassAllowed(scName string) bool
	IsStorageClassDeprecated(sc *storagev1.StorageClass) bool
}

type MigrationHandler struct {
	client client.Client
	// apiReader reads the migration claims uncached: the code decides whether to delete one claim
	// by whether the other still exists, and a cache lagging behind a deletion costs the last copy.
	apiReader   client.Reader
	recorder    eventrecord.EventRecorderLogger
	scValidator storageClassValidator
	modeGetter  volumemode.VolumeAndAccessModesGetter
	gate        featuregate.FeatureGate
}

func NewMigrationHandler(client client.Client, apiReader client.Reader, recorder eventrecord.EventRecorderLogger, storageClassValidator storageClassValidator, modeGetter volumemode.VolumeAndAccessModesGetter, gate featuregate.FeatureGate) *MigrationHandler {
	return &MigrationHandler{
		client:      client,
		apiReader:   apiReader,
		recorder:    recorder,
		scValidator: storageClassValidator,
		modeGetter:  modeGetter,
		gate:        gate,
	}
}

func (h MigrationHandler) Handle(ctx context.Context, vd *v1alpha2.VirtualDisk) (reconcile.Result, error) {
	if vd == nil || !vd.GetDeletionTimestamp().IsZero() {
		return reconcile.Result{}, nil
	}

	log, ctx := logger.GetHandlerContext(ctx, migrationHandlerName)

	if !commonvd.VolumeMigrationEnabled(h.gate, vd) {
		return h.removeQuotaOverrideLabel(ctx, vd)
	}

	expectedAction, err := h.getAction(ctx, vd, log)
	if err != nil {
		return reconcile.Result{}, err
	}

	log = log.With(slog.String("action", expectedAction.String()))
	ctx = logger.ToContext(ctx, log)

	if expectedAction == none {
		log.Debug("Migration action")
	} else {
		log.Info("Migration action")
	}

	result, err := h.handleAction(ctx, vd, expectedAction)
	if err != nil {
		return reconcile.Result{}, err
	}

	quotaResult, err := h.removeQuotaOverrideLabel(ctx, vd)
	if err != nil {
		return reconcile.Result{}, err
	}

	return reconciler.MergeResults(result, quotaResult), nil
}

func (h MigrationHandler) handleAction(ctx context.Context, vd *v1alpha2.VirtualDisk, expectedAction action) (reconcile.Result, error) {
	switch expectedAction {
	case none:
		h.handleNone(ctx, vd)
		return reconcile.Result{}, nil
	case migratePrepareTarget:
		return reconcile.Result{}, h.handleMigratePrepareTarget(ctx, vd)
	case migrateSync:
		return reconcile.Result{}, h.handleMigrateSync(ctx, vd)
	case revert:
		return h.handleRevert(ctx, vd)
	case complete:
		return h.handleComplete(ctx, vd)
	case delayNewRound:
		return reconcile.Result{RequeueAfter: 5 * time.Second}, nil
	}

	return reconcile.Result{}, nil
}

type action int

func (a action) String() string {
	switch a {
	case none:
		return "none"
	case migratePrepareTarget:
		return "migratePrepareTarget"
	case migrateSync:
		return "migrateSync"
	case revert:
		return "revert"
	case complete:
		return "complete"
	case delayNewRound:
		return "delayNewRound"
	default:
		return "unknown"
	}
}

const (
	none action = iota + 1
	migratePrepareTarget
	migrateSync
	revert
	complete
	delayNewRound
)

func (h MigrationHandler) getAction(ctx context.Context, vd *v1alpha2.VirtualDisk, log *slog.Logger) (action, error) {
	// Before any revert below: they judge by the VirtualMachine state, which a restart loses.
	if commonvd.IsMigrating(vd) {
		completed, err := h.isVolumeMigrationCompleted(ctx, vd)
		if err != nil {
			return none, err
		}

		if completed {
			log.Info("The volume migration has been completed. Will be completed.")
			return complete, nil
		}
	}

	// We should check ready disk only before start migration.
	inUse, _ := conditions.GetCondition(vdcondition.InUseType, vd.Status.Conditions)
	if inUse.Reason != vdcondition.AttachedToVirtualMachine.String() && conditions.IsLastUpdated(inUse, vd) {
		if commonvd.IsMigrating(vd) {
			log.Info("VirtualDisk is not attached to any VirtualMachine anymore, but is migrating. Will be reverted.")
			return revert, nil
		}

		return none, nil
	}

	currentlyMountedVM := commonvd.GetCurrentlyMountedVMName(vd)
	if currentlyMountedVM == "" {
		if commonvd.IsMigrating(vd) {
			log.Info("VirtualDisk is not attached to any VirtualMachine anymore, but is migrating. Will be reverted.")
			return revert, nil
		}

		log.Info("VirtualDisk is not attached to any VirtualMachine. Skip...")

		return none, nil
	}

	vm := &v1alpha2.VirtualMachine{}

	err := h.client.Get(ctx, types.NamespacedName{Name: currentlyMountedVM, Namespace: vd.Namespace}, vm)
	if err != nil {
		if k8serrors.IsNotFound(err) {
			if commonvd.IsMigrating(vd) {
				log.Info("VirtualMachine is not found, but the VirtualDisk is migrating. Will be reverted.")
				return revert, nil
			}

			// The VM is deleted while the disk status still names it; the VM watcher requeues the disk on the deletion.
			return none, nil
		}

		return none, err
	}

	if commonvd.IsMigrating(vd) {
		return h.getActionIfMigrationInProgress(ctx, vd, vm, log)
	}

	vmMigrating, _ := conditions.GetCondition(vmcondition.TypeMigrating, vm.Status.Conditions)
	migratingPending := vmMigrating.Reason == vmcondition.ReasonMigratingPending.String()

	if migratingPending {
		ready, _ := conditions.GetCondition(vdcondition.ReadyType, vd.Status.Conditions)
		if ready.Status != metav1.ConditionTrue && conditions.IsLastUpdated(ready, vd) {
			log.Info("VirtualDisk is not ready. Cannot be migrated now. Skip...")
			return none, nil
		}

		vmop, err := h.getInProgressMigratingVMOP(ctx, vm)
		if err != nil {
			return none, err
		}

		// Check StorageClass before local disks
		if commonvd.StorageClassChanged(vd) {
			unfinalized, err := h.isPreviousMigrationUnfinalized(ctx, vd, vm, vmop, log)
			if err != nil {
				return none, err
			}

			if unfinalized {
				return delayNewRound, nil
			}

			log.Info("StorageClass Changed. VirtualDisk should be migrated.")

			return migratePrepareTarget, nil
		}

		vmMigratable, _ := conditions.GetCondition(vmcondition.TypeMigratable, vm.Status.Conditions)
		disksShouldBeMigrating := vmMigratable.Reason == vmcondition.ReasonDisksShouldBeMigrating.String()

		if disksShouldBeMigrating {
			// Prepare disk targets only while the operation is still waiting for the
			// disks to be ready to migrate. Once the compute migration has started or
			// finished, a new prepare would race with the operation finalization: it
			// overwrites the disk migration timestamp, breaks isMigrationStarted on
			// the next reconcile and gets reverted.
			if !isWaitingForDisks(vmop) {
				log.Info("Operation is not waiting for disks to migrate, skip starting a new volume migration.")
				return none, nil
			}

			unfinalized, err := h.isPreviousMigrationUnfinalized(ctx, vd, vm, vmop, log)
			if err != nil {
				return none, err
			}

			if unfinalized {
				return delayNewRound, nil
			}

			return h.getActionIfDisksShouldBeMigrating(ctx, vd, log)
		}
	}

	return none, nil
}

func (h MigrationHandler) getActionIfMigrationInProgress(ctx context.Context, vd *v1alpha2.VirtualDisk, vm *v1alpha2.VirtualMachine, log *slog.Logger) (action, error) {
	// The compute migration of this round has started: its result alone decides the
	// disk's fate. Judging by anything else (the Running condition, the Migrating
	// condition, the VMOP list) while the result is not final yet reverts a migration
	// that is still alive.
	if isMigrationStarted(vm, vd) {
		switch vm.Status.MigrationState.Result {
		case v1alpha2.MigrationResultFailed:
			return revert, nil
		case v1alpha2.MigrationResultSucceeded:
			return complete, nil
		default:
			return migrateSync, nil
		}
	}

	// If VirtualMachine is not running, we can't migrate it. Should be reverted.
	//
	// The phase is the fallback for the Running condition: while the VirtualMachine is
	// migrating, the condition mirrors the internal instance readiness and flaps for a
	// moment at the switchover. For a VirtualMachine with USB devices the hotplug
	// attachment pod is recreated on the migration target (the USB resource claim is
	// reallocated there), so a fresh pod in ContainerCreating together with a volume
	// event on its disk turns Running to False for about a second. The phase does not
	// flap, so a running or migrating VirtualMachine keeps the migration alive; without
	// that fallback the revert deletes the target PersistentVolumeClaim the guest has
	// just switched to.
	running, _ := conditions.GetCondition(vmcondition.TypeRunning, vm.Status.Conditions)
	if running.Status != metav1.ConditionTrue && !isRunningOrMigratingPhase(vm) {
		log.Info("VirtualMachine is not running. Will be reverted.", slog.String("vm.name", vm.Name), slog.String("vm.namespace", vm.Namespace), slog.String("vm.phase", string(vm.Status.Phase)))
		return revert, nil
	}

	// The checks below fall back to revert when no sign of an active migration is
	// found. That is only safe while the guest still runs on the source volume. The
	// KVVMI is the primary source of the migration result: vm.Status.MigrationState
	// and the VMOP statuses propagate asynchronously, so right after a successful
	// switchover there is a window where the VM's Migrating condition is already
	// gone and no VMOP is in progress, yet the guest already runs on the target
	// PVC. Reverting in that window deletes the PVC the guest just switched to and
	// leaves KubeVirt with a volume-change state no one will ever finalize.
	switched, err := h.isGuestSwitchedToTargetPVC(ctx, vd, vm)
	if err != nil {
		return none, err
	}

	if switched {
		log.Info("The guest already runs on the target PersistentVolumeClaim. Will be completed.", slog.String("vm.name", vm.Name), slog.String("vm.namespace", vm.Namespace))
		return complete, nil
	}

	// If migration is in progress. VirtualMachine must have the migrating condition.
	_, migratingFound := conditions.GetCondition(vmcondition.TypeMigrating, vm.Status.Conditions)
	if !migratingFound {
		log.Info("VirtualMachine is not migrating. Will be reverted.", slog.String("vm.name", vm.Name), slog.String("vm.namespace", vm.Namespace))
		return revert, nil
	}

	// If not found InProgress migrating vmop, that means some wrong migration happened. Revert.
	vmop, err := h.getInProgressMigratingVMOP(ctx, vm)
	if err != nil {
		return none, err
	}

	if vmop == nil {
		log.Info("VirtualMachine is not migrating. Will be reverted.", slog.String("vm.name", vm.Name), slog.String("vm.namespace", vm.Namespace))
		return revert, nil
	}

	return migrateSync, nil
}

// isGuestSwitchedToTargetPVC reports whether the current round's compute migration has
// already succeeded and the guest runs on the round's target PVC, judged by the KVVMI
// directly (its status is written by virt-handler first and is the source the VM and
// VMOP statuses are copied from). During the migration KubeVirt keeps the VMI volume
// pointed at the target from the very start, so the claim check alone is not enough:
// the migration state must be completed, not failed, and belong to this round.
func (h MigrationHandler) isGuestSwitchedToTargetPVC(ctx context.Context, vd *v1alpha2.VirtualDisk, vm *v1alpha2.VirtualMachine) (bool, error) {
	targetPVC := vd.Status.MigrationState.TargetPVC
	if targetPVC == "" {
		return false, nil
	}

	kvvmi, err := object.FetchObject(ctx, types.NamespacedName{Name: vm.Name, Namespace: vm.Namespace}, h.client, &virtv1.VirtualMachineInstance{})
	if err != nil || kvvmi == nil {
		return false, err
	}

	migState := kvvmi.Status.MigrationState
	if migState == nil || !migState.Completed || migState.Failed {
		return false, nil
	}

	if migState.EndTimestamp == nil || !migState.EndTimestamp.After(vd.Status.MigrationState.StartTimestamp.Time) {
		return false, nil
	}

	volumeName := kvbuilder.GenerateVDDiskName(vd.Name)
	for _, v := range kvvmi.Spec.Volumes {
		if v.Name != volumeName {
			continue
		}

		return v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == targetPVC, nil
	}

	return false, nil
}

// isKVVMIHasUnfinalizedVolumeMigration reports whether the KVVMI still carries a
// previous round's volume-change state (the VolumesChange condition or recorded
// migratedVolumes). Starting a new round on top of it overwrites
// vd.Status.MigrationState while KubeVirt still refers to the old PVC set: the old
// round can then be neither completed nor canceled, and every following VMOP wedges
// on "a volume migration is already in progress with different targets".
func (h MigrationHandler) isKVVMIHasUnfinalizedVolumeMigration(ctx context.Context, vd *v1alpha2.VirtualDisk, vm *v1alpha2.VirtualMachine) (bool, error) {
	kvvmi, err := object.FetchObject(ctx, types.NamespacedName{Name: vm.Name, Namespace: vd.Namespace}, h.client, &virtv1.VirtualMachineInstance{})
	if err != nil || kvvmi == nil {
		return false, err
	}

	if len(kvvmi.Status.MigratedVolumes) > 0 {
		return true, nil
	}

	volumesChange, _ := conditions.GetKVVMICondition(virtv1.VirtualMachineInstanceVolumesChange, kvvmi.Status.Conditions)

	return volumesChange.Status == corev1.ConditionTrue, nil
}

// Volume migrations must not overlap (see vdmigration.InSameMigration).
func (h MigrationHandler) isPreviousMigrationUnfinalized(ctx context.Context, vd *v1alpha2.VirtualDisk, vm *v1alpha2.VirtualMachine, vmop *v1alpha2.VirtualMachineOperation, log *slog.Logger) (bool, error) {
	unfinalized, err := h.isKVVMIHasUnfinalizedVolumeMigration(ctx, vd, vm)
	if err != nil {
		return false, err
	}

	if unfinalized {
		log.Info("The KVVMI still carries the previous volume migration state, delay the new one.")
		return true, nil
	}

	disks, err := h.getOtherVirtualMachineDisks(ctx, h.apiReader, vd, vm)
	if err != nil {
		return false, err
	}

	for i := range disks {
		other := &disks[i]
		if !commonvd.IsMigrating(other) {
			continue
		}

		startedBefore := vmop != nil && other.Status.MigrationState.StartTimestamp.Before(&vmop.CreationTimestamp)
		if startedBefore || vdmigration.IsWaitingForSourceRelease(other) || vdmigration.IsWaitingForTargetRelease(other) {
			log.Info("Another VirtualDisk is still finalizing the previous volume migration, delay the new one.", slog.String("vd.name", other.Name))
			return true, nil
		}
	}

	return false, nil
}

func (h MigrationHandler) getActionIfDisksShouldBeMigrating(ctx context.Context, vd *v1alpha2.VirtualDisk, log *slog.Logger) (action, error) {
	pvc := &corev1.PersistentVolumeClaim{}

	err := h.client.Get(ctx, types.NamespacedName{Name: vd.Status.Target.PersistentVolumeClaim, Namespace: vd.Namespace}, pvc)
	if err != nil {
		return none, client.IgnoreNotFound(err)
	}

	if slices.Contains(pvc.Spec.AccessModes, corev1.ReadWriteMany) {
		log.Debug("PersistentVolumeClaim has ReadWriteMany access mode. Migrate VirtualDisk is no need. Skip...")
		return none, nil
	}

	log.Info("VirtualDisk should be migrated.")

	return migratePrepareTarget, nil
}

func (h MigrationHandler) handleNone(_ context.Context, vd *v1alpha2.VirtualDisk) {
	// sync migrating conditions with pending changes
	// now, only one case possible: when storage class not found and migration was canceled
	migrating, _ := conditions.GetCondition(vdcondition.MigratingType, vd.Status.Conditions)
	if migrating.Reason == vdcondition.StorageClassNotFoundReason.String() {
		if !commonvd.StorageClassChanged(vd) {
			conditions.RemoveCondition(vdcondition.MigratingType, &vd.Status.Conditions)
		}
	}
}

func (h MigrationHandler) handleMigratePrepareTarget(ctx context.Context, vd *v1alpha2.VirtualDisk) error {
	log := logger.FromContext(ctx).With(logger.SlogHandler("migration"))

	if commonvd.IsMigrating(vd) {
		log.Error("Migration already in progress, do nothing, please report a bug.")
		return nil
	}

	cb := conditions.NewConditionBuilder(vdcondition.MigratingType).Generation(vd.Generation)

	// check resizing condition
	resizing, _ := conditions.GetCondition(vdcondition.ResizingType, vd.Status.Conditions)
	if resizing.Status == metav1.ConditionTrue {
		log.Debug("Migration is not allowed while the disk is being resized. Skip...")
		cb.
			Status(metav1.ConditionFalse).
			Reason(vdcondition.ResizingInProgressReason).
			Message("Migration is not allowed while the disk is being resized.")
		conditions.SetCondition(cb, &vd.Status.Conditions)

		return nil
	}

	// check snapshotting condition
	snapshotting, _ := conditions.GetCondition(vdcondition.SnapshottingType, vd.Status.Conditions)
	if snapshotting.Status == metav1.ConditionTrue {
		log.Debug("Migration is not allowed while the disk is being snapshotted. Skip...")
		cb.
			Status(metav1.ConditionFalse).
			Reason(vdcondition.SnapshottingInProgressReason).
			Message("Migration is not allowed while the disk is being snapshotted.")
		conditions.SetCondition(cb, &vd.Status.Conditions)

		return nil
	}

	// Reset migration info
	targetPVCName := vd.Status.MigrationState.TargetPVC
	vd.Status.MigrationState = v1alpha2.VirtualDiskMigrationState{}

	var (
		targetStorageClass *storagev1.StorageClass
		err                error
	)

	storageClassName := ""
	if vd.Spec.PersistentVolumeClaim.StorageClass != nil {
		storageClassName = *vd.Spec.PersistentVolumeClaim.StorageClass
	}

	switch {
	case storageClassName != "":
		targetStorageClass, err = object.FetchObject(ctx, types.NamespacedName{Name: storageClassName}, h.client, &storagev1.StorageClass{})
		if err != nil {
			return err
		}

		if targetStorageClass != nil {
			if !h.scValidator.IsStorageClassAllowed(targetStorageClass.Name) {
				log.Debug("StorageClass is not allowed for use. Skip...", slog.String("storageClass", targetStorageClass.Name))
				vd.Status.MigrationState = v1alpha2.VirtualDiskMigrationState{
					Result:         v1alpha2.VirtualDiskMigrationResultFailed,
					Message:        fmt.Sprintf("StorageClass %s is not allowed for use.", targetStorageClass.Name),
					StartTimestamp: metav1.Now(),
					EndTimestamp:   metav1.Now(),
				}

				return nil
			}

			if h.scValidator.IsStorageClassDeprecated(targetStorageClass) {
				log.Debug("StorageClass is deprecated, please use a different one. Skip...", slog.String("storageClass", targetStorageClass.Name))
				vd.Status.MigrationState = v1alpha2.VirtualDiskMigrationState{
					Result:         v1alpha2.VirtualDiskMigrationResultFailed,
					Message:        fmt.Sprintf("StorageClass %s is deprecated, please use a different one.", targetStorageClass.Name),
					StartTimestamp: metav1.Now(),
					EndTimestamp:   metav1.Now(),
				}

				return nil
			}
		}
	default:
		targetStorageClass, err = object.FetchObject(ctx, types.NamespacedName{Name: vd.Status.StorageClassName}, h.client, &storagev1.StorageClass{})
		if err != nil {
			return err
		}
	}

	if targetStorageClass == nil {
		log.Info("StorageClass not found, waiting for creation. Skip...")
		cb.Status(metav1.ConditionFalse).
			Reason(vdcondition.StorageClassNotFoundReason).
			Message("StorageClass not found, waiting for creation.")
		conditions.SetCondition(cb, &vd.Status.Conditions)

		return nil
	}

	if targetStorageClass.GetDeletionTimestamp() != nil {
		log.Info("StorageClass is terminating and cannot be used. Skip...", slog.String("storageClass", targetStorageClass.Name))
		vd.Status.MigrationState = v1alpha2.VirtualDiskMigrationState{
			Result:         v1alpha2.VirtualDiskMigrationResultFailed,
			Message:        fmt.Sprintf("StorageClass %s is terminating and cannot be used.", targetStorageClass.Name),
			StartTimestamp: metav1.Now(),
			EndTimestamp:   metav1.Now(),
		}
	}

	actualPvc, err := object.FetchObject(ctx, types.NamespacedName{Name: vd.Status.Target.PersistentVolumeClaim, Namespace: vd.Namespace}, h.client, &corev1.PersistentVolumeClaim{})
	if err != nil {
		return err
	}

	if actualPvc == nil {
		log.Info("Actual PersistentVolumeClaim is not found. Skip...")

		vd.Status.MigrationState = v1alpha2.VirtualDiskMigrationState{
			Result:         v1alpha2.VirtualDiskMigrationResultFailed,
			Message:        "Actual PersistentVolumeClaim is not found.",
			StartTimestamp: metav1.Now(),
			EndTimestamp:   metav1.Now(),
		}

		return nil
	}

	size := actualPvc.Status.Capacity[corev1.ResourceStorage]
	if size.IsZero() {
		log.Error("Failed to found capacity. Zero value. Skip...", slog.String("capacity", size.String()))

		vd.Status.MigrationState = v1alpha2.VirtualDiskMigrationState{
			Result:         v1alpha2.VirtualDiskMigrationResultFailed,
			Message:        fmt.Sprintf("Failed to parse capacity %q: zero value", vd.Status.Capacity),
			StartTimestamp: metav1.Now(),
			EndTimestamp:   metav1.Now(),
		}

		return nil
	}

	volumeMode, accessMode, err := h.modeGetter.GetVolumeAndAccessModes(ctx, targetStorageClass)
	if err != nil {
		return fmt.Errorf("get volume and access modes: %w", err)
	}

	provisionedCapacity, err := h.getProvisionedCapacity(ctx, vd)
	if err != nil {
		return fmt.Errorf("get provisioned capacity: %w", err)
	}

	size = calculateTargetSize(ctx, size, provisionedCapacity)

	log.Info("Start creating target PersistentVolumeClaim", slog.String("storageClass", targetStorageClass.Name), slog.String("capacity", size.String()))

	pvc, err := h.createTargetPersistentVolumeClaim(ctx, vd, targetStorageClass, size, targetPVCName, vd.Status.Target.PersistentVolumeClaim, volumeMode, accessMode)
	if err != nil {
		return err
	}

	if pvc == nil {
		log.Debug("Target PersistentVolumeClaim is not ready for migration preparation; skip")
		return nil
	}

	log.Info(
		"The target PersistentVolumeClaim has been created or already exists",
		slog.String("state.source.pvc", vd.Status.Target.PersistentVolumeClaim),
		slog.String("state.target.pvc", pvc.Name),
	)

	if vd.Status.Target.PersistentVolumeClaim == pvc.Name {
		log.Debug("Target PersistentVolumeClaim name matches source PersistentVolumeClaim after selection; skip",
			slog.String("pvc", pvc.Name),
		)

		return nil
	}

	vd.Status.MigrationState = v1alpha2.VirtualDiskMigrationState{
		SourcePVC:      vd.Status.Target.PersistentVolumeClaim,
		TargetPVC:      pvc.Name,
		StartTimestamp: metav1.Now(),
	}

	h.recorder.Eventf(vd, corev1.EventTypeNormal, v1alpha2.ReasonVolumeMigrationStarted,
		"Migration from the PersistentVolumeClaim %q to the PersistentVolumeClaim %q has started.",
		vd.Status.MigrationState.SourcePVC, vd.Status.MigrationState.TargetPVC)

	cb.Status(metav1.ConditionFalse).
		Reason(vdcondition.MigratingWaitForTargetReadyReason).
		Message("Migration started.")
	conditions.SetCondition(cb, &vd.Status.Conditions)

	return h.handleMigrateSync(ctx, vd)
}

func (h MigrationHandler) getProvisionedCapacity(ctx context.Context, vd *v1alpha2.VirtualDisk) (resource.Quantity, error) {
	currentlyMountedVM := commonvd.GetCurrentlyMountedVMName(vd)
	if currentlyMountedVM == "" {
		return resource.Quantity{}, fmt.Errorf("no currently mounted VM")
	}

	kvvmi := &virtv1.VirtualMachineInstance{}

	err := h.client.Get(ctx, types.NamespacedName{Name: currentlyMountedVM, Namespace: vd.Namespace}, kvvmi)
	if err != nil {
		return resource.Quantity{}, fmt.Errorf("get KVVMI: %w", err)
	}

	volumeName := kvbuilder.GenerateVDDiskName(vd.Name)
	for _, volumeStatus := range kvvmi.Status.VolumeStatus {
		if volumeStatus.Name == volumeName {
			return *resource.NewQuantity(volumeStatus.Size, resource.BinarySI), nil
		}
	}

	return resource.Quantity{}, nil
}

func calculateTargetSize(ctx context.Context, size, realSize resource.Quantity) resource.Quantity {
	if realSize.IsZero() {
		logger.FromContext(ctx).Error("Failed to detect RealSize disk on KVVMI. Please report a bug.")
		return size
	}
	// Use PVC requested size when the actual image size appears smaller.
	// This handles filesystem overhead cases
	// where the physical storage usage is less than the allocated PVC capacity.
	if size.Cmp(realSize) == 1 {
		return size
	}

	return realSize
}

func (h MigrationHandler) handleMigrateSync(ctx context.Context, vd *v1alpha2.VirtualDisk) error {
	pvc, err := h.getTargetPersistentVolumeClaim(ctx, vd)
	if err != nil {
		return err
	}

	cb := conditions.NewConditionBuilder(vdcondition.MigratingType).
		Generation(vd.Generation).
		Status(metav1.ConditionFalse).
		Reason(vdcondition.MigratingWaitForTargetReadyReason)

	if pvc == nil {
		cb.Message("The target PersistentVolumeClaim is not found.")
		conditions.SetCondition(cb, &vd.Status.Conditions)

		return nil
	}

	if pvc.Status.Phase == corev1.ClaimBound {
		cb.Status(metav1.ConditionTrue).Reason(vdcondition.MigratingInProgressReason).Message("The target PersistentVolumeClaim is Bound.")
		conditions.SetCondition(cb, &vd.Status.Conditions)

		return nil
	}

	if pvc.Status.Phase == corev1.ClaimPending {
		var storageClassName string
		if sc := pvc.Spec.StorageClassName; sc != nil && *sc != "" {
			storageClassName = *sc
		}

		if storageClassName == "" {
			cb.Message("The target PersistentVolumeClaim is pending.")
			conditions.SetCondition(cb, &vd.Status.Conditions)

			return nil
		}

		sc := &storagev1.StorageClass{}

		err = h.client.Get(ctx, types.NamespacedName{Name: storageClassName}, sc)
		if err != nil {
			if k8serrors.IsNotFound(err) {
				cb.Message("The target PersistentVolumeClaim is pending; the StorageClass is not found.")
				conditions.SetCondition(cb, &vd.Status.Conditions)

				return nil
			}

			return err
		}

		isWaitForFistConsumer := sc.VolumeBindingMode == nil || *sc.VolumeBindingMode == storagev1.VolumeBindingWaitForFirstConsumer
		if isWaitForFistConsumer {
			cb.Status(metav1.ConditionTrue).Reason(vdcondition.MigratingInProgressReason).Message("The target PersistentVolumeClaim is waiting for the first consumer.")
			conditions.SetCondition(cb, &vd.Status.Conditions)

			return nil
		}
	}

	cb.Message("Waiting for the target PersistentVolumeClaim to be provisioned.")
	conditions.SetCondition(cb, &vd.Status.Conditions)

	return nil
}

func (h MigrationHandler) handleRevert(ctx context.Context, vd *v1alpha2.VirtualDisk) (reconcile.Result, error) {
	log := logger.FromContext(ctx)
	log.Info("Start reverting...")

	if vd.Status.MigrationState.TargetPVC == vd.Status.Target.PersistentVolumeClaim {
		return reconcile.Result{}, errors.New("cannot revert: the target PersistentVolumeClaim name matched the source PersistentVolumeClaim name, please report a bug")
	}

	// The source claim is gone: handleComplete deleted it and was interrupted before it wrote the
	// result. deleteTargetPersistentVolumeClaim refuses to delete the last claim anyway, but
	// finalizing there reports the migration as failed and leaves both a stale
	// status.storageClassName and the quota label on the target. The migration has effectively
	// happened, so complete it instead.
	sourcePVC, err := h.getSourcePersistentVolumeClaim(ctx, vd)
	if err != nil {
		return reconcile.Result{}, err
	}

	if sourcePVC == nil || !sourcePVC.GetDeletionTimestamp().IsZero() {
		log.Error("The source PersistentVolumeClaim is already deleted, cannot revert. Complete the migration on the target PersistentVolumeClaim instead.",
			slog.String("pvc.name", vd.Status.MigrationState.SourcePVC),
			slog.String("pvc.namespace", vd.Namespace),
		)
		h.recorder.Eventf(vd, corev1.EventTypeWarning, v1alpha2.ReasonVolumeMigrationLastVolumeKept,
			"Cannot revert the migration: the source PersistentVolumeClaim %q is already deleted. Completing the migration on the target PersistentVolumeClaim %q instead.",
			vd.Status.MigrationState.SourcePVC, vd.Status.MigrationState.TargetPVC)

		return h.handleComplete(ctx, vd)
	}

	canFinalize, reason, err := h.canFinalizeRevert(ctx, vd)
	if err != nil {
		return reconcile.Result{}, err
	}

	if !canFinalize {
		log.Info("Cannot revert the migration yet, waiting for the target PersistentVolumeClaim to be released", slog.String("reason", reason))

		msg := "Cannot revert the migration."
		if reason != "" {
			msg = msg + " " + reason
		}

		cb := conditions.NewConditionBuilder(vdcondition.MigratingType).
			Generation(vd.GetGeneration()).
			Status(metav1.ConditionTrue).
			Reason(vdcondition.MigratingWaitForTargetVolumeReleaseReason).
			Message(msg)
		conditions.SetCondition(cb, &vd.Status.Conditions)

		return reconcile.Result{RequeueAfter: finalizeMigrationRequeueAfter}, nil
	}

	err = h.deleteTargetPersistentVolumeClaim(ctx, vd)
	if err != nil {
		if errors.Is(err, errWouldDeleteLastPersistentVolumeClaim) {
			h.finalizeOnSurvivingPersistentVolumeClaim(ctx, vd, vd.Status.MigrationState.TargetPVC,
				"Migration failed: the source PersistentVolumeClaim is deleted, the target PersistentVolumeClaim is kept.")

			return reconcile.Result{}, nil
		}

		return reconcile.Result{}, err
	}

	log.Debug("Target PersistentVolumeClaim was deleted", slog.String("pvc.name", vd.Status.MigrationState.TargetPVC), slog.String("pvc.namespace", vd.Namespace))

	vd.Status.MigrationState.EndTimestamp = metav1.Now()
	vd.Status.MigrationState.Result = v1alpha2.VirtualDiskMigrationResultFailed
	vd.Status.MigrationState.Message = "Migration reverted."

	h.recorder.Eventf(vd, corev1.EventTypeWarning, v1alpha2.ReasonVolumeMigrationFailed,
		"Migration reverted, the VirtualDisk stays on the PersistentVolumeClaim %q.",
		vd.Status.Target.PersistentVolumeClaim)

	conditions.RemoveCondition(vdcondition.MigratingType, &vd.Status.Conditions)

	return reconcile.Result{}, nil
}

func (h MigrationHandler) handleComplete(ctx context.Context, vd *v1alpha2.VirtualDisk) (reconcile.Result, error) {
	log := logger.FromContext(ctx)
	log.Info("Start completing...")

	targetPVC, err := h.getTargetPersistentVolumeClaim(ctx, vd)
	if err != nil {
		return reconcile.Result{}, err
	}

	// If target PVC is not found, it means that the migration was not completed successfully.
	// revert old PVC and remove migration condition.
	if targetPVC == nil {
		log.Info("Target PersistentVolumeClaim is not found. Revert old PersistentVolumeClaim and remove migration condition.", slog.String("pvc.name", vd.Status.MigrationState.TargetPVC), slog.String("pvc.namespace", vd.Namespace))
		vd.Status.MigrationState.EndTimestamp = metav1.Now()
		vd.Status.MigrationState.Result = v1alpha2.VirtualDiskMigrationResultFailed
		vd.Status.MigrationState.Message = "Migration failed: target PVC is not found."

		h.recorder.Eventf(vd, corev1.EventTypeWarning, v1alpha2.ReasonVolumeMigrationFailed,
			"Migration failed: the target PersistentVolumeClaim %q is not found, the VirtualDisk stays on the PersistentVolumeClaim %q.",
			vd.Status.MigrationState.TargetPVC, vd.Status.MigrationState.SourcePVC)

		vdsupplements.SetPVCName(vd, vd.Status.MigrationState.SourcePVC)
		conditions.RemoveCondition(vdcondition.MigratingType, &vd.Status.Conditions)

		return reconcile.Result{}, nil
	}

	// If target PVC is not bound, it means that the migration was not completed successfully.
	// revert old PVC and remove migration condition.
	if targetPVC.Status.Phase != corev1.ClaimBound {
		log.Info("Target PersistentVolumeClaim is not bound. Revert old PersistentVolumeClaim and remove migration condition.", slog.String("pvc.name", vd.Status.MigrationState.TargetPVC), slog.String("pvc.namespace", vd.Namespace))

		err = h.deleteTargetPersistentVolumeClaim(ctx, vd)
		if err != nil {
			if errors.Is(err, errWouldDeleteLastPersistentVolumeClaim) {
				h.finalizeOnSurvivingPersistentVolumeClaim(ctx, vd, vd.Status.MigrationState.TargetPVC,
					"Migration failed: the target PersistentVolumeClaim is not bound, but the source PersistentVolumeClaim is already deleted, so the target PersistentVolumeClaim is kept.")

				return reconcile.Result{}, nil
			}

			return reconcile.Result{}, err
		}

		log.Debug("Target PersistentVolumeClaim was deleted", slog.String("pvc.name", vd.Status.MigrationState.TargetPVC), slog.String("pvc.namespace", vd.Namespace))

		vd.Status.MigrationState.EndTimestamp = metav1.Now()
		vd.Status.MigrationState.Result = v1alpha2.VirtualDiskMigrationResultFailed
		vd.Status.MigrationState.Message = "Migration failed: target PVC is not bound."

		h.recorder.Eventf(vd, corev1.EventTypeWarning, v1alpha2.ReasonVolumeMigrationFailed,
			"Migration failed: the target PersistentVolumeClaim %q is not bound, the VirtualDisk stays on the PersistentVolumeClaim %q.",
			vd.Status.MigrationState.TargetPVC, vd.Status.MigrationState.SourcePVC)

		vdsupplements.SetPVCName(vd, vd.Status.MigrationState.SourcePVC)
		conditions.RemoveCondition(vdcondition.MigratingType, &vd.Status.Conditions)

		return reconcile.Result{}, nil
	}

	canFinalize, reason, err := h.canFinalizeComplete(ctx, vd)
	if err != nil {
		return reconcile.Result{}, err
	}

	if !canFinalize {
		log.Info("Cannot complete the migration yet, waiting for the source PersistentVolumeClaim to be released", slog.String("reason", reason))

		msg := "Cannot complete the migration."
		if reason != "" {
			msg = msg + " " + reason
		}

		cb := conditions.NewConditionBuilder(vdcondition.MigratingType).
			Generation(vd.GetGeneration()).
			Status(metav1.ConditionTrue).
			Reason(vdcondition.MigratingWaitForSourceVolumeReleaseReason).
			Message(msg)
		conditions.SetCondition(cb, &vd.Status.Conditions)

		return reconcile.Result{RequeueAfter: finalizeMigrationRequeueAfter}, nil
	}

	waiting, err := h.waitForDisksInSameMigration(ctx, vd)
	if err != nil {
		return reconcile.Result{}, err
	}

	if waiting {
		return reconcile.Result{RequeueAfter: finalizeMigrationRequeueAfter}, nil
	}

	log.Info("Complete migration. Delete source PersistentVolumeClaim", slog.String("pvc.name", vd.Status.MigrationState.SourcePVC), slog.String("pvc.namespace", vd.Namespace))

	err = h.deleteSourcePersistentVolumeClaim(ctx, vd)
	if err != nil {
		if errors.Is(err, errWouldDeleteLastPersistentVolumeClaim) {
			h.finalizeOnSurvivingPersistentVolumeClaim(ctx, vd, vd.Status.MigrationState.SourcePVC,
				"Migration failed: the target PersistentVolumeClaim is deleted, the source PersistentVolumeClaim is kept.")

			return reconcile.Result{}, nil
		}

		return reconcile.Result{}, err
	}

	log.Debug("Source PersistentVolumeClaim was deleted", slog.String("pvc.name", vd.Status.MigrationState.SourcePVC), slog.String("pvc.namespace", vd.Namespace))

	if sc := vd.Spec.PersistentVolumeClaim.StorageClass; sc != nil && *sc != "" {
		vd.Status.StorageClassName = *sc
	}

	vd.Status.MigrationState.EndTimestamp = metav1.Now()
	vd.Status.MigrationState.Result = v1alpha2.VirtualDiskMigrationResultSucceeded
	vd.Status.MigrationState.Message = "Migration completed."

	h.recorder.Eventf(vd, corev1.EventTypeNormal, v1alpha2.ReasonVolumeMigrationCompleted,
		"Migration completed, the VirtualDisk now uses the PersistentVolumeClaim %q.",
		vd.Status.MigrationState.TargetPVC)

	vdsupplements.SetPVCName(vd, vd.Status.MigrationState.TargetPVC)

	conditions.RemoveCondition(vdcondition.MigratingType, &vd.Status.Conditions)

	return reconcile.Result{}, nil
}

func (h MigrationHandler) removeQuotaOverrideLabel(ctx context.Context, vd *v1alpha2.VirtualDisk) (reconcile.Result, error) {
	if commonvd.IsMigrating(vd) {
		return reconcile.Result{}, nil
	}

	if vd.Status.Target.PersistentVolumeClaim == "" {
		return reconcile.Result{}, nil
	}

	pvc, err := object.FetchObject(ctx, types.NamespacedName{Name: vd.Status.Target.PersistentVolumeClaim, Namespace: vd.Namespace}, h.client, &corev1.PersistentVolumeClaim{})
	if err != nil {
		return reconcile.Result{}, err
	}

	if pvc == nil {
		return reconcile.Result{}, nil
	}

	if _, found := pvc.Labels[annotations.QuotaExcludeLabel]; !found {
		return reconcile.Result{}, nil
	}

	err = object.RemoveLabel(ctx, h.client, pvc, annotations.QuotaExcludeLabel)
	switch {
	case err == nil, k8serrors.IsNotFound(err):
		return reconcile.Result{}, nil
	case k8serrors.IsForbidden(err):
		logger.FromContext(ctx).Warn("Cannot remove the quota override label from the PersistentVolumeClaim, will retry",
			logger.SlogErr(err),
			slog.String("pvc.name", pvc.Name),
			slog.String("pvc.namespace", pvc.Namespace),
		)

		return reconcile.Result{RequeueAfter: quotaOverrideRequeueAfter}, nil
	default:
		return reconcile.Result{}, fmt.Errorf("remove quota override label from the PersistentVolumeClaim %q: %w", pvc.Name, err)
	}
}

func (h MigrationHandler) getInProgressMigratingVMOP(ctx context.Context, vm *v1alpha2.VirtualMachine) (*v1alpha2.VirtualMachineOperation, error) {
	vmops := &v1alpha2.VirtualMachineOperationList{}

	err := h.client.List(ctx, vmops, client.InNamespace(vm.Namespace))
	if err != nil {
		return nil, err
	}

	var candidate *v1alpha2.VirtualMachineOperation

	for _, vmop := range vmops.Items {
		if vmop.Spec.VirtualMachine != vm.Name {
			continue
		}

		if !commonvmop.IsMigration(&vmop) {
			continue
		}

		if !commonvmop.IsInProgressOrPending(&vmop) {
			continue
		}

		if candidate == nil || isOlderVMOP(&vmop, candidate) {
			candidate = &vmop
		}
	}

	return candidate, nil
}

func isOlderVMOP(a, b *v1alpha2.VirtualMachineOperation) bool {
	return a.CreationTimestamp.Before(&b.CreationTimestamp)
}

// isRunningOrMigratingPhase reports whether the VirtualMachine is still alive from
// the migration point of view.
func isRunningOrMigratingPhase(vm *v1alpha2.VirtualMachine) bool {
	return vm.Status.Phase == v1alpha2.MachineRunning || vm.Status.Phase == v1alpha2.MachineMigrating
}

// migratingIsWaitingForDisks reports whether the in-progress migrating operation
// is in the phase where it waits for the disks to become ready to migrate. Only
// then a new disk target should be prepared; later phases mean the compute
// migration has already started or is being finalized.
func isWaitingForDisks(vmop *v1alpha2.VirtualMachineOperation) bool {
	if vmop == nil {
		return false
	}

	completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)

	return completed.Reason == vmopcondition.ReasonWaitingForVirtualMachineToBeReadyToMigrate.String()
}

func (h MigrationHandler) createTargetPersistentVolumeClaim(ctx context.Context, vd *v1alpha2.VirtualDisk, sc *storagev1.StorageClass, size resource.Quantity, targetPVCName, sourcePVCName string, volumeMode corev1.PersistentVolumeMode, accessMode corev1.PersistentVolumeAccessMode) (*corev1.PersistentVolumeClaim, error) {
	pvcs, err := listPersistentVolumeClaims(ctx, vd, h.client)
	if err != nil {
		return nil, err
	}

	// A previous migration's PVC may still be terminating when the next migration starts, remove it
	pvcs = slices.DeleteFunc(pvcs, func(pvc corev1.PersistentVolumeClaim) bool {
		return pvc.Name != sourcePVCName && pvc.DeletionTimestamp != nil
	})

	if targetPVCName == sourcePVCName && targetPVCName != "" {
		logger.FromContext(ctx).Debug("Target PersistentVolumeClaim name matches source PersistentVolumeClaim; ignoring stale target name",
			slog.String("targetPVC", targetPVCName),
			slog.String("sourcePVC", sourcePVCName),
		)
		targetPVCName = ""
	}

	switch len(pvcs) {
	case 1:
		if pvcs[0].Name != sourcePVCName {
			logger.FromContext(ctx).Debug("Source PersistentVolumeClaim was not found among owned PersistentVolumeClaims; skip migration preparation",
				slog.String("sourcePVC", sourcePVCName),
				slog.String("ownedPVC", pvcs[0].Name),
			)

			return nil, nil
		}

		if targetPVCName != "" {
			logger.FromContext(ctx).Debug("Target PersistentVolumeClaim was not found; ignoring stale target name",
				slog.String("targetPVC", targetPVCName),
			)
		}
	case 2:
		sourcePVCExists := false

		var targetPVC, fallbackTargetPVC *corev1.PersistentVolumeClaim

		for _, pvc := range pvcs {
			if pvc.Name == sourcePVCName {
				sourcePVCExists = true
				continue
			}

			fallbackTargetPVC = &pvc
			if targetPVCName == "" || pvc.Name == targetPVCName {
				targetPVC = &pvc
				break
			}
		}

		if !sourcePVCExists {
			logger.FromContext(ctx).Debug("Source PersistentVolumeClaim was not found among owned PersistentVolumeClaims; skip migration preparation",
				slog.String("sourcePVC", sourcePVCName),
			)

			return nil, nil
		}

		if targetPVC != nil {
			return targetPVC, nil
		}

		if fallbackTargetPVC != nil {
			logger.FromContext(ctx).Debug("Target PersistentVolumeClaim was not found; using the only non-source PersistentVolumeClaim",
				slog.String("targetPVC", targetPVCName),
				slog.String("fallbackPVC", fallbackTargetPVC.Name),
			)

			return fallbackTargetPVC, nil
		}
	default:
		logger.FromContext(ctx).Debug("Unexpected number of owned PersistentVolumeClaims; skip migration preparation",
			slog.Int("count", len(pvcs)),
		)

		return nil, nil
	}

	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: fmt.Sprintf("d8v-vd-%s-", vd.UID),
			Namespace:    vd.Namespace,
			OwnerReferences: []metav1.OwnerReference{
				service.MakeControllerOwnerReference(vd),
			},
			Labels: map[string]string{
				annotations.QuotaExcludeLabel: annotations.QuotaExcludeValue,
			},
		},
		Spec: ptr.Deref(
			pvcspec.CreateSpec(&sc.Name, size, accessMode, volumeMode),
			corev1.PersistentVolumeClaimSpec{},
		),
	}

	err = h.client.Create(ctx, pvc)

	return pvc, err
}

func (h MigrationHandler) getTargetPersistentVolumeClaim(ctx context.Context, vd *v1alpha2.VirtualDisk) (*corev1.PersistentVolumeClaim, error) {
	return object.FetchObject(ctx, types.NamespacedName{Name: vd.Status.MigrationState.TargetPVC, Namespace: vd.Namespace}, h.apiReader, &corev1.PersistentVolumeClaim{})
}

func (h MigrationHandler) getSourcePersistentVolumeClaim(ctx context.Context, vd *v1alpha2.VirtualDisk) (*corev1.PersistentVolumeClaim, error) {
	return object.FetchObject(ctx, types.NamespacedName{Name: vd.Status.MigrationState.SourcePVC, Namespace: vd.Namespace}, h.apiReader, &corev1.PersistentVolumeClaim{})
}

func (h MigrationHandler) deleteTargetPersistentVolumeClaim(ctx context.Context, vd *v1alpha2.VirtualDisk) error {
	targetPVC, err := h.getTargetPersistentVolumeClaim(ctx, vd)
	if targetPVC == nil || err != nil {
		return err
	}

	sourcePVC, err := h.getSourcePersistentVolumeClaim(ctx, vd)
	if err != nil {
		return err
	}

	if sourcePVC == nil || !sourcePVC.GetDeletionTimestamp().IsZero() {
		return errWouldDeleteLastPersistentVolumeClaim
	}

	return deletePersistentVolumeClaim(ctx, targetPVC, h.client)
}

func (h MigrationHandler) deleteSourcePersistentVolumeClaim(ctx context.Context, vd *v1alpha2.VirtualDisk) error {
	sourcePVC, err := h.getSourcePersistentVolumeClaim(ctx, vd)
	if sourcePVC == nil || err != nil {
		return err
	}

	targetPVC, err := h.getTargetPersistentVolumeClaim(ctx, vd)
	if err != nil {
		return err
	}

	if targetPVC == nil || !targetPVC.GetDeletionTimestamp().IsZero() {
		return errWouldDeleteLastPersistentVolumeClaim
	}

	return deletePersistentVolumeClaim(ctx, sourcePVC, h.client)
}

// finalizeOnSurvivingPersistentVolumeClaim ends the migration on the claim that is left, so the
// disk keeps pointing at data that still exists.
func (h MigrationHandler) finalizeOnSurvivingPersistentVolumeClaim(ctx context.Context, vd *v1alpha2.VirtualDisk, survivingPVCName, message string) {
	logger.FromContext(ctx).Error("The other PersistentVolumeClaim of the migration pair is already deleted, keep this one to not lose the data.",
		slog.String("pvc.name", survivingPVCName),
		slog.String("pvc.namespace", vd.Namespace),
	)
	h.recorder.Event(vd, corev1.EventTypeWarning, v1alpha2.ReasonVolumeMigrationLastVolumeKept, message)

	vd.Status.MigrationState.EndTimestamp = metav1.Now()
	vd.Status.MigrationState.Result = v1alpha2.VirtualDiskMigrationResultFailed
	vd.Status.MigrationState.Message = message

	vdsupplements.SetPVCName(vd, survivingPVCName)
	conditions.RemoveCondition(vdcondition.MigratingType, &vd.Status.Conditions)
}

func deletePersistentVolumeClaim(ctx context.Context, pvc *corev1.PersistentVolumeClaim, c client.Client) error {
	if pvc.DeletionTimestamp.IsZero() {
		err := c.Delete(ctx, pvc)
		if err != nil {
			return err
		}
	}

	var (
		newFinalizers []string
		shouldPatch   bool
	)

	for _, finalizer := range pvc.Finalizers {
		switch finalizer {
		case v1alpha2.FinalizerVDProtection: // remove
			shouldPatch = true
		default:
			newFinalizers = append(newFinalizers, finalizer)
		}
	}

	if shouldPatch {
		patch, err := service.GetPatchFinalizers(newFinalizers)
		if err != nil {
			return err
		}

		return client.IgnoreNotFound(c.Patch(ctx, pvc, patch))
	}

	return nil
}

func listPersistentVolumeClaims(ctx context.Context, vd *v1alpha2.VirtualDisk, c client.Client) ([]corev1.PersistentVolumeClaim, error) {
	pvcList := &corev1.PersistentVolumeClaimList{}

	err := c.List(ctx, pvcList, client.InNamespace(vd.Namespace))
	if err != nil {
		return nil, err
	}

	var pvcs []corev1.PersistentVolumeClaim

	for _, pvc := range pvcList.Items {
		for _, ownerRef := range pvc.OwnerReferences {
			if ownerRef.UID == vd.UID {
				pvcs = append(pvcs, pvc)
				break
			}
		}
	}

	return pvcs, nil
}

// isMigrationStarted returns true when the virtual machine migration belongs to the
// current virtual disk migration round, whether or not it has finished.
// VD-StartTimestamp -> VM-StartTimestamp -> VM-EndTimestamp -> VD-EndTimestamp
func isMigrationStarted(vm *v1alpha2.VirtualMachine, vd *v1alpha2.VirtualDisk) bool {
	vdStart := vd.Status.MigrationState.StartTimestamp
	state := vm.Status.MigrationState

	return state != nil && state.StartTimestamp != nil && state.StartTimestamp.After(vdStart.Time)
}

// KubeVirt moves all volumes in one migration, so one disk proving the switch proves it for all.
// A completion seen in the cache is confirmed uncached, as it cannot be undone.
func (h MigrationHandler) isVolumeMigrationCompleted(ctx context.Context, vd *v1alpha2.VirtualDisk) (bool, error) {
	if vdmigration.IsSwitchedToTarget(vd) {
		return true, nil
	}

	disks, err := h.getDisksInSameMigration(ctx, h.client, vd)
	if err != nil {
		return false, err
	}

	for i := range disks {
		if !vdmigration.IsSwitchedToTarget(&disks[i]) {
			continue
		}

		other, err := object.FetchObject(ctx, client.ObjectKeyFromObject(&disks[i]), h.apiReader, &v1alpha2.VirtualDisk{})
		if err != nil {
			return false, err
		}

		if other != nil && vdmigration.IsSwitchedToTarget(other) {
			return true, nil
		}
	}

	return false, nil
}

// A disk still migrating could revert, so the source claim is kept until all disks complete. A revert
// needs no such wait: the target stays in the KVVM until all disks revert (see kvbuilder.ApplyMigrationVolumes).
func (h MigrationHandler) waitForDisksInSameMigration(ctx context.Context, vd *v1alpha2.VirtualDisk) (bool, error) {
	pending, err := h.getDiskNamesNotCompleting(ctx, h.client, vd)
	if err != nil {
		return false, err
	}
	// The cache may lag behind: confirm uncached right before the source claim is deleted.
	if len(pending) == 0 {
		pending, err = h.getDiskNamesNotCompleting(ctx, h.apiReader, vd)
		if err != nil {
			return false, err
		}
	}

	if len(pending) == 0 {
		return false, nil
	}

	logger.FromContext(ctx).Info("Cannot complete the migration yet, waiting for the other disks of the same migration", slog.Any("vd.names", pending))

	cb := conditions.NewConditionBuilder(vdcondition.MigratingType).
		Generation(vd.GetGeneration()).
		Status(metav1.ConditionTrue).
		Reason(vdcondition.MigratingWaitForSourceVolumeReleaseReason).
		Message(fmt.Sprintf("Cannot complete the migration yet: waiting for the VirtualDisks migrating together with this one: %s.",
			strings.Join(pending, ", ")))
	conditions.SetCondition(cb, &vd.Status.Conditions)

	return true, nil
}

func (h MigrationHandler) getDiskNamesNotCompleting(ctx context.Context, reader client.Reader, vd *v1alpha2.VirtualDisk) ([]string, error) {
	disks, err := h.getDisksInSameMigration(ctx, reader, vd)
	if err != nil {
		return nil, err
	}

	var pending []string

	for i := range disks {
		if commonvd.IsMigrating(&disks[i]) && !vdmigration.IsWaitingForSourceRelease(&disks[i]) {
			pending = append(pending, disks[i].Name)
		}
	}

	slices.Sort(pending)

	return pending, nil
}

// KubeVirt migrates together exactly the disks whose targets went into the KVVM in one patch.
func (h MigrationHandler) getDisksInSameMigration(ctx context.Context, reader client.Reader, vd *v1alpha2.VirtualDisk) ([]v1alpha2.VirtualDisk, error) {
	kvvm, err := h.getMigrationKVVM(ctx, vd)
	if err != nil || kvvm == nil {
		return nil, err
	}

	vm, err := object.FetchObject(ctx, object.NamespacedName(kvvm), h.client, &v1alpha2.VirtualMachine{})
	if err != nil || vm == nil {
		return nil, err
	}

	disks, err := h.getOtherVirtualMachineDisks(ctx, reader, vd, vm)
	if err != nil {
		return nil, err
	}

	now := time.Now()

	return slices.DeleteFunc(disks, func(other v1alpha2.VirtualDisk) bool {
		return !vdmigration.InSameMigration(vd, &other, now) || !vdmigration.IsTargetInKVVM(&other, kvvm)
	}), nil
}

// The disks are fetched one by one: listing the namespace on every reconcile is too costly during a
// mass migration. Disks being deleted are never finalized and would hold the migration forever.
func (h MigrationHandler) getOtherVirtualMachineDisks(ctx context.Context, reader client.Reader, vd *v1alpha2.VirtualDisk, vm *v1alpha2.VirtualMachine) ([]v1alpha2.VirtualDisk, error) {
	var disks []v1alpha2.VirtualDisk

	for _, bd := range vm.Status.BlockDeviceRefs {
		if bd.Kind != v1alpha2.DiskDevice || bd.Name == vd.Name {
			continue
		}

		other, err := object.FetchObject(ctx, types.NamespacedName{Name: bd.Name, Namespace: vd.Namespace}, reader, &v1alpha2.VirtualDisk{})
		if err != nil {
			return nil, fmt.Errorf("fetch virtual disk %q: %w", bd.Name, err)
		}

		if other == nil || !other.GetDeletionTimestamp().IsZero() {
			continue
		}

		disks = append(disks, *other)
	}

	return disks, nil
}

// After a restart the disk is mounted nowhere, and it may be attached to several VirtualMachines: the
// one migrating it is the one whose KVVM has its target.
func (h MigrationHandler) getMigrationKVVM(ctx context.Context, vd *v1alpha2.VirtualDisk) (*virtv1.VirtualMachine, error) {
	for _, attached := range vd.Status.AttachedToVirtualMachines {
		kvvm, err := object.FetchObject(ctx, types.NamespacedName{Name: attached.Name, Namespace: vd.Namespace}, h.client, &virtv1.VirtualMachine{})
		if err != nil {
			return nil, err
		}

		if vdmigration.IsTargetInKVVM(vd, kvvm) {
			return kvvm, nil
		}
	}

	return nil, nil
}

func (h MigrationHandler) canFinalizeRevert(ctx context.Context, vd *v1alpha2.VirtualDisk) (bool, string, error) {
	return h.canDeletePersistentVolumeClaim(ctx, vd, vd.Status.MigrationState.TargetPVC, targetPVCRole)
}

func (h MigrationHandler) canFinalizeComplete(ctx context.Context, vd *v1alpha2.VirtualDisk) (bool, string, error) {
	return h.canDeletePersistentVolumeClaim(ctx, vd, vd.Status.MigrationState.SourcePVC, sourcePVCRole)
}

// canDeletePersistentVolumeClaim reports whether the PersistentVolumeClaim is not used anymore and
// can be deleted. The returned string is a user-facing reason explaining why it cannot.
//
// The claim is considered to be in use when it is referenced by the internal resources or by the pods
// of the VirtualMachine the VirtualDisk is currently mounted to. When the VirtualDisk is not mounted
// to any VirtualMachine, nothing can be using the claim.
func (h MigrationHandler) canDeletePersistentVolumeClaim(ctx context.Context, vd *v1alpha2.VirtualDisk, pvcName, role string) (bool, string, error) {
	pvc, err := object.FetchObject(ctx, types.NamespacedName{Name: pvcName, Namespace: vd.Namespace}, h.client, &corev1.PersistentVolumeClaim{})
	if err != nil {
		return false, "", err
	}

	// The claim is already gone, so there is nothing to delete and nothing to hold the migration.
	if pvc == nil {
		return true, "", nil
	}

	currentlyMountedVM := commonvd.GetCurrentlyMountedVMName(vd)
	if currentlyMountedVM == "" {
		return true, "", nil
	}

	vmKey := types.NamespacedName{Name: currentlyMountedVM, Namespace: vd.Namespace}

	vm, kvvm, kvvmi, err := h.getVirtualMachines(ctx, vmKey)
	if err != nil {
		return false, "", err
	}

	if kvvmHasPVC(kvvm, pvcName) || kvvmiHasPVC(kvvmi, pvcName) {
		return false, fmt.Sprintf("The %s PersistentVolumeClaim %q is still in use by the VirtualMachine %q.", role, pvcName, currentlyMountedVM), nil
	}

	if vm == nil {
		return true, "", nil
	}

	pods, err := h.getActivePods(ctx, vm)
	if err != nil {
		return false, "", err
	}

	for _, pod := range pods {
		if podHasPVC(pod, pvcName) {
			logger.FromContext(ctx).Debug("The PersistentVolumeClaim is still in use by a pod",
				slog.String("pvc.name", pvcName), slog.String("pod.name", pod.Name))

			return false, fmt.Sprintf("The %s PersistentVolumeClaim %q is still in use by the running VirtualMachine %q.", role, pvcName, currentlyMountedVM), nil
		}
	}

	return true, "", nil
}

func (h MigrationHandler) getVirtualMachines(ctx context.Context, key types.NamespacedName) (*v1alpha2.VirtualMachine, *virtv1.VirtualMachine, *virtv1.VirtualMachineInstance, error) {
	vm, err := object.FetchObject(ctx, key, h.client, &v1alpha2.VirtualMachine{})
	if err != nil {
		return nil, nil, nil, err
	}

	kvvm, err := object.FetchObject(ctx, key, h.client, &virtv1.VirtualMachine{})
	if err != nil {
		return nil, nil, nil, err
	}

	kvvmi, err := object.FetchObject(ctx, key, h.client, &virtv1.VirtualMachineInstance{})
	if err != nil {
		return nil, nil, nil, err
	}

	return vm, kvvm, kvvmi, nil
}

func podHasPVC(pod *corev1.Pod, pvcName string) bool {
	return pod != nil && slices.ContainsFunc(pod.Spec.Volumes, func(volume corev1.Volume) bool {
		return volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == pvcName
	})
}

func kvvmHasPVC(kvvm *virtv1.VirtualMachine, pvcName string) bool {
	return kvvm != nil && kvvmiSpecHasPVC(kvvm.Spec.Template.Spec, pvcName)
}

func kvvmiHasPVC(kvvmi *virtv1.VirtualMachineInstance, pvcName string) bool {
	return kvvmi != nil && kvvmiSpecHasPVC(kvvmi.Spec, pvcName)
}

func kvvmiSpecHasPVC(spec virtv1.VirtualMachineInstanceSpec, pvcName string) bool {
	return slices.ContainsFunc(spec.Volumes, func(volume virtv1.Volume) bool {
		return volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == pvcName
	})
}

func (h MigrationHandler) getActivePods(ctx context.Context, vm *v1alpha2.VirtualMachine) ([]*corev1.Pod, error) {
	podList := corev1.PodList{}

	err := h.client.List(ctx, &podList, &client.ListOptions{
		Namespace:     vm.GetNamespace(),
		LabelSelector: labels.SelectorFromSet(map[string]string{virtv1.DeprecatedVirtualMachineNameLabel: vm.GetName()}),
	})
	if err != nil {
		return nil, fmt.Errorf("unable to list pods for virtual machine %q: %w", vm.GetName(), err)
	}

	var result []*corev1.Pod

	for _, pod := range podList.Items {
		if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
			continue
		}

		result = append(result, &pod)
	}

	return result, nil
}
