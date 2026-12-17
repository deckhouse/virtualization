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

package service

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/deckhouse/virtualization-controller/pkg/controller/supplements"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

var _ = Describe("DiskService.CleanUp", func() {
	var (
		sup    supplements.Generator
		scheme *runtime.Scheme
	)

	BeforeEach(func() {
		scheme = runtime.NewScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(netv1.AddToScheme(scheme)).To(Succeed())

		sup = supplements.NewGenerator("vd", "disk", "test", "vd-uid")
	})

	newClaim := func(owners ...metav1.OwnerReference) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
			Name:            sup.PersistentVolumeClaim().Name,
			Namespace:       sup.PersistentVolumeClaim().Namespace,
			OwnerReferences: owners,
		}}
	}

	cleanUp := func(pvc *corev1.PersistentVolumeClaim) error {
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()
		svc := NewDiskService(c, nil, NewProtectionService(c, v1alpha2.FinalizerPVCProtection), "test")

		_, _, err := svc.CleanUp(context.Background(), sup)
		if err != nil {
			return err
		}

		return c.Get(context.Background(), client.ObjectKeyFromObject(pvc), &corev1.PersistentVolumeClaim{})
	}

	It("deletes the claim that names the disk as its owner", func() {
		pvc := newClaim(metav1.OwnerReference{APIVersion: "v1", Kind: "VirtualDisk", Name: "disk", UID: "vd-uid"})

		Expect(apierrors.IsNotFound(cleanUp(pvc))).To(BeTrue())
	})

	It("keeps the claim that no longer names the disk as its owner", func() {
		Expect(cleanUp(newClaim())).To(Succeed())
	})
})
