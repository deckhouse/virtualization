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

package handler

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/virtualization-controller/pkg/common/testutil"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/vmop/powerstate/internal/service"
	genericservice "github.com/deckhouse/virtualization-controller/pkg/controller/vmop/service"
	"github.com/deckhouse/virtualization-controller/pkg/eventrecord"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmopcondition"
)

type fakeOperation struct {
	executeErr error
	complete   bool
}

func (o fakeOperation) Execute(context.Context) error                     { return o.executeErr }
func (o fakeOperation) IsApplicableForVMPhase(v1alpha2.MachinePhase) bool { return true }
func (o fakeOperation) IsApplicableForRunPolicy(v1alpha2.RunPolicy) bool  { return true }
func (o fakeOperation) GetInProgressReason() vmopcondition.ReasonCompleted {
	return vmopcondition.ReasonStartInProgress
}
func (o fakeOperation) IsComplete(context.Context) (bool, string, error) { return o.complete, "", nil }

type fakeBase struct{ vm *v1alpha2.VirtualMachine }

func (b fakeBase) Init(vmop *v1alpha2.VirtualMachineOperation) {
	if vmop.Status.Phase == "" {
		vmop.Status.Phase = v1alpha2.VMOPPhasePending
	}
}

func (b fakeBase) ShouldExecuteOrSetFailedPhase(context.Context, *v1alpha2.VirtualMachineOperation) (bool, error) {
	return true, nil
}

func (b fakeBase) FetchVirtualMachineOrSetFailedPhase(context.Context, *v1alpha2.VirtualMachineOperation) (*v1alpha2.VirtualMachine, error) {
	return b.vm, nil
}

func (b fakeBase) IsApplicableOrSetFailedPhase(genericservice.ApplicableChecker, *v1alpha2.VirtualMachineOperation, *v1alpha2.VirtualMachine) bool {
	return true
}

var _ = Describe("LifecycleHandler", func() {
	var (
		ctx      context.Context
		events   []string
		recorder *eventrecord.EventRecorderLoggerMock
		vm       *v1alpha2.VirtualMachine
	)

	BeforeEach(func() {
		ctx = testutil.ContextBackgroundWithNoOpLogger()
		events = nil
		vm = &v1alpha2.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Name: "vm", Namespace: "default"},
			Status:     v1alpha2.VirtualMachineStatus{Phase: v1alpha2.MachineStopped},
		}
		recorder = &eventrecord.EventRecorderLoggerMock{
			EventFunc: func(_ client.Object, eventType, reason, _ string) {
				events = append(events, eventType+"/"+reason)
			},
			WithLoggingFunc: func(eventrecord.InfoLogger) eventrecord.EventRecorderLogger { return recorder },
		}
	})

	newHandler := func(op fakeOperation) *LifecycleHandler {
		return NewLifecycleHandler(nil, func(*v1alpha2.VirtualMachineOperation) (service.Operation, error) { return op, nil }, fakeBase{vm: vm}, recorder)
	}

	newVMOP := func() *v1alpha2.VirtualMachineOperation {
		return &v1alpha2.VirtualMachineOperation{
			ObjectMeta: metav1.ObjectMeta{Name: "start", Namespace: "default"},
			Spec:       v1alpha2.VirtualMachineOperationSpec{Type: v1alpha2.VMOPTypeStart, VirtualMachine: "vm"},
		}
	}

	It("fails the operation when the command cannot be sent", func() {
		vmop := newVMOP()

		_, err := newHandler(fakeOperation{executeErr: errors.New("conflict on internal/vm")}).Handle(ctx, vmop)
		Expect(err).NotTo(HaveOccurred())

		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))

		sent, _ := conditions.GetCondition(vmopcondition.TypeSignalSent, vmop.Status.Conditions)
		Expect(sent.Status).To(Equal(metav1.ConditionFalse))
		Expect(sent.Reason).To(Equal(vmopcondition.ReasonSignalSentError.String()))

		completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
		Expect(completed.Reason).To(Equal(vmopcondition.ReasonOperationFailed.String()))
		Expect(completed.Message).To(Equal("Failed to send the Start command to the VirtualMachine. Create the operation again."))

		Expect(events).To(ContainElement(corev1.EventTypeWarning + "/" + v1alpha2.ReasonErrVMOPFailed))
		Expect(events).NotTo(ContainElement(corev1.EventTypeNormal + "/" + v1alpha2.ReasonVMOPInProgress))
	})

	It("moves the operation to InProgress after the command is sent", func() {
		vmop := newVMOP()

		_, err := newHandler(fakeOperation{}).Handle(ctx, vmop)
		Expect(err).NotTo(HaveOccurred())

		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseInProgress))
		sent, _ := conditions.GetCondition(vmopcondition.TypeSignalSent, vmop.Status.Conditions)
		Expect(sent.Status).To(Equal(metav1.ConditionTrue))
	})

	It("rechecks an operation in progress until it completes", func() {
		vmop := newVMOP()

		_, err := newHandler(fakeOperation{}).Handle(ctx, vmop)
		Expect(err).NotTo(HaveOccurred())

		res, err := newHandler(fakeOperation{}).Handle(ctx, vmop)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.RequeueAfter).To(Equal(inProgressRecheckInterval))
		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseInProgress))

		res, err = newHandler(fakeOperation{complete: true}).Handle(ctx, vmop)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.RequeueAfter).To(BeZero())
		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseCompleted))
	})
})
