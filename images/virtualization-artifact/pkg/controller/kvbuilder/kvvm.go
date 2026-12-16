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

package kvbuilder

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	virtv1 "kubevirt.io/api/core/v1"

	"github.com/deckhouse/virtualization-controller/pkg/common"
	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/common/array"
	"github.com/deckhouse/virtualization-controller/pkg/common/network"
	"github.com/deckhouse/virtualization-controller/pkg/common/nodeaffinity"
	"github.com/deckhouse/virtualization-controller/pkg/common/resource_builder"
	"github.com/deckhouse/virtualization-controller/pkg/common/vm"
	"github.com/deckhouse/virtualization-controller/pkg/featuregates"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

// TODO(VM): Implement at this level some mechanics supporting "effectiveSpec" logic
// TODO(VM): KVVM builder should know which fields are allowed to be changed on-fly, and what params need a new KVVM instance.
// TODO(VM): Somehow report from this layer that "restart is needed" and controller will do other "effectiveSpec"-related stuff.

const (
	CloudInitDiskName = "cloudinit"
	SysprepDiskName   = "sysprep"

	// GenericCPUModel specifies the base CPU model for Features and Discovery CPU model types.
	GenericCPUModel = "qemu64"

	MaxMemorySizeForHotplug      = 256 * 1024 * 1024 * 1024 // 256 Gi (safely limit to not overlap somewhat conservative 38 bit physical address space)
	EnableMemoryHotplugThreshold = 1 * 1024 * 1024 * 1024   // 1 Gi (no hotplug for VMs with less than 1Gi)
)

// CPU feature policies supported by libvirt, see virtv1.CPUFeature.
const (
	cpuFeaturePolicyRequire  = "require"
	cpuFeaturePolicyOptional = "optional"
	cpuFeaturePolicyDisable  = "disable"
)

const (
	// invariantTSCCPUFeature exposes a TSC that does not change with the CPU frequency.
	invariantTSCCPUFeature = "invtsc"
)

const (
	// VCPUTopologyDynamicCoresAnnotation annotation indicates "distributed by sockets" or "dynamic cores number" VCPU topology.
	VCPUTopologyDynamicCoresAnnotation = "internal.virtualization.deckhouse.io/vcpu-topology-dynamic-cores"

	CPUResourcesRequestsFractionAnnotation = "internal.virtualization.deckhouse.io/cpu-resources-requests-fraction"

	// CPUMaxCoresPerSocket is a maximum number of cores per socket.
	CPUMaxCoresPerSocket = 16
)

type KVVMOptions struct {
	EnableParavirtualization bool
	OsType                   v1alpha2.OsType

	// These options are for local development mode
	DisableHypervSyNIC bool
}

type KVVM struct {
	resource_builder.ResourceBuilder[*virtv1.VirtualMachine]
	opts KVVMOptions
}

func NewKVVM(currentKVVM *virtv1.VirtualMachine, opts KVVMOptions) *KVVM {
	return &KVVM{
		ResourceBuilder: resource_builder.NewResourceBuilder(currentKVVM, resource_builder.ResourceBuilderOptions{ResourceExists: true}),
		opts:            opts,
	}
}

func DefaultOptions(current *v1alpha2.VirtualMachine) KVVMOptions {
	return KVVMOptions{
		EnableParavirtualization: current.Spec.IsParavirtualizationEnabled(),
		OsType:                   current.Spec.OsType,
		DisableHypervSyNIC:       os.Getenv("DISABLE_HYPERV_SYNIC") == "1",
	}
}

func NewEmptyKVVM(name types.NamespacedName, opts KVVMOptions) *KVVM {
	return &KVVM{
		opts: opts,
		ResourceBuilder: resource_builder.NewResourceBuilder(
			&virtv1.VirtualMachine{
				TypeMeta: metav1.TypeMeta{
					Kind:       virtv1.VirtualMachineGroupVersionKind.Kind,
					APIVersion: virtv1.VirtualMachineGroupVersionKind.GroupVersion().String(),
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      name.Name,
					Namespace: name.Namespace,
				},
				Spec: virtv1.VirtualMachineSpec{
					Template: &virtv1.VirtualMachineInstanceTemplateSpec{},
				},
			}, resource_builder.ResourceBuilderOptions{},
		),
	}
}

func (b *KVVM) SetKVVMILabel(labelKey, labelValue string) {
	labels := b.Resource.Spec.Template.ObjectMeta.GetLabels()
	if labels == nil {
		labels = make(map[string]string)
	}

	labels[labelKey] = labelValue

	b.Resource.Spec.Template.ObjectMeta.SetLabels(labels)
}

func (b *KVVM) SetKVVMIAnnotation(annoKey, annoValue string) {
	anno := b.Resource.Spec.Template.ObjectMeta.GetAnnotations()
	if anno == nil {
		anno = make(map[string]string)
	}

	anno[annoKey] = annoValue

	b.Resource.Spec.Template.ObjectMeta.SetAnnotations(anno)
}

func (b *KVVM) RemoveKVVMIAnnotation(annoKey string) {
	anno := b.Resource.Spec.Template.ObjectMeta.GetAnnotations()
	if anno == nil {
		return
	}

	delete(anno, annoKey)

	b.Resource.Spec.Template.ObjectMeta.SetAnnotations(anno)
}

func (b *KVVM) SetCPUModel(class *v1alpha2.VirtualMachineClass) error {
	if b.Resource.Spec.Template.Spec.Domain.CPU == nil {
		b.Resource.Spec.Template.Spec.Domain.CPU = &virtv1.CPU{}
	}

	cpu := b.Resource.Spec.Template.Spec.Domain.CPU
	// Reset the features to drop the ones left by the vmclass the virtual machine used before.
	cpu.Features = nil

	switch class.Spec.CPU.Type {
	case v1alpha2.CPUTypeHost:
		cpu.Model = virtv1.CPUModeHostModel
		cpu.Features = setupNestedVirtualizationFeatures(class)
	case v1alpha2.CPUTypeHostPassthrough:
		cpu.Model = virtv1.CPUModeHostPassthrough
		cpu.Features = setupNestedVirtualizationFeatures(class)
	case v1alpha2.CPUTypeModel:
		cpu.Model = class.Spec.CPU.Model
		cpu.Features = setupNestedVirtualizationFeatures(class)
	case v1alpha2.CPUTypeDiscovery, v1alpha2.CPUTypeFeatures:
		cpu.Model = GenericCPUModel
		cpu.Features = genericModelCPUFeatures(class)
	default:
		return fmt.Errorf("unexpected cpu type: %q", class.Spec.CPU.Type)
	}

	return nil
}

// setupNestedVirtualizationFeatures builds the feature set for the CPU types that inherit the whole
// feature set from the node: Host, HostPassthrough and Model. An unnamed feature follows the node
// there, so with nested virtualization off the only way to keep it off is to name vmx and svm as
// disabled. With it on nothing is named, so the domain spec of the existing virtual machines stays
// as is.
func setupNestedVirtualizationFeatures(class *v1alpha2.VirtualMachineClass) []virtv1.CPUFeature {
	if class.NestedVirtualizationEnabled() {
		return nil
	}

	features := make([]virtv1.CPUFeature, 0, len(v1alpha2.NestedVirtualizationCPUFeatures))
	for _, name := range v1alpha2.NestedVirtualizationCPUFeatures {
		features = append(features, virtv1.CPUFeature{Name: name, Policy: cpuFeaturePolicyDisable})
	}

	return features
}

// genericModelCPUFeatures builds the feature set for the Discovery and Features CPU types, which
// are built on top of GenericCPUModel and so have to name every feature the class provides.
func genericModelCPUFeatures(class *v1alpha2.VirtualMachineClass) []virtv1.CPUFeature {
	provided := class.Status.CpuFeatures.Enabled
	nested := class.NestedVirtualizationEnabled()

	features := make([]virtv1.CPUFeature, 0, len(provided)+len(v1alpha2.NestedVirtualizationCPUFeatures))
	for _, name := range provided {
		features = append(features, virtv1.CPUFeature{Name: name, Policy: cpuFeaturePolicy(name, nested)})
	}

	for _, name := range v1alpha2.NestedVirtualizationCPUFeatures {
		if slices.Contains(provided, name) {
			continue
		}

		switch {
		case !nested:
			// Spell the feature out: keeping it off must not rest on the libvirt defaults for a
			// feature the model leaves unnamed.
			features = append(features, virtv1.CPUFeature{Name: name, Policy: cpuFeaturePolicyDisable})
		case name == v1alpha2.CPUFeatureSVM:
			// QEMU declares qemu64 with svm among the features of the model and libvirt requires
			// every feature of a custom model by default, so an unnamed svm keeps the domain from
			// starting on an Intel node: "Host CPU does not provide required features: svm".
			features = append(features, virtv1.CPUFeature{Name: name, Policy: cpuFeaturePolicyOptional})
		}
		// vmx is not part of qemu64, so with nested virtualization on it is left to the nodes: a
		// guest hypervisor gets VT-x only where every node of the class provides it. Adding it as
		// optional would pin the virtual machine to the node it started on, as there would be no
		// guarantee that a migration target provides the feature too.
	}

	return features
}

// cpuFeaturePolicy picks the libvirt policy for a feature the class provides.
func cpuFeaturePolicy(name string, nestedVirtualizationEnabled bool) string {
	switch {
	// invtsc ties the virtual machine to the TSC frequency of its node, so it is never required:
	// requiring it would make the virtual machine unschedulable on the nodes with a different one.
	case name == invariantTSCCPUFeature:
		return cpuFeaturePolicyOptional
	// Set optional policy for arch-capabilities features.
	// Policy 'required' blocks VM start on AMD nodes.
	case slices.Contains(v1alpha2.ArchCapabilitiesCPUFeatures, name):
		return cpuFeaturePolicyOptional
	case !nestedVirtualizationEnabled && slices.Contains(v1alpha2.NestedVirtualizationCPUFeatures, name):
		return cpuFeaturePolicyDisable
	default:
		return cpuFeaturePolicyRequire
	}
}

// keepRunningCPUFeatures keeps the CPU features of a running instance until a restart when they
// differ from the class only in ArchCapabilitiesCPUFeatures: KubeVirt would require a restart for it.
func keepRunningCPUFeatures(kvvm *KVVM, kvvmi *virtv1.VirtualMachineInstance) {
	if kvvmi == nil || kvvmi.DeletionTimestamp != nil || kvvmi.Spec.Domain.CPU == nil ||
		(kvvmi.Status.Phase != virtv1.Running && kvvmi.Status.Phase != virtv1.Scheduled) ||
		IsRestartRequested(kvvm.Resource) {
		return
	}

	cpu := kvvm.Resource.Spec.Template.Spec.Domain.CPU
	running := kvvmi.Spec.Domain.CPU

	stable := slices.DeleteFunc(slices.Clone(running.Features), func(f virtv1.CPUFeature) bool {
		return slices.Contains(v1alpha2.ArchCapabilitiesCPUFeatures, f.Name)
	})
	if slices.Equal(stable, cpu.Features) {
		cpu.Features = slices.Clone(running.Features)
	}
}

// IsRestartRequested reports whether a restart was requested and the new instance is not started yet.
func IsRestartRequested(kvvm *virtv1.VirtualMachine) bool {
	return kvvm.Annotations[annotations.AnnVMRestartRequested] == "true" ||
		slices.ContainsFunc(kvvm.Status.StateChangeRequests, func(r virtv1.VirtualMachineStateChangeRequest) bool {
			return r.Action == virtv1.StartRequest
		})
}

func (b *KVVM) archCapabilitiesFeatureNames() []string {
	return ArchCapabilitiesFeatureNames(b.Resource)
}

// ArchCapabilitiesFeatureNames returns the names of the arch-capabilities features
// from the CPU template.
func ArchCapabilitiesFeatureNames(kvvm *virtv1.VirtualMachine) []string {
	cpu := kvvm.Spec.Template.Spec.Domain.CPU
	if cpu == nil {
		return nil
	}

	var names []string

	for _, f := range cpu.Features {
		if slices.Contains(v1alpha2.ArchCapabilitiesCPUFeatures, f.Name) && (f.Policy == cpuFeaturePolicyRequire || f.Policy == cpuFeaturePolicyOptional) {
			names = append(names, f.Name)
		}
	}

	return names
}

func HasArchCapabilitiesCPUFeatures(kvvm *virtv1.VirtualMachine) bool {
	cpu := kvvm.Spec.Template.Spec.Domain.CPU

	return cpu != nil && slices.ContainsFunc(cpu.Features, func(f virtv1.CPUFeature) bool {
		return slices.Contains(v1alpha2.ArchCapabilitiesCPUFeatures, f.Name)
	})
}

func (b *KVVM) SetRunPolicy(runPolicy v1alpha2.RunPolicy) error {
	switch runPolicy {
	case v1alpha2.AlwaysOnPolicy,
		v1alpha2.AlwaysOffPolicy,
		v1alpha2.ManualPolicy:
		b.Resource.Spec.RunStrategy = ptr.To(virtv1.RunStrategyManual)
	case v1alpha2.AlwaysOnUnlessStoppedManually:
		if !b.ResourceExists || b.lastAppliedRunPolicy() == v1alpha2.AlwaysOffPolicy {
			b.Resource.Spec.RunStrategy = ptr.To(virtv1.RunStrategyAlways)
		}
	default:
		return fmt.Errorf("unexpected runPolicy %s. %w", runPolicy, common.ErrUnknownValue)
	}

	return nil
}

// lastAppliedRunPolicy must be called before SetLastAppliedSpec overwrites the previous spec.
func (b *KVVM) lastAppliedRunPolicy() v1alpha2.RunPolicy {
	spec, err := vm.LoadLastAppliedSpec(b.Resource)
	if err != nil || spec == nil {
		return ""
	}

	return spec.RunPolicy
}

func (b *KVVM) SetNodeSelector(vmNodeSelector, classNodeSelector map[string]string) {
	if len(vmNodeSelector) == 0 && len(classNodeSelector) == 0 {
		b.Resource.Spec.Template.Spec.NodeSelector = nil
		return
	}

	selector := make(map[string]string, len(vmNodeSelector)+len(classNodeSelector))
	maps.Copy(selector, vmNodeSelector)
	maps.Copy(selector, classNodeSelector)
	b.Resource.Spec.Template.Spec.NodeSelector = selector
}

// SetUSBGatewayNodeSelector restricts scheduling to the nodes with a USB gateway
// when the virtual machine has USB devices attached.
// It should be called after SetNodeSelector, which rewrites the whole node selector.
func (b *KVVM) SetUSBGatewayNodeSelector(hasUSBDevices bool) {
	if !hasUSBDevices {
		return
	}

	if b.Resource.Spec.Template.Spec.NodeSelector == nil {
		b.Resource.Spec.Template.Spec.NodeSelector = make(map[string]string, 1)
	}

	b.Resource.Spec.Template.Spec.NodeSelector[annotations.USBGatewayLabel] = "true"
}

func (b *KVVM) SetTolerations(vmTolerations, classTolerations []corev1.Toleration) {
	tolerations := make([]corev1.Toleration, 0, len(vmTolerations)+len(classTolerations))
	tolerations = append(tolerations, vmTolerations...)

	tolerations = append(tolerations, classTolerations...)
	if len(tolerations) == 0 {
		b.Resource.Spec.Template.Spec.Tolerations = nil
		return
	}

	b.Resource.Spec.Template.Spec.Tolerations = tolerations
}

func (b *KVVM) SetPriorityClassName(priorityClassName string) {
	b.Resource.Spec.Template.Spec.PriorityClassName = priorityClassName
}

// SetAffinity combines the node affinity of the internal virtual machine:
// - the affinity from the VirtualMachineClass;
// - the affinity from the VirtualMachine;
// - conditional affinity to handle arch capabilities features.
func (b *KVVM) SetAffinity(vmAffinity *corev1.Affinity, classMatchExpressions []corev1.NodeSelectorRequirement, archFeatures []string) {
	vmAffinity = vmAffinity.DeepCopy()

	if len(classMatchExpressions) == 0 && len(archFeatures) == 0 {
		b.Resource.Spec.Template.Spec.Affinity = vmAffinity
		return
	}

	if vmAffinity == nil {
		vmAffinity = &corev1.Affinity{}
	}

	if vmAffinity.NodeAffinity == nil {
		vmAffinity.NodeAffinity = &corev1.NodeAffinity{}
	}

	vmAffinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{
		NodeSelectorTerms: nodeaffinity.NarrowTerms(
			nodeaffinity.PlacementTerms(vmAffinity, classMatchExpressions),
			nodeaffinity.ArchCapabilitiesTerms(archFeatures),
		),
	}

	b.Resource.Spec.Template.Spec.Affinity = vmAffinity
}

func (b *KVVM) SetTerminationGracePeriod(period *int64) {
	b.Resource.Spec.Template.Spec.TerminationGracePeriodSeconds = period
}

func (b *KVVM) SetTopologySpreadConstraint(topology []corev1.TopologySpreadConstraint) {
	b.Resource.Spec.Template.Spec.TopologySpreadConstraints = topology
}

func (b *KVVM) SetCPU(cores int, coreFraction string) error {
	// Legacy guests cannot bring a hot-plugged vCPU online: the change goes through a restart.
	if b.opts.OsType == v1alpha2.LegacyOs {
		// Drop the "dynamic cores" marker: it makes the swapped cores/sockets topology
		// of the hotplug strategy be read back, and a VM switched to Legacy no longer uses it.
		b.RemoveKVVMIAnnotation(VCPUTopologyDynamicCoresAnnotation)
		return b.setCPUNonHotpluggable(cores, coreFraction)
	}
	// Support for VMs started with cpu configuration in requests-limits.
	// TODO delete this in the future (around 3-4 more versions after enabling cpu hotplug by default).
	if b.ResourceExists && isVMRunningWithCPUResources(b.Resource) {
		return b.setCPUNonHotpluggable(cores, coreFraction)
	}

	return b.setCPUHotpluggable(cores, coreFraction)
}

// setCPUNonHotpluggable translates cpu configuration to requests and limit in KVVM.
// Note: this is a first implementation, cpu hotplug is not compatible with this strategy.
func (b *KVVM) setCPUNonHotpluggable(cores int, coreFraction string) error {
	domainSpec := &b.Resource.Spec.Template.Spec.Domain
	if domainSpec.CPU == nil {
		domainSpec.CPU = &virtv1.CPU{}
	}

	cpuRequest, err := GetCPURequest(cores, coreFraction)
	if err != nil {
		return err
	}

	cpuLimit := GetCPULimit(cores)

	if domainSpec.Resources.Requests == nil {
		domainSpec.Resources.Requests = make(map[corev1.ResourceName]resource.Quantity)
	}

	if domainSpec.Resources.Limits == nil {
		domainSpec.Resources.Limits = make(map[corev1.ResourceName]resource.Quantity)
	}

	domainSpec.Resources.Requests[corev1.ResourceCPU] = *cpuRequest
	domainSpec.Resources.Limits[corev1.ResourceCPU] = *cpuLimit

	socketsNeeded, coresNeeded, _ := vm.CalculateCoresAndSockets(cores)

	domainSpec.CPU.Cores = uint32(coresNeeded)
	domainSpec.CPU.Sockets = uint32(socketsNeeded)
	domainSpec.CPU.MaxSockets = uint32(socketsNeeded)

	return nil
}

// setCPUHotpluggable translates cpu configuration to settings in domain.cpu field.
// This field is compatible with memory hotplug.
// Also, remove requests-limits for memory if any.
// Note: we swap cores and sockets to bypass vm-validation webhook.
func (b *KVVM) setCPUHotpluggable(cores int, coreFraction string) error {
	domainSpec := &b.Resource.Spec.Template.Spec.Domain
	if domainSpec.CPU == nil {
		domainSpec.CPU = &virtv1.CPU{}
	}

	fraction, err := ParseCPUCoreFraction(coreFraction)
	if err != nil {
		return err
	}

	b.SetKVVMIAnnotation(CPUResourcesRequestsFractionAnnotation, strconv.Itoa(fraction))

	socketsNeeded, coresPerSocketNeeded, maxCoresPerSocketNeeded := vm.CalculateCoresAndSockets(cores)
	// Use "dynamic cores" hotplug strategy.
	// Workaround: swap cores and sockets in domainSpec to bypass vm-validator webhook.
	b.SetKVVMIAnnotation(VCPUTopologyDynamicCoresAnnotation, "")

	domainSpec.CPU.Cores = uint32(socketsNeeded)
	domainSpec.CPU.Sockets = uint32(coresPerSocketNeeded)
	domainSpec.CPU.MaxSockets = uint32(maxCoresPerSocketNeeded)

	// Remove CPU limits and requests if set by previous implementation.
	res := &b.Resource.Spec.Template.Spec.Domain.Resources
	delete(res.Requests, corev1.ResourceCPU)
	delete(res.Limits, corev1.ResourceCPU)

	return nil
}

// SetMemory sets memory in kvvm.
// There are 2 possibilities to set memory:
// 1. Use domain.memory.guest field: it enabled memory hotplugging, but not set resources.limits.
// 2. Explicitly set limits and requests in domain.resources. No hotplugging in this scenario.
//
// (1) is a new approach, and (2) should be respected for Running VMs started by previous version of the controller.
func (b *KVVM) SetMemory(memorySize resource.Quantity) {
	// Legacy guests have no memory hotplug support: the change goes through a restart.
	if b.opts.OsType == v1alpha2.LegacyOs {
		// Drop domain.memory left by the hotplug strategy, otherwise maxGuest keeps
		// advertising hotpluggable memory slots to a guest switched to Legacy.
		b.Resource.Spec.Template.Spec.Domain.Memory = nil
		b.setMemoryNonHotpluggable(memorySize)

		return
	}
	// Support for VMs started with memory size in requests-limits.
	// TODO delete this in the future (around 3-4 more versions after enabling memory hotplug by default).
	if b.ResourceExists && shouldKeepMemoryNonHotpluggable(b.Resource) {
		b.setMemoryNonHotpluggable(memorySize)
		return
	}

	b.setMemoryHotpluggable(memorySize)
}

// setMemoryNonHotpluggable translates memory size to requests and limits in KVVM.
// Note: this is a first implementation, memory hotplug is not compatible with this strategy.
func (b *KVVM) setMemoryNonHotpluggable(memorySize resource.Quantity) {
	res := &b.Resource.Spec.Template.Spec.Domain.Resources
	if res.Requests == nil {
		res.Requests = make(map[corev1.ResourceName]resource.Quantity)
	}

	if res.Limits == nil {
		res.Limits = make(map[corev1.ResourceName]resource.Quantity)
	}

	res.Requests[corev1.ResourceMemory] = memorySize
	res.Limits[corev1.ResourceMemory] = memorySize

	maxGuest := memorySize.DeepCopy()
	(&maxGuest).Mul(8)

	b.Resource.Spec.Template.Spec.Domain.Memory = &virtv1.Memory{
		MaxGuest: &maxGuest,
	}
}

// setMemoryHotpluggable translates memory size to settings in domain.memory field.
// This field is compatible with memory hotplug.
// Also, remove requests-limits for memory if any.
func (b *KVVM) setMemoryHotpluggable(memorySize resource.Quantity) {
	domain := &b.Resource.Spec.Template.Spec.Domain

	var currentMaxGuest *resource.Quantity

	currentMaxGuestValue := int64(-1)

	if domain.Memory != nil && domain.Memory.MaxGuest != nil {
		currentMaxGuest = domain.Memory.MaxGuest
		currentMaxGuestValue = domain.Memory.MaxGuest.Value()
	}

	// Recreate memory section.
	domain.Memory = &virtv1.Memory{
		Guest: &memorySize,
	}

	status := b.Resource.Status.PrintableStatus
	if b.ResourceExists && (status == virtv1.VirtualMachineStatusRunning || status == virtv1.VirtualMachineStatusMigrating) {
		// Keep maxGuest as is for Running or Migrating machines: the maximum memory of a started domain
		// cannot change, so KubeVirt reports any change of this field as a non-live-updatable one and
		// sets the RestartRequired condition. The new value reaches the domain on the next start.
		domain.Memory.MaxGuest = currentMaxGuest
	} else {
		// Set maxMemory to enable hotplug for mem size >= 1Gi.
		hotplugThreshold := resource.NewQuantity(EnableMemoryHotplugThreshold, resource.BinarySI)
		if featuregates.Default().Enabled(featuregates.HotplugMemoryWithLiveMigration) {
			if memorySize.Cmp(*hotplugThreshold) >= 0 {
				maxMemory := resource.NewQuantity(MaxMemorySizeForHotplug, resource.BinarySI)
				domain.Memory.MaxGuest = maxMemory
			}
		}
		// Set maxGuest to 0 if hotplug is disabled now (mem size < 1Gi) and maxGuest was previously set.
		// Zero value is just a flag to patch memory and remove maxGuest before updating kvvm.
		if memorySize.Cmp(*hotplugThreshold) == -1 && currentMaxGuestValue > 0 {
			domain.Memory.MaxGuest = resource.NewQuantity(0, resource.BinarySI)
		}
	}

	// Remove memory limits and requests if set by previous implementation.
	res := &b.Resource.Spec.Template.Spec.Domain.Resources
	delete(res.Requests, corev1.ResourceMemory)
	delete(res.Limits, corev1.ResourceMemory)
}

func isVMRunningWithCPUResources(kvvm *virtv1.VirtualMachine) bool {
	if kvvm == nil {
		return false
	}

	if kvvm.Status.PrintableStatus != virtv1.VirtualMachineStatusRunning {
		return false
	}

	res := kvvm.Spec.Template.Spec.Domain.Resources
	_, hasCPURequests := res.Requests[corev1.ResourceCPU]
	_, hasCPULimits := res.Limits[corev1.ResourceCPU]

	return hasCPURequests && hasCPULimits
}

func shouldKeepMemoryNonHotpluggable(kvvm *virtv1.VirtualMachine) bool {
	if kvvm == nil {
		return false
	}

	if kvvm.Status.PrintableStatus == virtv1.VirtualMachineStatusRunning || kvvm.Status.PrintableStatus == virtv1.VirtualMachineStatusMigrating {
		// Running or Migrating machines with memory resources should keep as non-hotpluggable.
		// Machines without memory resources should proceed as hotpluggable.
		res := kvvm.Spec.Template.Spec.Domain.Resources
		_, hasMemoryRequests := res.Requests[corev1.ResourceMemory]
		_, hasMemoryLimits := res.Limits[corev1.ResourceMemory]

		return hasMemoryRequests && hasMemoryLimits
	}

	// Proceed as hotpluggable if machine is not Running or Migrating.
	return false
}

func ParseCPUCoreFraction(cpuFraction string) (int, error) {
	if cpuFraction == "" {
		return 100, nil
	}

	fraction := intstr.FromString(cpuFraction)

	value, _, err := getIntOrPercentValueSafely(&fraction)
	if err != nil {
		return 0, fmt.Errorf("invalid value for cpu core fraction: %w", err)
	}

	return value, nil
}

func getIntOrPercentValueSafely(intOrStr *intstr.IntOrString) (int, bool, error) {
	switch intOrStr.Type {
	case intstr.Int:
		return intOrStr.IntValue(), false, nil
	case intstr.String:
		s := intOrStr.StrVal
		if !strings.HasSuffix(s, "%") {
			return 0, false, fmt.Errorf("invalid type: string is not a percentage")
		}

		s = strings.TrimSuffix(intOrStr.StrVal, "%")

		v, err := strconv.Atoi(s)
		if err != nil {
			return 0, false, fmt.Errorf("invalid value %q: %w", intOrStr.StrVal, err)
		}

		return v, true, nil
	}

	return 0, false, fmt.Errorf("invalid type: neither int nor percentage")
}

func GetCPURequest(cores int, coreFraction string) (*resource.Quantity, error) {
	if coreFraction == "" {
		return GetCPULimit(cores), nil
	}

	fraction := intstr.FromString(coreFraction)

	req, err := intstr.GetScaledValueFromIntOrPercent(&fraction, cores*1000, true)
	if err != nil {
		return nil, fmt.Errorf("failed to calculate coreFraction. %w", err)
	}

	if req == 0 {
		return GetCPULimit(cores), nil
	}

	return resource.NewMilliQuantity(int64(req), resource.DecimalSI), nil
}

func GetCPULimit(cores int) *resource.Quantity {
	return resource.NewQuantity(int64(cores), resource.DecimalSI)
}

type SetDiskOptions struct {
	Provisioning *v1alpha2.Provisioning

	ContainerDisk         *string
	PersistentVolumeClaim *string

	IsHotplugged bool
	IsCdrom      bool
	IsEphemeral  bool
	IsReadOnly   bool

	Serial string

	BootOrder uint
}

func (b *KVVM) ClearDisks() {
	b.Resource.Spec.Template.Spec.Domain.Devices.Disks = nil
	b.Resource.Spec.Template.Spec.Volumes = nil
}

// deviceOptions returns the device preset for the VM. The Legacy osType has its
// own pair of presets, because the common paravirtualized one is unusable for it:
// see LegacyDeviceOptions and LegacyVirtioDeviceOptions.
func (b *KVVM) deviceOptions() DeviceOptions {
	if b.opts.OsType == v1alpha2.LegacyOs {
		return LegacyDeviceOptionsPresets.Find(b.opts.EnableParavirtualization)
	}

	return DeviceOptionsPresets.Find(b.opts.EnableParavirtualization)
}

func (b *KVVM) SetDisk(name string, opts SetDiskOptions) error {
	// A guest on the ide bus keeps it even for a volume already marked hotpluggable:
	// that bus cannot be hot-plugged, so the scsi fallback would silently move its
	// disks onto a controller the guest has no driver for.
	isIDEBus := b.opts.OsType == v1alpha2.LegacyOs && !b.opts.EnableParavirtualization
	isHotplugged := opts.IsHotplugged && !isIDEBus
	diskBus, cdromBus := b.deviceOptions().Buses(isHotplugged)

	var dd virtv1.DiskDevice
	if opts.IsCdrom {
		dd.CDRom = &virtv1.CDRomTarget{
			Bus: cdromBus,
		}
	} else {
		dd.Disk = &virtv1.DiskTarget{
			Bus:      diskBus,
			ReadOnly: opts.IsReadOnly,
		}
	}

	disk := virtv1.Disk{
		Name:        name,
		DiskDevice:  dd,
		Serial:      opts.Serial,
		ErrorPolicy: ptr.To(virtv1.DiskErrorPolicyReport),
	}

	if opts.BootOrder > 0 {
		disk.BootOrder = &opts.BootOrder
	}

	b.Resource.Spec.Template.Spec.Domain.Devices.Disks = array.SetArrayElem(
		b.Resource.Spec.Template.Spec.Domain.Devices.Disks, disk,
		func(v1, v2 virtv1.Disk) bool {
			return v1.Name == v2.Name
		}, true,
	)

	var vs virtv1.VolumeSource

	switch {
	case opts.PersistentVolumeClaim != nil && !opts.IsEphemeral:
		vs.PersistentVolumeClaim = &virtv1.PersistentVolumeClaimVolumeSource{
			PersistentVolumeClaimVolumeSource: corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: *opts.PersistentVolumeClaim,
				ReadOnly:  opts.IsReadOnly,
			},
			Hotpluggable: opts.IsHotplugged,
		}

	case opts.PersistentVolumeClaim != nil && opts.IsEphemeral:
		vs.Ephemeral = &virtv1.EphemeralVolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: *opts.PersistentVolumeClaim,
				ReadOnly:  true,
			},
		}

	case opts.ContainerDisk != nil:
		vs.ContainerDisk = &virtv1.ContainerDiskSource{
			Image:        *opts.ContainerDisk,
			Hotpluggable: opts.IsHotplugged,
		}

	case opts.Provisioning != nil:
		switch opts.Provisioning.Type {
		case v1alpha2.ProvisioningTypeSysprepRef:
			if opts.Provisioning.SysprepRef == nil {
				return fmt.Errorf("nil sysprep ref: %s", opts.Provisioning.Type)
			}

			switch opts.Provisioning.SysprepRef.Kind {
			case v1alpha2.SysprepRefKindSecret:
				vs.Sysprep = &virtv1.SysprepSource{
					Secret: &corev1.LocalObjectReference{
						Name: opts.Provisioning.SysprepRef.Name,
					},
				}
			default:
				return fmt.Errorf("unexpected sysprep ref kind: %s", opts.Provisioning.SysprepRef.Kind)
			}
		case v1alpha2.ProvisioningTypeUserData:
			vs.CloudInitNoCloud = &virtv1.CloudInitNoCloudSource{
				UserData: opts.Provisioning.UserData,
			}
		case v1alpha2.ProvisioningTypeUserDataRef:
			if opts.Provisioning.UserDataRef == nil {
				return fmt.Errorf("nil user data ref: %s", opts.Provisioning.Type)
			}

			switch opts.Provisioning.UserDataRef.Kind {
			case v1alpha2.UserDataRefKindSecret:
				vs.CloudInitNoCloud = &virtv1.CloudInitNoCloudSource{
					UserDataSecretRef: &corev1.LocalObjectReference{
						Name: opts.Provisioning.UserDataRef.Name,
					},
				}
			default:
				return fmt.Errorf("unexpected user data ref kind: %s", opts.Provisioning.UserDataRef.Kind)
			}
		default:
			return fmt.Errorf("unexpected provisioning type %s. %w", opts.Provisioning.Type, common.ErrUnknownType)
		}

	default:
		return fmt.Errorf("expected either opts.PersistentVolumeClaim or opts.ContainerDisk to be set, please report a bug")
	}

	volume := virtv1.Volume{
		Name:         name,
		VolumeSource: vs,
	}
	b.Resource.Spec.Template.Spec.Volumes = array.SetArrayElem(
		b.Resource.Spec.Template.Spec.Volumes, volume,
		func(v1, v2 virtv1.Volume) bool {
			return v1.Name == v2.Name
		}, true,
	)

	return nil
}

// RemoveDisk deletes a disk and its volume from the KVVM spec by name.
func (b *KVVM) RemoveDisk(name string) {
	b.Resource.Spec.Template.Spec.Domain.Devices.Disks = slices.DeleteFunc(
		b.Resource.Spec.Template.Spec.Domain.Devices.Disks,
		func(d virtv1.Disk) bool { return d.Name == name },
	)
	b.Resource.Spec.Template.Spec.Volumes = slices.DeleteFunc(
		b.Resource.Spec.Template.Spec.Volumes,
		func(v virtv1.Volume) bool { return v.Name == name },
	)
}

func (b *KVVM) SetTablet(name string) {
	i := virtv1.Input{
		Name: name,
		Bus:  virtv1.InputBusUSB,
		Type: virtv1.InputTypeTablet,
	}

	b.Resource.Spec.Template.Spec.Domain.Devices.Inputs = array.SetArrayElem(
		b.Resource.Spec.Template.Spec.Domain.Devices.Inputs, i,
		func(v1, v2 virtv1.Input) bool {
			return v1.Name == v2.Name
		}, true,
	)
}

// HasTablet checks tablet presence by its name.
func (b *KVVM) HasTablet(name string) bool {
	for _, input := range b.Resource.Spec.Template.Spec.Domain.Devices.Inputs {
		if input.Name == name && input.Type == virtv1.InputTypeTablet {
			return true
		}
	}

	return false
}

func (b *KVVM) SetProvisioning(p *v1alpha2.Provisioning) error {
	if p == nil {
		b.RemoveDisk(CloudInitDiskName)
		b.RemoveDisk(SysprepDiskName)

		return nil
	}

	switch p.Type {
	case v1alpha2.ProvisioningTypeSysprepRef:
		b.RemoveDisk(CloudInitDiskName)
		return b.SetDisk(SysprepDiskName, SetDiskOptions{Provisioning: p, IsCdrom: true})
	case v1alpha2.ProvisioningTypeUserData, v1alpha2.ProvisioningTypeUserDataRef:
		b.RemoveDisk(SysprepDiskName)
		return b.SetDisk(CloudInitDiskName, SetDiskOptions{Provisioning: p})
	default:
		return fmt.Errorf("unexpected provisioning type %s. %w", p.Type, common.ErrUnknownType)
	}
}

// SetSpiceDevices attaches the devices that only make sense together with a SPICE
// display: a video adapter, a sound card and USB redirection slots.
//
// The adapter is virtio-gpu rather than QXL. QXL is the only model that ever sent
// drawing commands to SPICE, but Red Hat dropped its Windows driver at Windows 10, so
// on modern guests it degrades to a plain VGA. virtio-gpu is supported by the Linux
// kernel out of the box and by viogpudo on Windows 10+, though it hands SPICE a ready
// framebuffer, so it does not restore the drawing-command path either — it merely
// beats bochs on resize and overhead.
//
// It should be called after SetMetadata, which copies the annotations of the
// VirtualMachine onto the template: the same key set there by a user must not decide
// anything, spec.spice.enabled is the only source of truth.
func (b *KVVM) SetSpiceDevices(vm *v1alpha2.VirtualMachine) {
	devices := &b.Resource.Spec.Template.Spec.Domain.Devices

	// Turning SPICE off has to undo what turning it on did. The builder works on top
	// of the KVVM that already exists, so devices left behind would outlive the
	// restart: the domain would keep the SPICE display and the launcher pod would keep
	// the memory reserved for it. The video model is not lost — SetVideoModel puts it
	// back right after this when the annotation asks for one.
	if vm.Spec.Spice == nil || !vm.Spec.Spice.Enabled {
		devices.Video = nil
		devices.Sound = nil
		devices.ClientPassthrough = nil

		b.RemoveKVVMIAnnotation(annotations.AnnSpice)

		return
	}

	devices.Video = &virtv1.VideoDevice{Type: "virtio"}
	devices.Sound = &virtv1.SoundDevice{Name: "sound0", Model: "ich9"}
	devices.ClientPassthrough = &virtv1.ClientPassthroughDevices{}

	// The kubevirt fork reads the annotation on the VirtualMachineInstance to decide
	// whether to add the SPICE graphics, the vdagent channel and to route the
	// redirection slots through it, and the same annotation is what its memory
	// overhead calculation keys on. spec.spice.enabled is the user-facing knob, this is
	// how it reaches the domain.
	b.SetKVVMIAnnotation(annotations.AnnSpice, "true")
}

// SetVideoModel overrides the video adapter independently of SPICE. virtio-gpu gives
// plain VNC damage rectangles, a hardware cursor and resize, so it is worth having
// without any SPICE at all. Old guests (XP, Win7) have no virtio-gpu driver and are
// better off on the default bochs/vga, hence the explicit opt-in.
func (b *KVVM) SetVideoModel(vm *v1alpha2.VirtualMachine) {
	model := vm.GetAnnotations()[annotations.AnnVideo]
	if model == "" {
		return
	}

	b.Resource.Spec.Template.Spec.Domain.Devices.Video = &virtv1.VideoDevice{Type: model}
}

func (b *KVVM) SetOSType(osType v1alpha2.OsType) error {
	switch osType {
	case v1alpha2.Windows:
		// Need for `029-use-OFVM_CODE-for-linux.patch`
		// b.SetKVVMIAnnotation(annotations.AnnOsType, string(virtv2.Windows))
		b.Resource.Spec.Template.Spec.Domain.Machine = &virtv1.Machine{
			Type: "q35",
		}
		b.Resource.Spec.Template.Spec.Domain.Devices.AutoattachInputDevice = ptr.To(true)
		b.Resource.Spec.Template.Spec.Domain.Devices.TPM = &virtv1.TPMDevice{}
		b.Resource.Spec.Template.Spec.Domain.Devices.UseVirtioTransitional = nil
		b.Resource.Spec.Template.Spec.Domain.Features = &virtv1.Features{
			ACPI: virtv1.FeatureState{Enabled: ptr.To(true)},
			APIC: &virtv1.FeatureAPIC{FeatureState: virtv1.FeatureState{Enabled: ptr.To(true)}},
			SMM:  &virtv1.FeatureState{Enabled: ptr.To(true)},
			Hyperv: &virtv1.FeatureHyperv{
				Frequencies:     &virtv1.FeatureState{Enabled: ptr.To(true)},
				IPI:             &virtv1.FeatureState{Enabled: ptr.To(true)},
				Reenlightenment: &virtv1.FeatureState{Enabled: ptr.To(true)},
				Relaxed:         &virtv1.FeatureState{Enabled: ptr.To(true)},
				Reset:           &virtv1.FeatureState{Enabled: ptr.To(true)},
				Runtime:         &virtv1.FeatureState{Enabled: ptr.To(true)},
				Spinlocks: &virtv1.FeatureSpinlocks{
					FeatureState: virtv1.FeatureState{Enabled: ptr.To(true)},
					Retries:      ptr.To[uint32](8191),
				},
				TLBFlush: &virtv1.TLBFlush{FeatureState: virtv1.FeatureState{Enabled: ptr.To(true)}},
				VAPIC:    &virtv1.FeatureState{Enabled: ptr.To(true)},
				VPIndex:  &virtv1.FeatureState{Enabled: ptr.To(true)},
			},
		}

		if !b.opts.DisableHypervSyNIC {
			b.Resource.Spec.Template.Spec.Domain.Features.Hyperv.SyNIC = &virtv1.FeatureState{Enabled: ptr.To(true)}
			b.Resource.Spec.Template.Spec.Domain.Features.Hyperv.SyNICTimer = &virtv1.SyNICTimer{
				FeatureState: virtv1.FeatureState{Enabled: ptr.To(true)},
				Direct:       &virtv1.FeatureState{Enabled: ptr.To(true)},
			}
		}

	case v1alpha2.GenericOs:
		b.Resource.Spec.Template.Spec.Domain.Machine = &virtv1.Machine{
			Type: "q35",
		}
		b.Resource.Spec.Template.Spec.Domain.Devices.AutoattachInputDevice = ptr.To(true)
		b.Resource.Spec.Template.Spec.Domain.Devices.TPM = nil
		b.Resource.Spec.Template.Spec.Domain.Devices.Rng = &virtv1.Rng{}
		// Reset what the Legacy branch sets: a VM switched away from it must not keep
		// transitional virtio devices.
		b.Resource.Spec.Template.Spec.Domain.Devices.UseVirtioTransitional = nil
		b.Resource.Spec.Template.Spec.Domain.Features = &virtv1.Features{
			ACPI: virtv1.FeatureState{Enabled: ptr.To(true)},
			SMM:  &virtv1.FeatureState{Enabled: ptr.To(true)},
		}

	case v1alpha2.LegacyOs:
		// The i440fx machine type is the only one legacy guests can boot from: q35
		// exposes PCIe and an ICH9 AHCI controller they have no driver for.
		// "pc" is the QEMU alias for the current i440fx machine, the counterpart of
		// "q35" above; "pc-i440fx" alone is not a machine name.
		b.Resource.Spec.Template.Spec.Domain.Machine = &virtv1.Machine{
			Type: "pc",
		}
		// A usb tablet works here: on the i440fx machine the USB controller is PIIX3
		// UHCI, which these guests have an in-box driver for, and it gives the console
		// absolute pointer positioning instead of relative PS/2 movement.
		b.Resource.Spec.Template.Spec.Domain.Devices.AutoattachInputDevice = ptr.To(true)
		b.Resource.Spec.Template.Spec.Domain.Devices.TPM = nil
		b.Resource.Spec.Template.Spec.Domain.Devices.Rng = nil
		// Ask for transitional virtio devices. The default is non-transitional, which
		// speaks virtio 1.0 only, while the drivers these guests can install are the
		// legacy 0.9.5 ones and would not bind to it. A transitional device speaks both,
		// so it also stays usable for a guest that has modern drivers.
		b.Resource.Spec.Template.Spec.Domain.Devices.UseVirtioTransitional = ptr.To(true)
		b.Resource.Spec.Template.Spec.Domain.Features = &virtv1.Features{
			ACPI: virtv1.FeatureState{Enabled: ptr.To(true)},
			APIC: &virtv1.FeatureAPIC{FeatureState: virtv1.FeatureState{Enabled: ptr.To(true)}},
			// SMM is only available on q35 in QEMU: keeping it enabled on i440fx
			// prevents the domain from starting.
			SMM: &virtv1.FeatureState{Enabled: ptr.To(false)},
		}

	default:
		return fmt.Errorf("unexpected os type %q. %w", osType, common.ErrUnknownType)
	}

	return nil
}

// GetOSSettings returns a portion of devices and features related to d8 VM osType.
func (b *KVVM) GetOSSettings() map[string]interface{} {
	return map[string]interface{}{
		"machine": b.Resource.Spec.Template.Spec.Domain.Machine,
		"devices": map[string]interface{}{
			"autoattach": b.Resource.Spec.Template.Spec.Domain.Devices.AutoattachInputDevice,
			"tpm":        b.Resource.Spec.Template.Spec.Domain.Devices.TPM,
			"rng":        b.Resource.Spec.Template.Spec.Domain.Devices.Rng,
		},
		"features": map[string]interface{}{
			"acpi":   b.Resource.Spec.Template.Spec.Domain.Features.ACPI,
			"apic":   b.Resource.Spec.Template.Spec.Domain.Features.APIC,
			"smm":    b.Resource.Spec.Template.Spec.Domain.Features.SMM,
			"hyperv": b.Resource.Spec.Template.Spec.Domain.Features.Hyperv,
		},
	}
}

func (b *KVVM) ClearNetworkInterfaces() {
	b.Resource.Spec.Template.Spec.Networks = nil
	b.Resource.Spec.Template.Spec.Domain.Devices.Interfaces = nil
}

func (b *KVVM) SetNetworkInterfaceAbsent(name string) {
	for i, iface := range b.Resource.Spec.Template.Spec.Domain.Devices.Interfaces {
		if iface.Name == name {
			b.Resource.Spec.Template.Spec.Domain.Devices.Interfaces[i].State = virtv1.InterfaceStateAbsent
			return
		}
	}
}

func (b *KVVM) RemoveNetworkInterface(name string) {
	spec := &b.Resource.Spec.Template.Spec
	spec.Domain.Devices.Interfaces = slices.DeleteFunc(spec.Domain.Devices.Interfaces, func(i virtv1.Interface) bool {
		return i.Name == name
	})
	spec.Networks = slices.DeleteFunc(spec.Networks, func(n virtv1.Network) bool {
		return n.Name == name
	})
}

func (b *KVVM) SetNetworkInterface(name, macAddress string, acpiIndex int) {
	net := virtv1.Network{
		Name: name,
		NetworkSource: virtv1.NetworkSource{
			Pod: &virtv1.PodNetwork{},
		},
	}
	b.Resource.Spec.Template.Spec.Networks = array.SetArrayElem(
		b.Resource.Spec.Template.Spec.Networks, net,
		func(v1, v2 virtv1.Network) bool {
			return v1.Name == v2.Name
		}, true,
	)

	devPreset := b.deviceOptions()

	iface := virtv1.Interface{
		Name:      name,
		Model:     devPreset.InterfaceModel,
		ACPIIndex: acpiIndex,
		Binding:   &virtv1.PluginBinding{Name: "bpfbridge"},
	}

	if macAddress != "" {
		iface.MacAddress = macAddress
	}

	updated := false

	for i, existing := range b.Resource.Spec.Template.Spec.Domain.Devices.Interfaces {
		if existing.Name == name {
			b.Resource.Spec.Template.Spec.Domain.Devices.Interfaces[i] = iface
			updated = true

			break
		}
	}

	if !updated {
		b.Resource.Spec.Template.Spec.Domain.Devices.Interfaces = append(b.Resource.Spec.Template.Spec.Domain.Devices.Interfaces, iface)
	}
}

// underlayClaimRequestName is the request name inside the SDN-owned
// ResourceClaimTemplate (resourceClaim.spec.devices.requests[].name).
const underlayClaimRequestName = "nic"

// SetUnderlayNetworkDevices reconciles the pod-level resource claims and the
// KubeVirt host devices backing UnderlayNetwork entries (SR-IOV VF passthrough).
// Devices are named with the "un-" prefix; entries with the prefix that are no
// longer desired are removed, everything else is left untouched.
func (b *KVVM) SetUnderlayNetworkDevices(specs network.InterfaceSpecList) {
	templateSpec := &b.Resource.Spec.Template.Spec

	desired := make(map[string]network.InterfaceSpec, len(specs))
	for _, spec := range specs {
		desired[network.UnderlayDeviceName(spec.Name)] = spec
	}

	isStaleUnderlayName := func(name string) bool {
		if _, wanted := desired[name]; wanted {
			return false
		}

		return strings.HasPrefix(name, network.UnderlayDeviceName(""))
	}
	templateSpec.ResourceClaims = slices.DeleteFunc(templateSpec.ResourceClaims, func(claim virtv1.VirtualMachineInstanceResourceClaim) bool {
		return isStaleUnderlayName(claim.Name)
	})
	templateSpec.Domain.Devices.HostDevices = slices.DeleteFunc(templateSpec.Domain.Devices.HostDevices, func(dev virtv1.HostDevice) bool {
		return isStaleUnderlayName(dev.Name)
	})

	for name, spec := range desired {
		claim := virtv1.VirtualMachineInstanceResourceClaim{
			Name:                      name,
			ResourceClaimTemplateName: ptr.To(network.SDNResourceClaimTemplateName(spec.Name)),
		}
		templateSpec.ResourceClaims = array.SetArrayElem(
			templateSpec.ResourceClaims, claim,
			func(v1, v2 virtv1.VirtualMachineInstanceResourceClaim) bool {
				return v1.Name == v2.Name
			}, true,
		)

		dev := virtv1.HostDevice{
			Name: name,
			ClaimRequest: &virtv1.ClaimRequest{
				ClaimName:   name,
				RequestName: underlayClaimRequestName,
			},
		}
		templateSpec.Domain.Devices.HostDevices = array.SetArrayElem(
			templateSpec.Domain.Devices.HostDevices, dev,
			func(v1, v2 virtv1.HostDevice) bool {
				return v1.Name == v2.Name
			}, true,
		)
	}
}

func (b *KVVM) SetBootloader(bootloader v1alpha2.BootloaderType) error {
	if b.Resource.Spec.Template.Spec.Domain.Firmware == nil {
		b.Resource.Spec.Template.Spec.Domain.Firmware = &virtv1.Firmware{}
	}

	switch bootloader {
	case "", v1alpha2.BIOS:
		b.Resource.Spec.Template.Spec.Domain.Firmware.Bootloader = nil
	case v1alpha2.EFI:
		b.Resource.Spec.Template.Spec.Domain.Firmware.Bootloader = &virtv1.Bootloader{
			EFI: &virtv1.EFI{
				SecureBoot: ptr.To(false),
			},
		}
	case v1alpha2.EFIWithSecureBoot:
		if b.Resource.Spec.Template.Spec.Domain.Features == nil {
			b.Resource.Spec.Template.Spec.Domain.Features = &virtv1.Features{}
		}

		b.Resource.Spec.Template.Spec.Domain.Features.SMM = &virtv1.FeatureState{
			Enabled: ptr.To(true),
		}
		b.Resource.Spec.Template.Spec.Domain.Firmware.Bootloader = &virtv1.Bootloader{
			EFI: &virtv1.EFI{
				SecureBoot: ptr.To(true),
				Persistent: ptr.To(true),
			},
		}
	default:
		return fmt.Errorf("unexpected bootloader type %q. %w", bootloader, common.ErrUnknownType)
	}

	return nil
}

// GetBootloaderSettings returns a portion of features related to d8 VM bootloader.
func (b *KVVM) GetBootloaderSettings() map[string]interface{} {
	return map[string]interface{}{
		"firmare": b.Resource.Spec.Template.Spec.Domain.Firmware,
		"features": map[string]interface{}{
			"smm": b.Resource.Spec.Template.Spec.Domain.Features.SMM,
		},
	}
}

func (b *KVVM) SetMetadata(metadata metav1.ObjectMeta) {
	if b.ResourceExists {
		// initialize only
		return
	}

	if b.Resource.Spec.Template.ObjectMeta.Labels == nil {
		b.Resource.Spec.Template.ObjectMeta.Labels = make(map[string]string, len(metadata.Labels))
	}

	if b.Resource.Spec.Template.ObjectMeta.Annotations == nil {
		b.Resource.Spec.Template.ObjectMeta.Annotations = make(map[string]string, len(metadata.Annotations))
	}
	// Exclude module-/KubeVirt-owned keys from the user metadata before copying onto the template;
	// keys kvbuilder already set on the template are untouched (only the user map is filtered).
	maps.Copy(b.Resource.Spec.Template.ObjectMeta.Labels, annotations.ExcludeLabels(metadata.Labels))
	maps.Copy(b.Resource.Spec.Template.ObjectMeta.Annotations, annotations.ExcludeAnnotations(metadata.Annotations))

	b.Resource.Spec.Template.ObjectMeta.Annotations = vm.RemoveNonPropagatableAnnotations(b.Resource.Spec.Template.ObjectMeta.Annotations)
}

func (b *KVVM) ApplyPVNodeAffinity(pvTerms []corev1.NodeSelectorTerm) {
	if len(pvTerms) == 0 {
		return
	}

	affinity := b.Resource.Spec.Template.Spec.Affinity
	if affinity == nil {
		affinity = &corev1.Affinity{}
	}

	if affinity.NodeAffinity == nil {
		affinity.NodeAffinity = &corev1.NodeAffinity{}
	}

	if affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{}
	}

	existing := affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms = nodeaffinity.NarrowTerms(existing, pvTerms)

	b.Resource.Spec.Template.Spec.Affinity = affinity
}

func (b *KVVM) SetUpdateVolumesStrategy(strategy *virtv1.UpdateVolumesStrategy) {
	b.Resource.Spec.UpdateVolumesStrategy = strategy
}

func (b *KVVM) SetUSBMigrationStrategy() {
	b.SetKVVMIAnnotation(virtv1.USBMigrationStrategyAnn, string(virtv1.USBMigrationStrategyIgnore))
}
