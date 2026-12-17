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

package validator

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

var _ = Describe("Adoption annotation validation", func() {
	It("rejects changing or removing the request even when generation is unchanged", func() {
		v := NewSpecChangesValidator(nil)
		old := &v1alpha2.VirtualDisk{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{annotations.AnnAdoptPVC: "copy"}}}
		next := old.DeepCopy()
		next.Annotations[annotations.AnnAdoptPVC] = "other"
		_, err := v.ValidateUpdate(context.Background(), old, next)
		Expect(err).To(HaveOccurred())
		delete(next.Annotations, annotations.AnnAdoptPVC)
		_, err = v.ValidateUpdate(context.Background(), old, next)
		Expect(err).To(HaveOccurred())
	})
	It("rejects adding the annotation after creation", func() {
		v := NewSpecChangesValidator(nil)
		old := &v1alpha2.VirtualDisk{}
		next := &v1alpha2.VirtualDisk{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{annotations.AnnAdoptPVC: "copy"}}}
		_, err := v.ValidateUpdate(context.Background(), old, next)
		Expect(err).To(HaveOccurred())

		old = &v1alpha2.VirtualDisk{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"other": "value"}}}
		next = old.DeepCopy()
		next.Annotations[annotations.AnnAdoptPVC] = "copy"
		_, err = v.ValidateUpdate(context.Background(), old, next)
		Expect(err).To(HaveOccurred())

		next.Annotations[annotations.AnnAdoptPVC] = ""
		_, err = v.ValidateUpdate(context.Background(), old, next)
		Expect(err).To(HaveOccurred())
	})
	It("rejects invalid names and data sources", func() {
		v := NewSpecChangesValidator(nil)
		vd := &v1alpha2.VirtualDisk{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{annotations.AnnAdoptPVC: "bad/name"}}}
		_, err := v.ValidateCreate(context.Background(), vd)
		Expect(err).To(HaveOccurred())

		vd.Annotations[annotations.AnnAdoptPVC] = ""
		_, err = v.ValidateCreate(context.Background(), vd)
		Expect(err).To(HaveOccurred())

		vd.Annotations[annotations.AnnAdoptPVC] = "copy"
		vd.Spec.DataSource = &v1alpha2.VirtualDiskDataSource{Type: v1alpha2.DataSourceTypeHTTP}
		_, err = v.ValidateCreate(context.Background(), vd)
		Expect(err).To(HaveOccurred())
	})
	It("accepts a valid claim name on create and an unchanged annotation on update", func() {
		v := NewSpecChangesValidator(nil)
		vd := &v1alpha2.VirtualDisk{
			ObjectMeta: metav1.ObjectMeta{
				Generation:  1,
				Annotations: map[string]string{annotations.AnnAdoptPVC: "copy"},
			},
		}
		_, err := v.ValidateCreate(context.Background(), vd)
		Expect(err).NotTo(HaveOccurred())

		next := vd.DeepCopy()
		next.Generation = 2
		_, err = v.ValidateUpdate(context.Background(), vd, next)
		Expect(err).NotTo(HaveOccurred())
	})
})
