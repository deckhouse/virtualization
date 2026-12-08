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
	"errors"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"

	virtualizationfake "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/fake"
	virtualizationv1alpha2 "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/typed/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmopcondition"
)

func TestVMOP(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "VirtualMachineOperation Suite")
}

type fakeClient struct {
	*k8sfake.Clientset
	virtualizationv1alpha2.VirtualizationV1alpha2Interface
}

// fakeCluster records the created operation, returns it with createPhase
// and sends the watch events of the test.
type fakeCluster struct {
	virt        *virtualizationfake.Clientset
	created     *v1alpha2.VirtualMachineOperation
	createPhase v1alpha2.VMOPPhase
	createErr   error
	watchErr    error
	watcher     *watch.RaceFreeFakeWatcher
}

func newFakeCluster() *fakeCluster {
	c := &fakeCluster{
		virt:    virtualizationfake.NewSimpleClientset(),
		watcher: watch.NewRaceFreeFake(),
	}

	c.virt.PrependReactor("create", "virtualmachineoperations", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if c.createErr != nil {
			return true, nil, c.createErr
		}

		vmop := action.(k8stesting.CreateAction).GetObject().(*v1alpha2.VirtualMachineOperation).DeepCopy()
		vmop.Name = vmop.GenerateName + "abcde"
		vmop.Status.Phase = c.createPhase
		c.created = vmop

		return true, vmop, nil
	})

	c.virt.PrependWatchReactor("virtualmachineoperations", func(k8stesting.Action) (bool, watch.Interface, error) {
		if c.watchErr != nil {
			return true, nil, c.watchErr
		}

		return true, c.watcher, nil
	})

	return c
}

func (c *fakeCluster) client() *fakeClient {
	return &fakeClient{
		Clientset:                       k8sfake.NewSimpleClientset(),
		VirtualizationV1alpha2Interface: c.virt.VirtualizationV1alpha2(),
	}
}

func withPhase(phase v1alpha2.VMOPPhase, conds ...metav1.Condition) *v1alpha2.VirtualMachineOperation {
	return &v1alpha2.VirtualMachineOperation{
		ObjectMeta: metav1.ObjectMeta{Name: "vm-abcde", Namespace: "ns"},
		Spec: v1alpha2.VirtualMachineOperationSpec{
			Type:           v1alpha2.VMOPTypeStart,
			VirtualMachine: "vm",
		},
		Status: v1alpha2.VirtualMachineOperationStatus{Phase: phase, Conditions: conds},
	}
}

var _ = Describe("VirtualMachineOperation", func() {
	var (
		cluster *fakeCluster
		ctx     context.Context
	)

	BeforeEach(func() {
		cluster = newFakeCluster()
		ctx = context.Background()
	})

	Describe("the created operation", func() {
		DescribeTable("has the type of the command",
			func(run func(*VirtualMachineOperation) (string, error), expected v1alpha2.VMOPType) {
				_, err := run(New(cluster.client(), WithCreateOnly(true)))
				Expect(err).NotTo(HaveOccurred())

				Expect(cluster.created.Spec.Type).To(Equal(expected))
				Expect(cluster.created.Spec.VirtualMachine).To(Equal("vm"))
				Expect(cluster.created.Namespace).To(Equal("ns"))
				Expect(cluster.created.GenerateName).To(Equal("vm-"))
			},
			Entry("stop", func(v *VirtualMachineOperation) (string, error) { return v.Stop(ctx, "vm", "ns") }, v1alpha2.VMOPTypeStop),
			Entry("start", func(v *VirtualMachineOperation) (string, error) { return v.Start(ctx, "vm", "ns") }, v1alpha2.VMOPTypeStart),
			Entry("restart", func(v *VirtualMachineOperation) (string, error) { return v.Restart(ctx, "vm", "ns") }, v1alpha2.VMOPTypeRestart),
			Entry("evict", func(v *VirtualMachineOperation) (string, error) { return v.Evict(ctx, "vm", "ns") }, v1alpha2.VMOPTypeEvict),
			Entry("migrate", func(v *VirtualMachineOperation) (string, error) { return v.Migrate(ctx, "vm", "ns", "", "") }, v1alpha2.VMOPTypeMigrate),
		)

		It("passes the force flag to stop, restart and evict", func() {
			v := New(cluster.client(), WithCreateOnly(true), WithForce(ptr.To(true)))

			_, err := v.Stop(ctx, "vm", "ns")
			Expect(err).NotTo(HaveOccurred())
			Expect(cluster.created.Spec.Force).To(Equal(ptr.To(true)))

			_, err = v.Restart(ctx, "vm", "ns")
			Expect(err).NotTo(HaveOccurred())
			Expect(cluster.created.Spec.Force).To(Equal(ptr.To(true)))

			_, err = v.Evict(ctx, "vm", "ns")
			Expect(err).NotTo(HaveOccurred())
			Expect(cluster.created.Spec.Force).To(Equal(ptr.To(true)))
		})

		It("does not pass the force flag to start", func() {
			_, err := New(cluster.client(), WithCreateOnly(true), WithForce(ptr.To(true))).Start(ctx, "vm", "ns")
			Expect(err).NotTo(HaveOccurred())
			Expect(cluster.created.Spec.Force).To(BeNil())
		})

		It("selects the target node of a migration by host name", func() {
			_, err := New(cluster.client(), WithCreateOnly(true)).Migrate(ctx, "vm", "ns", "node-2", "")
			Expect(err).NotTo(HaveOccurred())
			Expect(cluster.created.Spec.Migrate.NodeSelector).To(Equal(map[string]string{corev1.LabelHostname: "node-2"}))
		})

		It("moves the virtual machine to a peer cluster", func() {
			_, err := New(cluster.client(), WithCreateOnly(true)).Migrate(ctx, "vm", "ns", "", "cluster-b")
			Expect(err).NotTo(HaveOccurred())
			Expect(cluster.created.Spec.Migrate.ProjectPeerName).To(Equal("cluster-b"))
			Expect(cluster.created.Spec.Migrate.NodeSelector).To(BeEmpty())
		})

		It("leaves the target of a migration to the cluster without a node or a peer", func() {
			_, err := New(cluster.client(), WithCreateOnly(true)).Migrate(ctx, "vm", "ns", "", "")
			Expect(err).NotTo(HaveOccurred())
			Expect(cluster.created.Spec.Migrate).To(BeNil())
		})
	})

	It("reports a created operation without waiting", func() {
		msg, err := New(cluster.client(), WithCreateOnly(true)).Start(ctx, "vm", "ns")
		Expect(err).NotTo(HaveOccurred())
		Expect(msg).To(Equal("VirtualMachine \"ns/vm\" starting. VirtualMachineOperation \"ns/vm-abcde\" created.\n"))
	})

	It("returns the error when the operation cannot be created", func() {
		cluster.createErr = errors.New("forbidden")

		msg, err := New(cluster.client()).Start(ctx, "vm", "ns")
		Expect(err).To(MatchError("forbidden"))
		Expect(msg).To(BeEmpty())
	})

	It("does not wait for an operation that completed at once", func() {
		cluster.createPhase = v1alpha2.VMOPPhaseCompleted

		msg, err := New(cluster.client(), WithWaitComplete(true)).Start(ctx, "vm", "ns")
		Expect(err).NotTo(HaveOccurred())
		Expect(msg).To(ContainSubstring("\"ns/vm\" started."))
	})

	It("waits until the operation is in progress", func() {
		cluster.watcher.Add(&corev1.Pod{})
		cluster.watcher.Modify(withPhase(v1alpha2.VMOPPhasePending))
		cluster.watcher.Modify(withPhase(v1alpha2.VMOPPhaseInProgress))

		msg, err := New(cluster.client()).Start(ctx, "vm", "ns")
		Expect(err).NotTo(HaveOccurred())
		Expect(msg).To(ContainSubstring("VirtualMachineOperation \"ns/vm-abcde\" in progress."))
	})

	It("waits until the operation completes", func() {
		cluster.watcher.Modify(withPhase(v1alpha2.VMOPPhaseInProgress))
		cluster.watcher.Modify(withPhase(v1alpha2.VMOPPhaseCompleted))

		msg, err := New(cluster.client(), WithWaitComplete(true)).Start(ctx, "vm", "ns")
		Expect(err).NotTo(HaveOccurred())
		Expect(msg).To(Equal("VirtualMachine \"ns/vm\" started. VirtualMachineOperation \"ns/vm-abcde\" completed.\n"))
	})

	It("stops waiting when the operation fails and shows why", func() {
		cluster.watcher.Modify(withPhase(v1alpha2.VMOPPhaseFailed, metav1.Condition{
			Type:    vmopcondition.TypeCompleted.String(),
			Reason:  "NotReady",
			Message: "the virtual machine is not ready",
		}))

		msg, err := New(cluster.client(), WithWaitComplete(true)).Start(ctx, "vm", "ns")
		Expect(err).NotTo(HaveOccurred())
		Expect(msg).To(Equal("VirtualMachine \"ns/vm\" was not started. VirtualMachineOperation \"ns/vm-abcde\" " +
			"failed. type=\"Completed\" reason=\"NotReady\", message=\"the virtual machine is not ready\".\n"))
	})

	It("reports a timeout when the watch ends before the operation is ready", func() {
		cluster.watcher.Modify(withPhase(v1alpha2.VMOPPhasePending))
		cluster.watcher.Stop()

		msg, err := New(cluster.client(), WithWaitComplete(true)).Start(ctx, "vm", "ns")
		Expect(err).To(MatchError(context.DeadlineExceeded))
		Expect(msg).To(BeEmpty())
	})

	It("returns the error when the operation cannot be watched", func() {
		cluster.watchErr = errors.New("watch is not allowed")

		_, err := New(cluster.client()).Start(ctx, "vm", "ns")
		Expect(err).To(MatchError("watch is not allowed"))
	})

	Describe("the message", func() {
		var v *VirtualMachineOperation

		BeforeEach(func() {
			v = New(nil)
		})

		message := func(t v1alpha2.VMOPType, phase v1alpha2.VMOPPhase) string {
			vmop := withPhase(phase)
			vmop.Spec.Type = t

			return v.generateMsg(vmop)
		}

		It("is empty without an operation", func() {
			Expect(v.generateMsg(nil)).To(BeEmpty())
		})

		DescribeTable("describes an operation that is not finished",
			func(t v1alpha2.VMOPType, expected string) {
				Expect(message(t, v1alpha2.VMOPPhaseInProgress)).To(HavePrefix(expected))
			},
			Entry("start", v1alpha2.VMOPTypeStart, `VirtualMachine "ns/vm" starting. `),
			Entry("stop", v1alpha2.VMOPTypeStop, `VirtualMachine "ns/vm" stopping. `),
			Entry("restart", v1alpha2.VMOPTypeRestart, `VirtualMachine "ns/vm" restarting. `),
			Entry("evict", v1alpha2.VMOPTypeEvict, `VirtualMachine "ns/vm" evicting.`),
			Entry("migrate", v1alpha2.VMOPTypeMigrate, `VirtualMachine "ns/vm" migrating.`),
		)

		DescribeTable("describes a completed operation",
			func(t v1alpha2.VMOPType, expected string) {
				Expect(message(t, v1alpha2.VMOPPhaseCompleted)).To(HavePrefix(expected))
			},
			Entry("start", v1alpha2.VMOPTypeStart, `VirtualMachine "ns/vm" started. `),
			Entry("stop", v1alpha2.VMOPTypeStop, `VirtualMachine "ns/vm" stopped. `),
			Entry("restart", v1alpha2.VMOPTypeRestart, `VirtualMachine "ns/vm" restarted. `),
			Entry("evict", v1alpha2.VMOPTypeEvict, `VirtualMachine "ns/vm" evicted.`),
			Entry("migrate", v1alpha2.VMOPTypeMigrate, `VirtualMachine "ns/vm" migrated.`),
		)

		DescribeTable("shows the phase of the operation",
			func(phase v1alpha2.VMOPPhase, expected string) {
				Expect(message(v1alpha2.VMOPTypeStop, phase)).To(HaveSuffix(expected))
			},
			Entry("pending", v1alpha2.VMOPPhasePending, "pending.\n"),
			Entry("superseded", v1alpha2.VMOPPhaseSuperseded, `superseded. type="" reason="", message="".`+"\n"),
			Entry("unknown", v1alpha2.VMOPPhase("Paused"), ` phase="Paused".`+"\n"),
		)
	})
})
