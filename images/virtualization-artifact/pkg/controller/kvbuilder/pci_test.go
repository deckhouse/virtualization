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

package kvbuilder

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	virtv1 "kubevirt.io/api/core/v1"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

var _ = Describe("PCI", func() {
	newKVVM := func() *KVVM {
		return NewEmptyKVVM(types.NamespacedName{Name: "vm-a", Namespace: "default"}, KVVMOptions{})
	}

	claimNames := func(kvvm *KVVM) []string {
		var names []string
		for _, claim := range kvvm.GetResource().Spec.Template.Spec.ResourceClaims {
			names = append(names, claim.Name)
		}

		return names
	}

	hostDeviceNames := func(kvvm *KVVM) []string {
		var names []string
		for _, hostDevice := range kvvm.GetResource().Spec.Template.Spec.Domain.Devices.HostDevices {
			names = append(names, hostDevice.Name)
		}

		return names
	}

	// addDeviceClaim adds a claim and its host device the way a typo in the spec,
	// a release before the d8v- prefix or the hotplug of a USB device leaves them in the virtual machine.
	addDeviceClaim := func(spec *virtv1.VirtualMachineInstanceSpec, claimName, deviceName string, hotpluggable bool) {
		spec.ResourceClaims = append(spec.ResourceClaims, virtv1.ResourceClaim{
			PodResourceClaim: corev1.PodResourceClaim{Name: claimName, ResourceClaimTemplateName: ptr.To(claimName + "-template")},
			Hotpluggable:     hotpluggable,
		})
		spec.Domain.Devices.HostDevices = append(spec.Domain.Devices.HostDevices, virtv1.HostDevice{
			Name:         claimName,
			ClaimRequest: &virtv1.ClaimRequest{ClaimName: ptr.To(claimName), RequestName: ptr.To("req-" + deviceName)},
		})
	}

	// runningLegacyVM returns a virtual machine that started before the d8v- prefix with the pci-a device.
	runningLegacyVM := func() (*KVVM, *virtv1.VirtualMachineInstance) {
		kvvm := newKVVM()
		addDeviceClaim(&kvvm.Resource.Spec.Template.Spec, "pci-a", "pci-a", false)

		kvvmi := &virtv1.VirtualMachineInstance{Spec: *kvvm.Resource.Spec.Template.Spec.DeepCopy()}
		kvvmi.Status.Phase = virtv1.Running

		return kvvm, kvvmi
	}

	It("should render the claim of a PCI device with the d8v- prefix", func() {
		kvvm := newKVVM()

		kvvm.SetPCIDevices([]v1alpha2.PCIDeviceSpecRef{{Name: "pci-a"}}, nil)
		res := kvvm.GetResource()

		Expect(res.Spec.Template.Spec.ResourceClaims).To(ConsistOf(virtv1.ResourceClaim{
			PodResourceClaim: corev1.PodResourceClaim{Name: "d8v-pci-a", ResourceClaimTemplateName: ptr.To("d8v-pci-a-template")},
		}))
		Expect(res.Spec.Template.Spec.Domain.Devices.HostDevices).To(ConsistOf(virtv1.HostDevice{
			Name:         "d8v-pci-a",
			ClaimRequest: &virtv1.ClaimRequest{ClaimName: ptr.To("d8v-pci-a"), RequestName: ptr.To("req-pci-a")},
		}))
		Expect(HasLegacyPCIClaims(res)).To(BeFalse())
	})

	It("should remove the claim of a device name with a typo and keep USB claims", func() {
		kvvm := newKVVM()
		spec := &kvvm.Resource.Spec.Template.Spec
		addDeviceClaim(spec, "d8v-pci-a", "pci-a", false)
		addDeviceClaim(spec, "d8v-typo-without-prefix", "typo-without-prefix", false)
		addDeviceClaim(spec, "typo-before-update", "typo-before-update", false)
		addDeviceClaim(spec, "usb-a", "usb-a", true)
		addDeviceClaim(spec, "d8v-usb-b", "usb-b", true)

		kvvm.SetPCIDevices([]v1alpha2.PCIDeviceSpecRef{{Name: "pci-a"}}, nil)

		Expect(claimNames(kvvm)).To(ConsistOf("usb-a", "d8v-usb-b", "d8v-pci-a"))
		Expect(hostDeviceNames(kvvm)).To(ConsistOf("usb-a", "d8v-usb-b", "d8v-pci-a"))
	})

	It("should keep the claims of other devices", func() {
		kvvm := newKVVM()
		spec := &kvvm.Resource.Spec.Template.Spec
		spec.ResourceClaims = append(spec.ResourceClaims,
			virtv1.ResourceClaim{PodResourceClaim: corev1.PodResourceClaim{Name: "gpu-0", ResourceClaimTemplateName: ptr.To("vm-a-0-12345678")}},
			virtv1.ResourceClaim{PodResourceClaim: corev1.PodResourceClaim{Name: "un-net", ResourceClaimTemplateName: ptr.To("d8-sdn-net")}},
		)

		kvvm.SetPCIDevices(nil, nil)

		Expect(claimNames(kvvm)).To(ConsistOf("gpu-0", "un-net"))
	})

	It("should not change the claims when the device list is the same", func() {
		kvvm := newKVVM()

		kvvm.SetPCIDevices([]v1alpha2.PCIDeviceSpecRef{{Name: "pci-b"}, {Name: "pci-a"}}, nil)
		first := kvvm.GetResource().DeepCopy()

		kvvm.SetPCIDevices([]v1alpha2.PCIDeviceSpecRef{{Name: "pci-a"}, {Name: "pci-b"}}, nil)

		Expect(kvvm.GetResource().Spec.Template.Spec).To(Equal(first.Spec.Template.Spec))
	})

	It("should keep the claim names of a virtual machine that started before the d8v- prefix", func() {
		kvvm, kvvmi := runningLegacyVM()
		before := kvvm.GetResource().Spec.Template.Spec.DeepCopy()

		kvvm.SetPCIDevices([]v1alpha2.PCIDeviceSpecRef{{Name: "pci-a"}}, kvvmi)

		Expect(kvvm.GetResource().Spec.Template.Spec.ResourceClaims).To(Equal(before.ResourceClaims))
		Expect(kvvm.GetResource().Spec.Template.Spec.Domain.Devices.HostDevices).To(Equal(before.Domain.Devices.HostDevices))
		Expect(HasLegacyPCIClaims(kvvm.GetResource())).To(BeTrue())
	})

	It("should give a new device of a running virtual machine the d8v- prefix", func() {
		kvvm, kvvmi := runningLegacyVM()

		kvvm.SetPCIDevices([]v1alpha2.PCIDeviceSpecRef{{Name: "pci-a"}, {Name: "pci-b"}}, kvvmi)

		Expect(claimNames(kvvm)).To(Equal([]string{"pci-a", "d8v-pci-b"}))
		Expect(hostDeviceNames(kvvm)).To(Equal([]string{"pci-a", "d8v-pci-b"}))
	})

	DescribeTable("should rename the claims when the instance does not run on",
		func(change func(kvvm *KVVM, kvvmi *virtv1.VirtualMachineInstance) *virtv1.VirtualMachineInstance) {
			kvvm, kvvmi := runningLegacyVM()

			kvvm.SetPCIDevices([]v1alpha2.PCIDeviceSpecRef{{Name: "pci-a"}}, change(kvvm, kvvmi))

			Expect(claimNames(kvvm)).To(ConsistOf("d8v-pci-a"))
			Expect(hostDeviceNames(kvvm)).To(ConsistOf("d8v-pci-a"))
			Expect(HasLegacyPCIClaims(kvvm.GetResource())).To(BeFalse())
		},
		Entry("the virtual machine is stopped", func(_ *KVVM, _ *virtv1.VirtualMachineInstance) *virtv1.VirtualMachineInstance {
			return nil
		}),
		Entry("the instance has finished", func(_ *KVVM, kvvmi *virtv1.VirtualMachineInstance) *virtv1.VirtualMachineInstance {
			kvvmi.Status.Phase = virtv1.Succeeded
			return kvvmi
		}),
		Entry("a restart is requested", func(kvvm *KVVM, kvvmi *virtv1.VirtualMachineInstance) *virtv1.VirtualMachineInstance {
			kvvm.Resource.Annotations = map[string]string{annotations.AnnVMRestartRequested: "true"}
			return kvvmi
		}),
		Entry("the virtual machine is starting again", func(kvvm *KVVM, kvvmi *virtv1.VirtualMachineInstance) *virtv1.VirtualMachineInstance {
			kvvm.Resource.Status.StateChangeRequests = []virtv1.VirtualMachineStateChangeRequest{{Action: virtv1.StopRequest}, {Action: virtv1.StartRequest}}
			return kvvmi
		}),
	)
})
