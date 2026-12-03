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

package deviceclaim

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Names", func() {
	It("names the claim, the template and the request of a device", func() {
		Expect(ClaimName("pci-a")).To(Equal("d8v-pci-a"))
		Expect(TemplateName("pci-a")).To(Equal("d8v-pci-a-template"))
		Expect(RequestName("pci-a")).To(Equal("req-pci-a"))
		Expect(LegacyTemplateName("pci-a")).To(Equal("pci-a-template"))
	})

	DescribeTable("resolves a claim name in either naming",
		func(claimName string) {
			Expect(DeviceName(claimName)).To(Equal("pci-a"))
			Expect(TemplateNameOfClaim(claimName)).To(Equal(claimName + "-template"))
		},
		Entry("legacy name", "pci-a"),
		Entry("name with the prefix", "d8v-pci-a"),
	)

	DescribeTable("DeviceNameOfTemplate",
		func(template, device string, ok bool) {
			gotDevice, gotOK := DeviceNameOfTemplate(template)
			Expect(gotDevice).To(Equal(device))
			Expect(gotOK).To(Equal(ok))
		},
		Entry("legacy template", "pci-a-template", "pci-a", true),
		Entry("template with the prefix", "d8v-pci-a-template", "pci-a", true),
		Entry("prefix without a device name", "d8v--template", "", false),
		Entry("suffix only", "-template", "", false),
		Entry("name without the suffix", "something-else", "", false),
	)
})
