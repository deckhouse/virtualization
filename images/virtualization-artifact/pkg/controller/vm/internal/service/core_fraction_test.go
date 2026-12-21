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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	sizingpolicy "github.com/deckhouse/virtualization-controller/pkg/common/sizing_policy"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

// vm builds an autoscaled VM whose current effective coreFraction is carried in
// status.recommendedResources.cpu.coreFraction. With cores=4 each coreFraction percent maps to 40m.
func vm(cores int, current string) *v1alpha2.VirtualMachine {
	out := &v1alpha2.VirtualMachine{
		Spec: v1alpha2.VirtualMachineSpec{
			CPU: v1alpha2.CPUSpec{Cores: cores, CoreFraction: v1alpha2.CoreFractionAuto},
		},
	}
	sizingpolicy.SetRecommendedCoreFraction(out, current)

	return out
}

func classWithFractions(max int, fractions ...int) *v1alpha2.VirtualMachineClass {
	cf := make([]v1alpha2.CoreFractionValue, len(fractions))
	for i, f := range fractions {
		cf[i] = v1alpha2.CoreFractionValue(f)
	}

	return &v1alpha2.VirtualMachineClass{
		Spec: v1alpha2.VirtualMachineClassSpec{
			SizingPolicies: []v1alpha2.SizingPolicy{
				{
					Cores:         &v1alpha2.SizingPolicyCores{Min: 1, Max: max},
					CoreFractions: cf,
				},
			},
		},
	}
}

var _ = Describe("CoreFractionService", func() {
	s := NewCoreFractionService()

	DescribeTable("applies profile thresholds inside a sparse class", func(mode, current string, rec Recommendation, want int) {
		machine := vm(4, current)
		machine.Spec.CPU.CoreFraction = mode
		decision, err := s.Calculate(machine, classWithFractions(8, 10, 50), rec)
		Expect(err).NotTo(HaveOccurred())
		Expect(decision.DesiredCoreFraction).To(Equal(want))
	},
		Entry("normal", v1alpha2.CoreFractionAuto, "10%", Recommendation{1200, 1000, 1600}, 30),
		Entry("performance grows before the lower bound", v1alpha2.CoreFractionAutoPerformance, "25%", Recommendation{1200, 1000, 1600}, 45),
		Entry("performance holds at target", v1alpha2.CoreFractionAutoPerformance, "30%", Recommendation{1200, 1000, 1600}, 30),
		Entry("performance holds at scaled upper bound", v1alpha2.CoreFractionAutoPerformance, "45%", Recommendation{1000, 800, 1200}, 45),
		Entry("performance shrinks", v1alpha2.CoreFractionAutoPerformance, "50%", Recommendation{1000, 800, 1200}, 38),
		Entry("economy waits", v1alpha2.CoreFractionAutoEconomy, "10%", Recommendation{1200, 800, 1600}, 10),
		Entry("economy grows past a fractional threshold", v1alpha2.CoreFractionAutoEconomy, "10%", Recommendation{1201, 801, 1600}, 16),
		Entry("economy shrinks", v1alpha2.CoreFractionAutoEconomy, "40%", Recommendation{1200, 1000, 1600}, 15),
		Entry("incomplete", v1alpha2.CoreFractionAutoPerformance, "10%", Recommendation{1200, 0, 1600}, 10),
		Entry("unordered", v1alpha2.CoreFractionAutoEconomy, "40%", Recommendation{1200, 1400, 1600}, 40),
	)

	Context("anti-flapping via the recommended range", func() {
		It("holds still while the current request is within [LowerBound, UpperBound]", func() {
			// current 50% -> 2000m, inside [1600, 2400]; the target is ignored.
			d, err := s.Calculate(vm(4, "50%"), nil, Recommendation{TargetMilli: 3000, LowerMilli: 1600, UpperMilli: 2400})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.Direction).To(Equal(DirectionNone))
			Expect(d.CurrentCoreFraction).To(Equal(50))
		})

		It("does not act when the recommendation carries no bounds", func() {
			d, err := s.Calculate(vm(4, "10%"), nil, Recommendation{TargetMilli: 4000})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.Direction).To(Equal(DirectionNone))
		})
	})

	Context("scaling up when below the lower bound", func() {
		It("rounds up to a whole percent without a policy", func() {
			d, err := s.Calculate(vm(4, "10%"), nil, Recommendation{TargetMilli: 1370, LowerMilli: 1000, UpperMilli: 2000})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.DesiredCoreFraction).To(Equal(35))
			Expect(d.Direction).To(Equal(DirectionUp))
		})

		It("clamps an oversized target down to the autoscaling ceiling (99)", func() {
			// current 50% -> 2000m < 3000 lower; target 8000m -> raw 200 -> clamp 99.
			d, err := s.Calculate(vm(4, "50%"), nil, Recommendation{TargetMilli: 8000, LowerMilli: 3000, UpperMilli: 4000})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.DesiredCoreFraction).To(Equal(99))
			Expect(d.Direction).To(Equal(DirectionUp))
		})

		It("uses a percentage between listed values", func() {
			class := classWithFractions(8, 25, 50, 75, 100)
			d, err := s.Calculate(vm(4, "25%"), class, Recommendation{TargetMilli: 1370, LowerMilli: 1600, UpperMilli: 2400})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.DesiredCoreFraction).To(Equal(35))
			Expect(d.Direction).To(Equal(DirectionUp))
		})

		It("holds at the largest allowed value when the target exceeds it", func() {
			class := classWithFractions(8, 25, 50)
			d, err := s.Calculate(vm(4, "25%"), class, Recommendation{TargetMilli: 3000, LowerMilli: 1600, UpperMilli: 2400})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.DesiredCoreFraction).To(Equal(50))
			Expect(d.Direction).To(Equal(DirectionUp))
		})

		It("never picks a policy's 100%, holding at the step below it", func() {
			class := classWithFractions(8, 25, 50, 100)
			// The range extends to 99% even when only 100% is listed above 50%.
			d, err := s.Calculate(vm(4, "25%"), class, Recommendation{TargetMilli: 8000, LowerMilli: 1600, UpperMilli: 2400})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.DesiredCoreFraction).To(Equal(99))
			Expect(d.Direction).To(Equal(DirectionUp))
		})

		It("also reaches an explicit 99%", func() {
			class := classWithFractions(8, 25, 50, 99, 100)
			// current 25% -> 1000m < 1600 lower; target 8000m -> raw 99% -> the policy's 99%.
			d, err := s.Calculate(vm(4, "25%"), class, Recommendation{TargetMilli: 8000, LowerMilli: 1600, UpperMilli: 2400})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.DesiredCoreFraction).To(Equal(99))
			Expect(d.Direction).To(Equal(DirectionUp))
		})

		It("ignores a policy whose cores range does not match", func() {
			class := classWithFractions(2, 25, 50) // VM has 4 cores, out of range.
			d, err := s.Calculate(vm(4, "25%"), class, Recommendation{TargetMilli: 1370, LowerMilli: 1600, UpperMilli: 2400})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.DesiredCoreFraction).To(Equal(35))
		})
	})

	Context("scaling down when above the upper bound", func() {
		It("moves to the target below the current value", func() {
			d, err := s.Calculate(vm(4, "90%"), nil, Recommendation{TargetMilli: 1400, LowerMilli: 1000, UpperMilli: 2000})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.DesiredCoreFraction).To(Equal(35))
			Expect(d.Direction).To(Equal(DirectionDown))
		})

		It("rounds a tiny target up to one percent", func() {
			d, err := s.Calculate(vm(4, "50%"), nil, Recommendation{TargetMilli: 1, LowerMilli: 40, UpperMilli: 100})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.DesiredCoreFraction).To(Equal(1))
			Expect(d.Direction).To(Equal(DirectionDown))
		})
	})

	Context("edge cases", func() {
		It("falls back to the autoscaling seed when the desired value is empty", func() {
			d, err := s.Calculate(vm(4, ""), nil, Recommendation{TargetMilli: 400, LowerMilli: 300, UpperMilli: 500})
			Expect(err).ToNot(HaveOccurred())
			Expect(d.CurrentCoreFraction).To(Equal(10))
			Expect(d.Direction).To(Equal(DirectionNone))
		})

		It("errors on a non-positive core count", func() {
			_, err := s.Calculate(vm(0, "50%"), nil, Recommendation{TargetMilli: 1000, LowerMilli: 1, UpperMilli: 2})
			Expect(err).To(HaveOccurred())
		})

		It("errors on an unparsable coreFraction", func() {
			_, err := s.Calculate(vm(4, "bogus"), nil, Recommendation{TargetMilli: 1000, LowerMilli: 1, UpperMilli: 2})
			Expect(err).To(HaveOccurred())
		})
	})
})
