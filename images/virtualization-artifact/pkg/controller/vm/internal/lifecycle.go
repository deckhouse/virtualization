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
	"errors"
	"fmt"
	"log/slog"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	podutil "github.com/deckhouse/virtualization-controller/pkg/common/pod"
	commonvm "github.com/deckhouse/virtualization-controller/pkg/common/vm"
	commonvmop "github.com/deckhouse/virtualization-controller/pkg/common/vmop"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service"
	"github.com/deckhouse/virtualization-controller/pkg/controller/vm/internal/state"
	"github.com/deckhouse/virtualization-controller/pkg/controller/vm/internal/watcher"
	"github.com/deckhouse/virtualization-controller/pkg/eventrecord"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
)

const nameLifeCycleHandler = "LifeCycleHandler"

func NewLifeCycleHandler(client client.Client, recorder eventrecord.EventRecorderLogger) *LifeCycleHandler {
	return &LifeCycleHandler{
		client:   client,
		recorder: recorder,
	}
}

type LifeCycleHandler struct {
	client   client.Client
	recorder eventrecord.EventRecorderLogger
}

const eventReasonBlockDeviceAttachError = "BlockDeviceAttachError"

type VMPodVolumeError struct {
	Reason  string
	Message string
}

func (e *VMPodVolumeError) Error() string {
	return fmt.Sprintf("error attaching block devices to virtual machine: %s: %s", e.Reason, e.Message)
}

func (h *LifeCycleHandler) Handle(ctx context.Context, s state.VirtualMachineState) (reconcile.Result, error) {
	if s.VirtualMachine().IsEmpty() {
		return reconcile.Result{}, nil
	}

	current := s.VirtualMachine().Current()
	changed := s.VirtualMachine().Changed()

	defer func() {
		if len(changed.Status.Conditions) == 0 {
			changed.Status.ObservedGeneration = changed.GetGeneration()
			return
		}

		gen := changed.Status.Conditions[0].ObservedGeneration
		for _, c := range changed.Status.Conditions {
			if gen != c.ObservedGeneration {
				return
			}
		}

		changed.Status.ObservedGeneration = gen
	}()

	if isDeletion(current) {
		changed.Status.Phase = v1alpha2.MachineTerminating
		return reconcile.Result{}, nil
	}

	if updated := addAllUnknown(changed, vmcondition.TypeRunning); updated || changed.Status.Phase == "" {
		changed.Status.Phase = v1alpha2.MachinePending
		return reconcile.Result{RequeueAfter: time.Second}, nil
	}

	kvvm, err := s.KVVM(ctx)
	if err != nil {
		return reconcile.Result{}, err
	}

	changed.Status.Phase = getPhase(changed, kvvm)

	kvvmi, err := s.KVVMI(ctx)
	if err != nil {
		return reconcile.Result{}, err
	}

	if err = h.syncPeerMigrationPhase(ctx, changed, kvvm, kvvmi); err != nil {
		return reconcile.Result{}, err
	}

	pod, err := s.Pod(ctx)
	if err != nil {
		return reconcile.Result{}, err
	}

	log := logger.FromContext(ctx).With(logger.SlogHandler(nameLifeCycleHandler))

	return reconcile.Result{}, h.syncRunning(ctx, changed, kvvm, kvvmi, pod, log)
}

// syncPeerMigrationPhase shows a move to a peer cluster as one migration: the receiving KVVM starts its instance on
// the way, and the source instance runs on for a moment after the guest left it. Only the state of the
// migration of the move counts: the VMI keeps the state of the migration it arrived with, and the KVVM may
// report Running after the switchover before the VMI reports it.
func (h *LifeCycleHandler) syncPeerMigrationPhase(ctx context.Context, changed *v1alpha2.VirtualMachine, kvvm *virtv1.VirtualMachine, kvvmi *virtv1.VirtualMachineInstance) error {
	switch {
	case changed.Status.Phase == v1alpha2.MachineStarting && isReceivingKVVM(kvvm):
		changed.Status.Phase = v1alpha2.MachineMigrating
	case commonvm.PeerMigrationVMOP(kvvm) != "" && kvvmi != nil && kvvmi.Status.MigrationState != nil:
		var vmim virtv1.VirtualMachineInstanceMigration

		err := h.client.Get(ctx, types.NamespacedName{Namespace: changed.Namespace, Name: commonvmop.MigrationName(commonvm.PeerMigrationVMOP(kvvm))}, &vmim)
		if client.IgnoreNotFound(err) != nil {
			return err
		}

		state := kvvmi.Status.MigrationState
		switch {
		case err != nil || state.MigrationUID != vmim.UID:
		case state.Completed && !state.Failed:
			changed.Status.Phase = v1alpha2.MachineStopped
		case !state.Completed && changed.Status.Phase == v1alpha2.MachineRunning:
			changed.Status.Phase = v1alpha2.MachineMigrating
		}
	}

	return nil
}

func (h *LifeCycleHandler) Name() string {
	return nameLifeCycleHandler
}

func (h *LifeCycleHandler) syncRunning(ctx context.Context, vm *v1alpha2.VirtualMachine, kvvm *virtv1.VirtualMachine, kvvmi *virtv1.VirtualMachineInstance, pod *corev1.Pod, log *slog.Logger) error {
	cb := conditions.NewConditionBuilder(vmcondition.TypeRunning).Generation(vm.GetGeneration())

	if pod != nil && pod.Status.Message != "" {
		cb.Status(metav1.ConditionFalse).
			Reason(vmcondition.ReasonPodNotStarted).
			Message(fmt.Sprintf("%s: %s", pod.Status.Reason, pod.Status.Message))
		conditions.SetCondition(cb, &vm.Status.Conditions)

		return nil
	}

	volumeError := h.checkVMPodVolumeErrors(ctx, vm, log)

	var vmPodVolumeErr *VMPodVolumeError
	switch {
	// Kubelet retries these errors and some CSI drivers fail every first attempt: Running must not flap for a running guest.
	case errors.As(volumeError, &vmPodVolumeErr) && isKVVMIRunning(kvvmi):
		h.recorder.Event(vm, corev1.EventTypeWarning, eventReasonBlockDeviceAttachError, service.CapitalizeFirstLetter(volumeError.Error()))
	case errors.As(volumeError, &vmPodVolumeErr):
		cb.Status(metav1.ConditionFalse).
			Reason(vmcondition.ReasonPodNotStarted).
			Message(service.CapitalizeFirstLetter(volumeError.Error()))
		conditions.SetCondition(cb, &vm.Status.Conditions)

		return nil
	case volumeError != nil:
		return volumeError
	}

	if kvvm != nil {
		podScheduled := service.GetKVVMCondition(string(corev1.PodScheduled), kvvm.Status.Conditions)
		if podScheduled != nil && podScheduled.Status == corev1.ConditionFalse {
			vm.Status.Phase = v1alpha2.MachinePending
			if podScheduled.Message != "" {
				cb.Status(metav1.ConditionFalse).
					Reason(vmcondition.ReasonPodNotStarted).
					Message(fmt.Sprintf("Could not schedule the virtual machine: %s: %s", podScheduled.Reason, podScheduled.Message))
				conditions.SetCondition(cb, &vm.Status.Conditions)
			}

			return nil
		}

		if isPodStartedError(kvvm) {
			log.Error("Virtual machine pod failed to start: " + vmStartupDetail(kvvm, kvvmi))
			cb.Status(metav1.ConditionFalse).
				Reason(vmcondition.ReasonPodNotStarted).
				Message(vmStartupMessage(kvvm))
			conditions.SetCondition(cb, &vm.Status.Conditions)

			return nil
		}

		if isInternalVirtualMachineError(kvvm.Status.PrintableStatus) {
			detail := vmStartupDetail(kvvm, kvvmi)
			log.Error("Internal virtual machine error: " + detail)
			h.recorder.Event(vm, corev1.EventTypeWarning, vmcondition.ReasonInternalVirtualMachineError.String(), detail)

			cb.
				Status(metav1.ConditionFalse).
				Reason(vmcondition.ReasonInternalVirtualMachineError).
				Message(vmStartupMessage(kvvm))
			conditions.SetCondition(cb, &vm.Status.Conditions)

			return nil
		}
	}

	if kvvmi != nil && vm.Status.Phase == v1alpha2.MachineRunning {
		vm.Status.Versions.Libvirt = kvvmi.Annotations[annotations.AnnLibvirtVersion]
		vm.Status.Versions.Qemu = kvvmi.Annotations[annotations.AnnQemuVersion]
	}

	if kvvmi != nil && vm.Status.Phase != v1alpha2.MachineStopped {
		vm.Status.Node = kvvmi.Status.NodeName

		if vm.Status.Phase == v1alpha2.MachineRunning {
			// The node stopped reporting readiness: the virtual machine may still be running
			// there, but nothing can confirm it. Unknown, not False: the platform does not know,
			// and the instance stays where it is until the node returns or someone fences it.
			nodeUnresponsive, nodeMessage, err := isNodeUnresponsive(ctx, h.client, kvvmi.Status.NodeName)
			if err != nil {
				return err
			}

			if nodeUnresponsive {
				cb.Status(metav1.ConditionUnknown).
					Reason(vmcondition.ReasonNodeUnresponsive).
					Message(nodeMessage)
				conditions.SetCondition(cb, &vm.Status.Conditions)

				return nil
			}

			cb.Reason(vmcondition.ReasonVirtualMachineRunning).Status(metav1.ConditionTrue)

			for _, c := range kvvmi.Status.Conditions {
				if c.Type == "BootFailed" {
					cb.Status(conditionStatus(string(c.Status))).
						Reason(vmcondition.ReasonNoBootableDeviceFound).
						Message(fmt.Sprintf("Among all the virtual machine’s block devices, there is no device from which it can boot. Check OS image is compatible with the chosen bootloader %q.", vm.Spec.Bootloader))
					conditions.SetCondition(cb, &vm.Status.Conditions)

					return nil
				}
			}

			conditions.SetCondition(cb, &vm.Status.Conditions)

			return nil
		}

		if paused, message := getPausedMessage(kvvmi); paused {
			cb.Status(metav1.ConditionFalse).
				Reason(vmcondition.ReasonVirtualMachinePaused).
				Message(message)
			conditions.SetCondition(cb, &vm.Status.Conditions)

			return nil
		}

		for _, c := range kvvmi.Status.Conditions {
			if c.Type == virtv1.VirtualMachineInstanceReady {
				reason := getKVMIReadyReason(c.Reason)
				if c.Status == corev1.ConditionTrue && c.Reason == "" {
					reason = vmcondition.ReasonVirtualMachineRunning
				}

				cb.Status(conditionStatus(string(c.Status))).
					Reason(reason).
					Message(c.Message)
				conditions.SetCondition(cb, &vm.Status.Conditions)

				return nil
			}
		}
	} else {
		vm.Status.Node = ""
	}

	cb.Reason(vmcondition.ReasonVirtualMachineNotRunning).Status(metav1.ConditionFalse)
	conditions.SetCondition(cb, &vm.Status.Conditions)

	return nil
}

// Reasons of the Paused condition of the internal virtual machine instance.
const (
	pausedByUserReason             = "PausedByUser"
	pausedByMigrationMonitorReason = "PausedByMigrationMonitor"
	pausedIOErrorReason            = "PausedIOError"
)

// getPausedMessage reports whether the virtual machine is paused and explains why.
func getPausedMessage(kvvmi *virtv1.VirtualMachineInstance) (bool, string) {
	for _, c := range kvvmi.Status.Conditions {
		if c.Type != virtv1.VirtualMachineInstancePaused || c.Status != corev1.ConditionTrue {
			continue
		}

		switch c.Reason {
		case pausedByUserReason:
			return true, "The virtual machine is paused on request."
		case pausedByMigrationMonitorReason:
			return true, "The virtual machine is paused to complete the live migration: its memory changes faster than it can be transferred to the destination node. It resumes once the migration ends."
		case pausedIOErrorReason:
			return true, "The virtual machine is paused due to a disk I/O error. Check that the storage of its disks is available and has free space."
		default:
			return true, "The virtual machine is paused."
		}
	}

	return false, ""
}

func (h *LifeCycleHandler) checkVMPodVolumeErrors(ctx context.Context, vm *v1alpha2.VirtualMachine, log *slog.Logger) error {
	var pods []corev1.Pod

	processedPodNames := make(map[string]struct{})

	var launcherPods corev1.PodList

	err := h.client.List(ctx, &launcherPods, &client.ListOptions{
		Namespace: vm.Namespace,
		LabelSelector: labels.SelectorFromSet(map[string]string{
			virtv1.DeprecatedVirtualMachineNameLabel: vm.Name,
		}),
	})
	if err != nil {
		log.Error("Failed to list launcher pods", "error", err)
		return err
	}

	for _, pod := range launcherPods.Items {
		if _, exists := processedPodNames[pod.Name]; exists {
			continue
		}

		processedPodNames[pod.Name] = struct{}{}
		pods = append(pods, pod)
	}

	kvvmi := &virtv1.VirtualMachineInstance{}

	err = h.client.Get(ctx, types.NamespacedName{Name: vm.Name, Namespace: vm.Namespace}, kvvmi)
	if err != nil && !apierrors.IsNotFound(err) {
		log.Error("Failed to get KVVMI for hotplug pod resolution", "error", err)
		return err
	}

	if err == nil {
		for _, vs := range kvvmi.Status.VolumeStatus {
			if vs.HotplugVolume == nil || vs.HotplugVolume.AttachPodName == "" {
				continue
			}

			if _, exists := processedPodNames[vs.HotplugVolume.AttachPodName]; exists {
				continue
			}

			attachPod := &corev1.Pod{}

			err := h.client.Get(ctx, types.NamespacedName{
				Name:      vs.HotplugVolume.AttachPodName,
				Namespace: vm.Namespace,
			}, attachPod)
			if err != nil {
				if apierrors.IsNotFound(err) {
					continue
				}

				log.Error("Failed to get hotplug pod", "error", err, "pod", vs.HotplugVolume.AttachPodName)

				return err
			}

			if vs.HotplugVolume.AttachPodUID != "" && attachPod.UID != vs.HotplugVolume.AttachPodUID {
				continue
			}

			processedPodNames[attachPod.Name] = struct{}{}
			pods = append(pods, *attachPod)
		}
	}

	for _, pod := range pods {
		if !podutil.IsContainerCreating(&pod) {
			continue
		}

		lastEvent, err := podutil.GetLastPodEvent(ctx, h.client, &pod)
		if err != nil {
			log.Error("Failed to get last pod event", "error", err)
			return err
		}

		if lastEvent != nil && watcher.IsVolumeErrorReason(lastEvent.Reason) {
			return &VMPodVolumeError{
				Reason:  lastEvent.Reason,
				Message: lastEvent.Message,
			}
		}
	}

	return nil
}
