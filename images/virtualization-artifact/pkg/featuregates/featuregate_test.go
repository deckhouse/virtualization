/*
Copyright 2025 Flant JSC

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

package featuregates

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
	"k8s.io/component-base/featuregate"

	"github.com/deckhouse/virtualization-controller/pkg/version"
)

var defaultFeatures = []string{"AllAlpha", "AllBeta"}

func TestDefault(t *testing.T) {
	require.NotNil(t, instance)
	require.NotNil(t, addFlags)

	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	AddFlags(fs)
	err := fs.Parse([]string{
		fmt.Sprintf("--feature-gates=%s=true", string(SDN)),
	})
	require.NoError(t, err)
	require.True(t, Default().Enabled(SDN))

	testKnownFeatures(t, Default())
}

func TestNew(t *testing.T) {
	gate, addFlagsFunc, setFromMapFunc, err := New()
	require.NoError(t, err)
	require.NotNil(t, gate)
	require.NotNil(t, addFlagsFunc)
	require.NotNil(t, setFromMapFunc)

	err = setFromMapFunc(map[string]bool{
		string(SDN): true,
	})
	require.NoError(t, err)

	testKnownFeatures(t, gate)
	require.True(t, gate.Enabled(SDN))
}

func TestLockedToDisabled(t *testing.T) {
	// The hotplug gates are locked to a disabled default in CE and configurable everywhere else,
	// so the expectation follows the edition this test binary was built for.
	lockedInCE := version.GetEdition() == version.EditionCE

	require.Equal(t, lockedInCE, LockedToDisabled(string(HotplugCPUAndMemoryWithInPlaceResize)))
	require.Equal(t, lockedInCE, LockedToDisabled(string(HotplugCPUWithLiveMigration)))
	require.Equal(t, lockedInCE, LockedToDisabled(string(HotplugMemoryWithLiveMigration)))

	require.False(t, LockedToDisabled("NoSuchFeatureGate"), "an unknown gate is not locked")
	require.False(t, LockedToDisabled(string(SDN)), "a freely configurable gate is not locked")
}

func testKnownFeatures(t *testing.T, gate featuregate.FeatureGate) {
	t.Helper()

	known := gate.KnownFeatures()
	require.Len(t, known, len(featureSpecs)+len(defaultFeatures))

	for _, featureStr := range known {
		parts := strings.Split(featureStr, "=")
		require.NotEmpty(t, parts)
		feature := parts[0]

		if slices.Contains(defaultFeatures, feature) {
			continue
		}

		_, ok := featureSpecs[featuregate.Feature(feature)]
		require.True(t, ok)
	}
}

func TestPeeringIsLockedToEdition(t *testing.T) {
	gate, _, setFromMap, err := New()
	require.NoError(t, err)

	enabled := version.GetEdition() == version.EditionEE
	require.Equal(t, enabled, gate.Enabled(Peering))
	require.NoError(t, setFromMap(map[string]bool{string(Peering): enabled}))
	require.Error(t, setFromMap(map[string]bool{string(Peering): !enabled}))
}

func TestVerticalVirtualMachineAutoscalerDefault(t *testing.T) {
	tests := []struct {
		name          string
		edition       string
		moduleEnabled bool
		apiAvailable  bool
		want          bool
	}{
		{name: "EE, module enabled, API available", edition: version.EditionEE, moduleEnabled: true, apiAvailable: true, want: true},
		{name: "EE, module enabled, API absent", edition: version.EditionEE, moduleEnabled: true, apiAvailable: false},
		{name: "EE, module disabled, API available", edition: version.EditionEE, moduleEnabled: false, apiAvailable: true},
		{name: "EE, module disabled, API absent", edition: version.EditionEE, moduleEnabled: false, apiAvailable: false},
		{name: "CE, module enabled, API available", edition: version.EditionCE, moduleEnabled: true, apiAvailable: true},
		{name: "CE, module enabled, API absent", edition: version.EditionCE, moduleEnabled: true, apiAvailable: false},
		{name: "CE, module disabled, API available", edition: version.EditionCE, moduleEnabled: false, apiAvailable: true},
		{name: "CE, module disabled, API absent", edition: version.EditionCE, moduleEnabled: false, apiAvailable: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := verticalVirtualMachineAutoscalerDefault(tt.edition,
				func() bool { return tt.moduleEnabled },
				func() bool { return tt.apiAvailable })
			require.Equal(t, tt.want, got)
		})
	}
}

func TestVerticalVirtualMachineAutoscalerDefaultSkipsClusterChecks(t *testing.T) {
	mustNotBeCalled := func() bool {
		t.Fatal("the check must not run")
		return false
	}

	require.False(t, verticalVirtualMachineAutoscalerDefault(version.EditionCE, mustNotBeCalled, mustNotBeCalled),
		"CE must not look at the cluster")
	require.False(t, verticalVirtualMachineAutoscalerDefault(version.EditionEE, func() bool { return false }, mustNotBeCalled),
		"a disabled module must not cause a request to the API server")
}

func TestVerticalVirtualMachineAutoscalerIsLockedToDefault(t *testing.T) {
	gate, _, setFromMap, err := New()
	require.NoError(t, err)

	enabled := gate.Enabled(VerticalVirtualMachineAutoscaler)
	require.NoError(t, setFromMap(map[string]bool{string(VerticalVirtualMachineAutoscaler): enabled}))
	require.Error(t, setFromMap(map[string]bool{string(VerticalVirtualMachineAutoscaler): !enabled}))
}
