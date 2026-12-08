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

package kubeclient

import (
	"context"
	"net/http"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/pflag"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

var _ = Describe("Client", func() {
	const (
		namespaced = "/apis/virtualization.deckhouse.io/v1alpha2/namespaces/ns/"
		cluster    = "/apis/virtualization.deckhouse.io/v1alpha2/"
	)

	var (
		ctx    context.Context
		server *apiServer
		c      Client
	)

	BeforeEach(func() {
		ctx = context.Background()
		server = newAPIServer()
		server.handle(respond(http.StatusOK, "application/json", `{}`))
		c = server.client()
	})

	DescribeTable("lists the resources at their API path",
		func(list func() error, path string) {
			Expect(list()).To(Succeed())
			Expect(server.lastRequest().path).To(Equal(path))
		},
		Entry("virtual machines", func() error { _, err := c.VirtualMachines("ns").List(ctx, metav1.ListOptions{}); return err }, namespaced+"virtualmachines"),
		Entry("virtual machine pools", func() error { _, err := c.VirtualMachinePools("ns").List(ctx, metav1.ListOptions{}); return err }, namespaced+"virtualmachinepools"),
		Entry("cluster virtual images", func() error { _, err := c.ClusterVirtualImages().List(ctx, metav1.ListOptions{}); return err }, cluster+"clustervirtualimages"),
		Entry("virtual images", func() error { _, err := c.VirtualImages("ns").List(ctx, metav1.ListOptions{}); return err }, namespaced+"virtualimages"),
		Entry("virtual disks", func() error { _, err := c.VirtualDisks("ns").List(ctx, metav1.ListOptions{}); return err }, namespaced+"virtualdisks"),
		Entry("virtual disk snapshots", func() error { _, err := c.VirtualDiskSnapshots("ns").List(ctx, metav1.ListOptions{}); return err }, namespaced+"virtualdisksnapshots"),
		Entry("virtual machine snapshots", func() error { _, err := c.VirtualMachineSnapshots("ns").List(ctx, metav1.ListOptions{}); return err }, namespaced+"virtualmachinesnapshots"),
		Entry("virtual machine snapshot operations", func() error {
			_, err := c.VirtualMachineSnapshotOperations("ns").List(ctx, metav1.ListOptions{})
			return err
		}, namespaced+"virtualmachinesnapshotoperations"),
		Entry("block device attachments", func() error {
			_, err := c.VirtualMachineBlockDeviceAttachments("ns").List(ctx, metav1.ListOptions{})
			return err
		}, namespaced+"virtualmachineblockdeviceattachments"),
		Entry("IP addresses", func() error { _, err := c.VirtualMachineIPAddresses("ns").List(ctx, metav1.ListOptions{}); return err }, namespaced+"virtualmachineipaddresses"),
		Entry("IP address leases", func() error { _, err := c.VirtualMachineIPAddressLeases().List(ctx, metav1.ListOptions{}); return err }, cluster+"virtualmachineipaddressleases"),
		Entry("operations", func() error { _, err := c.VirtualMachineOperations("ns").List(ctx, metav1.ListOptions{}); return err }, namespaced+"virtualmachineoperations"),
		Entry("classes", func() error { _, err := c.VirtualMachineClasses().List(ctx, metav1.ListOptions{}); return err }, cluster+"virtualmachineclasses"),
		Entry("MAC addresses", func() error { _, err := c.VirtualMachineMACAddresses("ns").List(ctx, metav1.ListOptions{}); return err }, namespaced+"virtualmachinemacaddresses"),
		Entry("MAC address leases", func() error { _, err := c.VirtualMachineMACAddressLeases().List(ctx, metav1.ListOptions{}); return err }, cluster+"virtualmachinemacaddressleases"),
		Entry("node USB devices", func() error { _, err := c.NodeUSBDevices().List(ctx, metav1.ListOptions{}); return err }, cluster+"nodeusbdevices"),
		Entry("USB devices", func() error { _, err := c.USBDevices("ns").List(ctx, metav1.ListOptions{}); return err }, namespaced+"usbdevices"),
	)

	It("sets the default user agent", func() {
		config := &rest.Config{Host: server.URL}

		_, err := GetClientFromRESTConfig(config)
		Expect(err).NotTo(HaveOccurred())
		Expect(config.UserAgent).To(Equal(rest.DefaultKubernetesUserAgent()))
	})

	It("rejects an invalid config", func() {
		_, err := GetClientFromRESTConfig(&rest.Config{Host: server.URL, QPS: 1, Burst: 0})
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("Client config from flags", func() {
	kubeconfig := func(server string) string {
		path := filepath.Join(GinkgoT().TempDir(), "config")
		Expect(os.WriteFile(path, []byte(`apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: `+server+`
users:
- name: u
  user:
    token: test
contexts:
- name: c
  context:
    cluster: c
    user: u
    namespace: prod
current-context: c
`), 0o600)).To(Succeed())

		return path
	}

	It("reads the kubeconfig of the flag", func() {
		flags := pflag.NewFlagSet("d8", pflag.ContinueOnError)
		config := DefaultClientConfig(flags)
		Expect(flags.Parse([]string{"--kubeconfig", kubeconfig("https://api.example.com")})).To(Succeed())

		namespace, _, err := config.Namespace()
		Expect(err).NotTo(HaveOccurred())
		Expect(namespace).To(Equal("prod"))

		c, err := GetClientFromClientConfig(config)
		Expect(err).NotTo(HaveOccurred())
		Expect(c).NotTo(BeNil())
	})

	It("takes the API server and the namespace from the flags", func() {
		flags := pflag.NewFlagSet("d8", pflag.ContinueOnError)
		config := DefaultClientConfig(flags)
		Expect(flags.Parse([]string{
			"--kubeconfig", kubeconfig("https://api.example.com"),
			"-s", "https://other.example.com",
			"--namespace", "dev",
		})).To(Succeed())

		restConfig, err := config.ClientConfig()
		Expect(err).NotTo(HaveOccurred())
		Expect(restConfig.Host).To(Equal("https://other.example.com"))

		namespace, _, err := config.Namespace()
		Expect(err).NotTo(HaveOccurred())
		Expect(namespace).To(Equal("dev"))
	})

	It("reports a kubeconfig that does not exist", func() {
		flags := pflag.NewFlagSet("d8", pflag.ContinueOnError)
		config := DefaultClientConfig(flags)
		Expect(flags.Parse([]string{"--kubeconfig", "/nonexistent/config"})).To(Succeed())

		_, err := GetClientFromClientConfig(config)
		Expect(err).To(HaveOccurred())
	})
})
