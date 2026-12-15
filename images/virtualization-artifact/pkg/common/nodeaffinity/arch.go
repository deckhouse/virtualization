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

package nodeaffinity

import (
	"slices"

	corev1 "k8s.io/api/core/v1"
	virtv1 "kubevirt.io/api/core/v1"

	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

const (
	// AMDVendorLabel and IntelVendorLabel are the node labels KubeVirt sets from the CPU vendor of the node.
	AMDVendorLabel   = virtv1.CPUModelVendorLabel + "AMD"
	IntelVendorLabel = virtv1.CPUModelVendorLabel + "Intel"
)

// ArchCapabilitiesFeatures returns arch capabilities that present in features array (order preserved).
func ArchCapabilitiesFeatures(features []string) []string {
	return slices.DeleteFunc(slices.Clone(features), func(f string) bool {
		return !slices.Contains(v1alpha2.ArchCapabilitiesCPUFeatures, f)
	})
}

// ArchCapabilitiesExcluded strips arch capabilities from the features array.
func ArchCapabilitiesExcluded(features []string) []string {
	return slices.DeleteFunc(slices.Clone(features), func(f string) bool {
		return slices.Contains(v1alpha2.ArchCapabilitiesCPUFeatures, f)
	})
}

func IsIntelNode(node *corev1.Node) bool {
	_, ok := node.GetLabels()[IntelVendorLabel]
	return ok
}

func IsAMDNode(node *corev1.Node) bool {
	_, ok := node.GetLabels()[AMDVendorLabel]
	return ok
}

// MatchesArchCapabilities reports whether the node is capable to run a virtual machine
// with the given arch features:
// - AMD node or empty list are matched;
// - Intel node should have all features as labels;
// - Unknown vendor is not matched.
func MatchesArchCapabilities(node *corev1.Node, archFeatures []string) bool {
	if len(archFeatures) == 0 || IsAMDNode(node) {
		return true
	}

	if !IsIntelNode(node) {
		return false
	}

	for _, f := range archFeatures {
		if _, ok := node.GetLabels()[virtv1.CPUFeatureLabel+f]; !ok {
			return false
		}
	}

	return true
}

// ArchCapabilitiesTerms returns the node selector terms equal to MatchesArchCapabilities:
// (vendor AMD) OR (vendor Intel AND every arch feature label).
func ArchCapabilitiesTerms(archFeatures []string) []corev1.NodeSelectorTerm {
	if len(archFeatures) == 0 {
		return nil
	}

	intel := []corev1.NodeSelectorRequirement{{Key: IntelVendorLabel, Operator: corev1.NodeSelectorOpExists}}
	for _, f := range archFeatures {
		intel = append(intel, corev1.NodeSelectorRequirement{Key: virtv1.CPUFeatureLabel + f, Operator: corev1.NodeSelectorOpExists})
	}

	return []corev1.NodeSelectorTerm{
		{MatchExpressions: []corev1.NodeSelectorRequirement{{Key: AMDVendorLabel, Operator: corev1.NodeSelectorOpExists}}},
		{MatchExpressions: intel},
	}
}
