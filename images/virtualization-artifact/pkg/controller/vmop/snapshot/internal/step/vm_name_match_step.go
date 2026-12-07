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

package step

import (
	"context"
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common/object"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service/restorer"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service/restorer/common"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmopcondition"
)

// VMNameMatchStep fails a Restore if spec.virtualMachineName doesn't match the VM name in the snapshot manifest.
// This prevents an unrelated VM from entering maintenance mode.
type VMNameMatchStep struct {
	client client.Client
}

func NewVMNameMatchStep(client client.Client) *VMNameMatchStep {
	return &VMNameMatchStep{client: client}
}

func (s VMNameMatchStep) Take(ctx context.Context, vmop *v1alpha2.VirtualMachineOperation) (*reconcile.Result, error) {
	// Exit early if restore is already in progress.
	maintenanceMode, found := conditions.GetCondition(vmopcondition.TypeMaintenanceMode, vmop.Status.Conditions)
	if (found && maintenanceMode.Status == metav1.ConditionTrue) || vmop.Status.Resources != nil {
		return nil, nil
	}

	vmSnapshotKey := types.NamespacedName{Namespace: vmop.Namespace, Name: vmop.Spec.Restore.VirtualMachineSnapshotName}

	vmSnapshot, err := object.FetchObject(ctx, vmSnapshotKey, s.client, &v1alpha2.VirtualMachineSnapshot{})
	if err != nil {
		return &reconcile.Result{}, err
	}

	if vmSnapshot == nil {
		return &reconcile.Result{}, fmt.Errorf("virtual machine snapshot %q is not found", vmSnapshotKey.Name)
	}

	manifestReader, err := restorer.NewManifestReader(ctx, s.client, vmSnapshot)
	if err != nil {
		if errors.Is(err, common.ErrQueueing) {
			return &reconcile.Result{RequeueAfter: boundContentRequeueAfter}, nil
		}

		return &reconcile.Result{}, err
	}

	vm, err := manifestReader.RestoreVirtualMachine(ctx)
	if err != nil {
		return &reconcile.Result{}, fmt.Errorf("failed to read the virtual machine from the snapshot %q: %w", vmSnapshot.Name, err)
	}

	if vm == nil || vm.Name == "" {
		return &reconcile.Result{}, fmt.Errorf("cannot determine the virtual machine of the snapshot %q: the snapshot has no virtual machine name", vmSnapshot.Name)
	}

	if vm.Name != vmop.Spec.VirtualMachine {
		return &reconcile.Result{}, fmt.Errorf(
			"invalid operation: the virtual machine name %q in the operation does not match the virtual machine %q in the snapshot %q. "+
				"Use a VirtualMachineSnapshotOperation to create a virtual machine with renaming",
			vmop.Spec.VirtualMachine, vm.Name, vmSnapshot.Name,
		)
	}

	return nil, nil
}
