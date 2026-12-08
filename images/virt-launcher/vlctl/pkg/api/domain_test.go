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

package api_test

import (
	"encoding/json"
	"encoding/xml"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"vlctl/pkg/api"
)

func aliasJSON(alias *api.Alias) string {
	b, err := json.Marshal(alias)
	Expect(err).NotTo(HaveOccurred())
	return string(b)
}

var _ = Describe("Alias", func() {
	It("strips the user prefix from a device alias in the domain XML", func() {
		var dev api.MemoryDevice
		Expect(xml.Unmarshal([]byte(`<memory><alias name="ua-mem0"/></memory>`), &dev)).To(Succeed())

		Expect(aliasJSON(dev.Alias)).To(Equal(`{"Name":"mem0","UserDefined":true}`))
	})

	It("keeps a libvirt alias as is", func() {
		var dev api.MemoryDevice
		Expect(xml.Unmarshal([]byte(`<memory><alias name="dimm0"/></memory>`), &dev)).To(Succeed())

		Expect(aliasJSON(dev.Alias)).To(Equal(`{"Name":"dimm0","UserDefined":false}`))
	})

	It("fails on a malformed alias element", func() {
		var dev api.MemoryDevice
		Expect(xml.Unmarshal([]byte(`<memory><alias name="a"></memory>`), &dev)).NotTo(Succeed())
	})

	It("keeps the name and the user flag through JSON", func() {
		const encoded = `{"Name":"mem0","UserDefined":true}`

		var alias api.Alias
		Expect(json.Unmarshal([]byte(encoded), &alias)).To(Succeed())
		Expect(aliasJSON(&alias)).To(Equal(encoded))
	})

	It("fails on malformed JSON", func() {
		var alias api.Alias
		Expect(json.Unmarshal([]byte(`{"Name":1}`), &alias)).NotTo(Succeed())
	})
})
