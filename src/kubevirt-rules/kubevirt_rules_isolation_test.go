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

package kubevirtrules

import (
	"github.com/deckhouse/kube-api-rewriter/pkg/rewriter"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The keys and groups below are used by KubeVirt 1.9 and must not match the ones
// of an upstream KubeVirt installed in the same cluster.
var _ = Describe("Isolation from an upstream KubeVirt", func() {
	BeforeEach(func() {
		KubevirtRewriteRules.Init()
	})

	metadataRewriters := func() map[string]*rewriter.PrefixedNameRewriter {
		return map[string]*rewriter.PrefixedNameRewriter{
			"labels":      KubevirtRewriteRules.LabelsRewriter(),
			"annotations": KubevirtRewriteRules.AnnotationsRewriter(),
			"finalizers":  KubevirtRewriteRules.FinalizersRewriter(),
		}
	}

	DescribeTable("renames a KubeVirt metadata key in labels, annotations and finalizers",
		func(original, renamed string) {
			for kind, r := range metadataRewriters() {
				gotRenamed, _ := r.Rename(original, "")
				Expect(gotRenamed).To(Equal(renamed), "%s: %s should be renamed", kind, original)

				gotRestored, _ := r.Restore(renamed, "")
				Expect(gotRestored).To(Equal(original), "%s: %s should be restored", kind, renamed)
			}
		},
		Entry("virt-launcher pod id", "vmi.kubevirt.io/id", "vmi.kubevirt.internal.virtualization.deckhouse.io/id"),
		Entry("network policy access", "np.kubevirt.io/allow-access-cluster-services", "np.kubevirt.internal.virtualization.deckhouse.io/allow-access-cluster-services"),
		Entry("namespace memory limits ratio", "alpha.kubevirt.io/auto-memory-limits-ratio", "alpha.kubevirt.internal.virtualization.deckhouse.io/auto-memory-limits-ratio"),
		Entry("default storage class for VM state", "storageclass.kubevirt.io/is-default-virt-class", "storageclass.kubevirt.internal.virtualization.deckhouse.io/is-default-virt-class"),
		Entry("persistent reservation", "pr.kubevirt.io/some-pvc-uid", "pr.kubevirt.internal.virtualization.deckhouse.io/some-pvc-uid"),
		Entry("backup finalizer", "backup.kubevirt.io/vmbackup-protection", "backup.kubevirt.internal.virtualization.deckhouse.io/vmbackup-protection"),
		Entry("pool finalizer", "pool.kubevirt.io/finalizer", "pool.kubevirt.internal.virtualization.deckhouse.io/finalizer"),
		Entry("synchronization finalizer", "synchronization.kubevirt.io/migrationFinalizer", "synchronization.kubevirt.internal.virtualization.deckhouse.io/migrationFinalizer"),
		Entry("snapshot finalizer", "snapshot.kubevirt.io/vmsnapshot-protection", "snapshot.kubevirt.internal.virtualization.deckhouse.io/vmsnapshot-protection"),
		Entry("restore annotation", "restore.kubevirt.io/lastRestoreUID", "restore.kubevirt.internal.virtualization.deckhouse.io/lastRestoreUID"),
		Entry("instancetype annotation", "instancetype.kubevirt.io/object-kind", "instancetype.kubevirt.internal.virtualization.deckhouse.io/object-kind"),
		Entry("template architecture", "template.kubevirt.io/architecture", "template.kubevirt.internal.virtualization.deckhouse.io/architecture"),
		Entry("hook sidecars", "hooks.kubevirt.io/hookSidecars", "hooks.kubevirt.internal.virtualization.deckhouse.io/hookSidecars"),
		Entry("smbios sidecar", "smbios.vm.kubevirt.io/baseBoardManufacturer", "smbios.vm.kubevirt.internal.virtualization.deckhouse.io/baseBoardManufacturer"),
		Entry("disk mutation sidecar", "diskimage.vm.kubevirt.io/bootImageName", "diskimage.vm.kubevirt.internal.virtualization.deckhouse.io/bootImageName"),
		Entry("preset exclusion", "virtualmachineinstancepresets.admission.kubevirt.io/exclude", "virtualmachineinstancepresets.admission.kubevirt.internal.virtualization.deckhouse.io/exclude"),
	)

	It("hides a metadata key of an upstream KubeVirt from KubeVirt components", func() {
		for kind, r := range metadataRewriters() {
			restored, _ := r.Restore("vmi.kubevirt.io/id", "")
			Expect(restored).NotTo(Equal("vmi.kubevirt.io/id"), "%s: the upstream key should not be visible as is", kind)
		}
	})

	It("renames the export service label that has no prefix", func() {
		renamed, _ := KubevirtRewriteRules.LabelsRewriter().Rename("kubevirt.io.virt-export-service", "")
		Expect(renamed).To(Equal("virt-export-service.kubevirt.internal.virtualization.deckhouse.io"))
	})

	It("keeps the cdi.kubevirt.io annotations of StorageClasses readable", func() {
		// The module reads the clone strategy that storage vendors put on StorageClasses.
		renamed, _ := KubevirtRewriteRules.AnnotationsRewriter().Rename("cdi.kubevirt.io/clone-strategy", "")
		Expect(renamed).To(Equal("cdi.kubevirt.io/clone-strategy"))
	})

	DescribeTable("renames a KubeVirt API group",
		func(group, renamed string, resources ...string) {
			Expect(KubevirtRewriteRules.HasGroup(group)).To(BeTrue(), "%s should have a rule", group)
			Expect(KubevirtRewriteRules.GroupRule(group).Renamed).To(Equal(renamed))
			for _, resource := range resources {
				_, resourceRule := KubevirtRewriteRules.ResourceRules(group, resource)
				Expect(resourceRule).NotTo(BeNil(), "%s/%s should have a rule", group, resource)
			}
		},
		Entry("backup", "backup.kubevirt.io", "backup.internal.virtualization.deckhouse.io", "virtualmachinebackups", "virtualmachinebackuptrackers"),
		Entry("plugin", "plugin.kubevirt.io", "plugin.internal.virtualization.deckhouse.io", "plugins"),
		Entry("template", "template.kubevirt.io", "template.internal.virtualization.deckhouse.io", "virtualmachinetemplates", "virtualmachinetemplaterequests"),
		// KubeVirt detects CDI by the DataVolume CRD in this group.
		Entry("cdi", "cdi.kubevirt.io", "cdi.internal.virtualization.deckhouse.io", "datavolumes", "datasources"),
		Entry("forklift", "forklift.cdi.kubevirt.io", "forklift.cdi.internal.virtualization.deckhouse.io", "openstackvolumepopulators", "ovirtvolumepopulators"),
	)
})
