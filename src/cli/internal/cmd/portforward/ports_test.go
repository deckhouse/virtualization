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

package portforward

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestPortForward(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Port Forward Suite")
}

var _ = Describe("parsePorts", func() {
	DescribeTable("reads the local port, the remote port and the protocol",
		func(arg string, expected forwardedPort) {
			Expect(parsePort(arg)).To(Equal(expected))
		},
		Entry("one port is both local and remote", "8080", forwardedPort{local: 8080, remote: 8080, protocol: protocolTCP}),
		Entry("local and remote ports", "8080:80", forwardedPort{local: 8080, remote: 80, protocol: protocolTCP}),
		Entry("UDP", "udp/5353:53", forwardedPort{local: 5353, remote: 53, protocol: protocolUDP}),
		Entry("explicit TCP", "tcp/22", forwardedPort{local: 22, remote: 22, protocol: protocolTCP}),
	)

	DescribeTable("rejects a malformed port",
		func(arg string) {
			_, err := parsePort(arg)
			Expect(err).To(HaveOccurred())
		},
		Entry("no port", ":"),
		Entry("local port is not a number", "http:80"),
		Entry("remote port is not a number", "8080:http"),
	)

	It("reads every port of the command", func() {
		ports, err := parsePorts([]string{"22", "udp/53"})
		Expect(err).NotTo(HaveOccurred())
		Expect(ports).To(Equal([]forwardedPort{
			{local: 22, remote: 22, protocol: protocolTCP},
			{local: 53, remote: 53, protocol: protocolUDP},
		}))
	})

	It("stops at the first malformed port", func() {
		_, err := parsePorts([]string{"22", "ssh"})
		Expect(err).To(HaveOccurred())
	})
})
