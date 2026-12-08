/*
Copyright 2025 Flant JSC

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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vm"
	"github.com/deckhouse/virtualization-controller/pkg/common/testutil"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
)

type firmwareMigrationStub struct {
	onceMigrate func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error)
}

func (s *firmwareMigrationStub) OnceMigrate(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
	return s.onceMigrate(ctx, vm, annotationKey, annotationExpectedValue)
}

var _ = Describe("TestFirmwareHandler", func() {
	const (
		name      = "vm-firmware"
		namespace = "default"

		firmwareImage = "firmware-image:latest"

		virtControllerName      = "virt-controller"
		virtControllerNamespace = "d8-virtualization"
	)

	var (
		serviceCompleteErr = errors.New("service is complete")
		ctx                = testutil.ContextBackgroundWithNoOpLogger()
		fakeClient         client.Client
	)

	AfterEach(func() {
		fakeClient = nil
	})

	newVM := func(firmwareUpToDateStatus metav1.ConditionStatus) *v1alpha2.VirtualMachine {
		vm := vmbuilder.NewEmpty(name, namespace)
		vm.Status.Conditions = append(vm.Status.Conditions, metav1.Condition{
			Type:   vmcondition.TypeFirmwareUpToDate.String(),
			Status: firmwareUpToDateStatus,
		})

		return vm
	}

	newVMNeedMigrate := func() *v1alpha2.VirtualMachine {
		return newVM(metav1.ConditionFalse)
	}

	newVMUpToDate := func() *v1alpha2.VirtualMachine {
		return newVM(metav1.ConditionTrue)
	}

	setupFirmwareEnvironment := func(vm *v1alpha2.VirtualMachine, objs ...client.Object) client.Client {
		allObjects := []client.Object{vm}
		allObjects = append(allObjects, objs...)
		fakeClient, err := testutil.NewFakeClientWithObjects(allObjects...)
		Expect(err).NotTo(HaveOccurred())

		return fakeClient
	}

	newVirtController := func(ready bool, launcherImage string) *appsv1.Deployment {
		replicas := int32(1)
		deploy := &appsv1.Deployment{
			TypeMeta: metav1.TypeMeta{
				APIVersion: "apps/v1",
				Kind:       "Deployment",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:       virtControllerName,
				Namespace:  virtControllerNamespace,
				Generation: 2,
			},
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas,
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{
								Name: "virt-controller",
								Args: []string{"--launcher-image", launcherImage},
							},
						},
					},
				},
			},
		}

		deploy.Status.ObservedGeneration = deploy.Generation
		deploy.Status.Replicas = replicas
		deploy.Status.UpdatedReplicas = replicas

		if ready {
			deploy.Status.ReadyReplicas = replicas
			deploy.Status.AvailableReplicas = replicas
		}

		return deploy
	}

	DescribeTable("FirmwareHandler should return serviceCompleteErr if migration executed",
		func(vm *v1alpha2.VirtualMachine, deploy *appsv1.Deployment, needMigrate bool) {
			fakeClient = setupFirmwareEnvironment(vm, deploy)

			mockMigration := &firmwareMigrationStub{
				onceMigrate: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
					return true, serviceCompleteErr
				},
			}

			h := NewFirmwareHandler(fakeClient, mockMigration, firmwareImage, virtControllerNamespace, virtControllerName, false)
			_, err := h.Handle(ctx, vm)

			if needMigrate {
				Expect(err).To(HaveOccurred())
				Expect(err).To(MatchError(serviceCompleteErr))
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
		},
		Entry("Migration should be executed", newVMNeedMigrate(), newVirtController(true, firmwareImage), true),
		Entry("Migration not should be executed", newVMUpToDate(), newVirtController(true, firmwareImage), false),
		Entry("Migration not should be executed because virt-controller not ready", newVMNeedMigrate(), newVirtController(false, firmwareImage), false),
		Entry("Migration not should be executed because virt-controller ready but has wrong image", newVMNeedMigrate(), newVirtController(true, "wrong-image"), false),
	)

	It("should call migration when update is needed and virt-controller is ready", func() {
		vm := newVMNeedMigrate()
		deploy := newVirtController(true, firmwareImage)
		fakeClient = setupFirmwareEnvironment(vm, deploy)

		migrationCalled := false
		h := NewFirmwareHandler(fakeClient, &firmwareMigrationStub{
			onceMigrate: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
				migrationCalled = true
				return false, nil
			},
		}, firmwareImage, virtControllerNamespace, virtControllerName, false)

		_, err := h.Handle(ctx, vm)
		Expect(err).NotTo(HaveOccurred())
		Expect(migrationCalled).To(BeTrue())
	})

	It("should skip migration when firmware update is disabled", func() {
		vm := newVMNeedMigrate()
		deploy := newVirtController(true, firmwareImage)
		fakeClient = setupFirmwareEnvironment(vm, deploy)

		migrationCalled := false
		h := NewFirmwareHandler(fakeClient, &firmwareMigrationStub{
			onceMigrate: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
				migrationCalled = true
				return false, nil
			},
		}, firmwareImage, virtControllerNamespace, virtControllerName, true)

		_, err := h.Handle(ctx, vm)
		Expect(err).NotTo(HaveOccurred())
		Expect(migrationCalled).To(BeFalse())
	})

	It("should return nil when vm is nil", func() {
		h := NewFirmwareHandler(nil, nil, firmwareImage, virtControllerNamespace, virtControllerName, false)

		_, err := h.Handle(ctx, nil)
		Expect(err).NotTo(HaveOccurred())
	})

	It("should return nil when vm has deletion timestamp", func() {
		vm := newVMNeedMigrate()
		now := metav1.Now()
		vm.DeletionTimestamp = &now

		h := NewFirmwareHandler(nil, nil, firmwareImage, virtControllerNamespace, virtControllerName, false)
		_, err := h.Handle(ctx, vm)
		Expect(err).NotTo(HaveOccurred())
	})

	It("should return error when virt-controller deployment get fails", func() {
		vm := newVMNeedMigrate()
		fakeClient = setupFirmwareEnvironment(vm)

		h := NewFirmwareHandler(fakeClient, &firmwareMigrationStub{
			onceMigrate: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
				return false, nil
			},
		}, firmwareImage, virtControllerNamespace, virtControllerName, false)

		_, err := h.Handle(ctx, vm)
		Expect(err).To(HaveOccurred())
	})

	Describe("needUpdate", func() {
		buildVMWithConditions := func(conditions []metav1.Condition) *v1alpha2.VirtualMachine {
			vm := vmbuilder.NewEmpty(name, namespace)
			vm.Status.Conditions = conditions

			return vm
		}

		DescribeTable("should evaluate FirmwareUpToDate condition",
			func(vm *v1alpha2.VirtualMachine, expected bool) {
				h := NewFirmwareHandler(nil, nil, firmwareImage, virtControllerNamespace, virtControllerName, false)
				Expect(h.needUpdate(vm)).To(Equal(expected))
			},
			Entry("FirmwareUpToDate is False", buildVMWithConditions([]metav1.Condition{{
				Type:   vmcondition.TypeFirmwareUpToDate.String(),
				Status: metav1.ConditionFalse,
			}}), true),
			Entry("FirmwareUpToDate is True", buildVMWithConditions([]metav1.Condition{{
				Type:   vmcondition.TypeFirmwareUpToDate.String(),
				Status: metav1.ConditionTrue,
			}}), false),
			Entry("FirmwareUpToDate is absent", buildVMWithConditions([]metav1.Condition{{
				Type:   "SomeOtherCondition",
				Status: metav1.ConditionTrue,
			}}), false),
		)
	})

	DescribeTable("wait for the Deployment rollout before firmware migration",
		func(change func(*appsv1.Deployment)) {
			vm := newVMNeedMigrate()
			deploy := newVirtController(true, firmwareImage)
			change(deploy)
			fakeClient = setupFirmwareEnvironment(vm, deploy)
			migrationCalled := false
			h := NewFirmwareHandler(fakeClient, &firmwareMigrationStub{
				onceMigrate: func(context.Context, *v1alpha2.VirtualMachine, string, string) (bool, error) {
					migrationCalled = true
					return true, nil
				},
			}, firmwareImage, virtControllerNamespace, virtControllerName, false)

			result, err := h.Handle(ctx, vm)
			Expect(err).NotTo(HaveOccurred())
			Expect(migrationCalled).To(BeFalse(), "An old controller can render an old launcher while the Deployment rolls out")
			Expect(result.RequeueAfter).To(BeNumerically(">", 0), "Firmware migration must retry after the controller rollout")
		},
		Entry("the new template generation is not observed", func(deploy *appsv1.Deployment) {
			deploy.Status.ObservedGeneration = deploy.Generation - 1
		}),
		Entry("only the old controller replica is ready", func(deploy *appsv1.Deployment) {
			deploy.Status.UpdatedReplicas = 0
		}),
		Entry("old and replacement replicas are both ready", func(deploy *appsv1.Deployment) {
			deploy.Status.Replicas = 2
			deploy.Status.ReadyReplicas = 2
			deploy.Status.AvailableReplicas = 2
		}),
		Entry("the replacement replica is not available", func(deploy *appsv1.Deployment) {
			deploy.Status.AvailableReplicas = 0
		}),
		Entry("the controller is scaled to zero", func(deploy *appsv1.Deployment) {
			replicas := int32(0)
			deploy.Spec.Replicas = &replicas
			deploy.Status.Replicas = 0
			deploy.Status.ReadyReplicas = 0
			deploy.Status.UpdatedReplicas = 0
			deploy.Status.AvailableReplicas = 0
		}),
	)

	Describe("isVirtControllerUpToDate", func() {
		It("should return error when deployment is not found", func() {
			fakeClient := setupFirmwareEnvironment(newVMNeedMigrate())
			h := NewFirmwareHandler(fakeClient, nil, firmwareImage, virtControllerNamespace, virtControllerName, false)

			ready, err := h.isVirtControllerUpToDate(ctx)
			Expect(err).To(HaveOccurred())
			Expect(ready).To(BeFalse())
		})

		DescribeTable("should evaluate deployment state and launcher image",
			func(deploy *appsv1.Deployment, expectedReady bool) {
				fakeClient := setupFirmwareEnvironment(newVMNeedMigrate(), deploy)
				h := NewFirmwareHandler(fakeClient, nil, firmwareImage, virtControllerNamespace, virtControllerName, false)

				ready, err := h.isVirtControllerUpToDate(ctx)
				Expect(err).NotTo(HaveOccurred())
				Expect(ready).To(Equal(expectedReady))
			},
			Entry("deployment is not ready", newVirtController(false, firmwareImage), false),
			Entry("deployment is ready but image differs", newVirtController(true, "other-image"), false),
			Entry("deployment is ready and image matches", newVirtController(true, firmwareImage), true),
		)
	})

	Describe("getVirtLauncherImage", func() {
		It("should return empty when virt-controller container is absent", func() {
			deploy := &appsv1.Deployment{
				Spec: appsv1.DeploymentSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{{
								Name: "sidecar",
								Args: []string{"--launcher-image", firmwareImage},
							}},
						},
					},
				},
			}
			Expect(getVirtLauncherImage(deploy)).To(BeEmpty())
		})

		It("should return empty when launcher image argument is absent", func() {
			deploy := &appsv1.Deployment{
				Spec: appsv1.DeploymentSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{{
								Name: "virt-controller",
								Args: []string{"--some-flag", "value"},
							}},
						},
					},
				},
			}
			Expect(getVirtLauncherImage(deploy)).To(BeEmpty())
		})

		It("should return launcher image from --launcher-image=<value>", func() {
			deploy := &appsv1.Deployment{
				Spec: appsv1.DeploymentSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{{
								Name: "virt-controller",
								Args: []string{"--launcher-image=" + firmwareImage},
							}},
						},
					},
				},
			}
			Expect(getVirtLauncherImage(deploy)).To(Equal(firmwareImage))
		})

		It("should return launcher image from command arguments", func() {
			deploy := &appsv1.Deployment{
				Spec: appsv1.DeploymentSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{{
								Name:    "virt-controller",
								Command: []string{"virt-controller", "--launcher-image", firmwareImage},
							}},
						},
					},
				},
			}
			Expect(getVirtLauncherImage(deploy)).To(Equal(firmwareImage))
		})
	})

	It("should return firmware handler name", func() {
		h := NewFirmwareHandler(nil, nil, firmwareImage, virtControllerNamespace, virtControllerName, false)
		Expect(h.Name()).To(Equal(firmwareHandler))
	})
})
