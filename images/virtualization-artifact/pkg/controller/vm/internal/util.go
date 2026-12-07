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
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/virtualization-controller/pkg/common"
	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
)

func isDeletion(vm *v1alpha2.VirtualMachine) bool {
	return vm == nil || !vm.GetDeletionTimestamp().IsZero()
}

type updaterProtection func(p *service.ProtectionService) func(ctx context.Context, objs ...client.Object) error

func addAllUnknown(vm *v1alpha2.VirtualMachine, conds ...vmcondition.Type) (update bool) {
	for _, cond := range conds {
		if conditions.HasCondition(cond, vm.Status.Conditions) {
			continue
		}

		cb := conditions.NewConditionBuilder(cond).
			Generation(vm.GetGeneration()).
			Reason(conditions.ReasonUnknown).
			Status(metav1.ConditionUnknown)
		conditions.SetCondition(cb, &vm.Status.Conditions)

		update = true
	}

	return update
}

func conditionStatus(status string) metav1.ConditionStatus {
	status = strings.ToLower(status)
	switch {
	case strings.Contains(status, "true"):
		return metav1.ConditionTrue
	case strings.Contains(status, "false"):
		return metav1.ConditionFalse
	default:
		return metav1.ConditionUnknown
	}
}

func isVMPending(kvvm *virtv1.VirtualMachine) bool {
	return getPhase(nil, kvvm) == v1alpha2.MachinePending
}

func isVMStopped(kvvm *virtv1.VirtualMachine) bool {
	return getPhase(nil, kvvm) == v1alpha2.MachineStopped
}

func isKVVMICreated(kvvm *virtv1.VirtualMachine) bool {
	return kvvm != nil && kvvm.Status.Created
}

// isKVVMIAlive reports whether the internal virtual machine instance is a machine that is
// running or on its way up, as opposed to one that has already finished or is being deleted.
func isKVVMIAlive(kvvmi *virtv1.VirtualMachineInstance) bool {
	return kvvmi != nil && kvvmi.DeletionTimestamp == nil && !kvvmiCompleted(kvvmi)
}

// isKVVMStartExpected reports whether KubeVirt is going to create a new instance for the KVVM:
// its run strategy is not Manual, or a start or restart was requested.
func isKVVMStartExpected(kvvm *virtv1.VirtualMachine) bool {
	if kvvm.Spec.RunStrategy == nil || *kvvm.Spec.RunStrategy != virtv1.RunStrategyManual {
		return true
	}

	if kvvm.Annotations[annotations.AnnVMStartRequested] == "true" || kvvm.Annotations[annotations.AnnVMRestartRequested] == "true" {
		return true
	}

	return slices.ContainsFunc(kvvm.Status.StateChangeRequests, func(r virtv1.VirtualMachineStateChangeRequest) bool {
		return r.Action == virtv1.StartRequest
	})
}

func getPhase(vm *v1alpha2.VirtualMachine, kvvm *virtv1.VirtualMachine) v1alpha2.MachinePhase {
	if kvvm == nil {
		return v1alpha2.MachinePending
	}

	if handler, exists := mapPhases[kvvm.Status.PrintableStatus]; exists {
		return handler(vm, kvvm)
	}

	return v1alpha2.MachinePending
}

type PhaseGetter func(vm *v1alpha2.VirtualMachine, kvvm *virtv1.VirtualMachine) v1alpha2.MachinePhase

var mapPhases = map[virtv1.VirtualMachinePrintableStatus]PhaseGetter{
	// VirtualMachineStatusStopped indicates that the virtual machine is currently stopped and isn't expected to start.
	virtv1.VirtualMachineStatusStopped: func(vm *v1alpha2.VirtualMachine, kvvm *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		if vm == nil {
			return v1alpha2.MachineStopped
		}

		if !virtualMachineDependenciesAreReady(vm) && kvvm.Annotations[annotations.AnnVMStartRequested] == "true" {
			return v1alpha2.MachinePending
		}

		// Keep showing Pending instead of a transient Stopped only while the KVVM is actually expected
		// to auto-start. For AlwaysOnUnlessStoppedManually, RunStrategy=Manual without a pending
		// start/restart request means the VM is deliberately kept stopped (e.g. restored from a snapshot
		// of a manually stopped VM); reporting Pending here would latch forever and block vmop Start,
		// which is applicable only in the Stopped phase.
		if vm.Status.Phase == v1alpha2.MachinePending {
			switch vm.Spec.RunPolicy {
			case v1alpha2.AlwaysOnPolicy:
				return v1alpha2.MachinePending
			case v1alpha2.AlwaysOnUnlessStoppedManually:
				if kvvm.Spec.RunStrategy == nil || *kvvm.Spec.RunStrategy != virtv1.RunStrategyManual ||
					kvvm.Annotations[annotations.AnnVMStartRequested] == "true" ||
					kvvm.Annotations[annotations.AnnVMRestartRequested] == "true" {
					return v1alpha2.MachinePending
				}
			}
		}

		return v1alpha2.MachineStopped
	},
	// VirtualMachineStatusProvisioning indicates that cluster resources associated with the virtual machine are being provisioned and prepared.
	virtv1.VirtualMachineStatusProvisioning: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachineStarting
	},
	// VirtualMachineStatusStarting indicates that the virtual machine is being prepared for running.
	virtv1.VirtualMachineStatusStarting: func(_ *v1alpha2.VirtualMachine, kvvm *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		synchronizedCondition, _ := conditions.GetKVVMCondition(conditions.VirtualMachineSynchronized, kvvm.Status.Conditions)

		if synchronizedCondition.Reason == failedCreatePodReason || synchronizedCondition.Reason == failedBackendStorageCreateReason {
			return v1alpha2.MachinePending
		}

		return v1alpha2.MachineStarting
	},
	// VirtualMachineStatusRunning indicates that the virtual machine is running.
	virtv1.VirtualMachineStatusRunning: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachineRunning
	},
	// VirtualMachineStatusPaused indicates that the virtual machine is paused.
	virtv1.VirtualMachineStatusPaused: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachinePause
	},
	// VirtualMachineStatusStopping indicates that the virtual machine is in the process of being stopped.
	virtv1.VirtualMachineStatusStopping: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachineStopping
	},
	// VirtualMachineStatusTerminating indicates that the virtual machine and its associated resources are being deleted.
	virtv1.VirtualMachineStatusTerminating: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachineTerminating
	},
	// VirtualMachineStatusCrashLoopBackOff indicates that the virtual machine is currently in a crash loop waiting to be retried.
	virtv1.VirtualMachineStatusCrashLoopBackOff: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachinePending
	},
	// VirtualMachineStatusMigrating indicates that the virtual machine is in the process of being migrated
	// to another host.
	virtv1.VirtualMachineStatusMigrating: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachineMigrating
	},
	// VirtualMachineStatusUnknown indicates that the state of the virtual machine could not be obtained,
	// typically due to an error in communicating with the host on which it's running.
	virtv1.VirtualMachineStatusUnknown: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachinePending
	},
	// VirtualMachineStatusUnschedulable indicates that an error has occurred while scheduling the virtual machine,
	// e.g. due to unsatisfiable resource requests or unsatisfiable scheduling constraints.
	virtv1.VirtualMachineStatusUnschedulable: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachinePending
	},
	// VirtualMachineStatusErrImagePull indicates that an error has occurred while pulling an image for
	// a containerDisk VM volume.
	virtv1.VirtualMachineStatusErrImagePull: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachinePending
	},
	// VirtualMachineStatusImagePullBackOff indicates that an error has occurred while pulling an image for
	// a containerDisk VM volume, and that kubelet is backing off before retrying.
	virtv1.VirtualMachineStatusImagePullBackOff: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachinePending
	},
	// VirtualMachineStatusPvcNotFound indicates that the virtual machine references a PVC volume which doesn't exist.
	virtv1.VirtualMachineStatusPvcNotFound: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachinePending
	},
	// KubeVirt keeps this status reason for compatibility with older volume flows.
	virtv1.VirtualMachineStatusDataVolumeError: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachinePending
	},
	// VirtualMachineStatusWaitingForVolumeBinding indicates that some PersistentVolumeClaims backing
	// the virtual machine volume are still not bound.
	virtv1.VirtualMachineStatusWaitingForVolumeBinding: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachinePending
	},
	// VirtualMachineStatusWaitingForReceiver indicates that this virtual machine is a receiver VM and
	// migration should start next.
	virtv1.VirtualMachineStatusWaitingForReceiver: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachineMigrating
	},

	kvvmEmptyPhase: func(_ *v1alpha2.VirtualMachine, _ *virtv1.VirtualMachine) v1alpha2.MachinePhase {
		return v1alpha2.MachinePending
	},
}

const (
	kvvmEmptyPhase                   virtv1.VirtualMachinePrintableStatus = ""
	failedCreatePodReason            string                               = "FailedCreate"
	failedBackendStorageCreateReason string                               = "FailedBackendStorageCreate"
)

func getKVMIReadyReason(kvmiReason string) conditions.Stringer {
	if r, ok := mapReasons[kvmiReason]; ok {
		return r
	}

	if kvmiReason == "" {
		return conditions.ReasonUnknown
	}

	return conditions.CommonReason(kvmiReason)
}

var mapReasons = map[string]vmcondition.RunningReason{
	// PodTerminatingReason indicates on the Ready condition on the VMI if the underlying pod is terminating
	virtv1.PodTerminatingReason: vmcondition.ReasonPodTerminating,
	// PodNotExistsReason indicates on the Ready condition on the VMI if the underlying pod does not exist
	virtv1.PodNotExistsReason: vmcondition.ReasonPodNotFound,
	// PodConditionMissingReason indicates on the Ready condition on the VMI if the underlying pod does not report a Ready condition
	virtv1.PodConditionMissingReason: vmcondition.ReasonPodConditionMissing,
	// GuestNotRunningReason indicates on the Ready condition on the VMI if the underlying guest VM is not running
	virtv1.GuestNotRunningReason: vmcondition.ReasonGuestNotRunning,
}

func isPodStartedError(vm *virtv1.VirtualMachine) bool {
	if synchronized := synchronizedError(vm); synchronized != nil &&
		(synchronized.Reason == failedCreatePodReason || synchronized.Reason == failedBackendStorageCreateReason) {
		return true
	}

	return slices.Contains([]virtv1.VirtualMachinePrintableStatus{
		virtv1.VirtualMachineStatusErrImagePull,
		virtv1.VirtualMachineStatusImagePullBackOff,
		virtv1.VirtualMachineStatusCrashLoopBackOff,
		virtv1.VirtualMachineStatusUnschedulable,
		virtv1.VirtualMachineStatusDataVolumeError,
		virtv1.VirtualMachineStatusPvcNotFound,
	}, vm.Status.PrintableStatus)
}

func isInternalVirtualMachineError(phase virtv1.VirtualMachinePrintableStatus) bool {
	return slices.Contains([]virtv1.VirtualMachinePrintableStatus{
		virtv1.VirtualMachineStatusErrImagePull,
		virtv1.VirtualMachineStatusImagePullBackOff,
		virtv1.VirtualMachineStatusDataVolumeError,
		virtv1.VirtualMachineStatusPvcNotFound,
		virtv1.VirtualMachineStatusCrashLoopBackOff,
		virtv1.VirtualMachineStatusUnknown,
	}, phase)
}

// synchronizedError returns the internal instance Synchronized condition when it reports a failure.
func synchronizedError(kvvm *virtv1.VirtualMachine) *virtv1.VirtualMachineCondition {
	c := service.GetKVVMCondition(string(virtv1.VirtualMachineInstanceSynchronized), kvvm.Status.Conditions)
	if c != nil && c.Status == corev1.ConditionFalse {
		return c
	}

	return nil
}

var vmPrintableStatusMessages = map[virtv1.VirtualMachinePrintableStatus]string{
	virtv1.VirtualMachineStatusErrImagePull:     "Cannot pull the image for one of the virtual machine's disks.",
	virtv1.VirtualMachineStatusImagePullBackOff: "Cannot pull the image for one of the virtual machine's disks.",
	virtv1.VirtualMachineStatusCrashLoopBackOff: "The virtual machine repeatedly fails to start.",
	virtv1.VirtualMachineStatusUnschedulable:    "The virtual machine cannot be scheduled onto any node.",
	virtv1.VirtualMachineStatusDataVolumeError:  "Provisioning a disk for the virtual machine failed.",
	virtv1.VirtualMachineStatusPvcNotFound:      "Storage for one of the virtual machine's disks was not found.",
	virtv1.VirtualMachineStatusUnknown:          "The virtual machine state is temporarily unknown.",
}

// vmStartupMessage returns a user-facing reason why the virtual machine has not started.
func vmStartupMessage(kvvm *virtv1.VirtualMachine) string {
	synchronized := synchronizedError(kvvm)
	if synchronized != nil && synchronized.Reason == failedBackendStorageCreateReason {
		msg := "Cannot provision storage for the virtual machine's Secure Boot state"
		if synchronized.Message != "" {
			msg = fmt.Sprintf("%s: %s", msg, strings.TrimRight(synchronized.Message, "."))
		}

		return msg + "."
	}

	if synchronized != nil && synchronized.Reason == failedCreatePodReason {
		if msg := quotaExceededStartupMessage(synchronized.Message); msg != "" {
			return msg
		}

		return "Cannot start the virtual machine: creating its instance failed."
	}

	if msg, ok := vmPrintableStatusMessages[kvvm.Status.PrintableStatus]; ok {
		return msg
	}

	return "The virtual machine failed to start."
}

// quotaExceededStartupMessage explains a ResourceQuota refusal of the virtual machine pod, or returns ""
// when the refusal is not a quota one or any of its values cannot be read.
func quotaExceededStartupMessage(refusal string) string {
	quota := common.ParseQuotaExceeded(refusal)
	if quota == nil {
		return ""
	}

	requested, okRequested := parseQuotaResources(quota.Requested)
	used, okUsed := parseQuotaResources(quota.Used)

	limited, okLimited := parseQuotaResources(quota.Limited)
	if !okRequested || !okUsed || !okLimited {
		return ""
	}

	shortages := make([]string, 0, len(requested))
	for _, r := range requested {
		u, hasUsed := used.get(r.name)

		l, hasLimited := limited.get(r.name)
		if !hasUsed || !hasLimited {
			return ""
		}

		available := l.DeepCopy()
		available.Sub(u)

		if available.Sign() < 0 {
			available.Set(0)
		}

		shortages = append(shortages, fmt.Sprintf("%s: required %s, available %s", r.name, r.value.String(), roundDownQuantity(available)))
	}

	return fmt.Sprintf("Cannot start the virtual machine because ResourceQuota %q has insufficient %s. Free resources in the namespace or ask the administrator to raise the quota.",
		quota.Name, strings.Join(shortages, ", "))
}

type quotaResource struct {
	name  string
	value resource.Quantity
}

// parseQuotaResources reads the "requests.cpu=2,requests.memory=8Gi" list of a quota refusal in its order.
func parseQuotaResources(list string) (quotaResourceList, bool) {
	var resources quotaResourceList

	for _, item := range strings.Split(list, ",") {
		name, value, found := strings.Cut(strings.TrimSpace(item), "=")
		if !found || name == "" {
			return nil, false
		}

		q, err := resource.ParseQuantity(value)
		if err != nil {
			return nil, false
		}

		resources = append(resources, quotaResource{name: name, value: q})
	}

	return resources, len(resources) > 0
}

type quotaResourceList []quotaResource

func (l quotaResourceList) get(name string) (resource.Quantity, bool) {
	for _, r := range l {
		if r.name == name {
			return r.value, true
		}
	}

	return resource.Quantity{}, false
}

// roundDownQuantity prints a binary quantity with one decimal in its largest unit, rounded down so the
// free amount is never overstated: 2737831920 bytes become 2.5Gi.
func roundDownQuantity(q resource.Quantity) string {
	if q.Format != resource.BinarySI {
		return q.String()
	}

	value := q.Value()

	units := []string{"Pi", "Ti", "Gi", "Mi", "Ki"}
	for i, unit := range units {
		size := int64(1) << (10 * (len(units) - i))
		if value < size {
			continue
		}

		whole, tenth := value/size, value%size*10/size
		if tenth == 0 {
			return fmt.Sprintf("%d%s", whole, unit)
		}

		return fmt.Sprintf("%d.%d%s", whole, tenth, unit)
	}

	return q.String()
}

// vmStartupDetail returns the raw internal detail for logs and events.
func vmStartupDetail(kvvm *virtv1.VirtualMachine, kvvmi *virtv1.VirtualMachineInstance) string {
	parts := []string{fmt.Sprintf("printableStatus=%q", kvvm.Status.PrintableStatus)}
	if kvvmi != nil {
		parts = append(parts, fmt.Sprintf("vmiPhase=%q", kvvmi.Status.Phase))
	}

	if synchronized := synchronizedError(kvvm); synchronized != nil && synchronized.Message != "" {
		parts = append(parts, fmt.Sprintf("synchronized=%q: %s", synchronized.Reason, synchronized.Message))
	}

	return strings.Join(parts, ", ")
}

func podFinal(pod corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}

// podStale reports whether the virt-launcher pod no longer backs the virtual machine
// instance and can be released: a pod the migration left behind on the source node, or
// the target pod of a migration that never took over.
//
// Such a pod may hang forever in the Running or Unknown phase when its kubelet is
// unreachable, so the terminal phase alone is not enough to tell it is disposable.
func podStale(pod, activePod *corev1.Pod, kvvmi *virtv1.VirtualMachineInstance) bool {
	if pod == nil || activePod == nil || kvvmi == nil {
		return false
	}

	if pod.GetUID() == activePod.GetUID() {
		return false
	}

	if ms := kvvmi.Status.MigrationState; ms != nil {
		if pod.GetName() == ms.TargetPod || pod.GetName() == ms.SourcePod {
			// Both pods back the instance while the migration is in flight; once it is
			// over, the one that did not win is disposable.
			return ms.Completed || ms.Failed
		}
	}

	// KubeVirt records the migration only after the target pod is created, so a pod
	// younger than the active one is an incoming target rather than a leftover.
	return !pod.GetCreationTimestamp().After(activePod.GetCreationTimestamp().Time)
}

// virtualMachineDependenciesAreReady returns whether VM
func virtualMachineDependenciesAreReady(vm *v1alpha2.VirtualMachine) bool {
	for _, c := range vm.Status.Conditions {
		switch vmcondition.Type(c.Type) {
		case vmcondition.TypeBlockDevicesReady:
			if c.Status != metav1.ConditionTrue && c.Reason != vmcondition.ReasonWaitingForWaitForFirstConsumerBlockDevicesToBeReady.String() {
				return false
			}

		case vmcondition.TypeSnapshotting:
			if c.Status == metav1.ConditionTrue && c.Reason == vmcondition.ReasonSnapshottingInProgress.String() {
				return false
			}

		case vmcondition.TypeIPAddressReady:
			if c.Status != metav1.ConditionTrue && c.Reason != vmcondition.ReasonIPAddressNotAssigned.String() {
				return false
			}

		case vmcondition.TypeProvisioningReady,
			vmcondition.TypeClassReady:
			if c.Status != metav1.ConditionTrue {
				return false
			}

		case vmcondition.TypeSizingPolicyMatched:
			if c.Status != metav1.ConditionTrue {
				return false
			}

		case vmcondition.TypeMACAddressReady:
			if c.Status != metav1.ConditionTrue {
				return false
			}

		case vmcondition.TypeNetworkReady:
			if c.Status == metav1.ConditionFalse && c.Reason == vmcondition.ReasonSDNModuleDisabled.String() {
				return false
			}
		}
	}

	return true
}
