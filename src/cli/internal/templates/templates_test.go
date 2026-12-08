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

package templates

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	virtualizationfake "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/fake"
	virtualizationv1alpha2 "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/typed/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

func TestTemplates(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Templates Suite")
}

type fakeClient struct {
	*k8sfake.Clientset
	virtualizationv1alpha2.VirtualizationV1alpha2Interface
}

func newFakeClient(virt *virtualizationfake.Clientset) *fakeClient {
	return &fakeClient{
		Clientset:                       k8sfake.NewSimpleClientset(),
		VirtualizationV1alpha2Interface: virt.VirtualizationV1alpha2(),
	}
}

// captureStderr returns what fn writes to the standard error.
func captureStderr(fn func()) string {
	r, w, err := os.Pipe()
	Expect(err).NotTo(HaveOccurred())

	stderr := os.Stderr
	os.Stderr = w

	defer func() { os.Stderr = stderr }()

	out := make(chan string)

	go func() {
		b, _ := io.ReadAll(r)
		out <- string(b)
	}()

	fn()

	Expect(w.Close()).To(Succeed())

	return <-out
}

var _ = Describe("ParseTarget", func() {
	DescribeTable("splits the name and the namespace",
		func(arg, namespace, name string) {
			ns, n, err := ParseTarget(arg)
			Expect(err).NotTo(HaveOccurred())
			Expect(ns).To(Equal(namespace))
			Expect(n).To(Equal(name))
		},
		Entry("name only", "vm", "", "vm"),
		Entry("name and namespace", "vm.prod", "prod", "vm"),
	)

	DescribeTable("rejects a malformed target",
		func(arg, expected string) {
			_, _, err := ParseTarget(arg)
			Expect(err).To(MatchError(expected))
		},
		Entry("empty", "", "name is empty"),
		Entry("no name", ".prod", "expected name before '.'"),
		Entry("no namespace", "vm.", "expected namespace after '.'"),
	)
})

var _ = Describe("ParseSSHTarget", func() {
	It("splits the user, the name and the namespace", func() {
		namespace, name, user, err := ParseSSHTarget("admin@vm.prod")
		Expect(err).NotTo(HaveOccurred())
		Expect(user).To(Equal("admin"))
		Expect(name).To(Equal("vm"))
		Expect(namespace).To(Equal("prod"))
	})

	It("accepts a target without a user", func() {
		namespace, name, user, err := ParseSSHTarget("vm")
		Expect(err).NotTo(HaveOccurred())
		Expect(user).To(BeEmpty())
		Expect(name).To(Equal("vm"))
		Expect(namespace).To(BeEmpty())
	})

	DescribeTable("rejects a malformed target",
		func(arg, expected string) {
			_, _, _, err := ParseSSHTarget(arg)
			Expect(err).To(MatchError(expected))
		},
		Entry("no user before @", "@vm", "expected username before '@'"),
		Entry("no target after @", "admin@", "expected target after '@'"),
		Entry("no name", "admin@.prod", "expected name before '.'"),
	)
})

var _ = Describe("ParseSCPArguments", func() {
	It("copies a remote file to the local path", func() {
		local, remote, toRemote, err := ParseSCPArguments("admin@vm.prod:/etc/hosts", "./hosts")
		Expect(err).NotTo(HaveOccurred())
		Expect(toRemote).To(BeFalse())
		Expect(local).To(Equal(LocalSCPArgument{Path: "./hosts"}))
		Expect(remote).To(Equal(RemoteSCPArgument{Namespace: "prod", Name: "vm", Username: "admin", Path: "/etc/hosts"}))
	})

	It("copies a local file to the remote path", func() {
		local, remote, toRemote, err := ParseSCPArguments("./hosts", "vm:/tmp/hosts")
		Expect(err).NotTo(HaveOccurred())
		Expect(toRemote).To(BeTrue())
		Expect(local).To(Equal(LocalSCPArgument{Path: "./hosts"}))
		Expect(remote).To(Equal(RemoteSCPArgument{Name: "vm", Path: "/tmp/hosts"}))
	})

	DescribeTable("rejects the arguments",
		func(arg1, arg2, expected string) {
			_, _, _, err := ParseSCPArguments(arg1, arg2)
			Expect(err).To(MatchError(ContainSubstring(expected)))
		},
		Entry("two remote paths", "vm-1:/a", "vm-2:/b", "copying from a remote location to another remote location is not supported"),
		Entry("two local paths", "./a", "./b", "none of the two provided locations seems to be a remote location"),
		Entry("malformed remote target", "@vm:/a", "./b", "expected username before '@'"),
	)
})

var _ = Describe("argument count", func() {
	newCommand := func(args cobra.PositionalArgs) (*cobra.Command, *bytes.Buffer) {
		var out bytes.Buffer

		cmd := &cobra.Command{Use: "ssh", Args: args, Run: func(*cobra.Command, []string) {}}
		cmd.SetOut(&out)

		return cmd, &out
	}

	It("accepts the exact number of arguments", func() {
		cmd, _ := newCommand(ExactArgs("ssh", 1))
		Expect(cmd.Args(cmd, []string{"vm"})).To(Succeed())
	})

	It("explains a wrong number of arguments and shows the help", func() {
		cmd, out := newCommand(ExactArgs("ssh", 1))

		var err error

		stderr := captureStderr(func() { err = cmd.Args(cmd, nil) })

		Expect(err).To(MatchError("argument validation failed"))
		Expect(stderr).To(ContainSubstring("ssh accepts 1 arg(s), received 0"))
		Expect(out.String()).To(ContainSubstring("Usage:"))
	})

	It("accepts more arguments than the minimum", func() {
		cmd, _ := newCommand(MinimumArgs("ssh", 1))
		Expect(cmd.Args(cmd, []string{"vm", "--", "uptime"})).To(Succeed())
	})

	It("explains too few arguments and shows the help", func() {
		cmd, out := newCommand(MinimumArgs("ssh", 2))

		var err error

		stderr := captureStderr(func() { err = cmd.Args(cmd, []string{"vm"}) })

		Expect(err).To(MatchError("argument validation failed"))
		Expect(stderr).To(ContainSubstring("ssh accepts at least 2 arg(s), received 1"))
		Expect(out.String()).To(ContainSubstring("Usage:"))
	})
})

var _ = Describe("PrintWarningForPausedVM", func() {
	vm := func(phase v1alpha2.MachinePhase) *v1alpha2.VirtualMachine {
		return &v1alpha2.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Name: "vm", Namespace: "ns"},
			Status:     v1alpha2.VirtualMachineStatus{Phase: phase},
		}
	}

	It("warns about a paused virtual machine", func() {
		client := newFakeClient(virtualizationfake.NewSimpleClientset(vm(v1alpha2.MachinePause)))

		stderr := captureStderr(func() { PrintWarningForPausedVM(context.Background(), client, "vm", "ns") })
		Expect(stderr).To(Equal("\rWarning: vm is paused. Console will be active after unpause.\n"))
	})

	It("is silent for a running virtual machine", func() {
		client := newFakeClient(virtualizationfake.NewSimpleClientset(vm(v1alpha2.MachineRunning)))

		Expect(captureStderr(func() { PrintWarningForPausedVM(context.Background(), client, "vm", "ns") })).To(BeEmpty())
	})

	It("is silent when the virtual machine cannot be read", func() {
		virt := virtualizationfake.NewSimpleClientset()
		virt.PrependReactor("get", "virtualmachines", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("forbidden")
		})

		Expect(captureStderr(func() { PrintWarningForPausedVM(context.Background(), newFakeClient(virt), "vm", "ns") })).To(BeEmpty())
	})
})

var _ = Describe("usage templates", func() {
	It("name the sections of the help", func() {
		Expect(UsageTemplate()).To(ContainSubstring("Examples:"))
		Expect(MainUsageTemplate()).To(ContainSubstring("Available Commands:"))
		Expect(OptionsUsageTemplate()).To(ContainSubstring("The following options can be passed to any command:"))
	})
})
