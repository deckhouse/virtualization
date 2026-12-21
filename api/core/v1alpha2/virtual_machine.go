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

package v1alpha2

import (
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	virtv1 "kubevirt.io/api/core/v1"
)

const (
	VirtualMachineKind     = "VirtualMachine"
	VirtualMachineResource = "virtualmachines"
)

const (
	CoreFractionAuto            = "Auto"
	CoreFractionAutoPerformance = "AutoPerformance"
	CoreFractionAutoEconomy     = "AutoEconomy"
)

// IsAutoCoreFraction reports whether the VM delegates its CPU request to the autoscaler.
func IsAutoCoreFraction(value string) bool {
	return value == CoreFractionAuto || value == CoreFractionAutoPerformance || value == CoreFractionAutoEconomy
}

// VirtualMachine describes the configuration and status of a virtual machine (VM).
// For a running VM, parameter changes can only be applied after the VM is rebooted, except for the following parameters (they are applied on the fly):
// - `.metadata.labels`.
// - `.metadata.annotations`.
// - `.spec.disruptions.restartApprovalMode`.
// - `.spec.disruptions.runPolicy`.
//
// +kubebuilder:object:root=true
// +crd-enricher:deckhouse:documentation:examples={apiVersion: virtualization.deckhouse.io/v1alpha2, kind: VirtualMachine, metadata: {name: example-vm}, spec: {blockDeviceRefs: [{kind: VirtualDisk, name: example-disk}], cpu: {coreFraction: 10%, cores: 1}, memory: {size: 1Gi}, provisioning: {type: UserDataRef, userDataRef: {kind: Secret, name: cloudinit-for-vms}}, virtualMachineClassName: cpu-host-on-worker-nodes}}
// +kubebuilder:metadata:labels={heritage=deckhouse,module=virtualization}
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories={all,virtualization},scope=Namespaced,shortName={vm},singular=virtualmachine
// +kubebuilder:printcolumn:name="Phase",type="string",JSONPath=".status.phase",description="The phase of the virtual machine."
// +kubebuilder:printcolumn:name="Uptime",type="date",JSONPath=".status.stats.lastStartTime",description="Time since the virtual machine started running."
// +kubebuilder:printcolumn:name="Cores",priority=1,type="string",JSONPath=".spec.cpu.cores",description="The number of cores of the virtual machine."
// +kubebuilder:printcolumn:name="CoreFraction",priority=1,type="string",JSONPath=".spec.cpu.coreFraction",description="Virtual machine core fraction. The range of available values is set in the `sizePolicy` parameter of the VirtualMachineClass; if it is not set, use values within the 1–100% range."
// +kubebuilder:printcolumn:name="Memory",priority=1,type="string",JSONPath=".spec.memory.size",description="The amount of memory of the virtual machine."
// +kubebuilder:printcolumn:name="Need restart",priority=1,type="string",JSONPath=".status.conditions[?(@.type=='AwaitingRestartToApplyConfiguration')].status",description="A restart of the virtual machine is required."
// +kubebuilder:printcolumn:name="Agent",priority=1,type="string",JSONPath=".status.conditions[?(@.type=='AgentReady')].status",description="Agent status."
// +kubebuilder:printcolumn:name="Migratable",priority=1,type="string",JSONPath=".status.conditions[?(@.type=='Migratable')].status",description="Is it possible to migrate a virtual machine."
// +kubebuilder:printcolumn:name="Node",type="string",JSONPath=".status.nodeName",description="The node where the virtual machine is running."
// +kubebuilder:printcolumn:name="IPAddress",type="string",JSONPath=".status.ipAddress",description="The IP address of the virtual machine."
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp",description="Time of creation resource."
// +genclient
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
type VirtualMachine struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   VirtualMachineSpec   `json:"spec"`
	Status VirtualMachineStatus `json:"status,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="has(self.osType) && self.osType == 'Legacy' ? !has(self.bootloader) || self.bootloader == 'BIOS' : true",message="The Legacy osType requires the BIOS bootloader."
// +kubebuilder:validation:XValidation:rule="has(self.osType) && self.osType == 'Legacy' ? !has(self.provisioning) : true",message="The Legacy osType does not support provisioning: such operating systems have no cloud-init or Sysprep support."
// +kubebuilder:validation:XValidation:rule="has(self.osType) && self.osType == 'Legacy' && has(self.enableParavirtualization) && !self.enableParavirtualization ? size(self.blockDeviceRefs) <= 4 : true",message="The Legacy osType with enableParavirtualization=false supports at most 4 block devices."
type VirtualMachineSpec struct {
	// +kubebuilder:default:="AlwaysOnUnlessStoppedManually"
	RunPolicy RunPolicy `json:"runPolicy,omitempty"`

	// Name for the associated `virtualMachineIPAddress` resource.
	// Specified when it is necessary to use a previously created IP address of the VM.
	// If not explicitly specified, by default a `virtualMachineIPAddress` resource is created for the VM with a name similar to the VM resource (`.metadata.name`).
	VirtualMachineIPAddress string `json:"virtualMachineIPAddressName,omitempty"`

	// +crd-enricher:raw:items.properties.maxSkew.description="MaxSkew describes the degree to which VMs may be unevenly distributed.\nWhen `whenUnsatisfiable=DoNotSchedule`, it is the maximum permitted difference between the number of matching VMs in the target topology and the global minimum.\nThe global minimum is the minimum number of matching VMs in an eligible domain, or zero if the number of eligible domains is less than MinDomains.\n\nFor example, in a 3-zone cluster with MaxSkew set to 1 and VMs with the same labelSelector spread as 2/2/1 across zone1, zone2, and zone3, the global minimum is 1:\n- if MaxSkew is 1, the incoming VM can only be scheduled to zone3 (becoming 2/2/2); scheduling it onto zone1 or zone2 would make the ActualSkew (3-1) violate MaxSkew (1);\n- if MaxSkew is 2, the incoming VM can be scheduled onto any zone.\n\nWhen `whenUnsatisfiable=ScheduleAnyway`, it is used to give higher precedence to topologies that satisfy it.\nIt is a required field. Default value is 1 and 0 is not allowed."
	// +crd-enricher:raw:items.properties.minDomains.description="MinDomains indicates a minimum number of eligible domains.\nWhen the number of eligible domains with matching topology keys is less than minDomains, Topology Spread treats the global minimum as 0, and then the skew is calculated.\nWhen the number of eligible domains with matching topology keys equals or is greater than minDomains, this value has no effect on scheduling.\nAs a result, when the number of eligible domains is less than minDomains, the scheduler will not schedule more than maxSkew VMs to those domains.\nIf the value is nil, the constraint behaves as if MinDomains is equal to 1.\nValid values are integers greater than 0.\nWhen the value is not nil, WhenUnsatisfiable must be DoNotSchedule.\n\nFor example, in a 3-zone cluster with MaxSkew set to 2, MinDomains set to 5, and VMs with the same labelSelector spread as 2/2/2 across zone1, zone2, and zone3, the number of domains is less than 5 (MinDomains), so the global minimum is treated as 0.\nIn this situation, a new VM with the same labelSelector cannot be scheduled, because the computed skew would be 3 (3-0) if the new VM is scheduled to any of the three zones, which violates MaxSkew."
	// +crd-enricher:raw:items.properties.whenUnsatisfiable.description="WhenUnsatisfiable indicates how to deal with a VM if it does not satisfy the spread constraint.\n- DoNotSchedule (default) tells the scheduler not to schedule it.\n- ScheduleAnyway tells the scheduler to schedule the VM in any location, but giving higher precedence to topologies that would help reduce the skew.\n\nA constraint is considered Unsatisfiable for an incoming VM if and only if every possible node assignment for that VM would violate MaxSkew on some topology.\nFor example, in a 3-zone cluster with MaxSkew set to 1 and VMs with the same labelSelector spread as 3/1/1 across zone1, zone2, and zone3, if WhenUnsatisfiable is DoNotSchedule, the incoming VM can only be scheduled to zone2 or zone3 (becoming 3/2/1 or 3/1/2), because ActualSkew (2-1) on zone2 or zone3 satisfies MaxSkew (1).\nIn other words, the cluster can still be imbalanced, but the scheduler will not make it more imbalanced.\nIt is a required field."
	TopologySpreadConstraints []corev1.TopologySpreadConstraint `json:"topologySpreadConstraints,omitempty"`

	Affinity *VMAffinity `json:"affinity,omitempty"`

	// NodeSelector must match a node's labels for the VM to be scheduled on that node.
	// [The same](https://kubernetes.io/docs/tasks/configure-pod-container/assign-pods-nodes//) as in the pods `spec.nodeSelector` parameter in Kubernetes.
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// PriorityClassName [The same](https://kubernetes.io/docs/concepts/scheduling-eviction/pod-priority-preemption/)  as in the pods `spec.priorityClassName` parameter in Kubernetes.
	PriorityClassName string `json:"priorityClassName,omitempty"`

	// Tolerations define rules to tolerate node taints.
	// The same](https://kubernetes.io/docs/concepts/scheduling-eviction/taint-and-toleration/) as in the pods `spec.tolerations` parameter in Kubernetes.
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`

	// +kubebuilder:default:={"restartApprovalMode": "Manual"}
	Disruptions *Disruptions `json:"disruptions,omitempty"`

	// Grace period observed after signalling a VM to stop after which the VM is force terminated.
	// +kubebuilder:default:=60
	TerminationGracePeriodSeconds *int64 `json:"terminationGracePeriodSeconds,omitempty"`

	// Use the `virtio` bus to connect virtual devices of the VM. Set false to disable `virtio` for this VM.
	// Note: To use paravirtualization mode, some operating systems require the appropriate drivers to be installed.
	// Note: For the `Legacy` osType set it to false unless the virtio drivers are already installed in the guest OS: these operating systems have no built-in ones and will not boot with virtio devices.
	// +kubebuilder:default:=true
	EnableParavirtualization *bool `json:"enableParavirtualization,omitempty"`

	// Settings of the SPICE display.
	Spice *SpiceSpec `json:"spice,omitempty"`

	// +kubebuilder:default:="Generic"
	OsType OsType `json:"osType,omitempty"`
	// +kubebuilder:default:="BIOS"
	Bootloader BootloaderType `json:"bootloader,omitempty"`
	// Name of the `VirtualMachineClass` resource describing the requirements for a virtual CPU, memory and the resource allocation policy and node placement policies for virtual machines.
	VirtualMachineClassName string     `json:"virtualMachineClassName"`
	CPU                     CPUSpec    `json:"cpu"`
	Memory                  MemorySpec `json:"memory"`
	// List of block devices that can be mounted by disks belonging to the virtual machine.
	// The order of booting is determined by the order in the list.
	// +kubebuilder:validation:MinItems:=1
	// +kubebuilder:validation:MaxItems:=16
	BlockDeviceRefs []BlockDeviceSpecRef `json:"blockDeviceRefs"`
	Provisioning    *Provisioning        `json:"provisioning,omitempty"`

	// Live migration policy type.
	LiveMigrationPolicy LiveMigrationPolicy `json:"liveMigrationPolicy"`
	Networks            []NetworksSpec      `json:"networks,omitempty"`
	// List of USB devices to attach to the virtual machine.
	// Devices are referenced by name of USBDevice resource in the same namespace.
	// +kubebuilder:validation:MaxItems:=8
	USBDevices []USBDeviceSpecRef `json:"usbDevices,omitempty"`
	// List of PCI devices to attach to the virtual machine.
	// Devices are referenced by name of PCIDevice resource in the same namespace.
	// All devices must reside on the same node; changing the list requires a restart of the virtual machine.
	// +kubebuilder:validation:MaxItems:=8
	PCIDevices []PCIDeviceSpecRef `json:"pciDevices,omitempty"`
	// List of GPU devices to attach to the virtual machine.
	// Each entry references a GPUClass by name; list order is not significant.
	// This feature requires the GPU feature gate.
	// +kubebuilder:validation:MaxItems:=16
	// +listType=atomic
	GPUs []GPUDeviceSpec `json:"gpus,omitempty"`
}

func (s *VirtualMachineSpec) IsParavirtualizationEnabled() bool {
	if s == nil {
		return true
	}
	return s.EnableParavirtualization == nil || *s.EnableParavirtualization
}

// RunPolicy parameter defines the VM startup policy
// * `AlwaysOn` - after creation the VM is always in a running state, even in case of its shutdown by OS means.
// * `AlwaysOff` - after creation the VM is always in the off state.
// * `Manual` - after creation the VM is switched off, the VM state (switching on/off) is controlled via sub-resources or OS means.
// * `AlwaysOnUnlessStoppedManually` - after creation the VM is always in a running state. The VM can be shutdown by means of the OS or use the d8 utility: `d8 v stop <vm_name>`.
//
// +kubebuilder:validation:Enum={AlwaysOn,AlwaysOff,Manual,AlwaysOnUnlessStoppedManually}
type RunPolicy string

const (
	AlwaysOnPolicy                RunPolicy = "AlwaysOn"
	AlwaysOffPolicy               RunPolicy = "AlwaysOff"
	ManualPolicy                  RunPolicy = "Manual"
	AlwaysOnUnlessStoppedManually RunPolicy = "AlwaysOnUnlessStoppedManually"
)

// The OsType parameter allows you to select the type of used OS, for which a VM with an optimal set of required virtual devices and parameters will be created.
//
// * Windows - for Microsoft Windows family operating systems.
// * Generic - for other types of OS.
// * Legacy - for operating systems with no built-in AHCI or virtio drivers (Windows XP, 2000, Server 2003, DOS-era systems, Linux kernels older than 2.6.19): the i440fx chipset and `BIOS` only. Set `enableParavirtualization` to false to get an IDE bus, an RTL8139 adapter and a limit of 4 block devices; with it on, disks move to virtio-blk while the CD-ROM stays on IDE. Provisioning, changing `.spec.blockDeviceRefs` on a running VM, CPU and memory hot-plugging are unavailable, and the guest agent is reported as an unsupported version.
// +kubebuilder:validation:Enum={Windows,Generic,Legacy}
type OsType string

const (
	Windows   OsType = "Windows"
	GenericOs OsType = "Generic"
	LegacyOs  OsType = "Legacy"
)

// The BootloaderType defines bootloader for VM.
// * BIOS - use legacy BIOS.
// * EFI - use Unified Extensible Firmware (EFI/UEFI).
// * EFIWithSecureBoot - use UEFI/EFI with SecureBoot support.
// +kubebuilder:validation:Enum={BIOS,EFI,EFIWithSecureBoot}
type BootloaderType string

const (
	BIOS              BootloaderType = "BIOS"
	EFI               BootloaderType = "EFI"
	EFIWithSecureBoot BootloaderType = "EFIWithSecureBoot"
)

// CPUSpec specifies the CPU settings for the VM.
type CPUSpec struct {
	// Specifies the number of cores inside the VM. The value must be greater or equal 1.
	// +kubebuilder:validation:Format:=int32
	// +kubebuilder:validation:Minimum=1
	Cores int `json:"cores"`

	// Set a fixed CPU percentage or select an automatic mode in EE.
	// Auto follows CPU usage. AutoPerformance requests extra capacity.
	// AutoEconomy requests less CPU for background jobs.
	// The class limits the range. Automatic modes never select 100%.
	// If not specified, the default value from the VirtualMachineClass will be used.
	// +kubebuilder:validation:Pattern=`^(Auto|AutoPerformance|AutoEconomy|(100|[1-9][0-9]?)%)$`
	CoreFraction string `json:"coreFraction,omitempty"`
}

// MemorySpec specifies the memory settings for the VM.
type MemorySpec struct {
	Size resource.Quantity `json:"size"`
}

// RestartApprovalMode defines a restart approving mode: Manual or Automatic.
// +kubebuilder:validation:Enum={Manual,Automatic}
type RestartApprovalMode string

const (
	Automatic RestartApprovalMode = "Automatic"
	Manual    RestartApprovalMode = "Manual"
)

// SpiceSpec is an object rather than a single boolean on purpose: SPICE has settings
// that belong next to the switch, the maximum resolution advertised to the guest above
// all, and a field cannot grow into an object within an API version.
//
// A resolution field would make the memory overhead a function of that field, and the
// overhead is currently two constants in the kubevirt fork (SpiceStaticOverhead and
// SpiceSessionOverhead in pkg/virt-controller/services/template.go). What is known so
// far, and what is not:
//
//   - Measured at 1280x800 with no client attached: +28 MiB on Windows 11 with 4 GiB of
//     RAM, +15 MiB on a Linux guest with 1 GiB, plus 10-13 MiB for a connected client.
//     The constants stand at 35Mi and 44Mi, the static one following the worse guest, so
//     today's numbers have room.
//   - Reading the server code says the static part does not scale with the resolution,
//     while the session part follows the area that changes rather than the pixel count:
//     the GLZ dictionary is sized once when the channel opens and the image cache is a
//     1024-entry table.
//   - That reading is NOT measured. Nobody has run the same guest at two resolutions and
//     compared the numbers.
//
// So whoever adds the field measures first: same VM, same scene, two resolutions, RSS of
// qemu minus its guest mappings, taken after the process settles (a fresh one reads
// 15-20 MiB low). If the overhead turns out to scale, the constants become a function of
// the requested resolution rather than a pair of numbers, and the pod gets sized off the
// spec field instead of off a fixed budget.
//
// The field is planned as spec.spice.resolution, taking named presets rather than a pixel
// pair — HD, FHD, QHD, UHD — so that a user picks a screen size instead of doing arithmetic.
// Note that the video device is shared: VNC renders the same framebuffer, so whatever this
// field sets is what a VNC client sees too, SPICE switched off included.
//
// Video memory is the real ceiling, and it is a constant today: the converter pins VRam at
// 16384 KiB with a single head (pkg/virt-launcher/virtwrap/converter/converter.go). The
// value comes from upstream KubeVirt and the fork does not change it. At 32 bits per pixel
// that gives:
//
//	HD  1280x720   3.5 MiB   fits
//	FHD 1920x1080    8 MiB   fits
//	QHD 2560x1440   14 MiB   only just
//	UHD 3840x2160   32 MiB   does not fit — vram has to grow first
//
// So the knob is two changes, not one: the preset the user picks, and vram derived from
// that preset instead of the hardcoded 16384.
type SpiceSpec struct {
	// Enable the SPICE display on the VM. SPICE is added next to VNC rather than
	// replacing it, so existing VNC sessions keep working; a SPICE client also gets
	// sound, USB redirection from the client and a clipboard shared with the guest.
	// Note: SPICE reserves memory whether a client is connected or not. It is accounted
	// for in the VM overhead, so the launcher pod becomes larger.
	// Note: changing this parameter requires a VM restart.
	// +kubebuilder:default:=false
	Enabled bool `json:"enabled"`
}

// Disruptions describes the policy for applying changes that require rebooting the VM
// Changes to some VM configuration settings require a reboot of the VM to apply them. This policy allows you to specify the behavior of how the VM will respond to such changes.
type Disruptions struct {
	RestartApprovalMode RestartApprovalMode `json:"restartApprovalMode,omitempty"`
}

// Provisioning is a block allows you to configure the provisioning script for the VM.
//
// +kubebuilder:validation:XValidation:rule="self.type == 'UserData' ? has(self.userData) && !has(self.userDataRef) && !has(self.sysprepRef) : true",message="UserData cannot have userDataRef or sysprepRef."
// +kubebuilder:validation:XValidation:rule="self.type == 'UserDataRef' ? has(self.userDataRef) && !has(self.userData) && !has(self.sysprepRef) : true",message="UserDataRef cannot have userData or sysprepRef."
// +kubebuilder:validation:XValidation:rule="self.type == 'SysprepRef' ? has(self.sysprepRef) && !has(self.userData) && !has(self.userDataRef) : true",message="SysprepRef cannot have userData or userDataRef."
type Provisioning struct {
	Type ProvisioningType `json:"type"`
	// Inline cloud-init userdata script.
	UserData    string       `json:"userData,omitempty"`
	UserDataRef *UserDataRef `json:"userDataRef,omitempty"`
	SysprepRef  *SysprepRef  `json:"sysprepRef,omitempty"`
}

// UserDataRef is reference to an existing resource with a cloud-init script.
// Resource structure for userDataRef type:
// * `.data.userData`.
type UserDataRef struct {
	// The kind of existing cloud-init automation resource.
	// The following options are supported:
	//   - Secret
	//
	// +kubebuilder:validation:Enum:={Secret}
	// +kubebuilder:default:="Secret"
	Kind UserDataRefKind `json:"kind,omitempty"`
	Name string          `json:"name"`
}

type UserDataRefKind string

const (
	UserDataRefKindSecret UserDataRefKind = "Secret"
)

// SysprepRef is reference to an existing Windows sysprep automation.
// Resource structure for the SysprepRef type:
// * `.data.autounattend.xml`.
// * `.data.unattend.xml`.
type SysprepRef struct {
	// The kind of existing Windows sysprep automation resource.
	// The following options are supported:
	//  - Secret
	// +kubebuilder:validation:Enum:={Secret}
	// +kubebuilder:default:="Secret"
	Kind SysprepRefKind `json:"kind,omitempty"`
	Name string         `json:"name"`
}

type SysprepRefKind string

const (
	SysprepRefKindSecret SysprepRefKind = "Secret"
)

// LiveMigrationPolicy defines policy for live migration process:
// * `AlwaysSafe` - Use Safe options for automatic and VMOP migrations. Do not enable CPU throttling.
// * `PreferSafe` - Use Safe options for automatic migrations. CPU throttling can be enabled with force=true in VMOP.
// * `AlwaysForced` - Enable CPU throttling for automatic and VMOP migrations. No way to disable CPU throttling.
// * `PreferForced` - Enable CPU throttling for automatic migrations. CPU throttling can be disabled with force=false in VMOP.
//
// +kubebuilder:validation:Enum={AlwaysSafe,PreferSafe,AlwaysForced,PreferForced}
type LiveMigrationPolicy string

const (
	NetworksTypeMain            = "Main"
	NetworksTypeNetwork         = "Network"
	NetworksTypeClusterNetwork  = "ClusterNetwork"
	NetworksTypeUnderlayNetwork = "UnderlayNetwork"
)

type NetworksSpec struct {
	ID                           *int   `json:"id,omitempty"`
	Type                         string `json:"type"`
	Name                         string `json:"name,omitempty"`
	VirtualMachineMACAddressName string `json:"virtualMachineMACAddressName,omitempty"`
	// IPAddressName is the name of the `IPAddress` resource (SDN module, network.deckhouse.io/v1alpha1)
	// to use for a static IP address on this network interface.
	// If specified, the referenced IPAddress is used instead of automatic allocation from the network pool.
	// For the `Main` network the referenced IPAddress must belong to the `main` ClusterNetwork and requires
	// an address pool configured for it in the `sdn` module; changing it requires a restart of the virtual machine.
	// Cannot be combined with `spec.virtualMachineIPAddressName`.
	// For additional networks (Network, ClusterNetwork) without a configured pool, the field is ignored.
	IPAddressName string `json:"ipAddressName,omitempty"`
	// VLANID is the VLAN tag to set on the SR-IOV virtual function.
	// Only applicable to networks of type UnderlayNetwork.
	VLANID *int `json:"vlanID,omitempty"`
}

const (
	// Manual and Never are not in the CRD enum: only the module-wide override accepts them.
	ManualMigrationPolicy       LiveMigrationPolicy = "Manual"
	NeverMigrationPolicy        LiveMigrationPolicy = "Never"
	AlwaysSafeMigrationPolicy   LiveMigrationPolicy = "AlwaysSafe"
	PreferSafeMigrationPolicy   LiveMigrationPolicy = "PreferSafe"
	AlwaysForcedMigrationPolicy LiveMigrationPolicy = "AlwaysForced"
	PreferForcedMigrationPolicy LiveMigrationPolicy = "PreferForced"
)

type VirtualMachineStatus struct {
	// +crd-enricher:raw:description="The current phase of a virtual machine:\n\n* `Pending`: The VM is waiting for its dependent resources, such as disks, images, or IP addresses, to become ready.\n* `Starting`: All dependent resources are ready, and the VM is being started on one of the cluster nodes.\n* `Running`: The VM is running.\n* `Migrating`: The VM is being moved to another node of the cluster or to another site by live migration.\n* `Stopping`: The VM is shutting down or restarting.\n* `Stopped`: The VM is stopped and consumes no compute resources.\n* `Pause`: The VM is paused.\n* `Degraded`: An error occurred during the VM startup or while it was running.\n* `Terminating`: The VM is being deleted.\n"
	Phase MachinePhase `json:"phase"`
	// The name of the node on which the VM is currently running.
	Node string `json:"nodeName"`
	// Name of the VirtualMachineIPAddress resource with an IP address of the VM.
	VirtualMachineIPAddress string `json:"virtualMachineIPAddressName"`
	// IP address of VM.
	IPAddress string `json:"ipAddress"`
	// The list of attached block device attachments.
	BlockDeviceRefs []BlockDeviceStatusRef                   `json:"blockDeviceRefs,omitempty"`
	GuestOSInfo     virtv1.VirtualMachineInstanceGuestOSInfo `json:"guestOSInfo,omitempty"`
	// Detailed state of the virtual machine lifecycle.
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// VirtualMachine statistics.
	Stats *VirtualMachineStats `json:"stats,omitempty"`
	// Migration info.
	MigrationState *VirtualMachineMigrationState `json:"migrationState,omitempty"`
	// Generating a resource that was last processed by the controller.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Resource values recommended by the Vertical VirtualMachine Autoscaler (EE). Empty
	// when autoscaling is off for the VM.
	RecommendedResources *RecommendedResourcesStatus `json:"recommendedResources,omitempty"`

	/*
		Change operation has these fields:
		* operation enum(add|remove|replace)
		* path string
		* currentValue any (bool|int|string|struct|array of structs)
		* desiredValue any (bool|int|string|struct|array of structs)
		Such 'any' type can't be described using the OpenAPI v3 schema.
		The workaround is to declare a whole change operation structure
		using 'type: object' and 'x-kubernetes-preserve-fields: true'.
	*/

	// RestartAwaitingChanges holds operations to be manually approved before applying to the virtual machine spec.
	RestartAwaitingChanges []apiextensionsv1.JSON `json:"restartAwaitingChanges,omitempty"`
	// List of virtual machine pods.
	VirtualMachinePods []VirtualMachinePod `json:"virtualMachinePods,omitempty"`
	// Hypervisor versions.
	Versions  Versions         `json:"versions,omitempty"`
	Resources ResourcesStatus  `json:"resources,omitempty"`
	Networks  []NetworksStatus `json:"networks,omitempty"`
	// List of USB devices attached to the virtual machine.
	USBDevices []USBDeviceStatusRef `json:"usbDevices,omitempty"`
	// List of PCI devices attached to the virtual machine.
	PCIDevices []PCIDeviceStatusRef `json:"pciDevices,omitempty"`
}

type VirtualMachineStats struct {
	// The history of phases.
	PhasesTransitions []VirtualMachinePhaseTransitionTimestamp `json:"phasesTransitions,omitempty"`
	// Launch information.
	LaunchTimeDuration VirtualMachineLaunchTimeDuration `json:"launchTimeDuration,omitempty"`
	// LastStartTime is the timestamp when the virtual machine last started running.
	LastStartTime *metav1.Time `json:"lastStartTime,omitempty"`
}

// VirtualMachinePhaseTransitionTimestamp gives a timestamp in relation to when a phase is set on a vm.
type VirtualMachinePhaseTransitionTimestamp struct {
	Phase MachinePhase `json:"phase,omitempty"`
	// PhaseTransitionTimestamp is the timestamp of when the phase change occurred
	// +kubebuilder:validation:Format:=date-time
	// +nullable
	Timestamp metav1.Time `json:"timestamp,omitempty"`
}

type VirtualMachineLaunchTimeDuration struct {
	// The waiting time for dependent resources. pending -> starting.
	// +nullable
	WaitingForDependencies *metav1.Duration `json:"waitingForDependencies,omitempty"`
	// The waiting time for the virtual machine to start. starting -> running.
	// +nullable
	VirtualMachineStarting *metav1.Duration `json:"virtualMachineStarting,omitempty"`
	// The waiting time for the guestOsAgent to start. running -> running with guestOSAgent.
	// +nullable
	GuestOSAgentStarting *metav1.Duration `json:"guestOSAgentStarting,omitempty"`
}

type VirtualMachineMigrationState struct {
	// Migration start time.
	StartTimestamp *metav1.Time `json:"startTimestamp,omitempty"`
	// Migration end time.
	EndTimestamp *metav1.Time           `json:"endTimestamp,omitempty"`
	Target       VirtualMachineLocation `json:"target,omitempty"`
	Source       VirtualMachineLocation `json:"source,omitempty"`
	Result       MigrationResult        `json:"result,omitempty"`
	// VolumeMigration is true when the disks of the virtual machine move to another storage
	// along with its memory.
	VolumeMigration bool `json:"volumeMigration,omitempty"`
}

// MigrationResult defines a migration result
// +kubebuilder:validation:Enum:={"Succeeded","Failed",""}
type MigrationResult string

const (
	MigrationResultSucceeded MigrationResult = "Succeeded"
	MigrationResultFailed    MigrationResult = "Failed"
)

type VirtualMachineLocation struct {
	// The name of the node on which the VM is currently migrating.
	Node string `json:"node,omitempty"`
	// The name of the pod where the VM is currently being migrated.
	Pod string `json:"pod,omitempty"`
	// Name of the ProjectPeer resource in this project that identifies the source or destination site. Empty for a migration within this cluster.
	ProjectPeerName string `json:"projectPeerName,omitempty"`
}

type VirtualMachinePod struct {
	// Name of virtual machine pod.
	Name string `json:"name"`
	// Current working pod.
	Active bool `json:"active"`
}

// ResourcesStatus defines resource usage statistics.
type ResourcesStatus struct {
	CPU    CPUStatus    `json:"cpu,omitempty"`
	Memory MemoryStatus `json:"memory,omitempty"`
}

// RecommendedResourcesStatus defines the resource values recommended by the Vertical
// VirtualMachine Autoscaler (EE). They are what the autoscaler asks for; the values
// actually applied to the VM are published in `status.resources`.
type RecommendedResourcesStatus struct {
	CPU CPURecommendedResourcesStatus `json:"cpu,omitempty"`
}

// CPURecommendedResourcesStatus defines the CPU values recommended by the Vertical
// VirtualMachine Autoscaler.
type CPURecommendedResourcesStatus struct {
	// CoreFraction recommended by the autoscaler when `spec.cpu.coreFraction` is `Auto`.
	// The virtual machine controller applies it and publishes the applied value in
	// `status.resources.cpu.coreFraction`. Empty when autoscaling is off.
	// +kubebuilder:validation:Pattern=`^(100|[1-9][0-9]?)%$`
	CoreFraction string `json:"coreFraction,omitempty"`
}

// CPUStatus defines statistics about the CPU resource usage.
type CPUStatus struct {
	// Current number of cores inside the VM.
	Cores int `json:"cores"`
	// Current CoreFraction.
	CoreFraction string `json:"coreFraction,omitempty"`
	// Requested cores.
	RequestedCores resource.Quantity `json:"requestedCores,omitempty"`
	// runtime overhead.
	RuntimeOverhead resource.Quantity `json:"runtimeOverhead,omitempty"`
	// Topology with Cores count and Sockets count.
	Topology Topology `json:"topology,omitempty"`
}

// Topology defines count of used CPU cores and sockets.
type Topology struct {
	// Current number of cores inside the VM.
	CoresPerSocket int `json:"coresPerSocket"`
	// Current number of cores inside the VM.
	Sockets int `json:"sockets"`
}

// MemoryStatus defines statistics about the Memory resource usage.
type MemoryStatus struct {
	// Current memory size.
	Size resource.Quantity `json:"size"`
	// Memory runtime overhead.
	RuntimeOverhead resource.Quantity `json:"runtimeOverhead,omitempty"`
}

// Versions defines statistics about the hypervisor versions.
type Versions struct {
	// Qemu is the version of the qemu hypervisor.
	Qemu string `json:"qemu,omitempty"`
	// Libvirt is the version of the libvirt.
	Libvirt string `json:"libvirt,omitempty"`
}

type NetworksStatus struct {
	ID                           int    `json:"id,omitempty"`
	Type                         string `json:"type"`
	Name                         string `json:"name,omitempty"`
	MAC                          string `json:"macAddress,omitempty"`
	VirtualMachineMACAddressName string `json:"virtualMachineMACAddressName,omitempty"`
	// IPAddress is the IP address allocated for this network interface by the `sdn` module from the network pool.
	// Filled for additional networks with IPAM configured and for the `Main` network when its address
	// is managed by the `sdn` module. Empty for networks without a configured pool.
	IPAddress string `json:"ipAddress,omitempty"`
	// IPAddressName is the name of the `IPAddress` resource (`sdn` module) the address of this network interface comes from.
	IPAddressName string `json:"ipAddressName,omitempty"`
}

// MachinePhase defines the current phase of the virtual machine.
// +kubebuilder:validation:Enum:={Pending,Running,Terminating,Stopped,Stopping,Starting,Migrating,Pause,Degraded}
type MachinePhase string

const (
	MachinePending     MachinePhase = "Pending"
	MachineRunning     MachinePhase = "Running"
	MachineTerminating MachinePhase = "Terminating"
	MachineStopped     MachinePhase = "Stopped"
	MachineStopping    MachinePhase = "Stopping"
	MachineStarting    MachinePhase = "Starting"
	MachineMigrating   MachinePhase = "Migrating"
	MachinePause       MachinePhase = "Pause"
	MachineDegraded    MachinePhase = "Degraded"
)

// VirtualMachineList contains a list of VirtualMachine
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
type VirtualMachineList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`

	// Items provides a list of VirtualMachines
	Items []VirtualMachine `json:"items"`
}

// ProvisioningType parameter defines the type of provisioning script:
//
// Parameters supported for using the provisioning script:
// * UserData - use the cloud-init in the .spec.provisioning.UserData section.
// * UserDataRef - use a cloud-init script that resides in a different resource.
// * SysprepRef - Use a Windows Automation script that resides in a different resource.
// More information: https://cloudinit.readthedocs.io/en/latest/reference/examples.html
type ProvisioningType string

const (
	ProvisioningTypeUserData    ProvisioningType = "UserData"
	ProvisioningTypeUserDataRef ProvisioningType = "UserDataRef"
	ProvisioningTypeSysprepRef  ProvisioningType = "SysprepRef"
)

const (
	SecretTypeCloudInit corev1.SecretType = "provisioning.virtualization.deckhouse.io/cloud-init"
	SecretTypeSysprep   corev1.SecretType = "provisioning.virtualization.deckhouse.io/sysprep"
)

// USBDeviceSpecRef references a USB device by name.
type USBDeviceSpecRef struct {
	// The name of USBDevice resource in the same namespace.
	Name string `json:"name"`
}

// GPUDeviceSpec requests a GPU device by GPUClass.
type GPUDeviceSpec struct {
	// Name of the GPUClass that selects the GPU to attach, for example nvidia-h100.
	// The GPUClass must already exist: a DRA DeviceClass with the same name is
	// created by the GPU module and is used to allocate the device.
	// +kubebuilder:validation:MinLength:=1
	// +kubebuilder:validation:MaxLength:=253
	// +kubebuilder:validation:Pattern:=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	GPUClassName string `json:"gpuClassName"`
}

// PCIDeviceSpecRef references a PCI device by name.
type PCIDeviceSpecRef struct {
	// The name of PCIDevice resource in the same namespace.
	Name string `json:"name"`
}

// PCIDeviceStatusRef represents the status of a PCI device attached to the virtual machine.
type PCIDeviceStatusRef struct {
	// The name of PCIDevice resource.
	Name string `json:"name"`
	// The PCI device is attached to the virtual machine.
	Attached bool `json:"attached"`
	// PCI device is ready to use.
	Ready bool `json:"ready"`
}

// USBDeviceStatusRef represents the status of a USB device attached to the virtual machine.
type USBDeviceStatusRef struct {
	// The name of USBDevice resource.
	Name string `json:"name"`
	// The USB device is attached to the virtual machine.
	Attached bool `json:"attached"`
	// USB device is ready to use.
	Ready bool `json:"ready"`
	// USB address inside the virtual machine.
	Address *USBAddress `json:"address,omitempty"`
	// USB device is attached via hot plug connection.
	Hotplugged bool `json:"hotplugged,omitempty"`
}

// USBAddress represents the USB bus address inside the virtual machine.
type USBAddress struct {
	// USB bus number (always 0 for the main USB controller).
	Bus int `json:"bus"`
	// USB port number on the selected bus.
	Port int `json:"port"`
}
