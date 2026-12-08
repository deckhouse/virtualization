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

package comp

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/deckhouse/virtualization/src/cli/internal/clientconfig"
)

func TestComp(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Completion Suite")
}

func commandIn(ctx context.Context) *cobra.Command {
	cmd := &cobra.Command{Use: "start"}
	cmd.SetContext(ctx)

	return cmd
}

// unreachableCluster is a kubeconfig context with an address that refuses connections:
// completion gets its client, and the list request fails at once.
func unreachableCluster() context.Context {
	config := clientcmdapi.Config{
		Clusters:       map[string]*clientcmdapi.Cluster{"c": {Server: "http://127.0.0.1:1"}},
		Contexts:       map[string]*clientcmdapi.Context{"c": {Cluster: "c", Namespace: "ns"}},
		CurrentContext: "c",
	}

	return clientconfig.NewContext(context.Background(), clientcmd.NewDefaultClientConfig(config, &clientcmd.ConfigOverrides{}))
}

var _ = Describe("Virtual machine name completion", func() {
	It("completes only the first argument", func() {
		comps, directive := VirtualMachineNameCompletionFunc(commandIn(unreachableCluster()), []string{"vm"}, "")
		Expect(comps).To(BeNil())
		Expect(directive).To(Equal(cobra.ShellCompDirectiveNoFileComp))
	})

	It("reports an error without the cluster settings", func() {
		_, directive := VirtualMachineNameCompletionFunc(commandIn(context.Background()), nil, "")
		Expect(directive).To(Equal(cobra.ShellCompDirectiveError))
	})

	It("reports an error when the cluster does not answer", func() {
		_, directive := VirtualMachineNameCompletionFunc(commandIn(unreachableCluster()), nil, "")
		Expect(directive).To(Equal(cobra.ShellCompDirectiveError))
	})
})

var _ = Describe("Namespace completion", func() {
	It("reports an error without the cluster settings", func() {
		_, directive := NamespaceFlagCompletionFunc(commandIn(context.Background()), nil, "")
		Expect(directive).To(Equal(cobra.ShellCompDirectiveError))
	})

	It("reports an error when the cluster does not answer", func() {
		_, directive := NamespaceFlagCompletionFunc(commandIn(unreachableCluster()), nil, "")
		Expect(directive).To(Equal(cobra.ShellCompDirectiveError))
	})
})
