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
	"github.com/spf13/pflag"
	"k8s.io/component-base/featuregate"

	"github.com/deckhouse/virtualization-controller/pkg/kubeapi"
	"github.com/deckhouse/virtualization-controller/pkg/version"
)

const (
	SDN                                  featuregate.Feature = "SDN"
	AutoMigrationIfNodePlacementChanged  featuregate.Feature = "AutoMigrationIfNodePlacementChanged"
	VolumeMigration                      featuregate.Feature = "VolumeMigration"
	TargetMigration                      featuregate.Feature = "TargetMigration"
	USB                                  featuregate.Feature = "USB"
	PCI                                  featuregate.Feature = "PCI"
	VIOMMU                               featuregate.Feature = "VIOMMU"
	SRIOV                                featuregate.Feature = "SRIOV"
	GPU                                  featuregate.Feature = "GPU"
	HotplugCPUWithLiveMigration          featuregate.Feature = "HotplugCPUWithLiveMigration"
	HotplugMemoryWithLiveMigration       featuregate.Feature = "HotplugMemoryWithLiveMigration"
	HotplugCPUAndMemoryWithInPlaceResize featuregate.Feature = "HotplugCPUAndMemoryWithInPlaceResize"
	VirtualMachinePool                   featuregate.Feature = "VirtualMachinePool"
	UploadViaAPIGateway                  featuregate.Feature = "UploadViaAPIGateway"
	VerticalVirtualMachineAutoscaler     featuregate.Feature = "VerticalVirtualMachineAutoscaler"
	Peering                              featuregate.Feature = "Peering"
)

var featureSpecs = map[featuregate.Feature]featuregate.FeatureSpec{
	SDN: {
		Default:    false,
		PreRelease: featuregate.Alpha,
	},
	AutoMigrationIfNodePlacementChanged: {
		Default:       version.GetEdition() == version.EditionEE,
		LockToDefault: true,
		PreRelease:    featuregate.Alpha,
	},
	VolumeMigration: {
		Default:       version.GetEdition() == version.EditionEE,
		LockToDefault: true,
		PreRelease:    featuregate.Alpha,
	},
	TargetMigration: {
		Default:       version.GetEdition() == version.EditionEE,
		LockToDefault: true,
		PreRelease:    featuregate.Alpha,
	},
	USB: {
		Default:       version.GetEdition() == version.EditionEE && kubeapi.HasDRAFeatureGates() && kubeapi.ResourceV1Available(),
		LockToDefault: true,
		PreRelease:    featuregate.Alpha,
	},
	PCI: {
		Default:       version.GetEdition() == version.EditionEE && kubeapi.HasDRAFeatureGates() && kubeapi.ResourceV1Available(),
		LockToDefault: true,
		PreRelease:    featuregate.Alpha,
	},
	SRIOV: {
		Default:       version.GetEdition() == version.EditionEE && kubeapi.HasDRAFeatureGates() && kubeapi.ResourceV1Available(),
		LockToDefault: true,
		PreRelease:    featuregate.Alpha,
	},
	GPU: {
		Default:       false,
		LockToDefault: version.GetEdition() == version.EditionCE,
		PreRelease:    featuregate.Alpha,
	},
	VIOMMU: {
		Default:       false,
		LockToDefault: version.GetEdition() == version.EditionCE,
		PreRelease:    featuregate.Alpha,
	},
	HotplugCPUWithLiveMigration: {
		Default:       false,
		LockToDefault: version.GetEdition() == version.EditionCE,
		PreRelease:    featuregate.Alpha,
	},
	HotplugMemoryWithLiveMigration: {
		Default:       false,
		LockToDefault: version.GetEdition() == version.EditionCE,
		PreRelease:    featuregate.Alpha,
	},
	HotplugCPUAndMemoryWithInPlaceResize: {
		Default:       false,
		LockToDefault: version.GetEdition() == version.EditionCE,
		PreRelease:    featuregate.Alpha,
	},
	VirtualMachinePool: {
		Default:       version.GetEdition() == version.EditionEE,
		LockToDefault: true,
		PreRelease:    featuregate.Alpha,
	},
	UploadViaAPIGateway: {
		Default:    false,
		PreRelease: featuregate.Alpha,
	},
	VerticalVirtualMachineAutoscaler: {
		Default: verticalVirtualMachineAutoscalerDefault(version.GetEdition(),
			kubeapi.VerticalPodAutoscalerModuleEnabled, kubeapi.VerticalPodAutoscalerV1Available),
		LockToDefault: true,
		PreRelease:    featuregate.Alpha,
	},
	Peering: {
		Default:       version.GetEdition() == version.EditionEE,
		LockToDefault: true,
		PreRelease:    featuregate.Alpha,
	},
}

// verticalVirtualMachineAutoscalerDefault returns whether autoscaler is enabled by default in the cluster.
func verticalVirtualMachineAutoscalerDefault(edition string, moduleEnabled, apiAvailable func() bool) bool {
	return edition == version.EditionEE && moduleEnabled() && apiAvailable()
}

var (
	instance featuregate.FeatureGate
	addFlags func(fs *pflag.FlagSet)
)

func init() {
	gate, gateAddFlags, _, err := New()
	if err != nil {
		panic(err)
	}

	instance = gate
	addFlags = gateAddFlags
}

func AddFlags(fs *pflag.FlagSet) {
	addFlags(fs)
}

func Default() featuregate.FeatureGate {
	return instance
}

// LockedToDisabled reports whether the named feature gate cannot be enabled in this build: its
// default is false and locked to it, which is how a feature unavailable in the current edition is
// expressed. Passing such a gate via --feature-gates makes the process exit during flag parsing,
// so the configuration has to be rejected before it is rendered into flags.
func LockedToDisabled(name string) bool {
	spec, ok := featureSpecs[featuregate.Feature(name)]
	if !ok {
		return false
	}

	return spec.LockToDefault && !spec.Default
}

type (
	AddFlagsFunc   func(fs *pflag.FlagSet)
	SetFromMapFunc func(m map[string]bool) error
)

func New() (featuregate.FeatureGate, AddFlagsFunc, SetFromMapFunc, error) {
	gate := featuregate.NewFeatureGate()
	if err := gate.Add(featureSpecs); err != nil {
		return nil, nil, nil, err
	}

	return gate, gate.AddFlag, gate.SetFromMap, nil
}

// NewUnlocked is intended solely for testing purposes.
// Use NewUnlocked only in testing scenarios.
func NewUnlocked() (featuregate.FeatureGate, SetFromMapFunc, error) {
	newSpecs := make(map[featuregate.Feature]featuregate.FeatureSpec)
	for k, v := range featureSpecs {
		newSpecs[k] = featuregate.FeatureSpec{
			Default:       v.Default,
			LockToDefault: false,
			PreRelease:    v.PreRelease,
			Version:       v.Version,
		}
	}

	gate := featuregate.NewFeatureGate()
	if err := gate.Add(newSpecs); err != nil {
		return nil, nil, err
	}

	return gate, gate.SetFromMap, nil
}
