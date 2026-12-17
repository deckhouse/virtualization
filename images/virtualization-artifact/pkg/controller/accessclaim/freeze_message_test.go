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

package accessclaim

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	coordinationv1alpha1 "github.com/deckhouse/virtualization/api/coordination/v1alpha1"
	"github.com/deckhouse/virtualization/api/coordination/v1alpha1/vmaccondition"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

func frozenDiskClaim(result *coordinationv1alpha1.FreezeResult) *coordinationv1alpha1.VirtualMachineAccessClaim {
	return &coordinationv1alpha1.VirtualMachineAccessClaim{
		Spec: coordinationv1alpha1.VirtualMachineAccessClaimSpec{
			VirtualMachine: coordinationv1alpha1.VirtualMachineAccessClaimTarget{Name: "vm-1"},
			VirtualDisks:   []coordinationv1alpha1.VirtualMachineAccessClaimVirtualDisk{{Name: "data-1", UID: "vd-uid"}},
		},
		Status: coordinationv1alpha1.VirtualMachineAccessClaimStatus{Frozen: true, Freeze: result},
	}
}

var _ = Describe("FreezeMessage", func() {
	all := func(reason coordinationv1alpha1.FreezeScopeReason) *coordinationv1alpha1.VirtualMachineAccessClaim {
		return frozenDiskClaim(&coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualMachine, Reason: reason})
	}

	twoDisks := func() *coordinationv1alpha1.VirtualMachineAccessClaim {
		claim := frozenDiskClaim(&coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualDisks})
		claim.Spec.VirtualDisks = append(claim.Spec.VirtualDisks, coordinationv1alpha1.VirtualMachineAccessClaimVirtualDisk{Name: "data-2", UID: "vd2-uid"})

		return claim
	}

	wholeVM := func() *coordinationv1alpha1.VirtualMachineAccessClaim {
		claim := frozenDiskClaim(&coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualMachine})
		claim.Spec.VirtualDisks = nil

		return claim
	}

	notFrozen := func() *coordinationv1alpha1.VirtualMachineAccessClaim {
		claim := frozenDiskClaim(&coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualDisks})
		claim.Status.Frozen = false

		return claim
	}

	DescribeTable("builds the message of a freeze",
		func(claim *coordinationv1alpha1.VirtualMachineAccessClaim, want string) {
			Expect(FreezeMessage(claim)).To(Equal(want))
		},
		Entry("only the filesystems of a disk",
			frozenDiskClaim(&coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualDisks}),
			`Only the filesystems on the virtual disk "data-1" were frozen in the virtual machine "vm-1" while the snapshot was taken.`),
		Entry("only the filesystems of several disks",
			twoDisks(),
			`Only the filesystems on the virtual disks "data-1", "data-2" were frozen in the virtual machine "vm-1" while the snapshot was taken.`),
		Entry("all filesystems, as a filesystem of the disk uses other disks",
			all(coordinationv1alpha1.FreezeScopeReasonFilesystemSpansOtherDisks),
			`All filesystems of the virtual machine "vm-1" were frozen while the snapshot was taken: a filesystem on the virtual disk "data-1" also uses other disks.`),
		Entry("all filesystems, as the disk has no filesystem",
			all(coordinationv1alpha1.FreezeScopeReasonFilesystemNotFound),
			`All filesystems of the virtual machine "vm-1" were frozen while the snapshot was taken: no filesystem is mounted on the virtual disk "data-1".`),
		Entry("all filesystems, as the guest agent does not report the disks",
			all(coordinationv1alpha1.FreezeScopeReasonFilesystemDisksUnknown),
			`All filesystems of the virtual machine "vm-1" were frozen while the snapshot was taken: the guest agent does not report which disks the filesystems use.`),
		Entry("all filesystems, as the filesystems changed during the freeze",
			all(coordinationv1alpha1.FreezeScopeReasonFilesystemsChanged),
			`All filesystems of the virtual machine "vm-1" were frozen while the snapshot was taken: the filesystems of the virtual machine changed during the freeze. The snapshot is consistent, no action is needed.`),
		Entry("all filesystems without a reason, as from KubeVirt without the freeze of disks",
			all(""),
			`All filesystems of the virtual machine "vm-1" were frozen while the snapshot was taken.`),
		Entry("no message when no disks were requested", wholeVM(), ""),
		Entry("no message when the virtual machine is not frozen", notFrozen(), ""),
		Entry("no message without a freeze result", frozenDiskClaim(nil), ""),
		Entry("no message without a claim", nil, ""),
	)
})

var _ = Describe("ReadyReport", func() {
	unfreezeNotConfirmed := []metav1.Condition{{
		Type:    vmaccondition.UnfrozenType.String(),
		Reason:  vmaccondition.UnfreezeNotConfirmed.String(),
		Message: "Not unfrozen.",
	}}

	It("reports the freeze and the unconfirmed unfreeze together", func() {
		claim := frozenDiskClaim(&coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualDisks})
		claim.Status.Conditions = unfreezeNotConfirmed

		reason, message := ReadyReport(claim)

		Expect(reason).To(Equal(v1alpha2.ReasonFilesystemFreezeScope))
		Expect(message).To(Equal(`Only the filesystems on the virtual disk "data-1" were frozen in the virtual machine "vm-1" while the snapshot was taken. Not unfrozen.`))
	})

	It("reports only the unconfirmed unfreeze without a freeze result", func() {
		claim := frozenDiskClaim(nil)
		claim.Status.Conditions = unfreezeNotConfirmed

		reason, message := ReadyReport(claim)

		Expect(reason).To(Equal(v1alpha2.ReasonFilesystemUnfreezeNotConfirmed))
		Expect(message).To(Equal("Not unfrozen."))
	})

	It("reports nothing when there is nothing to report", func() {
		reason, message := ReadyReport(frozenDiskClaim(nil))

		Expect(reason).To(BeEmpty())
		Expect(message).To(BeEmpty())
	})
})

var _ = Describe("Create", func() {
	newScheme := func() *runtime.Scheme {
		scheme := runtime.NewScheme()
		Expect(coordinationv1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(v1alpha2.AddToScheme(scheme)).To(Succeed())

		return scheme
	}

	vm := &v1alpha2.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Name: "vm-1", Namespace: "ns", UID: "vm-uid"}}
	vd := &v1alpha2.VirtualDisk{ObjectMeta: metav1.ObjectMeta{Name: "data-1", Namespace: "ns", UID: "vd-uid"}}

	DescribeTable("asks to freeze the disks only with the required consistency",
		func(required bool, want []coordinationv1alpha1.VirtualMachineAccessClaimVirtualDisk) {
			c := fake.NewClientBuilder().WithScheme(newScheme()).Build()
			snapshot := &v1alpha2.VirtualDiskSnapshot{ObjectMeta: metav1.ObjectMeta{Name: "vds", Namespace: "ns", UID: "vds-uid"}}

			got, err := Create(context.Background(), c, c, snapshot, vm, required, []*v1alpha2.VirtualDisk{vd})

			Expect(err).NotTo(HaveOccurred())
			Expect(got.Spec.VirtualDisks).To(Equal(want))
		},
		Entry("with the required consistency", true, []coordinationv1alpha1.VirtualMachineAccessClaimVirtualDisk{{Name: "data-1", UID: "vd-uid"}}),
		Entry("without the required consistency", false, []coordinationv1alpha1.VirtualMachineAccessClaimVirtualDisk(nil)),
	)
})
