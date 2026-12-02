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

package app

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/component-base/cli/flag"

	"github.com/deckhouse/virtualization-dra/internal/cdi"
	"github.com/deckhouse/virtualization-dra/internal/pci"
	"github.com/deckhouse/virtualization-dra/internal/plugin"
	"github.com/deckhouse/virtualization-dra/pkg/cli"
	"github.com/deckhouse/virtualization-dra/pkg/logger"
	"github.com/deckhouse/virtualization-dra/pkg/pprof"
)

func NewVirtualizationDraPCICommand() *cobra.Command {
	o := &draOptions{
		logging: &logger.Options{},
	}

	cmd := &cobra.Command{
		Use:           "virtualization-dra-pci",
		Short:         "virtualization-dra-pci",
		SilenceUsage:  true,
		SilenceErrors: true,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			o.Complete()
			return o.Validate()
		},
		RunE: o.Run,
	}

	fs := cmd.Flags()
	for _, f := range o.NamedFlags().FlagSets {
		fs.AddFlagSet(f)
	}

	return cmd
}

type draOptions struct {
	DriverName     string
	Kubeconfig     string
	NodeName       string
	CDIRoot        string
	HealthzAddr    string
	RescanInterval time.Duration
	// PprofBindAddress enables the net/http/pprof server when non-empty.
	PprofBindAddress string

	logging *logger.Options
}

func (o *draOptions) Complete() {
	log := o.logging.Complete()
	logger.SetDefaultLogger(log)
}

func (o *draOptions) NamedFlags() (fs flag.NamedFlagSets) {
	mfs := fs.FlagSet("virtualization-pci plugin")
	mfs.StringVar(&o.DriverName, "driver-name", pci.DriverName, "Driver name")
	mfs.StringVar(&o.Kubeconfig, "kubeconfig", cli.GetStringEnv("KUBECONFIG", ""), "Path to kubeconfig file")
	mfs.StringVar(&o.NodeName, "node-name", cli.GetStringEnv("NODE_NAME", ""), "Node name")
	mfs.StringVar(&o.CDIRoot, "cdi-root", cli.GetStringEnv("CDI_ROOT", cdi.SpecDir), "CDI root")
	mfs.StringVar(&o.HealthzAddr, "healthz-bind-address", cli.GetStringEnv("HEALTHZ_BIND_ADDRESS", ":51516"), "Healthz bind address")
	mfs.DurationVar(&o.RescanInterval, "rescan-interval", 5*time.Minute, "PCI bus rescan interval")
	mfs.StringVar(&o.PprofBindAddress, "pprof-bind-address", cli.GetStringEnv(pprof.BindAddressEnv, ""), "The address the pprof endpoint binds to. Empty disables pprof.")

	o.logging.AddFlags(fs.FlagSet("logging"))
	plugin.AddFlags(fs.FlagSet("plugin"))

	return fs
}

func (o *draOptions) Validate() error {
	if o.NodeName == "" {
		return fmt.Errorf("nodeName is required")
	}

	if o.CDIRoot == "" {
		return fmt.Errorf("cdiRoot is required")
	}

	return nil
}

func (o *draOptions) Run(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()

	cfg, err := clientcmd.BuildConfigFromFlags("", o.Kubeconfig)
	if err != nil {
		return fmt.Errorf("failed to get rest config: %w", err)
	}

	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("failed to create kubernetes client: %w", err)
	}

	pciCDIManager, err := cdi.NewManager(o.CDIRoot, "pci", o.DriverName, o.NodeName, "DRA_PCI", cdi.PCIDeviceNamePrefix)
	if err != nil {
		return fmt.Errorf("failed to create CDI manager: %w", err)
	}

	pciStore, err := pci.NewAllocationStore(ctx, o.NodeName, pciCDIManager, o.RescanInterval)
	if err != nil {
		return fmt.Errorf("failed to create PCI store: %w", err)
	}

	mgr, err := plugin.NewManager(o.DriverName, o.NodeName, client, pciStore, o.HealthzAddr, false)
	if err != nil {
		return fmt.Errorf("failed to create manager: %w", err)
	}

	group, ctx := errgroup.WithContext(ctx)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if o.PprofBindAddress != "" {
		group.Go(func() error {
			return pprof.Run(ctx, o.PprofBindAddress)
		})
	}

	group.Go(func() error {
		// Stop the pprof server once the plugin manager exits, even without an error.
		defer cancel()
		return mgr.Run(ctx)
	})

	return group.Wait()
}
