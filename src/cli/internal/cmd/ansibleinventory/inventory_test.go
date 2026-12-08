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

package ansibleinventory

import (
	"bytes"
	"context"
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/src/cli/internal/clientconfig"
)

const proxyArgs = `-o ProxyCommand='d8 v port-forward --stdio=true %h %p'`

func newVM(name string, phase v1alpha2.MachinePhase, ip string, annotations map[string]string) v1alpha2.VirtualMachine {
	return v1alpha2.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Annotations: annotations},
		Status:     v1alpha2.VirtualMachineStatus{Phase: phase, IPAddress: ip},
	}
}

func newInventory(output string) *AnsibleInventory {
	opts := DefaultOptions()
	opts.Output = output

	return &AnsibleInventory{options: opts, sshCommonArgs: proxyArgs}
}

// vms has one host in two groups, one host without groups and two hosts the inventory leaves out.
func vms() []v1alpha2.VirtualMachine {
	return []v1alpha2.VirtualMachine{
		newVM("web", v1alpha2.MachineRunning, "10.0.0.1", map[string]string{
			groupsAnnotationKey:                   " web, ,prod",
			varsAnnotationPrefix + "ansible_user": "admin",
			varsAnnotationPrefix:                  "no name",
			"other.example.com/key":               "ignored",
		}),
		newVM("db", v1alpha2.MachineRunning, "10.0.0.2", nil),
		newVM("stopped", v1alpha2.MachineStopped, "10.0.0.3", nil),
		newVM("no-ip", v1alpha2.MachineRunning, "", nil),
	}
}

var _ = Describe("Inventory", func() {
	It("lists running hosts with an IP address as JSON by default", func() {
		var inventory map[string]any
		Expect(json.Unmarshal([]byte(newInventory("").generateInventory(vms())), &inventory)).To(Succeed())

		Expect(inventory["all"]).To(HaveKeyWithValue("hosts", ConsistOf("web.ns", "db.ns")))
		Expect(inventory["all"]).To(HaveKeyWithValue("vars", HaveKeyWithValue(ansibleSSHCommonArgsKey, proxyArgs)))
		Expect(inventory["_meta"]).To(HaveKeyWithValue("hostvars", And(
			HaveKeyWithValue("web.ns", Equal(map[string]any{"ansible_user": "admin"})),
			HaveKeyWithValue("db.ns", BeEmpty()),
		)))
		Expect(inventory).To(HaveKeyWithValue("web", HaveKeyWithValue("hosts", ConsistOf("web.ns"))))
		Expect(inventory).To(HaveKeyWithValue("prod", HaveKeyWithValue("hosts", ConsistOf("web.ns"))))
		Expect(inventory).To(HaveLen(4))
	})

	It("lists the hosts as YAML", func() {
		var inventory map[string]any
		Expect(yaml.Unmarshal([]byte(newInventory("YAML").generateInventory(vms())), &inventory)).To(Succeed())

		Expect(inventory["all"]).To(HaveKeyWithValue("hosts", And(
			HaveKeyWithValue("web.ns", Equal(map[string]any{"ansible_user": "admin"})),
			HaveKeyWithValue("db.ns", BeEmpty()),
		)))
		Expect(inventory["all"]).To(HaveKeyWithValue("vars", HaveKeyWithValue(ansibleSSHCommonArgsKey, proxyArgs)))
		Expect(inventory).To(HaveKeyWithValue("prod", HaveKeyWithValue("hosts", HaveKey("web.ns"))))
		Expect(inventory).To(HaveLen(3))
	})

	It("lists the hosts as INI", func() {
		out := newInventory("ini").generateInventory(vms())

		Expect(out).To(HavePrefix("[all]\n"))
		Expect(out).To(ContainSubstring("web.ns ansible_user=admin\n"))
		Expect(out).To(ContainSubstring("db.ns\n"))
		Expect(out).To(ContainSubstring("\n[all:vars]\nansible_ssh_common_args=\"" + proxyArgs + "\"\n"))
		Expect(out).To(ContainSubstring("\n[web]\nweb.ns\n"))
		Expect(out).To(ContainSubstring("\n[prod]\nweb.ns\n"))
		Expect(out).NotTo(ContainSubstring("stopped.ns"))
	})

	Describe("host variables", func() {
		vm := newVM("web", v1alpha2.MachineRunning, "10.0.0.1", map[string]string{
			varsAnnotationPrefix + "ansible_user": "admin",
		})

		It("are JSON by default", func() {
			Expect(newInventory("json").generateHostInfo(&vm)).To(MatchJSON(`{"ansible_user":"admin"}`))
		})

		It("are YAML", func() {
			Expect(newInventory("yaml").generateHostInfo(&vm)).To(MatchYAML("ansible_user: admin"))
		})

		It("are an INI line", func() {
			Expect(newInventory("ini").generateHostInfo(&vm)).To(Equal("ansible_user=admin\n"))
		})

		It("are separated by spaces in an INI line", func() {
			vm := newVM("web", v1alpha2.MachineRunning, "10.0.0.1", map[string]string{
				varsAnnotationPrefix + "a": "1",
				varsAnnotationPrefix + "b": "2",
			})
			Expect(newInventory("ini").generateHostInfo(&vm)).To(Or(Equal("a=1 b=2\n"), Equal("b=2 a=1\n")))
		})
	})

	It("takes the namespace of a host from its name", func() {
		a := newInventory("")

		namespace, name := a.parseHost("web.prod")
		Expect(namespace).To(Equal("prod"))
		Expect(name).To(Equal("web"))

		namespace, name = a.parseHost("web")
		Expect(namespace).To(BeEmpty())
		Expect(name).To(Equal("web"))
	})

	It("has examples for the help", func() {
		Expect(NewCommand().Example).To(ContainSubstring("ansible-inventory --host myvm.default"))
	})
})

var _ = Describe("ansible-inventory command", func() {
	run := func(ctx context.Context, args ...string) error {
		cmd := NewCommand()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetArgs(args)

		return cmd.ExecuteContext(ctx)
	}

	// The address refuses connections: the command gets its client, and every request fails at once.
	unreachableCluster := func() context.Context {
		config := clientcmdapi.Config{
			Clusters:       map[string]*clientcmdapi.Cluster{"c": {Server: "http://127.0.0.1:1"}},
			Contexts:       map[string]*clientcmdapi.Context{"c": {Cluster: "c", Namespace: "ns"}},
			CurrentContext: "c",
		}

		return clientconfig.NewContext(context.Background(), clientcmd.NewDefaultClientConfig(config, &clientcmd.ConfigOverrides{}))
	}

	It("does not combine --list and --host", func() {
		Expect(run(unreachableCluster(), "--list", "--host", "web")).To(MatchError("--list and --host are mutually exclusive"))
	})

	It("needs the cluster settings", func() {
		Expect(run(context.Background())).To(MatchError("unable to get client config from context"))
	})

	It("lists the virtual machines of the namespace by default", func() {
		Expect(run(unreachableCluster(), "-n", "prod")).To(MatchError(ContainSubstring("failed to list virtual machines")))
	})

	It("reads the host in the namespace from its name", func() {
		Expect(run(unreachableCluster(), "--host", "web.prod")).To(MatchError(ContainSubstring("get vm web in namespace prod")))
	})

	It("reads the host in the namespace of the context", func() {
		Expect(run(unreachableCluster(), "--host", "web")).To(MatchError(ContainSubstring("get vm web in namespace ns")))
	})
})
