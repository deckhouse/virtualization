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

package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/deckhouse/virtualization/src/cli/internal/clientconfig"
)

// unreachableCluster is a kubeconfig context with an address that refuses connections:
// a command gets its client, and every request to the cluster fails at once.
func unreachableCluster() context.Context {
	config := clientcmdapi.Config{
		Clusters:       map[string]*clientcmdapi.Cluster{"c": {Server: "http://127.0.0.1:1"}},
		Contexts:       map[string]*clientcmdapi.Context{"c": {Cluster: "c", Namespace: "ns"}},
		CurrentContext: "c",
	}

	return clientconfig.NewContext(context.Background(), clientcmd.NewDefaultClientConfig(config, &clientcmd.ConfigOverrides{}))
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("terminal closed") }

// run executes the command with the arguments and returns its output.
// The root command of the CLI does not print the usage or the error, so neither does the test.
func run(cmd *cobra.Command, stdin io.Reader, args ...string) (string, error) {
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true

	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(stdin)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(unreachableCluster())

	return out.String(), err
}

var _ = Describe("Lifecycle commands", func() {
	DescribeTable("reject flags that select virtual machines in two ways",
		func(expected string, args ...string) {
			_, err := run(NewStopCommand(), strings.NewReader(""), args...)
			Expect(err).To(MatchError(expected))
		},
		Entry("names and --all", "cannot use --all flag with specific keys", "vm", "--all"),
		Entry("names and a label selector", "cannot use --label-selector flag with specific keys", "vm", "-l", "app=web"),
		Entry("--all and a label selector", "cannot use --all and --label-selector flags together", "--all", "-l", "app=web"),
	)

	It("needs at least one virtual machine", func() {
		_, err := run(NewStartCommand(), strings.NewReader(""))
		Expect(err).To(MatchError("no one virtual machine found for execute command"))
	})

	It("rejects a malformed virtual machine name", func() {
		_, err := run(NewStartCommand(), strings.NewReader(""), ".vm")
		Expect(err).To(MatchError("failed to parse keys: expected name before '.'"))
	})

	It("reports a failed list of all virtual machines in the namespace", func() {
		_, err := run(NewStopCommand(), strings.NewReader(""), "--all")
		Expect(err).To(MatchError(ContainSubstring(`failed to get virtual machines in namespace "ns"`)))
	})

	It("reports a failed list of virtual machines by labels", func() {
		_, err := run(NewStopCommand(), strings.NewReader(""), "-l", "app=web")
		Expect(err).To(MatchError(ContainSubstring(`failed to get virtual machines in namespace "ns" with selector: "app=web"`)))
	})

	Describe("confirmation", func() {
		It("skips the virtual machine without a yes", func() {
			out, err := run(NewRestartCommand(), strings.NewReader("n\n"), "vm")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(ContainSubstring(`Are you sure you want to execute command "restart" for virtual machine "ns/vm"? [y/N]`))
			Expect(out).To(ContainSubstring(`Skipping virtual machine "ns/vm"`))
		})

		It("skips the virtual machine when the answer is empty", func() {
			out, err := run(NewRestartCommand(), strings.NewReader(""), "vm")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(ContainSubstring(`Skipping virtual machine "ns/vm"`))
		})

		It("runs the command after a yes", func() {
			out, err := run(NewRestartCommand(), strings.NewReader("YES\n"), "vm.other")
			Expect(err).To(MatchError(ContainSubstring("something went wrong")))
			Expect(out).To(ContainSubstring(`Restarting virtual machine "other/vm"`))
		})

		It("reports a confirmation it cannot read", func() {
			out, err := run(NewRestartCommand(), errReader{}, "vm")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(ContainSubstring("Error: failed to read confirmation: terminal closed"))
			Expect(out).NotTo(ContainSubstring("Restarting"))
		})

		It("is not asked when the environment confirms the action", func() {
			GinkgoT().Setenv(confirmEnv, "yes")

			out, err := run(NewEvictCommand(), strings.NewReader(""), "vm")
			Expect(err).To(HaveOccurred())
			Expect(out).NotTo(ContainSubstring("Are you sure"))
			Expect(out).To(ContainSubstring(`Evicting virtual machine "ns/vm"`))
		})
	})

	DescribeTable("runs the operation for each virtual machine and reports the failure of each",
		func(newCommand func() *cobra.Command, action string) {
			out, err := run(newCommand(), strings.NewReader(""), "vm-1", "vm-2", "--yes", "--force")
			Expect(err).To(MatchError(ContainSubstring("something went wrong")))
			Expect(out).To(ContainSubstring(action + ` virtual machine "ns/vm-1"`))
			Expect(out).To(ContainSubstring(action + ` virtual machine "ns/vm-2"`))
			Expect(strings.Count(out, "Error: ")).To(Equal(2))
		},
		Entry("stop", NewStopCommand, "Stopping"),
		Entry("start", NewStartCommand, "Starting"),
		Entry("restart", NewRestartCommand, "Restarting"),
		Entry("evict", NewEvictCommand, "Evicting"),
		Entry("migrate", NewMigrateCommand, "Migrating"),
	)

	Describe("migrate", func() {
		It("does not combine a target node with a peer cluster", func() {
			out, err := run(NewMigrateCommand(), strings.NewReader(""), "vm", "--yes",
				"--target-node-name", "node-1", "--project-peer", "cluster-b")
			Expect(err).To(MatchError(ContainSubstring("--target-node-name cannot be used with --project-peer")))
			Expect(out).NotTo(ContainSubstring("Migrating"))
		})

		It("rejects an empty target node", func() {
			out, err := run(NewMigrateCommand(), strings.NewReader(""), "vm", "--yes", "--target-node-name", "")
			Expect(err).To(MatchError(ContainSubstring("flag --target-node-name cannot be empty")))
			Expect(out).NotTo(ContainSubstring("Migrating"))
		})

		It("checks the target node in the cluster before the migration", func() {
			out, err := run(NewMigrateCommand(), strings.NewReader(""), "vm", "--yes", "--target-node-name", "node-1")
			Expect(err).To(MatchError(ContainSubstring("something went wrong")))
			Expect(out).NotTo(ContainSubstring("Migrating"))
		})

		It("moves the virtual machine to a peer cluster", func() {
			out, err := run(NewMigrateCommand(), strings.NewReader(""), "vm", "--yes", "--project-peer", "cluster-b")
			Expect(err).To(HaveOccurred())
			Expect(out).To(ContainSubstring(`Moving virtual machine "ns/vm" to cluster "cluster-b"`))
		})
	})

	It("rejects an unknown command", func() {
		l := NewLifecycle("pause")
		cmd := &cobra.Command{Use: "pause", RunE: l.Run}
		AddCommandLineArgs(cmd.Flags(), &l.opts)

		_, err := run(cmd, strings.NewReader(""), "vm")
		Expect(err).To(MatchError(`invalid command "pause"`))
	})

	It("needs the cluster settings", func() {
		cmd := NewStartCommand()
		cmd.SilenceUsage = true
		cmd.SetArgs([]string{"vm"})
		Expect(cmd.ExecuteContext(context.Background())).To(MatchError("unable to get client config from context"))
	})

	Describe("usage", func() {
		It("shows the force flag for the commands that stop the virtual machine", func() {
			Expect(NewLifecycle(Stop).Usage()).To(ContainSubstring("--force myvm"))
			Expect(NewLifecycle(Restart).Usage()).To(ContainSubstring("--force myvm"))
		})

		It("does not show the force flag for the other commands", func() {
			for _, c := range []Command{Start, Evict, Migrate} {
				usage := NewLifecycle(c).Usage()
				Expect(usage).To(ContainSubstring(string(c) + " myvm"))
				Expect(usage).NotTo(ContainSubstring("--force"))
			}
		})
	})
})
