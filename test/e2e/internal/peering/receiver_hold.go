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

package peering

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	intvirt "github.com/deckhouse/virtualization/api/internalvirtualization/v1alpha1"
	"github.com/deckhouse/virtualization/test/e2e/internal/framework"
	"github.com/deckhouse/virtualization/test/e2e/internal/rewrite"
)

const receiverHoldFinalizer = "virtualization.deckhouse.io/e2e-hold-receiver"

// HoldReceiverCleanup adds a finalizer to the request to receive, so that the
// controller cannot remove the request until ReleaseReceiverCleanup.
func (h *PeerMigration) HoldReceiverCleanup() *intvirt.InternalVirtualizationVirtualMachineReceiver {
	GinkgoHelper()

	request := &intvirt.InternalVirtualizationVirtualMachineReceiver{ObjectMeta: metav1.ObjectMeta{Name: h.VM.Name, Namespace: h.Target.Namespace().Name}}
	// Ginkgo supplies a fresh context to release the hold after the spec ends.
	DeferCleanup(h.ReleaseReceiverCleanup, request)
	h.receiverHistory = h.phaseHistories.start(h.Context, h.Target, intvirt.SchemeGroupVersion.WithResource(intvirt.VirtualMachineReceiverResource), request.Name)
	Eventually(h.Context, h.addReceiverHold).WithArguments(request).
		WithTimeout(framework.ShortTimeout).WithPolling(framework.PollingInterval).Should(Succeed(), "hold the request to receive")

	return request
}

func (h *PeerMigration) addReceiverHold(request *intvirt.InternalVirtualizationVirtualMachineReceiver) error {
	// The admission policies let only the service accounts of the module change a request to receive.
	writer := framework.GetClients().ControllerSAClient()
	if err := writer.Get(h.Context, client.ObjectKeyFromObject(request), request); err != nil {
		return err
	}

	controllerutil.AddFinalizer(request, receiverHoldFinalizer)

	return writer.Update(h.Context, request)
}

func (h *PeerMigration) ReleaseReceiverCleanup(ctx context.Context, held *intvirt.InternalVirtualizationVirtualMachineReceiver) {
	GinkgoHelper()
	Eventually(ctx, h.removeReceiverHold).WithArguments(held).
		WithTimeout(framework.ShortTimeout).WithPolling(framework.PollingInterval).Should(Succeed(), "release the request to receive")
}

func (h *PeerMigration) removeReceiverHold(ctx context.Context, held *intvirt.InternalVirtualizationVirtualMachineReceiver) error {
	writer := framework.GetClients().ControllerSAClient()

	current := &intvirt.InternalVirtualizationVirtualMachineReceiver{}
	if err := writer.Get(ctx, client.ObjectKeyFromObject(held), current); err != nil {
		return client.IgnoreNotFound(err)
	}

	if current.UID != held.UID || !controllerutil.RemoveFinalizer(current, receiverHoldFinalizer) {
		return nil
	}

	return client.IgnoreNotFound(writer.Update(ctx, current))
}

// AssertReceiverNotRecreated checks that the held request to receive was deleted and that no other request
// had its name after HoldReceiverCleanup.
func (h *PeerMigration) AssertReceiverNotRecreated(held *intvirt.InternalVirtualizationVirtualMachineReceiver) {
	GinkgoHelper()
	Eventually(h.Context, h.receiverHistory.phases).WithArguments(held.UID).
		WithTimeout(framework.ShortTimeout).WithPolling(framework.PollingInterval).
		Should(ContainElement(deleted), "the held request to receive %s/%s is deleted", held.Namespace, held.Name)
	Expect(h.receiverHistory.uids()).To(ConsistOf(held.UID), "the failed operation must not create the request to receive %s/%s again", held.Namespace, held.Name)
}

// AssertFailedKeepsSourceLocked checks a Failed operation while the held
// request to receive blocks its cleanup.
func (h *PeerMigration) AssertFailedKeepsSourceLocked(op *v1alpha2.VirtualMachineOperation, held *intvirt.InternalVirtualizationVirtualMachineReceiver) {
	GinkgoHelper()

	Eventually(h.Context, func(g Gomega) {
		current := &intvirt.InternalVirtualizationVirtualMachineReceiver{}
		g.Expect(h.Target.GenericClient().Get(h.Context, client.ObjectKeyFromObject(held), current)).To(Succeed())
		g.Expect(current.UID).To(Equal(held.UID), "the failed operation must not create the request to receive again")
		g.Expect(current.DeletionTimestamp).NotTo(BeNil(), "the failed operation must delete the request to receive")
	}).WithTimeout(framework.MiddleTimeout).WithPolling(framework.PollingInterval).
		Should(Succeed(), "the held request to receive %s/%s is in deletion", held.Namespace, held.Name)

	Consistently(h.Context, func(g Gomega) {
		current := &v1alpha2.VirtualMachineOperation{}
		g.Expect(h.Source.GenericClient().Get(h.Context, client.ObjectKeyFromObject(op), current)).To(Succeed())
		g.Expect(current.Status.Phase).To(Equal(v1alpha2.VMOPPhaseFailed))
		g.Expect(current.Finalizers).To(ContainElement(v1alpha2.FinalizerVMOPCleanup))

		kvvm := &rewrite.VirtualMachine{}
		g.Expect(h.Source.RewriteClient().Get(h.Context, h.VM.Name, kvvm, rewrite.InNamespace(h.VM.Namespace))).To(Succeed())
		g.Expect(kvvm.Annotations).To(HaveKeyWithValue(annotations.AnnPeerMigrationVMOP, op.Name))
	}).WithTimeout(peerCleanupStable).WithPolling(framework.PollingInterval).
		Should(Succeed(), "the Failed operation keeps the source VM locked while the request to receive exists")

	err := h.Source.GenericClient().Delete(h.Context, h.VM, client.DryRunAll)
	Expect(err).To(MatchError(ContainSubstring(op.Name)), "the deletion of the locked source VM is rejected")
}
