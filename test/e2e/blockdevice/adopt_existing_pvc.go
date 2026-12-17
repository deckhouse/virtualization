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

package blockdevice

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	vdbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vd"
	vmbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vm"
	vmopbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vmop"
	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/test/e2e/internal/framework"
	"github.com/deckhouse/virtualization/test/e2e/internal/label"
	"github.com/deckhouse/virtualization/test/e2e/internal/object"
	vdobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vd"
	vmobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vm"
	"github.com/deckhouse/virtualization/test/e2e/internal/precheck"
	"github.com/deckhouse/virtualization/test/e2e/internal/util"
)

var _ = Describe("VirtualDiskExistingPVCAdoption", Label(
	label.SIGStorage,
	precheck.PrecheckDefaultStorageClass,
), func() {
	var (
		f     *framework.Framework
		scPtr *string
	)

	BeforeEach(func(ctx context.Context) {
		f = framework.NewFramework("")
		f.Before()
		DeferCleanup(f.After)
		setupProject(ctx, f, "vd-adopt-pvc")

		scPtr = defaultStorageClass()
	})

	DescribeTable("boots a VirtualMachine from an adopted existing PersistentVolumeClaim", func(ctx context.Context, migrate bool) {
		sourceVD := object.NewVDFromCVI("vd-source", f.Namespace().Name, object.PrecreatedCVICustomBIOS,
			vdbuilder.WithStorageClass(scPtr),
		)
		sourceObs := startVirtualDisk(ctx, f, sourceVD)

		sourceVM := newCustomVirtualMachine("vm-source-", f.Namespace().Name, sourceVD)

		By("Waiting for the source VirtualDisk to settle before creating the source VirtualMachine", func() {
			err := sourceObs.WaitFor(expectedDiskPhaseBeforeVM(ctx, f, sourceVD), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())
		})

		By("Creating a source VirtualMachine from the custom image", func() {
			err := f.CreateWithDeferredDeletion(ctx, sourceVM)
			Expect(err).NotTo(HaveOccurred())
		})

		sourceVMObs := vmobs.StartObserver(ctx, f, sourceVM)
		sourceVMObs.Never(vmobs.BeFailed())
		sourceVMObs.Never(vmobs.HaveNoBootableDevice())

		By("Waiting for the source VirtualDisk and VirtualMachine to become ready", func() {
			err := sourceObs.WaitFor(vdobs.BeReady(), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())

			err = sourceVMObs.WaitFor(vmobs.BeRunning(), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())

			err = sourceVMObs.WaitFor(vmobs.BeAgentReady(), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())
		})

		pvcName := sourcePersistentVolumeClaimName(ctx, f, sourceVD)
		pvc := persistentVolumeClaim(ctx, f, sourceVD.Namespace, pvcName)
		pvcKey := crclient.ObjectKeyFromObject(pvc)

		DeferCleanup(func(ctx context.Context) { removeVDProtectionFinalizer(ctx, pvcKey) })

		// Adoption test requires a standalone PVC. Remove owner reference from PVC to
		// keep it while removing the VirtualDisk.
		sourceObs.Stop()

		By("Deleting the source VirtualMachine", func() {
			err := f.Delete(ctx, sourceVM)
			Expect(err).NotTo(HaveOccurred())
		})

		By("Releasing the backing PersistentVolumeClaim before deleting the source VirtualDisk", func() {
			err := removePersistentVolumeClaimOwner(ctx, f, pvcKey, sourceVD.UID)
			Expect(err).NotTo(HaveOccurred())
		})

		By("Deleting the source VirtualDisk while keeping its PersistentVolumeClaim", func() {
			err := f.Delete(ctx, sourceVD)
			Expect(err).NotTo(HaveOccurred())

			pvc = persistentVolumeClaim(ctx, f, pvcKey.Namespace, pvcKey.Name)
			Expect(pvc.DeletionTimestamp.IsZero()).To(BeTrue(), "PersistentVolumeClaim must remain after source VirtualDisk deletion")
		})

		adoptedVD := object.NewBlankVD("vd-adopted", f.Namespace().Name, scPtr, ptr.To(pvc.Spec.Resources.Requests[corev1.ResourceStorage]),
			vdbuilder.WithAnnotation(annotations.AnnAdoptPVC, pvc.Name),
		)

		By("Rejecting PVC adoption requested through the regular client", func() {
			err := f.Clients.GenericClient().Create(ctx, adoptedVD.DeepCopy())
			Expect(err).To(MatchError(ContainSubstring("The virtualization.deckhouse.io/adopt-pvc annotation can be set only by the virtualization controller.")),
				"creating VirtualDisk %s/%s through the regular client must be denied by the adoption policy", adoptedVD.Namespace, adoptedVD.Name)
		})

		adoptedObs := vdobs.StartObserver(ctx, f, adoptedVD)
		adoptedObs.Never(vdobs.BeFailed())
		adoptedObs.Always(vdobs.BeStorageClassReady())
		adoptedObs.Always(vdobs.BeDataSourceReady())
		adoptedObs.Always(vdobs.HaveValidPhaseTransitions())
		// Adoption binds an already populated PVC and can reach Ready in one reconcile,
		// so it has no provisioning progress sequence to cover.
		adoptedObs.Always(vdobs.HaveValidProgress(vdobs.ProgressExpectations{}))

		By("Creating a VirtualDisk that adopts the existing PersistentVolumeClaim", func() {
			err := createVirtualDiskAsController(ctx, f, adoptedVD)
			Expect(err).NotTo(HaveOccurred())
		})

		By("Waiting for the adopted VirtualDisk to become ready", func() {
			err := adoptedObs.WaitFor(vdobs.BeReady(), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())

			err = f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(adoptedVD), adoptedVD)
			Expect(err).NotTo(HaveOccurred())
			Expect(adoptedVD.Status.Target.PersistentVolumeClaim).To(Equal(pvc.Name))
		})

		recoveredVM := newCustomVirtualMachine("vm-recovered-", f.Namespace().Name, adoptedVD)
		Expect(recoveredVM.Spec.Provisioning).To(BeNil(), "recovered VirtualMachine must not use cloud-init")

		By("Creating a recovered VirtualMachine without cloud-init", func() {
			err := f.CreateWithDeferredDeletion(ctx, recoveredVM)
			Expect(err).NotTo(HaveOccurred())
		})

		recoveredVMObs := vmobs.StartObserver(ctx, f, recoveredVM)
		recoveredVMObs.Never(vmobs.BeFailed())
		recoveredVMObs.Never(vmobs.HaveNoBootableDevice())

		By("Waiting for the recovered VirtualMachine guest agent information", func() {
			err := recoveredVMObs.WaitFor(vmobs.BeRunning(), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())

			err = recoveredVMObs.WaitFor(vmobs.BeAgentReady(), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())

			Eventually(ctx, func(g Gomega) {
				err = f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(recoveredVM), recoveredVM)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(recoveredVM.Status.GuestOSInfo.Name).NotTo(BeEmpty(), "guest agent must report guest OS information")
			}).WithTimeout(framework.LongTimeout).WithPolling(time.Second).Should(Succeed())
		})

		if migrate {
			By("Migrating the recovered VirtualMachine without restarting the guest", func() {
				err := f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(recoveredVM), recoveredVM)
				Expect(err).NotTo(HaveOccurred())

				sourceNode := recoveredVM.Status.Node
				Expect(sourceNode).NotTo(BeEmpty())

				bootID, err := f.SSHCommand(recoveredVM.Name, recoveredVM.Namespace, "cat /proc/sys/kernel/random/boot_id", framework.WithSSHUser("root"))
				Expect(err).NotTo(HaveOccurred(), "read guest boot ID before migration")

				vmop := vmopbuilder.New(
					vmopbuilder.WithGenerateName("migrate-adopted-"),
					vmopbuilder.WithNamespace(recoveredVM.Namespace),
					vmopbuilder.WithType(v1alpha2.VMOPTypeEvict),
					vmopbuilder.WithVirtualMachine(recoveredVM.Name),
				)
				Expect(f.CreateWithDeferredDeletion(ctx, vmop)).To(Succeed())
				Expect(recoveredVMObs.WaitFor(vmobs.HaveMigrationSucceeded(), framework.MaxTimeout)).To(Succeed())
				Expect(recoveredVMObs.WaitFor(vmobs.BeRunning(), framework.LongTimeout)).To(Succeed())

				Expect(f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(recoveredVM), recoveredVM)).To(Succeed())
				Expect(recoveredVM.Status.Node).NotTo(Equal(sourceNode), "VirtualMachine must move to another node")
				Eventually(ctx, func(g Gomega) {
					currentBootID, err := f.SSHCommand(recoveredVM.Name, recoveredVM.Namespace, "cat /proc/sys/kernel/random/boot_id", framework.WithSSHUser("root"))
					g.Expect(err).NotTo(HaveOccurred())
					g.Expect(currentBootID).To(Equal(bootID), "guest must not reboot during migration")
				}).WithTimeout(framework.LongTimeout).WithPolling(time.Second).Should(Succeed())
				Expect(f.Clients.GenericClient().Get(ctx, pvcKey, pvc)).To(Succeed())
				Expect(pvc.DeletionTimestamp.IsZero()).To(BeTrue(), "adopted PVC must survive migration")
			})
		}

		recoveredVMObs.Stop()
		By("Deleting the recovered VirtualMachine", func() {
			err := f.Delete(ctx, recoveredVM)
			Expect(err).NotTo(HaveOccurred(), "recovered VirtualMachine %s must be deleted", recoveredVM.Name)
		})

		adoptedObs.Stop()
		By("Deleting the adopted VirtualDisk and waiting for its PersistentVolumeClaim to be deleted", func() {
			pvc = persistentVolumeClaim(ctx, f, pvcKey.Namespace, pvcKey.Name)
			Expect(pvc.DeletionTimestamp.IsZero()).To(BeTrue(), "PersistentVolumeClaim %s must still exist before deleting the adopted VirtualDisk", pvcKey)

			err := f.Delete(ctx, adoptedVD)
			Expect(err).NotTo(HaveOccurred(), "adopted VirtualDisk %s must be deleted", adoptedVD.Name)

			util.UntilObjectsDeleted(ctx, framework.LongTimeout, pvc)
		})
	},
		Entry("deletes the adopted PVC with the disk", false),
		Entry("migrates with the adopted PVC", true),
	)
})

func newCustomVirtualMachine(prefix, namespace string, disk *v1alpha2.VirtualDisk, opts ...vmbuilder.Option) *v1alpha2.VirtualMachine {
	GinkgoHelper()

	baseOpts := []vmbuilder.Option{
		vmbuilder.WithBootloader(v1alpha2.BIOS),
		vmbuilder.WithDisks(disk),
	}
	baseOpts = append(baseOpts, opts...)

	return object.NewMinimalVM(prefix, namespace, baseOpts...)
}

func sourcePersistentVolumeClaimName(ctx context.Context, f *framework.Framework, vd *v1alpha2.VirtualDisk) string {
	GinkgoHelper()

	err := f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vd), vd)
	Expect(err).NotTo(HaveOccurred())
	Expect(vd.Status.Target.PersistentVolumeClaim).NotTo(BeEmpty(), "VirtualDisk must report its target PersistentVolumeClaim")

	return vd.Status.Target.PersistentVolumeClaim
}

func persistentVolumeClaim(ctx context.Context, f *framework.Framework, namespace, name string) *corev1.PersistentVolumeClaim {
	GinkgoHelper()

	pvc := &corev1.PersistentVolumeClaim{}
	err := f.Clients.GenericClient().Get(ctx, crclient.ObjectKey{Namespace: namespace, Name: name}, pvc)
	Expect(err).NotTo(HaveOccurred())

	return pvc
}

func removePersistentVolumeClaimOwner(ctx context.Context, f *framework.Framework, key crclient.ObjectKey, uid types.UID) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		pvc := &corev1.PersistentVolumeClaim{}
		if err := f.Clients.GenericClient().Get(ctx, key, pvc); err != nil {
			return err
		}

		before := pvc.DeepCopy()

		owners := pvc.OwnerReferences[:0]
		for _, ref := range pvc.OwnerReferences {
			if ref.UID != uid {
				owners = append(owners, ref)
			}
		}

		pvc.OwnerReferences = owners

		return f.Clients.GenericClient().Patch(ctx, pvc, crclient.MergeFrom(before))
	})
}

func createVirtualDiskAsController(ctx context.Context, f *framework.Framework, vd *v1alpha2.VirtualDisk) error {
	labels := vd.GetLabels()
	if labels == nil {
		labels = make(map[string]string)
	}

	labels[framework.E2ELabel] = "vd-adopt-pvc"
	vd.SetLabels(labels)

	if err := f.Clients.ControllerSAClient().Create(ctx, vd); err != nil {
		return fmt.Errorf("create VirtualDisk as virtualization-controller: %w", err)
	}

	f.DeferDelete(vd)

	return nil
}

func removeVDProtectionFinalizer(ctx context.Context, key crclient.ObjectKey) {
	GinkgoHelper()

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		pvc := &corev1.PersistentVolumeClaim{}
		if err := framework.GetClients().ControllerSAClient().Get(ctx, key, pvc); err != nil {
			return crclient.IgnoreNotFound(err)
		}

		before := pvc.DeepCopy()
		controllerutil.RemoveFinalizer(pvc, v1alpha2.FinalizerVDProtection)

		return framework.GetClients().ControllerSAClient().Patch(ctx, pvc, crclient.MergeFrom(before))
	})
	Expect(err).NotTo(HaveOccurred())
}
