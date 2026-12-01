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
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	vdbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vd"
	vmbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vm"
	vmopbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vmop"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmopcondition"
	"github.com/deckhouse/virtualization/test/e2e/eventually"
	"github.com/deckhouse/virtualization/test/e2e/internal/framework"
	"github.com/deckhouse/virtualization/test/e2e/internal/label"
	"github.com/deckhouse/virtualization/test/e2e/internal/object"
	vmobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vm"
	vmopobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vmop"
	"github.com/deckhouse/virtualization/test/e2e/internal/precheck"
	"github.com/deckhouse/virtualization/test/e2e/internal/util"
)

// A power operation must always end. These specs cover the two ways in which an
// operation used to stay InProgress forever and leave the VirtualMachine unusable.
var _ = Describe("PowerOperationOutcome", Label(label.SIGCompute, precheck.NoPrecheck), func() {
	var (
		ctx   context.Context
		f     *framework.Framework
		vm    *v1alpha2.VirtualMachine
		vmObs vmobs.Observer
	)

	BeforeEach(func() {
		ctx = context.Background()
		f = framework.NewFramework("power-operation-outcome")
		DeferCleanup(f.After)
		f.Before()

		vd := object.NewVDFromCVI("vd-root", f.Namespace().Name, object.PrecreatedCVICustomBIOS,
			vdbuilder.WithSize(ptr.To(resource.MustParse(vdCustomImageSize))),
		)
		vm = vmbuilder.New(
			vmbuilder.WithName("vm"),
			vmbuilder.WithNamespace(f.Namespace().Name),
			vmbuilder.WithCPU(1, ptr.To(object.CustomImageVMCoreFraction)),
			vmbuilder.WithMemory(resource.MustParse(object.CustomImageVMMemory)),
			vmbuilder.WithVirtualMachineClass(object.DefaultVMClass),
			vmbuilder.WithLiveMigrationPolicy(v1alpha2.AlwaysSafeMigrationPolicy),
			vmbuilder.WithBlockDeviceRefs(v1alpha2.BlockDeviceSpecRef{Kind: v1alpha2.DiskDevice, Name: vd.Name}),
			vmbuilder.WithRunPolicy(v1alpha2.ManualPolicy),
		)

		vmObs = vmobs.StartObserver(ctx, f, vm)
		Expect(f.CreateWithDeferredDeletion(ctx, vd, vm)).To(Succeed())
		Expect(vmObs.WaitFor(vmobs.BeStopped(), framework.LongTimeout)).To(Succeed())
	})

	// The pod of a starting VirtualMachine dies before the guest boots: the node is
	// out of memory, the pod is evicted or deleted. Nothing starts the machine again,
	// so the operation must fail and let the user start it once more.
	It("fails Start when the machine stops before it runs, then starts it again", func() {
		failed := false

		for attempt := 1; attempt <= 3 && !failed; attempt++ {
			start := newPowerVMOP(vm, v1alpha2.VMOPTypeStart, fmt.Sprintf("start-%d", attempt))
			f.ExpectFailure(start)
			startObs := vmopobs.StartObserver(ctx, start)
			Expect(f.CreateWithDeferredDeletion(ctx, start)).To(Succeed())

			deleteVMPodWhenCreated(ctx, f, vm)

			Expect(startObs.WaitFor(beVMOPFinished(), framework.MiddleTimeout)).To(Succeed())
			Expect(f.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(start), start)).To(Succeed())

			if start.Status.Phase == v1alpha2.VMOPPhaseFailed {
				completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, start.Status.Conditions)
				Expect(completed.Reason).To(Equal(vmopcondition.ReasonOperationFailed.String()))

				failed = true

				continue
			}

			// The guest outran the pod deletion and the start succeeded: stop and try again.
			stop := newPowerVMOP(vm, v1alpha2.VMOPTypeStop, fmt.Sprintf("stop-%d", attempt))
			stopObs := vmopobs.StartObserver(ctx, stop)
			Expect(f.CreateWithDeferredDeletion(ctx, stop)).To(Succeed())
			Expect(stopObs.WaitFor(vmopobs.BeCompleted(), framework.LongTimeout)).To(Succeed())
			Expect(vmObs.WaitFor(vmobs.BeStopped(), framework.LongTimeout)).To(Succeed())
		}

		Expect(failed).To(BeTrue(), "the pod deletion never came before the guest ran")
		Expect(vmObs.WaitFor(vmobs.BeStopped(), framework.MiddleTimeout)).To(Succeed())

		util.StartVirtualMachine(ctx, f, vm)
		Expect(vmObs.WaitFor(vmobs.BeRunning(), framework.LongTimeout)).To(Succeed())
	})

	// The guest reboots from inside, and the user starts the VirtualMachine while it
	// shows Stopped for a few seconds. The machine used to stay Stopped forever.
	It("starts a machine whose guest reboots when Start arrives", func() {
		util.StartVirtualMachine(ctx, f, vm)
		Expect(vmObs.WaitFor(vmobs.BeRunning(), framework.LongTimeout)).To(Succeed())
		eventually.SSHReadyAsRoot(f, vm, framework.LongTimeout)

		rebootGuestAsRoot(f, vm)
		Expect(vmObs.WaitFor(vmobs.BeStopped(), framework.MiddleTimeout)).To(Succeed())

		// The machine may already be starting again: then Start is not applicable and
		// fails at once, which is a correct outcome too.
		start := newPowerVMOP(vm, v1alpha2.VMOPTypeStart, "start-during-reboot")
		f.ExpectFailure(start)
		startObs := vmopobs.StartObserver(ctx, start)
		Expect(f.CreateWithDeferredDeletion(ctx, start)).To(Succeed())

		Expect(vmObs.WaitFor(vmobs.BeRunning(), framework.LongTimeout)).To(Succeed())
		Expect(startObs.WaitFor(beVMOPFinished(), framework.MiddleTimeout)).To(Succeed())
	})
})

func newPowerVMOP(vm *v1alpha2.VirtualMachine, opType v1alpha2.VMOPType, suffix string) *v1alpha2.VirtualMachineOperation {
	return vmopbuilder.New(
		vmopbuilder.WithName(fmt.Sprintf("%s-%s", util.VmopE2ePrefix, suffix)),
		vmopbuilder.WithNamespace(vm.Namespace),
		vmopbuilder.WithType(opType),
		vmopbuilder.WithVirtualMachine(vm.Name),
	)
}

// beVMOPFinished is satisfied by any terminal phase: the spec checks the outcome itself.
func beVMOPFinished() vmopobs.Predicate {
	return func(op *v1alpha2.VirtualMachineOperation) (bool, error) {
		switch op.Status.Phase {
		case v1alpha2.VMOPPhaseCompleted, v1alpha2.VMOPPhaseFailed, v1alpha2.VMOPPhaseSuperseded:
			return true, nil
		default:
			return false, nil
		}
	}
}

// deleteVMPodWhenCreated deletes the pod of the VirtualMachine as soon as it appears,
// before the guest has a chance to boot.
func deleteVMPodWhenCreated(ctx context.Context, f *framework.Framework, vm *v1alpha2.VirtualMachine) {
	GinkgoHelper()

	var pod *corev1.Pod

	Eventually(func() error {
		var err error

		_, pod, err = util.GetVirtualMachineAndActivePod(ctx, f, vm)

		return err
	}).WithTimeout(framework.MiddleTimeout).WithPolling(200 * time.Millisecond).Should(Succeed())

	Expect(crclient.IgnoreNotFound(f.GenericClient().Delete(ctx, pod))).To(Succeed())
}
