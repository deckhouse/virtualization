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
	"fmt"

	sizingpolicy "github.com/deckhouse/virtualization-controller/pkg/common/sizing_policy"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

// Direction is the way a VM's coreFraction should move.
type Direction int

const (
	DirectionNone Direction = iota
	DirectionUp
	DirectionDown
)

func (d Direction) String() string {
	switch d {
	case DirectionUp:
		return "up"
	case DirectionDown:
		return "down"
	default:
		return "none"
	}
}

// Recommendation is the VPA CPU recommendation for the compute container, in millicores.
type Recommendation struct {
	TargetMilli int64
	LowerMilli  int64
	UpperMilli  int64
}

type Decision struct {
	CurrentCoreFraction int
	DesiredCoreFraction int
	Direction           Direction
}

// CoreFractionService converts the compute container recommendation to a VM CPU share.
type CoreFractionService struct{}

func NewCoreFractionService() *CoreFractionService {
	return &CoreFractionService{}
}

func (s *CoreFractionService) Calculate(vm *v1alpha2.VirtualMachine, class *v1alpha2.VirtualMachineClass, rec Recommendation) (Decision, error) {
	cores := vm.Spec.CPU.Cores
	if cores <= 0 {
		return Decision{}, fmt.Errorf("virtual machine %s/%s has a non-positive core count", vm.GetNamespace(), vm.GetName())
	}

	current, err := sizingpolicy.ParsePercent(sizingpolicy.EffectiveCoreFraction(vm, class))
	if err != nil {
		return Decision{}, fmt.Errorf("parse effective coreFraction of %s/%s: %w", vm.GetNamespace(), vm.GetName(), err)
	}

	hold := Decision{CurrentCoreFraction: current, DesiredCoreFraction: current}
	rec = rec.forProfile(vm.Spec.CPU.CoreFraction, int64(cores)*1000)
	request := int64(cores) * 10 * int64(current)
	below := rec.LowerMilli > 0 && request < rec.LowerMilli
	above := rec.UpperMilli > 0 && request > rec.UpperMilli

	if !below && !above {
		return hold, nil
	}

	raw := sizingpolicy.NeededCoreFraction(cores, rec.TargetMilli)
	desired := sizingpolicy.BoundAutoCoreFraction(sizingpolicy.MatchSizingPolicy(class, cores), raw)

	d := Decision{CurrentCoreFraction: current, DesiredCoreFraction: desired}
	switch {
	case desired > current:
		d.Direction = DirectionUp
	case desired < current:
		d.Direction = DirectionDown
	default:
		d.Direction = DirectionNone
	}

	return d, nil
}

// forProfile keeps the original target as the performance growth threshold.
// Round lower bounds up and upper bounds down to preserve strict comparisons
// against integer requests. Values above twice the VM capacity cannot affect the result.
func (r Recommendation) forProfile(profile string, capacity int64) Recommendation {
	if profile == v1alpha2.CoreFractionAuto {
		return r
	}

	if r.LowerMilli <= 0 || r.LowerMilli > r.TargetMilli || r.TargetMilli > r.UpperMilli {
		return Recommendation{}
	}

	target := min(r.TargetMilli, 2*capacity)

	switch profile {
	case v1alpha2.CoreFractionAutoPerformance:
		return Recommendation{LowerMilli: target, TargetMilli: (3*target + 1) / 2, UpperMilli: 3 * min(r.UpperMilli, 2*capacity) / 2}
	case v1alpha2.CoreFractionAutoEconomy:
		return Recommendation{LowerMilli: (min(r.LowerMilli, 2*capacity) + 1) / 2, TargetMilli: (target + 1) / 2, UpperMilli: target / 2}
	default:
		return r
	}
}
