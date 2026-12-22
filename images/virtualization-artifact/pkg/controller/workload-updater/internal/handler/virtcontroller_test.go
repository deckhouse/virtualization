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

const (
	virtControllerName              = "virt-controller"
	virtControllerNamespace         = "d8-virtualization"
	virtControllerLauncherImage     = "launcher-image:latest"
	virtControllerInitialReplicas   = int32(1)
	virtControllerInitialGeneration = int64(2)
)

var _ = Describe("VirtControllerReadiness", func() {
	ctx := testutil.ContextBackgroundWithNoOpLogger()

	It("should return error when deployment is not found", func() {
		fakeClient, err := testutil.NewFakeClientWithObjects()
		Expect(err).NotTo(HaveOccurred())

		ready, err := NewVirtControllerReadiness(fakeClient, virtControllerLauncherImage, virtControllerNamespace, virtControllerName).IsUpToDate(ctx)
		Expect(err).To(HaveOccurred())
		Expect(ready).To(BeFalse())
	})

	DescribeTable("should evaluate the rollout state and the launcher image",
		func(deploy *appsv1.Deployment, expectedReady bool) {
			fakeClient, err := testutil.NewFakeClientWithObjects(deploy)
			Expect(err).NotTo(HaveOccurred())

			ready, err := NewVirtControllerReadiness(fakeClient, virtControllerLauncherImage, virtControllerNamespace, virtControllerName).IsUpToDate(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(ready).To(Equal(expectedReady))
		},
		Entry("success if rolled out with the expected image", NewVirtControllerDeployment(virtControllerLauncherImage, nil), true),
		Entry("fail if rolled out with another image", NewVirtControllerDeployment("other-image", nil), false),
		Entry("fail if the new template generation is not observed yet", NewVirtControllerDeployment(virtControllerLauncherImage, func(d *appsv1.Deployment) { d.Generation++ }), false),
		Entry("fail if replica is not ready", NewVirtControllerDeployment(virtControllerLauncherImage, func(d *appsv1.Deployment) { d.Status.ReadyReplicas = 0 }), false),
		Entry("fail if only the old controller replica is ready", NewVirtControllerDeployment(virtControllerLauncherImage, func(d *appsv1.Deployment) { d.Status.UpdatedReplicas = 0 }), false),
		Entry("fail if the replacement replica is not available", NewVirtControllerDeployment(virtControllerLauncherImage, func(deploy *appsv1.Deployment) { deploy.Status.AvailableReplicas = 0 }), false),
		Entry("fail if old and replacement replicas are both ready", NewVirtControllerDeployment(virtControllerLauncherImage, func(deploy *appsv1.Deployment) {
			replicas := int32(2)
			deploy.Spec.Replicas = &replicas
			deploy.Status.Replicas = 2
			deploy.Status.AvailableReplicas = 2
			deploy.Status.ReadyReplicas = 2
			deploy.Status.UpdatedReplicas = 1
		}), false),

		Entry("fail if the controller is scaled to zero", NewVirtControllerDeployment(virtControllerLauncherImage, func(deploy *appsv1.Deployment) {
			replicas := int32(0)
			deploy.Spec.Replicas = &replicas
			deploy.Status.Replicas = 0
			deploy.Status.ReadyReplicas = 0
			deploy.Status.UpdatedReplicas = 0
			deploy.Status.AvailableReplicas = 0
		}), false),
		Entry("HA: success when all 3 replicas are updated and ready", NewVirtControllerDeployment(virtControllerLauncherImage, haRollout(3, 3, 3, 3)), true),
		Entry("HA: fail if not all replicas are updated", NewVirtControllerDeployment(virtControllerLauncherImage, haRollout(3, 2, 3, 2)), false),
		Entry("HA: fail if not all replicas are ready", NewVirtControllerDeployment(virtControllerLauncherImage, haRollout(3, 3, 2, 2)), false),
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
			Entry("no virt-controller container", corev1.Container{Name: "sidecar", Args: []string{"--launcher-image", virtControllerLauncherImage}}, ""),
			Entry("no launcher image argument", corev1.Container{Name: "virt-controller", Args: []string{"--some-flag", "value"}}, ""),
			Entry("--launcher-image=<value>", corev1.Container{Name: "virt-controller", Args: []string{"--launcher-image=" + virtControllerLauncherImage}}, virtControllerLauncherImage),
			Entry("--launcher-image <value> in command", corev1.Container{Name: "virt-controller", Command: []string{"virt-controller", "--launcher-image", virtControllerLauncherImage}}, virtControllerLauncherImage),
			Entry("--launcher-image without a value", corev1.Container{Name: "virt-controller", Args: []string{"--launcher-image"}}, ""),
		)
	})
})

// NewVirtControllerDeployment returns a fully rolled out single-replica virt-controller; mutate adjusts it.
func NewVirtControllerDeployment(image string, mutate func(*appsv1.Deployment)) *appsv1.Deployment {
	replicas := virtControllerInitialReplicas
	generation := virtControllerInitialGeneration
	deploy := &appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{
			Name:       virtControllerName,
			Namespace:  virtControllerNamespace,
			Generation: generation,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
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
			ObservedGeneration: generation,
			Replicas:           replicas,
			UpdatedReplicas:    replicas,
			ReadyReplicas:      replicas,
			AvailableReplicas:  replicas,
		},
	}

	if mutate != nil {
		mutate(deploy)
	}

	return deploy
}

// haRollout is a mutate function to produce deployment specific for HA clusters.
func haRollout(replicas, updated, ready, available int32) func(*appsv1.Deployment) {
	return func(d *appsv1.Deployment) {
		d.Spec.Replicas = &replicas
		d.Status.Replicas = replicas
		d.Status.UpdatedReplicas = updated
		d.Status.ReadyReplicas = ready
		d.Status.AvailableReplicas = available
	}
}

// notReady emulates "just updated" state: generation is increased, rollout is in progress.
func notReady() func(*appsv1.Deployment) {
	return func(d *appsv1.Deployment) {
		newReplicas := int32(2)

		d.Generation++
		d.Spec.Replicas = &newReplicas
		d.Status.Replicas = newReplicas
		d.Status.UpdatedReplicas = 0
	}
}
