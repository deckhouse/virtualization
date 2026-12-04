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

package deviceclaim

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
)

var _ = Describe("EnsureLegacyTemplate", func() {
	var (
		ctx    context.Context
		scheme *runtime.Scheme
		device *corev1.ConfigMap
		key    types.NamespacedName
	)

	BeforeEach(func() {
		ctx = context.Background()
		scheme = runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(resourcev1.AddToScheme(scheme)).To(Succeed())

		// Any object can own the template: the function checks only the controller reference.
		device = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "pci-a", Namespace: "default", UID: "device-uid"}}
		key = types.NamespacedName{Name: "pci-a-template", Namespace: "default"}
	})

	legacyTemplate := func(owners ...metav1.OwnerReference) *resourcev1.ResourceClaimTemplate {
		return &resourcev1.ResourceClaimTemplate{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace, UID: "template-uid", OwnerReferences: owners},
		}
	}

	It("adds the heritage label to the old template of the device", func() {
		owner := *metav1.NewControllerRef(device, corev1.SchemeGroupVersion.WithKind("ConfigMap"))
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(device, legacyTemplate(owner)).Build()

		Expect(EnsureLegacyTemplate(ctx, cl, device)).To(Succeed())

		stored := &resourcev1.ResourceClaimTemplate{}
		Expect(cl.Get(ctx, key, stored)).To(Succeed())
		Expect(stored.Labels).To(HaveKeyWithValue(annotations.HeritageLabel, annotations.HeritageValue))
		Expect(stored.UID).To(Equal(types.UID("template-uid")))
	})

	It("deletes an old template that the device does not control", func() {
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(device, legacyTemplate()).Build()

		Expect(EnsureLegacyTemplate(ctx, cl, device)).To(Succeed())

		err := cl.Get(ctx, key, &resourcev1.ResourceClaimTemplate{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	})

	It("does nothing when the device has no old template", func() {
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(device).Build()

		Expect(EnsureLegacyTemplate(ctx, cl, device)).To(Succeed())

		list := &resourcev1.ResourceClaimTemplateList{}
		Expect(cl.List(ctx, list, client.InNamespace("default"))).To(Succeed())
		Expect(list.Items).To(BeEmpty())
	})
})
