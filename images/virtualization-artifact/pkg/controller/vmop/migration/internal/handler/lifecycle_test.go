/*
Copyright 2025 Flant JSC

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
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/component-base/featuregate"
	"k8s.io/utils/ptr"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vmbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vm"
	vmbdabuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vmbda"
	vmopbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vmop"
	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/common/testutil"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/reconciler"
	migrationprogress "github.com/deckhouse/virtualization-controller/pkg/controller/vmop/migration/internal/progress"
	"github.com/deckhouse/virtualization-controller/pkg/controller/vmop/migration/internal/service"
	genericservice "github.com/deckhouse/virtualization-controller/pkg/controller/vmop/service"
	"github.com/deckhouse/virtualization-controller/pkg/eventrecord"
	"github.com/deckhouse/virtualization-controller/pkg/featuregates"
	coordinationv1alpha1 "github.com/deckhouse/virtualization/api/coordination/v1alpha1"
	"github.com/deckhouse/virtualization/api/coordination/v1alpha1/vmaccondition"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vdcondition"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmopcondition"
)

type progressStrategyStub struct {
	value           int32
	isNotConverging bool
	forgotten       []types.UID
}

func (s *progressStrategyStub) SyncProgress(_ migrationprogress.Record) int32 {
	return s.value
}

func (s *progressStrategyStub) IsNotConverging(_ migrationprogress.Record) bool {
	return s.isNotConverging
}

func (s *progressStrategyStub) Forget(uid types.UID) {
	s.forgotten = append(s.forgotten, uid)
}

var _ = Describe("LifecycleHandler", func() {
	const (
		name      = "test"
		namespace = "default"
	)

	var (
		ctx          context.Context
		fakeClient   client.WithWatch
		srv          *reconciler.Resource[*v1alpha2.VirtualMachineOperation, v1alpha2.VirtualMachineOperationStatus]
		recorderMock *eventrecord.EventRecorderLoggerMock
	)

	BeforeEach(func() {
		ctx = testutil.ContextBackgroundWithNoOpLogger()
		recorderMock = &eventrecord.EventRecorderLoggerMock{
			EventFunc:  func(_ client.Object, _, _, _ string) {},
			EventfFunc: func(_ client.Object, _, _, _ string, _ ...interface{}) {},
		}
		recorderMock.WithLoggingFunc = func(logger eventrecord.InfoLogger) eventrecord.EventRecorderLogger {
			return recorderMock
		}
	})

	newVMOPEvictPending := func(opts ...vmopbuilder.Option) *v1alpha2.VirtualMachineOperation {
		options := []vmopbuilder.Option{
			vmopbuilder.WithName(name),
			vmopbuilder.WithNamespace(namespace),
			vmopbuilder.WithType(v1alpha2.VMOPTypeEvict),
			vmopbuilder.WithVirtualMachine(name),
		}
		options = append(options, opts...)
		vmop := vmopbuilder.New(options...)
		vmop.Status.Phase = v1alpha2.VMOPPhasePending

		return vmop
	}

	newVM := func(vmPolicy v1alpha2.LiveMigrationPolicy) *v1alpha2.VirtualMachine {
		vm := vmbuilder.NewEmpty(name, namespace)
		vm.Spec.LiveMigrationPolicy = vmPolicy
		vm.Spec.RunPolicy = v1alpha2.AlwaysOnPolicy
		vm.Status.Phase = v1alpha2.MachineRunning
		vm.Status.Conditions = []metav1.Condition{
			{
				Type:   vmcondition.TypeMigratable.String(),
				Status: metav1.ConditionTrue,
			},
		}

		return vm
	}

	newVMOPMigrate := func(opts ...vmopbuilder.Option) *v1alpha2.VirtualMachineOperation {
		options := []vmopbuilder.Option{
			vmopbuilder.WithName(name),
			vmopbuilder.WithNamespace(namespace),
			vmopbuilder.WithType(v1alpha2.VMOPTypeMigrate),
			vmopbuilder.WithVirtualMachine(name),
		}
		options = append(options, opts...)
		vmop := vmopbuilder.New(options...)

		return vmop
	}

	It("leaves a move to a peer cluster to the peer handler", func() {
		vmop := newVMOPMigrate()
		vmop.Spec.Migrate = &v1alpha2.VirtualMachineOperationMigrateSpec{ProjectPeerName: "cluster-b"}
		vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)

		fakeClient, srv = setupEnvironment(vmop, vm)
		migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
		base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)

		h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")
		_, err := h.Handle(ctx, srv.Changed())
		Expect(err).NotTo(HaveOccurred())

		Expect(srv.Changed().Status.Phase).To(BeEmpty(), "the lifecycle handler must not drive a move to a peer")

		var migrations virtv1.VirtualMachineInstanceMigrationList
		Expect(fakeClient.List(ctx, &migrations)).To(Succeed())
		Expect(migrations.Items).To(BeEmpty(), "no migration within this cluster for a move to a peer")
	})

	DescribeTable("Evict operation for migration policy", func(vmop *v1alpha2.VirtualMachineOperation, vmPolicy v1alpha2.LiveMigrationPolicy, expectedPhase v1alpha2.VMOPPhase) {
		vm := newVM(vmPolicy)

		fakeClient, srv = setupEnvironment(vmop, vm)
		migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
		base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)

		h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")
		_, err := h.Handle(ctx, srv.Changed())
		Expect(err).NotTo(HaveOccurred())

		Expect(srv.Changed().Status.Phase).To(Equal(expectedPhase), "should updated status phase, conditions: %+v", srv.Changed().Status.Conditions)
	},
		// AlwaysSafe cases.
		Entry("is ok for AlwaysSafe and force=nil",
			newVMOPEvictPending(),
			v1alpha2.AlwaysSafeMigrationPolicy,
			v1alpha2.VMOPPhasePending,
		),
		Entry("is ok for AlwaysSafe and force=false",
			newVMOPEvictPending(vmopbuilder.WithForce(ptr.To(false))),
			v1alpha2.AlwaysSafeMigrationPolicy,
			v1alpha2.VMOPPhasePending,
		),
		Entry("should become Failed for AlwaysSafe and force=true",
			newVMOPEvictPending(vmopbuilder.WithForce(ptr.To(true))),
			v1alpha2.AlwaysSafeMigrationPolicy,
			v1alpha2.VMOPPhaseFailed,
		),

		// PreferSafe cases.
		Entry("is ok for PreferSafe and force=nil",
			newVMOPEvictPending(),
			v1alpha2.PreferSafeMigrationPolicy,
			v1alpha2.VMOPPhasePending,
		),
		Entry("is ok for PreferSafe and force=false",
			newVMOPEvictPending(vmopbuilder.WithForce(ptr.To(false))),
			v1alpha2.PreferSafeMigrationPolicy,
			v1alpha2.VMOPPhasePending,
		),
		Entry("is ok for PreferSafe and force=true",
			newVMOPEvictPending(vmopbuilder.WithForce(ptr.To(true))),
			v1alpha2.PreferSafeMigrationPolicy,
			v1alpha2.VMOPPhasePending,
		),

		// AlwaysForced cases.
		Entry("is ok for AlwaysForced and force=nil",
			newVMOPEvictPending(),
			v1alpha2.AlwaysForcedMigrationPolicy,
			v1alpha2.VMOPPhasePending,
		),
		Entry("should become Failed for AlwaysForced and force=false",
			newVMOPEvictPending(vmopbuilder.WithForce(ptr.To(false))),
			v1alpha2.AlwaysForcedMigrationPolicy,
			v1alpha2.VMOPPhaseFailed,
		),
		Entry("is ok for AlwaysForced and force=true",
			newVMOPEvictPending(vmopbuilder.WithForce(ptr.To(true))),
			v1alpha2.AlwaysForcedMigrationPolicy,
			v1alpha2.VMOPPhasePending,
		),

		// PreferForced cases.
		Entry("is ok for PreferForced and force=nil",
			newVMOPEvictPending(),
			v1alpha2.PreferForcedMigrationPolicy,
			v1alpha2.VMOPPhasePending,
		),
		Entry("is ok for PreferForced and force=false",
			newVMOPEvictPending(vmopbuilder.WithForce(ptr.To(false))),
			v1alpha2.PreferForcedMigrationPolicy,
			v1alpha2.VMOPPhasePending,
		),
		Entry("is ok for PreferForced and force=true",
			newVMOPEvictPending(vmopbuilder.WithForce(ptr.To(true))),
			v1alpha2.PreferForcedMigrationPolicy,
			v1alpha2.VMOPPhasePending,
		),
	)

	It("should keep migration scheduling in progress after migration starts", func() {
		vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
		vm.Status.Conditions = []metav1.Condition{{
			Type:   string(vmcondition.TypeMigrating),
			Reason: string(vmcondition.ReasonReadyToMigrate),
		}}
		vmop := newVMOPMigrate()
		vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress

		mig := &virtv1.VirtualMachineInstanceMigration{}
		mig.Namespace = namespace
		mig.Name = fmt.Sprintf("vmop-%s", vmop.Name)
		mig.Status.Phase = virtv1.MigrationScheduling
		mig.OwnerReferences = []metav1.OwnerReference{{
			Kind:       "VirtualMachineOperation",
			Name:       vmop.Name,
			UID:        vmop.UID,
			Controller: ptr.To(true),
		}}
		mig.Spec.VMIName = name

		fakeClient, srv = setupEnvironment(vmop, vm, mig)
		migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
		base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)

		h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")
		_, err := h.Handle(ctx, srv.Changed())
		Expect(err).NotTo(HaveOccurred())

		Expect(srv.Changed().Status.Phase).To(Equal(v1alpha2.VMOPPhaseInProgress))
		Expect(srv.Changed().Status.Progress).To(Equal("2%"))
		completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
		Expect(found).To(BeTrue())
		Expect(completed.Reason).To(Equal(vmopcondition.ReasonTargetScheduling.String()))
	})

	waitingVMOP := func(age time.Duration) *v1alpha2.VirtualMachineOperation {
		vmop := newVMOPMigrate()
		vmop.Status.Phase = v1alpha2.VMOPPhasePending
		vmop.Status.Conditions = []metav1.Condition{{
			Type:               vmopcondition.TypeCompleted.String(),
			Status:             metav1.ConditionFalse,
			Reason:             vmopcondition.ReasonWaitingForVirtualMachineToBeReadyToMigrate.String(),
			LastTransitionTime: metav1.NewTime(time.Now().Add(-age)),
		}}

		return vmop
	}

	It("fails a migration that waited past the timeout for the VM to be ready", func() {
		h := LifecycleHandler{recorder: recorderMock}
		vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)
		vmop := waitingVMOP(waitForVMReadyToMigrateTimeout + time.Minute)

		Expect(h.canExecute(vmop, vm)).To(BeFalse())
		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
		completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
		Expect(completed.Reason).To(Equal(vmopcondition.ReasonOperationFailed.String()))
	})

	It("keeps a migration pending while within the ready-to-migrate timeout", func() {
		h := LifecycleHandler{recorder: recorderMock}
		vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)
		vmop := waitingVMOP(time.Minute)

		Expect(h.canExecute(vmop, vm)).To(BeFalse())
		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
	})

	DescribeTable("TargetMigration", func(vmPolicy v1alpha2.LiveMigrationPolicy, nodeSelector map[string]string, targetMigrationEnabled bool) {
		vm := newVM(vmPolicy)
		vm.Status.Conditions = []metav1.Condition{
			{
				Type:   string(vmcondition.TypeMigrating),
				Reason: string(vmcondition.ReasonReadyToMigrate),
			},
		}
		vmop := newVMOPMigrate(vmopbuilder.WithVMOPMigrateNodeSelector(nodeSelector))

		fakeClient, err := testutil.NewFakeClientWithObjects(vmop, vm)
		Expect(err).NotTo(HaveOccurred())

		var (
			featureGate featuregate.FeatureGate
			setFromMap  featuregates.SetFromMapFunc
		)
		if targetMigrationEnabled {
			featureGate, setFromMap, _ = featuregates.NewUnlocked()
			_ = setFromMap(map[string]bool{
				string(featuregates.TargetMigration): true,
			})
		} else {
			featureGate = featuregates.Default()
		}

		migrationService := service.NewMigrationService(fakeClient, featureGate)
		base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)

		h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")
		_, err = h.Handle(ctx, vmop)

		if targetMigrationEnabled {
			Expect(err).NotTo(HaveOccurred())

			vmim := &virtv1.VirtualMachineInstanceMigration{}
			err = fakeClient.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: fmt.Sprintf("vmop-%s", vmop.Name)}, vmim)
			Expect(err).NotTo(HaveOccurred())

			for k, v := range nodeSelector {
				Expect(vmim.Spec.AddedNodeSelector).To(HaveKeyWithValue(k, v))
			}
		} else {
			Expect(err).NotTo(HaveOccurred())
			Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
		}
	},
		Entry(
			"VMIM must have an AddedNodeSelector which is equal to the NodeSelector from VMOP.",
			v1alpha2.PreferSafeMigrationPolicy, // vmPolicy
			map[string]string{"key": "value"},  // nodeSelector
			true,                               // targetMigrationEnabled
		),
		Entry(
			"VMOP should fail with a locked feature error.",
			v1alpha2.PreferSafeMigrationPolicy, // vmPolicy
			map[string]string{"key": "value"},  // nodeSelector
			false,                              // targetMigrationEnabled
		),
	)

	Describe("migration progress integration", func() {
		It("should return generic failed reason for nil migration", func() {
			h := LifecycleHandler{}

			Expect(h.getFailedReason(nil)).To(Equal(vmopcondition.ReasonFailed))
		})

		It("should forget progress for terminating vmop", func() {
			stub := &progressStrategyStub{}
			vmop := newVMOPMigrate()
			now := metav1.Now()
			vmop.DeletionTimestamp = &now
			h := LifecycleHandler{progressStrategy: stub}

			_, err := h.Handle(ctx, vmop)
			Expect(err).NotTo(HaveOccurred())
			Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseTerminating))
			Expect(stub.forgotten).To(Equal([]types.UID{vmop.UID}))
		})

		It("should forget progress for finished vmop", func() {
			stub := &progressStrategyStub{}
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseCompleted
			h := LifecycleHandler{progressStrategy: stub}

			_, err := h.Handle(ctx, vmop)
			Expect(err).NotTo(HaveOccurred())
			Expect(stub.forgotten).To(Equal([]types.UID{vmop.UID}))
		})

		DescribeTable("should detect failed reason", func(mig *virtv1.VirtualMachineInstanceMigration, expected vmopcondition.ReasonCompleted) {
			h := LifecycleHandler{}
			Expect(h.getFailedReason(mig)).To(Equal(expected))
		},
			Entry("aborted by request",
				&virtv1.VirtualMachineInstanceMigration{Status: virtv1.VirtualMachineInstanceMigrationStatus{MigrationState: &virtv1.VirtualMachineInstanceMigrationState{AbortRequested: true}}},
				vmopcondition.ReasonAborted,
			),
			Entry("aborted with succeeded status",
				&virtv1.VirtualMachineInstanceMigration{Status: virtv1.VirtualMachineInstanceMigrationStatus{MigrationState: &virtv1.VirtualMachineInstanceMigrationState{AbortStatus: virtv1.MigrationAbortSucceeded}}},
				vmopcondition.ReasonAborted,
			),
			Entry("not converging from failure reason",
				&virtv1.VirtualMachineInstanceMigration{Status: virtv1.VirtualMachineInstanceMigrationStatus{MigrationState: &virtv1.VirtualMachineInstanceMigrationState{FailureReason: "no progress during convergence"}}},
				vmopcondition.ReasonNotConverging,
			),
			Entry("target unschedulable from condition",
				&virtv1.VirtualMachineInstanceMigration{Status: virtv1.VirtualMachineInstanceMigrationStatus{Conditions: []virtv1.VirtualMachineInstanceMigrationCondition{{Type: virtv1.VirtualMachineInstanceMigrationFailed, Reason: "Unschedulable", Message: "pod is unschedulable"}}}},
				vmopcondition.ReasonTargetUnschedulable,
			),
			Entry("target disk error from condition",
				&virtv1.VirtualMachineInstanceMigration{Status: virtv1.VirtualMachineInstanceMigrationStatus{Conditions: []virtv1.VirtualMachineInstanceMigrationCondition{{Type: virtv1.VirtualMachineInstanceMigrationFailed, Reason: "VolumeAttach", Message: "csi volume attach failed"}}}},
				vmopcondition.ReasonTargetDiskError,
			),
			Entry("corrupted block device state from failure reason",
				&virtv1.VirtualMachineInstanceMigration{Status: virtv1.VirtualMachineInstanceMigrationStatus{MigrationState: &virtv1.VirtualMachineInstanceMigrationState{FailureReason: "unable to execute QEMU command 'query-named-block-nodes': Block device libvirt-3-format is ejected"}}},
				vmopcondition.ReasonBlockDeviceStateCorrupted,
			),
			Entry("corrupted block device state from condition",
				&virtv1.VirtualMachineInstanceMigration{Status: virtv1.VirtualMachineInstanceMigrationStatus{Conditions: []virtv1.VirtualMachineInstanceMigrationCondition{{Type: virtv1.VirtualMachineInstanceMigrationFailed, Reason: "MigrationFailed", Message: "Block device libvirt-3-format is ejected"}}}},
				vmopcondition.ReasonBlockDeviceStateCorrupted,
			),
			Entry("generic failed reason",
				&virtv1.VirtualMachineInstanceMigration{},
				vmopcondition.ReasonFailed,
			),
		)

		It("should name the kernel of the target node for an incompatible target", func() {
			h := LifecycleHandler{}
			mig := &virtv1.VirtualMachineInstanceMigration{Status: virtv1.VirtualMachineInstanceMigrationStatus{MigrationState: &virtv1.VirtualMachineInstanceMigrationState{FailureReason: "internal error: QEMU unexpectedly closed the monitor: qemu-system-x86_64: Features 0x130afffaf unsupported. Allowed features: 0x179bfffef; load of migration failed: error while loading state for instance 0x0 of device '0000:00:02.0:00.0/virtio-net'"}}}
			Expect(h.getFailedReason(mig)).To(Equal(vmopcondition.ReasonFailed))
			msg := h.getFailedMessage(vmopcondition.ReasonFailed, mig)
			Expect(msg).To(ContainSubstring("older Linux kernel"))
			Expect(msg).To(ContainSubstring("Allowed features"))
		})

		It("should recommend a restart for the corrupted block device state", func() {
			h := LifecycleHandler{}
			msg := h.getFailedMessage(vmopcondition.ReasonBlockDeviceStateCorrupted, nil)
			Expect(msg).To(ContainSubstring("restart the VirtualMachine"))
		})

		DescribeTable("should tell which concurrency limit blocks a pending migration", func(condReason, expectedMsg string) {
			mig := newSimpleMigration("vmop-test", name)
			mig.Status.Phase = virtv1.MigrationPending
			mig.Status.Conditions = []virtv1.VirtualMachineInstanceMigrationCondition{{
				Type:   virtv1.VirtualMachineInstanceMigrationConcurrencyLimitReached,
				Status: corev1.ConditionTrue,
				Reason: condReason,
			}}

			fakeClient, err := testutil.NewFakeClientWithObjects(mig)
			Expect(err).NotTo(HaveOccurred())

			h := LifecycleHandler{client: fakeClient}
			reason, msg, err := h.getInProgressReasonAndMessage(ctx, mig)
			Expect(err).NotTo(HaveOccurred())
			Expect(reason).To(Equal(vmopcondition.ReasonMigrationPending))
			Expect(msg).To(Equal(expectedMsg))
		},
			Entry("cluster limit", virtv1.VirtualMachineInstanceMigrationConcurrencyLimitReachedReasonCluster, messageClusterMigrationLimitReached),
			Entry("outbound node limit", virtv1.VirtualMachineInstanceMigrationConcurrencyLimitReachedReasonOutboundNode, messageOutboundNodeMigrationLimitReached),
			Entry("unknown reason falls back to a generic slot wait", "SomethingElse", messageMigrationLimitReached),
		)

		It("should name the source node when the outbound limit blocks a pending migration", func() {
			mig := newSimpleMigration("vmop-test", name)
			mig.Status.Phase = virtv1.MigrationPending
			mig.Status.Conditions = []virtv1.VirtualMachineInstanceMigrationCondition{{
				Type:   virtv1.VirtualMachineInstanceMigrationConcurrencyLimitReached,
				Status: corev1.ConditionTrue,
				Reason: virtv1.VirtualMachineInstanceMigrationConcurrencyLimitReachedReasonOutboundNode,
			}}

			kvvmi := &virtv1.VirtualMachineInstance{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
				Status:     virtv1.VirtualMachineInstanceStatus{NodeName: "node-b"},
			}

			fakeClient, err := testutil.NewFakeClientWithObjects(mig, kvvmi)
			Expect(err).NotTo(HaveOccurred())

			h := LifecycleHandler{client: fakeClient}
			reason, msg, err := h.getInProgressReasonAndMessage(ctx, mig)
			Expect(err).NotTo(HaveOccurred())
			Expect(reason).To(Equal(vmopcondition.ReasonMigrationPending))
			Expect(msg).To(Equal(fmt.Sprintf(messageOutboundNodeMigrationLimitReachedFmt, "node-b")))
		})

		DescribeTable("should report a queue wait for a prepared migration waiting for an active slot", func(condReason, expectedMsg string) {
			mig := newSimpleMigration("vmop-test", name)
			mig.UID = "migration-uid"
			mig.Status.Phase = virtv1.MigrationTargetReady
			mig.Status.Conditions = []virtv1.VirtualMachineInstanceMigrationCondition{{
				Type:   virtv1.VirtualMachineInstanceMigrationConcurrencyLimitReached,
				Status: corev1.ConditionTrue,
				Reason: condReason,
			}}

			kvvmi := &virtv1.VirtualMachineInstance{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
				Status: virtv1.VirtualMachineInstanceStatus{MigrationState: &virtv1.VirtualMachineInstanceMigrationState{
					MigrationUID: mig.UID,
					SourceNode:   "node-a",
					TargetNode:   "node-b",
				}},
			}

			fakeClient, err := testutil.NewFakeClientWithObjects(mig, kvvmi)
			Expect(err).NotTo(HaveOccurred())

			h := LifecycleHandler{client: fakeClient}
			reason, msg, err := h.getInProgressReasonAndMessage(ctx, mig)
			Expect(err).NotTo(HaveOccurred())
			Expect(reason).To(Equal(vmopcondition.ReasonWaitingForSyncSlot))
			Expect(msg).To(Equal(expectedMsg))
		},
			Entry("outgoing slot of the source", reasonActiveOutboundNodeMigrationLimitReached, fmt.Sprintf(messageActiveOutboundSlotFmt, "node-a")),
			Entry("incoming slot of the target", reasonActiveInboundNodeMigrationLimitReached, fmt.Sprintf(messageActiveInboundSlotFmt, "node-b")),
			Entry("shared budget of a node", reasonActiveNodeMigrationLimitReached, fmt.Sprintf(messageActiveNodeSlotFmt, "node-a", "node-b")),
			Entry("cluster limit", reasonActiveClusterMigrationLimitReached, messageActiveClusterSlot),
		)

		It("should report syncing for a prepared migration without an active slot wait", func() {
			mig := newSimpleMigration("vmop-test", name)
			mig.Status.Phase = virtv1.MigrationTargetReady

			fakeClient, err := testutil.NewFakeClientWithObjects(mig)
			Expect(err).NotTo(HaveOccurred())

			h := LifecycleHandler{client: fakeClient}
			reason, _, err := h.getInProgressReasonAndMessage(ctx, mig)
			Expect(err).NotTo(HaveOccurred())
			Expect(reason).To(Equal(vmopcondition.ReasonSyncing))
		})

		DescribeTable("should build in-progress reason and message", func(
			phase virtv1.VirtualMachineInstanceMigrationPhase,
			state *virtv1.VirtualMachineInstanceMigrationState,
			pod *corev1.Pod,
			expectedReason vmopcondition.ReasonCompleted,
		) {
			mig := newSimpleMigration("vmop-test", name)
			mig.UID = "migration-uid"
			mig.Status.Phase = phase
			mig.Status.MigrationState = state

			objects := []client.Object{mig}
			if pod != nil {
				objects = append(objects, pod)
			}

			fakeClient, err := testutil.NewFakeClientWithObjects(objects...)
			Expect(err).NotTo(HaveOccurred())

			h := LifecycleHandler{client: fakeClient}
			reason, _, err := h.getInProgressReasonAndMessage(ctx, mig)
			Expect(err).NotTo(HaveOccurred())
			Expect(reason).To(Equal(expectedReason))
		},
			Entry("phase unset means migration pending",
				virtv1.MigrationPhaseUnset,
				nil,
				nil,
				vmopcondition.ReasonMigrationPending,
			),
			Entry("scheduled means target preparing",
				virtv1.MigrationScheduled,
				nil,
				nil,
				vmopcondition.ReasonTargetPreparing,
			),
			Entry("running means syncing",
				virtv1.MigrationRunning,
				nil,
				nil,
				vmopcondition.ReasonSyncing,
			),
			Entry("unschedulable pod has priority",
				virtv1.MigrationScheduling,
				nil,
				&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: namespace,
						Name:      "target-pod",
						Labels: map[string]string{
							virtv1.AppLabel:          "virt-launcher",
							virtv1.MigrationJobLabel: "migration-uid",
						},
					},
					Status: corev1.PodStatus{
						Phase: corev1.PodPending,
						Conditions: []corev1.PodCondition{{
							Type:   corev1.PodScheduled,
							Status: corev1.ConditionFalse,
							Reason: corev1.PodReasonUnschedulable,
						}},
					},
				},
				vmopcondition.ReasonTargetUnschedulable,
			),
			Entry("target resumed after domain ready timestamp",
				virtv1.MigrationRunning,
				&virtv1.VirtualMachineInstanceMigrationState{TargetNodeDomainReadyTimestamp: &metav1.Time{Time: time.Now()}},
				nil,
				vmopcondition.ReasonTargetResumed,
			),
			Entry("source suspended after completed flag",
				virtv1.MigrationRunning,
				&virtv1.VirtualMachineInstanceMigrationState{Completed: true},
				nil,
				vmopcondition.ReasonSourceSuspended,
			),
		)

		DescribeTable("should map progress by reason", func(reason vmopcondition.ReasonCompleted, initial string, expected int32) {
			h := LifecycleHandler{progressStrategy: &progressStrategyStub{value: 55}}
			vmop := &v1alpha2.VirtualMachineOperation{Status: v1alpha2.VirtualMachineOperationStatus{Progress: initial}}
			mig := &virtv1.VirtualMachineInstanceMigration{}

			Expect(h.calculateMigrationProgress(vmop, mig, reason)).To(Equal(expected))
		},
			Entry("migration pending", vmopcondition.ReasonMigrationPending, nil, int32(0)),
			Entry("target scheduling", vmopcondition.ReasonTargetScheduling, nil, int32(2)),
			Entry("target unschedulable", vmopcondition.ReasonTargetUnschedulable, nil, int32(2)),
			Entry("target preparing", vmopcondition.ReasonTargetPreparing, nil, int32(3)),
			Entry("target disk error", vmopcondition.ReasonTargetDiskError, nil, int32(3)),
			Entry("syncing delegates to strategy", vmopcondition.ReasonSyncing, nil, int32(55)),
			Entry("source suspended", vmopcondition.ReasonSourceSuspended, nil, int32(91)),
			Entry("target resumed", vmopcondition.ReasonTargetResumed, nil, int32(92)),
			Entry("migration completed", vmopcondition.ReasonMigrationCompleted, nil, int32(100)),
			Entry("unknown keeps existing progress", vmopcondition.ReasonFailed, "44%", int32(44)),
		)

		It("should set syncing progress inside [10,90] for running migration", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
			vmop.Status.Progress = "10%"

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationRunning
			mig.Status.MigrationState = &virtv1.VirtualMachineInstanceMigrationState{
				StartTimestamp: &metav1.Time{Time: time.Now().Add(-2 * time.Minute)},
			}

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Phase).To(Equal(v1alpha2.VMOPPhaseInProgress))
			Expect(srv.Changed().Status.Progress).NotTo(BeEmpty())
			Expect(migrationprogress.ParsePercent(srv.Changed().Status.Progress)).To(BeNumerically(">=", migrationprogress.SyncRangeMin))
			Expect(migrationprogress.ParsePercent(srv.Changed().Status.Progress)).To(BeNumerically("<=", migrationprogress.SyncRangeMax))

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonSyncing.String()))
		})

		It("should set pending phase and progress to 2 for scheduling migration", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationScheduling

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Phase).To(Equal(v1alpha2.VMOPPhaseInProgress))
			Expect(srv.Changed().Status.Progress).To(Equal("2%"))
		})

		It("should set migration pending reason and zero progress before scheduling starts", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationPending

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
			Expect(srv.Changed().Status.Progress).To(Equal("0%"))
			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonMigrationPending.String()))
		})

		It("should set aborted reason and preserve progress for failed migration", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
			vmop.Status.Progress = "55%"

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationFailed
			mig.Status.MigrationState = &virtv1.VirtualMachineInstanceMigrationState{AbortRequested: true}

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
			Expect(srv.Changed().Status.Progress).To(Equal("55%"))

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonAborted.String()))
		})

		// The events are the only place an operator watching the machine sees why the migration
		// failed: the warning of KubeVirt next to them names the shutdown of the target pod,
		// which is the consequence of the placement deadline rather than its cause.
		It("names the cause in the event of a failed migration", func() {
			var events []string

			recorderMock.EventFunc = func(_ client.Object, _, _, message string) {
				events = append(events, message)
			}

			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationFailed
			mig.Status.Conditions = []virtv1.VirtualMachineInstanceMigrationCondition{{
				Type:    virtv1.VirtualMachineInstanceMigrationFailed,
				Reason:  "Unschedulable",
				Message: "pod is unschedulable",
			}}

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Message).ToNot(BeEmpty())
			Expect(events).To(ContainElement(completed.Message))
			Expect(events).ToNot(ContainElement("The VirtualMachineOperation failed."))
		})

		// The reason reaches the condition about a minute after the start, while the events stay
		// silent until the target pod is dropped minutes later. Until then a freed or uncordoned
		// node still lets the migration through, so the warning has to arrive with the answer.
		It("warns once when the target turns out to be unschedulable", func() {
			var events []string

			recorderMock.EventFunc = func(_ client.Object, _, _, message string) {
				events = append(events, message)
			}

			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationScheduling
			mig.UID = "migration-uid"

			targetPod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: namespace,
					Name:      "target-pod",
					Labels: map[string]string{
						virtv1.AppLabel:          "virt-launcher",
						virtv1.MigrationJobLabel: "migration-uid",
					},
				},
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					Conditions: []corev1.PodCondition{{
						Type:   corev1.PodScheduled,
						Status: corev1.ConditionFalse,
						Reason: corev1.PodReasonUnschedulable,
					}},
				},
			}

			fakeClient, srv = setupEnvironment(vmop, vm, mig, targetPod)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonTargetUnschedulable.String()))
			Expect(events).To(HaveLen(1))
			Expect(events[0]).To(ContainSubstring("No node can accept this VirtualMachine yet"))

			// The next reconcile finds the same reason already reported and stays silent: one
			// warning per operation, not one per cycle.
			events = nil
			_, err = h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(events).To(BeEmpty())
		})

		It("should set progress to 100 for succeeded migration", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationSucceeded

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Phase).To(Equal(v1alpha2.VMOPPhaseCompleted))
			Expect(srv.Changed().Status.Progress).To(Equal("100%"))
		})

		DescribeTable("should explain why migration is not converging", func(enabled *bool, throttle *uint32, message string) {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
			vmop.Status.Progress = "50%"

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationRunning
			mig.Status.MigrationState = &virtv1.VirtualMachineInstanceMigrationState{
				StartTimestamp: &metav1.Time{Time: time.Now().Add(-2 * time.Minute)},
				VMIMConfigurationOptions: &virtv1.VMIMConfigurationOptions{
					AllowAutoConverge: enabled,
				},
				TransferStatus: &virtv1.VirtualMachineInstanceMigrationTransferStatus{
					AutoConvergeThrottle: throttle,
				},
			}

			stub := &progressStrategyStub{value: 50, isNotConverging: true}

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")
			h.progressStrategy = stub

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Phase).To(Equal(v1alpha2.VMOPPhaseInProgress))

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonNotConverging.String()))
			Expect(completed.Message).To(Equal(message))
		},
			Entry("without throttle data", nil, nil, "Migration is not converging. The amount of data left to transfer is not decreasing."),
			Entry("with AutoConverge disabled", ptr.To(false), ptr.To(uint32(0)), "Migration is not converging. The amount of data left to transfer is not decreasing."),
			Entry("with AutoConverge enabled but no throttle data", ptr.To(true), nil, "Migration is not converging. The amount of data left to transfer is not decreasing."),
			Entry("below maximum CPU throttling", ptr.To(true), ptr.To(uint32(50)), "Migration is not converging. The amount of data left to transfer is not decreasing."),
			Entry("at maximum CPU throttling", ptr.To(true), ptr.To(uint32(99)), "Migration is not converging. The amount of data left to transfer is not decreasing even at maximum CPU throttling."),
		)

		It("should stay Syncing when strategy does not detect stall", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
			vmop.Status.Progress = "30%"

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationRunning
			mig.Status.MigrationState = &virtv1.VirtualMachineInstanceMigrationState{
				StartTimestamp: &metav1.Time{Time: time.Now().Add(-1 * time.Minute)},
			}

			stub := &progressStrategyStub{value: 30, isNotConverging: false}

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")
			h.progressStrategy = stub

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonSyncing.String()))
		})

		It("should include migration transfer details in syncing message", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
			processed := uint64(3529 * 1024 * 1024)
			remaining := uint64(12049 * 1024 * 1024)
			total := uint64(16405 * 1024 * 1024)
			iteration := uint32(1)
			throttle := uint32(0)

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationRunning
			mig.Status.MigrationState = &virtv1.VirtualMachineInstanceMigrationState{
				StartTimestamp: &metav1.Time{Time: time.Now().Add(-30 * time.Second)},
				MigrationUID:   types.UID("7d38a63b-ffa9-4d56-a924-6017f5832110"),
				TransferStatus: &virtv1.VirtualMachineInstanceMigrationTransferStatus{
					DataProcessedBytes:   &processed,
					DataRemainingBytes:   &remaining,
					DataTotalBytes:       &total,
					Iteration:            &iteration,
					AutoConvergeThrottle: &throttle,
				},
			}

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")
			h.progressStrategy = &progressStrategyStub{value: 30}

			result, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(result.RequeueAfter).To(Equal(10 * time.Second))

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Message).NotTo(ContainSubstring("Migration info for 7d38a63b-ffa9-4d56-a924-6017f5832110:"))
			Expect(completed.Message).To(ContainSubstring("Source and target are being synchronized. TimeElapsed:30s"))
			Expect(completed.Message).To(ContainSubstring("DataProcessed:3529MiB DataRemaining:12049MiB DataTotal:16405MiB"))
			Expect(completed.Message).To(ContainSubstring("Iteration:1 AutoConvergeThrottleSet:true AutoConvergeThrottle:0"))
		})

		It("should prefer Aborted over NotConverging for terminal reason", func() {
			h := LifecycleHandler{}
			mig := &virtv1.VirtualMachineInstanceMigration{
				Status: virtv1.VirtualMachineInstanceMigrationStatus{
					MigrationState: &virtv1.VirtualMachineInstanceMigrationState{
						AbortRequested: true,
						FailureReason:  "no progress during convergence",
					},
				},
			}
			Expect(h.getFailedReason(mig)).To(Equal(vmopcondition.ReasonAborted))
		})

		It("should set completed condition reason on success", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationSucceeded

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonMigrationCompleted.String()))
		})

		It("should use OperationFailed reason when migration is nil (mig==nil path)", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
			vmop.Status.Conditions = []metav1.Condition{
				{
					Type:   vmopcondition.TypeSignalSent.String(),
					Status: metav1.ConditionTrue,
					Reason: vmopcondition.ReasonSignalSentSuccess.String(),
				},
			}

			fakeClient, srv = setupEnvironment(vmop, vm)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonOperationFailed.String()))
		})

		It("should set target preparing progress (3) for scheduled migration", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationScheduled

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Progress).To(Equal("3%"))

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonTargetPreparing.String()))
		})

		It("should set target resumed progress (92) when domain ready timestamp is set", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationRunning
			mig.Status.MigrationState = &virtv1.VirtualMachineInstanceMigrationState{
				TargetNodeDomainReadyTimestamp: &metav1.Time{Time: time.Now()},
			}

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Progress).To(Equal("92%"))

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonTargetResumed.String()))
		})

		It("should set source suspended progress (91) when migration state completed flag is set", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationRunning
			mig.Status.MigrationState = &virtv1.VirtualMachineInstanceMigrationState{
				Completed:                      true,
				TargetNodeDomainReadyTimestamp: &metav1.Time{Time: time.Now()},
			}

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Progress).To(Equal("91%"))

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonSourceSuspended.String()))
		})

		It("should preserve NotConverging reason when migration fails with generic reason", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
			vmop.Status.Progress = "60%"
			vmop.Status.Conditions = []metav1.Condition{
				{
					Type:   vmopcondition.TypeSignalSent.String(),
					Status: metav1.ConditionTrue,
					Reason: vmopcondition.ReasonSignalSentSuccess.String(),
				},
				{
					Type:   vmopcondition.TypeCompleted.String(),
					Status: metav1.ConditionFalse,
					Reason: vmopcondition.ReasonNotConverging.String(),
				},
			}

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationFailed

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonNotConverging.String()))
		})

		It("should NOT preserve NotConverging when migration fails with specific reason (Aborted)", func() {
			vm := newVM(v1alpha2.PreferSafeMigrationPolicy)
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
			vmop.Status.Progress = "60%"
			vmop.Status.Conditions = []metav1.Condition{
				{
					Type:   vmopcondition.TypeSignalSent.String(),
					Status: metav1.ConditionTrue,
					Reason: vmopcondition.ReasonSignalSentSuccess.String(),
				},
				{
					Type:   vmopcondition.TypeCompleted.String(),
					Status: metav1.ConditionFalse,
					Reason: vmopcondition.ReasonNotConverging.String(),
				},
			}

			mig := newSimpleMigration(fmt.Sprintf("vmop-%s", vmop.Name), name)
			mig.Status.Phase = virtv1.MigrationFailed
			mig.Status.MigrationState = &virtv1.VirtualMachineInstanceMigrationState{
				AbortRequested: true,
			}

			fakeClient, srv = setupEnvironment(vmop, vm, mig)
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)
			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")

			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(srv.Changed().Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonAborted.String()))
		})

		It("should return generic unschedulable message for target pod condition", func() {
			mig := newSimpleMigration("vmop-test", name)
			mig.UID = "migration-uid"
			mig.Status.Phase = virtv1.MigrationScheduling

			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: namespace,
					Name:      "target-pod",
					Labels: map[string]string{
						virtv1.AppLabel:          "virt-launcher",
						virtv1.MigrationJobLabel: "migration-uid",
					},
				},
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					Conditions: []corev1.PodCondition{{
						Type:    corev1.PodScheduled,
						Status:  corev1.ConditionFalse,
						Reason:  corev1.PodReasonUnschedulable,
						Message: "0/3 nodes are available: 3 Insufficient memory.",
					}},
				},
			}

			fakeClient, err := testutil.NewFakeClientWithObjects(mig, pod)
			Expect(err).NotTo(HaveOccurred())

			h := LifecycleHandler{client: fakeClient}
			reason, msg, err := h.getInProgressReasonAndMessage(ctx, mig)
			Expect(err).NotTo(HaveOccurred())
			Expect(reason).To(Equal(vmopcondition.ReasonTargetUnschedulable))
			Expect(msg).To(Equal("Target pod \"default/target-pod\" is unschedulable"))
		})

		It("should return TargetDiskError when target pod has disk attach error", func() {
			mig := newSimpleMigration("vmop-test", name)
			mig.UID = "migration-uid"
			mig.Status.Phase = virtv1.MigrationPreparingTarget

			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: namespace,
					Name:      "target-pod",
					Labels: map[string]string{
						virtv1.AppLabel:          "virt-launcher",
						virtv1.MigrationJobLabel: "migration-uid",
					},
				},
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name:  "compute",
							State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
						},
					},
				},
			}
			event := &corev1.Event{
				ObjectMeta:     metav1.ObjectMeta{Namespace: namespace, Name: "disk-event"},
				InvolvedObject: corev1.ObjectReference{Name: "target-pod", Kind: "Pod", Namespace: namespace},
				Type:           corev1.EventTypeWarning,
				Reason:         "FailedAttachVolume",
				Message:        "failed to attach disk",
			}

			fakeClient, err := testutil.NewFakeClientWithObjects(mig, pod, event)
			Expect(err).NotTo(HaveOccurred())

			h := LifecycleHandler{client: fakeClient}
			reason, _, err := h.getInProgressReasonAndMessage(ctx, mig)
			Expect(err).NotTo(HaveOccurred())
			Expect(reason).To(Equal(vmopcondition.ReasonTargetDiskError))
		})

		It("should ignore target pod disk attach error when pod is not in ContainerCreating", func() {
			mig := newSimpleMigration("vmop-test", name)
			mig.UID = "migration-uid"
			mig.Status.Phase = virtv1.MigrationPreparingTarget

			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: namespace,
					Name:      "target-pod",
					Labels: map[string]string{
						virtv1.AppLabel:          "virt-launcher",
						virtv1.MigrationJobLabel: "migration-uid",
					},
				},
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					ContainerStatuses: []corev1.ContainerStatus{
						{
							Name:  "compute",
							State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}},
						},
					},
				},
			}
			event := &corev1.Event{
				ObjectMeta:     metav1.ObjectMeta{Namespace: namespace, Name: "disk-event"},
				InvolvedObject: corev1.ObjectReference{Name: "target-pod", Kind: "Pod", Namespace: namespace},
				Type:           corev1.EventTypeWarning,
				Reason:         "FailedAttachVolume",
				Message:        "failed to attach disk",
			}

			fakeClient, err := testutil.NewFakeClientWithObjects(mig, pod, event)
			Expect(err).NotTo(HaveOccurred())

			h := LifecycleHandler{client: fakeClient}
			reason, _, err := h.getInProgressReasonAndMessage(ctx, mig)
			Expect(err).NotTo(HaveOccurred())
			Expect(reason).To(Equal(vmopcondition.ReasonTargetPreparing))
		})
	})

	DescribeTable("humanizeMigrationFailedMessage", func(message, expected string) {
		Expect(humanizeMigrationFailedMessage(message)).To(Equal(expected))
	},
		Entry(
			"should humanize unschedulable target pod timeout message",
			"unschedulable target pod \"virt-launcher-bastion-demo-z7hcs\" was deleted due to timeout period expiration",
			"No available nodes were found to place the target VM within the timeout period",
		),
		Entry(
			"should keep other messages as is",
			"some other migration failure",
			"some other migration failure",
		),
	)

	Describe("checkMigrationNetwork", func() {
		const (
			sourceNode = "node-1"
			ifName     = "eth0.999"
		)

		makeNode := func(name, annotationVal string) *corev1.Node {
			n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
			if annotationVal != "" {
				n.Annotations = map[string]string{annotations.AnnMigrationIface: annotationVal}
			}

			return n
		}

		It("returns ok when source node has the annotation", func() {
			vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)
			vm.Status.Node = sourceNode
			fakeClient, err := testutil.NewFakeClientWithObjects(vm, makeNode(sourceNode, ifName))
			Expect(err).NotTo(HaveOccurred())

			h := NewLifecycleHandler(fakeClient, fakeClient, nil, nil, recorderMock, "migration")
			msg, ok := h.checkMigrationNetwork(ctx, vm)
			Expect(ok).To(BeTrue())
			Expect(msg).To(BeEmpty())
		})

		It("refuses when source node has no annotation", func() {
			vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)
			vm.Status.Node = sourceNode
			fakeClient, err := testutil.NewFakeClientWithObjects(vm, makeNode(sourceNode, ""))
			Expect(err).NotTo(HaveOccurred())

			h := NewLifecycleHandler(fakeClient, fakeClient, nil, nil, recorderMock, "migration")
			msg, ok := h.checkMigrationNetwork(ctx, vm)
			Expect(ok).To(BeFalse())
			Expect(msg).To(ContainSubstring(sourceNode))
			Expect(msg).To(ContainSubstring("migration"))
		})

		It("refuses when VM is not scheduled to any node", func() {
			vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)
			vm.Status.Node = ""
			fakeClient, err := testutil.NewFakeClientWithObjects(vm)
			Expect(err).NotTo(HaveOccurred())

			h := NewLifecycleHandler(fakeClient, fakeClient, nil, nil, recorderMock, "migration")
			msg, ok := h.checkMigrationNetwork(ctx, vm)
			Expect(ok).To(BeFalse())
			Expect(msg).To(ContainSubstring("not scheduled"))
		})

		It("refuses when source node lookup fails", func() {
			vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)
			vm.Status.Node = sourceNode
			// no Node object in the fake client → Get returns NotFound
			fakeClient, err := testutil.NewFakeClientWithObjects(vm)
			Expect(err).NotTo(HaveOccurred())

			h := NewLifecycleHandler(fakeClient, fakeClient, nil, nil, recorderMock, "migration")
			msg, ok := h.checkMigrationNetwork(ctx, vm)
			Expect(ok).To(BeFalse())
			Expect(msg).To(ContainSubstring(sourceNode))
		})
	})

	Describe("Handle migration network pre-flight", func() {
		const (
			sourceNode = "node-1"
			ifName     = "eth0.999"
		)

		makeNode := func(annotationVal string) *corev1.Node {
			n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: sourceNode}}
			if annotationVal != "" {
				n.Annotations = map[string]string{annotations.AnnMigrationIface: annotationVal}
			}

			return n
		}

		It("fails the VMOP with MigrationNetworkUnavailable when source node lacks the annotation", func() {
			vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)
			vm.Status.Node = sourceNode
			vmop := newVMOPMigrate()

			var err error

			fakeClient, srv = setupEnvironment(vmop, vm, makeNode(""))
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)

			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "migration")
			_, err = h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())

			Expect(srv.Changed().Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(completed.Status).To(Equal(metav1.ConditionFalse))
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonMigrationNetworkUnavailable.String()))
			Expect(completed.Message).To(ContainSubstring(sourceNode))
		})

		It("skips the pre-flight entirely when systemNetworkName is empty", func() {
			vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)
			vm.Status.Node = sourceNode
			vmop := newVMOPMigrate()

			// no migration-iface annotation on the node, but systemNetworkName=""
			// means pre-flight is bypassed, so the VMOP must NOT fail
			fakeClient, srv = setupEnvironment(vmop, vm, makeNode(""))
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)

			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "")
			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			if found {
				Expect(completed.Reason).NotTo(Equal(vmopcondition.ReasonMigrationNetworkUnavailable.String()),
					"pre-flight must be skipped when systemNetworkName is empty")
			}
		})

		It("passes the pre-flight when source node has the annotation", func() {
			vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)
			vm.Status.Node = sourceNode
			vmop := newVMOPMigrate()

			fakeClient, srv = setupEnvironment(vmop, vm, makeNode(ifName))
			migrationService := service.NewMigrationService(fakeClient, featuregates.Default())
			base := genericservice.NewBaseVMOPService(fakeClient, recorderMock)

			h := NewLifecycleHandler(fakeClient, fakeClient, migrationService, base, recorderMock, "migration")
			_, err := h.Handle(ctx, srv.Changed())
			Expect(err).NotTo(HaveOccurred())

			completed, found := conditions.GetCondition(vmopcondition.TypeCompleted, srv.Changed().Status.Conditions)
			if found {
				Expect(completed.Reason).NotTo(Equal(vmopcondition.ReasonMigrationNetworkUnavailable.String()),
					"pre-flight must pass when annotation is present")
			}
		})
	})

	It("should use humanized message for migration failed condition", func() {
		mig := newSimpleMigration("test", name)
		mig.Status.Conditions = []virtv1.VirtualMachineInstanceMigrationCondition{{
			Type:    virtv1.VirtualMachineInstanceMigrationFailed,
			Status:  corev1.ConditionTrue,
			Reason:  "SomeOtherReason",
			Message: "unschedulable target pod \"virt-launcher-bastion-demo-z7hcs\" was deleted due to timeout period expiration",
		}}

		Expect(getMessageByMigrationFailedReason(mig)).To(Equal("No available nodes were found to place the target VM within the timeout period"))
	})

	Describe("snapshots in progress", func() {
		vmopCreated := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
		before := metav1.NewTime(vmopCreated.Add(-time.Minute))
		after := metav1.NewTime(vmopCreated.Add(time.Minute))

		newVMOP := func() *v1alpha2.VirtualMachineOperation {
			vmop := newVMOPMigrate()
			vmop.CreationTimestamp = metav1.NewTime(vmopCreated)

			return vmop
		}

		// claimOf is the access claim of the VirtualMachineSnapshot "daily-01" on the virtual machine.
		claimOf := func(created metav1.Time, phase coordinationv1alpha1.AccessClaimPhase) *coordinationv1alpha1.VirtualMachineAccessClaim {
			return &coordinationv1alpha1.VirtualMachineAccessClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name: "vms-daily-01-uid", Namespace: namespace, CreationTimestamp: created,
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: v1alpha2.SchemeGroupVersion.String(), Kind: v1alpha2.VirtualMachineSnapshotKind,
						Name: "daily-01", UID: "daily-01-uid", Controller: ptr.To(true),
					}},
				},
				Spec: coordinationv1alpha1.VirtualMachineAccessClaimSpec{
					VirtualMachine: coordinationv1alpha1.VirtualMachineAccessClaimTarget{Name: name, UID: "vm-uid"},
					Access:         []coordinationv1alpha1.AccessMode{coordinationv1alpha1.AccessModeSnapshot},
				},
				Status: coordinationv1alpha1.VirtualMachineAccessClaimStatus{Phase: phase},
			}
		}

		unfreezing := func(claim *coordinationv1alpha1.VirtualMachineAccessClaim) *coordinationv1alpha1.VirtualMachineAccessClaim {
			claim.Status.Conditions = []metav1.Condition{{
				Type:   vmaccondition.UnfrozenType.String(),
				Status: metav1.ConditionFalse,
				Reason: vmaccondition.Unfreezing.String(),
			}}

			return claim
		}

		newHandler := func(cache, apiReader client.Client) *LifecycleHandler {
			return NewLifecycleHandler(
				cache,
				apiReader,
				service.NewMigrationService(cache, featuregates.Default()),
				genericservice.NewBaseVMOPService(cache, recorderMock),
				recorderMock,
				"",
			)
		}

		handle := func(vmop *v1alpha2.VirtualMachineOperation, objs ...client.Object) (*v1alpha2.VirtualMachineOperation, error) {
			GinkgoHelper()

			vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)
			vm.Status.BlockDeviceRefs = []v1alpha2.BlockDeviceStatusRef{{Kind: v1alpha2.DiskDevice, Name: "disk"}}
			objs = append(objs, vm)
			fakeClient, srv = setupEnvironment(vmop, objs...)
			_, err := newHandler(fakeClient, fakeClient).Handle(ctx, srv.Changed())

			return srv.Changed(), err
		}

		waitingFor := func(vmop *v1alpha2.VirtualMachineOperation) string {
			GinkgoHelper()

			completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
			if completed.Reason != vmopcondition.ReasonWaitingForSnapshot.String() {
				return ""
			}

			Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))

			return completed.Message
		}

		DescribeTable("postpones the migration for a session that started before the operation",
			func(claim *coordinationv1alpha1.VirtualMachineAccessClaim) {
				vmop, err := handle(newVMOP(), claim)
				Expect(err).NotTo(HaveOccurred())
				Expect(waitingFor(vmop)).To(Equal(`Waiting for the VirtualMachineSnapshot "daily-01" to complete.`))
			},
			Entry("a claim the coordinator has not seen yet", claimOf(before, "")),
			Entry("a pending claim", claimOf(before, coordinationv1alpha1.AccessClaimPhasePending)),
			Entry("a granted claim", claimOf(before, coordinationv1alpha1.AccessClaimPhaseGranted)),
			Entry("a completed claim whose guest is being unfrozen", unfreezing(claimOf(before, coordinationv1alpha1.AccessClaimPhaseCompleted))),
			Entry("an aborted claim whose guest is being unfrozen", unfreezing(claimOf(before, coordinationv1alpha1.AccessClaimPhaseAborted))),
			Entry("a claim created in the same second as the operation", claimOf(metav1.NewTime(vmopCreated), coordinationv1alpha1.AccessClaimPhaseGranted)),
		)

		DescribeTable("does not postpone the migration",
			func(objs func() []client.Object) {
				vmop, err := handle(newVMOP(), objs()...)
				Expect(err).NotTo(HaveOccurred())
				Expect(waitingFor(vmop)).To(BeEmpty())
			},
			Entry("for a claim created after the operation", func() []client.Object {
				return []client.Object{claimOf(after, coordinationv1alpha1.AccessClaimPhaseGranted)}
			}),
			Entry("for a completed claim", func() []client.Object {
				return []client.Object{claimOf(before, coordinationv1alpha1.AccessClaimPhaseCompleted)}
			}),
			Entry("for a denied claim", func() []client.Object {
				return []client.Object{claimOf(before, coordinationv1alpha1.AccessClaimPhaseDenied)}
			}),
			Entry("for a claim on another virtual machine", func() []client.Object {
				claim := claimOf(before, coordinationv1alpha1.AccessClaimPhaseGranted)
				claim.Spec.VirtualMachine.Name = "other"

				return []client.Object{claim}
			}),
			Entry("for snapshots stuck in progress without a session", func() []client.Object {
				return []client.Object{
					&v1alpha2.VirtualMachineSnapshot{
						ObjectMeta: metav1.ObjectMeta{Name: "daily-01", Namespace: namespace, UID: "daily-01-uid", CreationTimestamp: before},
						Spec:       v1alpha2.VirtualMachineSnapshotSpec{VirtualMachineName: name},
						Status:     v1alpha2.VirtualMachineSnapshotStatus{Phase: v1alpha2.VirtualMachineSnapshotPhaseInProgress},
					},
					&v1alpha2.VirtualDiskSnapshot{
						ObjectMeta: metav1.ObjectMeta{Name: "disk-01", Namespace: namespace, UID: "disk-01-uid", CreationTimestamp: before},
						Spec:       v1alpha2.VirtualDiskSnapshotSpec{VirtualDiskName: "disk"},
						Status:     v1alpha2.VirtualDiskSnapshotStatus{Phase: v1alpha2.VirtualDiskSnapshotPhaseInProgress},
					},
					claimOf(before, coordinationv1alpha1.AccessClaimPhaseAborted),
				}
			}),
		)

		It("checks the API server before the migration starts for a claim the cache does not have yet", func() {
			vmop := newVMOP()
			vm := newVM(v1alpha2.AlwaysSafeMigrationPolicy)
			vm.Status.Conditions = append(vm.Status.Conditions, metav1.Condition{
				Type:   vmcondition.TypeMigrating.String(),
				Status: metav1.ConditionFalse,
				Reason: vmcondition.ReasonReadyToMigrate.String(),
			})
			cache, cacheSrv := setupEnvironment(vmop, vm)
			apiServer, _ := setupEnvironment(vmop, vm, claimOf(before, coordinationv1alpha1.AccessClaimPhasePending))

			_, err := newHandler(cache, apiServer).Handle(ctx, cacheSrv.Changed())
			Expect(err).NotTo(HaveOccurred())
			Expect(waitingFor(cacheSrv.Changed())).To(Equal(`Waiting for the VirtualMachineSnapshot "daily-01" to complete.`))

			migrations := &virtv1.VirtualMachineInstanceMigrationList{}
			Expect(cache.List(ctx, migrations)).To(Succeed())
			Expect(migrations.Items).To(BeEmpty())
		})
	})

	Describe("in-flight block device attachments", func() {
		attachment := func(phase v1alpha2.BlockDeviceAttachmentPhase) *v1alpha2.VirtualMachineBlockDeviceAttachment {
			vmbda := vmbdabuilder.NewEmpty("vmbda", namespace)
			vmbdabuilder.ApplyOptions(vmbda,
				vmbdabuilder.WithVirtualMachineName(name),
				vmbdabuilder.WithBlockDeviceRef(v1alpha2.VMBDAObjectRefKindVirtualDisk, "vd"),
			)
			vmbda.Status.Phase = phase

			return vmbda
		}

		handle := func(vmop *v1alpha2.VirtualMachineOperation, objs ...client.Object) (*v1alpha2.VirtualMachineOperation, error) {
			GinkgoHelper()

			objs = append(objs, newVM(v1alpha2.AlwaysSafeMigrationPolicy))
			fakeClient, srv = setupEnvironment(vmop, objs...)
			h := NewLifecycleHandler(
				fakeClient,
				fakeClient,
				service.NewMigrationService(fakeClient, featuregates.Default()),
				genericservice.NewBaseVMOPService(fakeClient, recorderMock),
				recorderMock,
				"",
			)
			_, err := h.Handle(ctx, srv.Changed())

			return srv.Changed(), err
		}

		kvvmWithVolumeRequest := func(volumeNames ...string) *virtv1.VirtualMachine {
			kvvm := &virtv1.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
			for _, volumeName := range volumeNames {
				kvvm.Status.VolumeRequests = append(kvvm.Status.VolumeRequests, virtv1.VirtualMachineVolumeRequest{
					AddVolumeOptions: &virtv1.AddVolumeOptions{Name: volumeName},
				})
			}

			return kvvm
		}

		It("postpones the migration while a hot-plug request has not reached the spec yet", func() {
			// No VMBDA at all: its status is written only after the request has been sent.
			vmop, err := handle(newVMOPMigrate(), kvvmWithVolumeRequest("vd-hp1"))
			Expect(err).NotTo(HaveOccurred())

			Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
			completed, ok := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
			Expect(ok).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonWaitingForBlockDeviceAttachment.String()))
			Expect(completed.Message).To(ContainSubstring("vd-hp1"))
		})

		It("does not postpone the migration when the volume request has been applied", func() {
			vmop, err := handle(newVMOPMigrate(), kvvmWithVolumeRequest())
			Expect(err).NotTo(HaveOccurred())

			completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
			Expect(completed.Reason).NotTo(Equal(vmopcondition.ReasonWaitingForBlockDeviceAttachment.String()))
		})

		It("postpones the migration while an unplug request has not reached the spec yet", func() {
			kvvm := &virtv1.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
			kvvm.Status.VolumeRequests = []virtv1.VirtualMachineVolumeRequest{
				{RemoveVolumeOptions: &virtv1.RemoveVolumeOptions{Name: "vd-hp1"}},
			}

			vmop, err := handle(newVMOPMigrate(), kvvm)
			Expect(err).NotTo(HaveOccurred())

			Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
			completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonWaitingForBlockDeviceAttachment.String()))
			Expect(completed.Message).To(ContainSubstring("vd-hp1"))
		})

		It("postpones the migration while a hot-plug request is in progress", func() {
			vmop, err := handle(newVMOPMigrate(), attachment(v1alpha2.BlockDeviceAttachmentPhaseInProgress))
			Expect(err).NotTo(HaveOccurred())

			Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
			completed, ok := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
			Expect(ok).To(BeTrue())
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonWaitingForBlockDeviceAttachment.String()))
			Expect(completed.Message).To(ContainSubstring("vmbda"))
		})

		DescribeTable("does not postpone the migration", func(phases ...v1alpha2.BlockDeviceAttachmentPhase) {
			var objs []client.Object
			for _, phase := range phases {
				objs = append(objs, attachment(phase))
			}

			vmop, err := handle(newVMOPMigrate(), objs...)
			Expect(err).NotTo(HaveOccurred())

			completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
			Expect(completed.Reason).NotTo(Equal(vmopcondition.ReasonWaitingForBlockDeviceAttachment.String()))
		},
			Entry("when the attachment is already done", v1alpha2.BlockDeviceAttachmentPhaseAttached),
			Entry("when the attachment is still pending", v1alpha2.BlockDeviceAttachmentPhasePending),
			Entry("when there are no attachments at all"),
		)

		It("ignores attachments of other virtual machines", func() {
			other := attachment(v1alpha2.BlockDeviceAttachmentPhaseInProgress)
			other.Name = "other"
			other.Spec.VirtualMachineName = "another-vm"

			vmop, err := handle(newVMOPMigrate(), other)
			Expect(err).NotTo(HaveOccurred())

			completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
			Expect(completed.Reason).NotTo(Equal(vmopcondition.ReasonWaitingForBlockDeviceAttachment.String()))
		})

		It("postpones the migration while an attachment is still detaching", func() {
			// The detach gate lets the unplug through on this very reason, so the two gates resolve
			// each other instead of deadlocking.
			terminating := attachment(v1alpha2.BlockDeviceAttachmentPhaseTerminating)
			terminating.DeletionTimestamp = ptr.To(metav1.NewTime(time.Now()))
			terminating.Finalizers = []string{v1alpha2.FinalizerVMBDACleanup}

			vmop, err := handle(newVMOPMigrate(), terminating)
			Expect(err).NotTo(HaveOccurred())

			Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
			completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonWaitingForBlockDeviceAttachment.String()))
		})

		It("fails the migration once the attachment does not settle in time", func() {
			vmop := newVMOPMigrate()
			vmop.Status.Phase = v1alpha2.VMOPPhasePending
			vmop.Status.Conditions = []metav1.Condition{
				{
					Type:               vmopcondition.TypeCompleted.String(),
					Status:             metav1.ConditionFalse,
					Reason:             vmopcondition.ReasonWaitingForBlockDeviceAttachment.String(),
					LastTransitionTime: metav1.NewTime(time.Now().Add(-attachmentSettleTimeout - time.Minute)),
				},
			}

			changed, err := handle(vmop, attachment(v1alpha2.BlockDeviceAttachmentPhaseInProgress))
			Expect(err).NotTo(HaveOccurred())

			Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
			completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
			Expect(completed.Reason).To(Equal(vmopcondition.ReasonOperationFailed.String()))
			Expect(completed.Message).To(ContainSubstring("Timed out waiting for block device requests"))
		})

		Context("with attachment pods", func() {
			waitingFor := func(d time.Duration) *v1alpha2.VirtualMachineOperation {
				vmop := newVMOPMigrate()
				vmop.Status.Phase = v1alpha2.VMOPPhasePending
				vmop.Status.Conditions = []metav1.Condition{{
					Type:               vmopcondition.TypeCompleted.String(),
					Status:             metav1.ConditionFalse,
					Reason:             vmopcondition.ReasonWaitingForBlockDeviceAttachment.String(),
					LastTransitionTime: metav1.NewTime(time.Now().Add(-d)),
				}}

				return vmop
			}

			// kvvmiAttaching maps each attaching volume to the pod that attaches it.
			kvvmiAttaching := func(podNames ...string) *virtv1.VirtualMachineInstance {
				kvvmi := &virtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}

				kvvmi.Status.NodeName = "node-a"
				for i, podName := range podNames {
					kvvmi.Status.VolumeStatus = append(kvvmi.Status.VolumeStatus, virtv1.VolumeStatus{
						Name:          fmt.Sprintf("vd-%d", i),
						Phase:         virtv1.VolumePending,
						HotplugVolume: &virtv1.HotplugVolumeStatus{AttachPodName: podName},
					})
				}

				return kvvmi
			}

			hpPod := func(podName string, cond corev1.PodCondition) *corev1.Pod {
				return &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: podName, Namespace: namespace},
					Status: corev1.PodStatus{
						Phase:      corev1.PodPending,
						Conditions: []corev1.PodCondition{cond},
					},
				}
			}

			placedAgo := func(d time.Duration) corev1.PodCondition {
				return corev1.PodCondition{
					Type:               corev1.PodScheduled,
					Status:             corev1.ConditionTrue,
					LastTransitionTime: metav1.NewTime(time.Now().Add(-d)),
				}
			}

			unschedulableAgo := func(d time.Duration) corev1.PodCondition {
				return corev1.PodCondition{
					Type:               corev1.PodScheduled,
					Status:             corev1.ConditionFalse,
					Reason:             corev1.PodReasonUnschedulable,
					Message:            "0/3 nodes are available",
					LastTransitionTime: metav1.NewTime(time.Now().Add(-d)),
				}
			}
			unschedulable := unschedulableAgo(attachmentWaitLimit + 2*time.Minute)

			inProgress := func() *v1alpha2.VirtualMachineBlockDeviceAttachment {
				return attachment(v1alpha2.BlockDeviceAttachmentPhaseInProgress)
			}

			const (
				waitingMsg = `Waiting for block device requests to complete: vmbda. The disks cannot be attached on node "node-a" yet. Free up resources on the node or detach the disks.`
				failedMsg  = `Timed out waiting for block device requests to complete: vmbda. The disks could not be attached on node "node-a". Free up resources on the node or detach the disks, then retry the operation.`
			)

			It("keeps waiting while a pod placed after the wait began is starting", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress(), kvvmiAttaching("hp"), hpPod("hp", placedAgo(time.Minute)))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
				completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
				Expect(completed.Message).To(Equal("Waiting for block device requests to complete: vmbda."))
			})

			It("keeps waiting while a pod shared by several volumes is starting", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress(), kvvmiAttaching("hp", "hp"), hpPod("hp", placedAgo(time.Minute)))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
			})

			It("fails once a pod placed before the wait began does not start in time", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress(), kvvmiAttaching("hp"), hpPod("hp", placedAgo(attachmentSettleTimeout+2*time.Minute)))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
			})

			It("fails in time when the attaching pod is gone", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress(), kvvmiAttaching("hp"))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
				completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
				Expect(completed.Message).To(Equal("Timed out waiting for block device requests to complete: vmbda."))
			})

			attachmentOf := func(phase v1alpha2.BlockDeviceAttachmentPhase, kind v1alpha2.VMBDAObjectRefKind, diskName string) *v1alpha2.VirtualMachineBlockDeviceAttachment {
				vmbda := attachment(phase)
				vmbdabuilder.ApplyOptions(vmbda, vmbdabuilder.WithBlockDeviceRef(kind, diskName))

				return vmbda
			}

			kvvmiWithVolume := func(volumeName string, phase virtv1.VolumePhase) *virtv1.VirtualMachineInstance {
				kvvmi := &virtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
				kvvmi.Status.VolumeStatus = []virtv1.VolumeStatus{{
					Name:          volumeName,
					Phase:         phase,
					HotplugVolume: &virtv1.HotplugVolumeStatus{AttachPodName: "hp"},
				}}

				return kvvmi
			}

			DescribeTable("postpones the migration while the volume of a pending attachment is attaching",
				func(kind v1alpha2.VMBDAObjectRefKind, diskName, volumeName string) {
					changed, err := handle(newVMOPMigrate(),
						attachmentOf(v1alpha2.BlockDeviceAttachmentPhasePending, kind, diskName),
						kvvmiWithVolume(volumeName, virtv1.VolumeBound),
						hpPod("hp", placedAgo(time.Second)),
					)
					Expect(err).NotTo(HaveOccurred())

					Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
					completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
					Expect(completed.Message).To(Equal("Waiting for block device requests to complete: vmbda."))
				},
				Entry("VirtualDisk", v1alpha2.VMBDAObjectRefKindVirtualDisk, "vd", "vd-vd"),
				Entry("VirtualImage", v1alpha2.VMBDAObjectRefKindVirtualImage, "vi", "vi-vi"),
				Entry("ClusterVirtualImage", v1alpha2.VMBDAObjectRefKindClusterVirtualImage, "cvi", "cvi-cvi"),
			)

			DescribeTable("does not postpone the migration",
				func(phase v1alpha2.BlockDeviceAttachmentPhase, volumePhase virtv1.VolumePhase) {
					changed, err := handle(newVMOPMigrate(),
						attachmentOf(phase, v1alpha2.VMBDAObjectRefKindVirtualDisk, "vd"),
						kvvmiWithVolume("vd-vd", volumePhase),
					)
					Expect(err).NotTo(HaveOccurred())

					completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
					Expect(completed.Reason).NotTo(Equal(vmopcondition.ReasonWaitingForBlockDeviceAttachment.String()))
				},
				Entry("for a pending attachment whose volume is attached", v1alpha2.BlockDeviceAttachmentPhasePending, virtv1.VolumeReady),
				Entry("for a pending attachment whose volume is unplugged", v1alpha2.BlockDeviceAttachmentPhasePending, virtv1.HotplugVolumeUnMounted),
				Entry("for a failed attachment of a disk another one is attaching", v1alpha2.BlockDeviceAttachmentPhaseFailed, virtv1.VolumeBound),
			)

			disk := func(phase v1alpha2.DiskPhase, readyAgo time.Duration) *v1alpha2.VirtualDisk {
				vd := &v1alpha2.VirtualDisk{ObjectMeta: metav1.ObjectMeta{Name: "vd", Namespace: namespace}}

				vd.Status.Phase = phase
				if phase == v1alpha2.DiskReady {
					vd.Status.Conditions = []metav1.Condition{{
						Type:               vdcondition.ReadyType.String(),
						Status:             metav1.ConditionTrue,
						LastTransitionTime: metav1.NewTime(time.Now().Add(-readyAgo)),
					}}
				}

				return vd
			}

			It("keeps waiting past the settle timeout while the disk is provisioned for a pod that failed to be placed before", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress(), kvvmiAttaching("hp"), hpPod("hp", unschedulable), disk(v1alpha2.DiskProvisioning, 0))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
				completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
				Expect(completed.Message).To(Equal(`Waiting for block device requests to complete: vmbda. The disks are being provisioned on node "node-a".`))
			})

			It("fails once the wait limit is over even while the disk is provisioned", func() {
				changed, err := handle(waitingFor(attachmentWaitLimit+time.Minute), inProgress(), kvvmiAttaching("hp"), hpPod("hp", unschedulable), disk(v1alpha2.DiskProvisioning, 0))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
				completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
				Expect(completed.Message).To(Equal(`Timed out waiting for block device requests to complete: vmbda. The disks are still being provisioned on node "node-a". Retry the operation once the disks are ready.`))
			})

			It("keeps waiting while a disk provisioned after the wait began is attaching", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress(), kvvmiAttaching("hp"), disk(v1alpha2.DiskReady, time.Minute))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
			})

			It("restarts the clock once the disk is ready even for a pod that has not been placed yet", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress(), kvvmiAttaching("hp"),
					hpPod("hp", unschedulableAgo(3*time.Minute)), disk(v1alpha2.DiskReady, 30*time.Second))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
				completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
				Expect(completed.Message).To(Equal(waitingMsg))
			})

			It("fails with the node named when the pod is not placed in time after the disk was ready", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress(), kvvmiAttaching("hp"),
					hpPod("hp", unschedulableAgo(3*time.Minute)), disk(v1alpha2.DiskReady, attachmentSettleTimeout+2*time.Minute))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
				completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
				Expect(completed.Message).To(Equal(failedMsg))
			})

			Context("with several disks", func() {
				namedDisk := func(diskName string, phase v1alpha2.DiskPhase, readyAgo time.Duration) *v1alpha2.VirtualDisk {
					vd := disk(phase, readyAgo)
					vd.Name = diskName

					return vd
				}
				attachmentOfDisk := func(name, diskName string) *v1alpha2.VirtualMachineBlockDeviceAttachment {
					vmbda := attachmentOf(v1alpha2.BlockDeviceAttachmentPhaseInProgress, v1alpha2.VMBDAObjectRefKindVirtualDisk, diskName)
					vmbda.Name = name

					return vmbda
				}

				It("keeps waiting while any of the disks is provisioned", func() {
					changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute),
						attachmentOfDisk("vmbda-a", "vd-a"), attachmentOfDisk("vmbda-b", "vd-b"),
						namedDisk("vd-a", v1alpha2.DiskReady, attachmentSettleTimeout+2*time.Minute),
						namedDisk("vd-b", v1alpha2.DiskProvisioning, 0),
					)
					Expect(err).NotTo(HaveOccurred())

					Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
				})

				It("restarts the clock from the disk that became ready last", func() {
					changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute),
						attachmentOfDisk("vmbda-a", "vd-a"), attachmentOfDisk("vmbda-b", "vd-b"),
						namedDisk("vd-a", v1alpha2.DiskReady, attachmentSettleTimeout+2*time.Minute),
						namedDisk("vd-b", v1alpha2.DiskReady, time.Minute),
					)
					Expect(err).NotTo(HaveOccurred())

					Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
				})
			})

			It("does not take a VirtualDisk named after an attached image for its disk", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute),
					attachmentOf(v1alpha2.BlockDeviceAttachmentPhaseInProgress, v1alpha2.VMBDAObjectRefKindVirtualImage, "vd"),
					disk(v1alpha2.DiskProvisioning, 0),
				)
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
			})

			It("fails in time when the disk of the attachment is gone", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress())
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
				completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
				Expect(completed.Message).To(Equal("Timed out waiting for block device requests to complete: vmbda."))
			})

			It("fails once a disk ready before the wait began does not attach in time", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress(), kvvmiAttaching("hp"), disk(v1alpha2.DiskReady, attachmentSettleTimeout+2*time.Minute))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
			})

			It("fails once the wait limit is over however recently the pod was placed", func() {
				changed, err := handle(waitingFor(attachmentWaitLimit+time.Minute), inProgress(), kvvmiAttaching("hp"), hpPod("hp", placedAgo(time.Minute)))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
			})

			It("tells that the disks cannot be attached on the node yet", func() {
				changed, err := handle(waitingFor(time.Minute), inProgress(), kvvmiAttaching("hp"), hpPod("hp", unschedulable))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
				completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
				Expect(completed.Message).To(Equal(waitingMsg))
			})

			It("fails with the node named when the pod is not placed in time", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress(), kvvmiAttaching("hp"), hpPod("hp", unschedulable))
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
				completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
				Expect(completed.Message).To(Equal(failedMsg))
			})

			It("does not restart the clock for a placed pod while another one cannot be placed", func() {
				changed, err := handle(waitingFor(attachmentSettleTimeout+time.Minute), inProgress(),
					kvvmiAttaching("hp-placed", "hp-stuck"),
					hpPod("hp-placed", placedAgo(time.Minute)),
					hpPod("hp-stuck", unschedulable),
				)
				Expect(err).NotTo(HaveOccurred())

				Expect(changed.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
				completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, changed.Status.Conditions)
				Expect(completed.Message).To(Equal(failedMsg))
			})
		})
	})
})

var _ = Describe("target preparation timeout", func() {
	const (
		name      = "test"
		namespace = "default"
	)

	var (
		ctx          context.Context
		recorderMock *eventrecord.EventRecorderLoggerMock
	)

	BeforeEach(func() {
		ctx = testutil.ContextBackgroundWithNoOpLogger()
		recorderMock = &eventrecord.EventRecorderLoggerMock{
			EventFunc:  func(_ client.Object, _, _, _ string) {},
			EventfFunc: func(_ client.Object, _, _, _ string, _ ...interface{}) {},
		}
	})

	newVMOP := func(reason vmopcondition.ReasonCompleted, age time.Duration) *v1alpha2.VirtualMachineOperation {
		vmop := vmopbuilder.New(
			vmopbuilder.WithName(name),
			vmopbuilder.WithNamespace(namespace),
			vmopbuilder.WithType(v1alpha2.VMOPTypeEvict),
			vmopbuilder.WithVirtualMachine(name),
		)
		vmop.Status.Phase = v1alpha2.VMOPPhaseInProgress
		vmop.Status.Conditions = []metav1.Condition{{
			Type:               vmopcondition.TypeCompleted.String(),
			Status:             metav1.ConditionFalse,
			Reason:             reason.String(),
			LastTransitionTime: metav1.NewTime(time.Now().Add(-age)),
		}}

		return vmop
	}

	newHandler := func(objs ...client.Object) (*LifecycleHandler, client.Client) {
		fakeClient, err := testutil.NewFakeClientWithObjects(objs...)
		Expect(err).NotTo(HaveOccurred())

		return NewLifecycleHandler(fakeClient, fakeClient, service.NewMigrationService(fakeClient, featuregates.Default()), nil, recorderMock, ""), fakeClient
	}

	completed := func(vmop *v1alpha2.VirtualMachineOperation) metav1.Condition {
		cond, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
		return cond
	}

	It("cancels the stalled migration and keeps the operation in flight until it is gone", func() {
		mig := newSimpleMigration("vmop-"+name, name)
		mig.Finalizers = []string{"keep"}
		mig.Status.Phase = virtv1.MigrationPreparingTarget
		h, fakeClient := newHandler(mig)
		vmop := newVMOP(vmopcondition.ReasonTargetPreparing, prepareTargetTimeout+time.Minute)

		Expect(h.syncOperationComplete(ctx, vmop)).To(Succeed())

		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseInProgress))
		Expect(completed(vmop).Reason).To(Equal(vmopcondition.ReasonAborting.String()))
		Expect(fakeClient.Get(ctx, client.ObjectKeyFromObject(mig), mig)).To(Succeed())
		Expect(mig.DeletionTimestamp).NotTo(BeNil(), "the migration must be deleted")

		Expect(h.syncOperationComplete(ctx, vmop)).To(Succeed(), "the migration is still being torn down")
		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseInProgress))
		Expect(completed(vmop).Reason).To(Equal(vmopcondition.ReasonAborting.String()))
	})

	It("fails the operation as aborted once the canceled migration is gone", func() {
		h, _ := newHandler()
		vmop := newVMOP(vmopcondition.ReasonAborting, time.Minute)

		Expect(h.syncOperationComplete(ctx, vmop)).To(Succeed())

		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
		Expect(completed(vmop).Reason).To(Equal(vmopcondition.ReasonAborted.String()))
		Expect(completed(vmop).Message).To(Equal("Migration aborted: the target did not become ready in time"))
	})

	It("fails the operation as aborted with the timeout message when the migration reports the abort", func() {
		mig := newSimpleMigration("vmop-"+name, name)
		mig.Status.Phase = virtv1.MigrationFailed
		mig.Status.MigrationState = &virtv1.VirtualMachineInstanceMigrationState{AbortRequested: true, AbortStatus: virtv1.MigrationAbortSucceeded}
		h, _ := newHandler(mig)
		vmop := newVMOP(vmopcondition.ReasonAborting, time.Minute)

		Expect(h.syncOperationComplete(ctx, vmop)).To(Succeed())

		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
		Expect(completed(vmop).Reason).To(Equal(vmopcondition.ReasonAborted.String()))
		Expect(completed(vmop).Message).To(Equal("Migration aborted: the target did not become ready in time"))
	})
})

var _ = Describe("isTargetPreparationStalled", func() {
	now := time.Now()
	condAged := func(reason vmopcondition.ReasonCompleted, age time.Duration) metav1.Condition {
		return metav1.Condition{
			Type:               vmopcondition.TypeCompleted.String(),
			Reason:             reason.String(),
			LastTransitionTime: metav1.NewTime(now.Add(-age)),
		}
	}

	DescribeTable("detects a target stuck preparing past the timeout",
		func(reason vmopcondition.ReasonCompleted, age time.Duration, expected bool) {
			Expect(isTargetPreparationStalled(reason, condAged(reason, age), now)).To(Equal(expected))
		},
		Entry("preparing past timeout", vmopcondition.ReasonTargetPreparing, 6*time.Minute, true),
		Entry("preparing within timeout", vmopcondition.ReasonTargetPreparing, time.Minute, false),
		Entry("scheduling past timeout", vmopcondition.ReasonTargetScheduling, 6*time.Minute, true),
		Entry("unschedulable past timeout", vmopcondition.ReasonTargetUnschedulable, 6*time.Minute, true),
		Entry("disk error past timeout", vmopcondition.ReasonTargetDiskError, 6*time.Minute, true),
		Entry("syncing never stalls on this path", vmopcondition.ReasonSyncing, time.Hour, false),
		Entry("waiting for sync slot never stalls", vmopcondition.ReasonWaitingForSyncSlot, time.Hour, false),
		Entry("pending is a legitimate queue wait", vmopcondition.ReasonMigrationPending, time.Hour, false),
	)

	It("starts a fresh budget when the reason just changed", func() {
		prev := condAged(vmopcondition.ReasonMigrationPending, time.Hour)
		Expect(isTargetPreparationStalled(vmopcondition.ReasonTargetPreparing, prev, now)).To(BeFalse())
	})

	It("returns false when there is no recorded condition yet", func() {
		Expect(isTargetPreparationStalled(vmopcondition.ReasonTargetPreparing, metav1.Condition{}, now)).To(BeFalse())
	})
})

var _ = Describe("canExecute", func() {
	vmWithMigratable := func(status metav1.ConditionStatus, reason vmcondition.MigratableReason) *v1alpha2.VirtualMachine {
		return &v1alpha2.VirtualMachine{
			Status: v1alpha2.VirtualMachineStatus{
				Conditions: []metav1.Condition{{
					Type:   vmcondition.TypeMigratable.String(),
					Status: status,
					Reason: reason.String(),
				}},
			},
		}
	}

	const noTargetMessage = "Live migration is not possible: no other node in the cluster can accept this VirtualMachine."

	vmWithNoTarget := func() *v1alpha2.VirtualMachine {
		vm := vmWithMigratable(metav1.ConditionFalse, vmcondition.ReasonNoMigrationTarget)
		vm.Status.Conditions[0].Message = noTargetMessage

		return vm
	}

	It("fails the operation with the reason when the machine has no node to migrate to", func() {
		vmop := &v1alpha2.VirtualMachineOperation{}
		h := LifecycleHandler{}

		Expect(h.canExecute(vmop, vmWithNoTarget())).To(BeFalse())
		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
		completed, _ := conditions.GetCondition(vmopcondition.TypeCompleted, vmop.Status.Conditions)
		Expect(completed.Reason).To(Equal(vmopcondition.ReasonOperationFailed.String()))
		Expect(completed.Message).To(ContainSubstring(noTargetMessage))
	})

	// The node placement update is created once the instance has a target under the new rules, while
	// the condition of the VirtualMachine may still describe the old ones.
	It("waits for the machine when the operation applies changed placement rules", func() {
		vmop := &v1alpha2.VirtualMachineOperation{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{annotations.AnnVMOPWorkloadUpdateNodePlacementSum: "sum"},
			},
		}
		h := LifecycleHandler{}

		Expect(h.canExecute(vmop, vmWithNoTarget())).To(BeFalse())
		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
	})

	DescribeTable("waits for the machine when its target depends on other pods",
		func(affinity *v1alpha2.VMAffinity) {
			vm := vmWithNoTarget()
			vm.Spec.Affinity = affinity
			vmop := &v1alpha2.VirtualMachineOperation{}
			h := LifecycleHandler{}

			Expect(h.canExecute(vmop, vm)).To(BeFalse())
			Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
		},
		Entry("affinity", &v1alpha2.VMAffinity{VirtualMachineAndPodAffinity: &v1alpha2.VirtualMachineAndPodAffinity{}}),
		Entry("anti-affinity", &v1alpha2.VMAffinity{VirtualMachineAndPodAntiAffinity: &v1alpha2.VirtualMachineAndPodAntiAffinity{}}),
	)

	It("fails the operation when only the node affinity leaves no target", func() {
		vm := vmWithNoTarget()
		vm.Spec.Affinity = &v1alpha2.VMAffinity{NodeAffinity: &corev1.NodeAffinity{}}
		vmop := &v1alpha2.VirtualMachineOperation{}
		h := LifecycleHandler{}

		Expect(h.canExecute(vmop, vm)).To(BeFalse())
		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
	})

	It("waits for the machine when its target nodes are unavailable for a while", func() {
		vmop := &v1alpha2.VirtualMachineOperation{}
		h := LifecycleHandler{}

		Expect(h.canExecute(vmop, vmWithMigratable(metav1.ConditionTrue, vmcondition.ReasonWaitingForMigrationTarget))).To(BeFalse())
		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhasePending))
	})

	It("fails the operation when the machine itself cannot be migrated", func() {
		vmop := &v1alpha2.VirtualMachineOperation{}
		h := LifecycleHandler{}

		Expect(h.canExecute(vmop, vmWithMigratable(metav1.ConditionFalse, vmcondition.ReasonDisksNotMigratable))).To(BeFalse())
		Expect(vmop.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
	})
})
