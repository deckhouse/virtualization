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

package service

import (
	"context"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	virtualizationv1alpha2 "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/typed/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/client/kubeclient"
	coordinationv1alpha1 "github.com/deckhouse/virtualization/api/coordination/v1alpha1"
	subv1alpha2 "github.com/deckhouse/virtualization/api/subresources/v1alpha2"
)

type freezeClient struct {
	kubeclient.Client
	vms *freezeVirtualMachines
}

func (c *freezeClient) VirtualMachines(_ string) virtualizationv1alpha2.VirtualMachineInterface {
	return c.vms
}

type freezeVirtualMachines struct {
	virtualizationv1alpha2.VirtualMachineInterface
	result *subv1alpha2.VirtualMachineFreezeResult
	err    error
	name   string
	opts   subv1alpha2.VirtualMachineFreeze
}

func (m *freezeVirtualMachines) Freeze(_ context.Context, name string, opts subv1alpha2.VirtualMachineFreeze) (*subv1alpha2.VirtualMachineFreezeResult, error) {
	m.name, m.opts = name, opts
	return m.result, m.err
}

var _ = Describe("FreezeService", func() {
	var vms *freezeVirtualMachines

	newService := func(vms *freezeVirtualMachines) *FreezeService {
		return NewFreezeService(&freezeClient{vms: vms})
	}

	Describe("Freeze", func() {
		DescribeTable("records the result of the freeze subresource",
			func(result *subv1alpha2.VirtualMachineFreezeResult, want coordinationv1alpha1.FreezeResult) {
				vms = &freezeVirtualMachines{result: result}

				got, err := newService(vms).Freeze(context.Background(), "ns", "vm", "claim-uid", time.Minute, []string{"data"})

				Expect(err).NotTo(HaveOccurred())
				Expect(*got).To(Equal(want))
			},
			Entry("a freeze of the virtual disks",
				&subv1alpha2.VirtualMachineFreezeResult{Scope: subv1alpha2.FreezeScopeVirtualDisks},
				coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualDisks}),
			Entry("a freeze of the virtual machine with its reason",
				&subv1alpha2.VirtualMachineFreezeResult{Scope: subv1alpha2.FreezeScopeVirtualMachine, Reason: "FilesystemNotFound"},
				coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualMachine, Reason: coordinationv1alpha1.FreezeScopeReasonFilesystemNotFound}),
			Entry("an unknown scope as a freeze of the virtual machine",
				&subv1alpha2.VirtualMachineFreezeResult{Scope: "Disks"},
				coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualMachine}),
			Entry("an unknown reason dropped",
				&subv1alpha2.VirtualMachineFreezeResult{Scope: subv1alpha2.FreezeScopeVirtualMachine, Reason: "SomethingNew"},
				coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualMachine}),
			Entry("no result as a freeze of the virtual machine",
				nil,
				coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualMachine}),
		)

		It("passes the claim, the disks and the safety timeout to the freeze subresource", func() {
			vms = &freezeVirtualMachines{}

			_, err := newService(vms).Freeze(context.Background(), "ns", "vm", "claim-uid", time.Minute, []string{"data"})

			Expect(err).NotTo(HaveOccurred())
			Expect(vms.name).To(Equal("vm"))
			Expect(vms.opts).To(Equal(subv1alpha2.VirtualMachineFreeze{
				UnfreezeTimeout: &metav1.Duration{Duration: time.Minute},
				ClaimUID:        "claim-uid",
				VirtualDisks:    []string{"data"},
			}))
		})

		It("fails when the freeze request fails", func() {
			vms = &freezeVirtualMachines{err: errors.New("virt-api is unavailable")}

			got, err := newService(vms).Freeze(context.Background(), "ns", "vm", "claim-uid", time.Minute, nil)

			Expect(got).To(BeNil())
			Expect(err).To(MatchError(ContainSubstring("virt-api is unavailable")))
		})
	})
})
