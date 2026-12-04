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
	"errors"
	"log/slog"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apiruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/common/deviceclaim"
	"github.com/deckhouse/virtualization-controller/pkg/controller/indexer"
	"github.com/deckhouse/virtualization-controller/pkg/controller/reconciler"
	"github.com/deckhouse/virtualization-controller/pkg/controller/usbdevice/internal/state"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/nodeusbdevicecondition"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/usbdevicecondition"
)

var _ = Describe("LifecycleHandler", func() {
	var (
		ctx    context.Context
		scheme *apiruntime.Scheme
	)

	BeforeEach(func() {
		ctx = logger.ToContext(context.TODO(), slog.Default())
		scheme = apiruntime.NewScheme()
		Expect(v1alpha2.AddToScheme(scheme)).To(Succeed())
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(resourcev1.AddToScheme(scheme)).To(Succeed())
	})

	DescribeTable("Handle",
		func(hasNode bool, nodeConditionReason string, withVM, withMultipleVMs bool, expectReady metav1.ConditionStatus, expectReadyReason, expectAttachedReason string) {
			usbDevice := &v1alpha2.USBDevice{
				ObjectMeta: metav1.ObjectMeta{Name: "usb-device-1", Namespace: "default", UID: "usb-uid-1"},
				Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-device-1", VendorID: "0000", ProductID: "0000"}},
			}

			objects := []client.Object{usbDevice}
			if hasNode {
				objects = append(objects, &v1alpha2.NodeUSBDevice{
					ObjectMeta: metav1.ObjectMeta{Name: "usb-device-1"},
					Status: v1alpha2.NodeUSBDeviceStatus{
						Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-device-1", VendorID: "1234", ProductID: "5678"},
						NodeName:   "node-1",
						Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Reason: nodeConditionReason, Message: "Node status"}},
					},
				})
			}

			if withVM {
				vm := &v1alpha2.VirtualMachine{
					ObjectMeta: metav1.ObjectMeta{Name: "vm-1", Namespace: "default"},
					Spec:       v1alpha2.VirtualMachineSpec{USBDevices: []v1alpha2.USBDeviceSpecRef{{Name: "usb-device-1"}}},
					Status:     v1alpha2.VirtualMachineStatus{USBDevices: []v1alpha2.USBDeviceStatusRef{{Name: "usb-device-1", Attached: true}}},
				}
				objects = append(objects, vm)
			}

			if withMultipleVMs {
				objects = append(objects, &v1alpha2.VirtualMachine{
					ObjectMeta: metav1.ObjectMeta{Name: "vm-2", Namespace: "default"},
					Spec:       v1alpha2.VirtualMachineSpec{USBDevices: []v1alpha2.USBDeviceSpecRef{{Name: "usb-device-1"}}},
					Status:     v1alpha2.VirtualMachineStatus{USBDevices: []v1alpha2.USBDeviceStatusRef{{Name: "usb-device-1", Attached: true}}},
				})
			}

			vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
			vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

			res := reconciler.NewResource(
				types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
				cl,
				func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
				func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
			)
			Expect(res.Fetch(ctx)).To(Succeed())

			st := state.New(cl, res)
			h := NewLifecycleHandler(cl)
			_, err := h.Handle(ctx, st)
			Expect(err).NotTo(HaveOccurred())

			ready := meta.FindStatusCondition(res.Changed().Status.Conditions, string(usbdevicecondition.ReadyType))
			Expect(ready).NotTo(BeNil())
			Expect(ready.Status).To(Equal(expectReady))
			Expect(ready.Reason).To(Equal(expectReadyReason))

			attached := meta.FindStatusCondition(res.Changed().Status.Conditions, string(usbdevicecondition.AttachedType))
			Expect(attached).NotTo(BeNil())
			Expect(attached.Reason).To(Equal(expectAttachedReason))

			template := &resourcev1.ResourceClaimTemplate{}
			err = cl.Get(ctx, types.NamespacedName{Name: ResourceClaimTemplateName("usb-device-1"), Namespace: "default"}, template)
			Expect(err).NotTo(HaveOccurred())
		},
		Entry("node ready and not attached", true, string(nodeusbdevicecondition.Ready), false, false, metav1.ConditionTrue, string(usbdevicecondition.Ready), string(usbdevicecondition.Available)),
		Entry("node ready and attached to one VM", true, string(nodeusbdevicecondition.Ready), true, false, metav1.ConditionTrue, string(usbdevicecondition.Ready), string(usbdevicecondition.AttachedToVirtualMachine)),
		Entry("node ready and attached to multiple VMs", true, string(nodeusbdevicecondition.Ready), true, true, metav1.ConditionTrue, string(usbdevicecondition.Ready), string(usbdevicecondition.AttachedToVirtualMachine)),
		Entry("node not ready", true, string(nodeusbdevicecondition.NotReady), false, false, metav1.ConditionFalse, string(usbdevicecondition.NotReady), string(usbdevicecondition.Available)),
		Entry("node not found", true, string(nodeusbdevicecondition.NotFound), false, false, metav1.ConditionFalse, string(usbdevicecondition.NotFound), string(usbdevicecondition.Available)),
		Entry("node missing", false, "", false, false, metav1.ConditionFalse, string(usbdevicecondition.NotFound), string(usbdevicecondition.Available)),
	)

	It("should set NoFreeUSBIPPort when VM references device but attach cannot start", func() {
		usbDevice := &v1alpha2.USBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-1", Namespace: "default", UID: "usb-uid-1"},
			Status: v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{
				Name:      "usb-device-1",
				VendorID:  "1234",
				ProductID: "5678",
				Speed:     480,
			}},
		}

		nodeUSBDevice := &v1alpha2.NodeUSBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-1"},
			Status: v1alpha2.NodeUSBDeviceStatus{
				Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-device-1", VendorID: "1234", ProductID: "5678", Speed: 480},
				NodeName:   "node-1",
				Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Status: metav1.ConditionTrue, Reason: string(nodeusbdevicecondition.Ready), Message: "Node status"}},
			},
		}

		vm := &v1alpha2.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Name: "vm-1", Namespace: "default"},
			Spec:       v1alpha2.VirtualMachineSpec{USBDevices: []v1alpha2.USBDeviceSpecRef{{Name: "usb-device-1"}}},
			Status: v1alpha2.VirtualMachineStatus{
				Node:       "node-2",
				USBDevices: []v1alpha2.USBDeviceStatusRef{{Name: "usb-device-1", Attached: false}},
			},
		}

		node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-2", Annotations: map[string]string{
			annotations.AnnUSBIPTotalPorts:            "2",
			annotations.AnnUSBIPHighSpeedHubUsedPorts: "1",
		}}}

		vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
		vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(usbDevice, nodeUSBDevice, vm, node).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

		res := reconciler.NewResource(
			types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
			cl,
			func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
			func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
		)
		Expect(res.Fetch(ctx)).To(Succeed())

		st := state.New(cl, res)
		h := NewLifecycleHandler(cl)
		_, err := h.Handle(ctx, st)
		Expect(err).NotTo(HaveOccurred())

		attached := meta.FindStatusCondition(res.Changed().Status.Conditions, string(usbdevicecondition.AttachedType))
		Expect(attached).NotTo(BeNil())
		Expect(attached.Reason).To(Equal(string(usbdevicecondition.NoFreeUSBIPPort)))
		Expect(attached.Status).To(Equal(metav1.ConditionFalse))
		Expect(attached.Message).To(ContainSubstring("requested by VirtualMachine"))
	})

	It("should keep AttachedToVirtualMachine when at least one VM already has device attached", func() {
		usbDevice := &v1alpha2.USBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-1", Namespace: "default", UID: "usb-uid-1"},
			Status: v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{
				Name:      "usb-device-1",
				VendorID:  "1234",
				ProductID: "5678",
				Speed:     480,
			}},
		}

		nodeUSBDevice := &v1alpha2.NodeUSBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-1"},
			Status: v1alpha2.NodeUSBDeviceStatus{
				Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-device-1", VendorID: "1234", ProductID: "5678", Speed: 480},
				NodeName:   "node-1",
				Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Status: metav1.ConditionTrue, Reason: string(nodeusbdevicecondition.Ready), Message: "Node status"}},
			},
		}

		vmAttached := &v1alpha2.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Name: "vm-attached", Namespace: "default"},
			Spec:       v1alpha2.VirtualMachineSpec{USBDevices: []v1alpha2.USBDeviceSpecRef{{Name: "usb-device-1"}}},
			Status: v1alpha2.VirtualMachineStatus{
				Node:       "node-2",
				USBDevices: []v1alpha2.USBDeviceStatusRef{{Name: "usb-device-1", Attached: true}},
			},
		}

		vmPending := &v1alpha2.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Name: "vm-pending", Namespace: "default"},
			Spec:       v1alpha2.VirtualMachineSpec{USBDevices: []v1alpha2.USBDeviceSpecRef{{Name: "usb-device-1"}}},
			Status: v1alpha2.VirtualMachineStatus{
				Node:       "node-2",
				USBDevices: []v1alpha2.USBDeviceStatusRef{{Name: "usb-device-1", Attached: false}},
			},
		}

		node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-2", Annotations: map[string]string{
			annotations.AnnUSBIPTotalPorts:            "2",
			annotations.AnnUSBIPHighSpeedHubUsedPorts: "1",
		}}}

		vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
		vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(usbDevice, nodeUSBDevice, vmAttached, vmPending, node).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

		res := reconciler.NewResource(
			types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
			cl,
			func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
			func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
		)
		Expect(res.Fetch(ctx)).To(Succeed())

		st := state.New(cl, res)
		h := NewLifecycleHandler(cl)
		_, err := h.Handle(ctx, st)
		Expect(err).NotTo(HaveOccurred())

		attached := meta.FindStatusCondition(res.Changed().Status.Conditions, string(usbdevicecondition.AttachedType))
		Expect(attached).NotTo(BeNil())
		Expect(attached.Reason).To(Equal(string(usbdevicecondition.AttachedToVirtualMachine)))
		Expect(attached.Status).To(Equal(metav1.ConditionTrue))
		Expect(attached.Message).To(ContainSubstring("attached to"))
	})

	It("should return error when USBIP port availability check fails unexpectedly", func() {
		usbDevice := &v1alpha2.USBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-1", Namespace: "default", UID: "usb-uid-1"},
			Status: v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{
				Name:      "usb-device-1",
				VendorID:  "1234",
				ProductID: "5678",
				Speed:     480,
			}},
		}

		nodeUSBDevice := &v1alpha2.NodeUSBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-1"},
			Status: v1alpha2.NodeUSBDeviceStatus{
				Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-device-1", VendorID: "1234", ProductID: "5678", Speed: 480},
				NodeName:   "node-1",
				Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Status: metav1.ConditionTrue, Reason: string(nodeusbdevicecondition.Ready), Message: "Node status"}},
			},
		}

		vm := &v1alpha2.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Name: "vm-1", Namespace: "default"},
			Spec:       v1alpha2.VirtualMachineSpec{USBDevices: []v1alpha2.USBDeviceSpecRef{{Name: "usb-device-1"}}},
			Status:     v1alpha2.VirtualMachineStatus{Node: "node-2", USBDevices: []v1alpha2.USBDeviceStatusRef{{Name: "usb-device-1", Attached: false}}},
		}

		badNode := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-2", Annotations: map[string]string{
			annotations.AnnUSBIPTotalPorts:             "invalid",
			annotations.AnnUSBIPHighSpeedHubUsedPorts:  "0",
			annotations.AnnUSBIPSuperSpeedHubUsedPorts: "0",
		}}}

		vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
		vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(usbDevice, nodeUSBDevice, vm, badNode).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

		res := reconciler.NewResource(
			types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
			cl,
			func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
			func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
		)
		Expect(res.Fetch(ctx)).To(Succeed())

		st := state.New(cl, res)
		h := NewLifecycleHandler(cl)
		_, err := h.Handle(ctx, st)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("failed to check free USBIP ports for USBDevice"))
	})

	It("should skip ResourceClaimTemplate when attribute name is empty", func() {
		usbDevice := &v1alpha2.USBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-1", Namespace: "default", UID: "usb-uid-1"},
			Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "", VendorID: "0000", ProductID: "0000"}},
		}

		objects := []client.Object{usbDevice}

		vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
		vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

		res := reconciler.NewResource(
			types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
			cl,
			func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
			func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
		)
		Expect(res.Fetch(ctx)).To(Succeed())

		st := state.New(cl, res)
		h := NewLifecycleHandler(cl)
		_, err := h.Handle(ctx, st)
		Expect(err).NotTo(HaveOccurred())

		template := &resourcev1.ResourceClaimTemplate{}
		err = cl.Get(ctx, types.NamespacedName{Name: ResourceClaimTemplateName("usb-device-1"), Namespace: "default"}, template)
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	})

	DescribeTable("ResourceClaimTemplate request and selector names",
		func(attrName, expectedSelectorName string) {
			usbDevice := &v1alpha2.USBDevice{
				ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr", Namespace: "default", UID: "usb-uid-1"},
				Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: attrName, VendorID: "0000", ProductID: "0000"}},
			}

			nodeUSBDevice := &v1alpha2.NodeUSBDevice{
				ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr"},
				Status: v1alpha2.NodeUSBDeviceStatus{
					Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: attrName, VendorID: "1234", ProductID: "5678"},
					NodeName:   "node-1",
					Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Status: metav1.ConditionTrue, Reason: string(nodeusbdevicecondition.Ready), Message: "Node status"}},
				},
			}

			vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
			vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(usbDevice, nodeUSBDevice).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

			res := reconciler.NewResource(
				types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
				cl,
				func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
				func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
			)
			Expect(res.Fetch(ctx)).To(Succeed())

			st := state.New(cl, res)
			h := NewLifecycleHandler(cl)
			_, err := h.Handle(ctx, st)
			Expect(err).NotTo(HaveOccurred())

			template := &resourcev1.ResourceClaimTemplate{}
			err = cl.Get(ctx, types.NamespacedName{Name: ResourceClaimTemplateName("usb-device-cr"), Namespace: "default"}, template)
			Expect(err).NotTo(HaveOccurred())
			Expect(template.Spec.Spec.Devices.Requests).To(HaveLen(1))
			Expect(template.Spec.Spec.Devices.Requests[0].Name).To(Equal("req-usb-device-cr"))
			Expect(template.Spec.Spec.Devices.Requests[0].Exactly.Selectors).To(HaveLen(1))
			Expect(template.Spec.Spec.Devices.Requests[0].Exactly.Selectors[0].CEL).NotTo(BeNil())
			Expect(template.Spec.Spec.Devices.Requests[0].Exactly.Selectors[0].CEL.Expression).To(ContainSubstring(`device.attributes["virtualization-usb"].name == "` + expectedSelectorName + `"`))
		},
		Entry("uses attribute name in selector", "usb-raw-device", "usb-raw-device"),
	)

	DescribeTable("buildResourceClaimTemplateSpec selector fallback",
		func(attrName, expectedSelectorName string) {
			spec := buildResourceClaimTemplateSpec(&v1alpha2.USBDevice{
				ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr", Namespace: "default"},
				Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: attrName}},
			})

			Expect(spec.Spec.Devices.Requests).To(HaveLen(1))
			Expect(spec.Spec.Devices.Requests[0].Name).To(Equal("req-usb-device-cr"))
			Expect(spec.Spec.Devices.Requests[0].Exactly.Selectors).To(HaveLen(1))
			Expect(spec.Spec.Devices.Requests[0].Exactly.Selectors[0].CEL).NotTo(BeNil())
			Expect(spec.Spec.Devices.Requests[0].Exactly.Selectors[0].CEL.Expression).To(ContainSubstring(`device.attributes["virtualization-usb"].name == "` + expectedSelectorName + `"`))
		},
		Entry("uses provided attribute name", "usb-raw-device", "usb-raw-device"),
		Entry("falls back to resource name when attribute name is empty", "", "usb-device-cr"),
	)

	It("should ignore non-status already existing ResourceClaimTemplate on stale create", func() {
		usbDevice := &v1alpha2.USBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr", Namespace: "default", UID: "usb-uid-1"},
			Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-new-name", VendorID: "1234", ProductID: "5678"}},
		}

		nodeUSBDevice := &v1alpha2.NodeUSBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr"},
			Status: v1alpha2.NodeUSBDeviceStatus{
				Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-new-name", VendorID: "1234", ProductID: "5678"},
				NodeName:   "node-1",
				Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Status: metav1.ConditionTrue, Reason: string(nodeusbdevicecondition.Ready), Message: "Node status"}},
			},
		}

		vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
		vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(usbDevice, nodeUSBDevice).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).WithInterceptorFuncs(interceptor.Funcs{
			Create: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
				if _, ok := obj.(*resourcev1.ResourceClaimTemplate); ok {
					return errors.New(`resourceclaimtemplates.resource.k8s.io "d8v-usb-device-cr-template" already exists`)
				}

				return nil
			},
		}).Build()

		res := reconciler.NewResource(
			types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
			cl,
			func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
			func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
		)
		Expect(res.Fetch(ctx)).To(Succeed())

		st := state.New(cl, res)
		h := NewLifecycleHandler(cl)
		_, err := h.Handle(ctx, st)
		Expect(err).NotTo(HaveOccurred())
	})

	It("should update existing ResourceClaimTemplate when selector drifts", func() {
		usbDevice := &v1alpha2.USBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr", Namespace: "default", UID: "usb-uid-1"},
			Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-new-name", VendorID: "0000", ProductID: "0000"}},
		}

		nodeUSBDevice := &v1alpha2.NodeUSBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr"},
			Status: v1alpha2.NodeUSBDeviceStatus{
				Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-new-name", VendorID: "1234", ProductID: "5678"},
				NodeName:   "node-1",
				Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Status: metav1.ConditionTrue, Reason: string(nodeusbdevicecondition.Ready), Message: "Node status"}},
			},
		}

		template := &resourcev1.ResourceClaimTemplate{
			ObjectMeta: metav1.ObjectMeta{Name: ResourceClaimTemplateName("usb-device-cr"), Namespace: "default"},
			Spec: buildResourceClaimTemplateSpec(&v1alpha2.USBDevice{
				ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr", Namespace: "default"},
				Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-old-name"}},
			}),
		}

		vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
		vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(usbDevice, nodeUSBDevice, template).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

		res := reconciler.NewResource(
			types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
			cl,
			func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
			func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
		)
		Expect(res.Fetch(ctx)).To(Succeed())

		st := state.New(cl, res)
		h := NewLifecycleHandler(cl)
		_, err := h.Handle(ctx, st)
		Expect(err).NotTo(HaveOccurred())

		updated := &resourcev1.ResourceClaimTemplate{}
		err = cl.Get(ctx, types.NamespacedName{Name: ResourceClaimTemplateName("usb-device-cr"), Namespace: "default"}, updated)
		Expect(err).NotTo(HaveOccurred())

		expr := updated.Spec.Spec.Devices.Requests[0].Exactly.Selectors[0].CEL.Expression
		Expect(expr).To(ContainSubstring(`device.attributes["virtualization-usb"].name == "usb-new-name"`))
		Expect(updated.Annotations).To(HaveKeyWithValue(annotations.AnnUSBClaimSpecHash, claimSpecHash(updated.Spec)))
	})

	It("should not recreate ResourceClaimTemplate without hash annotation when spec matches", func() {
		usbDevice := &v1alpha2.USBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr", Namespace: "default", UID: "usb-uid-1"},
			Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-name", VendorID: "1234", ProductID: "5678"}},
		}

		nodeUSBDevice := &v1alpha2.NodeUSBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr"},
			Status: v1alpha2.NodeUSBDeviceStatus{
				Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-name", VendorID: "1234", ProductID: "5678"},
				NodeName:   "node-1",
				Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Status: metav1.ConditionTrue, Reason: string(nodeusbdevicecondition.Ready), Message: "Node status"}},
			},
		}

		template := &resourcev1.ResourceClaimTemplate{
			ObjectMeta: metav1.ObjectMeta{
				Name:      ResourceClaimTemplateName("usb-device-cr"),
				Namespace: "default",
				Labels:    map[string]string{"keep": "me"},
				// The controller made it: the device controls it.
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(usbDevice, v1alpha2.SchemeGroupVersion.WithKind(v1alpha2.USBDeviceKind))},
			},
			Spec: buildResourceClaimTemplateSpec(usbDevice),
		}

		vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
		vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(usbDevice, nodeUSBDevice, template).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

		res := reconciler.NewResource(
			types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
			cl,
			func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
			func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
		)
		Expect(res.Fetch(ctx)).To(Succeed())

		st := state.New(cl, res)
		h := NewLifecycleHandler(cl)
		_, err := h.Handle(ctx, st)
		Expect(err).NotTo(HaveOccurred())

		stored := &resourcev1.ResourceClaimTemplate{}
		err = cl.Get(ctx, types.NamespacedName{Name: ResourceClaimTemplateName("usb-device-cr"), Namespace: "default"}, stored)
		Expect(err).NotTo(HaveOccurred())
		Expect(stored.Labels).To(HaveKeyWithValue("keep", "me"))
		Expect(stored.Annotations).NotTo(HaveKey(annotations.AnnUSBClaimSpecHash))
	})

	DescribeTable("should add the heritage label to the templates it keeps",
		func(templateName string) {
			usbDevice := &v1alpha2.USBDevice{
				ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr", Namespace: "default", UID: "usb-uid-1"},
				Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-name", VendorID: "1234", ProductID: "5678"}},
			}

			nodeUSBDevice := &v1alpha2.NodeUSBDevice{
				ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr"},
				Status: v1alpha2.NodeUSBDeviceStatus{
					Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-name", VendorID: "1234", ProductID: "5678"},
					NodeName:   "node-1",
					Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Status: metav1.ConditionTrue, Reason: string(nodeusbdevicecondition.Ready), Message: "Node status"}},
				},
			}

			template := &resourcev1.ResourceClaimTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name:      templateName,
					UID:       "template-uid-1",
					Namespace: "default",
					// The controller made it: the device controls it.
					OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(usbDevice, v1alpha2.SchemeGroupVersion.WithKind(v1alpha2.USBDeviceKind))},
				},
				Spec: buildResourceClaimTemplateSpec(usbDevice),
			}

			vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
			vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(usbDevice, nodeUSBDevice, template).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

			res := reconciler.NewResource(
				types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
				cl,
				func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
				func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
			)
			Expect(res.Fetch(ctx)).To(Succeed())

			st := state.New(cl, res)
			h := NewLifecycleHandler(cl)
			_, err := h.Handle(ctx, st)
			Expect(err).NotTo(HaveOccurred())

			stored := &resourcev1.ResourceClaimTemplate{}
			Expect(cl.Get(ctx, types.NamespacedName{Name: templateName, Namespace: "default"}, stored)).To(Succeed())
			Expect(stored.Labels).To(HaveKeyWithValue(annotations.HeritageLabel, annotations.HeritageValue))
			Expect(metav1.IsControlledBy(stored, usbDevice)).To(BeTrue())
			Expect(stored.UID).To(Equal(types.UID("template-uid-1")))
		},
		Entry("template with the d8v- prefix", ResourceClaimTemplateName("usb-device-cr")),
		// Virtual machines that started before the d8v- prefix migrate through it.
		Entry("template with the old name", deviceclaim.LegacyTemplateName("usb-device-cr")),
	)

	It("should delete a template with the old name that the device does not control", func() {
		usbDevice := &v1alpha2.USBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr", Namespace: "default", UID: "usb-uid-1"},
			Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-name", VendorID: "1234", ProductID: "5678"}},
		}

		nodeUSBDevice := &v1alpha2.NodeUSBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr"},
			Status: v1alpha2.NodeUSBDeviceStatus{
				Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-name", VendorID: "1234", ProductID: "5678"},
				NodeName:   "node-1",
				Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Status: metav1.ConditionTrue, Reason: string(nodeusbdevicecondition.Ready), Message: "Node status"}},
			},
		}

		// Someone else made it with the old name of the device template.
		template := &resourcev1.ResourceClaimTemplate{
			ObjectMeta: metav1.ObjectMeta{Name: deviceclaim.LegacyTemplateName("usb-device-cr"), Namespace: "default"},
			Spec:       buildResourceClaimTemplateSpec(usbDevice),
		}

		vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
		vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(usbDevice, nodeUSBDevice, template).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

		res := reconciler.NewResource(
			types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
			cl,
			func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
			func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
		)
		Expect(res.Fetch(ctx)).To(Succeed())

		st := state.New(cl, res)
		h := NewLifecycleHandler(cl)
		_, err := h.Handle(ctx, st)
		Expect(err).NotTo(HaveOccurred())

		err = cl.Get(ctx, types.NamespacedName{Name: deviceclaim.LegacyTemplateName("usb-device-cr"), Namespace: "default"}, &resourcev1.ResourceClaimTemplate{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue())

		stored := &resourcev1.ResourceClaimTemplate{}
		Expect(cl.Get(ctx, types.NamespacedName{Name: ResourceClaimTemplateName("usb-device-cr"), Namespace: "default"}, stored)).To(Succeed())
		Expect(metav1.IsControlledBy(stored, usbDevice)).To(BeTrue())
	})

	It("should recreate a template the device does not control", func() {
		usbDevice := &v1alpha2.USBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr", Namespace: "default", UID: "usb-uid-1"},
			Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-name", VendorID: "1234", ProductID: "5678"}},
		}

		nodeUSBDevice := &v1alpha2.NodeUSBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr"},
			Status: v1alpha2.NodeUSBDeviceStatus{
				Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-name", VendorID: "1234", ProductID: "5678"},
				NodeName:   "node-1",
				Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Status: metav1.ConditionTrue, Reason: string(nodeusbdevicecondition.Ready), Message: "Node status"}},
			},
		}

		template := &resourcev1.ResourceClaimTemplate{
			ObjectMeta: metav1.ObjectMeta{
				Name:      ResourceClaimTemplateName("usb-device-cr"),
				Namespace: "default",
				Labels:    map[string]string{"keep": "me"},
			},
			Spec: buildResourceClaimTemplateSpec(usbDevice),
		}

		vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
		vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(usbDevice, nodeUSBDevice, template).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

		res := reconciler.NewResource(
			types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
			cl,
			func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
			func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
		)
		Expect(res.Fetch(ctx)).To(Succeed())

		st := state.New(cl, res)
		h := NewLifecycleHandler(cl)
		_, err := h.Handle(ctx, st)
		Expect(err).NotTo(HaveOccurred())

		stored := &resourcev1.ResourceClaimTemplate{}
		Expect(cl.Get(ctx, types.NamespacedName{Name: ResourceClaimTemplateName("usb-device-cr"), Namespace: "default"}, stored)).To(Succeed())
		Expect(metav1.IsControlledBy(stored, usbDevice)).To(BeTrue())
		Expect(stored.Labels).NotTo(HaveKey("keep"))
		Expect(stored.Labels).To(HaveKeyWithValue(annotations.HeritageLabel, annotations.HeritageValue))
	})

	It("should not recreate ResourceClaimTemplate when spec hash matches", func() {
		usbDevice := &v1alpha2.USBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr", Namespace: "default", UID: "usb-uid-1"},
			Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-name", VendorID: "1234", ProductID: "5678"}},
		}

		nodeUSBDevice := &v1alpha2.NodeUSBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-cr"},
			Status: v1alpha2.NodeUSBDeviceStatus{
				Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-name", VendorID: "1234", ProductID: "5678"},
				NodeName:   "node-1",
				Conditions: []metav1.Condition{{Type: string(nodeusbdevicecondition.ReadyType), Status: metav1.ConditionTrue, Reason: string(nodeusbdevicecondition.Ready), Message: "Node status"}},
			},
		}

		template := buildResourceClaimTemplate(usbDevice, ResourceClaimTemplateName("usb-device-cr"), buildResourceClaimTemplateSpec(usbDevice))
		template.Labels = map[string]string{"keep": "me"}

		vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
		vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(usbDevice, nodeUSBDevice, template).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

		res := reconciler.NewResource(
			types.NamespacedName{Name: usbDevice.Name, Namespace: usbDevice.Namespace},
			cl,
			func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
			func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
		)
		Expect(res.Fetch(ctx)).To(Succeed())

		st := state.New(cl, res)
		h := NewLifecycleHandler(cl)
		_, err := h.Handle(ctx, st)
		Expect(err).NotTo(HaveOccurred())

		stored := &resourcev1.ResourceClaimTemplate{}
		err = cl.Get(ctx, types.NamespacedName{Name: ResourceClaimTemplateName("usb-device-cr"), Namespace: "default"}, stored)
		Expect(err).NotTo(HaveOccurred())
		Expect(stored.Labels).To(HaveKeyWithValue("keep", "me"))
	})

	It("should keep the template named before the d8v- prefix and add the template with the prefix", func() {
		device := &v1alpha2.USBDevice{
			ObjectMeta: metav1.ObjectMeta{Name: "usb-device-1", Namespace: "default", UID: "usb-uid-1"},
			Status:     v1alpha2.USBDeviceStatus{Attributes: v1alpha2.NodeUSBDeviceAttributes{Name: "usb-device-1", VendorID: "0000", ProductID: "0000"}},
		}
		// A running virtual machine that started before the update refers to this template.
		legacy := buildResourceClaimTemplate(device, "usb-device-1-template", buildResourceClaimTemplateSpec(device))

		vmObj, vmField, vmExtractValue := indexer.IndexVMByUSBDevice()
		vmNodeObj, vmNodeField, vmNodeExtractValue := indexer.IndexVMByNode()
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(device, legacy).WithIndex(vmObj, vmField, vmExtractValue).WithIndex(vmNodeObj, vmNodeField, vmNodeExtractValue).Build()

		res := reconciler.NewResource(
			types.NamespacedName{Name: device.Name, Namespace: device.Namespace},
			cl,
			func() *v1alpha2.USBDevice { return &v1alpha2.USBDevice{} },
			func(obj *v1alpha2.USBDevice) v1alpha2.USBDeviceStatus { return obj.Status },
		)
		Expect(res.Fetch(ctx)).To(Succeed())

		_, err := NewLifecycleHandler(cl).Handle(ctx, state.New(cl, res))
		Expect(err).NotTo(HaveOccurred())

		Expect(ResourceClaimTemplateName("usb-device-1")).To(Equal("d8v-usb-device-1-template"))
		Expect(cl.Get(ctx, types.NamespacedName{Name: "d8v-usb-device-1-template", Namespace: "default"}, &resourcev1.ResourceClaimTemplate{})).To(Succeed())
		Expect(cl.Get(ctx, types.NamespacedName{Name: "usb-device-1-template", Namespace: "default"}, &resourcev1.ResourceClaimTemplate{})).To(Succeed())
	})
})
