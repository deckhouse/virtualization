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

package handler

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/common/deviceclaim"
	"github.com/deckhouse/virtualization-controller/pkg/common/usb"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service"
	"github.com/deckhouse/virtualization-controller/pkg/controller/usbdevice/internal/state"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/nodeusbdevicecondition"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/usbdevicecondition"
)

const nameLifecycleHandler = "LifecycleHandler"

func ResourceClaimTemplateName(usbDeviceName string) string {
	return deviceclaim.TemplateName(usbDeviceName)
}

func NewLifecycleHandler(client client.Client) *LifecycleHandler {
	return &LifecycleHandler{
		client: client,
	}
}

type LifecycleHandler struct {
	client client.Client
}

func (h *LifecycleHandler) Name() string {
	return nameLifecycleHandler
}

func (h *LifecycleHandler) Handle(ctx context.Context, s state.USBDeviceState) (reconcile.Result, error) {
	if s.USBDevice().IsEmpty() {
		return reconcile.Result{}, nil
	}

	if err := h.syncReady(ctx, s); err != nil {
		return reconcile.Result{}, err
	}

	if err := h.ensureResourceClaimTemplate(ctx, s); err != nil {
		return reconcile.Result{}, err
	}

	if err := deviceclaim.EnsureLegacyTemplate(ctx, h.client, s.USBDevice().Current()); err != nil {
		return reconcile.Result{}, err
	}

	if err := h.syncAttached(ctx, s); err != nil {
		return reconcile.Result{}, err
	}

	return reconcile.Result{}, nil
}

func (h *LifecycleHandler) syncReady(ctx context.Context, s state.USBDeviceState) error {
	current := s.USBDevice().Current()
	changed := s.USBDevice().Changed()

	nodeUSBDevice, err := s.NodeUSBDevice(ctx)
	if err != nil {
		return err
	}

	if nodeUSBDevice == nil {
		setReadyCondition(current, &changed.Status.Conditions, metav1.ConditionFalse, usbdevicecondition.NotFound, "The USB device is no longer present on its node.", nil)
		return nil
	}

	if !equality.Semantic.DeepEqual(changed.Status.Attributes, nodeUSBDevice.Status.Attributes) || changed.Status.NodeName != nodeUSBDevice.Status.NodeName {
		changed.Status.Attributes = nodeUSBDevice.Status.Attributes
		changed.Status.NodeName = nodeUSBDevice.Status.NodeName
	}

	readyCondition := meta.FindStatusCondition(nodeUSBDevice.Status.Conditions, string(nodeusbdevicecondition.ReadyType))
	if readyCondition == nil {
		setReadyCondition(current, &changed.Status.Conditions, metav1.ConditionFalse, usbdevicecondition.NotReady, "Waiting for the USB device readiness to be determined.", nil)
		return nil
	}

	var (
		reason usbdevicecondition.ReadyReason
		status metav1.ConditionStatus
	)

	switch readyCondition.Reason {
	case string(nodeusbdevicecondition.Ready):
		reason = usbdevicecondition.Ready
		status = metav1.ConditionTrue
	case string(nodeusbdevicecondition.NotReady):
		reason = usbdevicecondition.NotReady
		status = metav1.ConditionFalse
	case string(nodeusbdevicecondition.NotFound):
		reason = usbdevicecondition.NotFound
		status = metav1.ConditionFalse
	default:
		reason = usbdevicecondition.NotReady
		status = metav1.ConditionFalse
	}

	setReadyCondition(current, &changed.Status.Conditions, status, reason, readyCondition.Message, &readyCondition.LastTransitionTime)

	return nil
}

func (h *LifecycleHandler) ensureResourceClaimTemplate(ctx context.Context, s state.USBDeviceState) error {
	log := logger.FromContext(ctx).With(logger.SlogHandler(nameLifecycleHandler))
	usbDevice := s.USBDevice().Current()

	if usbDevice.Status.Attributes.Name == "" {
		log.Debug("USBDevice has no attributes name yet, skipping ResourceClaimTemplate")
		return nil
	}

	templateName := ResourceClaimTemplateName(usbDevice.Name)
	template := &resourcev1.ResourceClaimTemplate{}
	key := types.NamespacedName{Name: templateName, Namespace: usbDevice.Namespace}
	desiredSpec := buildResourceClaimTemplateSpec(usbDevice)

	err := h.client.Get(ctx, key, template)
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to get ResourceClaimTemplate: %w", err)
	}

	if !apierrors.IsNotFound(err) {
		// A template the device does not control is not ours: a virtual machine must
		// not get the device through a template someone else wrote.
		if !claimTemplateUpToDate(template, desiredSpec) || !metav1.IsControlledBy(template, usbDevice) {
			if err := h.client.Delete(ctx, template); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("failed to delete outdated ResourceClaimTemplate: %w", err)
			}

			template = buildResourceClaimTemplate(usbDevice, templateName, desiredSpec)

			if err := h.client.Create(ctx, template); err != nil {
				if isAlreadyExistsResourceClaimTemplateError(err, templateName) {
					log.Debug("ResourceClaimTemplate already exists during recreate", "template", templateName)
					return nil
				}

				return fmt.Errorf("failed to recreate ResourceClaimTemplate: %w", err)
			}

			log.Info("recreated ResourceClaimTemplate for USBDevice", "template", templateName)

			return nil
		}

		return deviceclaim.EnsureHeritageLabel(ctx, h.client, template)
	}

	template = buildResourceClaimTemplate(usbDevice, templateName, desiredSpec)

	if err := h.client.Create(ctx, template); err != nil {
		if isAlreadyExistsResourceClaimTemplateError(err, templateName) {
			log.Debug("ResourceClaimTemplate already exists during create", "template", templateName)
			return nil
		}

		return fmt.Errorf("failed to create ResourceClaimTemplate: %w", err)
	}

	log.Info("created ResourceClaimTemplate for USBDevice", "template", templateName)

	return nil
}

func (h *LifecycleHandler) syncAttached(ctx context.Context, s state.USBDeviceState) error {
	log := logger.FromContext(ctx).With(logger.SlogHandler(nameLifecycleHandler))

	current := s.USBDevice().Current()
	changed := s.USBDevice().Changed()

	attachedVMs, err := s.VirtualMachinesUsingDevice(ctx)
	if err != nil {
		return fmt.Errorf("failed to find VirtualMachines using USBDevice: %w", err)
	}

	referencingVMs, err := s.VirtualMachinesReferencingDevice(ctx)
	if err != nil {
		return fmt.Errorf("failed to find VirtualMachines referencing USBDevice: %w", err)
	}

	if len(referencingVMs) == 0 {
		setAttachedCondition(current, &changed.Status.Conditions, metav1.ConditionFalse, usbdevicecondition.Available, "Device is available for attachment to a virtual machine.")
		return nil
	}

	if len(attachedVMs) > 0 {
		message := fmt.Sprintf("Device is attached to %d VirtualMachines.", len(attachedVMs))
		if len(attachedVMs) == 1 {
			message = fmt.Sprintf("Device is attached to VirtualMachine %s/%s.", attachedVMs[0].Namespace, attachedVMs[0].Name)
		}

		setAttachedCondition(current, &changed.Status.Conditions, metav1.ConditionTrue, usbdevicecondition.AttachedToVirtualMachine, message)

		return nil
	}

	for _, vm := range referencingVMs {
		if changed.Status.NodeName == "" || vm.Status.Node == "" || changed.Status.NodeName == vm.Status.Node {
			continue
		}

		hasFreePort, err := usb.CheckFreePortOnNodeExcludingLocalUSBs(ctx, h.client, vm.Status.Node, changed.Status.Attributes.Speed)
		if err != nil {
			if apierrors.IsNotFound(err) {
				log.Debug("node not found while checking free USBIP ports", "device", changed.Name, "node", vm.Status.Node)
				continue
			}

			return fmt.Errorf("failed to check free USBIP ports for USBDevice %s on node %s: %w", changed.Name, vm.Status.Node, err)
		}

		if !hasFreePort {
			message := fmt.Sprintf("The USB device is requested by VirtualMachine %s/%s, but node %s has no free USB passthrough capacity for this device.",
				vm.Namespace, vm.Name, vm.Status.Node)
			setAttachedCondition(current, &changed.Status.Conditions, metav1.ConditionFalse, usbdevicecondition.NoFreeUSBIPPort, message)

			return nil
		}
	}

	setAttachedCondition(current, &changed.Status.Conditions, metav1.ConditionFalse, usbdevicecondition.Available, "Device is requested by a virtual machine but not attached yet.")

	return nil
}

func isAlreadyExistsResourceClaimTemplateError(err error, templateName string) bool {
	if apierrors.IsAlreadyExists(err) {
		return true
	}

	errText := err.Error()

	return strings.Contains(errText, "resourceclaimtemplates.resource.k8s.io") && strings.Contains(errText, templateName) && strings.Contains(errText, "already exists")
}

func buildResourceClaimTemplate(usbDevice *v1alpha2.USBDevice, name string, spec resourcev1.ResourceClaimTemplateSpec) *resourcev1.ResourceClaimTemplate {
	return &resourcev1.ResourceClaimTemplate{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       usbDevice.Namespace,
			Labels:          deviceclaim.TemplateLabels(),
			Annotations:     map[string]string{annotations.AnnUSBClaimSpecHash: claimSpecHash(spec)},
			OwnerReferences: []metav1.OwnerReference{service.MakeControllerOwnerReference(usbDevice)},
		},
		Spec: spec,
	}
}

// claimTemplateUpToDate prefers the spec-hash annotation over comparing the
// stored spec directly: API-server defaulting could make the stored spec
// permanently differ from the rendered one and loop delete/recreate.
// Templates created before the annotation existed fall back to DeepEqual and
// migrate to the hash on their next legitimate recreation.
func claimTemplateUpToDate(template *resourcev1.ResourceClaimTemplate, desiredSpec resourcev1.ResourceClaimTemplateSpec) bool {
	storedHash, ok := template.Annotations[annotations.AnnUSBClaimSpecHash]
	if !ok {
		return reflect.DeepEqual(template.Spec, desiredSpec)
	}

	return storedHash == claimSpecHash(desiredSpec)
}

func claimSpecHash(spec resourcev1.ResourceClaimTemplateSpec) string {
	// Marshalling a plain API struct cannot fail; on the impossible failure both
	// sides hash the same empty payload, so the comparison still converges.
	raw, _ := json.Marshal(&spec)
	hash := md5.Sum(raw)

	return hex.EncodeToString(hash[:])
}

func buildResourceClaimTemplateSpec(usbDevice *v1alpha2.USBDevice) resourcev1.ResourceClaimTemplateSpec {
	attributes := usbDevice.Status.Attributes

	selectorDeviceName := attributes.Name
	if selectorDeviceName == "" {
		selectorDeviceName = usbDevice.Name
	}

	return resourcev1.ResourceClaimTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{
			Annotations: map[string]string{
				annotations.AnnUSBDeviceGroup: annotations.DefaultUSBDeviceGroup,
				annotations.AnnUSBDeviceUser:  annotations.DefaultUSBDeviceUser,
			},
		},
		Spec: resourcev1.ResourceClaimSpec{
			Devices: resourcev1.DeviceClaim{
				Requests: []resourcev1.DeviceRequest{{
					Name: deviceclaim.RequestName(usbDevice.Name),
					Exactly: &resourcev1.ExactDeviceRequest{
						Count:           1,
						AllocationMode:  resourcev1.DeviceAllocationModeExactCount,
						DeviceClassName: "usb-devices.virtualization.deckhouse.io",
						Selectors: []resourcev1.DeviceSelector{{
							CEL: &resourcev1.CELDeviceSelector{Expression: fmt.Sprintf(`device.attributes["virtualization-usb"].name == %s`, strconv.Quote(selectorDeviceName))},
						}},
					},
				}},
			},
		},
	}
}
