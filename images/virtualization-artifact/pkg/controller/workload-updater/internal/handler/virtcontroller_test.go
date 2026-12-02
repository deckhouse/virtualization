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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/virtualization-controller/pkg/common/testutil"
)

var _ = Describe("VirtControllerReadiness", func() {
	const (
		launcherImage = "launcher-image:latest"
		name          = "virt-controller"
		namespace     = "d8-virtualization"
	)

	ctx := testutil.ContextBackgroundWithNoOpLogger()

	// newDeployment returns a fully rolled out single-replica virt-controller; mutate adjusts it.
	newDeployment := func(image string, mutate func(*appsv1.Deployment)) *appsv1.Deployment {
		deploy := &appsv1.Deployment{
			TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Generation: 1},
			Spec: appsv1.DeploymentSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{
							Name: "virt-controller",
							Args: []string{"--launcher-image", image},
						}},
					},
				},
			},
			Status: appsv1.DeploymentStatus{
				ObservedGeneration: 1,
				Replicas:           1,
				UpdatedReplicas:    1,
				ReadyReplicas:      1,
			},
		}

		if mutate != nil {
			mutate(deploy)
		}

		return deploy
	}

	haRollout := func(replicas, updated, ready int32) func(*appsv1.Deployment) {
		return func(d *appsv1.Deployment) {
			d.Status.Replicas = replicas
			d.Status.UpdatedReplicas = updated
			d.Status.ReadyReplicas = ready
		}
	}

	It("should return error when deployment is not found", func() {
		fakeClient, err := testutil.NewFakeClientWithObjects()
		Expect(err).NotTo(HaveOccurred())

		ready, err := NewVirtControllerReadiness(fakeClient, launcherImage, namespace, name).IsUpToDate(ctx)
		Expect(err).To(HaveOccurred())
		Expect(ready).To(BeFalse())
	})

	DescribeTable("should evaluate the rollout state and the launcher image",
		func(deploy *appsv1.Deployment, expectedReady bool) {
			fakeClient, err := testutil.NewFakeClientWithObjects(deploy)
			Expect(err).NotTo(HaveOccurred())

			ready, err := NewVirtControllerReadiness(fakeClient, launcherImage, namespace, name).IsUpToDate(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(ready).To(Equal(expectedReady))
		},
		Entry("rolled out with the expected image", newDeployment(launcherImage, nil), true),
		Entry("rolled out with another image", newDeployment("other-image", nil), false),
		Entry("replica is not ready", newDeployment(launcherImage, func(d *appsv1.Deployment) { d.Status.ReadyReplicas = 0 }), false),
		Entry("generation is not observed yet", newDeployment(launcherImage, func(d *appsv1.Deployment) { d.Generation = 2 }), false),
		Entry("HA: all 3 replicas are updated and ready", newDeployment(launcherImage, haRollout(3, 3, 3)), true),
		Entry("HA: not all replicas are updated", newDeployment(launcherImage, haRollout(3, 2, 3)), false),
		Entry("HA: not all replicas are ready", newDeployment(launcherImage, haRollout(3, 3, 2)), false),
	)

	Describe("getVirtLauncherImage", func() {
		newContainerDeployment := func(container corev1.Container) *appsv1.Deployment {
			return &appsv1.Deployment{
				Spec: appsv1.DeploymentSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{Containers: []corev1.Container{container}},
					},
				},
			}
		}

		DescribeTable("should find the launcher image of the virt-controller container",
			func(container corev1.Container, expected string) {
				Expect(getVirtLauncherImage(newContainerDeployment(container))).To(Equal(expected))
			},
			Entry("no virt-controller container", corev1.Container{Name: "sidecar", Args: []string{"--launcher-image", launcherImage}}, ""),
			Entry("no launcher image argument", corev1.Container{Name: "virt-controller", Args: []string{"--some-flag", "value"}}, ""),
			Entry("--launcher-image=<value>", corev1.Container{Name: "virt-controller", Args: []string{"--launcher-image=" + launcherImage}}, launcherImage),
			Entry("--launcher-image <value> in command", corev1.Container{Name: "virt-controller", Command: []string{"virt-controller", "--launcher-image", launcherImage}}, launcherImage),
			Entry("--launcher-image without a value", corev1.Container{Name: "virt-controller", Args: []string{"--launcher-image"}}, ""),
		)
	})
})
