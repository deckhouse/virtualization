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
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vm"
	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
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
		virtHandlerName         = "virt-handler"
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

	newVirtHandler := func(mutate func(*appsv1.DaemonSet)) *appsv1.DaemonSet {
		ds := &appsv1.DaemonSet{
			TypeMeta: metav1.TypeMeta{
				APIVersion: "apps/v1",
				Kind:       "DaemonSet",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:       virtHandlerName,
				Namespace:  virtControllerNamespace,
				Generation: 1,
			},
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

	setupFirmwareEnvironment := func(vm *v1alpha2.VirtualMachine, objs ...client.Object) client.Client {
		allObjects := []client.Object{vm}
		hasVirtHandler := false

		for _, obj := range objs {
			if _, ok := obj.(*appsv1.DaemonSet); ok {
				hasVirtHandler = true
			}
		}

		if !hasVirtHandler {
			allObjects = append(allObjects, newVirtHandler(nil))
		}

		allObjects = append(allObjects, objs...)
		fakeClient, err := testutil.NewFakeClientWithObjects(allObjects...)
		Expect(err).NotTo(HaveOccurred())

		return fakeClient
	}

	newVirtControllerWithImage := func(launcherImage string) *appsv1.Deployment {
		deploy := &appsv1.Deployment{
			TypeMeta: metav1.TypeMeta{
				APIVersion: "apps/v1",
				Kind:       "Deployment",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:       virtControllerName,
				Namespace:  virtControllerNamespace,
				Generation: 1,
			},
			Spec: appsv1.DeploymentSpec{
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

		deploy.Status.ObservedGeneration = 1
		deploy.Status.Replicas = 1
		deploy.Status.UpdatedReplicas = 1
		deploy.Status.ReadyReplicas = 1

		return deploy
	}

	newVirtController := func() *appsv1.Deployment {
		return newVirtControllerWithImage(firmwareImage)
	}

	newRollingVirtController := func(mutate func(*appsv1.Deployment)) *appsv1.Deployment {
		deploy := newVirtController()
		mutate(deploy)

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
		Entry("Migration should be executed", newVMNeedMigrate(), newVirtController(), true),
		Entry("Migration not should be executed", newVMUpToDate(), newVirtController(), false),
		Entry("Migration not should be executed because virt-controller not ready", newVMNeedMigrate(), newRollingVirtController(func(d *appsv1.Deployment) { d.Status.ReadyReplicas = 0 }), false),
		Entry("Migration not should be executed because virt-controller ready but has wrong image", newVMNeedMigrate(), newVirtControllerWithImage("wrong-image"), false),
		Entry("Migration not should be executed because the deployment rollout is not observed yet", newVMNeedMigrate(), newRollingVirtController(func(d *appsv1.Deployment) { d.Generation = 2 }), false),
		Entry("Migration not should be executed because not all replicas are updated", newVMNeedMigrate(), newRollingVirtController(func(d *appsv1.Deployment) {
			d.Status.Replicas = 2
			d.Status.ReadyReplicas = 2
		}), false),
		Entry("Migration should be executed for an updated HA virt-controller", newVMNeedMigrate(), newRollingVirtController(func(d *appsv1.Deployment) {
			d.Status.Replicas = 3
			d.Status.UpdatedReplicas = 3
			d.Status.ReadyReplicas = 3
		}), true),
		Entry("Migration not should be executed while an HA virt-controller is rolling out", newVMNeedMigrate(), newRollingVirtController(func(d *appsv1.Deployment) {
			d.Status.Replicas = 3
			d.Status.UpdatedReplicas = 2
			d.Status.ReadyReplicas = 3
		}), false),
		Entry("Migration not should be executed while an HA virt-controller replica is not ready", newVMNeedMigrate(), newRollingVirtController(func(d *appsv1.Deployment) {
			d.Status.Replicas = 3
			d.Status.UpdatedReplicas = 3
			d.Status.ReadyReplicas = 2
		}), false),
	)

	It("should call migration when update is needed and virt-controller is ready", func() {
		vm := newVMNeedMigrate()
		deploy := newVirtController()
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

	DescribeTable("should wait for the virt-handler DaemonSet rollout",
		func(ds *appsv1.DaemonSet, expectMigration bool) {
			vm := newVMNeedMigrate()
			fakeClient = setupFirmwareEnvironment(vm, newVirtController(), ds)

			migrationCalled := false
			h := NewFirmwareHandler(fakeClient, &firmwareMigrationStub{
				onceMigrate: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
					migrationCalled = true
					return false, nil
				},
			}, firmwareImage, virtControllerNamespace, virtControllerName, false)

			res, err := h.Handle(ctx, vm)
			Expect(err).NotTo(HaveOccurred())
			Expect(migrationCalled).To(Equal(expectMigration))

			if expectMigration {
				Expect(res.RequeueAfter).To(BeZero())
			} else {
				Expect(res.RequeueAfter).To(Equal(readinessRequeueInterval))
			}
		},
		Entry("virt-handler is rolled out", newVirtHandler(nil), true),
		Entry("virt-handler is rolling out", newVirtHandler(func(ds *appsv1.DaemonSet) {
			ds.Status.UpdatedNumberScheduled = 3
		}), false),
		Entry("a virt-handler pod is not ready", newVirtHandler(func(ds *appsv1.DaemonSet) {
			ds.Status.NumberReady = 3
		}), false),
	)

	Context("migration target", func() {
		newKVVMI := func(status corev1.ConditionStatus, handledImage string) *virtv1.VirtualMachineInstance {
			kvvmi := &virtv1.VirtualMachineInstance{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
			}
			if status != "" {
				kvvmi.Status.Conditions = []virtv1.VirtualMachineInstanceCondition{
					{Type: virtv1.VirtualMachineInstanceMigrationTargetAvailable, Status: status},
				}
			}

			if handledImage != "" {
				kvvmi.Annotations = map[string]string{annotations.AnnVMOPWorkloadUpdateImage: handledImage}
			}

			return kvvmi
		}

		DescribeTable("should decide whether to migrate by the MigrationTargetAvailable condition",
			func(kvvmi *virtv1.VirtualMachineInstance, expectMigration bool) {
				fakeClient = setupFirmwareEnvironment(newVMNeedMigrate(), newVirtController(), kvvmi)

				migrationCalled := false
				h := NewFirmwareHandler(fakeClient, &firmwareMigrationStub{
					onceMigrate: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
						migrationCalled = true
						return false, nil
					},
				}, firmwareImage, virtControllerNamespace, virtControllerName, false)

				res, err := h.Handle(ctx, newVMNeedMigrate())
				Expect(err).NotTo(HaveOccurred())
				Expect(migrationCalled).To(Equal(expectMigration))

				if expectMigration {
					Expect(res.RequeueAfter).To(BeZero())
				} else {
					Expect(res.RequeueAfter).To(Equal(migrationTargetRequeueInterval))
				}
			},
			Entry("target is available", newKVVMI(corev1.ConditionTrue, ""), true),
			Entry("condition is absent", newKVVMI("", ""), true),
			Entry("target is not available", newKVVMI(corev1.ConditionFalse, ""), false),
			Entry("target is not available but the image is already handled", newKVVMI(corev1.ConditionFalse, firmwareImage), true),
		)
	})

	It("should skip migration when firmware update is disabled", func() {
		vm := newVMNeedMigrate()
		deploy := newVirtController()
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

	It("should return error when virt-handler daemonset get fails", func() {
		vm := newVMNeedMigrate()
		deploy := newVirtController()
		fakeClient, err := testutil.NewFakeClientWithObjects(vm, deploy)
		Expect(err).NotTo(HaveOccurred())

		h := NewFirmwareHandler(fakeClient, &firmwareMigrationStub{
			onceMigrate: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
				return false, nil
			},
		}, firmwareImage, virtControllerNamespace, virtControllerName, false)

		_, err = h.Handle(ctx, vm)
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

	It("should return firmware handler name", func() {
		h := NewFirmwareHandler(nil, nil, firmwareImage, virtControllerNamespace, virtControllerName, false)
		Expect(h.Name()).To(Equal(firmwareHandler))
	})
})
