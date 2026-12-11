/*
Copyright 2024 Flant JSC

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

package internal

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/common/testutil"
	"github.com/deckhouse/virtualization-controller/pkg/controller/powerstate"
	"github.com/deckhouse/virtualization-controller/pkg/controller/vm/internal/state"
	"github.com/deckhouse/virtualization-controller/pkg/eventrecord"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
)

var _ = Describe("Test power actions with VMs", func() {
	var (
		ctx                      context.Context
		handler                  *SyncPowerStateHandler
		recorderMock             *eventrecord.EventRecorderLoggerMock
		fakeClient               client.Client
		vmState                  state.VirtualMachineState
		vm                       *v1alpha2.VirtualMachine
		kvvm                     *virtv1.VirtualMachine
		kvvmi                    *virtv1.VirtualMachineInstance
		vmPod                    *corev1.Pod
		namespacedVirtualMachine types.NamespacedName
	)

	AfterEach(func() {
		vm = nil
		kvvm = nil
		kvvmi = nil
		vmPod = nil
		fakeClient = nil
		recorderMock = nil
		vmState = nil
		handler = nil
	})

	setupTestEnvironment := func() {
		fakeClient, _, vmState = setupEnvironment(vm, kvvm, kvvmi, vmPod)
		handler = NewSyncPowerStateHandler(fakeClient, recorderMock)
	}

	BeforeEach(func() {
		ctx = testutil.ContextBackgroundWithNoOpLogger()
		namespacedVirtualMachine = types.NamespacedName{
			Namespace: "vm",
			Name:      "ns",
		}
		recorderMock = &eventrecord.EventRecorderLoggerMock{
			EventfFunc: func(client.Object, string, string, string, ...interface{}) {},
			WithLoggingFunc: func(logger eventrecord.InfoLogger) eventrecord.EventRecorderLogger {
				return recorderMock
			},
		}

		vm, kvvm, kvvmi, vmPod = createObjectsForPowerstateTest(namespacedVirtualMachine)
	})

	It("should handle start", func() {
		setupKVVMAnnotations(kvvm, annotations.AnnVMStartRequested)
		setupTestEnvironment()

		err := handler.start(ctx, vmState, kvvm, true)
		Expect(err).NotTo(HaveOccurred())
		Expect(kvvm.Status.StateChangeRequests[0].Action).To(Equal(virtv1.StateChangeRequestAction("Start")))
		Expect(kvvm.Annotations[annotations.AnnVMStartRequested]).To(Equal(""))
	})

	It("should handle restart", func() {
		setupKVVMAnnotations(kvvm, annotations.AnnVMRestartRequested)

		setupTestEnvironment()

		err := handler.restart(ctx, vmState, kvvm, kvvmi, true)
		Expect(err).NotTo(HaveOccurred())
		Expect(kvvm.Status.StateChangeRequests[0].Action).To(Equal(virtv1.StateChangeRequestAction("Stop")))
		Expect(kvvm.Status.StateChangeRequests[1].Action).To(Equal(virtv1.StateChangeRequestAction("Start")))
		Expect(kvvm.Annotations[annotations.AnnVMRestartRequested]).To(Equal(""))
	})

	It("should add start annotation", func() {
		kvvm = &virtv1.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{
				Name:      namespacedVirtualMachine.Name,
				Namespace: namespacedVirtualMachine.Namespace,
				Annotations: map[string]string{
					"initFoo": "initBar",
				},
			},
			Spec: virtv1.VirtualMachineSpec{},
		}

		setupTestEnvironment()

		err := handler.restart(ctx, vmState, kvvm, kvvmi, false)
		Expect(err).NotTo(HaveOccurred())
		Expect(kvvm.Annotations[annotations.AnnVMStartRequested]).To(Equal("true"))
	})
})

var _ = Describe("Test action getters for different run policy", func() {
	var (
		ctx                      context.Context
		handler                  *SyncPowerStateHandler
		recorderMock             *eventrecord.EventRecorderLoggerMock
		fakeClient               client.Client
		vmState                  state.VirtualMachineState
		vm                       *v1alpha2.VirtualMachine
		kvvm                     *virtv1.VirtualMachine
		kvvmi                    *virtv1.VirtualMachineInstance
		vmPod                    *corev1.Pod
		namespacedVirtualMachine types.NamespacedName
	)

	BeforeEach(func() {
		ctx = testutil.ContextBackgroundWithNoOpLogger()
		namespacedVirtualMachine = types.NamespacedName{
			Namespace: "vm",
			Name:      "ns",
		}

		vm, kvvm, kvvmi, vmPod = createObjectsForPowerstateTest(namespacedVirtualMachine)
		fakeClient, _, vmState = setupEnvironment(vm, kvvm, kvvmi, vmPod)

		recorderMock = &eventrecord.EventRecorderLoggerMock{
			EventfFunc: func(client.Object, string, string, string, ...interface{}) {},
			WithLoggingFunc: func(logger eventrecord.InfoLogger) eventrecord.EventRecorderLogger {
				return recorderMock
			},
		}

		handler = NewSyncPowerStateHandler(fakeClient, recorderMock)
	})

	AfterEach(func() {
		vm = nil
		kvvm = nil
		kvvmi = nil
		vmPod = nil
		fakeClient = nil
		recorderMock = nil
		vmState = nil
		handler = nil
	})

	Context("handleManualPolicy", func() {
		It("should return start action", func() {
			setupKVVMAnnotations(kvvm, annotations.AnnVMStartRequested)

			action := handler.handleManualPolicy(
				ctx, vmState, kvvm, nil, true, powerstate.ShutdownInfo{},
			)

			Expect(action).To(Equal(Start))
		})

		It("should return stop action", func() {
			kvvmi.Status.Phase = virtv1.Succeeded

			action := handler.handleManualPolicy(
				ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{PodCompleted: true},
			)

			Expect(action).To(Equal(Stop))
		})

		It("should return stop action on failed phase with pod completed", func() {
			kvvmi.Status.Phase = virtv1.Failed

			action := handler.handleManualPolicy(
				ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{PodCompleted: true},
			)

			Expect(action).To(Equal(Stop))
		})

		It("should return restart action on failed phase with pod completed and guest reset reason", func() {
			kvvmi.Status.Phase = virtv1.Failed
			shutdownInfo := powerstate.ShutdownInfo{PodCompleted: true, Reason: powerstate.GuestResetReason}

			action := handler.handleManualPolicy(
				ctx, vmState, kvvm, kvvmi, true, shutdownInfo,
			)

			Expect(action).To(Equal(Restart))
		})

		It("should return start action on failed phase when start requested", func() {
			setupKVVMAnnotations(kvvm, annotations.AnnVMStartRequested)

			kvvmi.Status.Phase = virtv1.Failed

			action := handler.handleManualPolicy(
				ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{},
			)

			Expect(action).To(Equal(Start))
		})

		It("should return nothing action on failed phase without pod completed", func() {
			kvvmi.Status.Phase = virtv1.Failed

			action := handler.handleManualPolicy(
				ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{},
			)

			Expect(action).To(Equal(Nothing))
		})

		It("should return restart action", func() {
			setupKVVMAnnotations(kvvm, annotations.AnnVMRestartRequested)

			kvvmi.Status.Phase = virtv1.Running

			action := handler.handleManualPolicy(
				ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{},
			)

			Expect(action).To(Equal(Restart))
		})

		It("should return nothing action when conditions are not met", func() {
			kvvmi.Status.Phase = virtv1.Running
			action := handler.handleManualPolicy(
				ctx, vmState, kvvm, kvvmi, false, powerstate.ShutdownInfo{},
			)
			Expect(action).To(Equal(Nothing))
		})
	})

	Context("handleAlwaysOnPolicy", func() {
		It("should return start action when kvvmi is nil and configuration not applied", func() {
			kvvm.Annotations["initFoo"] = "initBar"
			err := fakeClient.Update(context.TODO(), kvvm)
			Expect(err).NotTo(HaveOccurred())

			action, err := handler.handleAlwaysOnPolicy(
				ctx, vmState, kvvm, nil, false, powerstate.ShutdownInfo{},
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Nothing))
			Expect(kvvm.Annotations[annotations.AnnVMStartRequested]).To(Equal("true"))
		})

		It("should return start action when kvvmi is nil and configuration applied", func() {
			action, err := handler.handleAlwaysOnPolicy(
				ctx, vmState, kvvm, nil, true, powerstate.ShutdownInfo{},
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Start))
		})

		It("should return nothing action when kvvmi is being deleted", func() {
			kvvmi.DeletionTimestamp = &metav1.Time{}
			action, err := handler.handleAlwaysOnPolicy(
				ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{},
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Nothing))
		})

		It("should return restart action when restart requested", func() {
			setupKVVMAnnotations(kvvm, annotations.AnnVMRestartRequested)

			kvvmi.Status.Phase = virtv1.Running
			action, err := handler.handleAlwaysOnPolicy(
				ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{},
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Restart))
		})

		It("should return restart action when kvvmi on succeeded or failed phase with pod completed", func() {
			kvvmi.Status.Phase = virtv1.Succeeded
			shutdownInfo := powerstate.ShutdownInfo{PodCompleted: true, Reason: powerstate.GuestResetReason}
			action, err := handler.handleAlwaysOnPolicy(
				ctx, vmState, kvvm, kvvmi, true, shutdownInfo,
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Restart))
		})

		It("should return nothing action when no conditions are met", func() {
			kvvmi.Status.Phase = virtv1.Running
			action, err := handler.handleAlwaysOnPolicy(
				ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{},
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Nothing))
		})
	})

	Context("handleAlwaysOnUnlessStoppedManuallyPolicy", func() {
		It("should return nothing action when kvvmi is nil", func() {
			action, err := handler.handleAlwaysOnUnlessStoppedManuallyPolicy(
				ctx, vmState, kvvm, nil, true, powerstate.ShutdownInfo{},
			)

			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Nothing))
		})

		It("should return nothing when kvvmi is being deleted", func() {
			kvvmi.DeletionTimestamp = &metav1.Time{}
			action, err := handler.handleAlwaysOnUnlessStoppedManuallyPolicy(
				ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{},
			)

			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Nothing))
		})

		It("should return restart action when restart requested", func() {
			setupKVVMAnnotations(kvvm, annotations.AnnVMRestartRequested)

			kvvmi.Status.Phase = virtv1.Running
			action, err := handler.handleAlwaysOnUnlessStoppedManuallyPolicy(
				ctx, vmState, kvvm, kvvmi, false, powerstate.ShutdownInfo{},
			)

			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Restart))
		})

		It("should return restart action on succeeded phase with pod completed and guest reset reason", func() {
			kvvmi.Status.Phase = virtv1.Succeeded
			shutdownInfo := powerstate.ShutdownInfo{PodCompleted: true, Reason: powerstate.GuestResetReason}
			action, err := handler.handleAlwaysOnUnlessStoppedManuallyPolicy(
				ctx, vmState, kvvm, kvvmi, true, shutdownInfo,
			)

			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Restart))
		})

		It("should return stop action on succeeded phase with pod completed and no guest reset reason", func() {
			kvvmi.Status.Phase = virtv1.Succeeded
			shutdownInfo := powerstate.ShutdownInfo{PodCompleted: true}
			action, err := handler.handleAlwaysOnUnlessStoppedManuallyPolicy(
				ctx, vmState, kvvm, kvvmi, true, shutdownInfo,
			)

			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Stop))
		})

		It("should return restart action for failed phase", func() {
			kvvmi.Status.Phase = virtv1.Failed
			action, err := handler.handleAlwaysOnUnlessStoppedManuallyPolicy(
				ctx, vmState, kvvm, kvvmi, false, powerstate.ShutdownInfo{},
			)

			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Restart))
		})

		It("should return nothing action when no conditions are met", func() {
			kvvmi.Status.Phase = virtv1.Running
			action, err := handler.handleAlwaysOnUnlessStoppedManuallyPolicy(
				ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{},
			)

			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(Nothing))
		})
	})

	Context("handleAlwaysOffPolicy", func() {
		It("should return stop action when kvvmi exists", func() {
			action := handler.handleAlwaysOffPolicy(
				ctx, vmState, kvvmi,
			)
			Expect(action).To(Equal(Stop))
		})

		It("should return nothing action when kvvmi is nil", func() {
			action := handler.handleAlwaysOffPolicy(
				ctx, vmState, nil,
			)
			Expect(action).To(Equal(Nothing))
		})
	})
})

func createObjectsForPowerstateTest(namespacedVirtualMachine types.NamespacedName) (*v1alpha2.VirtualMachine, *virtv1.VirtualMachine, *virtv1.VirtualMachineInstance, *corev1.Pod) {
	const (
		podName            = "test-pod"
		nodeName           = "test-node"
		podUID   types.UID = "test-pod-uid"
	)

	vm := &v1alpha2.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      namespacedVirtualMachine.Name,
			Namespace: namespacedVirtualMachine.Namespace,
		},
		Status: v1alpha2.VirtualMachineStatus{},
	}
	kvvm := &virtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:        namespacedVirtualMachine.Name,
			Namespace:   namespacedVirtualMachine.Namespace,
			Annotations: map[string]string{},
		},
		Spec: virtv1.VirtualMachineSpec{},
	}
	kvvmi := &virtv1.VirtualMachineInstance{
		ObjectMeta: metav1.ObjectMeta{
			Name:      namespacedVirtualMachine.Name,
			Namespace: namespacedVirtualMachine.Namespace,
		},
		Status: virtv1.VirtualMachineInstanceStatus{
			ActivePods: map[types.UID]string{
				podUID: podName,
			},
			NodeName: nodeName,
		},
	}
	vmPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: namespacedVirtualMachine.Namespace,
			Labels:    map[string]string{virtv1.DeprecatedVirtualMachineNameLabel: namespacedVirtualMachine.Name},
			UID:       podUID,
		},
		Spec: corev1.PodSpec{
			NodeName: nodeName,
		},
	}

	return vm, kvvm, kvvmi, vmPod
}

func setupKVVMAnnotations(kvvm *virtv1.VirtualMachine, key string) {
	kvvm.Annotations[key] = "true"
}

var _ = Describe("Start-on-create handoff for AlwaysOnUnlessStoppedManually", func() {
	var (
		ctx          context.Context
		handler      *SyncPowerStateHandler
		recorderMock *eventrecord.EventRecorderLoggerMock
		fakeClient   client.Client
		vmState      state.VirtualMachineState
		vm           *v1alpha2.VirtualMachine
		kvvm         *virtv1.VirtualMachine
		kvvmi        *virtv1.VirtualMachineInstance
		vmPod        *corev1.Pod
		key          types.NamespacedName
	)

	BeforeEach(func() {
		ctx = testutil.ContextBackgroundWithNoOpLogger()
		key = types.NamespacedName{Namespace: "vm", Name: "ns"}

		vm, kvvm, kvvmi, vmPod = createObjectsForPowerstateTest(key)
		vm.Spec.RunPolicy = v1alpha2.AlwaysOnUnlessStoppedManually
		// The create-time strategy: KubeVirt owns the first start until the instance is up.
		kvvm.Spec.RunStrategy = ptr.To(virtv1.RunStrategyAlways)

		recorderMock = &eventrecord.EventRecorderLoggerMock{
			EventfFunc: func(client.Object, string, string, string, ...interface{}) {},
			WithLoggingFunc: func(logger eventrecord.InfoLogger) eventrecord.EventRecorderLogger {
				return recorderMock
			},
		}
	})

	AfterEach(func() {
		vm, kvvm, kvvmi, vmPod = nil, nil, nil, nil
		fakeClient, vmState, handler, recorderMock = nil, nil, nil, nil
	})

	sync := func() {
		GinkgoHelper()

		fakeClient, _, vmState = setupEnvironment(vm, kvvm, kvvmi, vmPod)
		handler = NewSyncPowerStateHandler(fakeClient, recorderMock)
		Expect(handler.syncPowerState(ctx, vmState, kvvm, v1alpha2.AlwaysOnUnlessStoppedManually)).To(Succeed())
	}

	liveRunStrategy := func() virtv1.VirtualMachineRunStrategy {
		GinkgoHelper()

		live := &virtv1.VirtualMachine{}
		Expect(fakeClient.Get(ctx, key, live)).To(Succeed())
		Expect(live.Spec.RunStrategy).NotTo(BeNil())

		return *live.Spec.RunStrategy
	}

	// Trading Always for Manual here would leave nobody to start the machine if KubeVirt tears
	// the Pending instance down, and a WaitForFirstConsumer disk would then wait forever for a
	// pod that is never created.
	It("keeps RunStrategyAlways while the instance has not left Pending", func() {
		kvvmi.Status.Phase = virtv1.Pending

		sync()

		Expect(liveRunStrategy()).To(Equal(virtv1.RunStrategyAlways))
	})

	It("keeps RunStrategyAlways while the instance has no phase yet", func() {
		kvvmi.Status.Phase = virtv1.VmPhaseUnset

		sync()

		Expect(liveRunStrategy()).To(Equal(virtv1.RunStrategyAlways))
	})

	DescribeTable("takes power management back once the instance has a pod",
		func(phase virtv1.VirtualMachineInstancePhase) {
			kvvmi.Status.Phase = phase

			sync()

			Expect(liveRunStrategy()).To(Equal(virtv1.RunStrategyManual))
		},
		Entry("scheduling", virtv1.Scheduling),
		Entry("scheduled", virtv1.Scheduled),
		Entry("running", virtv1.Running),
	)

	// Maintenance stops the machine through the Stop action. Deleting the instance while the
	// create-time RunStrategyAlways is still in place would just make KubeVirt recreate it.
	It("switches to RunStrategyManual before stopping a still-Pending instance", func() {
		kvvmi.Status.Phase = virtv1.Pending
		vm.Status.Conditions = []metav1.Condition{
			{
				Type:               vmcondition.TypeMaintenance.String(),
				Status:             metav1.ConditionTrue,
				Reason:             "UnderMaintenance",
				LastTransitionTime: metav1.Now(),
			},
		}

		sync()

		Expect(liveRunStrategy()).To(Equal(virtv1.RunStrategyManual))
		Expect(fakeClient.Get(ctx, key, &virtv1.VirtualMachineInstance{})).To(MatchError(k8serrors.IsNotFound, "not found"))
	})
})

var _ = Describe("Completed instance left behind", func() {
	var (
		ctx          context.Context
		recorderMock *eventrecord.EventRecorderLoggerMock
		stopMessages []string
		vm           *v1alpha2.VirtualMachine
		kvvm         *virtv1.VirtualMachine
		kvvmi        *virtv1.VirtualMachineInstance
		vmPod        *corev1.Pod
		key          types.NamespacedName
	)

	startRequest := virtv1.VirtualMachineStateChangeRequest{Action: virtv1.StartRequest}
	stopRequest := virtv1.VirtualMachineStateChangeRequest{Action: virtv1.StopRequest}

	BeforeEach(func() {
		ctx = testutil.ContextBackgroundWithNoOpLogger()
		key = types.NamespacedName{Namespace: "vm", Name: "ns"}
		vm, kvvm, kvvmi, vmPod = createObjectsForPowerstateTest(key)
		stopMessages = nil

		recorderMock = &eventrecord.EventRecorderLoggerMock{
			EventfFunc: func(_ client.Object, _, reason, _ string, args ...interface{}) {
				if reason == v1alpha2.ReasonVMStopped && len(args) == 1 {
					stopMessages = append(stopMessages, args[0].(string))
				}
			},
			WithLoggingFunc: func(logger eventrecord.InfoLogger) eventrecord.EventRecorderLogger {
				return recorderMock
			},
		}
	})

	newHandler := func(withPod bool) (*SyncPowerStateHandler, state.VirtualMachineState) {
		GinkgoHelper()

		objs := []client.Object{kvvm, kvvmi}
		if withPod {
			objs = append(objs, vmPod)
		}

		_, _, vmState := setupEnvironment(vm, objs...)

		return NewSyncPowerStateHandler(nil, recorderMock), vmState
	}

	DescribeTable("Manual policy",
		func(phase virtv1.VirtualMachineInstancePhase, deleting bool, requests []virtv1.VirtualMachineStateChangeRequest, info powerstate.ShutdownInfo, expected VMAction) {
			kvvmi.Status.Phase = phase
			if deleting {
				kvvmi.DeletionTimestamp = ptr.To(metav1.Now())
				kvvmi.Finalizers = []string{"test"}
			}

			kvvm.Status.StateChangeRequests = requests

			h, vmState := newHandler(true)

			Expect(h.handleManualPolicy(ctx, vmState, kvvm, kvvmi, true, info)).To(Equal(expected))
		},
		// A start queued over a completed instance: KubeVirt waits for the instance to go.
		Entry("guest reboot, start queued", virtv1.Succeeded, false,
			[]virtv1.VirtualMachineStateChangeRequest{startRequest},
			powerstate.ShutdownInfo{PodCompleted: true, Reason: powerstate.GuestResetReason}, Stop),
		Entry("shutdown reason lost with the pod, start queued", virtv1.Succeeded, false,
			[]virtv1.VirtualMachineStateChangeRequest{startRequest}, powerstate.ShutdownInfo{}, Stop),
		Entry("failed instance, start queued", virtv1.Failed, false,
			[]virtv1.VirtualMachineStateChangeRequest{startRequest}, powerstate.ShutdownInfo{}, Stop),
		Entry("instance already deleting, start queued", virtv1.Succeeded, true,
			[]virtv1.VirtualMachineStateChangeRequest{startRequest}, powerstate.ShutdownInfo{}, Nothing),

		// Unchanged branches.
		Entry("restart in progress", virtv1.Succeeded, false,
			[]virtv1.VirtualMachineStateChangeRequest{stopRequest, startRequest},
			powerstate.ShutdownInfo{PodCompleted: true, Reason: powerstate.GuestResetReason}, Restart),
		Entry("guest reboot, nothing queued", virtv1.Succeeded, false, nil,
			powerstate.ShutdownInfo{PodCompleted: true, Reason: powerstate.GuestResetReason}, Restart),
		Entry("guest poweroff, nothing queued", virtv1.Succeeded, false, nil,
			powerstate.ShutdownInfo{PodCompleted: true, Reason: powerstate.GuestShutdownReason}, Stop),
		Entry("shutdown reason not read yet, nothing queued", virtv1.Succeeded, false, nil,
			powerstate.ShutdownInfo{}, Nothing),
		Entry("running instance, start queued", virtv1.Running, false,
			[]virtv1.VirtualMachineStateChangeRequest{startRequest}, powerstate.ShutdownInfo{}, Nothing),
	)

	// The pod went away before it ran or before its shutdown reason was read: the completed
	// instance would block every later start, so it goes and the machine stays stopped.
	DescribeTable("Manual policy without the pod",
		func(phase virtv1.VirtualMachineInstancePhase) {
			kvvmi.Status.Phase = phase

			h, vmState := newHandler(false)

			Expect(h.handleManualPolicy(ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{})).To(Equal(Stop))
			Expect(stopMessages).To(ConsistOf(stoppedForUnknownReasonMessage))
		},
		Entry("pod deleted before it ran", virtv1.Failed),
		Entry("pod deleted after the guest stopped", virtv1.Succeeded),
	)

	It("removes the completed instance under a queued start", func() {
		kvvmi.Status.Phase = virtv1.Succeeded
		kvvm.Status.StateChangeRequests = []virtv1.VirtualMachineStateChangeRequest{startRequest}

		fakeClient, _, vmState := setupEnvironment(vm, kvvm, kvvmi)
		h := NewSyncPowerStateHandler(fakeClient, recorderMock)

		Expect(h.syncPowerState(ctx, vmState, kvvm, v1alpha2.ManualPolicy)).To(Succeed())
		Expect(fakeClient.Get(ctx, key, &virtv1.VirtualMachineInstance{})).To(MatchError(k8serrors.IsNotFound, "not found"))
	})

	DescribeTable("AlwaysOnUnlessStoppedManually policy",
		func(withPod bool, info powerstate.ShutdownInfo, expected VMAction) {
			kvvmi.Status.Phase = virtv1.Succeeded

			h, vmState := newHandler(withPod)

			action, err := h.handleAlwaysOnUnlessStoppedManuallyPolicy(ctx, vmState, kvvm, kvvmi, true, info)
			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(expected))
		},
		// The reason left with the pod: a poweroff from inside is possible, so the machine stays stopped.
		Entry("pod gone with the shutdown reason", false, powerstate.ShutdownInfo{}, Stop),
		Entry("pod not completed yet", true, powerstate.ShutdownInfo{}, Nothing),
		Entry("guest poweroff", true, powerstate.ShutdownInfo{PodCompleted: true, Reason: powerstate.GuestShutdownReason}, Stop),
		Entry("guest reboot", true, powerstate.ShutdownInfo{PodCompleted: true, Reason: powerstate.GuestResetReason}, Restart),
		Entry("guest stopped, no reason and the pod not deleted", true, powerstate.ShutdownInfo{PodCompleted: true}, Stop),
	)

	// A deleted or evicted pod shuts the guest down through ACPI, and the guest reports
	// guest-shutdown as for a poweroff from inside. Only the pod deletion tells it was not manual.
	It("restarts a machine whose pod is being deleted although the guest reports guest-shutdown", func() {
		kvvmi.Status.Phase = virtv1.Succeeded
		vmPod.DeletionTimestamp = ptr.To(metav1.Now())
		vmPod.Finalizers = []string{"test"}

		h, vmState := newHandler(true)

		action, err := h.handleAlwaysOnUnlessStoppedManuallyPolicy(ctx, vmState, kvvm, kvvmi, true,
			powerstate.ShutdownInfo{PodCompleted: true, Reason: powerstate.GuestShutdownReason})
		Expect(err).NotTo(HaveOccurred())
		Expect(action).To(Equal(Restart))
	})

	It("tells that the reason is unknown when the pod is gone", func() {
		kvvmi.Status.Phase = virtv1.Succeeded

		h, vmState := newHandler(false)

		action, err := h.handleAlwaysOnUnlessStoppedManuallyPolicy(ctx, vmState, kvvm, kvvmi, true, powerstate.ShutdownInfo{})
		Expect(err).NotTo(HaveOccurred())
		Expect(action).To(Equal(Stop))
		Expect(stopMessages).To(ConsistOf(stoppedForUnknownReasonMessage))
	})

	DescribeTable("stop event names who stopped the machine",
		func(reason powerstate.GuestSignalReason, podDeleting bool, expected string) {
			kvvmi.Status.Phase = virtv1.Succeeded

			if podDeleting {
				vmPod.DeletionTimestamp = ptr.To(metav1.Now())
				vmPod.Finalizers = []string{"test"}
			}

			h, vmState := newHandler(true)

			info := powerstate.ShutdownInfo{PodCompleted: true, Reason: reason, Pod: *vmPod}
			Expect(h.handleManualPolicy(ctx, vmState, kvvm, kvvmi, true, info)).To(Equal(Stop))
			Expect(stopMessages).To(ConsistOf(expected))
		},
		Entry("guest poweroff", powerstate.GuestShutdownReason, false, "Stop initiated from inside the guest VirtualMachine"),
		Entry("pod terminated outside the guest", powerstate.GuestSignalReason(""), false, "The VirtualMachine was stopped from outside the guest OS."),
		Entry("pod deleted, the guest reports guest-shutdown", powerstate.GuestShutdownReason, true, "The VirtualMachine was stopped from outside the guest OS."),
	)
})
