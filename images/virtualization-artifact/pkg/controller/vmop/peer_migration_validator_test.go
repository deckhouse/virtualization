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

package vmop

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/virtualization-controller/pkg/common/testutil"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
	intvirt "github.com/deckhouse/virtualization/api/internalvirtualization/v1alpha1"
)

var _ = Describe("checkPeerMigratable", func() {
	running := func() *v1alpha2.VirtualMachine {
		return &v1alpha2.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Name: "vm"},
			Status: v1alpha2.VirtualMachineStatus{
				Phase:           v1alpha2.MachineRunning,
				BlockDeviceRefs: []v1alpha2.BlockDeviceStatusRef{{Kind: v1alpha2.DiskDevice, Name: "root", Hotplugged: true}},
			},
		}
	}

	It("accepts a running VM with VirtualDisks, hot-plugged as every disk is", func() {
		Expect(checkPeerMigratable(running())).To(Succeed())
	})

	It("accepts a VM with only the explicit Main network", func() {
		vm := running()
		vm.Spec.Networks = []v1alpha2.NetworksSpec{{Type: v1alpha2.NetworksTypeMain}}
		vm.Status.Networks = []v1alpha2.NetworksStatus{{Type: v1alpha2.NetworksTypeMain}}
		Expect(checkPeerMigratable(vm)).To(Succeed())
	})

	DescribeTable("refuses a VM with an additional network", func(networkType string) {
		vm := running()
		vm.Spec.Networks = []v1alpha2.NetworksSpec{
			{Type: v1alpha2.NetworksTypeMain},
			{Type: networkType, Name: "extra"},
		}
		Expect(checkPeerMigratable(vm)).To(MatchError(ContainSubstring("while it uses additional networks")))
	},
		Entry("project network", v1alpha2.NetworksTypeNetwork),
		Entry("cluster network", v1alpha2.NetworksTypeClusterNetwork),
		Entry("underlay network", v1alpha2.NetworksTypeUnderlayNetwork),
	)

	It("refuses a VM while an additional network is still detaching", func() {
		vm := running()
		vm.Spec.Networks = []v1alpha2.NetworksSpec{{Type: v1alpha2.NetworksTypeMain}}
		vm.Status.Networks = []v1alpha2.NetworksStatus{
			{Type: v1alpha2.NetworksTypeMain},
			{Type: v1alpha2.NetworksTypeClusterNetwork, Name: "extra"},
		}
		Expect(checkPeerMigratable(vm)).To(MatchError(ContainSubstring(`until additional network "extra" is detached`)))
	})

	DescribeTable("accepts a migration whose snapshot session is handled by the controller", func(condition vmcondition.Type) {
		vm := running()
		vm.Status.Conditions = []metav1.Condition{{Type: condition.String(), Status: metav1.ConditionTrue}}
		Expect(checkPeerMigratable(vm)).To(Succeed())
	},
		Entry("snapshotting", vmcondition.TypeSnapshotting),
		Entry("filesystem frozen", vmcondition.TypeFilesystemFrozen),
	)

	DescribeTable("refuses",
		func(change func(vm *v1alpha2.VirtualMachine)) {
			vm := running()
			change(vm)
			Expect(checkPeerMigratable(vm)).NotTo(Succeed())
		},
		Entry("a stopped VM", func(vm *v1alpha2.VirtualMachine) { vm.Status.Phase = v1alpha2.MachineStopped }),
		Entry("a pool replica", func(vm *v1alpha2.VirtualMachine) {
			vm.OwnerReferences = []metav1.OwnerReference{{Kind: v1alpha2.VirtualMachinePoolKind, Name: "pool"}}
		}),
		Entry("a USB device", func(vm *v1alpha2.VirtualMachine) { vm.Spec.USBDevices = []v1alpha2.USBDeviceSpecRef{{Name: "u"}} }),
		Entry("a disk of a VirtualMachineBlockDeviceAttachment", func(vm *v1alpha2.VirtualMachine) {
			vm.Status.BlockDeviceRefs = append(vm.Status.BlockDeviceRefs, v1alpha2.BlockDeviceStatusRef{Kind: v1alpha2.DiskDevice, Name: "d", Hotplugged: true, VirtualMachineBlockDeviceAttachmentName: "d"})
		}),
		Entry("an image", func(vm *v1alpha2.VirtualMachine) {
			vm.Status.BlockDeviceRefs = append(vm.Status.BlockDeviceRefs, v1alpha2.BlockDeviceStatusRef{Kind: v1alpha2.ImageDevice, Name: "iso"})
		}),
	)
})

var _ = Describe("checkPeerMigrationType", func() {
	vmop := func(operationType v1alpha2.VMOPType, peer string) *v1alpha2.VirtualMachineOperation {
		op := &v1alpha2.VirtualMachineOperation{
			Spec: v1alpha2.VirtualMachineOperationSpec{Type: operationType},
		}
		if peer != "" {
			op.Spec.Migrate = &v1alpha2.VirtualMachineOperationMigrateSpec{ProjectPeerName: peer}
		}

		return op
	}

	It("accepts projectPeerName for Migrate", func() {
		Expect(checkPeerMigrationType(vmop(v1alpha2.VMOPTypeMigrate, "cluster-b"))).To(Succeed())
	})

	It("accepts a migration within the cluster", func() {
		Expect(checkPeerMigrationType(vmop(v1alpha2.VMOPTypeEvict, ""))).To(Succeed())
	})

	It("refuses projectPeerName for Evict", func() {
		Expect(checkPeerMigrationType(vmop(v1alpha2.VMOPTypeEvict, "cluster-b"))).NotTo(Succeed())
	})
})

var _ = Describe("VM state checks for migration admission", func() {
	withCondition := func(vm *v1alpha2.VirtualMachine) {
		vm.Status.Conditions = []metav1.Condition{
			{Type: vmcondition.TypeReceivingFromPeer.String(), Status: metav1.ConditionTrue},
		}
	}
	withOwner := func(vm *v1alpha2.VirtualMachine) {
		vm.OwnerReferences = []metav1.OwnerReference{{Kind: intvirt.InternalVirtualizationVirtualMachineReceiverKind}}
	}

	newVM := func(phase v1alpha2.MachinePhase) *v1alpha2.VirtualMachine {
		return &v1alpha2.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Name: "vm", Namespace: "project"},
			Status:     v1alpha2.VirtualMachineStatus{Phase: phase},
		}
	}

	DescribeTable("rechecks an incoming lock before rejecting an ordinary operation", func(setLock func(*v1alpha2.VirtualMachine), locked bool) {
		cachedVM := newVM(v1alpha2.MachineMigrating)
		setLock(cachedVM)

		currentVM := newVM(v1alpha2.MachineRunning)

		if locked {
			setLock(currentVM)
		}

		cache, err := testutil.NewFakeClientWithObjects(cachedVM)
		Expect(err).NotTo(HaveOccurred())
		api, err := testutil.NewFakeClientWithObjects(currentVM)
		Expect(err).NotTo(HaveOccurred())

		validator := &lockedVMValidator{client: cache, apiReader: api}
		op := &v1alpha2.VirtualMachineOperation{
			ObjectMeta: metav1.ObjectMeta{Namespace: cachedVM.Namespace},
			Spec:       v1alpha2.VirtualMachineOperationSpec{VirtualMachine: cachedVM.Name, Type: v1alpha2.VMOPTypeMigrate},
		}

		_, err = validator.ValidateCreate(context.Background(), op)
		if locked {
			Expect(err).To(MatchError(ContainSubstring("the virtual machine is being migrated from a peer cluster")))
		} else {
			Expect(err).NotTo(HaveOccurred())
		}
	},
		Entry("accepts the operation after the condition clears", withCondition, false),
		Entry("rejects the operation while the condition is true", withCondition, true),
		Entry("accepts the operation after the owner reference clears", withOwner, false),
		Entry("rejects the operation while the owner reference exists", withOwner, true),
	)

	DescribeTable("checks the phase and the lock of a peer migration on the current VM", func(phase v1alpha2.MachinePhase, setLock func(*v1alpha2.VirtualMachine), denial string) {
		cachedVM := newVM(v1alpha2.MachineMigrating)
		withCondition(cachedVM)

		currentVM := newVM(phase)
		setLock(currentVM)

		cache, err := testutil.NewFakeClientWithObjects(cachedVM)
		Expect(err).NotTo(HaveOccurred())
		api, err := testutil.NewFakeClientWithObjects(currentVM)
		Expect(err).NotTo(HaveOccurred())

		validator := &peerMigrationValidator{client: cache, apiReader: api}

		err = validator.validateVM(context.Background(), client.ObjectKeyFromObject(currentVM))
		if denial == "" {
			Expect(err).NotTo(HaveOccurred())
		} else {
			Expect(err).To(MatchError(ContainSubstring(denial)))
		}
	},
		Entry("accepts a running and unlocked VM while the cache shows it migrating", v1alpha2.MachineRunning, func(*v1alpha2.VirtualMachine) {}, ""),
		Entry("rejects a VM that is still starting", v1alpha2.MachineStarting, func(*v1alpha2.VirtualMachine) {}, "only a running virtual machine"),
		Entry("rejects a running VM with an incoming migration condition", v1alpha2.MachineRunning, withCondition, "being migrated from a peer cluster"),
		Entry("rejects a running VM with a receive request owner", v1alpha2.MachineRunning, withOwner, "being migrated from a peer cluster"),
	)
})
