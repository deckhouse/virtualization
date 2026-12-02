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

package cdi

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	drapbv1 "k8s.io/kubelet/pkg/apis/dra/v1beta1"
)

const testClaimUID = "3f2b1c00-0000-0000-0000-000000000001"

func claimSpecDevices(deviceName string) PreparedDevices {
	return PreparedDevices{{Device: drapbv1.Device{DeviceName: deviceName}}}
}

var _ = Describe("CreateClaimSpecFile", func() {
	type driver struct {
		class, envPrefix, namePrefix string
	}

	usb := driver{class: "usb", envPrefix: "DRA_USB", namePrefix: USBDeviceNamePrefix}
	pci := driver{class: "pci", envPrefix: "DRA_PCI", namePrefix: PCIDeviceNamePrefix}

	var specDir string

	newManager := func(d driver) Manager {
		m, err := NewManager(specDir, d.class, "dra.virtualization.deckhouse.io", "node-1", d.envPrefix, d.namePrefix)
		Expect(err).NotTo(HaveOccurred())

		return m
	}

	BeforeEach(func() {
		specDir = GinkgoT().TempDir()
	})

	DescribeTable("puts the device name without the driver prefix into the env of the claim",
		func(d driver, deviceName, wantEnv string) {
			Expect(newManager(d).CreateClaimSpecFile(testClaimUID, claimSpecDevices(deviceName))).To(Succeed())

			specs, err := filepath.Glob(filepath.Join(specDir, "*"))
			Expect(err).NotTo(HaveOccurred())
			Expect(specs).To(HaveLen(1))

			content, err := os.ReadFile(specs[0])
			Expect(err).NotTo(HaveOccurred())
			Expect(string(content)).To(ContainSubstring(wantEnv + "=" + testClaimUID))
		},
		Entry("USB device", usb, "usb-c0ffee", "DRA_USB_c0ffee_RESOURCE_CLAIM"),
		Entry("PCI device", pci, "pci-c0ffee", "DRA_PCI_c0ffee_RESOURCE_CLAIM"),
	)

	DescribeTable("rejects a device name without the prefix of the driver",
		func(d driver, deviceName string) {
			err := newManager(d).CreateClaimSpecFile(testClaimUID, claimSpecDevices(deviceName))
			Expect(err).To(MatchError(ContainSubstring(d.namePrefix)))
		},
		Entry("empty name", usb, ""),
		Entry("name shorter than the prefix", usb, "us"),
		Entry("name equal to the prefix without the dash", usb, "usb"),
		Entry("name with a similar prefix", usb, "usbx"),
		Entry("name without a prefix", usb, "device-1"),
		Entry("PCI device name on the USB driver", usb, "pci-c0ffee"),
		Entry("USB device name on the PCI driver", pci, "usb-c0ffee"),
		Entry("name without a prefix on the PCI driver", pci, "device-1"),
	)
})
