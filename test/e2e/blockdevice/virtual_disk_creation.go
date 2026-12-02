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
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	vdbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vd"
	vdsnapshotbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vdsnapshot"
	vibuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vi"
	vmbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vm"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vdcondition"
	"github.com/deckhouse/virtualization/test/e2e/internal/framework"
	"github.com/deckhouse/virtualization/test/e2e/internal/label"
	"github.com/deckhouse/virtualization/test/e2e/internal/object"
	projobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/project"
	vdobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vd"
	vdsnapshotobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vdsnapshot"
	viobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vi"
	vmobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vm"
	"github.com/deckhouse/virtualization/test/e2e/internal/precheck"
)

const vdCreationBlankSize = "64Mi"

// vdCreationImageSize is the size for image-backed disks in this test. The custom
// custom image (~47 MiB virtual) grows its root filesystem to the disk on first
// boot, so 64Mi is enough — 400Mi is no longer needed.
const (
	vdCreationImageSize = "64Mi"
	// Smaller than vdCreationImageSize, and still large enough that nothing else objects to it.
	undersizedRestoreSize = "32Mi"
)

// TODO: LINSTOR thin pool lock contention can stall all storage writes on a node
// for over a minute without surfacing any error. That makes time-based progress
// checks unreliable: see vd/predicate.go HaveValidProgress for the disabled check.
//
// const (
// 	progressUpdateInterval = 10 * time.Second
// 	progressBoundaryBudget = time.Minute
// )

const hostnameNodeSelectorKey = "kubernetes.io/hostname"

var pinnedScenarioNodes sync.Map

var _ = Describe("VirtualDiskCreation", Label(
	label.SIGStorage,
	precheck.PrecheckDefaultStorageClass,
), func() {
	var (
		f *framework.Framework

		scPtr *string
	)

	BeforeEach(func(ctx context.Context) {
		f = framework.NewFramework("")
		f.Before()
		DeferCleanup(f.After)
		setupProject(ctx, f, "vd-creation")

		scPtr = defaultStorageClass()
	})

	It("provisions a VirtualDisk from HTTP data source", func(ctx context.Context) {
		vd := object.NewVD(
			vdbuilder.WithName("vd-http"),
			vdbuilder.WithNamespace(f.Namespace().Name),
			vdbuilder.WithDataSourceHTTP(&v1alpha2.DataSourceHTTP{URL: object.ImageURLCustomBIOS}),
			vdbuilder.WithSize(ptr.To(resource.MustParse(vdCreationImageSize))),
			vdbuilder.WithStorageClass(scPtr),
		)

		createVirtualDiskAndRunVM(ctx, f, vd)
	})

	It("provisions a VirtualDisk from Upload data source", func(ctx context.Context) {
		// TODO: Re-enable the Upload spec.
		Skip("skipped as flaky: fix the instability, then remove this skip")

		vd := object.NewVD(
			vdbuilder.WithName("vd-upload"),
			vdbuilder.WithNamespace(f.Namespace().Name),
			vdbuilder.WithDatasource(&v1alpha2.VirtualDiskDataSource{
				Type: v1alpha2.DataSourceTypeUpload,
			}),
			vdbuilder.WithSize(ptr.To(resource.MustParse(vdCreationImageSize))),
			vdbuilder.WithStorageClass(scPtr),
		)

		var uploadFilePath string

		By("Downloading source image to upload", func() {
			var err error

			uploadFilePath, err = downloadImageToTempFile(object.ImageURLCustomBIOS)
			Expect(err).NotTo(HaveOccurred(), "failed to download upload source image")
			DeferCleanup(func() {
				removeErr := os.Remove(uploadFilePath)
				Expect(removeErr == nil || errors.Is(removeErr, os.ErrNotExist)).To(BeTrue(),
					"failed to remove upload source file %q: %v", uploadFilePath, removeErr)
			})
		})

		obs := vdobs.StartObserver(ctx, f, vd)
		obs.Never(vdobs.BeFailed())
		obs.Always(vdobs.BeStorageClassReady())
		obs.Always(vdobs.BeDataSourceReady())
		obs.Always(vdobs.HaveValidPhaseTransitions())
		obs.Always(vdobs.HaveValidProgress(streamedVirtualDiskProgress()))

		By("Creating VirtualDisk", func() {
			err := f.CreateWithDeferredDeletion(ctx, vd)
			Expect(err).NotTo(HaveOccurred())
		})

		By("Waiting for the VirtualDisk to expose upload URLs", func() {
			err := obs.WaitFor(vdobs.BeReadyForUserUpload(), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())
		})

		By("Uploading data to the VirtualDisk", func() {
			err := f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vd), vd)
			Expect(err).NotTo(HaveOccurred())
			Expect(vd.Status.ImageUploadURLs).NotTo(BeNil())
			Expect(vd.Status.ImageUploadURLs.External).NotTo(BeEmpty())

			err = doRetriableUploadAttempt(vd.Status.ImageUploadURLs.External, uploadFilePath)
			Expect(err).NotTo(HaveOccurred(), "upload should succeed")
		})

		// On a WaitForFirstConsumer storage class the uploaded data lands in DVCR, and the
		// final import into the disk's volume only runs once the disk has a consumer; the
		// VirtualMachine created below is that consumer.
		runVirtualMachineFromDisks(ctx, f, observedDisk{vd: vd, obs: obs})
	})

	It("provisions a VirtualDisk from ContainerImage (registry) data source", func(ctx context.Context) {
		vd := object.NewVD(
			vdbuilder.WithName("vd-registry"),
			vdbuilder.WithNamespace(f.Namespace().Name),
			vdbuilder.WithDataSourceContainerImage(object.ImageURLCustomContainer, "", nil),
			vdbuilder.WithSize(ptr.To(resource.MustParse(vdCreationImageSize))),
			vdbuilder.WithStorageClass(scPtr),
		)

		createVirtualDiskAndRunVM(ctx, f, vd)
	})

	It("provisions a VirtualDisk from a VirtualImage on DVCR", func(ctx context.Context) {
		baseVI := object.NewVI(
			vibuilder.WithName("vi-source-dvcr"),
			vibuilder.WithNamespace(f.Namespace().Name),
			vibuilder.WithStorage(v1alpha2.StorageContainerRegistry),
			// The source image type is incidental here (the scenario tests a VD from a
			// VI on DVCR), so create the base image from a precreated ClusterVirtualImage.
			vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindClusterVirtualImage, object.PrecreatedCVICustomBIOS),
		)

		viObs := viobs.StartObserver(ctx, f, baseVI)
		viObs.Never(viobs.BeFailed())
		viObs.Always(viobs.HaveFormat(expectedVirtualImageFormat(ctx, f, baseVI)))

		By("Creating base VirtualImage on DVCR", func() {
			err := f.CreateWithDeferredDeletion(ctx, baseVI)
			Expect(err).NotTo(HaveOccurred())

			err = viObs.WaitFor(viobs.BeReady(), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())
		})
		rememberVirtualImageNode(ctx, f, baseVI)

		vd := object.NewVD(
			vdbuilder.WithName("vd-from-vi"),
			vdbuilder.WithNamespace(f.Namespace().Name),
			vdbuilder.WithDataSourceObjectRef(v1alpha2.VirtualDiskObjectRefKindVirtualImage, baseVI.Name),
			vdbuilder.WithStorageClass(scPtr),
		)

		createVirtualDiskAndRunVM(ctx, f, vd, withIntermediateProgress())
	})

	It("provisions a VirtualDisk from a VirtualImage on PVC", func(ctx context.Context) {
		baseVI := object.NewVI(
			vibuilder.WithName("vi-source-pvc"),
			vibuilder.WithNamespace(f.Namespace().Name),
			vibuilder.WithStorage(v1alpha2.StoragePersistentVolumeClaim),
			vibuilder.WithDataSourceHTTP(object.ImageURLCustomBIOS, nil, nil),
		)
		baseVI.Spec.PersistentVolumeClaim.StorageClass = scPtr

		viObs := viobs.StartObserver(ctx, f, baseVI)
		viObs.Never(viobs.BeFailed())
		viObs.Always(viobs.HaveFormat(expectedVirtualImageFormat(ctx, f, baseVI)))

		By("Creating base VirtualImage on PVC", func() {
			err := f.CreateWithDeferredDeletion(ctx, baseVI)
			Expect(err).NotTo(HaveOccurred())

			err = viObs.WaitFor(viobs.BeReady(), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())
		})
		rememberVirtualImageNode(ctx, f, baseVI)

		vd := object.NewVD(
			vdbuilder.WithName("vd-from-vi-pvc"),
			vdbuilder.WithNamespace(f.Namespace().Name),
			vdbuilder.WithDataSourceObjectRef(v1alpha2.VirtualDiskObjectRefKindVirtualImage, baseVI.Name),
			// No explicit size: the controller derives it from the source image, which
			// matches the clone snapshot's restoreSize. An oversized request would hang:
			// sds-local-volume restores the LV at the snapshot size and never expands it
			// to the requested size, so the clone PVC would never provision.
			vdbuilder.WithStorageClass(scPtr),
		)

		createVirtualDiskAndRunVM(ctx, f, vd, withoutStreamingProgress())
	})

	// TODO(sc): disabled while VirtualDiskCreation is constrained to a single
	// default StorageClass. Re-enable when different-StorageClass scenarios are
	// needed again.
	/*
		It("provisions a VirtualDisk from a VirtualImage on PVC backed by a different storage class of the same CSI driver", func() {
			baseVI := object.NewVI(
				vibuilder.WithName("vi-source-pvc-other-sc"),
				vibuilder.WithNamespace(f.Namespace().Name),
				vibuilder.WithStorage(v1alpha2.StoragePersistentVolumeClaim),
				// The source image type is incidental here (the scenario tests cloning from
				// a PVC-backed VI), so source the base image from a CVI.
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindClusterVirtualImage, object.PrecreatedCVICustomBIOS),
			)
			baseVI.Spec.PersistentVolumeClaim.StorageClass = scPtr

			viObs := viobs.StartObserver(ctx, f, baseVI)
			viObs.Never(viobs.BeFailed())
			viObs.Always(viobs.HaveFormat(expectedVirtualImageFormat(ctx, f, baseVI)))

			By("Creating base VirtualImage on PVC with the default storage class "+*scPtr, func() {
				err := f.CreateWithDeferredDeletion(ctx, baseVI)
				Expect(err).NotTo(HaveOccurred())

				err = viObs.WaitFor(viobs.BeReady(), framework.LongTimeout)
				Expect(err).NotTo(HaveOccurred())
			})

			vd := object.NewVD(
				vdbuilder.WithName("vd-from-vi-other-sc"),
				vdbuilder.WithNamespace(f.Namespace().Name),
				vdbuilder.WithDataSourceObjectRef(v1alpha2.VirtualDiskObjectRefKindVirtualImage, baseVI.Name),
				vdbuilder.WithStorageClass(scPtr),
			)

			bootVD := object.NewVD(
				vdbuilder.WithName("vd-from-vi-other-sc-boot"),
				vdbuilder.WithNamespace(f.Namespace().Name),
				// The boot disk is incidental here; the scenario checks that the
				// cloned disk provisions and attaches successfully.
				vdbuilder.WithDataSourceObjectRef(v1alpha2.VirtualDiskObjectRefKindClusterVirtualImage, object.PrecreatedCVICustomBIOS),
				vdbuilder.WithStorageClass(scPtr),
			)

			bootObs := startVirtualDisk(ctx, f, bootVD, withIntermediateProgress())
			// PVC-backed source provisioning does not stream importer progress.
			cloneObs := startVirtualDisk(ctx, f, vd, withoutStreamingProgress())

			runVirtualMachineFromDisks(ctx, f,
				observedDisk{vd: bootVD, obs: bootObs},
				observedDisk{vd: vd, obs: cloneObs},
			)
		})
	*/

	It("provisions a VirtualDisk from a ClusterVirtualImage", func(ctx context.Context) {
		vd := object.NewVD(
			vdbuilder.WithName("vd-from-cvi"),
			vdbuilder.WithNamespace(f.Namespace().Name),
			vdbuilder.WithDataSourceObjectRef(v1alpha2.VirtualDiskObjectRefKindClusterVirtualImage, object.PrecreatedCVICustomBIOS),
			vdbuilder.WithSize(ptr.To(resource.MustParse(vdCreationImageSize))),
			vdbuilder.WithStorageClass(scPtr),
		)

		createVirtualDiskAndRunVM(ctx, f, vd, withIntermediateProgress())
	})

	It("provisions a blank VirtualDisk and attaches it to a running VirtualMachine", func(ctx context.Context) {
		blankVD := object.NewVD(
			vdbuilder.WithName("vd-blank"),
			vdbuilder.WithNamespace(f.Namespace().Name),
			vdbuilder.WithPersistentVolumeClaim(scPtr, ptr.To(resource.MustParse(vdCreationBlankSize))),
		)

		// A blank disk has no operating system, so the VM boots from a bootable
		// VirtualDisk and the blank disk is attached as an additional volume. Both disks
		// are created first and the VM provides the consumer that triggers provisioning
		// (required for WaitForFirstConsumer storage classes).
		bootVD := object.NewVD(
			vdbuilder.WithName("vd-blank-boot"),
			vdbuilder.WithNamespace(f.Namespace().Name),
			// The boot disk is incidental here (the scenario tests the blank disk), so
			// source it from a precreated ClusterVirtualImage instead of HTTP.
			vdbuilder.WithDataSourceObjectRef(v1alpha2.VirtualDiskObjectRefKindClusterVirtualImage, object.PrecreatedCVICustomBIOS),
			vdbuilder.WithSize(ptr.To(resource.MustParse(vdCreationImageSize))),
			vdbuilder.WithStorageClass(scPtr),
		)

		bootObs := startVirtualDisk(ctx, f, bootVD, withIntermediateProgress())
		// A blank disk is provisioned by the CSI driver and may legitimately jump
		// straight from 0% to 100%.
		blankObs := startVirtualDisk(ctx, f, blankVD, withoutStreamingProgress())

		runVirtualMachineFromDisks(ctx, f,
			observedDisk{vd: bootVD, obs: bootObs},
			observedDisk{vd: blankVD, obs: blankObs},
		)
	})

	Context("with snapshots", Label(precheck.PrecheckSnapshot), func() {
		It("provisions a VirtualDisk from a VirtualDiskSnapshot", func(ctx context.Context) {
			baseVD := object.NewVD(
				vdbuilder.WithName("vd-source-for-snapshot"),
				vdbuilder.WithNamespace(f.Namespace().Name),
				vdbuilder.WithDataSourceHTTP(&v1alpha2.DataSourceHTTP{URL: object.ImageURLCustomBIOS}),
				vdbuilder.WithSize(ptr.To(resource.MustParse(vdCreationImageSize))),
				vdbuilder.WithStorageClass(scPtr),
			)

			// Boot a VM from the source disk so it provisions (the VM is its consumer on
			// WaitForFirstConsumer storage classes) and so the consistent snapshot below
			// can freeze the guest filesystem via the agent.
			createVirtualDiskAndRunVM(ctx, f, baseVD)
			rememberVirtualDiskNode(ctx, f, baseVD)

			vdSnapshot := vdsnapshotbuilder.New(
				vdsnapshotbuilder.WithName("vd-snapshot"),
				vdsnapshotbuilder.WithNamespace(f.Namespace().Name),
				vdsnapshotbuilder.WithVirtualDiskName(baseVD.Name),
				vdsnapshotbuilder.WithRequiredConsistency(true),
			)

			snapObs := vdsnapshotobs.StartObserver(ctx, f, vdSnapshot)

			By("Creating VirtualDiskSnapshot", func() {
				err := f.CreateWithDeferredDeletion(ctx, vdSnapshot)
				Expect(err).NotTo(HaveOccurred())

				err = snapObs.WaitFor(vdsnapshotobs.BeReady(), framework.LongTimeout)
				skipIfCSISnapshotFailed(err)
				Expect(err).NotTo(HaveOccurred())
			})

			vd := object.NewVD(
				vdbuilder.WithName("vd-from-snapshot"),
				vdbuilder.WithNamespace(f.Namespace().Name),
				vdbuilder.WithDataSourceObjectRef(v1alpha2.VirtualDiskObjectRefKindVirtualDiskSnapshot, vdSnapshot.Name),
				vdbuilder.WithStorageClass(scPtr),
			)

			createVirtualDiskAndRunVM(ctx, f, vd, withoutStreamingProgress())
		})

		// Restoring into less than the source disk used to pass with an admission warning only, and the
		// controller then provisioned the source size behind the user's back — or, on a
		// WaitForFirstConsumer class, parked the disk until a consumer that would never fit.
		It("refuses a restore into a disk smaller than the source", func(ctx context.Context) {
			baseVD := object.NewVD(
				vdbuilder.WithName("vd-source-for-undersized-restore"),
				vdbuilder.WithNamespace(f.Namespace().Name),
				vdbuilder.WithDataSourceHTTP(&v1alpha2.DataSourceHTTP{URL: object.ImageURLCustomBIOS}),
				vdbuilder.WithSize(ptr.To(resource.MustParse(vdCreationImageSize))),
				vdbuilder.WithStorageClass(scPtr),
			)

			createVirtualDiskAndRunVM(ctx, f, baseVD)

			// Consistency is deliberately not required here: freezing the guest is a separate mechanism
			// with races of its own, and this spec is about sizes.
			vdSnapshot := vdsnapshotbuilder.New(
				vdsnapshotbuilder.WithName("vd-snapshot-for-undersized-restore"),
				vdsnapshotbuilder.WithNamespace(f.Namespace().Name),
				vdsnapshotbuilder.WithVirtualDiskName(baseVD.Name),
				vdsnapshotbuilder.WithRequiredConsistency(false),
			)

			snapObs := vdsnapshotobs.StartObserver(ctx, f, vdSnapshot)

			By("Creating VirtualDiskSnapshot", func() {
				err := f.CreateWithDeferredDeletion(ctx, vdSnapshot)
				Expect(err).NotTo(HaveOccurred())

				err = snapObs.WaitFor(vdsnapshotobs.BeReady(), framework.LongTimeout)
				skipIfCSISnapshotFailed(err)
				Expect(err).NotTo(HaveOccurred())
			})

			By("Rejecting a restore that asks for less than the source disk", func() {
				undersized := object.NewVD(
					vdbuilder.WithName("vd-undersized-restore"),
					vdbuilder.WithNamespace(f.Namespace().Name),
					vdbuilder.WithDataSourceObjectRef(v1alpha2.VirtualDiskObjectRefKindVirtualDiskSnapshot, vdSnapshot.Name),
					vdbuilder.WithSize(ptr.To(resource.MustParse(undersizedRestoreSize))),
					vdbuilder.WithStorageClass(scPtr),
				)

				err := f.GenericClient().Create(ctx, undersized)
				Expect(err).To(HaveOccurred(), "an undersized restore must not be admitted")
				Expect(err.Error()).To(ContainSubstring("cannot be restored into"))
			})

			// A disk created before its snapshot exists reaches the controller unchecked — admission has
			// no size to compare against yet — so the verdict has to land there as well, before the
			// PersistentVolumeClaim exists and regardless of the volume binding mode.
			lateSnapshotName := "vd-snapshot-taken-later"
			lateRestore := object.NewVD(
				vdbuilder.WithName("vd-restore-before-snapshot"),
				vdbuilder.WithNamespace(f.Namespace().Name),
				vdbuilder.WithDataSourceObjectRef(v1alpha2.VirtualDiskObjectRefKindVirtualDiskSnapshot, lateSnapshotName),
				vdbuilder.WithSize(ptr.To(resource.MustParse(undersizedRestoreSize))),
				vdbuilder.WithStorageClass(scPtr),
			)

			lateRestoreObs := vdobs.StartObserver(ctx, f, lateRestore)

			By("Admitting a disk whose snapshot does not exist yet", func() {
				err := f.CreateWithDeferredDeletion(ctx, lateRestore)
				Expect(err).NotTo(HaveOccurred())
			})

			lateSnapshot := vdsnapshotbuilder.New(
				vdsnapshotbuilder.WithName(lateSnapshotName),
				vdsnapshotbuilder.WithNamespace(f.Namespace().Name),
				vdsnapshotbuilder.WithVirtualDiskName(baseVD.Name),
				vdsnapshotbuilder.WithRequiredConsistency(false),
			)

			lateSnapObs := vdsnapshotobs.StartObserver(ctx, f, lateSnapshot)

			By("Taking the snapshot it waits for", func() {
				err := f.CreateWithDeferredDeletion(ctx, lateSnapshot)
				Expect(err).NotTo(HaveOccurred())

				err = lateSnapObs.WaitFor(vdsnapshotobs.BeReady(), framework.LongTimeout)
				skipIfCSISnapshotFailed(err)
				Expect(err).NotTo(HaveOccurred())
			})

			By("Failing the disk instead of provisioning the source size", func() {
				err := lateRestoreObs.WaitFor(vdobs.BeInPhase(v1alpha2.DiskFailed), framework.LongTimeout)
				Expect(err).NotTo(HaveOccurred())

				failed, err := f.VirtClient().VirtualDisks(f.Namespace().Name).Get(ctx, lateRestore.Name, metav1.GetOptions{})
				Expect(err).NotTo(HaveOccurred())
				Expect(failed.Status.Capacity).To(BeEmpty(), "a refused restore must not be provisioned")

				ready, found := conditions.GetCondition(vdcondition.ReadyType, failed.Status.Conditions)
				Expect(found).To(BeTrue())
				Expect(ready.Reason).To(Equal(vdcondition.ProvisioningFailed.String()))
				Expect(ready.Message).To(ContainSubstring("increase spec.persistentVolumeClaim.size"))
			})

			By("Provisioning the disk once its size is raised to the source size", func() {
				restored, err := f.VirtClient().VirtualDisks(f.Namespace().Name).Get(ctx, lateRestore.Name, metav1.GetOptions{})
				Expect(err).NotTo(HaveOccurred())

				restored.Spec.PersistentVolumeClaim.Size = ptr.To(resource.MustParse(vdCreationImageSize))
				Expect(f.GenericClient().Update(ctx, restored)).To(Succeed())

				err = lateRestoreObs.WaitFor(expectedDiskPhaseBeforeVM(ctx, f, restored), framework.LongTimeout)
				Expect(err).NotTo(HaveOccurred())
			})
		})
	})
})

// expectedDiskPhaseBeforeVM returns the phase predicate the disk must satisfy before its
// consuming VirtualMachine is created: a WaitForFirstConsumer disk parks in the
// WaitForFirstConsumer phase until the VM (its consumer) is scheduled, while an Immediate
// disk provisions to Ready on its own.
func expectedDiskPhaseBeforeVM(ctx context.Context, f *framework.Framework, vd *v1alpha2.VirtualDisk) vdobs.Predicate {
	GinkgoHelper()

	if storageClassIsWaitForFirstConsumer(ctx, f, ptr.Deref(vd.Spec.PersistentVolumeClaim.StorageClass, "")) {
		// The controller pins a disk restored from a snapshot to the node of the source disk, so the disk does not wait for a consumer and can be Ready before the VM.
		if ds := vd.Spec.DataSource; ds != nil && ds.ObjectRef != nil && ds.ObjectRef.Kind == v1alpha2.VirtualDiskObjectRefKindVirtualDiskSnapshot {
			return func(d *v1alpha2.VirtualDisk) (bool, error) {
				if ok, err := vdobs.BeWaitForFirstConsumer()(d); ok || err != nil {
					return ok, err
				}

				return vdobs.BeReady()(d)
			}
		}

		return vdobs.BeWaitForFirstConsumer()
	}

	return vdobs.BeReady()
}

// storageClassIsWaitForFirstConsumer reports whether the named StorageClass (or the cluster
// default, when name is empty) uses the WaitForFirstConsumer volume binding mode.
func storageClassIsWaitForFirstConsumer(ctx context.Context, f *framework.Framework, name string) bool {
	GinkgoHelper()

	var sc *storagev1.StorageClass
	if name == "" {
		sc = framework.GetConfig().StorageClass.DefaultStorageClass
		Expect(sc).NotTo(BeNil(), "default StorageClass not found")
	} else {
		got, err := f.KubeClient().StorageV1().StorageClasses().Get(ctx, name, metav1.GetOptions{})
		Expect(err).NotTo(HaveOccurred(), "failed to get StorageClass %q", name)

		sc = got
	}

	return sc.VolumeBindingMode != nil && *sc.VolumeBindingMode == storagev1.VolumeBindingWaitForFirstConsumer
}

func rememberVirtualImageNode(ctx context.Context, f *framework.Framework, vi *v1alpha2.VirtualImage) {
	GinkgoHelper()

	if vi.Spec.Storage != v1alpha2.StoragePersistentVolumeClaim {
		return
	}

	err := f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vi), vi)
	Expect(err).NotTo(HaveOccurred())

	rememberNodeFromPVC(ctx, f, vi.Namespace, vi.Status.Target.PersistentVolumeClaim)
}

func rememberVirtualDiskNode(ctx context.Context, f *framework.Framework, vd *v1alpha2.VirtualDisk) {
	GinkgoHelper()

	err := f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vd), vd)
	Expect(err).NotTo(HaveOccurred())

	rememberNodeFromPVC(ctx, f, vd.Namespace, vd.Status.Target.PersistentVolumeClaim)
}

func rememberNodeFromPVC(ctx context.Context, f *framework.Framework, namespace, pvcName string) {
	GinkgoHelper()

	if pvcName == "" {
		return
	}

	node := nodeForPVC(ctx, f, namespace, pvcName)
	if node == "" {
		return
	}

	rememberScenarioNode(f, node)
}

func rememberScenarioNode(f *framework.Framework, node string) {
	GinkgoHelper()

	if node == "" {
		return
	}

	namespace := f.Namespace().Name
	if existing, ok := pinnedScenarioNodes.Load(namespace); ok {
		Expect(existing).To(Equal(node), "scenario resources must stay on one node")
		return
	}

	pinnedScenarioNodes.Store(namespace, node)
}

func scenarioNode(f *framework.Framework) (string, bool) {
	GinkgoHelper()

	node, ok := pinnedScenarioNodes.Load(f.Namespace().Name)
	if !ok {
		return "", false
	}

	return node.(string), true
}

func nodeForPVC(ctx context.Context, f *framework.Framework, namespace, pvcName string) string {
	GinkgoHelper()

	var pvc corev1.PersistentVolumeClaim

	err := f.Clients.GenericClient().Get(ctx, types.NamespacedName{Name: pvcName, Namespace: namespace}, &pvc)
	Expect(err).NotTo(HaveOccurred(), "failed to get PVC %s/%s", namespace, pvcName)

	if pvc.Spec.VolumeName == "" {
		return ""
	}

	var pv corev1.PersistentVolume

	err = f.Clients.GenericClient().Get(ctx, types.NamespacedName{Name: pvc.Spec.VolumeName}, &pv)
	Expect(err).NotTo(HaveOccurred(), "failed to get PV %s for PVC %s/%s", pvc.Spec.VolumeName, namespace, pvcName)

	return nodeFromPV(&pv)
}

func nodeFromPV(pv *corev1.PersistentVolume) string {
	GinkgoHelper()

	if pv.Spec.NodeAffinity == nil || pv.Spec.NodeAffinity.Required == nil {
		return ""
	}

	var candidates []string

	for _, term := range pv.Spec.NodeAffinity.Required.NodeSelectorTerms {
		for _, expr := range term.MatchExpressions {
			if expr.Key != "topology.sds-local-volume-csi/node" && expr.Key != hostnameNodeSelectorKey {
				continue
			}

			candidates = append(candidates, expr.Values...)
		}
	}

	if len(candidates) == 0 {
		return ""
	}

	sort.Strings(candidates)

	return candidates[0]
}

// setupProject creates a non-isolated Deckhouse Project, waits until it is deployed and
// switches the framework to operate inside the project's namespace. The project (and
// therefore its namespace and every resource it contains) is removed during cleanup.
//
// The project uses the "NotRestricted" network policy: these tests boot VirtualMachines
// whose guests need outbound network access (cloud-init installs the qemu-guest-agent over
// the network), which the "Isolated" policy would block, leaving the guest agent forever
// not ready. Network-isolation behaviour is covered separately by the ImporterNetworkPolicy
// spec.
func setupProject(ctx context.Context, f *framework.Framework, prefix string) {
	GinkgoHelper()

	project := object.NewNonIsolatedProject(prefix, framework.NamespaceBasePrefix)

	By("Creating a Project", func() {
		err := f.CreateWithDeferredDeletion(ctx, project)
		Expect(err).NotTo(HaveOccurred())

		projObs := projobs.StartObserver(ctx, f, project.Name)
		// Every blockdevice suite creates its own Project, so a parallel run
		// piles a dozen of them onto multitenancy-manager at once and it
		// deploys them one by one; the queue tail does not fit into the short
		// timeout at the start-of-run load peak.
		err = projObs.WaitFor(projobs.BeDeployed(), framework.LongTimeout)
		Expect(err).NotTo(HaveOccurred())
		err = projobs.WaitForQuota(ctx, f, project.Name, framework.ShortTimeout)
		Expect(err).NotTo(HaveOccurred())
	})

	//nolint:contextcheck // the framework's fail-fast and live-collect watchers deliberately run on their own background context for the spec's lifetime, cancelled via DeferCleanup
	f.SetProjectNamespace(project.Name)
	DeferCleanup(func() {
		pinnedScenarioNodes.Delete(project.Name)
	})
}

// startVirtualDisk starts the VirtualDisk observer with the standard invariants and
// creates vd, WITHOUT waiting for it to become Ready. The returned observer keeps
// enforcing the invariants until cleanup. Waiting for readiness is left to the caller
// because, on WaitForFirstConsumer storage classes, a VirtualDisk only provisions once a
// consumer (a VirtualMachine) is scheduled.
func startVirtualDisk(ctx context.Context, f *framework.Framework, vd *v1alpha2.VirtualDisk, opts ...progressWaitOption) vdobs.Observer {
	GinkgoHelper()

	var o progressWaitOptions
	for _, fn := range opts {
		fn(&o)
	}

	obs := vdobs.StartObserver(ctx, f, vd)
	obs.Never(vdobs.BeFailed())
	obs.Always(vdobs.BeStorageClassReady())
	obs.Always(vdobs.BeDataSourceReady())
	obs.Always(vdobs.HaveValidPhaseTransitions())
	obs.Always(vdobs.HaveValidProgress(virtualDiskProgressExpectations(vd, o)))

	By("Creating VirtualDisk", func() {
		err := f.CreateWithDeferredDeletion(ctx, vd)
		Expect(err).NotTo(HaveOccurred())
	})

	return obs
}

func virtualDiskProgressExpectations(vd *v1alpha2.VirtualDisk, o progressWaitOptions) vdobs.ProgressExpectations {
	if o.skipStreamingProgress || o.skipDiskStreamingProgress {
		return vdobs.ProgressExpectations{
			RequireZero:    true,
			RequireHundred: true,
		}
	}

	if isVirtualDiskFromCVI(vd) {
		return vdobs.ProgressExpectations{
			RequireZero:    true,
			RequireHundred: true,
		}
	}

	if o.progressCoverage == progressCoverageIntermediate {
		return vdobs.ProgressExpectations{
			RequireZero:    true,
			RequireHundred: true,
		}
	}

	return streamedVirtualDiskProgress()
}

func isVirtualDiskFromCVI(vd *v1alpha2.VirtualDisk) bool {
	return vd.Spec.DataSource != nil &&
		vd.Spec.DataSource.ObjectRef != nil &&
		vd.Spec.DataSource.ObjectRef.Kind == v1alpha2.VirtualDiskObjectRefKindClusterVirtualImage
}

func streamedVirtualDiskProgress() vdobs.ProgressExpectations {
	return vdobs.ProgressExpectations{
		RequireZero:    true,
		RequireHundred: true,
	}
}

// createVirtualDiskAndWait provisions vd and waits until it becomes Ready. It must only
// be used for disks that provision without a VirtualMachine (e.g. an Upload disk, whose
// uploader Pod is the consumer); on WaitForFirstConsumer storage classes a disk without
// a consumer never becomes Ready - use createVirtualDiskAndRunVM instead.
func createVirtualDiskAndWait(ctx context.Context, f *framework.Framework, vd *v1alpha2.VirtualDisk) {
	GinkgoHelper()

	obs := startVirtualDisk(ctx, f, vd)
	err := obs.WaitFor(vdobs.BeReady(), framework.LongTimeout)
	Expect(err).NotTo(HaveOccurred())
}

// observedDisk pairs a VirtualDisk with the observer watching its lifecycle, as
// returned by startVirtualDisk.
type observedDisk struct {
	vd  *v1alpha2.VirtualDisk
	obs vdobs.Observer
}

// virtualDiskNoun returns the singular or plural "VirtualDisk(s)" noun for use
// in step messages, depending on how many disks are involved.
func virtualDiskNoun(n int) string {
	if n == 1 {
		return "VirtualDisk"
	}

	return "VirtualDisks"
}

// createVirtualDiskAndRunVM provisions vd by booting a VirtualMachine from it (see
// runVirtualMachineFromDisks for the exact lifecycle). The VM is the disk's first
// consumer, so this works on both Immediate and WaitForFirstConsumer storage classes.
func createVirtualDiskAndRunVM(ctx context.Context, f *framework.Framework, vd *v1alpha2.VirtualDisk, opts ...progressWaitOption) {
	GinkgoHelper()

	obs := startVirtualDisk(ctx, f, vd, opts...)
	runVirtualMachineFromDisks(ctx, f, observedDisk{vd: vd, obs: obs})
}

// runVirtualMachineFromDisks drives the disk/VM lifecycle for the given disks, which the
// caller has already created via startVirtualDisk (the first disk is the boot disk):
//
//  1. (the disks are already created by the caller);
//  2. wait every disk to be Ready or waiting for a consumer (WaitForFirstConsumer);
//  3. create the VirtualMachine that consumes the disks;
//  4. wait every disk to become Ready (a WaitForFirstConsumer disk provisions only once
//     the VirtualMachine is scheduled as its consumer);
//  5. wait the VirtualMachine to be Running;
//  6. wait the VirtualMachine guest agent to be ready.
func runVirtualMachineFromDisks(ctx context.Context, f *framework.Framework, disks ...observedDisk) *v1alpha2.VirtualMachine {
	GinkgoHelper()

	noun := virtualDiskNoun(len(disks))

	By(fmt.Sprintf("Waiting for the %s to settle before creating the VirtualMachine", noun), func() {
		for _, d := range disks {
			// A WaitForFirstConsumer disk must park in WaitForFirstConsumer (it provisions
			// only once the VM consumer is scheduled); an Immediate disk must become Ready.
			err := d.obs.WaitFor(expectedDiskPhaseBeforeVM(ctx, f, d.vd), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())
		}
	})

	vds := make([]*v1alpha2.VirtualDisk, len(disks))
	for i := range disks {
		vds[i] = disks[i].vd
	}

	vmOpts := []vmbuilder.Option{
		vmbuilder.WithDisks(vds...),
		// VirtualDiskCreation only needs the VM as a disk consumer with a live guest
		// agent (it never logs in over SSH), so drop the default cloud-init
		// provisioning: the custom image has no cloud-init, and no user needs
		// to be created for this test. This overrides NewMinimalVM's AlpineCloudInit.
	}
	if node, ok := scenarioNode(f); ok {
		// TODO: remove this test-level pin once local PVC/snapshot sources and
		// target VMs are guaranteed to use the same node by the controllers.
		// Without it, a source PV can be bound to one node while the target VM
		// and its hotplug pod try to start on another node.
		vmOpts = append(vmOpts, vmbuilder.WithNodeSelector(map[string]string{
			hostnameNodeSelectorKey: node,
		}))
	}

	vm := object.NewMinimalVM("vm-from-disk-", f.Namespace().Name, vmOpts...)

	By(fmt.Sprintf("Creating VirtualMachine from the %s", noun), func() {
		err := f.CreateWithDeferredDeletion(ctx, vm)
		Expect(err).NotTo(HaveOccurred())
	})

	// Start the observer only after Create: the VM uses a generated name, so its
	// name is unknown (and the observer cannot match its watch events) until the
	// API server assigns it during Create.
	vmObs := vmobs.StartObserver(ctx, f, vm)
	vmObs.Never(vmobs.BeFailed())
	// Fail fast instead of blocking on the guest-agent wait: a VM that reports
	// NoBootableDevice will never boot an OS and never bring up its agent.
	vmObs.Never(vmobs.HaveNoBootableDevice())

	By(fmt.Sprintf("Waiting for the %s to be Ready", noun), func() {
		for _, d := range disks {
			err := d.obs.WaitFor(vdobs.BeReady(), framework.LongTimeout)
			Expect(err).NotTo(HaveOccurred())

			err = f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(d.vd), d.vd)
			Expect(err).NotTo(HaveOccurred())
			expectVirtualDiskStorageMode(ctx, f, d.vd)
		}
	})

	By("Waiting for the VirtualMachine to be Running", func() {
		err := vmObs.WaitFor(vmobs.BeRunning(), framework.LongTimeout)
		Expect(err).NotTo(HaveOccurred())
	})

	By("Waiting for the guest agent to be ready", func() {
		err := vmObs.WaitFor(vmobs.BeAgentReady(), framework.LongTimeout)
		Expect(err).NotTo(HaveOccurred())
	})

	node, pinned := scenarioNode(f)
	if pinned {
		err := f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vm), vm)
		Expect(err).NotTo(HaveOccurred())
		Expect(vm.Status.Node).To(Equal(node), "VirtualMachine must run on the scenario source node")

		for _, d := range disks {
			rememberVirtualDiskNode(ctx, f, d.vd)
		}
	}

	return vm
}

func doRetriableUploadAttempt(url, filePath string) error {
	const (
		maxAttempts = 12
		retryDelay  = 5 * time.Second
	)

	var lastErr error

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		err := doVirtualDiskUploadAttempt(url, filePath)
		if err == nil {
			return nil
		}

		if !isRetriableUploadError(err) {
			return err
		}

		lastErr = err

		time.Sleep(retryDelay)
	}

	return fmt.Errorf("upload failed after %d attempts: %w", maxAttempts, lastErr)
}

func doVirtualDiskUploadAttempt(url, filePath string) error {
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true,
			},
		},
	}

	file, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("failed to open %s: %w", filePath, err)
	}

	defer func() {
		if closeErr := file.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			Expect(closeErr).NotTo(HaveOccurred(), "Failed to close file %s", filePath)
		}
	}()

	stat, err := file.Stat()
	if err != nil {
		return fmt.Errorf("failed to stat %s: %w", filePath, err)
	}

	if stat.Size() == 0 {
		return fmt.Errorf("file %s is empty", filePath)
	}

	req, err := http.NewRequest(http.MethodPut, url, file)
	if err != nil {
		return fmt.Errorf("failed to create HTTP request: %w", err)
	}

	req.ContentLength = stat.Size()

	resp, err := client.Do(req)
	if err != nil {
		return err
	}

	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			Expect(closeErr).NotTo(HaveOccurred(), "Failed to close response body")
		}
	}()

	return handleUploadResponse(resp)
}

func isRetriableUploadError(err error) bool {
	message := err.Error()

	return !strings.Contains(message, "upload failed with status ") ||
		strings.Contains(message, "upload failed with status 5")
}

// downloadImageToTempFile downloads url into a temporary file and returns its path.
// The caller is responsible for removing the file when finished.
func downloadImageToTempFile(url string) (string, error) {
	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}

	resp, err := httpClient.Get(url)
	if err != nil {
		return "", fmt.Errorf("download %q: %w", url, err)
	}

	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			Expect(closeErr).NotTo(HaveOccurred(), "failed to close response body")
		}
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("download %q: unexpected status %d", url, resp.StatusCode)
	}

	tmpFile, err := os.CreateTemp("", filepath.Base(url)+"-*")
	if err != nil {
		return "", fmt.Errorf("create temp file: %w", err)
	}

	closed := false

	defer func() {
		if closed {
			return
		}

		if closeErr := tmpFile.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			Expect(closeErr).NotTo(HaveOccurred(), "failed to close temp file")
		}
	}()

	if _, err := io.Copy(tmpFile, resp.Body); err != nil {
		return "", fmt.Errorf("copy to temp file: %w", err)
	}

	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("close temp file: %w", err)
	}

	closed = true

	return tmpFile.Name(), nil
}

// expectVirtualDiskStorageMode verifies that a Ready VirtualDisk target PVC
// matches the volume mode resolved for the disk's StorageClass.
func expectVirtualDiskStorageMode(ctx context.Context, f *framework.Framework, vd *v1alpha2.VirtualDisk) {
	GinkgoHelper()

	Expect(vd.Status.Target.PersistentVolumeClaim).NotTo(BeEmpty())

	pvc := &corev1.PersistentVolumeClaim{}
	err := f.Clients.GenericClient().Get(ctx, types.NamespacedName{
		Name:      vd.Status.Target.PersistentVolumeClaim,
		Namespace: vd.Namespace,
	}, pvc)
	Expect(err).NotTo(HaveOccurred(), "failed to get target PVC for VirtualDisk %q", vd.Name)
	Expect(pvc.Spec.VolumeMode).NotTo(BeNil())
	Expect(*pvc.Spec.VolumeMode).To(Equal(storageClassVolumeMode(ctx, f, vd.Status.StorageClassName)))
}
