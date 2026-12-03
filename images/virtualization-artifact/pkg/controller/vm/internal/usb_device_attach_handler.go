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
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common/usb"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/vm/internal/state"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
)

const nameUSBDeviceAttachHandler = "USBDeviceAttachHandler"

func NewUSBDeviceAttachHandler(cl client.Client, virtClient VirtClient) *USBDeviceAttachHandler {
	return &USBDeviceAttachHandler{
		usbDeviceHandlerBase: usbDeviceHandlerBase{
			client:     cl,
			virtClient: virtClient,
		},
	}
}

type USBDeviceAttachHandler struct {
	usbDeviceHandlerBase
}

func (h *USBDeviceAttachHandler) Name() string {
	return nameUSBDeviceAttachHandler
}

// Handle builds USB device status, attaches devices that are ready, and updates USBDevicesReady condition.
func (h *USBDeviceAttachHandler) Handle(ctx context.Context, s state.VirtualMachineState) (reconcile.Result, error) {
	log := logger.FromContext(ctx).With(logger.SlogHandler(nameUSBDeviceAttachHandler))

	if s.VirtualMachine().IsEmpty() {
		return reconcile.Result{}, nil
	}

	vm := s.VirtualMachine().Current()
	changed := s.VirtualMachine().Changed()

	_, isMigrating := conditions.GetCondition(vmcondition.TypeMigrating, changed.Status.Conditions)
	if isMigrating {
		return reconcile.Result{}, nil
	}

	hasPendingMigration, err := h.hasPendingMigrationOp(ctx, s)
	if err != nil {
		return reconcile.Result{}, err
	}

	if hasPendingMigration {
		return reconcile.Result{}, nil
	}

	usbDevicesByName, err := s.USBDevicesByName(ctx)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("failed to get USB devices: %w", err)
	}

	statusByName := make(map[string]*v1alpha2.USBDeviceStatusRef)

	for i := range changed.Status.USBDevices {
		device := &changed.Status.USBDevices[i]
		statusByName[device.Name] = device
	}

	var (
		claimedByName          map[string]struct{}
		kvvmiLoaded            bool
		kvvmi                  *virtv1.VirtualMachineInstance
		hostDeviceReadyByName  map[string]struct{}
		hostDeviceExistsByName map[string]struct{}
	)

	var nextStatusRefs []v1alpha2.USBDeviceStatusRef

	for _, usbDeviceRef := range vm.Spec.USBDevices {
		deviceName := usbDeviceRef.Name
		existingStatus := statusByName[deviceName]

		// 1) Resolve source USBDevice object.
		usbDevice, exists := usbDevicesByName[deviceName]
		if !exists {
			nextStatusRefs = append(nextStatusRefs, h.buildDetachedStatus(nil, deviceName, false))
			continue
		}

		isReady := h.isUSBDeviceReady(usbDevice)
		isRunning := vm.Status.Phase == v1alpha2.MachineRunning

		// 2) Pre-attach gates: deleting/template/ready checks.
		if !usbDevice.GetDeletionTimestamp().IsZero() || !isRunning {
			nextStatusRefs = append(nextStatusRefs, h.buildDetachedStatus(existingStatus, deviceName, false))
			continue
		}

		templateName := h.getResourceClaimTemplateName(deviceName)
		if _, err := h.getResourceClaimTemplate(ctx, vm.Namespace, templateName); err != nil {
			if !apierrors.IsNotFound(err) {
				return reconcile.Result{}, err
			}

			// The template follows the USBDevice: it is not there yet right after
			// the device is assigned to the namespace, and it is gone once the
			// assignment is revoked while the VM still references the device.
			// Both are ordinary states, not failures.
			log.Info("ResourceClaimTemplate for the USB device does not exist yet, the device stays detached", "usbDevice", deviceName)
			nextStatusRefs = append(nextStatusRefs, h.buildDetachedStatus(nil, deviceName, isReady))

			continue
		}

		if !isReady {
			nextStatusRefs = append(nextStatusRefs, h.buildDetachedStatus(existingStatus, deviceName, isReady))
			continue
		}

		// 3) Runtime evidence from KVVMI and attach action.
		if !kvvmiLoaded {
			fetchedKVVMI, err := s.KVVMI(ctx)
			if err != nil {
				return reconcile.Result{}, fmt.Errorf("failed to get KVVMI: %w", err)
			}

			kvvmi = fetchedKVVMI
			kvvmiLoaded = true
		}

		if hostDeviceReadyByName == nil || hostDeviceExistsByName == nil {
			hostDeviceReadyByName, hostDeviceExistsByName = h.hostDeviceMapsByName(kvvmi)
		}

		// If device is already attached in KVVMI - preserve status, skip port check.
		if _, exists := hostDeviceReadyByName[deviceName]; exists {
			address := h.getUSBAddressFromKVVMI(deviceName, kvvmi)
			isHotplugged := vm.Status.Phase == v1alpha2.MachineRunning

			if existingStatus != nil && existingStatus.Attached {
				status := *existingStatus
				status.Ready = isReady
				status.Address = address
				status.Hotplugged = isHotplugged
				nextStatusRefs = append(nextStatusRefs, status)
			} else {
				nextStatusRefs = append(nextStatusRefs, h.buildAttachedStatus(deviceName, isReady, address, isHotplugged))
			}

			continue
		}

		// 4) Check free USBIP ports for cross-node attachments until KVVMI reflects the device.
		// Once the host device is listed in KVVMI, attach is already in progress, so skip the check.
		if _, exists := hostDeviceExistsByName[deviceName]; !exists && usbDevice.Status.NodeName != "" && vm.Status.Node != "" && usbDevice.Status.NodeName != vm.Status.Node {
			hasFreePort, err := usb.CheckFreePortOnNodeExcludingLocalUSBs(ctx, h.client, vm.Status.Node, usbDevice.Status.Attributes.Speed)
			if err != nil {
				if apierrors.IsNotFound(err) {
					log.Debug("node not found while checking free USBIP ports", "device", deviceName, "node", vm.Status.Node)
					nextStatusRefs = append(nextStatusRefs, h.buildDetachedStatus(existingStatus, deviceName, isReady))

					continue
				}

				return reconcile.Result{RequeueAfter: 5 * time.Second}, fmt.Errorf("failed to check free USBIP ports for device %s on node %s: %w", deviceName, vm.Status.Node, err)
			}

			if !hasFreePort {
				log.Info("no free USBIP ports available", "device", deviceName, "speed", usbDevice.Status.Attributes.Speed, "node", vm.Status.Node)
				nextStatusRefs = append(nextStatusRefs, h.buildDetachedStatus(existingStatus, deviceName, isReady))
				changed.Status.USBDevices = nextStatusRefs

				return reconcile.Result{RequeueAfter: 5 * time.Second}, nil
			}
		}

		// A claim of the device under either name means the attach is already in progress:
		// a second claim under the other name would request the same device again.
		// Only the claims of the KVVM count: the KVVMI status keeps a detached device for a while.
		if claimedByName == nil {
			kvvm, err := s.KVVM(ctx)
			if err != nil {
				return reconcile.Result{}, fmt.Errorf("failed to get KVVM: %w", err)
			}

			claimedByName = h.claimedDeviceNames(kvvm)
		}

		if _, claimed := claimedByName[deviceName]; claimed {
			nextStatusRefs = append(nextStatusRefs, h.buildDetachedStatus(existingStatus, deviceName, isReady))

			continue
		}

		requestName := h.getResourceClaimRequestName(deviceName)

		err := h.attachUSBDevice(ctx, vm, deviceName, templateName, requestName)
		if err != nil && !apierrors.IsAlreadyExists(err) && !strings.Contains(err.Error(), "already exists") {
			return reconcile.Result{RequeueAfter: 5 * time.Second}, fmt.Errorf("failed to attach USB device %s: %w", deviceName, err)
		}

		nextStatusRefs = append(nextStatusRefs, h.buildDetachedStatus(existingStatus, deviceName, isReady))
	}

	changed.Status.USBDevices = nextStatusRefs

	return reconcile.Result{}, nil
}

func (h *USBDeviceAttachHandler) buildAttachedStatus(
	deviceName string,
	ready bool,
	address *v1alpha2.USBAddress,
	hotplugged bool,
) v1alpha2.USBDeviceStatusRef {
	return v1alpha2.USBDeviceStatusRef{
		Name:       deviceName,
		Attached:   true,
		Ready:      ready,
		Address:    address,
		Hotplugged: hotplugged,
	}
}

func (h *USBDeviceAttachHandler) buildDetachedStatus(
	existing *v1alpha2.USBDeviceStatusRef,
	deviceName string,
	ready bool,
) v1alpha2.USBDeviceStatusRef {
	status := v1alpha2.USBDeviceStatusRef{Name: deviceName}
	if existing != nil {
		status = *existing
	}

	status.Name = deviceName
	status.Attached = false
	status.Ready = ready
	status.Address = nil
	status.Hotplugged = false

	return status
}
