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

package handler

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/types"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	commonkvvm "github.com/deckhouse/virtualization-controller/pkg/common/kvvm"
	"github.com/deckhouse/virtualization-controller/pkg/common/object"
	commonvmop "github.com/deckhouse/virtualization-controller/pkg/common/vmop"
	"github.com/deckhouse/virtualization-controller/pkg/controller/accessclaim"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/indexer"
	"github.com/deckhouse/virtualization-controller/pkg/controller/kvbuilder"
	migrationprogress "github.com/deckhouse/virtualization-controller/pkg/controller/vmop/migration/internal/progress"
	migrationservice "github.com/deckhouse/virtualization-controller/pkg/controller/vmop/migration/internal/service"
	genericservice "github.com/deckhouse/virtualization-controller/pkg/controller/vmop/service"
	"github.com/deckhouse/virtualization-controller/pkg/eventrecord"
	"github.com/deckhouse/virtualization-controller/pkg/livemigration"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	coordinationv1alpha1 "github.com/deckhouse/virtualization/api/coordination/v1alpha1"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vdcondition"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmopcondition"
)

const lifecycleHandlerName = "LifecycleHandler"

const timeElapsedUpdateInterval = 10 * time.Second

const messageAbortedTargetNotReady = "Migration aborted: the target did not become ready in time"

// waitForVMReadyToMigrateTimeout fails a migration whose disks never sync instead
// of waiting for ReadyToMigrate forever. Healthy migrations reach it within ~1m.
const waitForVMReadyToMigrateTimeout = 5 * time.Minute

// prepareTargetTimeout fails a migration stuck preparing its target instead of leaving it
// InProgress forever. A target that never becomes ready — target pod OOMKilled/CrashLooping,
// unschedulable, or a disk that never attaches — otherwise keeps the migration (and the
// migration slots it holds) alive indefinitely. Healthy targets are prepared within ~1m.
const prepareTargetTimeout = 5 * time.Minute

const attachmentSettleTimeout = 5 * time.Minute

// attachmentWaitLimit caps the wait for attachments that keep making progress, so disks that are
// provisioned or attached one after another do not hold the migration forever.
const attachmentWaitLimit = 15 * time.Minute

const (
	progressMigrationPending   int32 = 0
	progressTargetScheduling   int32 = 2
	progressTargetPreparing    int32 = 3
	progressWaitingForSyncSlot int32 = 4
	progressSourceSuspended    int32 = 91
	progressTargetResumed      int32 = 92
	progressMigrationCompleted int32 = 100
)

const (
	messageMigrationPending       = "The VirtualMachineOperation for migrating the virtual machine has been queued. Waiting for the queue to be processed and for this operation to be executed."
	messageSyncingSourceAndTarget = "Source and target are being synchronized"
	messageTargetPodScheduling    = "Scheduling the migration target"
	messageTargetPodPreparing     = "Preparing the migration target"
	messageTargetVMResumed        = "The virtual machine has resumed on the target"
	messageSourceVMSuspended      = "The virtual machine has been suspended on the source"
)

const (
	reasonFailedAttachVolume = "FailedAttachVolume"
	reasonFailedMount        = "FailedMount"

	// Reasons the KubeVirt fork sets on a migration with a prepared target that waits for an
	// active migration slot before it starts transferring memory.
	reasonActiveOutboundNodeMigrationLimitReached = "ActiveOutboundNodeMigrationLimitReached"
	reasonActiveInboundNodeMigrationLimitReached  = "ActiveInboundNodeMigrationLimitReached"
	reasonActiveNodeMigrationLimitReached         = "ActiveNodeMigrationLimitReached"
	reasonActiveClusterMigrationLimitReached      = "ActiveClusterMigrationLimitReached"

	messageActiveOutboundSlotFmt = "Target prepared; waiting for a free outgoing migration slot on source node %q."
	messageActiveInboundSlotFmt  = "Target prepared; waiting for a free incoming migration slot on target node %q."
	messageActiveNodeSlotFmt     = "Target prepared; waiting for a free migration slot on source node %q or target node %q."
	messageActiveClusterSlot     = "Target prepared; waiting for a free migration slot: the cluster limit of transferring live migrations is reached."
	messageActiveSlot            = "Target prepared; waiting for a free migration slot."

	messageClusterMigrationLimitReached         = "Waiting for a free migration slot: the cluster live migration limit is reached."
	messageOutboundNodeMigrationLimitReached    = "Waiting for a free outbound migration slot on the source node."
	messageOutboundNodeMigrationLimitReachedFmt = "Waiting for a free outbound migration slot on source node %q."
	messageMigrationLimitReached                = "Waiting for a free migration slot."
)

type Base interface {
	Init(vmop *v1alpha2.VirtualMachineOperation)
	ShouldExecuteOrSetFailedPhase(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) (bool, error)
	FetchVirtualMachineOrSetFailedPhase(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) (*v1alpha2.VirtualMachine, error)
	IsApplicableOrSetFailedPhase(checker genericservice.ApplicableChecker, vmop *v1alpha2.VirtualMachineOperation, vm *v1alpha2.VirtualMachine) bool
}
type LifecycleHandler struct {
	client client.Client
	// apiReader is uncached: the last check for snapshots before a migration starts must see every access
	// claim created before the operation, which a lagging cache may not have yet.
	apiReader         client.Reader
	migration         *migrationservice.MigrationService
	base              Base
	recorder          eventrecord.EventRecorderLogger
	progressStrategy  migrationprogress.Strategy
	systemNetworkName string
}

func NewLifecycleHandler(client client.Client, apiReader client.Reader, migration *migrationservice.MigrationService, base Base, recorder eventrecord.EventRecorderLogger, systemNetworkName string) *LifecycleHandler {
	return &LifecycleHandler{
		client:            client,
		apiReader:         apiReader,
		migration:         migration,
		base:              base,
		recorder:          recorder,
		progressStrategy:  migrationprogress.NewProgress(),
		systemNetworkName: systemNetworkName,
	}
}

func (h LifecycleHandler) Handle(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) (reconcile.Result, error) {
	// A move to a peer cluster is led by the peer handler alone: a migration within this cluster instead of
	// it would report success while the VM stays here.
	if IsPeerMigration(vmop) {
		return reconcile.Result{}, nil
	}

	// Do not update conditions for object in the deletion state.
	if commonvmop.IsTerminating(vmop) {
		h.forgetProgress(vmop)
		vmop.Status.Phase = v1alpha2.VMOPPhaseTerminating

		return reconcile.Result{}, nil
	}

	// Ignore if VMOP is in final state.
	if commonvmop.IsFinished(vmop) {
		h.forgetProgress(vmop)
		return reconcile.Result{}, nil
	}

	// 1.Initialize new VMOP resource: set phase to Pending and all conditions to Unknown.
	if vmop.Status.Phase == "" {
		conditions.SetCondition(
			conditions.NewConditionBuilder(vmopcondition.TypeSignalSent).
				Generation(vmop.GetGeneration()).
				Reason(conditions.ReasonUnknown).
				Status(metav1.ConditionUnknown).
				Message(""),
			&vmop.Status.Conditions,
		)
	}

	h.base.Init(vmop)

	// Fails if Type is 'Migrate', 'NodeSelector' is specified and `TargetMigration` is not available.
	if !h.migration.IsTargetMigrationEnabled() {
		if vmop.Spec.Migrate != nil && vmop.Spec.Migrate.NodeSelector != nil {
			vmop.Status.Phase = v1alpha2.VMOPPhaseFailed
			conditions.SetCondition(
				conditions.NewConditionBuilder(vmopcondition.TypeCompleted).
					Generation(vmop.GetGeneration()).
					Reason(vmopcondition.ReasonOperationFailed).
					Status(metav1.ConditionFalse).
					Message("The `nodeSelector` field is not available in the Community Edition version."),
				&vmop.Status.Conditions)

			return reconcile.Result{}, nil
		}
	}

	completedCond := conditions.NewConditionBuilder(vmopcondition.TypeCompleted).Generation(vmop.GetGeneration())

	// Pending if quota exceeded.
	isQuotaExceededDuringMigration, err := h.isKubeVirtMigrationRejectedDueToQuota(ctx, vmop)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("failed to check if migration was rejected due to quota for VMOP: %w", err)
	}

	if isQuotaExceededDuringMigration {
		h.recorder.Event(vmop, corev1.EventTypeWarning, v1alpha2.ReasonErrVMOPPending, "Project quota exceeded")
		conditions.SetCondition(
			completedCond.
				Reason(vmopcondition.ReasonQuotaExceeded).
				Status(metav1.ConditionFalse).
				Message("Project quota exceeded"),
			&vmop.Status.Conditions)

		return reconcile.Result{}, nil
	}

	// 2. Get VirtualMachine for validation vmop.
	vm, err := h.base.FetchVirtualMachineOrSetFailedPhase(ctx, vmop)
	if vm == nil || err != nil {
		return reconcile.Result{}, fmt.Errorf("failed to fetch VirtualMachine for VMOP: %w", err)
	}

	log, ctx := logger.GetHandlerContext(ctx, lifecycleHandlerName)

	// 3. Operation already in progress. Check if the operation is completed.
	// Synchronize conditions to the VMOP.
	if commonvmop.IsOperationInProgress(vmop) {
		log.Debug("Operation in progress, check if VM is completed", "vm.phase", vm.Status.Phase, "vmop.phase", vmop.Status.Phase)
		return h.syncOperationCompleteResult(ctx, vmop)
	}

	// 4. Check migration, if exists, that means previous reconcile finished with error and SignalSent condition is not synced.
	// Do it now.
	mig, err := h.migration.GetMigration(ctx, vmop)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("failed to get migration for VMOP: %w", err)
	}

	if mig != nil {
		conditions.SetCondition(
			conditions.NewConditionBuilder(vmopcondition.TypeSignalSent).
				Generation(vmop.GetGeneration()).
				Reason(vmopcondition.ReasonSignalSentSuccess).
				Status(metav1.ConditionTrue),
			&vmop.Status.Conditions)

		return h.syncOperationCompleteResult(ctx, vmop)
	}

	// 5. VMOP is not in progress.
	// All operations must be performed in course, check it and set phase if operation cannot be executed now.
	should, err := h.base.ShouldExecuteOrSetFailedPhase(ctx, vmop)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("failed to determine if VMOP should execute: %w", err)
	}

	if !should {
		return reconcile.Result{}, nil
	}

	// 6. Check if the operation is applicable for executed.
	isApplicable := h.base.IsApplicableOrSetFailedPhase(h.migration, vmop, vm)
	if !isApplicable {
		return reconcile.Result{}, nil
	}

	// Check if SystemNetwork is configured and ready
	if h.systemNetworkName != "" {
		if msg, ok := h.checkMigrationNetwork(ctx, vm); !ok {
			vmop.Status.Phase = v1alpha2.VMOPPhaseFailed
			h.recorder.Event(vmop, corev1.EventTypeWarning, v1alpha2.ReasonErrVMOPFailed, msg)
			conditions.SetCondition(
				completedCond.
					Reason(vmopcondition.ReasonMigrationNetworkUnavailable).
					Status(metav1.ConditionFalse).
					Message(msg),
				&vmop.Status.Conditions)

			return reconcile.Result{}, nil
		}
	}

	// 6.1 Check if force flag is applicable for effective liveMigrationPolicy.
	msg, isApplicable := h.isApplicableForLiveMigrationPolicy(vmop, vm)
	if !isApplicable {
		vmop.Status.Phase = v1alpha2.VMOPPhaseFailed
		h.recorder.Event(vmop, corev1.EventTypeWarning, v1alpha2.ReasonErrVMOPFailed, msg)
		conditions.SetCondition(
			completedCond.
				Reason(vmopcondition.ReasonNotApplicableForLiveMigrationPolicy).
				Status(metav1.ConditionFalse).
				Message(msg),
			&vmop.Status.Conditions)

		return reconcile.Result{}, nil
	} else if msg != "" {
		h.recorder.Event(vmop, corev1.EventTypeNormal, v1alpha2.ReasonVMOPStarted, msg)
	}

	// 6.2 Fail if there is at least one other migration in progress.
	found, err := h.otherMigrationsAreInProgress(ctx, vmop)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("failed to check other migrations in progress for VMOP: %w", err)
	}

	if found {
		vmop.Status.Phase = v1alpha2.VMOPPhaseFailed
		h.recorder.Event(vmop, corev1.EventTypeWarning, v1alpha2.ReasonErrVMOPFailed, "Other Migrations are in progress")
		conditions.SetCondition(
			completedCond.
				Reason(vmopcondition.ReasonOtherMigrationInProgress).
				Status(metav1.ConditionFalse).
				Message("Other Migrations are in progress"),
			&vmop.Status.Conditions)

		return reconcile.Result{}, nil
	}

	// 6.3 Wait for the snapshots of the virtual machine in progress: a migration aborts them.
	wait, err := waitForSnapshots(ctx, h.client, vmop)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("failed to check snapshots in progress for VMOP: %w", err)
	}

	if wait {
		return reconcile.Result{}, nil
	}

	res, wait, err := h.waitForBlockDeviceAttachments(ctx, vmop)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("failed to check block device requests for VMOP: %w", err)
	}

	if wait {
		return res, nil
	}

	// 7. Check if the vm is migratable.
	if !h.canExecute(vmop, vm) {
		// Drive the deadline in canExecute while the operation waits for the VM to
		// become ready to migrate, so a wedged migration is failed even without
		// further watch events.
		if vmop.Status.Phase == v1alpha2.VMOPPhasePending {
			return reconcile.Result{RequeueAfter: timeElapsedUpdateInterval}, nil
		}

		return reconcile.Result{}, nil
	}
	// 7.1 Check the snapshots once more against the API server right before the migration starts: an access
	// claim created before the operation may not be in the cache yet.
	wait, err = waitForSnapshots(ctx, h.apiReader, vmop)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("failed to check snapshots in progress for VMOP: %w", err)
	}

	if wait {
		return reconcile.Result{}, nil
	}

	// 7.2 The Operation is valid, and can be executed.
	err = h.execute(ctx, vmop, vm)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("failed to execute VMOP: %w", err)
	}

	return reconcile.Result{}, nil
}

func (h LifecycleHandler) Name() string {
	return lifecycleHandlerName
}

func (h LifecycleHandler) syncOperationCompleteResult(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) (reconcile.Result, error) {
	err := h.syncOperationComplete(ctx, vmop)
	if err != nil {
		return reconcile.Result{}, err
	}

	if vmop.Status.Phase == v1alpha2.VMOPPhaseInProgress || vmop.Status.Phase == v1alpha2.VMOPPhasePending {
		return reconcile.Result{RequeueAfter: timeElapsedUpdateInterval}, nil
	}

	return reconcile.Result{}, nil
}

func (h LifecycleHandler) syncOperationComplete(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) error {
	completedCond := conditions.NewConditionBuilder(vmopcondition.TypeCompleted).Generation(vmop.GetGeneration())
	prevCompleted, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
	aborting := prevCompleted.Reason == vmopcondition.ReasonAborting.String()

	mig, err := h.migration.GetMigration(ctx, vmop)
	if err != nil {
		return err
	}

	// 1. If migration is missing. Set Failed phase
	if mig == nil {
		kvvmi, err := object.FetchObject(ctx, types.NamespacedName{Name: vmop.Spec.VirtualMachine, Namespace: vmop.Namespace}, h.client, &virtv1.VirtualMachineInstance{})
		if err != nil {
			return err
		}

		vmop.Status.Phase = v1alpha2.VMOPPhaseFailed

		completedCond.
			Status(metav1.ConditionFalse).
			Reason(vmopcondition.ReasonOperationFailed)

		var msg string

		if kvvmi != nil {
			migrationState := kvvmi.Status.MigrationState
			if migrationState != nil &&
				migrationState.Failed &&
				migrationState.EndTimestamp != nil &&
				genericservice.IsAfterSignalSentOrCreation(migrationState.EndTimestamp.Time, vmop) {
				switch {
				case isBlockDeviceStateCorrupted(migrationState.FailureReason):
					completedCond.Reason(vmopcondition.ReasonBlockDeviceStateCorrupted)
					msg = fmt.Sprintf("%s: %s", h.getFailedMessage(vmopcondition.ReasonBlockDeviceStateCorrupted, nil), migrationState.FailureReason)
				case isTargetNodeIncompatible(migrationState.FailureReason):
					msg = fmt.Sprintf("%s: %s", messageTargetNodeIncompatible, migrationState.FailureReason)
				default:
					msg = fmt.Sprintf("Migration failed: %s", migrationState.FailureReason)
				}
			}
		} else {
			msg = "Migration failed because the virtual machine is currently not running."
		}

		if aborting {
			completedCond.Reason(vmopcondition.ReasonAborted)

			msg = messageAbortedTargetNotReady
		}

		if msg != "" {
			completedCond.Message(msg)
		}

		h.recorder.Event(vmop, corev1.EventTypeWarning, v1alpha2.ReasonErrVMOPFailed, failureEventMessage(msg))

		conditions.SetCondition(completedCond, &vmop.Status.Conditions)

		return nil
	}

	// 2. If migration is completed. Set completed phase
	switch mig.Status.Phase {
	case virtv1.MigrationFailed:
		vmop.Status.Phase = v1alpha2.VMOPPhaseFailed

		reason := h.getFailedReason(mig)
		if aborting {
			reason = vmopcondition.ReasonAborted
		}

		if reason == vmopcondition.ReasonFailed {
			if prev, found := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions); found {
				if prev.Reason == vmopcondition.ReasonNotConverging.String() {
					reason = vmopcondition.ReasonNotConverging
				}
			}
		}

		msg := h.getFailedMessage(reason, mig)
		if aborting {
			msg = messageAbortedTargetNotReady
		}
		// The event carries the same message as the condition: it is the only place an operator
		// looking at the events sees why the migration failed. The event of KubeVirt next to it
		// names the shutdown of the target pod, which is the consequence rather than the cause.
		h.recorder.Event(vmop, corev1.EventTypeWarning, v1alpha2.ReasonErrVMOPFailed, failureEventMessage(msg))
		progress := h.calculateMigrationProgress(vmop, mig, reason)
		vmop.Status.Progress = migrationprogress.FormatPercent(progress)

		completedCond.
			Status(metav1.ConditionFalse).
			Reason(reason).
			Message(msg)
		conditions.SetCondition(completedCond, &vmop.Status.Conditions)

		return nil
	case virtv1.MigrationSucceeded:
		vmop.Status.Phase = v1alpha2.VMOPPhaseCompleted
		h.recorder.Event(vmop, corev1.EventTypeNormal, v1alpha2.ReasonVMOPSucceeded, "VirtualMachineOperation succeeded")
		vmop.Status.Progress = migrationprogress.FormatPercent(100)

		completedCond.
			Status(metav1.ConditionTrue).
			Reason(vmopcondition.ReasonMigrationCompleted)
		conditions.SetCondition(completedCond, &vmop.Status.Conditions)

		return nil
	}

	// 3. Migration in progress. Set in progress phase
	reason, msg, err := h.getInProgressReasonAndMessage(ctx, mig)
	if err != nil {
		return err
	}

	if reason == vmopcondition.ReasonSyncing {
		record := migrationprogress.BuildRecord(vmop, mig, time.Now())
		if h.progressStrategy != nil && h.progressStrategy.IsNotConverging(record) {
			reason = vmopcondition.ReasonNotConverging
			msg = "Migration is not converging. The amount of data left to transfer is not decreasing."

			if record.AtMaxThrottle() {
				msg = "Migration is not converging. The amount of data left to transfer is not decreasing even at maximum CPU throttling."
			}
		}
	}

	// The operation stays in flight while the canceled migration is torn down and fails
	// only once the migration is gone: a final operation with a live target leaves the
	// target behind for the next operation, which is then refused by the unfinished one.
	if aborting || isTargetPreparationStalled(reason, prevCompleted, time.Now()) {
		if err := h.migration.DeleteMigration(ctx, vmop); err != nil {
			return fmt.Errorf("failed to delete migration stuck preparing target: %w", err)
		}

		if !aborting {
			h.recorder.Event(vmop, corev1.EventTypeWarning, v1alpha2.ReasonErrVMOPFailed, "Timed out preparing the migration target, aborting the migration")
		}

		vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
		vmop.Status.Progress = migrationprogress.FormatPercent(h.calculateMigrationProgress(vmop, mig, reason))
		conditions.SetCondition(
			completedCond.
				Status(metav1.ConditionFalse).
				Reason(vmopcondition.ReasonAborting).
				Message("Timed out preparing the migration target. The migration is being aborted."),
			&vmop.Status.Conditions)

		return nil
	}

	// The operation knows there is nowhere to place the target about a minute after the start,
	// while the events stay silent until the target pod is dropped by its placement deadline
	// minutes later. Report the answer once, when it appears: until the deadline expires the
	// migration still succeeds if a node is freed or uncordoned, and that window is the only
	// chance an operator has to act.
	if reason == vmopcondition.ReasonTargetUnschedulable && prevCompleted.Reason != reason.String() {
		h.recorder.Event(vmop, corev1.EventTypeWarning, v1alpha2.ReasonErrVMOPPending,
			"No node can accept this VirtualMachine yet. The migration waits for one and is canceled if none becomes available in time.")
	}

	vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
	if reason == vmopcondition.ReasonMigrationPending || reason == vmopcondition.ReasonWaitingForSyncSlot {
		vmop.Status.Phase = v1alpha2.VMOPPhasePending
	}

	progress := h.calculateMigrationProgress(vmop, mig, reason)
	vmop.Status.Progress = migrationprogress.FormatPercent(progress)

	completedCond.
		Status(metav1.ConditionFalse).
		Reason(reason).
		Message(msg)
	conditions.SetCondition(completedCond, &vmop.Status.Conditions)

	return nil
}

// isTargetPreparationStalled reports whether the migration spent more than
// prepareTargetTimeout in the same target-preparation reason. The clock is the Completed
// condition's LastTransitionTime, which bumps on every reason change, so time queued in an
// excluded reason (pending, slot waits) does not consume the budget.
func isTargetPreparationStalled(reason vmopcondition.ReasonCompleted, prevCompleted metav1.Condition, now time.Time) bool {
	switch reason {
	case vmopcondition.ReasonTargetScheduling,
		vmopcondition.ReasonTargetUnschedulable,
		vmopcondition.ReasonTargetPreparing,
		vmopcondition.ReasonTargetDiskError:
	default:
		return false
	}

	if prevCompleted.Reason != reason.String() || prevCompleted.LastTransitionTime.IsZero() {
		return false
	}

	return now.Sub(prevCompleted.LastTransitionTime.Time) > prepareTargetTimeout
}

func (h LifecycleHandler) isApplicableForLiveMigrationPolicy(vmop *v1alpha2.VirtualMachineOperation, vm *v1alpha2.VirtualMachine) (string, bool) {
	effectivePolicy, autoConverge, err := livemigration.CalculateEffectivePolicy(*vm, vmop)
	if err != nil {
		msg := fmt.Sprintf("Operation is invalid: %v", err)
		return msg, false
	}

	msg := fmt.Sprintf("Migration settings for operation type %s: liveMigrationPolicy %s, autoConverge %v", vmop.Spec.Type, effectivePolicy, autoConverge)

	return msg, true
}

func (h LifecycleHandler) isKubeVirtMigrationRejectedDueToQuota(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) (bool, error) {
	mig, err := h.migration.GetMigration(ctx, vmop)
	if err != nil {
		return false, err
	}

	if mig == nil {
		return false, nil
	}

	_, ok := conditions.GetKVVMIMCondition(conditions.KubevirtMigrationRejectedByResourceQuotaType, mig.Status.Conditions)
	if ok {
		return true, nil
	}

	return false, nil
}

func (h LifecycleHandler) otherMigrationsAreInProgress(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) (bool, error) {
	migList := &virtv1.VirtualMachineInstanceMigrationList{}

	err := h.client.List(ctx, migList, client.InNamespace(vmop.GetNamespace()))
	if err != nil {
		return false, err
	}

	for _, mig := range migList.Items {
		if mig.Spec.VMIName == vmop.Spec.VirtualMachine && !mig.IsFinal() && !metav1.IsControlledBy(&mig, vmop) {
			return true, nil
		}
	}

	return false, nil
}

// waitForSnapshots holds the operation in Pending while a snapshot of the virtual machine holds an access
// claim created before the operation: the coordinator aborts the session of a snapshot once a migration of its
// virtual machine starts. The watch on access claims wakes the operation up.
//
// The wait is bounded, as the coordinator ends every session within the claim timeouts. A claim created after
// the operation is not waited for, so a stream of snapshots cannot postpone the migration indefinitely.
func waitForSnapshots(ctx context.Context, reader client.Reader, vmop *v1alpha2.VirtualMachineOperation) (bool, error) {
	holders, err := snapshotsInProgress(ctx, reader, vmop)
	if err != nil || len(holders) == 0 {
		return false, err
	}

	vmop.Status.Phase = v1alpha2.VMOPPhasePending
	conditions.SetCondition(
		conditions.NewConditionBuilder(vmopcondition.TypeCompleted).
			Generation(vmop.GetGeneration()).
			Reason(vmopcondition.ReasonWaitingForSnapshot).
			Status(metav1.ConditionFalse).
			Message(fmt.Sprintf("Waiting for %s to complete.", strings.Join(holders, ", "))),
		&vmop.Status.Conditions)

	return true, nil
}

// snapshotsInProgress names the snapshots whose access claims on the virtual machine of vmop were created before vmop and whose
// sessions are not over: the claim is not decided yet, holds the virtual machine, or the coordinator is still
// unfreezing the guest after it.
//
// The claims are listed by namespace and filtered here, because reader may be the API server, which has no
// field indexes.
func snapshotsInProgress(ctx context.Context, reader client.Reader, vmop *v1alpha2.VirtualMachineOperation) ([]string, error) {
	claims := &coordinationv1alpha1.VirtualMachineAccessClaimList{}
	if err := reader.List(ctx, claims, client.InNamespace(vmop.GetNamespace())); err != nil {
		return nil, fmt.Errorf("list the access claims: %w", err)
	}

	var holders []string

	for i := range claims.Items {
		claim := &claims.Items[i]
		if claim.Spec.VirtualMachine.Name != vmop.Spec.VirtualMachine {
			continue
		}
		// Creation timestamps have a resolution of a second, so a claim created in the same second as the
		// operation counts as created before it.
		if vmop.CreationTimestamp.Before(&claim.CreationTimestamp) {
			continue
		}

		if accessclaim.IsRefused(claim) || accessclaim.IsCompleted(claim) {
			if !accessclaim.IsUnfreezing(claim) {
				continue
			}
		}

		holders = append(holders, claimHolder(claim))
	}

	slices.Sort(holders)

	return holders, nil
}

// claimHolder names the snapshot that owns claim, or the claim itself when it has no owner.
func claimHolder(claim *coordinationv1alpha1.VirtualMachineAccessClaim) string {
	if owner := metav1.GetControllerOf(claim); owner != nil {
		return fmt.Sprintf("the %s %q", owner.Kind, owner.Name)
	}

	return fmt.Sprintf("the access claim %q", claim.Name)
}

func (h LifecycleHandler) waitForBlockDeviceAttachments(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) (reconcile.Result, bool, error) {
	kvvmi, err := object.FetchObject(ctx, types.NamespacedName{Namespace: vmop.GetNamespace(), Name: vmop.Spec.VirtualMachine}, h.client, &virtv1.VirtualMachineInstance{})
	if err != nil {
		return reconcile.Result{}, false, err
	}

	attaching := attachingVolumes(kvvmi)

	names, err := h.unappliedVolumeRequests(ctx, vmop)
	if err != nil {
		return reconcile.Result{}, false, err
	}

	vmbdas, err := h.attachmentsInProgress(ctx, vmop, attaching)
	if err != nil {
		return reconcile.Result{}, false, err
	}

	for _, vmbda := range vmbdas {
		names = append(names, vmbda.Name)
	}

	if len(names) == 0 {
		return reconcile.Result{}, false, nil
	}

	pods, err := h.attachmentPods(ctx, vmop.GetNamespace(), attaching)
	if err != nil {
		return reconcile.Result{}, false, err
	}

	vds, err := h.attachedDisks(ctx, vmop.GetNamespace(), vmbdas)
	if err != nil {
		return reconcile.Result{}, false, err
	}

	unschedulableCond, unschedulable := unschedulablePodCondition(pods)
	provisioning := slices.ContainsFunc(vds, func(vd *v1alpha2.VirtualDisk) bool {
		return vd.Status.Phase == v1alpha2.DiskProvisioning
	})

	requests := strings.Join(names, ", ")
	completedCond := conditions.NewConditionBuilder(vmopcondition.TypeCompleted).Generation(vmop.GetGeneration())
	completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
	waiting := completed.Reason == vmopcondition.ReasonWaitingForBlockDeviceAttachment.String()

	// The clock restarts once the disks are provisioned and once the attachment pods are placed: each
	// step is progress, and an attachment that waited long for one would otherwise have no time left
	// for the next. A pod that cannot be placed holds the attachment back however recently the others
	// were placed.
	waitStart := completed.LastTransitionTime.Time

	progressAt := []time.Time{waitStart, lastDiskReadyAt(vds)}
	if !unschedulable {
		progressAt = append(progressAt, lastPodPlacedAt(pods))
	}

	waitingSince := slices.MaxFunc(progressAt, func(a, b time.Time) int { return a.Compare(b) })
	stalled := time.Since(waitStart) > attachmentWaitLimit ||
		(!provisioning && time.Since(waitingSince) > attachmentSettleTimeout)

	var nodeName string
	if kvvmi != nil {
		nodeName = kvvmi.Status.NodeName
	}

	if waiting && !waitStart.IsZero() && stalled {
		event := "Timed out waiting for block device requests to complete"

		var notPlacedMsg string

		switch {
		case provisioning:
			notPlacedMsg = fmt.Sprintf(" The disks are still being provisioned on node %q. Retry the operation once the disks are ready.", nodeName)
		case unschedulable:
			event = fmt.Sprintf("%s: the disks cannot be attached on node %q: %s", event, nodeName, unschedulableCond.Message)
			notPlacedMsg = fmt.Sprintf(" The disks could not be attached on node %q. Free up resources on the node or detach the disks, then retry the operation.", nodeName)
		}

		vmop.Status.Phase = v1alpha2.VMOPPhaseFailed
		h.recorder.Event(vmop, corev1.EventTypeWarning, v1alpha2.ReasonErrVMOPFailed, event)
		conditions.SetCondition(
			completedCond.
				Reason(vmopcondition.ReasonOperationFailed).
				Status(metav1.ConditionFalse).
				Message(fmt.Sprintf("Timed out waiting for block device requests to complete: %s.%s", requests, notPlacedMsg)),
			&vmop.Status.Conditions)

		return reconcile.Result{}, true, nil
	}

	var notPlacedMsg string

	switch {
	case provisioning:
		notPlacedMsg = fmt.Sprintf(" The disks are being provisioned on node %q.", nodeName)
	case unschedulable:
		notPlacedMsg = fmt.Sprintf(" The disks cannot be attached on node %q yet. Free up resources on the node or detach the disks.", nodeName)
	}

	vmop.Status.Phase = v1alpha2.VMOPPhasePending
	conditions.SetCondition(
		completedCond.
			Reason(vmopcondition.ReasonWaitingForBlockDeviceAttachment).
			Status(metav1.ConditionFalse).
			Message(fmt.Sprintf("Waiting for block device requests to complete: %s.%s", requests, notPlacedMsg)),
		&vmop.Status.Conditions)

	return reconcile.Result{RequeueAfter: timeElapsedUpdateInterval}, true, nil
}

// attachingVolumes maps the hot-plugged volumes in progress to the pods attaching them. The
// VirtualMachineBlockDeviceAttachment of such a volume may read Pending for a while, for example
// while a disk waiting for its first consumer is being provisioned, though its request is already sent.
func attachingVolumes(kvvmi *virtv1.VirtualMachineInstance) map[string]string {
	if kvvmi == nil {
		return nil
	}

	volumes := make(map[string]string)

	for _, vs := range kvvmi.Status.VolumeStatus {
		if commonkvvm.IsHotplugVolumeInProgress(vs) {
			volumes[vs.Name] = vs.HotplugVolume.AttachPodName
		}
	}

	return volumes
}

func (h LifecycleHandler) attachmentPods(ctx context.Context, namespace string, attaching map[string]string) ([]*corev1.Pod, error) {
	var pods []*corev1.Pod

	seen := make(map[string]struct{})
	for _, podName := range attaching {
		if _, ok := seen[podName]; ok || podName == "" {
			continue
		}

		seen[podName] = struct{}{}

		pod, err := object.FetchObject(ctx, types.NamespacedName{Namespace: namespace, Name: podName}, h.client, &corev1.Pod{})
		if err != nil {
			return nil, err
		}

		if pod != nil {
			pods = append(pods, pod)
		}
	}

	return pods, nil
}

func unschedulablePodCondition(pods []*corev1.Pod) (corev1.PodCondition, bool) {
	for _, pod := range pods {
		scheduled, _ := conditions.GetPodCondition(corev1.PodScheduled, pod.Status.Conditions)
		if scheduled.Status == corev1.ConditionFalse && scheduled.Reason == corev1.PodReasonUnschedulable {
			return scheduled, true
		}
	}

	return corev1.PodCondition{}, false
}

func lastPodPlacedAt(pods []*corev1.Pod) time.Time {
	var placedAt time.Time

	for _, pod := range pods {
		scheduled, _ := conditions.GetPodCondition(corev1.PodScheduled, pod.Status.Conditions)
		if scheduled.Status == corev1.ConditionTrue && scheduled.LastTransitionTime.After(placedAt) {
			placedAt = scheduled.LastTransitionTime.Time
		}
	}

	return placedAt
}

// attachmentsInProgress returns the attachments whose request is sent and not completed yet.
func (h LifecycleHandler) attachmentsInProgress(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation, attaching map[string]string) ([]v1alpha2.VirtualMachineBlockDeviceAttachment, error) {
	vmbdas := &v1alpha2.VirtualMachineBlockDeviceAttachmentList{}

	err := h.client.List(ctx, vmbdas,
		client.InNamespace(vmop.GetNamespace()),
		client.MatchingFields{indexer.IndexFieldVMBDAByVM: vmop.Spec.VirtualMachine},
	)
	if err != nil {
		return nil, err
	}

	var inProgress []v1alpha2.VirtualMachineBlockDeviceAttachment

	for _, vmbda := range vmbdas.Items {
		// A failed attachment, such as a conflicting one, may name the disk another attachment is attaching.
		_, isAttaching := attaching[kvbuilder.GenerateVMBDADiskName(vmbda.Spec.BlockDeviceRef)]

		isAttaching = isAttaching && vmbda.Status.Phase != v1alpha2.BlockDeviceAttachmentPhaseFailed
		if vmbda.DeletionTimestamp != nil || vmbda.Status.Phase == v1alpha2.BlockDeviceAttachmentPhaseInProgress || isAttaching {
			inProgress = append(inProgress, vmbda)
		}
	}

	return inProgress, nil
}

// attachedDisks returns the VirtualDisks of the attachments. A disk waiting for its first consumer is
// provisioned for the attachment pod on the node chosen for it.
func (h LifecycleHandler) attachedDisks(ctx context.Context, namespace string, vmbdas []v1alpha2.VirtualMachineBlockDeviceAttachment) ([]*v1alpha2.VirtualDisk, error) {
	var vds []*v1alpha2.VirtualDisk

	for _, vmbda := range vmbdas {
		if vmbda.Spec.BlockDeviceRef.Kind != v1alpha2.VMBDAObjectRefKindVirtualDisk {
			continue
		}

		vd, err := object.FetchObject(ctx, types.NamespacedName{Namespace: namespace, Name: vmbda.Spec.BlockDeviceRef.Name}, h.client, &v1alpha2.VirtualDisk{})
		if err != nil {
			return nil, err
		}

		if vd != nil {
			vds = append(vds, vd)
		}
	}

	return vds, nil
}

// lastDiskReadyAt returns when the last of the disks became ready: the Ready condition turns true
// once the storage of the disk is bound.
func lastDiskReadyAt(vds []*v1alpha2.VirtualDisk) time.Time {
	var readyAt time.Time

	for _, vd := range vds {
		ready, _ := conditions.GetCondition(vdcondition.ReadyType, vd.Status.Conditions)
		if ready.Status == metav1.ConditionTrue && ready.LastTransitionTime.After(readyAt) {
			readyAt = ready.LastTransitionTime.Time
		}
	}

	return readyAt
}

func (h LifecycleHandler) unappliedVolumeRequests(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) ([]string, error) {
	kvvm, err := object.FetchObject(
		ctx,
		types.NamespacedName{Namespace: vmop.GetNamespace(), Name: vmop.Spec.VirtualMachine},
		h.client,
		&virtv1.VirtualMachine{},
	)
	if err != nil {
		return nil, err
	}

	if kvvm == nil {
		return nil, nil
	}

	var names []string

	for _, vr := range kvvm.Status.VolumeRequests {
		switch {
		case vr.AddVolumeOptions != nil:
			names = append(names, vr.AddVolumeOptions.Name)
		case vr.RemoveVolumeOptions != nil:
			names = append(names, vr.RemoveVolumeOptions.Name)
		}
	}

	return names, nil
}

func (h LifecycleHandler) canExecute(vmop *v1alpha2.VirtualMachineOperation, vm *v1alpha2.VirtualMachine) bool {
	migrating, _ := conditions.GetCondition(vmcondition.TypeMigrating, vm.Status.Conditions)
	if migrating.Reason == vmcondition.ReasonReadyToMigrate.String() {
		return true
	}

	migratable, _ := conditions.GetCondition(vmcondition.TypeMigratable, vm.Status.Conditions)

	// A machine with no node to migrate to stays where it is until its placement rules or the nodes
	// change, so the operation is failed with that reason instead of waiting for the target pod to
	// time out. Two answers may be stale, and the scheduler keeps the last word for them.
	hasNoTarget := migratable.Status == metav1.ConditionFalse &&
		migratable.Reason == vmcondition.ReasonNoMigrationTarget.String() &&
		(isNodePlacementUpdate(vmop) || hasPodAffinityRules(vm))

	if migratable.Status == metav1.ConditionTrue || hasNoTarget {
		completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)

		waitingForReady := completed.Reason == vmopcondition.ReasonWaitingForVirtualMachineToBeReadyToMigrate.String()
		if waitingForReady && !completed.LastTransitionTime.IsZero() &&
			time.Since(completed.LastTransitionTime.Time) > waitForVMReadyToMigrateTimeout {
			vmop.Status.Phase = v1alpha2.VMOPPhaseFailed
			h.recorder.Event(vmop, corev1.EventTypeWarning, v1alpha2.ReasonErrVMOPFailed, "Timed out waiting for the VirtualMachine to become ready to migrate")
			conditions.SetCondition(
				conditions.NewConditionBuilder(vmopcondition.TypeCompleted).
					Generation(vmop.GetGeneration()).
					Reason(vmopcondition.ReasonOperationFailed).
					Status(metav1.ConditionFalse).
					Message("Timed out waiting for the VirtualMachine to become ready to migrate."),
				&vmop.Status.Conditions)

			return false
		}

		vmop.Status.Phase = v1alpha2.VMOPPhasePending
		conditions.SetCondition(
			conditions.NewConditionBuilder(vmopcondition.TypeCompleted).
				Generation(vmop.GetGeneration()).
				Reason(vmopcondition.ReasonWaitingForVirtualMachineToBeReadyToMigrate).
				Status(metav1.ConditionFalse),
			&vmop.Status.Conditions)

		return false
	}

	message := "VirtualMachine is not migratable, cannot be processed."
	if migratable.Message != "" {
		message += " " + migratable.Message
	}

	vmop.Status.Phase = v1alpha2.VMOPPhaseFailed
	conditions.SetCondition(
		conditions.NewConditionBuilder(vmopcondition.TypeCompleted).
			Generation(vmop.GetGeneration()).
			Reason(vmopcondition.ReasonOperationFailed).
			Status(metav1.ConditionFalse).
			Message(message),
		&vmop.Status.Conditions)

	return false
}

// isNodePlacementUpdate reports whether the operation applies changed placement rules. It is created
// once the instance has found a target under the new rules, while the condition of the
// VirtualMachine may still describe the old ones.
func isNodePlacementUpdate(vmop *v1alpha2.VirtualMachineOperation) bool {
	_, ok := vmop.GetAnnotations()[annotations.AnnVMOPWorkloadUpdateNodePlacementSum]
	return ok
}

// hasPodAffinityRules reports whether the target search depends on other pods. The search is
// repeated when nodes change, not when those pods leave, so a freed node may be missed for a while.
func hasPodAffinityRules(vm *v1alpha2.VirtualMachine) bool {
	affinity := vm.Spec.Affinity

	return affinity != nil &&
		(affinity.VirtualMachineAndPodAffinity != nil || affinity.VirtualMachineAndPodAntiAffinity != nil)
}

func (h LifecycleHandler) execute(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation, vm *v1alpha2.VirtualMachine) error {
	log := logger.FromContext(ctx)

	h.recordEvent(ctx, vmop, vm)

	err := h.migration.CreateMigration(ctx, vmop)
	if err != nil {
		return err
	}

	// The Operation is successfully executed.
	// Turn the phase to InProgress and set the send signal condition to true.
	{
		msg := fmt.Sprintf("Sent signal %q to VM without errors.", vmop.Spec.Type)
		log.Debug(msg)
		h.recorder.Event(vmop, corev1.EventTypeNormal, v1alpha2.ReasonVMOPInProgress, msg)
	}

	mig, err := h.migration.GetMigration(ctx, vmop)
	if mig == nil || err != nil {
		return err
	}

	reason, msg, err := h.getInProgressReasonAndMessage(ctx, mig)
	if err != nil {
		return err
	}

	vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
	if reason == vmopcondition.ReasonMigrationPending || reason == vmopcondition.ReasonWaitingForSyncSlot {
		vmop.Status.Phase = v1alpha2.VMOPPhasePending
	}

	progress := h.calculateMigrationProgress(vmop, mig, reason)
	vmop.Status.Progress = migrationprogress.FormatPercent(progress)

	conditions.SetCondition(
		conditions.NewConditionBuilder(vmopcondition.TypeCompleted).
			Generation(vmop.GetGeneration()).
			Reason(reason).
			Message(msg).
			Status(metav1.ConditionFalse),
		&vmop.Status.Conditions)
	conditions.SetCondition(
		conditions.NewConditionBuilder(vmopcondition.TypeSignalSent).
			Generation(vmop.GetGeneration()).
			Reason(vmopcondition.ReasonSignalSentSuccess).
			Status(metav1.ConditionTrue),
		&vmop.Status.Conditions)

	return nil
}

func (h LifecycleHandler) recordEvent(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation, vm *v1alpha2.VirtualMachine) {
	log := logger.FromContext(ctx)

	switch vmop.Spec.Type {
	case v1alpha2.VMOPTypeEvict:
		h.recorder.WithLogging(log).Event(
			vm,
			corev1.EventTypeNormal,
			v1alpha2.ReasonVMEvicted,
			"Evict initiated with VirtualMachineOperation",
		)
	case v1alpha2.VMOPTypeMigrate:
		h.recorder.WithLogging(log).Event(
			vm,
			corev1.EventTypeNormal,
			v1alpha2.ReasonVMMigrated,
			"Migrate initiated with VirtualMachineOperation",
		)
	}
}

func getMessageByMigrationFailedReason(mig *virtv1.VirtualMachineInstanceMigration) string {
	if mig == nil {
		return ""
	}

	cond, found := conditions.GetKVVMIMCondition(virtv1.VirtualMachineInstanceMigrationFailed, mig.Status.Conditions)

	if cond.Status == corev1.ConditionTrue && found {
		switch cond.Reason {
		case virtv1.VirtualMachineInstanceMigrationFailedReasonVMIDoesNotExist, virtv1.VirtualMachineInstanceMigrationFailedReasonVMIIsShutdown:
			return "VirtualMachine is stopped"
		default:
			return humanizeMigrationFailedMessage(cond.Message)
		}
	}

	return ""
}

func (h LifecycleHandler) getFailedReason(mig *virtv1.VirtualMachineInstanceMigration) vmopcondition.ReasonCompleted {
	if mig == nil {
		return vmopcondition.ReasonFailed
	}

	if mig.Status.MigrationState != nil {
		state := mig.Status.MigrationState
		if state.AbortRequested || state.AbortStatus == virtv1.MigrationAbortSucceeded {
			return vmopcondition.ReasonAborted
		}

		if isBlockDeviceStateCorrupted(state.FailureReason) {
			return vmopcondition.ReasonBlockDeviceStateCorrupted
		}

		if strings.Contains(strings.ToLower(state.FailureReason), "converg") || strings.Contains(strings.ToLower(state.FailureReason), "progress") {
			return vmopcondition.ReasonNotConverging
		}
	}

	if cond, found := conditions.GetKVVMIMCondition(virtv1.VirtualMachineInstanceMigrationFailed, mig.Status.Conditions); found {
		reason := strings.ToLower(cond.Reason + " " + cond.Message)
		if isBlockDeviceStateCorrupted(reason) {
			return vmopcondition.ReasonBlockDeviceStateCorrupted
		}

		if strings.Contains(reason, "schedul") || strings.Contains(reason, "unschedul") {
			return vmopcondition.ReasonTargetUnschedulable
		}

		if strings.Contains(reason, "csi") || strings.Contains(reason, "attach") || strings.Contains(reason, "volume") || strings.Contains(reason, "disk") {
			return vmopcondition.ReasonTargetDiskError
		}
	}

	return vmopcondition.ReasonFailed
}

func (h LifecycleHandler) getFailedMessage(reason vmopcondition.ReasonCompleted, mig *virtv1.VirtualMachineInstanceMigration) string {
	base := "Migration failed"

	switch reason {
	case vmopcondition.ReasonAborted:
		base = "Migration aborted"
	case vmopcondition.ReasonNotConverging:
		base = "Migration did not converge"
	case vmopcondition.ReasonTargetUnschedulable:
		base = "Migration failed: target pod is unschedulable"
	case vmopcondition.ReasonTargetDiskError:
		base = "Migration failed: target disk attach error"
	case vmopcondition.ReasonBlockDeviceStateCorrupted:
		base = "Migration failed: a block device of the virtual machine was left in a corrupted state by a previous failed migration, restart the VirtualMachine to make it migratable again"
	}

	if reason == vmopcondition.ReasonFailed && mig != nil && mig.Status.MigrationState != nil && isTargetNodeIncompatible(mig.Status.MigrationState.FailureReason) {
		base = messageTargetNodeIncompatible
	}

	if mig != nil && mig.Status.MigrationState != nil && mig.Status.MigrationState.FailureReason != "" {
		return fmt.Sprintf("%s: %s", base, mig.Status.MigrationState.FailureReason)
	}

	if msg := getMessageByMigrationFailedReason(mig); msg != "" {
		return fmt.Sprintf("%s: %s", base, msg)
	}

	return base
}

func (h LifecycleHandler) getInProgressReasonAndMessage(
	ctx context.Context,
	mig *virtv1.VirtualMachineInstanceMigration,
) (vmopcondition.ReasonCompleted, string, error) {
	reason := vmopcondition.ReasonSyncing
	message := messageSyncingSourceAndTarget

	switch mig.Status.Phase {
	case virtv1.MigrationPhaseUnset, virtv1.MigrationPending:
		reason = vmopcondition.ReasonMigrationPending
		message = messageMigrationPending

		if cond, found := conditions.GetKVVMIMCondition(virtv1.VirtualMachineInstanceMigrationConcurrencyLimitReached, mig.Status.Conditions); found && cond.Status == corev1.ConditionTrue {
			kvvmi, err := h.getMigrationVMI(ctx, mig)
			if err != nil {
				return reason, message, err
			}

			message = concurrencyLimitWaitMessage(cond.Reason, kvvmi)
		}
	case virtv1.MigrationScheduling:
		reason = vmopcondition.ReasonTargetScheduling
		message = messageTargetPodScheduling
	case virtv1.MigrationScheduled, virtv1.MigrationPreparingTarget:
		reason = vmopcondition.ReasonTargetPreparing
		message = messageTargetPodPreparing
	case virtv1.MigrationTargetReady, virtv1.MigrationWaitingForSync, virtv1.MigrationSynchronizing, virtv1.MigrationRunning:
		reason = vmopcondition.ReasonSyncing
		message = messageSyncingSourceAndTarget
	}

	pod, err := h.getTargetPod(ctx, mig)
	if err != nil {
		return "", "", err
	}

	if unschedulableMsg, isUnschedulable := getPodPendingUnschedulableMessage(pod); isUnschedulable {
		return vmopcondition.ReasonTargetUnschedulable, unschedulableMsg, nil
	}

	if diskErrMsg, hasDiskErr := h.getTargetPodDiskError(ctx, pod); hasDiskErr {
		return vmopcondition.ReasonTargetDiskError, fmt.Sprintf("Target pod has disk attach error: %s", diskErrMsg), nil
	}

	// Surface slot waits only after ruling out a broken target, and report them as a queue
	// wait: a prepared migration waiting for an active slot must not look like target
	// preparation, or the stall timeout would fail a healthy queued migration.
	if cond, found := conditions.GetKVVMIMCondition(virtv1.VirtualMachineInstanceMigrationConcurrencyLimitReached, mig.Status.Conditions); found &&
		cond.Status == corev1.ConditionTrue && isActiveSlotReason(cond.Reason) {
		kvvmi, err := h.getMigrationVMI(ctx, mig)
		if err != nil {
			return "", "", err
		}

		return vmopcondition.ReasonWaitingForSyncSlot, activeSlotWaitMessage(cond.Reason, kvvmi), nil
	}

	if mig.Status.MigrationState != nil {
		state := mig.Status.MigrationState
		if state.TargetNodeDomainReadyTimestamp != nil {
			reason = vmopcondition.ReasonTargetResumed
			message = messageTargetVMResumed
		}

		if state.Completed {
			reason = vmopcondition.ReasonSourceSuspended
			message = messageSourceVMSuspended
		}

		if details := formatMigrationDetails(mig, time.Now()); details != "" {
			message = fmt.Sprintf("%s. %s", message, details)
		}
	}

	return reason, message, nil
}

func formatMigrationDetails(mig *virtv1.VirtualMachineInstanceMigration, now time.Time) string {
	if mig == nil || mig.Status.MigrationState == nil || mig.Status.MigrationState.TransferStatus == nil {
		return ""
	}

	state := mig.Status.MigrationState
	status := state.TransferStatus
	parts := make([]string, 0, 7)

	if state.StartTimestamp != nil {
		elapsed := now.Sub(state.StartTimestamp.Time).Truncate(timeElapsedUpdateInterval)
		if elapsed < 0 {
			elapsed = 0
		}

		parts = append(parts, fmt.Sprintf("TimeElapsed:%ds", int64(elapsed.Seconds())))
	}

	if status.DataProcessedBytes != nil {
		parts = append(parts, fmt.Sprintf("DataProcessed:%dMiB", bytesToMiB(*status.DataProcessedBytes)))
	}

	if status.DataRemainingBytes != nil {
		parts = append(parts, fmt.Sprintf("DataRemaining:%dMiB", bytesToMiB(*status.DataRemainingBytes)))
	}

	if status.DataTotalBytes != nil {
		parts = append(parts, fmt.Sprintf("DataTotal:%dMiB", bytesToMiB(*status.DataTotalBytes)))
	}

	if status.Iteration != nil {
		parts = append(parts, fmt.Sprintf("Iteration:%d", *status.Iteration))
	}

	parts = append(parts, fmt.Sprintf("AutoConvergeThrottleSet:%t", status.AutoConvergeThrottle != nil))
	if status.AutoConvergeThrottle != nil {
		parts = append(parts, fmt.Sprintf("AutoConvergeThrottle:%d", *status.AutoConvergeThrottle))
	}

	if len(parts) == 0 {
		return ""
	}

	return strings.Join(parts, " ")
}

func bytesToMiB(value uint64) uint64 {
	return value / 1024 / 1024
}

func (h LifecycleHandler) calculateMigrationProgress(
	vmop *v1alpha2.VirtualMachineOperation,
	mig *virtv1.VirtualMachineInstanceMigration,
	reason vmopcondition.ReasonCompleted,
) int32 {
	switch reason {
	case vmopcondition.ReasonMigrationPending:
		return progressMigrationPending
	case vmopcondition.ReasonTargetScheduling:
		return progressTargetScheduling
	case vmopcondition.ReasonTargetUnschedulable:
		return progressTargetScheduling
	case vmopcondition.ReasonTargetPreparing:
		return progressTargetPreparing
	case vmopcondition.ReasonTargetDiskError:
		return progressTargetPreparing
	case vmopcondition.ReasonWaitingForSyncSlot:
		return progressWaitingForSyncSlot
	case vmopcondition.ReasonSyncing, vmopcondition.ReasonNotConverging:
		record := migrationprogress.BuildRecord(vmop, mig, time.Now())
		return h.progressStrategy.SyncProgress(record)
	case vmopcondition.ReasonSourceSuspended:
		h.forgetProgress(vmop)
		return progressSourceSuspended
	case vmopcondition.ReasonTargetResumed:
		h.forgetProgress(vmop)
		return progressTargetResumed
	case vmopcondition.ReasonMigrationCompleted:
		h.forgetProgress(vmop)
		return progressMigrationCompleted
	default:
		h.forgetProgress(vmop)

		if vmop != nil {
			return migrationprogress.ParsePercent(vmop.Status.Progress)
		}

		return 0
	}
}

func (h LifecycleHandler) getTargetPodDiskError(ctx context.Context, pod *corev1.Pod) (string, bool) {
	if pod == nil || !isContainerCreating(pod) || pod.DeletionTimestamp != nil {
		return "", false
	}

	eventList := &corev1.EventList{}

	err := h.client.List(ctx, eventList, &client.ListOptions{
		Namespace: pod.Namespace,
		FieldSelector: fields.SelectorFromSet(fields.Set{
			"involvedObject.name": pod.Name,
			"involvedObject.kind": "Pod",
		}),
	})
	if err != nil {
		return "", false
	}

	for _, e := range eventList.Items {
		if e.Type == corev1.EventTypeWarning && (e.Reason == reasonFailedAttachVolume || e.Reason == reasonFailedMount) {
			return fmt.Sprintf("%s: %s", e.Reason, e.Message), true
		}
	}

	return "", false
}

func (h LifecycleHandler) forgetProgress(vmop *v1alpha2.VirtualMachineOperation) {
	if h.progressStrategy == nil || vmop == nil {
		return
	}

	h.progressStrategy.Forget(vmop.UID)
}

// failureEventMessage returns the message of the failure event. The message of the condition is
// reused as is, and the generic wording is the fallback for the paths that leave it empty: an
// event without a cause sends the reader looking for one in the events of KubeVirt, where the
// nearest warning names the shutdown of the target pod rather than the reason for it.
func failureEventMessage(conditionMessage string) string {
	if conditionMessage == "" {
		return "The VirtualMachineOperation failed."
	}

	return conditionMessage
}

// isBlockDeviceStateCorrupted reports whether the libvirt failure text indicates a guest
// block device stuck in the "ejected" state. QEMU may leave a hotplugged CD-ROM backend
// ejected after an aborted migration; from then on every query-named-block-nodes call for
// the domain fails and only a restart of the virtual machine recovers it.
func isBlockDeviceStateCorrupted(failureText string) bool {
	return strings.Contains(strings.ToLower(failureText), "is ejected")
}

const messageTargetNodeIncompatible = "Migration failed: the target node does not support device features the virtual machine got on its current node, usually because the target node runs an older Linux kernel; run the same kernel version on all nodes, or restart the VirtualMachine so that it starts with the features of the node it runs on"

// isTargetNodeIncompatible reports whether the target refused the device state of the guest
// because it does not support features the guest negotiated on the source node. The guest
// negotiates virtio features with the tap and vhost-net of the node it starts on, so a guest
// started on a node with a newer kernel cannot move to one with an older kernel.
func isTargetNodeIncompatible(failureText string) bool {
	return strings.Contains(strings.ToLower(failureText), "unsupported. allowed features")
}

func humanizeMigrationFailedMessage(message string) string {
	if strings.Contains(message, "unschedulable target pod") && strings.Contains(message, "timeout period expiration") {
		return "No available nodes were found to place the target VM within the timeout period"
	}

	return message
}

// getMigrationVMI returns the internal virtual machine instance the migration
// belongs to, or nil when it does not exist.
func (h LifecycleHandler) getMigrationVMI(ctx context.Context, mig *virtv1.VirtualMachineInstanceMigration) (*virtv1.VirtualMachineInstance, error) {
	if mig == nil || mig.Spec.VMIName == "" {
		return nil, nil
	}

	var kvvmi virtv1.VirtualMachineInstance

	err := h.client.Get(ctx, types.NamespacedName{Namespace: mig.Namespace, Name: mig.Spec.VMIName}, &kvvmi)
	if err != nil {
		return nil, client.IgnoreNotFound(err)
	}

	return &kvvmi, nil
}

func isActiveSlotReason(reason string) bool {
	switch reason {
	case reasonActiveOutboundNodeMigrationLimitReached, reasonActiveInboundNodeMigrationLimitReached,
		reasonActiveNodeMigrationLimitReached, reasonActiveClusterMigrationLimitReached:
		return true
	default:
		return false
	}
}

func activeSlotWaitMessage(reason string, kvvmi *virtv1.VirtualMachineInstance) string {
	var source, target string
	if kvvmi != nil && kvvmi.Status.MigrationState != nil {
		source, target = kvvmi.Status.MigrationState.SourceNode, kvvmi.Status.MigrationState.TargetNode
	}

	switch {
	case reason == reasonActiveClusterMigrationLimitReached:
		return messageActiveClusterSlot
	case reason == reasonActiveOutboundNodeMigrationLimitReached && source != "":
		return fmt.Sprintf(messageActiveOutboundSlotFmt, source)
	case reason == reasonActiveInboundNodeMigrationLimitReached && target != "":
		return fmt.Sprintf(messageActiveInboundSlotFmt, target)
	case reason == reasonActiveNodeMigrationLimitReached && source != "" && target != "":
		return fmt.Sprintf(messageActiveNodeSlotFmt, source, target)
	default:
		return messageActiveSlot
	}
}

func concurrencyLimitWaitMessage(condReason string, kvvmi *virtv1.VirtualMachineInstance) string {
	switch condReason {
	case virtv1.VirtualMachineInstanceMigrationConcurrencyLimitReachedReasonCluster:
		return messageClusterMigrationLimitReached
	case virtv1.VirtualMachineInstanceMigrationConcurrencyLimitReachedReasonOutboundNode:
		if kvvmi != nil && kvvmi.Status.NodeName != "" {
			return fmt.Sprintf(messageOutboundNodeMigrationLimitReachedFmt, kvvmi.Status.NodeName)
		}

		return messageOutboundNodeMigrationLimitReached
	default:
		return messageMigrationLimitReached
	}
}

func (h LifecycleHandler) getTargetPod(ctx context.Context, mig *virtv1.VirtualMachineInstanceMigration) (*corev1.Pod, error) {
	selector, err := metav1.LabelSelectorAsSelector(&metav1.LabelSelector{
		MatchLabels: map[string]string{
			virtv1.AppLabel:          "virt-launcher",
			virtv1.MigrationJobLabel: string(mig.UID),
		},
	})
	if err != nil {
		return nil, err
	}

	pods := &corev1.PodList{}

	err = h.client.List(ctx, pods, client.InNamespace(mig.Namespace), client.MatchingLabelsSelector{Selector: selector})
	if err != nil {
		return nil, err
	}

	if len(pods.Items) > 0 {
		return &pods.Items[0], nil
	}

	return nil, nil
}

func isContainerCreating(pod *corev1.Pod) bool {
	if pod == nil || pod.Status.Phase != corev1.PodPending {
		return false
	}

	for _, cs := range pod.Status.ContainerStatuses {
		if cs.State.Waiting != nil && cs.State.Waiting.Reason == "ContainerCreating" {
			return true
		}
	}

	return false
}

func (h *LifecycleHandler) checkMigrationNetwork(ctx context.Context, vm *v1alpha2.VirtualMachine) (string, bool) {
	nodeName := vm.Status.Node
	if nodeName == "" {
		return "Virtual machine is not scheduled to any node", false
	}

	var node corev1.Node
	if err := h.client.Get(ctx, client.ObjectKey{Name: nodeName}, &node); err != nil {
		return fmt.Sprintf("failed to get source node %q: %v", nodeName, err), false
	}

	if node.Annotations[annotations.AnnMigrationIface] == "" {
		return fmt.Sprintf(
			"source node %q has no dedicated migration interface for network %q",
			nodeName, h.systemNetworkName,
		), false
	}

	return "", true
}

func getPodPendingUnschedulableMessage(pod *corev1.Pod) (string, bool) {
	if pod == nil {
		return "", false
	}

	if pod.Status.Phase != corev1.PodPending || pod.DeletionTimestamp != nil {
		return "", false
	}

	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse && condition.Reason == corev1.PodReasonUnschedulable {
			return fmt.Sprintf("Target pod %q is unschedulable", pod.Namespace+"/"+pod.Name), true
		}
	}

	return "", false
}
