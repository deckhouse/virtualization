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

package step

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/virtualization-controller/pkg/common/testutil"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

var _ = Describe("VMNameMatchStep", func() {
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	It("should proceed when the operation name matches the snapshot manifest", func() {
		vmop := createRestoreVMOP("default", "test-vmop", "test-vm", "test-snapshot")
		snapshot := createVMSnapshot("default", "test-snapshot", "test-secret", true)
		secret := createRestorerSecret("default", "test-secret", createVirtualMachine("default", "test-vm", v1alpha2.MachineRunning))

		fakeClient, err := testutil.NewFakeClientWithObjects(vmop, snapshot, secret)
		Expect(err).NotTo(HaveOccurred())

		result, err := NewVMNameMatchStep(fakeClient).Take(ctx, vmop)

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(BeNil())
	})

	It("should fail when the operation name differs from the snapshot manifest", func() {
		vmop := createRestoreVMOP("default", "test-vmop", "other-vm", "test-snapshot")
		snapshot := createVMSnapshot("default", "test-snapshot", "test-secret", true)
		secret := createRestorerSecret("default", "test-secret", createVirtualMachine("default", "test-vm", v1alpha2.MachineRunning))

		fakeClient, err := testutil.NewFakeClientWithObjects(vmop, snapshot, secret)
		Expect(err).NotTo(HaveOccurred())

		result, err := NewVMNameMatchStep(fakeClient).Take(ctx, vmop)

		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring(`"other-vm"`))
		Expect(err.Error()).To(ContainSubstring(`"test-vm"`))
		Expect(err.Error()).To(ContainSubstring("VirtualMachineSnapshotOperation"))
		Expect(result).NotTo(BeNil())
	})

	It("should fail when the snapshot manifest has no virtual machine name", func() {
		vmop := createRestoreVMOP("default", "test-vmop", "test-vm", "test-snapshot")
		snapshot := createVMSnapshot("default", "test-snapshot", "test-secret", true)
		secret := createRestorerSecret("default", "test-secret", createVirtualMachine("default", "", v1alpha2.MachineRunning))

		fakeClient, err := testutil.NewFakeClientWithObjects(vmop, snapshot, secret)
		Expect(err).NotTo(HaveOccurred())

		result, err := NewVMNameMatchStep(fakeClient).Take(ctx, vmop)

		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("cannot determine the virtual machine"))
		Expect(result).NotTo(BeNil())
	})

	It("should fail when the snapshot manifest cannot be read", func() {
		vmop := createRestoreVMOP("default", "test-vmop", "test-vm", "test-snapshot")
		snapshot := createVMSnapshot("default", "test-snapshot", "test-secret", true)

		fakeClient, err := testutil.NewFakeClientWithObjects(vmop, snapshot)
		Expect(err).NotTo(HaveOccurred())

		result, err := NewVMNameMatchStep(fakeClient).Take(ctx, vmop)

		Expect(err).To(HaveOccurred())
		Expect(result).NotTo(BeNil())
	})

	It("should skip the check once maintenance mode is enabled", func() {
		vmop := createRestoreVMOP("default", "test-vmop", "other-vm", "test-snapshot")
		setMaintenanceCondition(vmop, metav1.ConditionTrue)

		fakeClient, err := testutil.NewFakeClientWithObjects(vmop)
		Expect(err).NotTo(HaveOccurred())

		result, err := NewVMNameMatchStep(fakeClient).Take(ctx, vmop)

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(BeNil())
	})

	It("should skip the check once the restore resources are populated", func() {
		vmop := createRestoreVMOP("default", "test-vmop", "other-vm", "test-snapshot")
		vmop.Status.Resources = []v1alpha2.SnapshotResourceStatus{}

		fakeClient, err := testutil.NewFakeClientWithObjects(vmop)
		Expect(err).NotTo(HaveOccurred())

		result, err := NewVMNameMatchStep(fakeClient).Take(ctx, vmop)

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(BeNil())
	})

	It("should still check the name when maintenance mode is disabled and the restore has not started", func() {
		vmop := createRestoreVMOP("default", "test-vmop", "other-vm", "test-snapshot")
		setMaintenanceCondition(vmop, metav1.ConditionFalse)

		snapshot := createVMSnapshot("default", "test-snapshot", "test-secret", true)
		secret := createRestorerSecret("default", "test-secret", createVirtualMachine("default", "test-vm", v1alpha2.MachineRunning))

		fakeClient, err := testutil.NewFakeClientWithObjects(vmop, snapshot, secret)
		Expect(err).NotTo(HaveOccurred())

		result, err := NewVMNameMatchStep(fakeClient).Take(ctx, vmop)

		Expect(err).To(HaveOccurred())
		Expect(result).NotTo(BeNil())
	})
})
