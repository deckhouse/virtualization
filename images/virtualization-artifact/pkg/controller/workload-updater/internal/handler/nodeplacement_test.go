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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	vmbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vm"
	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/common/object"
	"github.com/deckhouse/virtualization-controller/pkg/common/testutil"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

func newVirtControllerMock(ready bool, err error) *virtControllerReadinessMock {
	return &virtControllerReadinessMock{
		IsUpToDateFunc: func(_ context.Context) (bool, error) {
			return ready, err
		},
	}
}

type virtHandlerReadinessMock struct {
	IsUpToDateFunc func(context.Context) (bool, error)
}

func (m *virtHandlerReadinessMock) IsUpToDate(ctx context.Context) (bool, error) {
	return m.IsUpToDateFunc(ctx)
}

func newVirtHandlerMock(ready bool, err error) *virtHandlerReadinessMock {
	return &virtHandlerReadinessMock{
		IsUpToDateFunc: func(_ context.Context) (bool, error) {
			return ready, err
		},
	}
}

var _ = Describe("TestNodePlacementHandler", func() {
	const (
		name      = "vm-nodeplacement"
		namespace = "default"
	)

	var (
		serviceCompleteErr = errors.New("service is complete")
		ctx                = testutil.ContextBackgroundWithNoOpLogger()
		fakeClient         client.Client
	)

	readyVirtController := newVirtControllerMock(true, nil)
	readyVirtHandler := newVirtHandlerMock(true, nil)

	AfterEach(func() {
		fakeClient = nil
	})

	newVMAndKVVMI := func(needMigrate bool) (*v1alpha2.VirtualMachine, *virtv1.VirtualMachineInstance) {
		vm := vmbuilder.NewEmpty(name, namespace)
		kvvmi := newEmptyKVVMI(name, namespace)

		status := corev1.ConditionFalse
		if needMigrate {
			status = corev1.ConditionTrue
		}

		if needMigrate {
			kvvmi.Status.Conditions = append(kvvmi.Status.Conditions, virtv1.VirtualMachineInstanceCondition{
				Type:   conditions.VirtualMachineInstanceNodePlacementNotMatched,
				Status: status,
			})
			kvvmi.Status.Conditions = append(kvvmi.Status.Conditions, virtv1.VirtualMachineInstanceCondition{
				Type:   virtv1.VirtualMachineInstanceIsMigratable,
				Status: corev1.ConditionTrue,
			})
		}

		return vm, kvvmi
	}

	DescribeTable("NodePlacementHandler should return serviceCompleteErr if migration executed",
		func(needMigrate bool) {
			vm, kvvmi := newVMAndKVVMI(needMigrate)
			fakeClient = setupEnvironment(vm, kvvmi)

			mockMigration := &OneShotMigrationMock{
				OnceMigrateFunc: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
					return true, serviceCompleteErr
				},
			}

			h := NewNodePlacementHandler(fakeClient, mockMigration, readyVirtController, readyVirtHandler)
			_, err := h.Handle(ctx, vm)

			if needMigrate {
				Expect(err).To(HaveOccurred())
				Expect(err).To(MatchError(serviceCompleteErr))
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
		},
		Entry("Migration should be executed", true),
		Entry("Migration not should be executed", false),
	)

	It("should return nil when vm is nil", func() {
		h := NewNodePlacementHandler(nil, &OneShotMigrationMock{
			OnceMigrateFunc: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
				return false, nil
			},
		}, readyVirtController, readyVirtHandler)

		_, err := h.Handle(ctx, nil)
		Expect(err).NotTo(HaveOccurred())
	})

	It("should return nil when vm has deletion timestamp", func() {
		vm := vmbuilder.NewEmpty(name, namespace)
		now := metav1.Now()
		vm.DeletionTimestamp = &now

		h := NewNodePlacementHandler(nil, &OneShotMigrationMock{
			OnceMigrateFunc: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
				return false, nil
			},
		}, readyVirtController, readyVirtHandler)

		_, err := h.Handle(ctx, vm)
		Expect(err).NotTo(HaveOccurred())
	})

	It("should return error when kvvmi get fails", func() {
		vm := vmbuilder.NewEmpty(name, namespace)
		getErr := errors.New("get kvvmi failed")
		interceptClient, err := testutil.NewFakeClientWithInterceptorWithObjects(interceptor.Funcs{
			Get: func(ctx context.Context, client client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*virtv1.VirtualMachineInstance); ok {
					return getErr
				}

				return client.Get(ctx, key, obj, opts...)
			},
		}, vm)
		Expect(err).NotTo(HaveOccurred())

		h := NewNodePlacementHandler(interceptClient, &OneShotMigrationMock{
			OnceMigrateFunc: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
				return false, nil
			},
		}, readyVirtController, readyVirtHandler)

		_, err = h.Handle(ctx, vm)
		Expect(err).To(MatchError(getErr))
	})

	It("should ignore not found error when kvvmi get returns not found", func() {
		vm := vmbuilder.NewEmpty(name, namespace)
		notFoundErr := k8serrors.NewNotFound(schema.GroupResource{Group: virtv1.GroupVersion.Group, Resource: "virtualmachineinstances"}, name)
		interceptClient, err := testutil.NewFakeClientWithInterceptorWithObjects(interceptor.Funcs{
			Get: func(ctx context.Context, client client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*virtv1.VirtualMachineInstance); ok {
					return notFoundErr
				}

				return client.Get(ctx, key, obj, opts...)
			},
		}, vm)
		Expect(err).NotTo(HaveOccurred())

		h := NewNodePlacementHandler(interceptClient, &OneShotMigrationMock{
			OnceMigrateFunc: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
				return false, nil
			},
		}, readyVirtController, readyVirtHandler)

		_, err = h.Handle(ctx, vm)
		Expect(err).NotTo(HaveOccurred())
	})

	DescribeTable("should skip migration while volume migration is active",
		func(kvvmiMutate func(*virtv1.VirtualMachineInstance)) {
			vm, kvvmi := newVMAndKVVMI(true)
			kvvmiMutate(kvvmi)
			fakeClient = setupEnvironment(vm, kvvmi)

			mockMigration := &OneShotMigrationMock{
				OnceMigrateFunc: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
					Fail("migration should not be executed")
					return false, nil
				},
			}

			h := NewNodePlacementHandler(fakeClient, mockMigration, readyVirtController, readyVirtHandler)
			_, err := h.Handle(ctx, vm)

			Expect(err).NotTo(HaveOccurred())
			Expect(mockMigration.OnceMigrateCalls()).To(BeEmpty())

			// While a migration is in progress the handler must not record the
			// placement sum, so it can still fire once the migration settles.
			updatedKVVMI := &virtv1.VirtualMachineInstance{}
			Expect(fakeClient.Get(ctx, object.NamespacedName(kvvmi), updatedKVVMI)).To(Succeed())
			Expect(updatedKVVMI.GetAnnotations()).NotTo(HaveKey(annotations.AnnVMOPWorkloadUpdateNodePlacementSum))
		},
		Entry("VolumesChange condition is true", func(kvvmi *virtv1.VirtualMachineInstance) {
			kvvmi.Status.Conditions = append(kvvmi.Status.Conditions, virtv1.VirtualMachineInstanceCondition{
				Type:   virtv1.VirtualMachineInstanceVolumesChange,
				Status: corev1.ConditionTrue,
			})
		}),
		Entry("migrated volumes are present", func(kvvmi *virtv1.VirtualMachineInstance) {
			kvvmi.Status.MigratedVolumes = []virtv1.StorageMigratedVolumeInfo{
				{VolumeName: "root"},
			}
		}),
		Entry("migration state is active", func(kvvmi *virtv1.VirtualMachineInstance) {
			start := metav1.Now()
			kvvmi.Status.MigrationState = &virtv1.VirtualMachineInstanceMigrationState{
				StartTimestamp: &start,
			}
		}),
	)

	It("should requeue and skip migration right after a completed migration", func() {
		vm, kvvmi := newVMAndKVVMI(true)
		start := metav1.Now()
		end := metav1.Now()
		kvvmi.Status.MigrationState = &virtv1.VirtualMachineInstanceMigrationState{
			StartTimestamp: &start,
			EndTimestamp:   &end,
		}
		fakeClient = setupEnvironment(vm, kvvmi)

		mockMigration := &OneShotMigrationMock{
			OnceMigrateFunc: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
				Fail("migration should not be executed while migration state is settling")
				return false, nil
			},
		}

		h := NewNodePlacementHandler(fakeClient, mockMigration, readyVirtController, readyVirtHandler)
		result, err := h.Handle(ctx, vm)

		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeNumerically(">", 0))
		Expect(mockMigration.OnceMigrateCalls()).To(BeEmpty())

		updatedKVVMI := &virtv1.VirtualMachineInstance{}
		Expect(fakeClient.Get(ctx, object.NamespacedName(kvvmi), updatedKVVMI)).To(Succeed())
		Expect(updatedKVVMI.GetAnnotations()).NotTo(HaveKey(annotations.AnnVMOPWorkloadUpdateNodePlacementSum))
	})

	DescribeTable("should skip migration and not record placement sum when VMI is not live-migratable",
		func(migratableStatus corev1.ConditionStatus) {
			vm := vmbuilder.NewEmpty(name, namespace)
			kvvmi := newEmptyKVVMI(name, namespace)
			kvvmi.Status.Conditions = append(kvvmi.Status.Conditions,
				virtv1.VirtualMachineInstanceCondition{
					Type:   conditions.VirtualMachineInstanceNodePlacementNotMatched,
					Status: corev1.ConditionTrue,
				},
				virtv1.VirtualMachineInstanceCondition{
					Type:   virtv1.VirtualMachineInstanceIsMigratable,
					Status: migratableStatus,
				},
			)
			fakeClient = setupEnvironment(vm, kvvmi)

			mockMigration := &OneShotMigrationMock{
				OnceMigrateFunc: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
					Fail("migration should not be executed for a non-migratable VMI")
					return false, nil
				},
			}

			h := NewNodePlacementHandler(fakeClient, mockMigration, readyVirtController, readyVirtHandler)
			_, err := h.Handle(ctx, vm)

			Expect(err).NotTo(HaveOccurred())
			Expect(mockMigration.OnceMigrateCalls()).To(BeEmpty())

			// The placement sum must not be recorded so that the migration can
			// still fire once the VMI becomes migratable again.
			updatedKVVMI := &virtv1.VirtualMachineInstance{}
			Expect(fakeClient.Get(ctx, object.NamespacedName(kvvmi), updatedKVVMI)).To(Succeed())
			Expect(updatedKVVMI.GetAnnotations()).NotTo(HaveKey(annotations.AnnVMOPWorkloadUpdateNodePlacementSum))
		},
		Entry("LiveMigratable is False", corev1.ConditionFalse),
		Entry("LiveMigratable is Unknown", corev1.ConditionUnknown),
	)

	It("should wait and not migrate while virt-controller is not up to date", func() {
		vm, kvvmi := newVMAndKVVMI(true)
		fakeClient = setupEnvironment(vm, kvvmi)

		migrationCalled := false
		h := NewNodePlacementHandler(fakeClient, &OneShotMigrationMock{
			OnceMigrateFunc: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
				migrationCalled = true
				return false, nil
			},
		}, newVirtControllerMock(false, nil), readyVirtHandler)

		result, err := h.Handle(ctx, vm)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(Equal(60 * time.Second))
		Expect(migrationCalled).To(BeFalse())
	})

	It("should not check virt-controller while the placement is matched", func() {
		vm, kvvmi := newVMAndKVVMI(false)
		fakeClient = setupEnvironment(vm, kvvmi)

		h := NewNodePlacementHandler(fakeClient, &OneShotMigrationMock{}, newVirtControllerMock(false, errors.New("must not be called")), readyVirtHandler)

		result, err := h.Handle(ctx, vm)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.IsZero()).To(BeTrue())
	})

	It("should return the error of the virt-controller check", func() {
		vm, kvvmi := newVMAndKVVMI(true)
		fakeClient = setupEnvironment(vm, kvvmi)

		checkErr := errors.New("get deployment failed")
		h := NewNodePlacementHandler(fakeClient, &OneShotMigrationMock{}, newVirtControllerMock(false, checkErr), readyVirtHandler)

		_, err := h.Handle(ctx, vm)
		Expect(err).To(MatchError(checkErr))
	})

	It("should wait and not migrate while virt-handler is not up to date", func() {
		vm, kvvmi := newVMAndKVVMI(true)
		fakeClient = setupEnvironment(vm, kvvmi)

		migrationCalled := false
		h := NewNodePlacementHandler(fakeClient, &OneShotMigrationMock{
			OnceMigrateFunc: func(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error) {
				migrationCalled = true
				return false, nil
			},
		}, readyVirtController, newVirtHandlerMock(false, nil))

		result, err := h.Handle(ctx, vm)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(Equal(60 * time.Second))
		Expect(migrationCalled).To(BeFalse())
	})

	It("should return the error of the virt-handler check", func() {
		vm, kvvmi := newVMAndKVVMI(true)
		fakeClient = setupEnvironment(vm, kvvmi)

		checkErr := errors.New("get daemonset failed")
		h := NewNodePlacementHandler(fakeClient, &OneShotMigrationMock{}, readyVirtController, newVirtHandlerMock(false, checkErr))

		_, err := h.Handle(ctx, vm)
		Expect(err).To(MatchError(checkErr))
	})

	It("should return node placement handler name", func() {
		h := NewNodePlacementHandler(nil, nil, nil, nil)
		Expect(h.Name()).To(Equal(nodePlacementHandler))
	})

	It("should return error for nil kvvmi in genNodePlacementSum", func() {
		sum, err := genNodePlacementSum(nil)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("kvvmi is nil"))
		Expect(sum).To(BeEmpty())
	})
})
