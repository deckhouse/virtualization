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
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
	virtv1 "kubevirt.io/api/core/v1"

	"github.com/deckhouse/virtualization-controller/pkg/common/deviceclaim"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

// SetPCIDevices attaches PCI devices through DRA resource claims: every device
// references the ResourceClaimTemplate owned by its PCIDevice resource, so the
// claim allocation both selects the exact device and pins the pod to its node.
func (b *KVVM) SetPCIDevices(devices []v1alpha2.PCIDeviceSpecRef, kvvmi *virtv1.VirtualMachineInstance) {
	devices = SortPCIDevices(devices)

	// A claim is a PCI one by its template, not by the pci- prefix: a device name
	// with a typo in the spec must not stay in the virtual machine forever.
	// USB devices come through hotplug with the same template naming and stay.
	removedClaims := make(map[string]struct{})
	b.Resource.Spec.Template.Spec.ResourceClaims = slices.DeleteFunc(
		b.Resource.Spec.Template.Spec.ResourceClaims,
		func(claim virtv1.ResourceClaim) bool {
			if !isPCIClaim(claim) {
				return false
			}

			removedClaims[claim.Name] = struct{}{}

			return true
		},
	)
	b.Resource.Spec.Template.Spec.Domain.Devices.HostDevices = slices.DeleteFunc(
		b.Resource.Spec.Template.Spec.Domain.Devices.HostDevices,
		func(hostDevice virtv1.HostDevice) bool {
			if hostDevice.ClaimRequest == nil || hostDevice.ClaimName == nil {
				return false
			}

			_, removed := removedClaims[*hostDevice.ClaimName]

			return removed
		},
	)

	legacyClaims := runningLegacyPCIClaims(b.Resource, kvvmi)

	for _, device := range devices {
		claimName := deviceclaim.ClaimName(device.Name)
		templateName := deviceclaim.TemplateName(device.Name)

		if _, ok := legacyClaims[device.Name]; ok {
			claimName = device.Name
			templateName = deviceclaim.LegacyTemplateName(device.Name)
		}

		b.Resource.Spec.Template.Spec.ResourceClaims = append(b.Resource.Spec.Template.Spec.ResourceClaims, virtv1.ResourceClaim{
			PodResourceClaim: corev1.PodResourceClaim{
				Name:                      claimName,
				ResourceClaimTemplateName: ptr.To(templateName),
			},
		})
		b.Resource.Spec.Template.Spec.Domain.Devices.HostDevices = append(b.Resource.Spec.Template.Spec.Domain.Devices.HostDevices, virtv1.HostDevice{
			Name: claimName,
			ClaimRequest: &virtv1.ClaimRequest{
				ClaimName:   ptr.To(claimName),
				RequestName: ptr.To(deviceclaim.RequestName(device.Name)),
			},
		})
	}
}

// HasLegacyPCIClaims reports whether the virtual machine has PCI claims named before the d8v- prefix.
func HasLegacyPCIClaims(kvvm *virtv1.VirtualMachine) bool {
	return slices.ContainsFunc(kvvm.Spec.Template.Spec.ResourceClaims, isLegacyPCIClaim)
}

func isPCIClaim(claim virtv1.ResourceClaim) bool {
	return !claim.Hotpluggable &&
		claim.ResourceClaimTemplateName != nil &&
		*claim.ResourceClaimTemplateName == deviceclaim.TemplateNameOfClaim(claim.Name)
}

func isLegacyPCIClaim(claim virtv1.ResourceClaim) bool {
	return isPCIClaim(claim) && deviceclaim.DeviceName(claim.Name) == claim.Name
}

// runningLegacyPCIClaims returns the PCI claims named before the d8v- prefix that the running
// instance uses. They stay until a restart: KubeVirt requires a restart to rename a claim.
func runningLegacyPCIClaims(kvvm *virtv1.VirtualMachine, kvvmi *virtv1.VirtualMachineInstance) map[string]struct{} {
	claims := make(map[string]struct{})
	if kvvmi == nil || kvvmi.DeletionTimestamp != nil ||
		(kvvmi.Status.Phase != virtv1.Running && kvvmi.Status.Phase != virtv1.Scheduled) ||
		IsRestartRequested(kvvm) {
		return claims
	}

	for _, claim := range kvvmi.Spec.ResourceClaims {
		if isLegacyPCIClaim(claim) {
			claims[claim.Name] = struct{}{}
		}
	}

	return claims
}

// SortPCIDevices orders devices by name so that reordering the spec list is a no-op.
func SortPCIDevices(devices []v1alpha2.PCIDeviceSpecRef) []v1alpha2.PCIDeviceSpecRef {
	if len(devices) == 0 {
		return nil
	}

	sorted := slices.Clone(devices)
	slices.SortStableFunc(sorted, func(a, b v1alpha2.PCIDeviceSpecRef) int {
		return strings.Compare(a.Name, b.Name)
	})

	return sorted
}
