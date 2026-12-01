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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/common/testutil"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmopcondition"
)

var _ = Describe("Outcome of Start and Restart", func() {
	const (
		name      = "vm"
		namespace = "default"
	)

	// Entry arguments are built before BeforeEach runs, so the signal moment is fixed here.
	signal := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

	var (
		ctx      context.Context
		realNow  func() time.Time
		kvvmOpts []func(*virtv1.VirtualMachine)
		// vmiCreated is the creation time of the instance, nil when there is no instance.
		vmiCreated *time.Time
	)

	BeforeEach(func() {
		ctx = testutil.ContextBackgroundWithNoOpLogger()
		realNow = now
		now = func() time.Time { return signal.Add(time.Minute) }
		kvvmOpts = nil
		vmiCreated = nil
	})

	AfterEach(func() {
		now = realNow
	})

	// at gives a phase transition the given number of seconds after the signal.
	at := func(phase v1alpha2.MachinePhase, seconds int) v1alpha2.VirtualMachinePhaseTransitionTimestamp {
		return v1alpha2.VirtualMachinePhaseTransitionTimestamp{
			Phase:     phase,
			Timestamp: metav1.NewTime(signal.Add(time.Duration(seconds) * time.Second)),
		}
	}

	vmop := func(opType v1alpha2.VMOPType) *v1alpha2.VirtualMachineOperation {
		return &v1alpha2.VirtualMachineOperation{
			ObjectMeta: metav1.ObjectMeta{Name: "op", Namespace: namespace, CreationTimestamp: metav1.NewTime(signal.Add(-time.Second))},
			Spec:       v1alpha2.VirtualMachineOperationSpec{Type: opType, VirtualMachine: name},
			Status: v1alpha2.VirtualMachineOperationStatus{
				Phase: v1alpha2.VMOPPhaseInProgress,
				Conditions: []metav1.Condition{{
					Type:               vmopcondition.TypeSignalSent.String(),
					Status:             metav1.ConditionTrue,
					Reason:             vmopcondition.ReasonSignalSentSuccess.String(),
					LastTransitionTime: metav1.NewTime(signal.Add(300 * time.Millisecond)),
				}},
			},
		}
	}

	objects := func(phase v1alpha2.MachinePhase, transitions ...v1alpha2.VirtualMachinePhaseTransitionTimestamp) []client.Object {
		vm := &v1alpha2.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
			Status: v1alpha2.VirtualMachineStatus{
				Phase: phase,
				Stats: &v1alpha2.VirtualMachineStats{PhasesTransitions: transitions},
			},
		}

		kvvm := &virtv1.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Annotations: map[string]string{}},
			Spec:       virtv1.VirtualMachineSpec{RunStrategy: ptr.To(virtv1.RunStrategyManual)},
		}
		for _, opt := range kvvmOpts {
			opt(kvvm)
		}

		objs := []client.Object{vm, kvvm}
		if vmiCreated != nil {
			objs = append(objs, &virtv1.VirtualMachineInstance{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, CreationTimestamp: metav1.NewTime(*vmiCreated)},
			})
		}

		return objs
	}

	complete := func(op *v1alpha2.VirtualMachineOperation, objs []client.Object) (bool, string) {
		GinkgoHelper()

		fakeClient, err := testutil.NewFakeClientWithObjects(objs...)
		Expect(err).NotTo(HaveOccurred())

		svc, err := NewOperationService(fakeClient, op)
		Expect(err).NotTo(HaveOccurred())

		done, msg, err := svc.IsComplete(ctx)
		Expect(err).NotTo(HaveOccurred())

		return done, msg
	}

	gaveUp := []v1alpha2.VirtualMachinePhaseTransitionTimestamp{
		at(v1alpha2.MachineStopped, -60), at(v1alpha2.MachineStarting, 1), at(v1alpha2.MachineStopped, 20),
	}

	oldVMI := ptr.To(signal.Add(-time.Hour))
	newVMI := ptr.To(signal.Add(4 * time.Second))

	DescribeTable("Start",
		func(phase v1alpha2.MachinePhase, transitions []v1alpha2.VirtualMachinePhaseTransitionTimestamp, expectDone bool, expectMsg string) {
			done, msg := complete(vmop(v1alpha2.VMOPTypeStart), objects(phase, transitions...))

			Expect(done).To(Equal(expectDone))
			Expect(msg).To(Equal(expectMsg))
		},
		Entry("machine runs", v1alpha2.MachineRunning,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachineStarting, 1), at(v1alpha2.MachineRunning, 10)}, true, ""),
		Entry("guest ran and shut down before the check", v1alpha2.MachineStopped,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachineStarting, 1), at(v1alpha2.MachineRunning, 10), at(v1alpha2.MachineStopped, 20)}, true, ""),
		Entry("running in the same second as the signal", v1alpha2.MachineStopped,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachineRunning, 0), at(v1alpha2.MachineStopped, 20)}, true, ""),
		Entry("machine stopped before reaching Running", v1alpha2.MachineStopped, gaveUp, true, stoppedBeforeRunningMessage),
		Entry("still starting", v1alpha2.MachineStarting,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachineStarting, 1)}, false, ""),
		Entry("waits for dependencies in Pending", v1alpha2.MachinePending,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachinePending, 1)}, false, ""),
		Entry("no attempt to start after the signal yet", v1alpha2.MachineStopped,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachineStopping, -2), at(v1alpha2.MachineStopped, 0)}, false, ""),
		Entry("stopped too recently to be sure", v1alpha2.MachineStopped,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachineStarting, 1), at(v1alpha2.MachineStopped, 58)}, false, ""),
		Entry("old start that ran before the signal", v1alpha2.MachineStopped,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachineRunning, -30), at(v1alpha2.MachineStopped, -1)}, false, ""),
	)

	DescribeTable("Start waits while the machine may still start",
		func(setup func()) {
			setup()

			done, msg := complete(vmop(v1alpha2.VMOPTypeStart), objects(v1alpha2.MachineStopped, gaveUp...))

			Expect(done).To(BeFalse())
			Expect(msg).To(BeEmpty())
		},
		Entry("instance exists", func() { vmiCreated = oldVMI }),
		Entry("start request queued", func() {
			kvvmOpts = append(kvvmOpts, func(kvvm *virtv1.VirtualMachine) {
				kvvm.Status.StateChangeRequests = []virtv1.VirtualMachineStateChangeRequest{{Action: virtv1.StartRequest}}
			})
		}),
		Entry("start annotation not passed on yet", func() {
			kvvmOpts = append(kvvmOpts, func(kvvm *virtv1.VirtualMachine) { kvvm.Annotations[annotations.AnnVMStartRequested] = "true" })
		}),
		Entry("restart annotation not passed on yet", func() {
			kvvmOpts = append(kvvmOpts, func(kvvm *virtv1.VirtualMachine) { kvvm.Annotations[annotations.AnnVMRestartRequested] = "true" })
		}),
		Entry("KubeVirt retries under RunStrategyAlways", func() {
			kvvmOpts = append(kvvmOpts, func(kvvm *virtv1.VirtualMachine) { kvvm.Spec.RunStrategy = ptr.To(virtv1.RunStrategyAlways) })
		}),
		Entry("KubeVirt backs off a failed start", func() {
			kvvmOpts = append(kvvmOpts, func(kvvm *virtv1.VirtualMachine) {
				kvvm.Status.StartFailure = &virtv1.VirtualMachineStartFailure{ConsecutiveFailCount: 1}
			})
		}),
	)

	DescribeTable("Restart",
		func(phase v1alpha2.MachinePhase, vmi *time.Time, transitions []v1alpha2.VirtualMachinePhaseTransitionTimestamp, expectDone bool, expectMsg string) {
			vmiCreated = vmi

			done, msg := complete(vmop(v1alpha2.VMOPTypeRestart), objects(phase, transitions...))

			Expect(done).To(Equal(expectDone))
			Expect(msg).To(Equal(expectMsg))
		},
		Entry("old instance still running", v1alpha2.MachineRunning, oldVMI, nil, false, ""),
		Entry("new instance runs", v1alpha2.MachineRunning, newVMI,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachineStopping, 1), at(v1alpha2.MachineStopped, 3), at(v1alpha2.MachineStarting, 4), at(v1alpha2.MachineRunning, 10)}, true, ""),
		Entry("new instance created, machine not Running yet", v1alpha2.MachineStarting, newVMI,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachineStopping, 1), at(v1alpha2.MachineStopped, 3), at(v1alpha2.MachineStarting, 4)}, false, ""),
		Entry("old instance stopped, new one not created yet", v1alpha2.MachineStopped, nil,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachineStopping, 1), at(v1alpha2.MachineStopped, 3)}, false, ""),
		Entry("new instance stopped before reaching Running", v1alpha2.MachineStopped, nil,
			[]v1alpha2.VirtualMachinePhaseTransitionTimestamp{at(v1alpha2.MachineStopping, 1), at(v1alpha2.MachineStopped, 3), at(v1alpha2.MachineStarting, 4), at(v1alpha2.MachineStopped, 20)}, true, stoppedBeforeRunningMessage),
	)
})
