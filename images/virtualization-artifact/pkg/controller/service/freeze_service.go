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
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/deckhouse/virtualization/api/client/kubeclient"
	coordinationv1alpha1 "github.com/deckhouse/virtualization/api/coordination/v1alpha1"
	subv1alpha2 "github.com/deckhouse/virtualization/api/subresources/v1alpha2"
)

// FreezeService freezes and unfreezes the guest filesystem. A call carries the UID of the
// VirtualMachineAccessClaim it is made for, which the apiserver checks against the access lock; an empty
// UID makes a call outside any claim, which proceeds only while nothing holds the virtual machine.
type FreezeService struct {
	virtClient kubeclient.Client
}

func NewFreezeService(virtClient kubeclient.Client) *FreezeService {
	return &FreezeService{virtClient: virtClient}
}

// Freeze asks the guest to freeze the filesystems of virtualDisks, or all its filesystems.
func (s *FreezeService) Freeze(ctx context.Context, namespace, name string, claimUID types.UID, unfreezeTimeout time.Duration, virtualDisks []string) (*coordinationv1alpha1.FreezeResult, error) {
	result, err := s.virtClient.VirtualMachines(namespace).Freeze(ctx, name, subv1alpha2.VirtualMachineFreeze{
		UnfreezeTimeout: &metav1.Duration{Duration: unfreezeTimeout},
		ClaimUID:        string(claimUID),
		VirtualDisks:    virtualDisks,
	})
	if err != nil {
		return nil, fmt.Errorf("freeze the filesystem of the virtual machine %s/%s: %w", namespace, name, err)
	}

	if result != nil && result.Scope == subv1alpha2.FreezeScopeVirtualDisks {
		return &coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualDisks}, nil
	}

	frozen := &coordinationv1alpha1.FreezeResult{Scope: coordinationv1alpha1.FreezeScopeVirtualMachine}

	if result != nil {
		switch reason := coordinationv1alpha1.FreezeScopeReason(result.Reason); reason {
		case coordinationv1alpha1.FreezeScopeReasonFilesystemSpansOtherDisks,
			coordinationv1alpha1.FreezeScopeReasonFilesystemNotFound,
			coordinationv1alpha1.FreezeScopeReasonFilesystemDisksUnknown,
			coordinationv1alpha1.FreezeScopeReasonFilesystemsChanged:
			frozen.Reason = reason
		}
	}

	return frozen, nil
}

// Unfreeze asks the guest to unfreeze its filesystem.
func (s *FreezeService) Unfreeze(ctx context.Context, namespace, name string, claimUID types.UID) error {
	err := s.virtClient.VirtualMachines(namespace).Unfreeze(ctx, name, subv1alpha2.VirtualMachineUnfreeze{
		ClaimUID: string(claimUID),
	})
	if err != nil {
		return fmt.Errorf("unfreeze the filesystem of the virtual machine %s/%s: %w", namespace, name, err)
	}

	return nil
}
