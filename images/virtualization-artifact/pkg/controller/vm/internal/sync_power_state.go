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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	kvvmutil "github.com/deckhouse/virtualization-controller/pkg/common/kvvm"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/powerstate"
	"github.com/deckhouse/virtualization-controller/pkg/controller/vm/internal/state"
	"github.com/deckhouse/virtualization-controller/pkg/eventrecord"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
)

const nameSyncPowerStateHandler = "SyncPowerStateHandler"

type VMAction int

const (
	Nothing VMAction = iota
	Start
	Stop
	Restart
)

func NewSyncPowerStateHandler(client client.Client, recorder eventrecord.EventRecorderLogger) *SyncPowerStateHandler {
	return &SyncPowerStateHandler{
		client:   client,
		recorder: recorder,
	}
}

type SyncPowerStateHandler struct {
	client   client.Client
	recorder eventrecord.EventRecorderLogger
}

func (h *SyncPowerStateHandler) Handle(ctx context.Context, s state.VirtualMachineState) (reconcile.Result, error) {
	log, ctx := logger.GetHandlerContext(ctx, nameSyncPowerStateHandler)

	if s.VirtualMachine().IsEmpty() {
		return reconcile.Result{}, nil
	}

	changed := s.VirtualMachine().Changed()
	if isDeletion(changed) {
		return reconcile.Result{}, nil
	}

	kvvm, err := s.KVVM(ctx)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("find the internal virtual machine: %w", err)
	}

	// The receiving KVVM runs with WaitAsReceiver until the migration completes.
	receiving, err := mayBeReceivingVM(ctx, h.client, changed, kvvm)
	if err != nil || receiving {
		return reconcile.Result{}, err
	}

	// A VM that moves to a peer cluster is not started here: its guest runs or is about to run there.
	if _, moved := peerMigrationInProgress(changed, kvvm); moved {
		return reconcile.Result{}, nil
	}

	err = h.syncPowerState(ctx, s, kvvm, changed.Spec.RunPolicy)
	if err != nil {
		err = fmt.Errorf("failed to sync powerstate: %w", err)
		log.Error(err.Error())
	}

	return reconcile.Result{}, err
}

// syncPowerState enforces runPolicy on the underlying KVVM.
func (h *SyncPowerStateHandler) syncPowerState(
	ctx context.Context,
	s state.VirtualMachineState,
	kvvm *virtv1.VirtualMachine,
	runPolicy v1alpha2.RunPolicy,
) error {
	if kvvm == nil {
		return nil
	}

	kvvmi, err := s.KVVMI(ctx)
	if err != nil {
		return fmt.Errorf("find the virtual machine instance: %w", err)
	}

	// Keep the restored start strategy while KubeVirt or receiver recovery retires the target instance.
	if kvvmi != nil && kvvmi.IsMigrationTarget() {
		return nil
	}

	if runPolicy == v1alpha2.AlwaysOnUnlessStoppedManually {
		if instanceLeftPending(kvvmi) {
			err = kvvmutil.EnsureRunStrategy(ctx, h.client, kvvm, virtv1.RunStrategyManual)
		} else if kvvmi == nil && kvvm.Spec.RunStrategy != nil && *kvvm.Spec.RunStrategy == virtv1.RunStrategyAlways {
			h.recordStartEventf(ctx, s.VirtualMachine().Current(),
				"Start initiated by controller for %v policy",
				runPolicy,
			)
		}
	} else {
		err = kvvmutil.EnsureRunStrategy(ctx, h.client, kvvm, virtv1.RunStrategyManual)
	}

	if err != nil {
		return fmt.Errorf("enforce runPolicy %s: %w", runPolicy, err)
	}

	var shutdownInfo powerstate.ShutdownInfo

	s.Shared(func(s *state.Shared) {
		shutdownInfo = s.ShutdownInfo
	})

	changed := s.VirtualMachine().Changed()
	isConfigurationApplied := virtualMachineDependenciesAreReady(changed)
	maintenance, _ := conditions.GetCondition(vmcondition.TypeMaintenance, changed.Status.Conditions)

	var vmAction VMAction

	if maintenance.Status != metav1.ConditionTrue {
		switch runPolicy {
		case v1alpha2.AlwaysOffPolicy:
			vmAction = h.handleAlwaysOffPolicy(ctx, s, kvvmi)
		case v1alpha2.AlwaysOnPolicy:
			vmAction, err = h.handleAlwaysOnPolicy(ctx, s, kvvm, kvvmi, isConfigurationApplied, shutdownInfo)
			if err != nil {
				return err
			}
		case v1alpha2.AlwaysOnUnlessStoppedManually:
			vmAction, err = h.handleAlwaysOnUnlessStoppedManuallyPolicy(ctx, s, kvvm, kvvmi, isConfigurationApplied, shutdownInfo)
			if err != nil {
				return err
			}
		case v1alpha2.ManualPolicy:
			vmAction = h.handleManualPolicy(ctx, s, kvvm, kvvmi, isConfigurationApplied, shutdownInfo)
		}
	} else {
		vmAction = Stop
	}

	switch vmAction {
	case Nothing:
		vm := s.VirtualMachine().Changed()

		cbAwaitingRestart, exist := conditions.GetCondition(vmcondition.TypeAwaitingRestartToApplyConfiguration, vm.Status.Conditions)
		if exist && cbAwaitingRestart.Status == metav1.ConditionTrue &&
			cbAwaitingRestart.ObservedGeneration == vm.GetGeneration() &&
			vm.Spec.Disruptions.RestartApprovalMode == v1alpha2.Automatic {
			log := logger.FromContext(ctx)
			h.recorder.WithLogging(log).Event(vm, corev1.EventTypeNormal, v1alpha2.ReasonVMChangesApplied, "Apply disruptive changes with restart")
			h.recorder.WithLogging(log).Event(
				vm,
				corev1.EventTypeNormal,
				v1alpha2.ReasonVMRestarted,
				"Restart initiated by controller to apply changes",
			)

			err = powerstate.RestartVM(ctx, h.client, kvvm, kvvmi, false)
			if err != nil {
				return fmt.Errorf("restart virtual machine instance to apply changes: %w", err)
			}

			return nil
		}

		return nil
	case Start:
		return h.start(ctx, s, kvvm, isConfigurationApplied)
	case Stop:
		// A stop has to stick. If the internal virtual machine is still under the create-time
		// RunStrategyAlways (see instanceLeftPending), KubeVirt would recreate the instance right
		// after it is deleted, so trade that strategy for Manual before deleting.
		if err = kvvmutil.EnsureRunStrategy(ctx, h.client, kvvm, virtv1.RunStrategyManual); err != nil {
			return fmt.Errorf("enforce runPolicy %s before stop: %w", runPolicy, err)
		}

		return h.deleteKVVMI(ctx, kvvmi)
	case Restart:
		return h.restart(ctx, s, kvvm, kvvmi, isConfigurationApplied)
	}

	return nil
}

// instanceLeftPending reports whether KubeVirt got the virtual machine instance past Pending,
// that is whether it has created the instance's pod.
//
// It gates the moment AlwaysOnUnlessStoppedManually hands power management back to this
// controller.
func instanceLeftPending(kvvmi *virtv1.VirtualMachineInstance) bool {
	// An instance being deleted is the previous one: both stop paths settle Manual before deleting it.
	if kvvmi == nil || kvvmi.DeletionTimestamp != nil {
		return false
	}

	switch kvvmi.Status.Phase {
	case virtv1.VmPhaseUnset, virtv1.Pending:
		return false
	default:
		return true
	}
}

func (h *SyncPowerStateHandler) handleAlwaysOffPolicy(
	ctx context.Context,
	s state.VirtualMachineState,
	kvvmi *virtv1.VirtualMachineInstance,
) VMAction {
	if kvvmi != nil {
		h.recordStopEventf(ctx, s.VirtualMachine().Current(),
			"Stop initiated by controller to ensure AlwaysOff policy",
		)

		return Stop
	}

	return Nothing
}

func (h *SyncPowerStateHandler) handleManualPolicy(
	ctx context.Context,
	s state.VirtualMachineState,
	kvvm *virtv1.VirtualMachine,
	kvvmi *virtv1.VirtualMachineInstance,
	isConfigurationApplied bool,
	shutdownInfo powerstate.ShutdownInfo,
) VMAction {
	if kvvmi == nil || kvvmi.DeletionTimestamp != nil || kvvmiCompleted(kvvmi) {
		if h.checkNeedStartVM(ctx, s, kvvm, isConfigurationApplied, v1alpha2.ManualPolicy) {
			return Start
		}

		if !kvvmiCompleted(kvvmi) {
			return Nothing
		}
	}

	// KubeVirt starts a Manual machine only when no instance exists, so a queued start waits
	// for the completed instance to go. Whatever stopped the guest, the queued start wins.
	if kvvmiCompleted(kvvmi) && kvvmi.DeletionTimestamp == nil && hasOnlyStartRequest(kvvm) {
		return Stop
	}

	if kvvm.Annotations[annotations.AnnVMRestartRequested] == "true" && kvvmi.Status.Phase == virtv1.Running {
		h.recordRestartEventf(ctx, s.VirtualMachine().Current(), "Restart initiated "+
			"by VirtualMachineOparation for Manual runPolicy")

		return Restart
	} else if kvvmiCompleted(kvvmi) && shutdownInfo.PodCompleted {
		if shutdownInfo.Reason == powerstate.GuestResetReason {
			h.recordRestartEventf(ctx, s.VirtualMachine().Current(), "Restart initiated by inside "+
				"the guest VirtualMachine for Manual runPolicy")

			return Restart
		}

		h.recordStopEventf(ctx, s.VirtualMachine().Current(), stopReasonMessage(shutdownInfo))

		return Stop
	}

	// The pod is gone without telling why the guest stopped, for example it was deleted before
	// it ran. Nothing else will act on the completed instance, and the instance keeps the next
	// start from running: remove it, the machine stays stopped.
	if kvvmiCompleted(kvvmi) && kvvmi.DeletionTimestamp == nil {
		vmPod, err := s.Pod(ctx)
		if err != nil {
			logger.FromContext(ctx).Error("Get the pod of the virtual machine", logger.SlogErr(err))

			return Nothing
		}

		if vmPod == nil {
			h.recordStopEventf(ctx, s.VirtualMachine().Current(), stoppedForUnknownReasonMessage)

			return Stop
		}
	}

	return Nothing
}

func (h *SyncPowerStateHandler) isVMRestarting(kvvm *virtv1.VirtualMachine) bool {
	if kvvm != nil &&
		len(kvvm.Status.StateChangeRequests) == 2 &&
		kvvm.Status.StateChangeRequests[0].Action == virtv1.StopRequest &&
		kvvm.Status.StateChangeRequests[1].Action == virtv1.StartRequest {
		return true
	}

	return false
}

func (h *SyncPowerStateHandler) handleAlwaysOnPolicy(
	ctx context.Context,
	s state.VirtualMachineState,
	kvvm *virtv1.VirtualMachine,
	kvvmi *virtv1.VirtualMachineInstance,
	isConfigurationApplied bool,
	shutdownInfo powerstate.ShutdownInfo,
) (VMAction, error) {
	if kvvmi == nil {
		if h.isVMRestarting(kvvm) {
			return Nothing, nil
		}

		if isConfigurationApplied {
			h.recordStartEventf(ctx, s.VirtualMachine().Current(), "Start initiated "+
				"by controller for AlwaysOn policy")

			return Start, nil
		}

		err := kvvmutil.AddStartAnnotation(ctx, h.client, kvvm)
		if err != nil {
			return Nothing, fmt.Errorf("add annotation to KVVM: %w", err)
		}

		return Nothing, nil
	}

	if kvvmi.DeletionTimestamp != nil {
		if h.checkNeedStartVM(ctx, s, kvvm, isConfigurationApplied, v1alpha2.AlwaysOnPolicy) {
			return Start, nil
		}

		return Nothing, nil
	}

	if kvvm.Annotations[annotations.AnnVMRestartRequested] == "true" && kvvmi.Status.Phase == virtv1.Running {
		h.recordRestartEventf(ctx, s.VirtualMachine().Current(), "Restart initiated "+
			"by VirtualMachineOparation for AlwaysOn runPolicy")

		return Restart, nil
	}

	if kvvmi.Status.Phase == virtv1.Succeeded || kvvmi.Status.Phase == virtv1.Failed {
		if shutdownInfo.PodCompleted {
			if shutdownInfo.Reason == powerstate.GuestResetReason {
				h.recordRestartEventf(ctx, s.VirtualMachine().Current(), "Restart initiated by inside "+
					"the guest VirtualMachine for AlwaysOn runPolicy")

				return Restart, nil
			}
		}

		h.recordRestartEventf(ctx, s.VirtualMachine().Current(), "Restart initiated by controller "+
			"after stopping from inside the guest VirtualMachine for AlwaysOn runPolicy")

		return Restart, nil
	}

	return Nothing, nil
}

func (h *SyncPowerStateHandler) handleAlwaysOnUnlessStoppedManuallyPolicy(
	ctx context.Context,
	s state.VirtualMachineState,
	kvvm *virtv1.VirtualMachine,
	kvvmi *virtv1.VirtualMachineInstance,
	isConfigurationApplied bool,
	shutdownInfo powerstate.ShutdownInfo,
) (VMAction, error) {
	if kvvmi == nil || kvvmi.DeletionTimestamp != nil {
		if h.checkNeedStartVM(ctx, s, kvvm, isConfigurationApplied, v1alpha2.AlwaysOnUnlessStoppedManually) {
			return Start, nil
		}

		return Nothing, nil
	}

	if kvvm.Annotations[annotations.AnnVMRestartRequested] == "true" && kvvmi.Status.Phase == virtv1.Running {
		h.recordRestartEventf(ctx, s.VirtualMachine().Current(), "Restart initiated by "+
			"VirtualMachineOparation for AlwaysOnUnlessStoppedManually runPolicy")

		return Restart, nil
	}

	vmPod, err := s.Pod(ctx)
	if err != nil {
		return Nothing, fmt.Errorf("get virtual machine pod: %w", err)
	}

	switch kvvmi.Status.Phase {
	case virtv1.Succeeded:
		if shutdownInfo.PodCompleted {
			if shutdownInfo.Reason == powerstate.GuestResetReason {
				h.recordRestartEventf(ctx, s.VirtualMachine().Current(), "Restart initiated by inside "+
					"the guest VirtualMachine for AlwaysOnUnlessStoppedManually runPolicy")

				return Restart, nil
			}

			// A deleted pod shuts the guest down through ACPI, so the guest reports the same
			// guest-shutdown as a poweroff from inside: only the pod deletion tells them apart.
			if vmPod == nil || !vmPod.GetObjectMeta().GetDeletionTimestamp().IsZero() {
				h.recordRestartEventf(ctx, s.VirtualMachine().Current(), "Restart initiated by "+
					"controller after the deletion of pod VirtualMachine for AlwaysOnUnlessStoppedManually runPolicy")

				return Restart, nil
			}

			h.recordStopEventf(ctx, s.VirtualMachine().Current(), stopReasonMessage(shutdownInfo))

			return Stop, nil
		}

		// The pod took the shutdown reason with it. This is rare: the pod protection keeps the pod
		// until its reason is read. The guest may have been powered off from inside on purpose, so
		// the machine is not brought back; removing the instance only lets the next start run.
		if vmPod == nil {
			h.recordStopEventf(ctx, s.VirtualMachine().Current(), stoppedForUnknownReasonMessage)

			return Stop, nil
		}
	case virtv1.Failed:
		h.recordRestartEventf(ctx, s.VirtualMachine().Current(), "Restart initiated by controller after "+
			"observing failed guest VirtualMachine for AlwaysOnUnlessStoppedManually runPolicy")

		return Restart, nil
	default:
		return Nothing, nil
	}

	return Nothing, nil
}

func (h *SyncPowerStateHandler) checkNeedStartVM(
	ctx context.Context,
	s state.VirtualMachineState,
	kvvm *virtv1.VirtualMachine,
	isConfigurationApplied bool,
	runPolicy v1alpha2.RunPolicy,
) bool {
	if isConfigurationApplied &&
		(kvvm.Annotations[annotations.AnnVMStartRequested] == "true" || kvvm.Annotations[annotations.AnnVMRestartRequested] == "true") {
		h.recordStartEventf(ctx, s.VirtualMachine().Current(), "Start initiated by controller for %v policy", runPolicy)
		return true
	}

	return false
}

func (h *SyncPowerStateHandler) start(
	ctx context.Context,
	s state.VirtualMachineState,
	kvvm *virtv1.VirtualMachine,
	isConfigurationApplied bool,
) error {
	if !isConfigurationApplied {
		h.recordStopEventf(ctx, s.VirtualMachine().Current(),
			"The virtual machine startup was interrupted because the provided configuration could not be applied.",
		)

		return h.interruptRunningVM(ctx, kvvm, nil)
	}

	if err := powerstate.StartVM(ctx, h.client, kvvm); err != nil {
		return fmt.Errorf("failed to start VM: %w", err)
	}

	if err := kvvmutil.RemoveStartAnnotation(ctx, h.client, kvvm); err != nil {
		return err
	}

	return kvvmutil.RemoveRestartAnnotation(ctx, h.client, kvvm)
}

func (h *SyncPowerStateHandler) restart(
	ctx context.Context,
	s state.VirtualMachineState,
	kvvm *virtv1.VirtualMachine,
	kvvmi *virtv1.VirtualMachineInstance,
	isConfigurationApplied bool,
) error {
	if !isConfigurationApplied {
		h.recordStopEventf(ctx, s.VirtualMachine().Current(),
			"The virtual machine startup was interrupted because the provided configuration could not be applied.",
		)

		return h.interruptRunningVM(ctx, kvvm, kvvmi)
	}

	if err := powerstate.SafeRestartVM(ctx, h.client, kvvm, kvvmi); err != nil {
		return fmt.Errorf("restart VM: %w", err)
	}

	if err := kvvmutil.RemoveStartAnnotation(ctx, h.client, kvvm); err != nil {
		return err
	}

	return kvvmutil.RemoveRestartAnnotation(ctx, h.client, kvvm)
}

func (h *SyncPowerStateHandler) deleteKVVMI(ctx context.Context, kvvmi *virtv1.VirtualMachineInstance) error {
	err := h.client.Delete(ctx, kvvmi)
	if err != nil && !k8serrors.IsNotFound(err) {
		return fmt.Errorf("delete KVVMI: %w", err)
	}

	return nil
}

func (h *SyncPowerStateHandler) interruptRunningVM(
	ctx context.Context,
	kvvm *virtv1.VirtualMachine,
	kvvmi *virtv1.VirtualMachineInstance,
) error {
	if kvvmi != nil {
		err := h.client.Delete(ctx, kvvmi)
		if err != nil && !k8serrors.IsNotFound(err) {
			return fmt.Errorf("stop VM: delete KVVMI: %w", err)
		}
	}

	err := kvvmutil.AddStartAnnotation(ctx, h.client, kvvm)
	if err != nil {
		return fmt.Errorf("add annotation to KVVM: %w", err)
	}

	return nil
}

func (h *SyncPowerStateHandler) Name() string {
	return nameSyncPowerStateHandler
}

func (h *SyncPowerStateHandler) recordStartEventf(ctx context.Context, obj client.Object, messageFmt string, args ...any) {
	h.recorder.WithLogging(logger.FromContext(ctx)).Eventf(
		obj,
		corev1.EventTypeNormal,
		v1alpha2.ReasonVMStarted,
		messageFmt,
		args...,
	)
}

func (h *SyncPowerStateHandler) recordStopEventf(ctx context.Context, obj client.Object, messageFmt string) {
	h.recorder.WithLogging(logger.FromContext(ctx)).Eventf(
		obj,
		corev1.EventTypeNormal,
		v1alpha2.ReasonVMStopped,
		"%s", messageFmt,
	)
}

func (h *SyncPowerStateHandler) recordRestartEventf(ctx context.Context, obj client.Object, messageFmt string) {
	h.recorder.WithLogging(logger.FromContext(ctx)).Eventf(
		obj,
		corev1.EventTypeNormal,
		v1alpha2.ReasonVMRestarted,
		"%s", messageFmt,
	)
}

func kvvmiCompleted(kvvmi *virtv1.VirtualMachineInstance) bool {
	return kvvmi != nil && (kvvmi.Status.Phase == virtv1.Succeeded || kvvmi.Status.Phase == virtv1.Failed)
}

// hasOnlyStartRequest is false for a restart in progress: its stop request makes KubeVirt
// remove the instance by itself.
func hasOnlyStartRequest(kvvm *virtv1.VirtualMachine) bool {
	return kvvm != nil &&
		len(kvvm.Status.StateChangeRequests) == 1 &&
		kvvm.Status.StateChangeRequests[0].Action == virtv1.StartRequest
}

const stoppedForUnknownReasonMessage = "The VirtualMachine stopped, and the reason is unknown. Start the VirtualMachine if it must run."

// A deleted or evicted pod shuts the guest down through ACPI, and the guest reports guest-shutdown
// as for a poweroff from inside, so a pod under deletion means the stop came from outside.
func stopReasonMessage(info powerstate.ShutdownInfo) string {
	if info.Reason == powerstate.GuestShutdownReason && info.Pod.DeletionTimestamp == nil {
		return "Stop initiated from inside the guest VirtualMachine"
	}

	return "The VirtualMachine was stopped from outside the guest OS."
}
