/*
Copyright 2024 Flant JSC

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
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/component-base/featuregate"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common"
	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	kvvmutil "github.com/deckhouse/virtualization-controller/pkg/common/kvvm"
	"github.com/deckhouse/virtualization-controller/pkg/common/network"
	"github.com/deckhouse/virtualization-controller/pkg/common/object"
	"github.com/deckhouse/virtualization-controller/pkg/common/patch"
	sizingpolicy "github.com/deckhouse/virtualization-controller/pkg/common/sizing_policy"
	vmutil "github.com/deckhouse/virtualization-controller/pkg/common/vm"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/kvbuilder"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service/inplaceresize"
	"github.com/deckhouse/virtualization-controller/pkg/controller/vm/internal/state"
	"github.com/deckhouse/virtualization-controller/pkg/controller/vmchange"
	"github.com/deckhouse/virtualization-controller/pkg/dvcr"
	"github.com/deckhouse/virtualization-controller/pkg/eventrecord"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
)

const nameSyncKvvmHandler = "SyncKvvmHandler"

// emptyNetworksSpec is the networks-spec annotation value of a pod with no additional networks.
const emptyNetworksSpec = "[]"

var (
	errWaitForNetworkReady = errors.New("wait for SDN to configure network interfaces on the pod")
	errWaitForVMITeardown  = errors.New("wait for the previous virtual machine instance to terminate")
)

type syncVolumesService interface {
	SyncVolumes(ctx context.Context, s state.VirtualMachineState, restartRequired bool) (reconcile.Result, error)
}

func NewSyncKvvmHandler(
	dvcrSettings *dvcr.Settings,
	client client.Client,
	recorder eventrecord.EventRecorderLogger,
	featureGate featuregate.FeatureGate,
	syncVolumesService syncVolumesService,
) *SyncKvvmHandler {
	return &SyncKvvmHandler{
		dvcrSettings:       dvcrSettings,
		client:             client,
		apiReader:          client,
		recorder:           recorder,
		featureGate:        featureGate,
		syncVolumesService: syncVolumesService,
		inplaceResize:      inplaceresize.New(featureGate, client),
	}
}

type SyncKvvmHandler struct {
	client             client.Client
	apiReader          client.Reader
	recorder           eventrecord.EventRecorderLogger
	dvcrSettings       *dvcr.Settings
	featureGate        featuregate.FeatureGate
	syncVolumesService syncVolumesService
	inplaceResize      *inplaceresize.Service
}

// WithAPIReader verifies launcher termination without relying on the informer cache.
func (h *SyncKvvmHandler) WithAPIReader(reader client.Reader) *SyncKvvmHandler {
	h.apiReader = reader
	return h
}

func (h *SyncKvvmHandler) Handle(ctx context.Context, s state.VirtualMachineState) (reconcile.Result, error) {
	log, ctx := logger.GetHandlerContext(ctx, nameSyncKvvmHandler)

	if s.VirtualMachine().IsEmpty() {
		return reconcile.Result{}, nil
	}

	current := s.VirtualMachine().Current()
	changed := s.VirtualMachine().Changed()

	cbConfApplied := conditions.NewConditionBuilder(vmcondition.TypeConfigurationApplied).
		Generation(current.GetGeneration()).
		Status(metav1.ConditionUnknown).
		Reason(conditions.ReasonUnknown)

	cbAwaitingRestart := conditions.NewConditionBuilder(vmcondition.TypeAwaitingRestartToApplyConfiguration).
		Generation(current.GetGeneration()).
		Status(metav1.ConditionFalse).
		Reason(vmcondition.ReasonNoRestartRequired)

	defer func() {
		switch changed.Status.Phase {
		case v1alpha2.MachinePending, v1alpha2.MachineStarting, v1alpha2.MachineStopped:
			conditions.RemoveCondition(vmcondition.TypeConfigurationApplied, &changed.Status.Conditions)
			conditions.RemoveCondition(vmcondition.TypeAwaitingRestartToApplyConfiguration, &changed.Status.Conditions)

		default:
			if cbConfApplied.Condition().Status == metav1.ConditionFalse {
				conditions.SetCondition(cbConfApplied, &changed.Status.Conditions)
			} else {
				conditions.RemoveCondition(vmcondition.TypeConfigurationApplied, &changed.Status.Conditions)
			}

			if cbAwaitingRestart.Condition().Status == metav1.ConditionTrue {
				conditions.SetCondition(cbAwaitingRestart, &changed.Status.Conditions)
			} else {
				conditions.RemoveCondition(vmcondition.TypeAwaitingRestartToApplyConfiguration, &changed.Status.Conditions)
			}
		}
	}()

	if isDeletion(current) {
		return reconcile.Result{}, nil
	}

	// The KVVM of a VM that moves to a peer cluster is kept as the move set it: synchronizing it would
	// restart the guest here after it has left, and creating one while it is not seen would start a second
	// guest here.
	movingKVVM, err := s.KVVM(ctx)
	if err != nil {
		return reconcile.Result{}, err
	}

	if _, moved := peerMigrationInProgress(current, movingKVVM); moved {
		return reconcile.Result{}, nil
	}

	receiver, decided, err := loadMigrationReceiver(ctx, h.client, current)
	if err != nil {
		return reconcile.Result{}, err
	}
	// A KVVM built now could start a VM that is still to receive its guest, with blank disks.
	if !decided {
		return reconcile.Result{RequeueAfter: migrationReceiverUndecidedDelay}, nil
	}

	receivingKVVM, err := s.KVVM(ctx)
	if err != nil {
		return reconcile.Result{}, err
	}

	if receiver != nil || isReceivingKVVM(receivingKVVM) {
		synced, err := h.syncMigrationReceiver(ctx, s, receiver)
		if err != nil || !synced {
			return reconcile.Result{RequeueAfter: migrationReceiverRequeueDelay}, err
		}
	}

	kvvm, err := s.KVVM(ctx)
	if err != nil {
		cbConfApplied.
			Status(metav1.ConditionFalse).
			Reason(vmcondition.ReasonConfigurationNotApplied).
			Message(service.CapitalizeFirstLetter(err.Error()) + ".")

		return reconcile.Result{}, err
	}

	class, err := s.Class(ctx)
	if err != nil {
		return reconcile.Result{}, err
	}

	// 1. Set RestartAwaitingChanges.
	var (
		lastAppliedSpec *v1alpha2.VirtualMachineSpec
		kvvmi           *virtv1.VirtualMachineInstance
		changes         vmchange.SpecChanges
		allChanges      vmchange.SpecChanges
		classChanged    bool
	)
	// A copy with "Auto" coreFraction resolved to its effective percentage, so change
	// detection and quota math run on a concrete value. The original VM (and its
	// persisted spec) is untouched — the user-facing coreFraction stays "Auto".
	resolved := resolveCoreFraction(current, class)

	var cpuHeld bool

	if kvvm != nil {
		lastAppliedSpec = h.loadLastAppliedSpec(current, kvvm)
		lastClassAppliedSpec := h.loadClassLastAppliedSpec(class, kvvm)

		kvvmi, err = s.KVVMI(ctx)
		if err != nil {
			return reconcile.Result{}, err
		}

		resolved, cpuHeld = holdPendingCPU(resolved, lastAppliedSpec, kvvmi)

		changes = h.detectSpecChanges(ctx, kvvm, &resolved.Spec, lastAppliedSpec)
		if !changes.IsEmpty() {
			nonHotpluggableVolumes := nonHotpluggableVolumeRefs(kvvmi)

			changes.UpgradeBlockDeviceChangesToRestartMatching(func(change vmchange.FieldChange) bool {
				return blockDeviceChangeTouchesRefs(change, nonHotpluggableVolumes)
			})
			// Require restart for CPU and memory changes if VM is non migratable. An autoscaler step
			// never asks for one: the node applies it in place once it has room.
			switch {
			case autoscaledChanges(current, &changes):
			case h.isVMNonMigratable(current):
				changes.UpgradeHotplugComputeChangesToRestart()
			default:
				quotaMessage, insufficientQuota, quotaErr := h.hasInsufficientHotplugMigrationQuota(ctx, resolved, changes)
				if quotaErr != nil {
					err = fmt.Errorf("failed to check project quota for hotplug migration: %w", quotaErr)
					cbConfApplied.
						Status(metav1.ConditionFalse).
						Reason(vmcondition.ReasonConfigurationNotApplied).
						Message(service.CapitalizeFirstLetter(err.Error()) + ".")

					return reconcile.Result{}, err
				}

				if insufficientQuota {
					changes.UpgradeHotplugComputeChangesToRestartWithMessage(quotaMessage)
				}
			}

			allChanges.Add(changes.GetAll()...)
		}

		if class != nil {
			classChanges := h.detectClassSpecChanges(ctx, &class.Spec, lastClassAppliedSpec)
			if !classChanges.IsEmpty() {
				allChanges.Add(classChanges.GetAll()...)
				classChanged = classChanges.IsDisruptive()
			}
		}
	}

	if kvvm == nil || changes.IsEmpty() {
		changed.Status.RestartAwaitingChanges = nil
	} else {
		changed.Status.RestartAwaitingChanges, err = changes.ConvertPendingRestartChanges()
		if err != nil {
			err = fmt.Errorf("failed to generate pending configuration changes: %w", err)
			cbConfApplied.
				Status(metav1.ConditionFalse).
				Reason(vmcondition.ReasonConfigurationNotApplied).
				Message(service.CapitalizeFirstLetter(err.Error()) + ".")

			return reconcile.Result{}, err
		}
	}

	// Main handover can proceed while dependencies of the next configuration are unavailable.
	waitingForDependencies := h.isWaiting(changed)
	if lastAppliedSpec != nil && (waitingForDependencies || allChanges.IsDisruptive()) {
		if err := h.syncRunningMainInterface(ctx, s, kvvmi, lastAppliedSpec.Networks); err != nil {
			return reconcile.Result{}, fmt.Errorf("sync the Main network: %w", err)
		}
	}

	// 2. Wait if dependent resources are not ready yet.
	if waitingForDependencies {
		cbConfApplied.
			Status(metav1.ConditionFalse).
			Reason(vmcondition.ReasonConfigurationNotApplied).
			Message(
				"Waiting for the dependent resources. Be careful restarting the virtual machine: " +
					"the virtual machine cannot be restarted immediately to apply pending configuration changes " +
					"as it is awaiting the availability of dependent resources.",
			)

		return reconcile.Result{RequeueAfter: time.Minute}, nil
	}

	var errs error

	// 3. Create or update KVVM.
	synced, kvvmSyncErr := h.syncKVVM(ctx, s, allChanges)
	waitForNetwork := errors.Is(kvvmSyncErr, errWaitForNetworkReady)
	waitForMainIPAddress := errors.Is(kvvmSyncErr, network.ErrMainIPAddressNotReady)

	waitForVMITeardown := errors.Is(kvvmSyncErr, errWaitForVMITeardown)
	if kvvmSyncErr != nil && !waitForNetwork && !waitForMainIPAddress && !waitForVMITeardown {
		errs = errors.Join(errs, fmt.Errorf("failed to sync the internal virtual machine: %w", kvvmSyncErr))
	}

	if synced {
		// 3.1. Changes are applied, consider current spec as last applied.
		changed.Status.RestartAwaitingChanges = nil
	}

	kvvmi, err = s.KVVMI(ctx)
	if err != nil {
		return reconcile.Result{}, err
	}

	hotplug, err := h.observeHotplug(ctx, s, current, kvvmi)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("observe the pending CPU and memory changes: %w", err)
	}

	if cpuHeld && hotplug != nil {
		hotplug.message += " The newer CPU changes wait until these are applied."
	}

	// 4. Set ConfigurationApplied condition.
	switch {
	case waitForNetwork:
		cbConfApplied.
			Status(metav1.ConditionFalse).
			Reason(vmcondition.ReasonConfigurationNotApplied).
			Message("Waiting for SDN to configure network interfaces.")
	case waitForMainIPAddress:
		cbConfApplied.
			Status(metav1.ConditionFalse).
			Reason(vmcondition.ReasonConfigurationNotApplied).
			Message("Waiting for the IPAddress of the Main network to become ready.")
	case waitForVMITeardown:
		cbConfApplied.
			Status(metav1.ConditionFalse).
			Reason(vmcondition.ReasonConfigurationNotApplied).
			Message("Waiting for the previous virtual machine instance to terminate.")
	case kvvmSyncErr != nil:
		h.recorder.Event(current, corev1.EventTypeWarning, v1alpha2.ReasonErrVmNotSynced, kvvmSyncErr.Error())
		cbConfApplied.
			Status(metav1.ConditionFalse).
			Reason(vmcondition.ReasonConfigurationNotApplied).
			Message(service.CapitalizeFirstLetter(kvvmSyncErr.Error()) + ".")
	case len(changed.Status.RestartAwaitingChanges) > 0:
		h.recorder.Event(current, corev1.EventTypeNormal, v1alpha2.ReasonErrRestartAwaitingChanges, "The virtual machine configuration successfully synced")
		cbConfApplied.
			Status(metav1.ConditionFalse).
			Reason(vmcondition.ReasonConfigurationNotApplied).
			Message("Waiting for the user to restart in order to apply the configuration changes.")

		restartMessages := changes.GetRestartMessages()

		additionalMessage := ""
		if len(restartMessages) > 0 {
			additionalMessage = strings.Join(restartMessages, " ")
		}

		cbAwaitingRestart.
			Status(metav1.ConditionTrue).
			Reason(vmcondition.ReasonChangesPendingRestart).
			Message("Waiting for the user to restart in order to apply the configuration changes. " + additionalMessage)
	case classChanged:
		h.recorder.Event(current, corev1.EventTypeNormal, v1alpha2.ReasonErrRestartAwaitingChanges, "Restart required to propagate changes from the vmclass spec")
		cbConfApplied.
			Status(metav1.ConditionFalse).
			Reason(vmcondition.ReasonConfigurationNotApplied).
			Message("VirtualMachineClass.spec has been modified. Waiting for the user to restart in order to apply the configuration changes.")
		cbAwaitingRestart.
			Status(metav1.ConditionTrue).
			Reason(vmcondition.ReasonChangesPendingRestart).
			Message("VirtualMachineClass.spec has been modified. Waiting for the user to restart in order to apply the configuration changes.")
	case hotplug != nil && hotplug.restartRequired:
		h.recorder.Event(current, hotplug.eventType(), hotplug.eventReason(), hotplug.eventMessage())
		cbConfApplied.Status(metav1.ConditionFalse).Reason(vmcondition.ReasonConfigurationNotApplied).Message(hotplug.message)
		cbAwaitingRestart.Status(metav1.ConditionTrue).Reason(vmcondition.ReasonChangesPendingRestart).Message(hotplug.message)

		if len(changed.Status.RestartAwaitingChanges) == 0 {
			pending, convErr := hotplugRestartAwaitingChanges(hotplug, current)
			if convErr != nil {
				return reconcile.Result{}, fmt.Errorf("list the pending CPU and memory changes: %w", convErr)
			}

			changed.Status.RestartAwaitingChanges = pending
		}
	case hotplug != nil:
		h.recorder.Event(current, hotplug.eventType(), hotplug.eventReason(), hotplug.eventMessage())
		cbConfApplied.Status(metav1.ConditionFalse).Reason(vmcondition.ReasonConfigurationNotApplied).Message(hotplug.message)
	case synced:
		h.recorder.Event(current, corev1.EventTypeNormal, v1alpha2.ReasonErrVmSynced, "The virtual machine configuration successfully synced")
		cbConfApplied.Status(metav1.ConditionTrue).Reason(vmcondition.ReasonConfigurationApplied)
	default:
		log.Error("Unexpected case during kvvm sync, please report a bug")
	}

	// 5. Set RestartRequired from KVVM condition.
	if cbAwaitingRestart.Condition().Status == metav1.ConditionFalse && kvvm != nil {
		// The check for StateChangeRequests is added to ignore the RestartRequired condition when it is set while
		// the virtual machine is in the process of rebooting.
		cond, _ := conditions.GetKVVMCondition(virtv1.VirtualMachineRestartRequired, kvvm.Status.Conditions)
		if cond.Status == corev1.ConditionTrue && len(kvvm.Status.StateChangeRequests) == 0 {
			msg := "Please restart the virtual machine to synchronize its configuration."
			// Log only on transition: the condition is latched until restart, so
			// logging every reconcile would spam.
			prev, _ := conditions.GetCondition(vmcondition.TypeAwaitingRestartToApplyConfiguration, current.Status.Conditions)
			if prev.Status != metav1.ConditionTrue || prev.Reason != vmcondition.ReasonUnexpectedState.String() {
				log.Info(msg, "kvvmRestartRequiredReason", cond.Reason, "kvvmRestartRequiredMessage", cond.Message)
			}

			cbAwaitingRestart.
				Status(metav1.ConditionTrue).
				Reason(vmcondition.ReasonUnexpectedState).
				Message(msg)
		}
	}

	// 6. Sync migrating volumes if needed.
	result, migrateVolumesErr := h.syncVolumesService.SyncVolumes(ctx, s, cbAwaitingRestart.Condition().Status == metav1.ConditionTrue)
	if migrateVolumesErr != nil {
		errs = errors.Join(errs, fmt.Errorf("failed to sync migrating volumes: %w", migrateVolumesErr))
	}

	if (waitForNetwork || waitForMainIPAddress || waitForVMITeardown) && result.RequeueAfter == 0 {
		result.RequeueAfter = 5 * time.Second
	}

	return result, errs
}

func (h *SyncKvvmHandler) Name() string {
	return nameSyncKvvmHandler
}

func (h *SyncKvvmHandler) isWaiting(vm *v1alpha2.VirtualMachine) bool {
	return !virtualMachineDependenciesAreReady(vm)
}

func (h *SyncKvvmHandler) syncKVVM(ctx context.Context, s state.VirtualMachineState, allChanges vmchange.SpecChanges) (bool, error) {
	if s.VirtualMachine().IsEmpty() {
		return false, fmt.Errorf("the virtual machine is empty, please report a bug")
	}

	kvvm, err := s.KVVM(ctx)
	if err != nil {
		return false, fmt.Errorf("find the internal virtual machine: %w", err)
	}

	if kvvm == nil {
		err = h.createKVVM(ctx, s)
		if err != nil {
			return false, fmt.Errorf("create the internal virtual machine: %w", err)
		}

		return true, nil
	}

	kvvmi, err := s.KVVMI(ctx)
	if err != nil {
		return false, fmt.Errorf("find the internal virtual machine instance: %w", err)
	}

	pod, err := s.Pod(ctx)
	if err != nil {
		return false, fmt.Errorf("find the virtual machine pod: %w", err)
	}

	switch {
	// This workaround is required due to a bug in the KVVM workflow.
	// When a KVVM is created with conflicting placement rules and cannot be scheduled,
	// it remains unschedulable even if these rules are changed or removed.
	case h.isVMUnschedulable(s.VirtualMachine().Current(), kvvm) && h.isPlacementPolicyChanged(allChanges):
		err := h.updateKVVM(ctx, s)
		if err != nil {
			return false, fmt.Errorf("failed to update internal virtual machine: %w", err)
		}

		err = object.DeleteObject(ctx, h.client, pod)
		if err != nil {
			return false, fmt.Errorf("failed to delete the internal virtual machine instance's pod: %w", err)
		}

		return true, nil
	// Wait for the deleting instance of a KVVM that is not going to start: otherwise KubeVirt reports
	// WaitingForVolumeBinding for a not yet bound PVC, the Stopped VM flips to Pending and Start is rejected.
	case kvvmi != nil && kvvmi.DeletionTimestamp != nil && !isKVVMStartExpected(kvvm):
		if allChanges.IsEmpty() {
			return true, nil
		}

		return false, errWaitForVMITeardown
	case h.isVMStopped(s.VirtualMachine().Current(), kvvm, kvvmi, pod):
		// KVVM should be updated when VM become stopped.
		// It is safe to update KVVM at this point in general and also all related resources
		// can be changed during the restoration process: e.g. VirtualDisks, VMIPs, etc.
		// For example, the PVC of the VirtualDisk will be changed,
		//  and the volume with this PVC must be updated in the KVVM specification.
		err := h.updateKVVM(ctx, s)
		if err != nil {
			return false, fmt.Errorf("update internal virtual machine in 'Stopped' state: %w", err)
		}

		return true, nil
	case h.hasNoneDisruptiveChanges(s.VirtualMachine().Current(), kvvm, kvvmi, allChanges):
		// No need to wait, apply changes to KVVM immediately.
		err = h.applyVMChangesToKVVM(ctx, s, allChanges)
		if err != nil {
			return false, fmt.Errorf("apply changes to the internal virtual machine: %w", err)
		}

		return true, nil
	case allChanges.IsEmpty():
		// The spec is unchanged, but the sdn module may have taken over the Main
		// address since: nothing else would write that into the internal virtual machine.
		kvvmPatched, err := h.addMainInterfaceSpec(ctx, s, kvvm)
		if err != nil {
			return false, fmt.Errorf("sync the Main interface spec: %w", err)
		}

		if kvvmPatched {
			return true, nil
		}

		outOfSync, err := h.networksOutOfSync(ctx, s, kvvm)
		if err != nil {
			return false, fmt.Errorf("check network sync: %w", err)
		}

		if outOfSync {
			if err := h.applyNetworkReadinessSync(ctx, s); err != nil {
				return false, fmt.Errorf("apply network readiness sync: %w", err)
			}
		}
		// The new instance is made from the template: drop the CPU features and the PCI claim names
		// kept for the old one.
		if kvbuilder.IsRestartRequested(kvvm) && (kvbuilder.HasArchCapabilitiesCPUFeatures(kvvm) || kvbuilder.HasLegacyPCIClaims(kvvm)) {
			if err := h.updateKVVM(ctx, s); err != nil {
				return false, fmt.Errorf("update the internal virtual machine before a restart: %w", err)
			}
		}
		// Attaching a block device does not change the VirtualMachine spec, so a hotplug volume
		// that fell out of the internal virtual machine would never be rewritten back: without
		// it the instance and its virtual machine stay apart and the VM cannot migrate at all.
		if hotplugVolumesOutOfSync(kvvm, kvvmi) {
			if err := h.updateKVVM(ctx, s); err != nil {
				return false, fmt.Errorf("restore hotplug volumes of the internal virtual machine: %w", err)
			}
		}

		return true, nil
	default:
		// Delay changes propagation to KVVM until user restarts VM.
		return false, nil
	}
}

// createKVVM constructs and creates new KubeVirt VirtualMachine based on d8 VirtualMachine spec.
func (h *SyncKvvmHandler) createKVVM(ctx context.Context, s state.VirtualMachineState) error {
	log := logger.FromContext(ctx)

	if s.VirtualMachine().IsEmpty() {
		return fmt.Errorf("the virtual machine is empty, please report a bug")
	}

	kvvm, err := MakeKVVMFromVMSpec(ctx, s)
	if err != nil {
		return fmt.Errorf("failed to make the internal virtual machine: %w", err)
	}

	// Restore the pre-restore power state captured by EnterMaintenance onto the freshly (re)created KVVM.
	// "Running" is turned into the regular start-request annotation so the existing power-state machinery
	// starts the VM and retries on a failed first boot. "Stopped" must override the implicit RunStrategy=Always
	// that AlwaysOnUnlessStoppedManually gets on create, to honor the "unless stopped manually" contract.
	changed := s.VirtualMachine().Changed()
	switch changed.GetAnnotations()[annotations.AnnVMRestorePowerState] {
	case string(v1alpha2.MachineRunning):
		annotations.AddAnnotation(kvvm, annotations.AnnVMStartRequested, "true")
	case string(v1alpha2.MachineStopped):
		if changed.Spec.RunPolicy == v1alpha2.AlwaysOnUnlessStoppedManually {
			runStrategy := virtv1.RunStrategyManual
			kvvm.Spec.RunStrategy = &runStrategy
		}
	}

	err = h.client.Create(ctx, kvvm)
	if err != nil {
		if k8serrors.IsAlreadyExists(err) {
			log.Warn("The KubeVirt VM already exists", "name", kvvm.Name)
			delete(changed.Annotations, annotations.AnnVMRestorePowerState)

			return nil
		}

		return fmt.Errorf("failed to create the internal virtual machine: %w", err)
	}

	// Clear the one-shot restore intent only once the KVVM actually exists. Doing it before Create would
	// persist the removal (metadata patch runs regardless of handler errors) even on a failed Create, so a
	// retry would lose the intent and bring the VM up in the wrong power state.
	delete(changed.Annotations, annotations.AnnVMRestorePowerState)

	log.Info("Created new KubeVirt VM", "name", kvvm.Name)
	log.Debug("Created new KubeVirt VM", "name", kvvm.Name, "kvvm", kvvm)

	return nil
}

// updateKVVM constructs and creates new KubeVirt VirtualMachine based on d8 VirtualMachine spec.
func (h *SyncKvvmHandler) updateKVVM(ctx context.Context, s state.VirtualMachineState) error {
	log := logger.FromContext(ctx)

	if s.VirtualMachine().IsEmpty() {
		return fmt.Errorf("the virtual machine is empty, please report a bug")
	}

	newKVVM, err := MakeKVVMFromVMSpec(ctx, s)
	if err != nil {
		return fmt.Errorf("update internal virtual machine: make kvvm from the virtual machine spec: %w", err)
	}

	currentKVVM, err := s.KVVM(ctx)
	if err != nil {
		return fmt.Errorf("get current kvvm: %w", err)
	}

	// Check for changes to skip unneeded updated.
	isChanged := IsKVVMChanged(currentKVVM, newKVVM)

	if isChanged {
		// Update can't handle proper reset of memory fields, so patch-after-update:
		// (1) make memory copy, (2) reset memory in newKVVM and (3) patch memory field after update.
		domainMemory := saveKVVMDomainMemoryForPatching(currentKVVM, newKVVM)
		if domainMemory != nil {
			newKVVM.Spec.Template.Spec.Domain.Memory = currentKVVM.Spec.Template.Spec.Domain.Memory
		}

		if err = h.client.Update(ctx, newKVVM); err != nil {
			return fmt.Errorf("update internal virtual machine: %w", err)
		}

		log.Info("Update internal virtual machine done", "name", newKVVM.Name)
		log.Debug("Update internal virtual machine done", "name", newKVVM.Name, "kvvm", newKVVM)

		if domainMemory != nil {
			jsonPatch := patch.JSONPatch{}
			// Removing memory.maxGuest is not enough, replace memory.guest is needed to pass the vm-validator webhook.
			jsonPatch.Append(
				patch.WithRemove("/spec/template/spec/domain/memory/maxGuest"),
				patch.WithReplace("/spec/template/spec/domain/memory/guest", domainMemory.Guest.String()),
			)

			patchBytes, err := jsonPatch.Bytes()
			if err != nil {
				return fmt.Errorf("prepare json patch for internal virtual machine: %w", err)
			}

			if err = h.client.Patch(ctx, newKVVM, client.RawPatch(types.JSONPatchType, patchBytes)); err != nil {
				return fmt.Errorf("patch internal virtual machine before update: %w", err)
			}
		}
	} else {
		log.Debug("Update internal virtual machine is not needed", "name", newKVVM.Name, "kvvm", newKVVM)
	}

	return nil
}

// saveKVVMDomainMemoryForPatching returns copy of domain memory if maxGuest becomes 0.
//
// Note: maxGuest=0 is an invalid value for the vm-validator webhook,
// kvbuilder sets maxGuest to 0 to indicate that KVVM needs to be patched
// to clear maxGuest value: it is not possible to clear the value with the Update
// once it was set previously.
func saveKVVMDomainMemoryForPatching(prevKVVM, newKVVM *virtv1.VirtualMachine) *virtv1.Memory {
	prevMemory := prevKVVM.Spec.Template.Spec.Domain.Memory

	newMemory := newKVVM.Spec.Template.Spec.Domain.Memory
	if newMemory != nil && newMemory.MaxGuest != nil && newMemory.MaxGuest.IsZero() &&
		prevMemory != nil && prevMemory.MaxGuest != nil && !prevMemory.MaxGuest.IsZero() {
		return newMemory.DeepCopy()
	}

	return nil
}

func MakeKVVMFromVMSpec(ctx context.Context, s state.VirtualMachineState) (*virtv1.VirtualMachine, error) {
	if s.VirtualMachine().IsEmpty() {
		return nil, nil
	}

	current := s.VirtualMachine().Current()
	kvvmName := object.NamespacedName(current)

	kvvmOpts := kvbuilder.DefaultOptions(current)

	kvvm, err := s.KVVM(ctx)
	if err != nil {
		return nil, err
	}

	var kvvmBuilder *kvbuilder.KVVM
	if kvvm == nil {
		kvvmBuilder = kvbuilder.NewEmptyKVVM(kvvmName, kvvmOpts)
	} else {
		kvvmBuilder = kvbuilder.NewKVVM(kvvm.DeepCopy(), kvvmOpts)
	}

	bdState := NewBlockDeviceState(s)

	err = bdState.Reload(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to reload blockdevice state for the virtual machine: %w", err)
	}

	class, err := s.Class(ctx)
	if err != nil {
		return nil, err
	}
	// Render KVVM from the effective coreFraction when the spec value is "Auto".
	current = resolveCoreFraction(current, class)

	if kvvm != nil {
		kvvmi, err := s.KVVMI(ctx)
		if err != nil {
			return nil, err
		}
		// An invalid annotation is reported by Handle; nothing is held without the last applied spec.
		lastApplied, err := vmutil.LoadLastAppliedSpec(kvvm)
		if err == nil {
			current, _ = holdPendingCPU(current, lastApplied, kvvmi)
		}
	}

	usesVMIP, err := s.UsesVMIP(ctx)
	if err != nil {
		return nil, err
	}

	mainInterfaceSpecEnabled, err := s.MainInterfaceSpecEnabled(ctx)
	if err != nil {
		return nil, err
	}

	mainInterfaceSpecRequired := network.MainInterfaceSpecRequired(usesVMIP, kvvm)

	vmmacs, err := s.VirtualMachineMACAddresses(ctx)
	if err != nil {
		return nil, err
	}

	readyNetworks, err := filterReadyNetworks(ctx, s.Client(), current)
	if err != nil {
		return nil, err
	}

	networkSpec := network.CreateNetworkSpec(current, readyNetworks, vmmacs, kvvm != nil)

	networkSpec, err = network.ProvisionableInterfaceSpecs(ctx, s.Client(), current, networkSpec, mainInterfaceSpecEnabled)
	if err != nil {
		return nil, err
	}

	// A pod that requires the Main interface spec but gets none would take a random pod
	// IP from cni-cilium. IPAddressReady holds back only a VM whose address is an
	// IPAddress, so a vmip-backed one whose template has the spec is held here.
	if mainInterfaceSpecRequired && networkSpec.HasMain() && networkSpec.MainWithAddress() == nil {
		return nil, network.ErrMainIPAddressNotReady
	}

	// cni.cilium.io/ipAddress stays next to the Main interface spec: an older cni-cilium reads only it.
	ipAddress := ""

	if usesVMIP {
		ip, err := s.IPAddress(ctx)
		if err != nil {
			return nil, err
		}

		if ip != nil {
			if ip.Status.Address == "" {
				return nil, fmt.Errorf("the IP address is not found for the virtual machine")
			}

			ipAddress = ip.Status.Address
		}
	} else if mainSpec := networkSpec.MainWithAddress(); mainSpec != nil {
		ipAddress = mainSpec.IPAddress
	}

	kvvmi, err := s.KVVMI(ctx)
	if err != nil {
		return nil, err
	}

	// Create kubevirt VirtualMachine resource from d8 VirtualMachine spec.
	err = kvbuilder.ApplyVirtualMachineSpec(
		kvvmBuilder,
		current,
		bdState.VDByName,
		bdState.VIByName,
		bdState.CVIByName,
		bdState.VMBDAByBlockDeviceRef,
		class,
		ipAddress,
		networkSpec,
		kvvmi,
	)
	if err != nil {
		return nil, err
	}

	pvTerms, _, err := s.PVNodeAffinityTerms(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to collect PV node affinities: %w", err)
	}

	kvvmBuilder.ApplyPVNodeAffinity(pvTerms)

	newKVVM := kvvmBuilder.GetResource()

	err = vmutil.SetLastAppliedSpec(newKVVM, current)
	if err != nil {
		return nil, fmt.Errorf("set vm last applied spec on the internal virtual machine: %w", err)
	}

	err = vmutil.SetLastAppliedClassSpec(newKVVM, class)
	if err != nil {
		return nil, fmt.Errorf("set vmclass last applied spec on the internal virtual machine: %w", err)
	}

	return newKVVM, nil
}

// IsKVVMChanged returns whether kvvm spec or special annotations are changed.
func IsKVVMChanged(prevKVVM, newKVVM *virtv1.VirtualMachine) bool {
	prevKVVMLastAppliedSpecAnnotations, ok := prevKVVM.Annotations[annotations.AnnVMLastAppliedSpec]
	if !ok {
		prevKVVMLastAppliedSpecAnnotations = prevKVVM.Annotations[annotations.AnnVMLastAppliedSpecLegacy]
	}

	newKVVMLastAppliedSpecAnnotations, ok := newKVVM.Annotations[annotations.AnnVMLastAppliedSpec]
	if !ok {
		newKVVMLastAppliedSpecAnnotations = newKVVM.Annotations[annotations.AnnVMLastAppliedSpecLegacy]
	}

	if prevKVVMLastAppliedSpecAnnotations != newKVVMLastAppliedSpecAnnotations {
		return true
	}

	prevKVVMClassLastAppliedSpecAnnotations, ok := prevKVVM.Annotations[annotations.AnnVMClassLastAppliedSpec]
	if !ok {
		prevKVVMClassLastAppliedSpecAnnotations = prevKVVM.Annotations[annotations.AnnVMClassLastAppliedSpecLegacy]
	}

	newKVVMClassLastAppliedSpecAnnotations, ok := newKVVM.Annotations[annotations.AnnVMClassLastAppliedSpec]
	if !ok {
		newKVVMClassLastAppliedSpecAnnotations = newKVVM.Annotations[annotations.AnnVMClassLastAppliedSpecLegacy]
	}

	if prevKVVMClassLastAppliedSpecAnnotations != newKVVMClassLastAppliedSpecAnnotations {
		return true
	}

	return !reflect.DeepEqual(prevKVVM.Spec, newKVVM.Spec)
}

func (h *SyncKvvmHandler) loadLastAppliedSpec(vm *v1alpha2.VirtualMachine, kvvm *virtv1.VirtualMachine) *v1alpha2.VirtualMachineSpec {
	if kvvm == nil || vm == nil {
		return nil
	}

	lastSpec, err := vmutil.LoadLastAppliedSpec(kvvm)
	// TODO Add smarter handler for empty/invalid annotation.
	if lastSpec == nil && err == nil {
		h.recorder.Event(vm, corev1.EventTypeWarning, v1alpha2.ReasonVMLastAppliedSpecIsInvalid, "Could not find last applied spec. Possible old VM or partial backup restore. Restart or recreate VM to adopt it.")

		lastSpec = &v1alpha2.VirtualMachineSpec{}
	}

	if err != nil {
		msg := fmt.Sprintf("Could not restore last applied spec: %v. Possible old VM or partial backup restore. Restart or recreate VM to adopt it.", err)
		h.recorder.Event(vm, corev1.EventTypeWarning, v1alpha2.ReasonVMLastAppliedSpecIsInvalid, msg)
		// In Automatic mode changes are applied immediately, so last-applied-spec annotation will be restored.
		if vmutil.ApprovalMode(vm) == v1alpha2.Automatic {
			lastSpec = &v1alpha2.VirtualMachineSpec{}
		}

		if vmutil.ApprovalMode(vm) == v1alpha2.Manual {
			// Manual mode requires meaningful content in status.pendingChanges.
			// There are different paths:
			//   1. Return err and do nothing, user should restore annotation or recreate VM.
			//   2. Use empty VirtualMachineSpec and show full replace in status.pendingChanges.
			//      This may lead to unexpected restart.
			//   3. Restore some fields from KVVM spec to prevent unexpected restarts and reduce
			//      content in status.pendingChanges.
			//
			// At this time, variant 2 is chosen.
			// TODO(future): Implement variant 3: restore some fields from KVVM.
			lastSpec = &v1alpha2.VirtualMachineSpec{}
		}
	}

	return lastSpec
}

func (h *SyncKvvmHandler) loadClassLastAppliedSpec(class *v1alpha2.VirtualMachineClass, kvvm *virtv1.VirtualMachine) *v1alpha2.VirtualMachineClassSpec {
	if kvvm == nil || class == nil {
		return nil
	}

	lastSpec, err := vmutil.LoadLastAppliedClassSpec(kvvm)
	// TODO Add smarter handler for empty/invalid annotation.
	if lastSpec == nil && err == nil {
		h.recorder.Event(class, corev1.EventTypeWarning, v1alpha2.ReasonVMClassLastAppliedSpecInvalid, "Could not find last applied spec. Possible old VMClass or partial backup restore. Restart or recreate VM to adopt it.")

		lastSpec = &v1alpha2.VirtualMachineClassSpec{}
	}

	if err != nil {
		msg := fmt.Sprintf("Could not restore last applied spec: %v. Possible old VMClass or partial backup restore. Restart or recreate VM to adopt it.", err)
		h.recorder.Event(class, corev1.EventTypeWarning, v1alpha2.ReasonVMClassLastAppliedSpecInvalid, msg)

		lastSpec = &v1alpha2.VirtualMachineClassSpec{}
	}

	return lastSpec
}

// detectSpecChanges compares KVVM generated from current VM spec with in cluster KVVM
// to calculate changes and action needed to apply these changes.
func (h *SyncKvvmHandler) detectSpecChanges(
	ctx context.Context,
	kvvm *virtv1.VirtualMachine,
	currentSpec, lastSpec *v1alpha2.VirtualMachineSpec,
) vmchange.SpecChanges {
	log := logger.FromContext(ctx)

	// Not applicable if KVVM is absent.
	if kvvm == nil || lastSpec == nil {
		return vmchange.SpecChanges{}
	}

	// Compare VM spec applied to the underlying KVVM
	// with the current VM spec (maybe edited by the user).
	specChanges := vmchange.NewVMSpecComparator(h.featureGate).Compare(lastSpec, currentSpec)

	if !specChanges.IsEmpty() {
		log.Info("Detected VM changes", "disruptive", specChanges.IsDisruptive(), "actionType", specChanges.ActionType())
		log.Debug("Detected VM changes", "changes", specChanges.ToJSON())
	}

	return specChanges
}

func (h *SyncKvvmHandler) detectClassSpecChanges(ctx context.Context, currentClassSpec, lastClassSpec *v1alpha2.VirtualMachineClassSpec) vmchange.SpecChanges {
	log := logger.FromContext(ctx)

	specChanges := vmchange.CompareClassSpecs(currentClassSpec, lastClassSpec)

	if !specChanges.IsEmpty() {
		log.Info("Detected VMClass changes", "disruptive", specChanges.IsDisruptive(), "actionType", specChanges.ActionType())
		log.Debug("Detected VMClass changes", "changes", specChanges.ToJSON())
	}

	return specChanges
}

// IsVmStopped return true if the instance of the KVVM is not created or Pod is in the Complete state.
func (h *SyncKvvmHandler) isVMStopped(
	vm *v1alpha2.VirtualMachine,
	kvvm *virtv1.VirtualMachine,
	kvvmi *virtv1.VirtualMachineInstance,
	pod *corev1.Pod,
) bool {
	if vm == nil {
		return false
	}

	// KVVM status updates with a delay, rewriting spec.template.spec.volumes
	// during this delay with live instance makes virt-controller tear the
	// instance down ("restart required because of a volumes update")
	// and for AlwaysOnUnlessStoppedManually that lost auto-start is unrecoverable.
	//
	// Only a live instance counts. An instance that has finished, or is on its way out, is
	// exactly the window in which a disruptive change waiting for a restart has to reach the
	// internal virtual machine: the check below sees no pod for it and lets the rewrite through.
	if isKVVMIAlive(kvvmi) {
		return false
	}

	podStopped := true

	if pod != nil {
		phase := pod.Status.Phase
		podStopped = phase != corev1.PodPending && phase != corev1.PodRunning
	}

	return isVMStopped(kvvm) && (!isKVVMICreated(kvvm) || podStopped)
}

// canApplyChanges returns true if changes can be applied right now.
//
// Wait if changes are disruptive, and approval mode is manual, and VM is still running.
func (h *SyncKvvmHandler) hasNoneDisruptiveChanges(
	vm *v1alpha2.VirtualMachine,
	kvvm *virtv1.VirtualMachine,
	kvvmi *virtv1.VirtualMachineInstance,
	changes vmchange.SpecChanges,
) bool {
	if vm == nil || changes.IsEmpty() {
		return false
	}

	if !changes.IsDisruptive() || kvvmi == nil {
		return true
	}

	if isVMPending(kvvm) {
		return true
	}

	return false
}

// applyVMChangesToKVVM applies updates to underlying KVVM based on actions type.
func (h *SyncKvvmHandler) applyVMChangesToKVVM(ctx context.Context, s state.VirtualMachineState, changes vmchange.SpecChanges) error {
	log := logger.FromContext(ctx)

	if changes.IsEmpty() || s.VirtualMachine().IsEmpty() {
		return nil
	}

	current := s.VirtualMachine().Current()
	action := changes.ActionType()

	kvvmi, err := s.KVVMI(ctx)
	if err != nil {
		return err
	}

	if kvvmi == nil && action == vmchange.ActionRestart {
		action = vmchange.ActionApplyImmediate
	}

	kvvm, err := s.KVVM(ctx)
	if err != nil {
		return err
	}

	switch action {
	case vmchange.ActionRestart:
		// Update KVVM spec according the current VM spec.
		if err = h.updateKVVM(ctx, s); err != nil {
			return fmt.Errorf("update virtual machine instance with new spec: %w", err)
		}

	case vmchange.ActionApplyImmediate:
		message := "Apply changes without restart"
		if changes.IsDisruptive() {
			message = "Apply disruptive changes without restart"
		}

		h.recorder.Event(current, corev1.EventTypeNormal, v1alpha2.ReasonVMChangesApplied, message)
		log.Debug(message, "vm.name", current.GetName(), "changes", changes)

		if hasNetworkChange(changes) {
			desired, err := h.patchPodNetworkAnnotation(ctx, s)
			if err != nil {
				return fmt.Errorf("unable to patch pod network annotation: %w", err)
			}

			ready, err := h.isNetworkReadyOnPod(ctx, s, desired)
			if err != nil {
				return fmt.Errorf("unable to check pod network status: %w", err)
			}

			if !ready {
				msg := "Waiting for SDN to configure network interfaces"
				log.Info(msg)
				h.recorder.Event(current, corev1.EventTypeNormal, v1alpha2.ReasonVMChangesApplied, msg)

				return errWaitForNetworkReady
			}
		}

		if err := h.updateKVVM(ctx, s); err != nil {
			return fmt.Errorf("unable to update KVVM using new VM spec: %w", err)
		}

	case vmchange.ActionNone:
		log.Info("No changes to underlying KVVM, update last-applied-spec annotation", "vm.name", current.GetName())

		class, err := s.Class(ctx)
		if err != nil {
			return fmt.Errorf("failed to get vmclass: %w", err)
		}

		if err = h.updateKVVMLastAppliedSpec(ctx, current, kvvm, class); err != nil {
			return fmt.Errorf("unable to update last-applied-spec on KVVM: %w", err)
		}
	}

	return nil
}

// updateKVVMLastAppliedSpec updates last-applied-spec annotation on KubeVirt VirtualMachine.
func (h *SyncKvvmHandler) updateKVVMLastAppliedSpec(
	ctx context.Context,
	vm *v1alpha2.VirtualMachine,
	kvvm *virtv1.VirtualMachine,
	class *v1alpha2.VirtualMachineClass,
) error {
	if vm == nil || kvvm == nil {
		return nil
	}

	err := vmutil.SetLastAppliedSpec(kvvm, vm)
	if err != nil {
		return fmt.Errorf("set vm last applied spec on KubeVirt VM '%s': %w", kvvm.GetName(), err)
	}

	err = vmutil.SetLastAppliedClassSpec(kvvm, class)
	if err != nil {
		return fmt.Errorf("set vmclass last applied spec on KubeVirt VM '%s': %w", kvvm.GetName(), err)
	}

	if err := h.client.Update(ctx, kvvm); err != nil {
		return fmt.Errorf("unable to update KubeVirt VM '%s': %w", kvvm.GetName(), err)
	}

	log := logger.FromContext(ctx)
	log.Info("Update last applied spec on KubeVirt VM done", "name", kvvm.GetName())

	return nil
}

func (h *SyncKvvmHandler) isVMUnschedulable(
	vm *v1alpha2.VirtualMachine,
	kvvm *virtv1.VirtualMachine,
) bool {
	if vm.Status.Phase == v1alpha2.MachinePending && kvvm.Status.PrintableStatus == virtv1.VirtualMachineStatusUnschedulable {
		return true
	}

	return false
}

// holdPendingCPU returns vm unchanged unless the running instance has a CPU change it has not
// applied yet; then the copy keeps the CPU of the last applied spec. KubeVirt rejects a CPU change
// on top of a pending one and stops syncing the rest of the virtual machine (memory, tolerations,
// volumes), so the newer value waits until the pending one is applied.
//
// TODO: hold only the number of cores once KubeVirt can replace a pending core fraction and no
// longer stops the sync on a rejected CPU change.
func holdPendingCPU(vm *v1alpha2.VirtualMachine, lastApplied *v1alpha2.VirtualMachineSpec, kvvmi *virtv1.VirtualMachineInstance) (*v1alpha2.VirtualMachine, bool) {
	// No cores means the last applied spec is unknown: a valid one has at least one.
	if lastApplied == nil || kvvmi == nil || lastApplied.CPU.Cores == 0 || lastApplied.CPU.CoreFraction == v1alpha2.CoreFractionAuto {
		return vm, false
	}

	if cond, _ := conditions.GetKVVMICondition(virtv1.VirtualMachineInstanceVCPUChange, kvvmi.Status.Conditions); cond.Status != corev1.ConditionTrue {
		return vm, false
	}

	if vm.Spec.CPU.Cores == lastApplied.CPU.Cores && coreFractionOrDefault(vm.Spec.CPU.CoreFraction) == coreFractionOrDefault(lastApplied.CPU.CoreFraction) {
		return vm, false
	}

	held := vm.DeepCopy()
	held.Spec.CPU.Cores = lastApplied.CPU.Cores
	held.Spec.CPU.CoreFraction = lastApplied.CPU.CoreFraction

	return held, true
}

func coreFractionOrDefault(coreFraction string) string {
	if coreFraction == "" {
		return vmchange.DefaultCPUCoreFraction
	}

	return coreFraction
}

// autoscaledChanges reports whether the autoscaler alone changed the virtual machine: its core
// fraction is "Auto" and the core fraction is all that changed.
func autoscaledChanges(vm *v1alpha2.VirtualMachine, changes *vmchange.SpecChanges) bool {
	if vm.Spec.CPU.CoreFraction != v1alpha2.CoreFractionAuto {
		return false
	}

	for _, change := range changes.GetAll() {
		if change.Path != "cpu.coreFraction" {
			return false
		}
	}

	return true
}

func (h *SyncKvvmHandler) isVMNonMigratable(
	vm *v1alpha2.VirtualMachine,
) bool {
	vmMigratable, has := conditions.GetCondition(vmcondition.TypeMigratable, vm.Status.Conditions)
	return has && vmMigratable.Status == metav1.ConditionFalse
}

func (h *SyncKvvmHandler) hasInsufficientHotplugMigrationQuota(ctx context.Context, vm *v1alpha2.VirtualMachine, changes vmchange.SpecChanges) (string, bool, error) {
	if !hasHotplugComputeApplyImmediateChange(changes) {
		return "", false, nil
	}

	newCPU, newMemory, err := hotplugMigrationRequests(vm)
	if err != nil {
		return "", false, err
	}

	var quotaList corev1.ResourceQuotaList
	if err = h.client.List(ctx, &quotaList, client.InNamespace(vm.GetNamespace())); err != nil {
		return "", false, fmt.Errorf("list project quotas: %w", err)
	}

	var messages []string

	requests := []struct {
		name corev1.ResourceName
		req  resource.Quantity
	}{
		{name: corev1.ResourceRequestsCPU, req: newCPU},
		{name: corev1.ResourceRequestsMemory, req: newMemory},
	}

	for i := range quotaList.Items {
		quota := &quotaList.Items[i]
		for _, request := range requests {
			if message, allowed := quotaAllowsHotplugMigration(quota, request.name, request.req); !allowed {
				messages = append(messages, message)
			}
		}
	}

	if len(messages) > 0 {
		return strings.Join(messages, " "), true, nil
	}

	return "", false, nil
}

func hasHotplugComputeApplyImmediateChange(changes vmchange.SpecChanges) bool {
	for _, change := range changes.GetAll() {
		isCPUChange := change.Path == "cpu" || strings.HasPrefix(change.Path, "cpu.")

		isMemoryChange := change.Path == "memory" || strings.HasPrefix(change.Path, "memory.")
		if (isCPUChange || isMemoryChange) && change.ActionRequired == vmchange.ActionApplyImmediate {
			return true
		}
	}

	return false
}

// resolveCoreFraction returns vm unchanged unless spec.cpu.coreFraction is "Auto",
// in which case it returns a copy whose coreFraction is the effective value
// (status.recommendedResources.cpu.coreFraction, or the autoscaling seed until the autoscaler
// sets it). This keeps KVVM rendering, change detection and quota math on a concrete
// percentage while the user-facing spec stays "Auto".
func resolveCoreFraction(vm *v1alpha2.VirtualMachine, class *v1alpha2.VirtualMachineClass) *v1alpha2.VirtualMachine {
	if vm.Spec.CPU.CoreFraction != v1alpha2.CoreFractionAuto {
		return vm
	}

	resolved := vm.DeepCopy()
	resolved.Spec.CPU.CoreFraction = sizingpolicy.EffectiveCoreFraction(vm, class)

	return resolved
}

func hotplugMigrationRequests(vm *v1alpha2.VirtualMachine) (newCPU, newMemory resource.Quantity, err error) {
	newCPUReq, err := kvbuilder.GetCPURequest(vm.Spec.CPU.Cores, vm.Spec.CPU.CoreFraction)
	if err != nil {
		return resource.Quantity{}, resource.Quantity{}, fmt.Errorf("calculate new CPU request: %w", err)
	}

	return *newCPUReq, vm.Spec.Memory.Size, nil
}

func quotaAllowsHotplugMigration(quota *corev1.ResourceQuota, resourceName corev1.ResourceName, newReq resource.Quantity) (string, bool) {
	hard, hasHard := quota.Status.Hard[resourceName]
	if !hasHard {
		hard, hasHard = quota.Spec.Hard[resourceName]
	}

	if !hasHard {
		return "", true
	}

	if newReq.Cmp(hard) == common.CmpGreater {
		return hotplugMigrationQuotaMessage(quota, resourceName, newReq, resource.Quantity{}, hard), false
	}

	used := quota.Status.Used[resourceName]
	duringMigration := used.DeepCopy()
	duringMigration.Add(newReq)

	if duringMigration.Cmp(hard) == common.CmpGreater {
		available := hard.DeepCopy()
		available.Sub(used)

		if available.Sign() < 0 {
			available.Set(0)
		}

		return hotplugMigrationQuotaMessage(quota, resourceName, newReq, available, hard), false
	}

	return "", true
}

func hotplugMigrationQuotaMessage(quota *corev1.ResourceQuota, resourceName corev1.ResourceName, newReq, available, hard resource.Quantity) string {
	if newReq.Cmp(hard) == common.CmpGreater {
		return fmt.Sprintf(
			"Hotplug migration cannot start because %s request %s exceeds project quota %q hard limit %s. Restart the virtual machine to apply the changes without live migration.",
			resourceName,
			newReq.String(),
			quota.GetName(),
			hard.String(),
		)
	}

	return fmt.Sprintf(
		"Hotplug migration cannot start because project quota %q has insufficient %s: required additional %s, available %s. Restart the virtual machine to apply the changes without live migration.",
		quota.GetName(),
		resourceName,
		newReq.String(),
		available.String(),
	)
}

// hotplugVolumesOutOfSync reports whether the instance runs a hotplug volume the internal
// virtual machine does not carry. Volumes being unplugged are not a drift: kubevirt drops
// them from the instance itself once the detach completes.
func hotplugVolumesOutOfSync(kvvm *virtv1.VirtualMachine, kvvmi *virtv1.VirtualMachineInstance) bool {
	if kvvm == nil || kvvm.Spec.Template == nil || kvvmi == nil {
		return false
	}

	// kubevirt applies a hotplug to the instance first and to the template only when it
	// trims the request, so while a request is in flight the instance is expected to run
	// a volume the template does not list yet. Rewriting the template in that window
	// races the attach (or undoes a detach) and leaves the volumes out of order, which
	// kubevirt answers with RestartRequired.
	if kvbuilder.HasPendingVolumeRequests(kvvm) {
		return false
	}

	for _, volume := range kvvmi.Spec.Volumes {
		if !kvbuilder.IsHotpluggableVolume(volume) {
			continue
		}

		if !slices.ContainsFunc(kvvm.Spec.Template.Spec.Volumes, func(v virtv1.Volume) bool { return v.Name == volume.Name }) {
			return true
		}
	}

	return false
}

func (h *SyncKvvmHandler) networksOutOfSync(ctx context.Context, s state.VirtualMachineState, kvvm *virtv1.VirtualMachine) (bool, error) {
	if kvvm == nil {
		return false, nil
	}

	vm := s.VirtualMachine().Current()

	kvvmi, err := s.KVVMI(ctx)
	if err != nil {
		return false, err
	}
	// For Main-only VMs, the default pod network may be implicit in the KVVM
	// template but explicit in the running VMI: KubeVirt defaulting adds it to
	// the VMI spec when the instance starts. If we later "fix" the KVVM template
	// from [] to [default] while the VM is already Running, KubeVirt treats that
	// template diff as a non-live-updatable network change and sets RestartRequired.
	// When there are no active additional interfaces, this is only an implicit-vs-
	// explicit default-network drift, so do not reconcile it.
	onlyDefault := !network.HasAdditionalNetworks(vm.Spec.Networks)
	implicitDefaultDrift := onlyDefault && !hasActiveAdditionalInterfaces(kvvm) && isKVVMIRunning(kvvmi)

	// The template and the pod annotation are both built from the very same list (see
	// ProvisionableInterfaceSpecs), so the comparison is made against that list too. Comparing
	// the raw spec instead reports a drift on every reconcile of any virtual machine
	// with an IPAM pool.
	desired, err := h.resolvePodNetworks(ctx, s)
	if err != nil {
		return false, err
	}

	if !implicitDefaultDrift {
		actual := make(map[string]struct{})

		for _, iface := range kvvm.Spec.Template.Spec.Domain.Devices.Interfaces {
			if iface.State == virtv1.InterfaceStateAbsent {
				continue
			}

			actual[iface.Name] = struct{}{}
		}

		if len(desired.specs) != len(actual) {
			return true, nil
		}

		for _, spec := range desired.specs {
			if _, ok := actual[spec.InterfaceName]; !ok {
				return true, nil
			}
		}
	}

	// A migration target pod is never returned by GetVMPod, so its networks-spec
	// annotation can stay stale even when the template above is already in sync. The
	// annotation of a Main-only VM is compared as well: it still has to be emptied
	// after the last additional interface has been detached. The comparison uses the
	// same list that is written to the pod, otherwise the Main interface spec
	// makes them differ forever.
	pods, err := s.Pods(ctx)
	if err != nil {
		return false, err
	}

	for i := range pods.Items {
		pod := &pods.Items[i]
		if !isActiveLauncherPod(kvvmi, pod) {
			continue
		}

		podSpecs, leaveAlone := desired.interfaceSpecsFor(ctx, pod)
		if leaveAlone {
			continue
		}

		podConfigStr, err := podSpecs.ToString()
		if err != nil {
			return false, err
		}

		if pod.Annotations[annotations.AnnNetworksSpec] != podConfigStr {
			return true, nil
		}

		tapExpected, tapKnown, err := h.tapProvisionByDVPExpected(ctx, pod)
		if err != nil {
			return false, err
		}
		// A pod with the Main interface spec alone must not ask SDN for a veth.
		tapExpected = tapExpected && podSpecs.HasAdditional()

		_, tapPresent := pod.Annotations[annotations.AnnTapProvisionByDVPSupported]
		if tapKnown && tapPresent != tapExpected {
			return true, nil
		}
	}

	return false, nil
}

func isKVVMIRunning(kvvmi *virtv1.VirtualMachineInstance) bool {
	return kvvmi != nil && kvvmi.Status.Phase == virtv1.Running
}

func hasActiveAdditionalInterfaces(kvvm *virtv1.VirtualMachine) bool {
	if kvvm == nil || kvvm.Spec.Template == nil {
		return false
	}

	for _, iface := range kvvm.Spec.Template.Spec.Domain.Devices.Interfaces {
		if iface.Name == network.NameDefaultInterface || iface.State == virtv1.InterfaceStateAbsent {
			continue
		}

		return true
	}

	return false
}

func (h *SyncKvvmHandler) syncRunningMainInterface(ctx context.Context, s state.VirtualMachineState, kvvmi *virtv1.VirtualMachineInstance, appliedNetworks []v1alpha2.NetworksSpec) error {
	vm := s.VirtualMachine().Current()

	address := vm.Status.IPAddress
	if address == "" || kvvmi == nil || kvvmi.DeletionTimestamp != nil {
		return nil
	}

	appliedMain := network.MainNetworkSpec(appliedNetworks)
	if appliedMain == nil {
		return nil
	}

	pods, err := s.Pods(ctx)
	if err != nil {
		return err
	}

	currentPod := kvvmutil.GetVMPod(kvvmi, pods)
	if !isActiveLauncherPod(kvvmi, currentPod) || currentPod.Status.Phase != corev1.PodRunning || currentPod.Status.PodIP != address {
		return nil
	}

	var objectsToPatch []client.Object

	// Migration pods inherit the instance annotation, so patch it before publishing Main on the pods.
	if !network.HasMainInterfaceSpec(kvvmi.Annotations) {
		objectsToPatch = append(objectsToPatch, kvvmi)
	}

	for i := range pods.Items {
		pod := &pods.Items[i]
		if isActiveLauncherPod(kvvmi, pod) && pod.Status.Phase == corev1.PodRunning &&
			pod.Status.PodIP == address && !network.HasMainInterfaceSpec(pod.Annotations) {
			objectsToPatch = append(objectsToPatch, pod)
		}
	}

	if len(objectsToPatch) == 0 {
		return nil
	}

	main, err := h.mainInterfaceSpecForRunningPod(ctx, s, *appliedMain, currentPod.Status.PodIP)
	if err != nil || main == nil {
		return err
	}

	for _, obj := range objectsToPatch {
		if err := h.addMainInterfaceSpecAnnotation(ctx, obj, *main); err != nil {
			return fmt.Errorf("sync the Main network for %q: %w", obj.GetName(), err)
		}
	}

	return nil
}

func (h *SyncKvvmHandler) mainInterfaceSpecForRunningPod(ctx context.Context, s state.VirtualMachineState, appliedMain v1alpha2.NetworksSpec, address string) (*network.InterfaceSpec, error) {
	available, err := network.MainIPAMAvailable(ctx, s.Client())
	if err != nil || !available {
		return nil, err
	}

	vm := s.VirtualMachine().Current()

	mirror, err := network.GetAllocatedMainIPAddress(ctx, s.Client(), address)
	if err != nil || mirror == nil || mirror.Namespace != vm.Namespace || !network.IsMirror(mirror) {
		return nil, err
	}

	main := network.CreateNetworkSpec(vm, []v1alpha2.NetworksSpec{appliedMain}, nil, true)[0]
	main.IPAddress = address
	main.IPAddressNames = []string{mirror.Name}

	return &main, nil
}

func (h *SyncKvvmHandler) addMainInterfaceSpecAnnotation(ctx context.Context, obj client.Object, main network.InterfaceSpec) error {
	// Preserve the existing entries, including fields understood only by SDN.
	var entries []json.RawMessage
	if current := obj.GetAnnotations()[annotations.AnnNetworksSpec]; current != "" {
		if err := json.Unmarshal([]byte(current), &entries); err != nil {
			return err
		}
	}

	main.InterfaceName = network.MainPodInterfaceName

	mainAnnotation, err := json.Marshal(main)
	if err != nil {
		return err
	}

	entries = append([]json.RawMessage{mainAnnotation}, entries...)

	annotation, err := json.Marshal(entries)
	if err != nil {
		return err
	}

	updated := obj.DeepCopyObject().(client.Object)
	annotations.AddAnnotation(updated, annotations.AnnNetworksSpec, string(annotation))

	return h.client.Patch(ctx, updated, client.MergeFromWithOptions(obj, client.MergeFromWithOptimisticLock{}))
}

func (h *SyncKvvmHandler) applyNetworkReadinessSync(ctx context.Context, s state.VirtualMachineState) error {
	// The pod annotation is reconciled first and unconditionally: the entry of an
	// interface being detached is kept there until the device leaves the domain, so the
	// last entry of a Main-only VM is dropped by a later pass through here.
	desired, err := h.patchPodNetworkAnnotation(ctx, s)
	if err != nil {
		return fmt.Errorf("patch pod network annotation: %w", err)
	}

	vm := s.VirtualMachine().Current()
	if !network.HasAdditionalNetworks(vm.Spec.Networks) {
		kvvm, err := s.KVVM(ctx)
		if err != nil {
			return fmt.Errorf("find the internal virtual machine: %w", err)
		}

		kvvmi, err := s.KVVMI(ctx)
		if err != nil {
			return fmt.Errorf("find the internal virtual machine instance: %w", err)
		}
		// For Main-only VMs, KubeVirt may have already defaulted the pod network into
		// the running VMI while the KVVM template still has no explicit interfaces.
		// Waiting for SDN and updating the template would materialize [] -> [default]
		// after the VM is Running, which KubeVirt can report as RestartRequired.
		// If there are no active additional interfaces, there is nothing SDN-managed
		// to wait for or sync, so skip the network readiness/update path.
		if !hasActiveAdditionalInterfaces(kvvm) && isKVVMIRunning(kvvmi) {
			return nil
		}
	}

	ready, err := h.isNetworkReadyOnPod(ctx, s, desired)
	if err != nil {
		return fmt.Errorf("check pod network status: %w", err)
	}

	if !ready {
		logger.FromContext(ctx).Info("Waiting for SDN to configure network interfaces on the pod before updating KVVM")
		return errWaitForNetworkReady
	}

	return h.updateKVVM(ctx, s)
}

// filterReadyNetworks returns the Ready networks of the virtual machine, the implicit Main
// network of a machine listing none included. It returns a list rather than a copy of the
// machine because an empty spec.networks means "nothing was asked for", which defaults back
// to the Main network - see WithEffectiveMain.
func filterReadyNetworks(ctx context.Context, c client.Client, vm *v1alpha2.VirtualMachine) ([]v1alpha2.NetworksSpec, error) {
	if vm == nil {
		return nil, nil
	}

	networks := network.WithEffectiveMain(vm.Spec.Networks)
	if c == nil {
		// Readiness cannot be checked; keep every network rather than strip the machine bare.
		return networks, nil
	}

	kept := make([]v1alpha2.NetworksSpec, 0, len(networks))
	for _, ns := range networks {
		ready, err := network.IsNetworkSpecReady(ctx, c, vm.Namespace, ns)
		if err != nil {
			return nil, fmt.Errorf("check readiness for network %s: %w", network.SpecKey(ns), err)
		}

		if ready {
			kept = append(kept, ns)
		}
	}

	return kept, nil
}

func hasNetworkChange(changes vmchange.SpecChanges) bool {
	for _, c := range changes.GetAll() {
		if c.Path == "networks" {
			return true
		}
	}

	return false
}

func (h *SyncKvvmHandler) isNetworkReadyOnPod(ctx context.Context, s state.VirtualMachineState, desired []string) (bool, error) {
	pods, err := s.Pods(ctx)
	if err != nil {
		return false, err
	}

	if pods == nil || len(pods.Items) == 0 {
		return false, nil
	}

	errMsg, err := extractNetworkStatusFromPods(pods, desired, additionalNetworkKeys(s.VirtualMachine().Current()))
	if err != nil {
		return false, err
	}

	return errMsg == "", nil
}

// patchPodNetworkAnnotation writes the desired networks-spec annotation onto every active
// virt-launcher pod and returns the additional network names it wrote. All active pods are
// patched, not just GetVMPod: during a live migration the target pod sits on another node
// and is never returned by GetVMPod, yet SDN configures it from its own annotation.
func (h *SyncKvvmHandler) patchPodNetworkAnnotation(ctx context.Context, s state.VirtualMachineState) ([]string, error) {
	log := logger.FromContext(ctx)

	pods, err := s.Pods(ctx)
	if err != nil {
		return nil, err
	}

	if pods == nil || len(pods.Items) == 0 {
		return nil, nil
	}

	kvvmi, err := s.KVVMI(ctx)
	if err != nil {
		return nil, err
	}

	desired, err := h.resolvePodNetworks(ctx, s)
	if err != nil {
		return nil, err
	}

	for i := range pods.Items {
		pod := &pods.Items[i]
		if !isActiveLauncherPod(kvvmi, pod) {
			continue
		}

		podSpecs, leaveAlone := desired.interfaceSpecsFor(ctx, pod)
		if leaveAlone {
			continue
		}

		podConfigStr, err := podSpecs.ToString()
		if err != nil {
			return nil, fmt.Errorf("build the network annotation of pod %s: %w", pod.Name, err)
		}

		tapExpected, tapKnown, err := h.tapProvisionByDVPExpected(ctx, pod)
		if err != nil {
			return nil, err
		}
		// A pod with the Main interface spec alone must not ask SDN for a veth.
		tapExpected = tapExpected && podSpecs.HasAdditional()
		_, tapPresent := pod.Annotations[annotations.AnnTapProvisionByDVPSupported]

		tapInSync := !tapKnown || tapPresent == tapExpected
		if pod.Annotations[annotations.AnnNetworksSpec] == podConfigStr && tapInSync {
			continue
		}

		patch := client.MergeFrom(pod.DeepCopy())
		if pod.Annotations == nil {
			pod.Annotations = make(map[string]string)
		}

		pod.Annotations[annotations.AnnNetworksSpec] = podConfigStr

		if tapKnown {
			if tapExpected {
				pod.Annotations[annotations.AnnTapProvisionByDVPSupported] = "true"
			} else {
				delete(pod.Annotations, annotations.AnnTapProvisionByDVPSupported)
			}
		}

		if err := h.client.Patch(ctx, pod, patch); err != nil {
			return nil, fmt.Errorf("failed to patch pod %s network annotation: %w", pod.Name, err)
		}

		log.Info("Patched pod network annotation", "pod", pod.Name, "networks", podConfigStr)
	}

	return desired.additional, nil
}

// podNetworks is what the launcher pods of a virtual machine have to advertise to SDN.
//
// Removing an additional network is a handshake across four places, and the annotation is
// the part that must move last:
//
//  1. The virtual machine spec drops the network, so the desired interface list - the
//     spec with the readiness and IPAM filters applied - no longer has its interface.
//  2. updateKVVM rebuilds the KVVM template from that very list, and kvbuilder.setNetwork
//     marks the interfaces the list does not have as absent rather than removing them.
//  3. KubeVirt turns absent into a detach: virt-launcher releases the device from the
//     domain, virt-handler stops reporting the interface, and only then does KubeVirt
//     drop it from the VMI spec and from the KVVM template.
//  4. SDN tears down the veth of an interface the moment it leaves the pod annotation,
//     and nothing orders that against step 3. So the annotation keeps the entry of every
//     interface the template still carries, and a later reconcile drops it once the
//     template does not.
//
// The drift check and the patch must not derive any of this apart: they did once, and the
// two disagreed about which interfaces the annotation has to keep.
type podNetworks struct {
	// specs is the interface list both the KVVM template and the pod annotation are
	// built from (see ProvisionableInterfaceSpecs).
	specs network.InterfaceSpecList
	// awaitingRemoval names the interfaces the internal virtual machine still carries
	// while specs no longer asks for them, that is step 3 of the handshake above.
	awaitingRemoval map[string]struct{}
	// additional names the additional networks SDN is expected to report a status for.
	additional []string
}

// interfaceSpecsFor returns the interface specs the networks-spec annotation of the given
// launcher pod must carry.
// leaveAlone reports that the pod must be left untouched altogether: it never carried the
// annotation and has nothing to advertise, so it is given neither an empty spec nor a tap
// provisioning mode, matching what the KVVM template builder does for a virtual machine
// with no additional networks. The drift check and the patch have to agree on this,
// otherwise the drift is reported on every reconcile while the patch keeps skipping.
func (n podNetworks) interfaceSpecsFor(ctx context.Context, pod *corev1.Pod) (specs network.InterfaceSpecList, leaveAlone bool) {
	current, annotated := pod.Annotations[annotations.AnnNetworksSpec]
	specs = n.retainInterfacesAwaitingRemoval(ctx, current)

	return specs, !annotated && len(specs.ForAnnotation()) == 0
}

// resolvePodNetworks builds the interface list the launcher pods must advertise, along
// with the interfaces that are on their way out of the virtual machine.
func (h *SyncKvvmHandler) resolvePodNetworks(ctx context.Context, s state.VirtualMachineState) (podNetworks, error) {
	vm := s.VirtualMachine().Current()

	vmmacs, err := s.VirtualMachineMACAddresses(ctx)
	if err != nil {
		return podNetworks{}, err
	}

	readyNetworks, err := filterReadyNetworks(ctx, s.Client(), vm)
	if err != nil {
		return podNetworks{}, err
	}

	kvvm, err := s.KVVM(ctx)
	if err != nil {
		return podNetworks{}, err
	}

	mainInterfaceSpecEnabled, err := s.MainInterfaceSpecEnabled(ctx)
	if err != nil {
		return podNetworks{}, err
	}

	specs := network.CreateNetworkSpec(vm, readyNetworks, vmmacs, kvvm != nil)

	specs, err = network.ProvisionableInterfaceSpecs(ctx, s.Client(), vm, specs, mainInterfaceSpecEnabled)
	if err != nil {
		return podNetworks{}, fmt.Errorf("get the provisionable interface specs: %w", err)
	}

	var additional []string

	for _, netSpec := range readyNetworks {
		if netSpec.Type == v1alpha2.NetworksTypeMain {
			continue
		}

		additional = append(additional, netSpec.Name)
	}

	return podNetworks{
		specs:           specs,
		awaitingRemoval: interfacesAwaitingRemoval(kvvm, specs),
		additional:      additional,
	}, nil
}

// interfacesAwaitingRemoval returns the interfaces the internal virtual machine still
// carries while the desired list no longer asks for them. Whatever made the list drop an
// interface - the spec no longer asks for its network, its network is not Ready, its IPAM
// address is gone - setNetwork marks exactly these absent, so all of them are on their
// way out of the machine and none may leave the pod annotation yet.
//
// The desired list must therefore be the very same one the template is built from, that
// of ProvisionableInterfaceSpecs (see MakeKVVMFromVMSpec): any other list would make the annotation
// and the unplug request disagree, and the entry would go while the device is still
// attached.
func interfacesAwaitingRemoval(kvvm *virtv1.VirtualMachine, desired network.InterfaceSpecList) map[string]struct{} {
	if kvvm == nil || kvvm.Spec.Template == nil {
		return nil
	}

	desiredByName := make(map[string]struct{}, len(desired))
	for _, spec := range desired {
		desiredByName[spec.InterfaceName] = struct{}{}
	}

	awaiting := make(map[string]struct{})

	for _, iface := range kvvm.Spec.Template.Spec.Domain.Devices.Interfaces {
		if iface.Name == network.NameDefaultInterface {
			continue
		}

		if _, wanted := desiredByName[iface.Name]; wanted {
			continue
		}

		awaiting[iface.Name] = struct{}{}
	}

	return awaiting
}

// retainInterfacesAwaitingRemoval returns the desired spec with the entries of the
// interfaces that are still on their way out of the machine carried over from the value
// the pod holds now, which is step 4 of the handshake on podNetworks: SDN tears the veth
// down the moment an entry leaves the annotation, and dropping it before the device has
// left the domain leaves the guest with an interface whose backing veth is already gone.
func (n podNetworks) retainInterfacesAwaitingRemoval(ctx context.Context, currentStr string) network.InterfaceSpecList {
	if len(n.awaitingRemoval) == 0 || currentStr == "" {
		return n.specs
	}

	var current network.InterfaceSpecList
	if err := json.Unmarshal([]byte(currentStr), &current); err != nil {
		// Nobody can tell what such an annotation was holding, so nothing can be carried
		// over from it. The desired spec is advertised as it is, at the price of the veth
		// of an interface still leaving the machine going early.
		logger.FromContext(ctx).Warn("Cannot parse the current pod network annotation, advertising the desired spec as is",
			logger.SlogErr(err), "networks", currentStr)

		return n.specs
	}

	kept := make(network.InterfaceSpecList, 0, len(n.specs)+len(current))
	kept = append(kept, n.specs...)

	present := make(map[string]struct{}, len(n.specs))
	for _, spec := range n.specs {
		present[spec.InterfaceName] = struct{}{}
	}

	for _, spec := range current {
		if _, awaiting := n.awaitingRemoval[spec.InterfaceName]; !awaiting {
			continue
		}

		if _, alreadyThere := present[spec.InterfaceName]; alreadyThere {
			continue
		}

		present[spec.InterfaceName] = struct{}{}
		kept = append(kept, spec)
	}

	return kept
}

// tapProvisionByDVPExpected reports whether the launcher pod must carry the
// tap-provision-by-dvp-supported annotation. SDN keys on the mere presence of the key
// (the value is ignored) and, when it is present, provides only a veth, expecting
// virt-handler to create the TAP — which it does only on nodes whose SDN agent declares
// support via the same annotation on the Node. An unmatched pair leaves the TAP with no
// owner and the VM in a start crash-loop, so the pod annotation is gated by the node one.
// known=false means the annotation must be left untouched: the pod is unscheduled, its
// node is not visible, or SDN has already configured the pod (networks-status present) —
// flipping the mode on a configured pod would make SDN rebuild the links of a live VM.
func (h *SyncKvvmHandler) tapProvisionByDVPExpected(ctx context.Context, pod *corev1.Pod) (expected, known bool, err error) {
	if _, configured := pod.Annotations[annotations.AnnNetworksStatus]; configured {
		return false, false, nil
	}

	if pod.Spec.NodeName == "" {
		return false, false, nil
	}

	node := &corev1.Node{}
	if err := h.client.Get(ctx, types.NamespacedName{Name: pod.Spec.NodeName}, node); err != nil {
		if k8serrors.IsNotFound(err) {
			return false, false, nil
		}

		return false, false, err
	}

	_, ok := node.Annotations[annotations.AnnTapProvisionByDVPSupported]

	return ok, true, nil
}

func isActiveLauncherPod(kvvmi *virtv1.VirtualMachineInstance, pod *corev1.Pod) bool {
	if pod == nil || pod.DeletionTimestamp != nil {
		return false
	}

	if kvvmi == nil {
		return true
	}

	_, active := kvvmi.Status.ActivePods[pod.GetUID()]

	return active
}

func nonHotpluggableVolumeRefs(kvvmi *virtv1.VirtualMachineInstance) map[nameKindKey]struct{} {
	refs := make(map[nameKindKey]struct{})
	if kvvmi == nil {
		return refs
	}

	for _, v := range kvvmi.Spec.Volumes {
		if v.PersistentVolumeClaim != nil && !v.PersistentVolumeClaim.Hotpluggable ||
			v.ContainerDisk != nil && !v.ContainerDisk.Hotpluggable {
			name, kind := kvbuilder.GetOriginalDiskName(v.Name)
			if kind == "" {
				continue
			}

			refs[nameKindKey{kind: kind, name: name}] = struct{}{}
		}
	}

	return refs
}

func blockDeviceChangeTouchesRefs(change vmchange.FieldChange, refs map[nameKindKey]struct{}) bool {
	if len(refs) == 0 {
		return false
	}

	for _, ref := range blockDeviceRefsFromValue(change.CurrentValue) {
		if _, ok := refs[nameKindKey{kind: ref.Kind, name: ref.Name}]; ok {
			return true
		}
	}

	for _, ref := range blockDeviceRefsFromValue(change.DesiredValue) {
		if _, ok := refs[nameKindKey{kind: ref.Kind, name: ref.Name}]; ok {
			return true
		}
	}

	return false
}

func blockDeviceRefsFromValue(value interface{}) []v1alpha2.BlockDeviceSpecRef {
	switch v := value.(type) {
	case v1alpha2.BlockDeviceSpecRef:
		return []v1alpha2.BlockDeviceSpecRef{v}
	case []v1alpha2.BlockDeviceSpecRef:
		return v
	default:
		return nil
	}
}

func (h *SyncKvvmHandler) isPlacementPolicyChanged(allChanges vmchange.SpecChanges) bool {
	for _, c := range allChanges.GetAll() {
		switch c.Path {
		case "affinity", "nodeSelector", "tolerations", "virtualMachineClassName", "VirtualMachineClass:spec.nodeSelector", "VirtualMachineClass:spec.tolerations":
			if !equality.Semantic.DeepEqual(c.CurrentValue, c.DesiredValue) {
				return true
			}
		}
	}

	return false
}

// addMainInterfaceSpec moves a running machine to the sdn module without a restart:
// the template gets the Main interface spec for the next pod, the instance for a
// live-migration target, which takes its annotations from the instance. It reports
// whether the KVVM was patched, so the caller does not write it again from a stale read.
func (h *SyncKvvmHandler) addMainInterfaceSpec(ctx context.Context, s state.VirtualMachineState, kvvm *virtv1.VirtualMachine) (bool, error) {
	enabled, err := s.MainInterfaceSpecEnabled(ctx)
	if err != nil || !enabled {
		return false, err
	}

	kvvmi, err := s.KVVMI(ctx)
	if err != nil {
		return false, err
	}

	templateLacksSpec := !network.KVVMHasMainInterfaceSpec(kvvm)

	instanceLacksSpec := kvvmi != nil && !network.HasMainInterfaceSpec(kvvmi.Annotations)
	if !templateLacksSpec && !instanceLacksSpec {
		return false, nil
	}

	specs, err := h.mainInterfaceSpecsToAdd(ctx, s)
	if err != nil || specs == nil {
		return false, err
	}

	annotationsToSet, annotationsToRemove, err := specs.BuildNetworksAnnotations()
	if err != nil {
		return false, err
	}

	if templateLacksSpec {
		if err := h.addMainInterfaceSpecToTemplate(ctx, s, kvvm, annotationsToSet, annotationsToRemove); err != nil {
			return false, err
		}
	}
	// A pod on another address is left alone: a live-migration target created from it
	// would move to the new address while the guest answers on the old one.
	running := s.VirtualMachine().Current().Status.IPAddress
	if instanceLacksSpec && (running == "" || running == specs.MainWithAddress().IPAddress) {
		if err := h.addMainInterfaceSpecToInstance(ctx, kvvmi, annotationsToSet, annotationsToRemove); err != nil {
			return templateLacksSpec, err
		}
	}

	return templateLacksSpec, nil
}

// mainInterfaceSpecsToAdd returns nil until the Main IPAddress is labelled and
// allocated: its watch brings the machine back. A machine on a vmip moves only onto
// the mirror of the address it runs on.
func (h *SyncKvvmHandler) mainInterfaceSpecsToAdd(ctx context.Context, s state.VirtualMachineState) (network.InterfaceSpecList, error) {
	desired, err := h.resolvePodNetworks(ctx, s)
	if err != nil {
		return nil, err
	}

	mainSpec := desired.specs.MainWithAddress()
	if mainSpec == nil {
		return nil, nil
	}

	usesVMIP, err := s.UsesVMIP(ctx)
	if err != nil || !usesVMIP {
		return desired.specs, err
	}

	vmip, err := s.IPAddress(ctx)
	if err != nil || vmip == nil || vmip.Status.Address != mainSpec.IPAddress {
		return nil, err
	}

	return desired.specs, nil
}

// addMainInterfaceSpecToTemplate keeps cni.cilium.io/ipAddress: a node whose
// cni-cilium predates the Main interface spec keeps serving the address from it.
func (h *SyncKvvmHandler) addMainInterfaceSpecToTemplate(ctx context.Context, s state.VirtualMachineState, kvvm *virtv1.VirtualMachine, annotationsToSet map[string]string, annotationsToRemove []string) error {
	kvvmWithSpec := kvvm.DeepCopy()

	kvvmWithSpec.Spec.Template.ObjectMeta.Annotations = updateAnnotations(kvvmWithSpec.Spec.Template.ObjectMeta.Annotations, annotationsToSet, annotationsToRemove)
	if err := h.client.Patch(ctx, kvvmWithSpec, client.MergeFrom(kvvm)); err != nil {
		return fmt.Errorf("write the Main interface spec into the internal virtual machine: %w", err)
	}

	vm := s.VirtualMachine().Current()
	msg := "The Main network address management has been migrated to the sdn module; the running pod is not affected."
	logger.FromContext(ctx).Info(msg, "vm", vm.Name)
	h.recorder.Event(vm, corev1.EventTypeNormal, v1alpha2.ReasonMainIPAMMigrated, msg)

	return nil
}

func (h *SyncKvvmHandler) addMainInterfaceSpecToInstance(ctx context.Context, kvvmi *virtv1.VirtualMachineInstance, annotationsToSet map[string]string, annotationsToRemove []string) error {
	kvvmiWithSpec := kvvmi.DeepCopy()
	kvvmiWithSpec.SetAnnotations(updateAnnotations(kvvmiWithSpec.GetAnnotations(), annotationsToSet, annotationsToRemove))

	if err := h.client.Patch(ctx, kvvmiWithSpec, client.MergeFrom(kvvmi)); err != nil {
		return fmt.Errorf("write the Main interface spec into the internal virtual machine instance: %w", err)
	}

	return nil
}

func updateAnnotations(anno, annotationsToSet map[string]string, annotationsToRemove []string) map[string]string {
	if anno == nil {
		anno = map[string]string{}
	}

	for k, v := range annotationsToSet {
		anno[k] = v
	}

	for _, k := range annotationsToRemove {
		delete(anno, k)
	}

	return anno
}
