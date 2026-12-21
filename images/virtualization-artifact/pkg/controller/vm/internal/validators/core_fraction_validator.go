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

package validators

import (
	"context"
	"fmt"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/component-base/featuregate"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	sizingpolicy "github.com/deckhouse/virtualization-controller/pkg/common/sizing_policy"
	"github.com/deckhouse/virtualization-controller/pkg/featuregates"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

// CoreFractionValidator checks the same prerequisites as the controller for all automatic modes.
// Without in-place resizing each adjustment could require a restart.
type CoreFractionValidator struct {
	client      client.Client
	featureGate featuregate.FeatureGate
}

func NewCoreFractionValidator(client client.Client, featureGate featuregate.FeatureGate) *CoreFractionValidator {
	return &CoreFractionValidator{client: client, featureGate: featureGate}
}

func (v *CoreFractionValidator) ValidateCreate(ctx context.Context, vm *v1alpha2.VirtualMachine) (admission.Warnings, error) {
	return nil, v.validate(ctx, nil, vm)
}

func (v *CoreFractionValidator) ValidateUpdate(ctx context.Context, oldVM, newVM *v1alpha2.VirtualMachine) (admission.Warnings, error) {
	return nil, v.validate(ctx, oldVM, newVM)
}

func (v *CoreFractionValidator) validate(ctx context.Context, oldVM, newVM *v1alpha2.VirtualMachine) error {
	if !v1alpha2.IsAutoCoreFraction(newVM.Spec.CPU.CoreFraction) {
		return nil
	}

	// Unrelated updates must work even when autoscaling becomes unavailable.
	if oldVM != nil && oldVM.Spec.CPU.CoreFraction == newVM.Spec.CPU.CoreFraction &&
		oldVM.Spec.CPU.Cores == newVM.Spec.CPU.Cores &&
		oldVM.Spec.VirtualMachineClassName == newVM.Spec.VirtualMachineClassName {
		return nil
	}

	// The value may not be the user's own: a VirtualMachineClass with
	// `defaultCoreFraction: Auto` puts it on every VM created without an explicit core
	// fraction, so both messages point at where to set another value.
	if !v.featureGate.Enabled(featuregates.VerticalVirtualMachineAutoscaler) {
		return fmt.Errorf("automatic CPU core fraction (spec.cpu.coreFraction: %q) is unavailable: automatic CPU share selection is disabled in this cluster or unavailable in this edition; set an explicit core fraction (spec.cpu.coreFraction) instead", newVM.Spec.CPU.CoreFraction)
	}

	if !v.featureGate.Enabled(featuregates.HotplugCPUAndMemoryWithInPlaceResize) {
		return fmt.Errorf("automatic CPU core fraction (spec.cpu.coreFraction: %q) requires the in-place CPU and memory resize feature to be enabled; set an explicit core fraction (spec.cpu.coreFraction) instead", newVM.Spec.CPU.CoreFraction)
	}

	return v.validateSizingPolicy(ctx, newVM)
}

func (v *CoreFractionValidator) validateSizingPolicy(ctx context.Context, vm *v1alpha2.VirtualMachine) error {
	class := &v1alpha2.VirtualMachineClass{}
	if err := v.client.Get(ctx, types.NamespacedName{Name: vm.Spec.VirtualMachineClassName}, class); err != nil {
		if k8serrors.IsNotFound(err) {
			// The class may be created later: the VM waits in Pending until then, and the
			// autoscaler picks the policy up once it exists.
			return nil
		}

		return fmt.Errorf("get VirtualMachineClass %q: %w", vm.Spec.VirtualMachineClassName, err)
	}

	policy := sizingpolicy.MatchSizingPolicy(class, vm.Spec.CPU.Cores)
	if policy == nil || sizingpolicy.CanAutoscaleCoreFraction(policy) {
		return nil
	}

	lo, hi := sizingpolicy.AutoCoreFractionRange(policy)

	allowed := "no core fraction below 100%"
	if lo == hi {
		allowed = fmt.Sprintf("a single core fraction below 100%% (%d%%)", lo)
	}

	return fmt.Errorf("automatic CPU core fraction (spec.cpu.coreFraction: %q) cannot be used with the VirtualMachineClass %q: its sizing policy for %d cores leaves %s, so there is nothing to scale between (100%% is never used automatically: it would make the virtual machine impossible to resize without a reboot); set an explicit core fraction (spec.cpu.coreFraction) instead",
		vm.Spec.CPU.CoreFraction, class.Name, vm.Spec.CPU.Cores, allowed)
}
