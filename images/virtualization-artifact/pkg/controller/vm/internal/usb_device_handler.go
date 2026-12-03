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
	"context"
	"fmt"
	"strconv"
	"strings"

	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/virtualization-controller/pkg/common/deviceclaim"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/vm/internal/state"
	virtualizationv1alpha2 "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/typed/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/usbdevicecondition"
	subv1alpha2 "github.com/deckhouse/virtualization/api/subresources/v1alpha2"
)

// VirtClient is an interface for accessing VirtualMachine resources with subresource operations.
type VirtClient interface {
	VirtualMachines(namespace string) virtualizationv1alpha2.VirtualMachineInterface
}

type usbDeviceHandlerBase struct {
	client     client.Client
	virtClient VirtClient
}

func (h *usbDeviceHandlerBase) getResourceClaimTemplateName(usbDeviceName string) string {
	return deviceclaim.TemplateName(usbDeviceName)
}

func (h *usbDeviceHandlerBase) getResourceClaimRequestName(usbDeviceName string) string {
	return deviceclaim.RequestName(usbDeviceName)
}

func (h *usbDeviceHandlerBase) getResourceClaimTemplate(
	ctx context.Context,
	namespace string,
	templateName string,
) (*resourcev1.ResourceClaimTemplate, error) {
	template := &resourcev1.ResourceClaimTemplate{}

	key := types.NamespacedName{
		Name:      templateName,
		Namespace: namespace,
	}
	if err := h.client.Get(ctx, key, template); err != nil {
		return nil, fmt.Errorf("failed to get ResourceClaimTemplate: %w", err)
	}

	return template, nil
}

func (h *usbDeviceHandlerBase) isUSBDeviceReady(usbDevice *v1alpha2.USBDevice) bool {
	if usbDevice.Status.Attributes.VendorID == "" || usbDevice.Status.Attributes.ProductID == "" {
		return false
	}

	if usbDevice.Status.NodeName == "" {
		return false
	}

	readyCondition, found := conditions.GetCondition(usbdevicecondition.ReadyType, usbDevice.Status.Conditions)

	return found && readyCondition.Status == metav1.ConditionTrue
}

func (h *usbDeviceHandlerBase) hostDeviceMapsByName(kvvmi *virtv1.VirtualMachineInstance) (map[string]struct{}, map[string]struct{}) {
	hostDeviceReadyByName := make(map[string]struct{})

	hostDeviceExistsByName := make(map[string]struct{})
	if kvvmi == nil || kvvmi.Status.DeviceStatus == nil {
		return hostDeviceReadyByName, hostDeviceExistsByName
	}

	for _, hostDeviceStatus := range kvvmi.Status.DeviceStatus.HostDeviceStatuses {
		if hostDeviceStatus.Name == "" {
			continue
		}

		// Keyed by the device name: a USB device attached before the d8v- prefix keeps
		// the host device named after the device until it is detached.
		deviceName := deviceclaim.DeviceName(hostDeviceStatus.Name)

		hostDeviceExistsByName[deviceName] = struct{}{}
		if hostDeviceStatus.Phase == virtv1.DeviceReady {
			hostDeviceReadyByName[deviceName] = struct{}{}
		}
	}

	return hostDeviceReadyByName, hostDeviceExistsByName
}

func (h *usbDeviceHandlerBase) attachUSBDevice(
	ctx context.Context,
	vm *v1alpha2.VirtualMachine,
	usbDeviceName string,
	templateName string,
	requestName string,
) error {
	opts := subv1alpha2.VirtualMachineAddResourceClaim{
		Name:                      deviceclaim.ClaimName(usbDeviceName),
		ResourceClaimTemplateName: templateName,
		RequestName:               requestName,
	}

	return h.virtClient.VirtualMachines(vm.Namespace).AddResourceClaim(ctx, vm.Name, opts)
}

// claimedDeviceNames returns the device names that have a claim in the virtual machine template, in either naming.
func (h *usbDeviceHandlerBase) claimedDeviceNames(kvvm *virtv1.VirtualMachine) map[string]struct{} {
	claimed := make(map[string]struct{})
	if kvvm == nil || kvvm.Spec.Template == nil {
		return claimed
	}

	for _, claim := range kvvm.Spec.Template.Spec.ResourceClaims {
		claimed[deviceclaim.DeviceName(claim.Name)] = struct{}{}
	}

	return claimed
}

// detachUSBDevice removes the claims of the device in both namings: a device attached
// before the d8v- prefix has the claim named after the device.
func (h *usbDeviceHandlerBase) detachUSBDevice(
	ctx context.Context,
	vm *v1alpha2.VirtualMachine,
	usbDeviceName string,
) error {
	vms := h.virtClient.VirtualMachines(vm.Namespace)

	var (
		removed  bool
		notFound error
	)

	for _, name := range []string{deviceclaim.ClaimName(usbDeviceName), usbDeviceName} {
		err := vms.RemoveResourceClaim(ctx, vm.Name, subv1alpha2.VirtualMachineRemoveResourceClaim{Name: name})

		switch {
		case err == nil:
			removed = true
		case isResourceClaimNotFound(err):
			notFound = err
		default:
			return err
		}
	}

	if removed {
		return nil
	}

	return notFound
}

func isResourceClaimNotFound(err error) bool {
	return apierrors.IsNotFound(err) || strings.Contains(err.Error(), "it does not exist")
}

func (h *usbDeviceHandlerBase) getUSBAddressFromKVVMI(deviceName string, kvvmi *virtv1.VirtualMachineInstance) *v1alpha2.USBAddress {
	if kvvmi == nil || kvvmi.Status.DeviceStatus == nil {
		return nil
	}

	for _, st := range kvvmi.Status.DeviceStatus.HostDeviceStatuses {
		if deviceclaim.DeviceName(st.Name) != deviceName {
			continue
		}

		if st.Address == "" {
			continue
		}

		return parseUSBAddress(st.Address)
	}

	return nil
}

func parseUSBAddress(address string) *v1alpha2.USBAddress {
	parts := strings.Split(address, ":")
	if len(parts) != 2 {
		return nil
	}

	busPart := strings.TrimSpace(parts[0])

	portPart := strings.TrimSpace(parts[1])
	if busPart == "" || portPart == "" {
		return nil
	}

	bus, err := strconv.Atoi(busPart)
	if err != nil {
		return nil
	}

	port, err := strconv.Atoi(portPart)
	if err != nil {
		return nil
	}

	return &v1alpha2.USBAddress{
		Bus:  bus,
		Port: port,
	}
}

func (h *usbDeviceHandlerBase) hasPendingMigrationOp(ctx context.Context, s state.VirtualMachineState) (bool, error) {
	vmops, err := s.VMOPs(ctx)
	if err != nil {
		return false, err
	}

	for _, vmop := range vmops {
		if (vmop.Spec.Type == v1alpha2.VMOPTypeEvict || vmop.Spec.Type == v1alpha2.VMOPTypeMigrate) && vmop.Status.Phase == v1alpha2.VMOPPhasePending {
			return true, nil
		}
	}

	return false, nil
}
