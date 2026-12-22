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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/virtualization-controller/pkg/common/testutil"
)

var _ = Describe("VirtHandlerReadiness", func() {
	const (
		name      = "virt-handler"
		namespace = "d8-virtualization"
	)

	ctx := testutil.ContextBackgroundWithNoOpLogger()

	newDaemonSet := func(mutate func(*appsv1.DaemonSet)) *appsv1.DaemonSet {
		ds := &appsv1.DaemonSet{
			TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DaemonSet"},
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Generation: 1},
			Status: appsv1.DaemonSetStatus{
				ObservedGeneration:     1,
				DesiredNumberScheduled: 4,
				UpdatedNumberScheduled: 4,
				NumberReady:            4,
				NumberAvailable:        4,
			},
		}

		if mutate != nil {
			mutate(ds)
		}

		return ds
	}

	It("should return error when daemonset is not found", func() {
		fakeClient, err := testutil.NewFakeClientWithObjects()
		Expect(err).NotTo(HaveOccurred())

		ready, err := NewVirtHandlerReadiness(fakeClient, namespace).IsUpToDate(ctx)
		Expect(err).To(HaveOccurred())
		Expect(ready).To(BeFalse())
	})

	DescribeTable("should evaluate the DaemonSet rollout state",
		func(ds *appsv1.DaemonSet, expectedReady bool) {
			fakeClient, err := testutil.NewFakeClientWithObjects(ds)
			Expect(err).NotTo(HaveOccurred())

			ready, err := NewVirtHandlerReadiness(fakeClient, namespace).IsUpToDate(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(ready).To(Equal(expectedReady))
		},
		Entry("all pods are updated and ready", newDaemonSet(nil), true),
		Entry("generation is not observed yet", newDaemonSet(func(ds *appsv1.DaemonSet) { ds.Generation = 2 }), false),
		Entry("no pods are desired yet", newDaemonSet(func(ds *appsv1.DaemonSet) {
			ds.Status.DesiredNumberScheduled = 0
		}), false),
		Entry("not all pods are updated", newDaemonSet(func(ds *appsv1.DaemonSet) {
			ds.Status.UpdatedNumberScheduled = 3
		}), false),
		Entry("not all pods are ready", newDaemonSet(func(ds *appsv1.DaemonSet) {
			ds.Status.NumberReady = 3
		}), false),
		Entry("not all pods are available", newDaemonSet(func(ds *appsv1.DaemonSet) {
			ds.Status.NumberAvailable = 3
		}), false),
		Entry("some pods are unavailable", newDaemonSet(func(ds *appsv1.DaemonSet) {
			ds.Status.NumberUnavailable = 1
		}), false),
	)
})
