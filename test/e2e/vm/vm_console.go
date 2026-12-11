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

package vm

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	vdbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vd"
	vmbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vm"
	vmopbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vmop"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/test/e2e/eventually"
	"github.com/deckhouse/virtualization/test/e2e/internal/framework"
	"github.com/deckhouse/virtualization/test/e2e/internal/label"
	"github.com/deckhouse/virtualization/test/e2e/internal/object"
	vmobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vm"
	"github.com/deckhouse/virtualization/test/e2e/internal/precheck"
	"github.com/deckhouse/virtualization/test/e2e/internal/util"
)

// The getty of the custom image on ttyS0 prints this prompt once the guest has booted.
const consoleLoginPrompt = "login:"

// The consoles of a running VM are the way in when its network is down, so they must open
// wherever the VM runs. Both go from the API through virt-handler to the sockets inside the
// virt-launcher pod, and a migration moves the VM to a new pod on another node, so they are
// opened again after it.
var _ = Describe("VirtualMachineConsole", Label(label.SIGCompute, precheck.NoPrecheck), func() {
	var (
		f   *framework.Framework
		ctx context.Context
	)

	BeforeEach(func() {
		ctx = context.Background()
		f = framework.NewFramework("vm-console")
		DeferCleanup(f.After)
		f.Before()
	})

	expectConsolesOpen := func(vm *v1alpha2.VirtualMachine) {
		GinkgoHelper()

		By("Opening the VNC display")

		img, err := f.VNCFramebuffer(ctx, vm.Name)
		Expect(err).NotTo(HaveOccurred(), "the VNC display of VirtualMachine %s/%s should open", vm.Namespace, vm.Name)
		Expect(img.Bounds().Empty()).To(BeFalse(), "the VNC display of VirtualMachine %s/%s should return a frame", vm.Namespace, vm.Name)

		By("Opening the serial console")
		eventually.UntilAssertion(func(g Gomega) {
			out, err := f.SerialConsoleOutput(ctx, vm.Name)
			g.Expect(err).NotTo(HaveOccurred(), "the serial console of VirtualMachine %s/%s should open", vm.Namespace, vm.Name)
			g.Expect(string(out)).To(ContainSubstring(consoleLoginPrompt), "the serial console of VirtualMachine %s/%s should show the login prompt", vm.Namespace, vm.Name)
		}, framework.LongTimeout)
	}

	It("opens the VNC display and the serial console before and after a live migration", func() {
		ns := f.Namespace().Name

		vdRoot := object.NewVDFromCVI("vd-root", ns, object.PrecreatedCVICustomBIOS,
			vdbuilder.WithSize(ptr.To(resource.MustParse(vdCustomImageSize))),
		)
		vm := object.NewMinimalVM("", ns,
			vmbuilder.WithName("vm"),
			vmbuilder.WithBlockDeviceRefs(v1alpha2.BlockDeviceSpecRef{
				Kind: v1alpha2.VirtualDiskKind,
				Name: vdRoot.Name,
			}),
		)

		vmObs := vmobs.StartObserver(ctx, f, vm)
		vmObs.Never(vmobs.BeFailed())

		By("Creating the virtual machine")
		Expect(f.CreateWithDeferredDeletion(ctx, vdRoot, vm)).To(Succeed())
		Expect(vmObs.WaitFor(vmobs.BeRunning(), framework.LongTimeout)).To(Succeed())

		expectConsolesOpen(vm)

		sourceNode, err := util.GetVMNode(ctx, f, vm)
		Expect(err).NotTo(HaveOccurred())

		By("Migrating the virtual machine")

		vmop := util.MigrateVirtualMachine(f, vm, vmopbuilder.WithName("vm-console-migration"))
		util.UntilVMOPMigrationSucceeded(ctx, vmop, framework.MaxTimeout)
		eventually.UntilAssertion(func(g Gomega) {
			cur := &v1alpha2.VirtualMachine{}
			g.Expect(f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vm), cur)).To(Succeed())
			g.Expect(cur.Status.Node).NotTo(BeEmpty())
			g.Expect(cur.Status.Node).NotTo(Equal(sourceNode), "VirtualMachine %s/%s is still on its source node after the migration", vm.Namespace, vm.Name)
		}, framework.MiddleTimeout)

		expectConsolesOpen(vm)
	})
})
