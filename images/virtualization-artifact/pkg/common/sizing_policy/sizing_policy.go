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

package sizingpolicy

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

func FormatCoreFractionValues(cf []v1alpha2.CoreFractionValue) []string {
	result := make([]string, len(cf))
	for i, v := range cf {
		result[i] = fmt.Sprintf("%d%%", v)
	}

	return result
}

// MinCoreFraction and MaxCoreFraction bound the coreFraction percentage, matching
// the CoreFractionValue kubebuilder validation (1..100).
const (
	MinCoreFraction = 1
	MaxCoreFraction = 100
)

// MaxAutoCoreFraction is the ceiling the autoscaler may pick. It stays strictly
// below MaxCoreFraction on purpose: at 100% the launcher pod's CPU requests equal
// its limits, so the pod is Guaranteed, while any lower value keeps it Burstable.
// Kubernetes forbids an in-place resize from changing a pod's QoS class, so the
// whole autoscaling range must live in a single class — Burstable, i.e. below 100%.
const MaxAutoCoreFraction = 99

// SeedAutoCoreFractionTarget is the starting share for a VM with no CPU history.
const SeedAutoCoreFractionTarget = 10

// MatchSizingPolicy returns the sizing policy whose cores range contains the given
// number of cores, or nil if the class has none or no range matches. The returned
// policy is a deep copy and safe to retain.
func MatchSizingPolicy(class *v1alpha2.VirtualMachineClass, cores int) *v1alpha2.SizingPolicy {
	if class == nil {
		return nil
	}

	for _, sp := range class.Spec.SizingPolicies {
		if sp.Cores == nil {
			continue
		}

		if cores >= sp.Cores.Min && cores <= sp.Cores.Max {
			return sp.DeepCopy()
		}
	}

	return nil
}

// NeededCoreFraction returns the smallest coreFraction percentage whose CPU
// requests (cores * fraction%) cover targetMilliCPU. cores*1000m equals 100%, so
// the raw percentage is targetMilliCPU / (cores*10), rounded up. The result is
// clamped to [MinCoreFraction, MaxAutoCoreFraction]: this feeds the autoscaler, so
// it must never reach 100% and flip the pod to Guaranteed (see MaxAutoCoreFraction).
// cores must be positive.
func NeededCoreFraction(cores int, targetMilliCPU int64) int {
	if cores <= 0 {
		return MaxAutoCoreFraction
	}

	denom := int64(cores) * 10
	fraction := int((targetMilliCPU + denom - 1) / denom) // ceil division

	return clamp(fraction, MinCoreFraction, MaxAutoCoreFraction)
}

// MaxAllowedCoreFraction returns the largest coreFraction percentage allowed by
// the sizing policy matching cores, or MaxCoreFraction (100) when there is no
// matching policy or it lists no fractions.
func MaxAllowedCoreFraction(class *v1alpha2.VirtualMachineClass, cores int) int {
	sp := MatchSizingPolicy(class, cores)
	if sp == nil || len(sp.CoreFractions) == 0 {
		return MaxCoreFraction
	}

	max := MinCoreFraction
	for _, f := range sp.CoreFractions {
		if int(f) > max {
			max = int(f)
		}
	}

	return max
}

// MinAutoCoreFractionSteps requires room for at least one change in the automatic range.
const MinAutoCoreFractionSteps = 2

// AutoCoreFractionRange uses the endpoints of the manual list. A lower
// bound above the ceiling means the class permits only 100%.
func AutoCoreFractionRange(sp *v1alpha2.SizingPolicy) (int, int) {
	if sp == nil || len(sp.CoreFractions) == 0 {
		return MinCoreFraction, MaxAutoCoreFraction
	}

	return int(slices.Min(sp.CoreFractions)), min(int(slices.Max(sp.CoreFractions)), MaxAutoCoreFraction)
}

func CanAutoscaleCoreFraction(sp *v1alpha2.SizingPolicy) bool {
	lo, hi := AutoCoreFractionRange(sp)
	return hi-lo+1 >= MinAutoCoreFractionSteps
}

// BoundAutoCoreFraction preserves the current value when autoscaling is unavailable.
func BoundAutoCoreFraction(sp *v1alpha2.SizingPolicy, value int) int {
	lo, hi := AutoCoreFractionRange(sp)
	if lo >= hi {
		return value
	}

	return clamp(value, lo, hi)
}

func SeedAutoCoreFraction(class *v1alpha2.VirtualMachineClass, cores int) int {
	return BoundAutoCoreFraction(MatchSizingPolicy(class, cores), SeedAutoCoreFractionTarget)
}

// EffectiveCoreFraction returns the explicit share or the recommendation for any automatic mode.
// Before the first recommendation, a running or migrating VM with the same core count
// keeps its usable share within class bounds. Other VMs start with the class-bounded seed.
func EffectiveCoreFraction(vm *v1alpha2.VirtualMachine, class *v1alpha2.VirtualMachineClass) string {
	if !v1alpha2.IsAutoCoreFraction(vm.Spec.CPU.CoreFraction) {
		return vm.Spec.CPU.CoreFraction
	}

	if recommended := RecommendedCoreFraction(vm); recommended != "" {
		return recommended
	}

	// Enabling automation on a running VM must not resize it just because
	// the first recommendation has not arrived yet.
	cpu := vm.Status.Resources.CPU
	running := vm.Status.Phase == v1alpha2.MachineRunning || vm.Status.Phase == v1alpha2.MachineMigrating

	if running && cpu.Cores == vm.Spec.CPU.Cores {
		share, err := ParsePercent(cpu.CoreFraction)
		if err == nil && share >= MinCoreFraction && share <= MaxAutoCoreFraction {
			return fmt.Sprintf("%d%%", BoundAutoCoreFraction(MatchSizingPolicy(class, cpu.Cores), share))
		}
	}

	return fmt.Sprintf("%d%%", SeedAutoCoreFraction(class, vm.Spec.CPU.Cores))
}

// RecommendedCoreFraction returns the coreFraction the autoscaler asks for
// (status.recommendedResources.cpu.coreFraction), or an empty string when it has not set
// one.
func RecommendedCoreFraction(vm *v1alpha2.VirtualMachine) string {
	if vm == nil || vm.Status.RecommendedResources == nil {
		return ""
	}

	return vm.Status.RecommendedResources.CPU.CoreFraction
}

// SetRecommendedCoreFraction publishes the recommended CPU share. An empty share clears
// the recommendation when the VM leaves automatic mode.
func SetRecommendedCoreFraction(vm *v1alpha2.VirtualMachine, coreFraction string) {
	if coreFraction == "" {
		vm.Status.RecommendedResources = nil
		return
	}

	if vm.Status.RecommendedResources == nil {
		vm.Status.RecommendedResources = &v1alpha2.RecommendedResourcesStatus{}
	}

	vm.Status.RecommendedResources.CPU.CoreFraction = coreFraction
}

// ParsePercent parses a "N%" string into its integer percentage.
func ParsePercent(s string) (int, error) {
	return strconv.Atoi(strings.TrimSuffix(s, "%"))
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}

	if v > hi {
		return hi
	}

	return v
}
