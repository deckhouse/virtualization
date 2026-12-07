/*
Copyright 2026 Flant JSC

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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"
	virtv1 "kubevirt.io/api/core/v1"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

var _ = Describe("isPodStartedError", func() {
	newKVVMWithSynchronized := func(reason string) *virtv1.VirtualMachine {
		return &virtv1.VirtualMachine{
			Status: virtv1.VirtualMachineStatus{
				Conditions: []virtv1.VirtualMachineCondition{
					{
						Type:   virtv1.VirtualMachineConditionType(virtv1.VirtualMachineInstanceSynchronized),
						Status: corev1.ConditionFalse,
						Reason: reason,
					},
				},
			},
		}
	}

	It("detects backend storage creation failure", func() {
		Expect(isPodStartedError(newKVVMWithSynchronized(failedBackendStorageCreateReason))).To(BeTrue())
	})

	It("detects pod creation failure", func() {
		Expect(isPodStartedError(newKVVMWithSynchronized(failedCreatePodReason))).To(BeTrue())
	})

	It("ignores unrelated synchronized reasons", func() {
		Expect(isPodStartedError(newKVVMWithSynchronized("SomethingElse"))).To(BeFalse())
	})
})

var _ = Describe("vmStartupMessage", func() {
	kvvmSynchronized := func(reason, message string) *virtv1.VirtualMachine {
		return &virtv1.VirtualMachine{
			Status: virtv1.VirtualMachineStatus{
				Conditions: []virtv1.VirtualMachineCondition{
					{
						Type:    virtv1.VirtualMachineConditionType(virtv1.VirtualMachineInstanceSynchronized),
						Status:  corev1.ConditionFalse,
						Reason:  reason,
						Message: message,
					},
				},
			},
		}
	}
	kvvmStatus := func(status virtv1.VirtualMachinePrintableStatus) *virtv1.VirtualMachine {
		return &virtv1.VirtualMachine{Status: virtv1.VirtualMachineStatus{PrintableStatus: status}}
	}

	It("explains backend storage failure and keeps the underlying detail", func() {
		Expect(vmStartupMessage(kvvmSynchronized(failedBackendStorageCreateReason, "no default storage class found"))).
			To(Equal("Cannot provision storage for the virtual machine's Secure Boot state: no default storage class found."))
	})

	It("maps a printable status to a fixed message without internal phases", func() {
		Expect(vmStartupMessage(kvvmStatus(virtv1.VirtualMachineStatusUnschedulable))).
			To(Equal("The virtual machine cannot be scheduled onto any node."))
	})

	It("falls back for an unknown cause", func() {
		Expect(vmStartupMessage(kvvmStatus(""))).To(Equal("The virtual machine failed to start."))
	})

	const (
		quotaAdvice       = " Free resources in the namespace or ask the administrator to raise the quota."
		podCreationFailed = "Cannot start the virtual machine: creating its instance failed."
	)

	refusedBy := func(details string) *virtv1.VirtualMachine {
		return kvvmSynchronized(failedCreatePodReason,
			`failed to create virtual machine pod: pods "d8v-vm-a-x7k2p" is forbidden: exceeded quota: `+details)
	}

	It("names the quota and the free memory when the quota refuses the pod", func() {
		Expect(vmStartupMessage(refusedBy("q, requested: requests.memory=8500Mi, used: requests.memory=458971152400, limited: requests.memory=430Gi"))).
			To(Equal(`Cannot start the virtual machine because ResourceQuota "q" has insufficient requests.memory: required 8500Mi, available 2.5Gi.` + quotaAdvice))
	})

	It("lists every resource the quota lacks", func() {
		Expect(vmStartupMessage(refusedBy("q, requested: requests.cpu=2,requests.memory=8Gi, used: requests.cpu=7500m,requests.memory=7Gi, limited: requests.cpu=8,requests.memory=10Gi"))).
			To(Equal(`Cannot start the virtual machine because ResourceQuota "q" has insufficient requests.cpu: required 2, available 500m, requests.memory: required 8Gi, available 3Gi.` + quotaAdvice))
	})

	It("reports nothing free when usage is above a lowered limit", func() {
		Expect(vmStartupMessage(refusedBy("q, requested: requests.memory=1Gi, used: requests.memory=12Gi, limited: requests.memory=10Gi"))).
			To(Equal(`Cannot start the virtual machine because ResourceQuota "q" has insufficient requests.memory: required 1Gi, available 0.` + quotaAdvice))
	})

	It("keeps the generic message for a refusal other than a quota", func() {
		Expect(vmStartupMessage(kvvmSynchronized(failedCreatePodReason, `failed to create virtual machine pod: pods "p" is forbidden: violates PodSecurity "restricted:latest"`))).
			To(Equal(podCreationFailed))
	})

	It("keeps the generic message when a quota value cannot be read", func() {
		Expect(vmStartupMessage(refusedBy("q, requested: requests.memory=lots, used: requests.memory=0, limited: requests.memory=1Gi"))).
			To(Equal(podCreationFailed))
		Expect(vmStartupMessage(refusedBy("q, requested: requests.memory=1Gi, used: requests.cpu=0, limited: requests.memory=1Gi"))).
			To(Equal(podCreationFailed))
	})

	It("keeps the generic message without a refusal text", func() {
		Expect(vmStartupMessage(kvvmSynchronized(failedCreatePodReason, ""))).To(Equal(podCreationFailed))
	})
})

var _ = Describe("roundDownQuantity", func() {
	DescribeTable("prints a quantity a person can read without overstating it",
		func(value, expected string) {
			Expect(roundDownQuantity(resource.MustParse(value))).To(Equal(expected))
		},
		Entry("exact binary unit", "3Gi", "3Gi"),
		Entry("binary value rounded down to a tenth", "2611Mi", "2.5Gi"),
		Entry("half a unit", "1536Ki", "1.5Mi"),
		Entry("decimal value as is", "2737831920", "2737831920"),
		Entry("CPU as is", "500m", "500m"),
	)
})

var _ = Describe("getPhase", func() {
	newVM := func(runPolicy v1alpha2.RunPolicy, phase v1alpha2.MachinePhase) *v1alpha2.VirtualMachine {
		vm := &v1alpha2.VirtualMachine{}
		vm.Spec.RunPolicy = runPolicy
		vm.Status.Phase = phase

		return vm
	}

	newStoppedKVVM := func(runStrategy virtv1.VirtualMachineRunStrategy, anns map[string]string) *virtv1.VirtualMachine {
		kvvm := &virtv1.VirtualMachine{}
		kvvm.Annotations = anns
		kvvm.Spec.RunStrategy = ptr.To(runStrategy)
		kvvm.Status.PrintableStatus = virtv1.VirtualMachineStatusStopped

		return kvvm
	}

	Context("KVVM is stopped", func() {
		It("returns Pending while a fresh AlwaysOnUnlessStoppedManually KVVM awaits auto-start", func() {
			vm := newVM(v1alpha2.AlwaysOnUnlessStoppedManually, v1alpha2.MachinePending)
			kvvm := newStoppedKVVM(virtv1.RunStrategyAlways, nil)
			Expect(getPhase(vm, kvvm)).To(Equal(v1alpha2.MachinePending))
		})

		It("returns Pending for AlwaysOn policy regardless of run strategy", func() {
			vm := newVM(v1alpha2.AlwaysOnPolicy, v1alpha2.MachinePending)
			kvvm := newStoppedKVVM(virtv1.RunStrategyManual, nil)
			Expect(getPhase(vm, kvvm)).To(Equal(v1alpha2.MachinePending))
		})

		It("returns Pending when a manual run-strategy KVVM has a start request", func() {
			vm := newVM(v1alpha2.AlwaysOnUnlessStoppedManually, v1alpha2.MachinePending)
			kvvm := newStoppedKVVM(virtv1.RunStrategyManual, map[string]string{annotations.AnnVMStartRequested: "true"})
			Expect(getPhase(vm, kvvm)).To(Equal(v1alpha2.MachinePending))
		})

		It("returns Pending when a manual run-strategy KVVM has a restart request", func() {
			vm := newVM(v1alpha2.AlwaysOnUnlessStoppedManually, v1alpha2.MachinePending)
			kvvm := newStoppedKVVM(virtv1.RunStrategyManual, map[string]string{annotations.AnnVMRestartRequested: "true"})
			Expect(getPhase(vm, kvvm)).To(Equal(v1alpha2.MachinePending))
		})

		It("returns Stopped when a KVVM is deliberately kept stopped after restore", func() {
			vm := newVM(v1alpha2.AlwaysOnUnlessStoppedManually, v1alpha2.MachinePending)
			kvvm := newStoppedKVVM(virtv1.RunStrategyManual, nil)
			Expect(getPhase(vm, kvvm)).To(Equal(v1alpha2.MachineStopped))
		})

		It("returns Stopped for Manual policy", func() {
			vm := newVM(v1alpha2.ManualPolicy, v1alpha2.MachinePending)
			kvvm := newStoppedKVVM(virtv1.RunStrategyManual, nil)
			Expect(getPhase(vm, kvvm)).To(Equal(v1alpha2.MachineStopped))
		})

		It("returns Stopped when the previous phase is not Pending", func() {
			vm := newVM(v1alpha2.AlwaysOnUnlessStoppedManually, v1alpha2.MachineStopping)
			kvvm := newStoppedKVVM(virtv1.RunStrategyManual, nil)
			Expect(getPhase(vm, kvvm)).To(Equal(v1alpha2.MachineStopped))
		})
	})
})
