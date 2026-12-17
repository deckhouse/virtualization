/*
Copyright 2024 Flant JSC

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

package subresources

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachine struct {
	metav1.TypeMeta
	metav1.ObjectMeta
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachineConsole struct {
	metav1.TypeMeta

	Probe bool
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachineVNC struct {
	metav1.TypeMeta

	Probe bool
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachineSPICE struct {
	metav1.TypeMeta

	Probe bool
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachinePortForward struct {
	metav1.TypeMeta

	Protocol string
	Port     int
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachineAddVolume struct {
	metav1.TypeMeta
	Name       string
	VolumeKind string
	PVCName    string
	Image      string
	Serial     string
	IsCdrom    bool
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachineRemoveVolume struct {
	metav1.TypeMeta
	Name string
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachineFreeze struct {
	metav1.TypeMeta

	UnfreezeTimeout *metav1.Duration
	ClaimUID        string
	VirtualDisks    []string
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachineUnfreeze struct {
	metav1.TypeMeta

	ClaimUID string
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachineCancelEvacuation struct {
	metav1.TypeMeta

	DryRun []string
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachineAddResourceClaim struct {
	metav1.TypeMeta

	Name                      string
	ResourceClaimTemplateName string
	RequestName               string

	DryRun []string
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachineRemoveResourceClaim struct {
	metav1.TypeMeta

	Name   string
	DryRun []string
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachinePool struct {
	metav1.TypeMeta
	metav1.ObjectMeta
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachinePoolScaleDownWith struct {
	metav1.TypeMeta

	Targets []string
	DryRun  []string
}

// VirtualMachineSnapshot is the subresource-group stand-in for the core VirtualMachineSnapshot. It
// carries no spec/status: the aggregated apiserver only needs the parent resource to exist so its
// manifests-with-data-restoration subresource can be installed under it.
//
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualMachineSnapshot struct {
	metav1.TypeMeta
	metav1.ObjectMeta
}

// VirtualDiskSnapshot is the subresource-group stand-in for the core VirtualDiskSnapshot. See
// VirtualMachineSnapshot.
//
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VirtualDiskSnapshot struct {
	metav1.TypeMeta
	metav1.ObjectMeta
}

// SnapshotManifestsWithDataRestoration carries the query parameters of the manifests-with-data-restoration subresource.
//
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type SnapshotManifestsWithDataRestoration struct {
	metav1.TypeMeta

	// TargetNamespace is the namespace the caller intends to apply the returned objects into. Only the
	// snapshot's own namespace is answerable, so the accepted values are empty and that namespace;
	// anything else is refused.
	//
	// It is a slice because a query may repeat the key, and reading only the first value would let a
	// foreign namespace ride along behind an acceptable one.
	TargetNamespace []string
}

// SnapshotManifestsDownload carries the (empty) query parameters of the manifests-download subresource.
//
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type SnapshotManifestsDownload struct {
	metav1.TypeMeta
}

// SnapshotManifestsAndChildrenRefsUpload carries the (empty) query parameters of the
// manifests-and-children-refs-upload subresource. Its payload travels in the request body, not the query.
//
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type SnapshotManifestsAndChildrenRefsUpload struct {
	metav1.TypeMeta
}
