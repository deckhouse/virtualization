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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/reconciler"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vdcondition"
)

var _ = Describe("Existing claim adoption", func() {
	var (
		vd     *v1alpha2.VirtualDisk
		pvc    *corev1.PersistentVolumeClaim
		scheme *runtime.Scheme
	)

	BeforeEach(func() {
		scheme = runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(storagev1.AddToScheme(scheme)).To(Succeed())
		Expect(v1alpha2.AddToScheme(scheme)).To(Succeed())
		vd = &v1alpha2.VirtualDisk{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "disk",
				Namespace: "test",
				UID:       "vd-uid",
				Annotations: map[string]string{
					annotations.AnnAdoptPVC: "copy",
				},
			},
			Spec: v1alpha2.VirtualDiskSpec{
				PersistentVolumeClaim: v1alpha2.VirtualDiskPersistentVolumeClaim{
					Size:         ptr.To(resource.MustParse("64Mi")),
					StorageClass: ptr.To("thin"),
				},
			},
		}
		pvc = &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "copy",
				Namespace: "test",
				UID:       "pvc-uid",
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				VolumeName:       "pv-copy",
				StorageClassName: ptr.To("thin"),
				VolumeMode:       ptr.To(corev1.PersistentVolumeBlock),
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("64Mi"),
					},
				},
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}
	})
	DescribeTable("transfers ownership without changing the claim spec and survives a repeated attempt", func(mode *corev1.PersistentVolumeMode) {
		pvc.Spec.VolumeMode = mode
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()
		h := NewAdoptPVCHandler(c, c)
		original := pvc.Spec.DeepCopy()
		_, err := h.Handle(context.Background(), vd)
		Expect(err).To(MatchError(reconciler.ErrStopHandlerChain))
		Expect(vd.Status.Target.PersistentVolumeClaim).To(Equal("copy"))

		got := &corev1.PersistentVolumeClaim{}
		Expect(c.Get(context.Background(), client.ObjectKeyFromObject(pvc), got)).To(Succeed())
		Expect(got.Spec).To(Equal(*original))
		Expect(metav1.IsControlledBy(got, vd)).To(BeTrue())
		vd.Status.Target.PersistentVolumeClaim = ""
		_, err = h.Handle(context.Background(), vd)
		Expect(err).To(MatchError(reconciler.ErrStopHandlerChain))
		Expect(vd.Status.Target.PersistentVolumeClaim).To(Equal("copy"))
	},
		Entry("Block", ptr.To(corev1.PersistentVolumeBlock)),
		Entry("Filesystem", ptr.To(corev1.PersistentVolumeFilesystem)),
		Entry("default Filesystem", (*corev1.PersistentVolumeMode)(nil)),
	)
	DescribeTable("waits without taking ownership", func(change func(), extra func() client.Object) {
		change()

		objects := []client.Object{pvc}
		if extra != nil {
			objects = append(objects, extra())
		}

		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
		_, err := NewAdoptPVCHandler(c, c).Handle(context.Background(), vd)
		Expect(err).To(MatchError(reconciler.ErrStopHandlerChain))
		Expect(vd.Status.Target.PersistentVolumeClaim).To(BeEmpty())
		Expect(vd.Status.Phase).To(Equal(v1alpha2.DiskPending))

		ready, ok := conditions.GetCondition(vdcondition.ReadyType, vd.Status.Conditions)
		Expect(ok).To(BeTrue())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Message).NotTo(BeEmpty())

		got := &corev1.PersistentVolumeClaim{}
		Expect(c.Get(context.Background(), client.ObjectKeyFromObject(pvc), got)).To(Succeed())
		Expect(got.OwnerReferences).To(Equal(pvc.OwnerReferences))
	},
		Entry("a claim owned elsewhere", func() { pvc.OwnerReferences = []metav1.OwnerReference{{UID: "foreign", Kind: "Other"}} }, nil),
		Entry("a pending claim", func() { pvc.Status.Phase = corev1.ClaimPending }, nil),
		Entry("a terminating claim", func() {
			now := metav1.Now()
			pvc.DeletionTimestamp = &now
			pvc.Finalizers = []string{"kubernetes.io/pvc-protection"}
		}, nil),
		Entry("a mismatched size", func() { vd.Spec.PersistentVolumeClaim.Size = ptr.To(resource.MustParse("128Mi")) }, nil),
		Entry("a mismatched class", func() { vd.Spec.PersistentVolumeClaim.StorageClass = ptr.To("other") }, nil),
		Entry("a claim without storage class", func() {
			vd.Spec.PersistentVolumeClaim.StorageClass = nil
			pvc.Spec.StorageClassName = nil
		}, nil),
		Entry("a claim with empty storage class", func() {
			vd.Spec.PersistentVolumeClaim.StorageClass = nil
			pvc.Spec.StorageClassName = ptr.To("")
		}, nil),
		Entry("a live consumer", func() {}, func() client.Object {
			return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "consumer", Namespace: "test"}, Spec: corev1.PodSpec{Volumes: []corev1.Volume{{Name: "disk", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "copy"}}}}}}
		}),
		Entry("a terminating consumer", func() {}, func() client.Object {
			now := metav1.Now()

			return &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "consumer", Namespace: "test", DeletionTimestamp: &now, Finalizers: []string{"kubernetes"}},
				Spec:       corev1.PodSpec{Volumes: []corev1.Volume{{Name: "disk", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "copy"}}}}},
				Status:     corev1.PodStatus{Phase: corev1.PodRunning},
			}
		}),
		Entry("an outstanding attachment", func() {}, func() client.Object {
			return &storagev1.VolumeAttachment{ObjectMeta: metav1.ObjectMeta{Name: "attachment"}, Spec: storagev1.VolumeAttachmentSpec{Source: storagev1.VolumeAttachmentSource{PersistentVolumeName: ptr.To("pv-copy")}}}
		}),
	)
	It("waits with a StorageClass reason when the claim has no StorageClass", func() {
		vd.Spec.PersistentVolumeClaim.StorageClass = nil
		pvc.Spec.StorageClassName = nil

		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()
		_, err := NewAdoptPVCHandler(c, c).Handle(context.Background(), vd)
		Expect(err).To(MatchError(reconciler.ErrStopHandlerChain))

		ready, ok := conditions.GetCondition(vdcondition.ReadyType, vd.Status.Conditions)
		Expect(ok).To(BeTrue())
		Expect(ready.Message).To(ContainSubstring("StorageClass"))
	})
	It("adopts a claim used only by completed pods", func() {
		consumer := func(name string, phase corev1.PodPhase) *corev1.Pod {
			return &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test"},
				Spec:       corev1.PodSpec{Volumes: []corev1.Volume{{Name: "disk", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "copy"}}}}},
				Status:     corev1.PodStatus{Phase: phase},
			}
		}

		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			pvc,
			consumer("succeeded", corev1.PodSucceeded),
			consumer("failed", corev1.PodFailed),
		).Build()

		_, err := NewAdoptPVCHandler(c, c).Handle(context.Background(), vd)
		Expect(err).To(MatchError(reconciler.ErrStopHandlerChain))
		Expect(vd.Status.Target.PersistentVolumeClaim).To(Equal("copy"))

		got := &corev1.PersistentVolumeClaim{}
		Expect(c.Get(context.Background(), client.ObjectKeyFromObject(pvc), got)).To(Succeed())
		Expect(metav1.IsControlledBy(got, vd)).To(BeTrue())
	})
	It("does not create a missing claim", func() {
		c := fake.NewClientBuilder().WithScheme(scheme).Build()
		_, err := NewAdoptPVCHandler(c, c).Handle(context.Background(), vd)
		Expect(err).To(MatchError(reconciler.ErrStopHandlerChain))
		Expect(vd.Status.Target.PersistentVolumeClaim).To(BeEmpty())

		list := &corev1.PersistentVolumeClaimList{}
		Expect(c.List(context.Background(), list)).To(Succeed())
		Expect(list.Items).To(BeEmpty())
	})
})
