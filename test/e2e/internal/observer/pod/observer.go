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

// Package pod provides a Pod-specialized observer.
package pod

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/test/e2e/internal/framework"
	"github.com/deckhouse/virtualization/test/e2e/internal/observer"
)

type Observer = observer.Observer[*corev1.Pod]

type Predicate = observer.Predicate[*corev1.Pod]

func StartObserver(ctx context.Context, f *framework.Framework, pod *corev1.Pod) Observer {
	GinkgoHelper()

	obs, err := observer.New[*corev1.Pod](
		ctx,
		f.KubeClient().CoreV1().Pods(pod.Namespace),
		pod.Name,
		pod.Namespace,
	)
	Expect(err).NotTo(HaveOccurred(), "failed to start observer for Pod %s/%s", pod.Namespace, pod.Name)

	go failFastOnInvariant(obs, fmt.Sprintf("Pod %s/%s", pod.Namespace, pod.Name))

	DeferCleanup(func() {
		obs.Stop()
		Expect(obs.Err()).NotTo(HaveOccurred(),
			"Pod %s/%s observer reported an invariant violation",
			pod.Namespace, pod.Name)
	})

	return obs
}

// WaitForImageImporterRunning waits until a pod owned by the image mounts its
// source PVC and starts. It returns the running importer pod so callers can
// assert on its state immediately after an action that must race the import.
func WaitForImageImporterRunning(ctx context.Context, f *framework.Framework, vi *v1alpha2.VirtualImage, sourcePVC string) *corev1.Pod {
	GinkgoHelper()

	pods := f.KubeClient().CoreV1().Pods(vi.Namespace)

	var running *corev1.Pod

	Eventually(ctx, func(ctx context.Context) error {
		list, err := pods.List(ctx, metav1.ListOptions{})
		if err != nil {
			return fmt.Errorf("list importer pods for VirtualImage %s: %w", vi.Name, err)
		}

		for i := range list.Items {
			pod := &list.Items[i]
			if !metav1.IsControlledBy(pod, vi) {
				continue
			}

			for _, volume := range pod.Spec.Volumes {
				if volume.PersistentVolumeClaim == nil || volume.PersistentVolumeClaim.ClaimName != sourcePVC {
					continue
				}

				if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
					StopTrying(fmt.Sprintf("importer %s already entered %s: %s", pod.Name, pod.Status.Phase, containerDiagnostics(pod))).Now()
				}

				if pod.Status.Phase != corev1.PodRunning {
					return fmt.Errorf("importer %s for VirtualImage %s is %s", pod.Name, vi.Name, pod.Status.Phase)
				}

				running = pod.DeepCopy()

				return nil
			}
		}

		return fmt.Errorf("no importer for VirtualImage %s mounts source PVC %s", vi.Name, sourcePVC)
	}).WithTimeout(framework.LongTimeout).WithPolling(250 * time.Millisecond).Should(Succeed())

	return running
}

func failFastOnInvariant(obs Observer, label string) {
	defer GinkgoRecover()

	select {
	case <-obs.InvariantViolated():
	case <-obs.Stopped():
	}

	if err := obs.Err(); err != nil {
		Fail(fmt.Sprintf("%s observer reported an invariant violation: %s", label, err))
	}
}
