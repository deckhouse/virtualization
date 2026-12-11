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
	"fmt"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/deckhouse/virtualization-controller/pkg/common/network"
	commonvm "github.com/deckhouse/virtualization-controller/pkg/common/vm"
	commonvmop "github.com/deckhouse/virtualization-controller/pkg/common/vmop"
	"github.com/deckhouse/virtualization-controller/pkg/controller/peering"
	"github.com/deckhouse/virtualization-controller/pkg/featuregates"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

// peerMigrationValidator refuses a migration to a peer cluster that cannot succeed, before anything is
// created in the peer. It needs nothing from the peer: what the peer checks itself, it reports through
// the request to receive.
type peerMigrationValidator struct {
	client    client.Client
	apiReader client.Reader
	peers     pairedPeers
}

// pairedPeers tells whether a project is paired with a peer that offers virtualization to it.
type pairedPeers interface {
	Paired(ctx context.Context, peer, namespace string) error
}

func (v *peerMigrationValidator) ValidateCreate(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) (admission.Warnings, error) {
	if err := checkPeerMigrationType(vmop); err != nil {
		return nil, err
	}

	if commonvmop.PeerName(vmop) == "" {
		return nil, nil
	}

	if !featuregates.Default().Enabled(featuregates.Peering) {
		return nil, errors.New("migrating a VirtualMachine to a peer cluster is not available in this edition")
	}

	if err := v.peers.Paired(ctx, commonvmop.PeerName(vmop), vmop.Namespace); err != nil {
		if errors.Is(err, peering.ErrPeerNotPaired) {
			return nil, fmt.Errorf("the peer cluster %q is not paired with this project or does not support virtual machine migration", commonvmop.PeerName(vmop))
		}

		return nil, fmt.Errorf("failed to check the peer cluster: %w", err)
	}

	return nil, v.validateVM(ctx, types.NamespacedName{Name: vmop.Spec.VirtualMachine, Namespace: vmop.Namespace})
}

func (v *peerMigrationValidator) validateVM(ctx context.Context, key types.NamespacedName) error {
	// An operation can complete before this webhook's cache observes the VM state.
	vm := &v1alpha2.VirtualMachine{}
	if err := v.apiReader.Get(ctx, key, vm); err != nil {
		return fmt.Errorf("failed to get VirtualMachine: %w", err)
	}

	if err := commonvm.PeerMigrationLockError(ctx, v.client, vm); err != nil {
		return err
	}

	return checkPeerMigratable(vm)
}

// checkPeerMigrationType refuses projectPeerName on an operation that does not move the VM to a peer: the
// in-cluster lifecycle would silently run it here instead. The CRD schema already forbids spec.migrate
// outside Migrate; the check keeps an old schema from turning a move into a local migration.
func checkPeerMigrationType(vmop *v1alpha2.VirtualMachineOperation) error {
	if commonvmop.PeerName(vmop) != "" && vmop.Spec.Type != v1alpha2.VMOPTypeMigrate {
		return errors.New("projectPeerName can only be set for the Migrate operation")
	}

	return nil
}

// checkPeerMigratable checks whether the running virtual machine can move to a peer cluster.
func checkPeerMigratable(vm *v1alpha2.VirtualMachine) error {
	if vm.Status.Phase != v1alpha2.MachineRunning {
		return fmt.Errorf("only a running virtual machine can move to a peer cluster, %q is %s", vm.Name, vm.Status.Phase)
	}

	for _, ref := range vm.OwnerReferences {
		if ref.Kind == v1alpha2.VirtualMachinePoolKind {
			return fmt.Errorf("the virtual machine %q is a replica of VirtualMachinePool %q: replicas do not move to a peer cluster", vm.Name, ref.Name)
		}
	}

	if len(vm.Spec.USBDevices) > 0 || len(vm.Spec.PCIDevices) > 0 {
		return fmt.Errorf("the virtual machine %q uses USB or PCI devices of its node: it cannot move to a peer cluster", vm.Name)
	}

	if network.HasAdditionalNetworks(vm.Spec.Networks) {
		return fmt.Errorf("cannot migrate VirtualMachine %q to a peer cluster while it uses additional networks", vm.Name)
	}

	for _, networkStatus := range vm.Status.Networks {
		if networkStatus.Type != v1alpha2.NetworksTypeMain {
			return fmt.Errorf("cannot migrate VirtualMachine %q to a peer cluster until additional network %q is detached", vm.Name, networkStatus.Name)
		}
	}

	for _, bd := range vm.Status.BlockDeviceRefs {
		// Every disk is hot-plugged now; a VirtualMachineBlockDeviceAttachment is what does not move.
		if bd.VirtualMachineBlockDeviceAttachmentName != "" {
			return fmt.Errorf("the disk %q is attached with VirtualMachineBlockDeviceAttachment: detach it before moving to a peer cluster", bd.Name)
		}

		if bd.Kind != v1alpha2.DiskDevice {
			return fmt.Errorf("the %s %q cannot move to a peer cluster: only VirtualDisks move", bd.Kind, bd.Name)
		}
	}

	return nil
}

// lockedVMValidator refuses operations on a VM that moves to a peer cluster or is being received from
// one: the move owns the VM until it ends, and the other operations would race with it.
type lockedVMValidator struct {
	client    client.Client
	apiReader client.Reader
}

func (v *lockedVMValidator) ValidateCreate(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) (admission.Warnings, error) {
	if commonvmop.PeerName(vmop) != "" && vmop.Spec.Type == v1alpha2.VMOPTypeMigrate {
		// The peer migration validator checks the lock and phase on the same VM.
		return nil, nil
	}

	key := types.NamespacedName{Name: vmop.Spec.VirtualMachine, Namespace: vmop.Namespace}

	vm := &v1alpha2.VirtualMachine{}
	if err := v.client.Get(ctx, key, vm); err != nil {
		return nil, client.IgnoreNotFound(err)
	}

	if commonvm.IsReceivingFromPeer(vm) {
		// Completed can reach the caller before the cache observes the unlocked VM.
		vm = &v1alpha2.VirtualMachine{}
		if err := v.apiReader.Get(ctx, key, vm); err != nil {
			return nil, client.IgnoreNotFound(err)
		}
	}

	return nil, commonvm.PeerMigrationLockError(ctx, v.client, vm)
}
