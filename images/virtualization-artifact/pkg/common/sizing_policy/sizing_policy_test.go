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

package sizingpolicy

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

func fractions(vals ...int) []v1alpha2.CoreFractionValue {
	out := make([]v1alpha2.CoreFractionValue, len(vals))
	for i, v := range vals {
		out[i] = v1alpha2.CoreFractionValue(v)
	}

	return out
}

// classWith builds a VMClass with one sizing policy for the [1,max] cores range
// and the given allowed coreFractions.
func classWith(max int, cfs ...int) *v1alpha2.VirtualMachineClass {
	return &v1alpha2.VirtualMachineClass{
		Spec: v1alpha2.VirtualMachineClassSpec{
			SizingPolicies: []v1alpha2.SizingPolicy{
				{
					Cores:         &v1alpha2.SizingPolicyCores{Min: 1, Max: max},
					CoreFractions: fractions(cfs...),
				},
			},
		},
	}
}

var _ = Describe("FormatCoreFractionValues", func() {
	It("formats values as percentages", func() {
		Expect(FormatCoreFractionValues(fractions(25, 50, 100))).To(Equal([]string{"25%", "50%", "100%"}))
	})

	It("returns an empty slice for no values", func() {
		Expect(FormatCoreFractionValues(nil)).To(BeEmpty())
	})
})

var _ = Describe("MatchSizingPolicy", func() {
	It("returns nil when the class is nil", func() {
		Expect(MatchSizingPolicy(nil, 4)).To(BeNil())
	})

	It("returns the policy whose range contains cores (inclusive bounds)", func() {
		class := &v1alpha2.VirtualMachineClass{
			Spec: v1alpha2.VirtualMachineClassSpec{
				SizingPolicies: []v1alpha2.SizingPolicy{
					{Cores: &v1alpha2.SizingPolicyCores{Min: 1, Max: 4}, CoreFractions: fractions(25)},
					{Cores: &v1alpha2.SizingPolicyCores{Min: 5, Max: 8}, CoreFractions: fractions(50)},
				},
			},
		}
		Expect(MatchSizingPolicy(class, 1).CoreFractions).To(Equal(fractions(25)))
		Expect(MatchSizingPolicy(class, 4).CoreFractions).To(Equal(fractions(25)))
		Expect(MatchSizingPolicy(class, 5).CoreFractions).To(Equal(fractions(50)))
	})

	It("returns nil when no range matches", func() {
		Expect(MatchSizingPolicy(classWith(2), 4)).To(BeNil())
	})

	It("skips policies without a cores range", func() {
		class := &v1alpha2.VirtualMachineClass{
			Spec: v1alpha2.VirtualMachineClassSpec{
				SizingPolicies: []v1alpha2.SizingPolicy{{CoreFractions: fractions(10)}},
			},
		}
		Expect(MatchSizingPolicy(class, 4)).To(BeNil())
	})

	It("returns a deep copy that does not alias the class", func() {
		class := classWith(8, 25)
		got := MatchSizingPolicy(class, 4)
		got.CoreFractions[0] = 99
		Expect(class.Spec.SizingPolicies[0].CoreFractions[0]).To(Equal(v1alpha2.CoreFractionValue(25)))
	})
})

var _ = Describe("NeededCoreFraction", func() {
	DescribeTable("inverts a CPU target into the covering fraction",
		func(cores int, targetMilli int64, expected int) {
			Expect(NeededCoreFraction(cores, targetMilli)).To(Equal(expected))
		},
		Entry("exact multiple", 4, int64(2000), 50), // 2000 / (4*10) = 50
		Entry("rounds up", 4, int64(1370), 35),      // ceil(1370/40) = 35
		Entry("rounds up small remainder", 4, int64(2001), 51),
		Entry("clamps below to the minimum", 4, int64(1), 1),
		Entry("clamps above to the autoscaling ceiling", 4, int64(8000), MaxAutoCoreFraction),
		Entry("single core", 1, int64(250), 25),
	)

	It("returns the autoscaling ceiling for a non-positive core count", func() {
		Expect(NeededCoreFraction(0, 1000)).To(Equal(MaxAutoCoreFraction))
		Expect(NeededCoreFraction(-1, 1000)).To(Equal(MaxAutoCoreFraction))
	})
})

var _ = Describe("MaxAllowedCoreFraction", func() {
	It("returns 100 when the class is nil", func() {
		Expect(MaxAllowedCoreFraction(nil, 4)).To(Equal(MaxCoreFraction))
	})

	It("returns 100 when no policy matches", func() {
		Expect(MaxAllowedCoreFraction(classWith(2, 25, 50), 4)).To(Equal(MaxCoreFraction))
	})

	It("returns 100 when the matching policy lists no fractions", func() {
		Expect(MaxAllowedCoreFraction(classWith(8), 4)).To(Equal(MaxCoreFraction))
	})

	It("returns the largest allowed fraction", func() {
		Expect(MaxAllowedCoreFraction(classWith(8, 25, 75, 50), 4)).To(Equal(75))
	})
})

var _ = Describe("BoundAutoCoreFraction", func() {
	DescribeTable("uses the full interval", func(values []v1alpha2.CoreFractionValue, raw, want int) {
		Expect(BoundAutoCoreFraction(&v1alpha2.SizingPolicy{CoreFractions: values}, raw)).To(Equal(want))
	},
		Entry("no list", fractions(), 1, 1),
		Entry("between endpoints", fractions(50, 10, 10), 31, 31),
		Entry("below the minimum", fractions(25, 75), 1, 25),
		Entry("above the maximum", fractions(25, 75), 98, 75),
		Entry("100 percent ceiling", fractions(50, 100), 100, 99),
		Entry("unavailable range", fractions(100), 42, 42),
	)
})

var _ = Describe("CanAutoscaleCoreFraction", func() {
	policyWith := func(fractions ...v1alpha2.CoreFractionValue) *v1alpha2.SizingPolicy {
		return &v1alpha2.SizingPolicy{
			Cores:         &v1alpha2.SizingPolicyCores{Min: 1, Max: 8},
			CoreFractions: fractions,
		}
	}

	It("allows a policy with two usable steps", func() {
		Expect(CanAutoscaleCoreFraction(policyWith(25, 50))).To(BeTrue())
	})

	It("allows a policy that constrains no fraction", func() {
		Expect(CanAutoscaleCoreFraction(policyWith())).To(BeTrue())
		Expect(CanAutoscaleCoreFraction(nil)).To(BeTrue())
	})

	It("rejects a policy with a single fraction", func() {
		Expect(CanAutoscaleCoreFraction(policyWith(50))).To(BeFalse())
	})

	It("allows a range up to 99%", func() {
		Expect(CanAutoscaleCoreFraction(policyWith(50, 100))).To(BeTrue())
		Expect(CanAutoscaleCoreFraction(policyWith(99, 100))).To(BeFalse())
	})

	It("rejects a policy offering only 100%", func() {
		Expect(CanAutoscaleCoreFraction(policyWith(100))).To(BeFalse())
	})
})

var _ = Describe("SeedAutoCoreFraction", func() {
	It("returns the seed target when no policy matches", func() {
		// The default grid contains 10% itself.
		Expect(SeedAutoCoreFraction(nil, 4)).To(Equal(SeedAutoCoreFractionTarget))
	})

	It("bounds a new VM by both endpoints", func() {
		Expect(SeedAutoCoreFraction(classWith(8, 20, 80), 4)).To(Equal(20))
		Expect(SeedAutoCoreFraction(classWith(8, 5, 8), 4)).To(Equal(8))
	})

	It("returns the step closest to the seed target", func() {
		// The range starts at 25%.
		Expect(SeedAutoCoreFraction(classWith(8, 100, 25, 75, 50), 4)).To(Equal(25))
	})

	It("starts between the endpoints", func() {
		Expect(SeedAutoCoreFraction(classWith(8, 5, 15), 4)).To(Equal(10))
	})

	It("falls back to the seed target when the policy leaves no step", func() {
		// A policy offering only 100% cannot autoscale at all and is rejected by the
		// webhooks; a VM that ended up on it anyway seeds at the 10% target.
		Expect(SeedAutoCoreFraction(classWith(8, 100), 4)).To(Equal(SeedAutoCoreFractionTarget))
	})
})

var _ = Describe("EffectiveCoreFraction", func() {
	autoVM := func(cores int, autoStatus string) *v1alpha2.VirtualMachine {
		vm := &v1alpha2.VirtualMachine{
			Spec: v1alpha2.VirtualMachineSpec{CPU: v1alpha2.CPUSpec{Cores: cores, CoreFraction: v1alpha2.CoreFractionAuto}},
		}
		SetRecommendedCoreFraction(vm, autoStatus)

		return vm
	}

	DescribeTable("chooses the first share before receiving a recommendation", func(phase v1alpha2.MachinePhase, cores int, share, want string) {
		vm := autoVM(4, "")
		vm.Status.Phase = phase
		vm.Status.Resources.CPU = v1alpha2.CPUStatus{Cores: cores, CoreFraction: share}
		Expect(EffectiveCoreFraction(vm, classWith(8, 20, 80))).To(Equal(want))
	},
		Entry("running", v1alpha2.MachineRunning, 4, "30%", "30%"),
		Entry("live migration", v1alpha2.MachineMigrating, 4, "30%", "30%"),
		Entry("lower bound", v1alpha2.MachineRunning, 4, "5%", "20%"),
		Entry("upper bound", v1alpha2.MachineRunning, 4, "90%", "80%"),
		Entry("restart from dedicated share", v1alpha2.MachineRunning, 4, "100%", "20%"),
		Entry("new VM", v1alpha2.MachinePending, 4, "30%", "20%"),
		Entry("changed core count", v1alpha2.MachineRunning, 2, "30%", "20%"),
		Entry("missing", v1alpha2.MachineRunning, 4, "", "20%"),
	)
	It("returns the spec value verbatim when not auto", func() {
		vm := &v1alpha2.VirtualMachine{Spec: v1alpha2.VirtualMachineSpec{CPU: v1alpha2.CPUSpec{Cores: 4, CoreFraction: "50%"}}}
		Expect(EffectiveCoreFraction(vm, nil)).To(Equal("50%"))
	})

	It("uses status.recommendedResources.cpu.coreFraction when auto and it is set", func() {
		Expect(EffectiveCoreFraction(autoVM(4, "60%"), classWith(8, 25, 50, 100))).To(Equal("60%"))
	})

	It("falls back to the autoscaling seed when auto and status is empty", func() {
		// Steps [25,50,75]; the seed is the one closest to 10%.
		Expect(EffectiveCoreFraction(autoVM(4, ""), classWith(8, 25, 75, 50))).To(Equal("25%"))
	})

	It("starts at 10% for eight cores without a policy", func() {
		Expect(EffectiveCoreFraction(autoVM(8, ""), nil)).To(Equal("10%"))
	})
})

var _ = Describe("ParsePercent", func() {
	It("parses a percentage string", func() {
		v, err := ParsePercent("42%")
		Expect(err).ToNot(HaveOccurred())
		Expect(v).To(Equal(42))
	})

	It("parses a bare number", func() {
		v, err := ParsePercent("42")
		Expect(err).ToNot(HaveOccurred())
		Expect(v).To(Equal(42))
	})

	It("errors on a non-numeric value", func() {
		_, err := ParsePercent("auto")
		Expect(err).To(HaveOccurred())
	})
})
