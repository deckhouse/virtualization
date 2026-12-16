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
	"errors"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	vdbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vd"
	vdsnapshotbuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vdsnapshot"
	vibuilder "github.com/deckhouse/virtualization-controller/pkg/builder/vi"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vicondition"
	"github.com/deckhouse/virtualization/test/e2e/internal/framework"
	"github.com/deckhouse/virtualization/test/e2e/internal/label"
	"github.com/deckhouse/virtualization/test/e2e/internal/object"
	podobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/pod"
	vdobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vd"
	vdsnapshotobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vdsnapshot"
	viobs "github.com/deckhouse/virtualization/test/e2e/internal/observer/vi"
	"github.com/deckhouse/virtualization/test/e2e/internal/precheck"
)

var _ = Describe("VirtualImageCreation", Label(
	label.SIGStorage,
	precheck.PrecheckDefaultStorageClass,
	precheck.PrecheckSnapshot,
), func() {
	var (
		f *framework.Framework

		scPtr *string
	)

	// setup provisions a fresh framework, a dedicated Project and the storage class
	// pointers. It is invoked from a BeforeEach for independent specs (each spec gets
	// its own Project, so the DVCR and PVC specs can run in parallel) and from a
	// BeforeAll for specs that share a common dependency created once for the whole
	// Ordered container.
	setup := func(ctx context.Context) {
		f = framework.NewFramework("")
		f.Before()
		DeferCleanup(f.After)
		setupProject(ctx, f, "vi-creation")

		scPtr = defaultStorageClass()
	}

	// The DVCR and PVC specs below do not share an in-cluster dependency, so each gets
	// its own Project via BeforeEach and the two specs can run in parallel.

	Context("from HTTP data source", func() {
		BeforeEach(setup)

		It("provisions a VirtualImage on DVCR", func(ctx context.Context) {
			vi := newVirtualImageOnDVCR("vi-http",
				vibuilder.WithDataSourceHTTP(object.ImageURLCustomBIOS, nil, nil),
			)
			createVirtualImageAndRunVM(ctx, f, vi)
		})

		It("provisions a VirtualImage on PVC", func(ctx context.Context) {
			vi := newVirtualImageOnPVC("vi-pvc-http", scPtr,
				vibuilder.WithDataSourceHTTP(object.ImageURLCustomBIOS, nil, nil),
			)
			createVirtualImageAndRunVM(ctx, f, vi)
		})
	})

	Context("from ContainerImage (registry) data source", func() {
		BeforeEach(setup)

		It("provisions a VirtualImage on DVCR", func(ctx context.Context) {
			vi := newVirtualImageOnDVCR("vi-registry",
				vibuilder.WithDataSourceContainerImage(object.ImageURLCustomContainer, v1alpha2.ImagePullSecretName{}, nil),
			)
			createVirtualImageAndRunVM(ctx, f, vi)
		})

		It("provisions a VirtualImage on PVC", func(ctx context.Context) {
			vi := newVirtualImageOnPVC("vi-pvc-registry", scPtr,
				vibuilder.WithDataSourceContainerImage(object.ImageURLCustomContainer, v1alpha2.ImagePullSecretName{}, nil),
			)
			createVirtualImageAndRunVM(ctx, f, vi)
		})
	})

	Context("from a ClusterVirtualImage", func() {
		BeforeEach(setup)

		It("provisions a VirtualImage on DVCR", func(ctx context.Context) {
			vi := newVirtualImageOnDVCR("vi-from-cvi",
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindClusterVirtualImage, object.PrecreatedCVICustomBIOS),
			)
			createVirtualImageAndRunVM(ctx, f, vi)
		})

		It("provisions a VirtualImage on PVC", func(ctx context.Context) {
			vi := newVirtualImageOnPVC("vi-pvc-from-cvi", scPtr,
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindClusterVirtualImage, object.PrecreatedCVICustomBIOS),
			)
			createVirtualImageAndRunVM(ctx, f, vi, withIntermediateProgress())
		})
	})

	// The specs below share an in-cluster (or downloaded) dependency, so it is created
	// once in a BeforeAll and reused by both the DVCR and PVC specs of an Ordered
	// container. Different Ordered containers still run in parallel across processes.

	Context("from Upload data source", Ordered, func() {
		var uploadFilePath string

		BeforeAll(func(ctx context.Context) {
			// TODO: Re-enable the Upload specs.
			Skip("skipped as flaky: fix the instability, then remove this skip")

			setup(ctx)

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
		})

		It("provisions a VirtualImage on DVCR", func(ctx context.Context) {
			vi := newVirtualImageOnDVCR("vi-upload",
				vibuilder.WithDatasource(v1alpha2.VirtualImageDataSource{
					Type: v1alpha2.DataSourceTypeUpload,
				}),
			)
			uploadVirtualImageAndWait(ctx, f, vi, uploadFilePath)
			runVirtualMachineFromImageDisk(ctx, f, vi)
		})

		It("provisions a VirtualImage on PVC", func(ctx context.Context) {
			vi := newVirtualImageOnPVC("vi-pvc-upload", scPtr,
				vibuilder.WithDatasource(v1alpha2.VirtualImageDataSource{
					Type: v1alpha2.DataSourceTypeUpload,
				}),
			)
			uploadVirtualImageAndWait(ctx, f, vi, uploadFilePath)
			runVirtualMachineFromImageDisk(ctx, f, vi)
		})
	})

	Context("from a VirtualDisk", Ordered, func() {
		var vd *v1alpha2.VirtualDisk

		BeforeAll(func(ctx context.Context) {
			setup(ctx)
			vd = createSourceVirtualDiskAndWait(ctx, f, "vd-source-for-vi", scPtr)
		})

		It("provisions a VirtualImage on DVCR", func(ctx context.Context) {
			vi := newVirtualImageOnDVCR("vi-from-vd",
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualDisk, vd.Name),
			)
			createVirtualImageAndRunVM(ctx, f, vi)
		})

		It("provisions a VirtualImage on PVC", func(ctx context.Context) {
			vi := newVirtualImageOnPVC("vi-pvc-from-vd", scPtr,
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualDisk, vd.Name),
			)
			createVirtualImageAndRunVM(ctx, f, vi, withoutStreamingProgress())
		})
	})

	Context("from a VirtualImage on DVCR", Ordered, func() {
		var baseVI *v1alpha2.VirtualImage

		BeforeAll(func(ctx context.Context) {
			setup(ctx)

			baseVI = newVirtualImageOnDVCR("vi-source-dvcr",
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindClusterVirtualImage, object.PrecreatedCVICustomBIOS),
			)
			createVirtualImageAndWait(ctx, f, baseVI)
		})

		It("provisions a VirtualImage on DVCR", func(ctx context.Context) {
			vi := newVirtualImageOnDVCR("vi-from-vi-dvcr",
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualImage, baseVI.Name),
			)
			createVirtualImageAndRunVM(ctx, f, vi, withMinimalProgress())
		})

		It("provisions a VirtualImage on PVC", func(ctx context.Context) {
			vi := newVirtualImageOnPVC("vi-pvc-from-vi-dvcr", scPtr,
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualImage, baseVI.Name),
			)
			createVirtualImageAndRunVM(ctx, f, vi, withIntermediateProgress())
		})
	})

	Context("from a VirtualImage on PVC", Ordered, func() {
		var baseVI *v1alpha2.VirtualImage

		BeforeAll(func(ctx context.Context) {
			setup(ctx)

			baseVI = newVirtualImageOnPVC("vi-source-pvc", scPtr,
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindClusterVirtualImage, object.PrecreatedCVICustomBIOS),
			)
			createVirtualImageAndWait(ctx, f, baseVI)
		})

		It("provisions a VirtualImage on DVCR", func(ctx context.Context) {
			vi := newVirtualImageOnDVCR("vi-from-vi-pvc",
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualImage, baseVI.Name),
			)
			createVirtualImageAndRunVM(ctx, f, vi)
		})

		It("provisions a VirtualImage on PVC", func(ctx context.Context) {
			vi := newVirtualImageOnPVC("vi-pvc-from-vi-pvc", scPtr,
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualImage, baseVI.Name),
			)
			// PVC-to-PVC snapshot population does not stream importer progress.
			createVirtualImageAndRunVM(ctx, f, vi, withoutStreamingProgress())
		})
	})

	// TODO(sc): disabled while VirtualImageCreation is constrained to a single
	// default StorageClass. Re-enable when different-StorageClass scenarios are
	// needed again.
	/*
		Context("on PVC from a source on a different storage class of the same CSI driver", func() {
			BeforeEach(setup)

			It("provisions a VirtualImage from a VirtualDisk", func() {
				vd := createSourceVirtualDiskAndWait(ctx, f, "vd-source-for-vi-other-sc", scPtr)

				vi := newVirtualImageOnPVC("vi-pvc-from-vd-other-sc", scPtr,
					vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualDisk, vd.Name),
				)
				createVirtualImageAndWait(ctx, f, vi, withoutStreamingProgress())
			})

			It("provisions a VirtualImage from a VirtualImage", func() {
				baseVI := newVirtualImageOnPVC("vi-source-pvc-other-sc", scPtr,
					vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindClusterVirtualImage, object.PrecreatedCVICustomBIOS),
				)
				createVirtualImageAndWait(ctx, f, baseVI)

				vi := newVirtualImageOnPVC("vi-pvc-from-vi-other-sc", scPtr,
					vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualImage, baseVI.Name),
				)
				createVirtualImageAndWait(ctx, f, vi, withoutStreamingProgress())
			})
		})
	*/

	Context("from a legacy VirtualDiskSnapshot", Ordered, Label(precheck.PrecheckSnapshot), func() {
		var vdSnapshot *v1alpha2.VirtualDiskSnapshot

		BeforeAll(func(ctx context.Context) {
			setup(ctx)
			vd := createSourceVirtualDiskAndWait(ctx, f, "vd-source-for-vi-snapshot", scPtr)

			vdSnapshot = vdsnapshotbuilder.New(
				vdsnapshotbuilder.WithName("vdsnapshot-source-for-vi"),
				vdsnapshotbuilder.WithNamespace(f.Namespace().Name),
				vdsnapshotbuilder.WithVirtualDiskName(vd.Name),
				vdsnapshotbuilder.WithRequiredConsistency(true),
				vdsnapshotbuilder.WithAnnotation(v1alpha2.AnnUseBuiltInSnapshotter, "true"),
			)

			snapObs := vdsnapshotobs.StartObserver(ctx, f, vdSnapshot)

			By("Creating VirtualDiskSnapshot", func() {
				err := f.CreateWithDeferredDeletion(ctx, vdSnapshot)
				Expect(err).NotTo(HaveOccurred())

				err = snapObs.WaitFor(vdsnapshotobs.BeReady(), framework.LongTimeout)
				skipIfCSISnapshotFailed(err)
				Expect(err).NotTo(HaveOccurred())
			})
		})

		It("provisions a VirtualImage on DVCR", func(ctx context.Context) {
			vi := newVirtualImageOnDVCR("vi-from-vdsnapshot",
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualDiskSnapshot, vdSnapshot.Name),
			)
			createVirtualImageAndRunVM(ctx, f, vi)
		})

		It("provisions a VirtualImage on PVC", func(ctx context.Context) {
			vi := newVirtualImageOnPVC("vi-pvc-from-vdsnapshot", scPtr,
				vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualDiskSnapshot, vdSnapshot.Name),
			)
			createVirtualImageAndRunVM(ctx, f, vi, withoutStreamingProgress())
		})
	})
})

var _ = Describe("VirtualImageSourceDeletion", Label(label.SIGStorage, precheck.PrecheckDefaultStorageClass), func() {
	var (
		f     *framework.Framework
		scPtr *string
	)

	BeforeEach(func(ctx context.Context) {
		f = framework.NewFramework("")
		f.Before()
		DeferCleanup(f.After)
		setupProject(ctx, f, "vi-creation")

		scPtr = defaultStorageClass()
	})

	It("finishes an active registry import after deletion of the source disk", func(ctx context.Context) {
		// Use a substantially larger disk than the image creation tests (64Mi) so
		// the importer keeps reading the source while the API processes the source
		// disk deletion. The size has to outlast the deletion round-trip; the guard
		// below fails loudly if the import still finishes first.
		vd := createSourceVirtualDiskAndWait(ctx, f, "vd-source-during-import", scPtr,
			vdbuilder.WithSize(ptr.To(resource.MustParse("20Gi"))),
		)
		Expect(f.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vd), vd)).To(Succeed())
		sourcePVC := vd.Status.Target.PersistentVolumeClaim
		Expect(sourcePVC).NotTo(BeEmpty(), "source VirtualDisk %s must have a bound PVC", vd.Name)

		vi := newVirtualImageOnDVCR("vi-delete-source-during-import",
			vibuilder.WithNamespace(f.Namespace().Name),
			vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualDisk, vd.Name),
		)
		obs := viobs.StartObserver(ctx, f, vi)
		obs.Never(viobs.BeFailed())
		Expect(f.CreateWithDeferredDeletion(ctx, vi)).To(Succeed(), "create VirtualImage %s", vi.Name)

		By("Deleting the source VirtualDisk while its importer reads the PVC")

		importer := podobs.WaitForImageImporterRunning(ctx, f, vi, sourcePVC)
		Expect(f.GenericClient().Delete(ctx, vd)).To(Succeed(), "request deletion of VirtualDisk %s", vd.Name)

		// The import must still be in flight when the deletion takes effect. If the
		// importer already finished, this test silently exercises the "source deleted
		// after completion" path instead of the in-flight path it claims to cover.
		// Fail loudly so a too-fast import is caught rather than weakening coverage.
		By("Confirming the import was still in flight when the source was deleted")
		Eventually(ctx, func(ctx context.Context) corev1.PodPhase {
			var pod corev1.Pod
			if err := f.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(importer), &pod); err != nil {
				return ""
			}

			return pod.Status.Phase
		}, framework.LongTimeout, 250*time.Millisecond).Should(Equal(corev1.PodRunning),
			"importer %s must still be running after the source deletion request; "+
				"if it already finished, increase the source disk size", importer.Name)

		By("Waiting for the image to be ready with its source unavailable")

		beReady := viobs.BeReady()

		Expect(obs.WaitFor(func(image *v1alpha2.VirtualImage) (bool, error) {
			ready, err := beReady(image)
			return ready && meta.IsStatusConditionFalse(image.Status.Conditions, vicondition.DatasourceReadyType.String()), err
		}, framework.LongTimeout)).To(Succeed(), "VirtualImage %s must be ready with DatasourceReady=False", vi.Name)

		By("Waiting for the source disk and PVC to disappear without deleting the image")
		Eventually(ctx, func(ctx context.Context) error {
			return f.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vd), &v1alpha2.VirtualDisk{})
		}).WithTimeout(framework.LongTimeout).Should(MatchError(k8serrors.IsNotFound, "the source VirtualDisk no longer exists"))
		Eventually(ctx, func(ctx context.Context) error {
			_, err := f.KubeClient().CoreV1().PersistentVolumeClaims(vd.Namespace).Get(ctx, sourcePVC, metav1.GetOptions{})
			return err
		}).WithTimeout(framework.LongTimeout).Should(MatchError(k8serrors.IsNotFound, "the source PVC no longer exists"))

		By("Booting a VM from a new disk imported from the image")
		runVirtualMachineFromImageDisk(ctx, f, vi)
	})

	It("waits for a missing source disk and imports it when it becomes ready", func(ctx context.Context) {
		const sourceName = "vd-source-created-later"

		vi := newVirtualImageOnDVCR("vi-before-source-exists",
			vibuilder.WithNamespace(f.Namespace().Name),
			vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualDisk, sourceName),
		)
		obs := viobs.StartObserver(ctx, f, vi)
		obs.Never(viobs.BeFailed())
		Expect(f.CreateWithDeferredDeletion(ctx, vi)).To(Succeed(), "create VirtualImage %s before its source", vi.Name)

		Eventually(ctx, func(g Gomega, ctx context.Context) {
			g.Expect(f.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vi), vi)).To(Succeed())
			g.Expect(vi.Status.Phase).To(Equal(v1alpha2.ImagePending), "VirtualImage %s must wait for its source", vi.Name)
			g.Expect(meta.IsStatusConditionFalse(vi.Status.Conditions, vicondition.DatasourceReadyType.String())).To(BeTrue(),
				"VirtualImage %s must report the missing source", vi.Name)
		}).WithTimeout(framework.LongTimeout).Should(Succeed())

		By("Creating the missing source VirtualDisk")
		createSourceVirtualDiskAndWait(ctx, f, sourceName, scPtr)
		Expect(obs.WaitFor(viobs.BeReady(), framework.LongTimeout)).To(Succeed(), "VirtualImage %s must import the disk", vi.Name)
		runVirtualMachineFromImageDisk(ctx, f, vi)
	})

	It("boots a VM from the registry image after its source disk and PVC disappear", func(ctx context.Context) {
		vd := createSourceVirtualDiskAndWait(ctx, f, "vd-source-to-delete", scPtr)
		Expect(f.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vd), vd)).To(Succeed())
		sourcePVC := vd.Status.Target.PersistentVolumeClaim
		Expect(sourcePVC).NotTo(BeEmpty(), "source VirtualDisk %s must have a bound PVC", vd.Name)

		vi := newVirtualImageOnDVCR("vi-after-source-deletion",
			vibuilder.WithDataSourceObjectRef(v1alpha2.VirtualImageObjectRefKindVirtualDisk, vd.Name),
		)
		createVirtualImageAndWait(ctx, f, vi)

		By("Deleting the source VirtualDisk and waiting for Kubernetes to release its PVC")
		Expect(f.Delete(ctx, vd)).To(Succeed(), "source VirtualDisk %s must delete without deleting the image", vd.Name)
		Eventually(ctx, func(ctx context.Context) bool {
			_, err := f.KubeClient().CoreV1().PersistentVolumeClaims(vd.Namespace).Get(ctx, sourcePVC, metav1.GetOptions{})
			return k8serrors.IsNotFound(err)
		}).WithTimeout(framework.LongTimeout).Should(BeTrue(), "source PVC %s/%s must disappear", vd.Namespace, sourcePVC)

		Eventually(ctx, func(g Gomega, ctx context.Context) {
			g.Expect(f.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vi), vi)).To(Succeed())
			g.Expect(meta.IsStatusConditionFalse(vi.Status.Conditions, vicondition.DatasourceReadyType.String())).To(BeTrue(),
				"VirtualImage %s must observe source deletion", vi.Name)
			g.Expect(meta.IsStatusConditionTrue(vi.Status.Conditions, vicondition.ReadyType.String())).To(BeTrue(),
				"VirtualImage %s must remain ready after source deletion", vi.Name)
		}).WithTimeout(framework.LongTimeout).Should(Succeed())

		By("Booting a VM from a new disk imported from the surviving image")
		runVirtualMachineFromImageDisk(ctx, f, vi)
	})
})

func newVirtualImageOnDVCR(name string, opts ...vibuilder.Option) *v1alpha2.VirtualImage {
	baseOpts := []vibuilder.Option{
		vibuilder.WithName(name),
		vibuilder.WithStorage(v1alpha2.StorageContainerRegistry),
	}
	baseOpts = append(baseOpts, opts...)

	return object.NewVI(baseOpts...)
}

func newVirtualImageOnPVC(name string, sc *string, opts ...vibuilder.Option) *v1alpha2.VirtualImage {
	vi := newVirtualImageOnDVCR(name,
		append([]vibuilder.Option{vibuilder.WithStorage(v1alpha2.StoragePersistentVolumeClaim)}, opts...)...,
	)
	vi.Spec.PersistentVolumeClaim.StorageClass = sc

	return vi
}

// progressWaitOptions tunes the progress coverage expected while waiting for a
// VirtualImage or VirtualDisk to become Ready.
type progressWaitOptions struct {
	// progressCoverage selects the expected set of observed progress values.
	progressCoverage progressCoverage
	// skipStreamingProgress selects the minimal progress coverage (0% and
	// 100%). It is used by snapshot-based PVC population, which does not report
	// importer percentages.
	skipStreamingProgress bool
	// skipDiskStreamingProgress relaxes only the downstream VirtualDisk progress
	// check used by createVirtualImageAndRunVM. A PVC-backed VirtualImage can be
	// imported with streamed progress, while the disk created from it may then use
	// snapshot-based PVC population with no importer pod to report intermediate
	// percentages.
	skipDiskStreamingProgress bool
}

type progressWaitOption func(*progressWaitOptions)

type progressCoverage int

const (
	progressCoverageFull progressCoverage = iota
	progressCoverageMinimal
	progressCoverageIntermediate
)

// withoutStreamingProgress selects minimal progress coverage for resources provisioned
// without an importer pod, such as snapshot-based PVC population.
func withoutStreamingProgress() progressWaitOption {
	return func(o *progressWaitOptions) {
		o.skipStreamingProgress = true
		o.progressCoverage = progressCoverageMinimal
	}
}

func withoutDiskStreamingProgress() progressWaitOption {
	return func(o *progressWaitOptions) {
		o.skipDiskStreamingProgress = true
	}
}

func withMinimalProgress() progressWaitOption {
	return func(o *progressWaitOptions) {
		o.progressCoverage = progressCoverageMinimal
	}
}

func withIntermediateProgress() progressWaitOption {
	return func(o *progressWaitOptions) {
		o.progressCoverage = progressCoverageIntermediate
	}
}

func createVirtualImageAndWait(ctx context.Context, f *framework.Framework, vi *v1alpha2.VirtualImage, opts ...progressWaitOption) {
	GinkgoHelper()

	var o progressWaitOptions
	for _, fn := range opts {
		fn(&o)
	}

	vi.Namespace = f.Namespace().Name
	obs := viobs.StartObserver(ctx, f, vi)
	obs.Never(viobs.BeFailed())
	obs.Always(viobs.HaveValidPhaseTransitions())
	obs.Always(viobs.HaveValidProgress(virtualImageProgressExpectations(vi, o)))
	obs.Always(viobs.HaveFormat(expectedVirtualImageFormat(ctx, f, vi)))

	By("Creating VirtualImage on "+virtualImageStorageName(vi), func() {
		err := f.CreateWithDeferredDeletion(ctx, vi)
		Expect(err).NotTo(HaveOccurred())
	})

	By("Waiting for the VirtualImage to be Ready", func() {
		err := obs.WaitFor(viobs.BeReady(), framework.LongTimeout)
		Expect(err).NotTo(HaveOccurred())
	})

	rememberVirtualImageNode(ctx, f, vi)
}

func uploadVirtualImageAndWait(ctx context.Context, f *framework.Framework, vi *v1alpha2.VirtualImage, uploadFilePath string) {
	GinkgoHelper()

	vi.Namespace = f.Namespace().Name
	obs := viobs.StartObserver(ctx, f, vi)
	obs.Never(viobs.BeFailed())
	obs.Always(viobs.HaveValidPhaseTransitions())
	obs.Always(viobs.HaveValidProgress(virtualImageProgressExpectations(vi, progressWaitOptions{})))
	obs.Always(viobs.HaveFormat(expectedVirtualImageFormat(ctx, f, vi)))

	By("Creating VirtualImage on "+virtualImageStorageName(vi), func() {
		err := f.CreateWithDeferredDeletion(ctx, vi)
		Expect(err).NotTo(HaveOccurred())
	})

	By("Waiting for the VirtualImage to expose upload URLs", func() {
		err := obs.WaitFor(viobs.BeReadyForUserUpload(), framework.LongTimeout)
		Expect(err).NotTo(HaveOccurred())
	})

	By("Uploading data to the VirtualImage", func() {
		err := f.Clients.GenericClient().Get(ctx, crclient.ObjectKeyFromObject(vi), vi)
		Expect(err).NotTo(HaveOccurred())
		Expect(vi.Status.ImageUploadURLs).NotTo(BeNil())
		Expect(vi.Status.ImageUploadURLs.External).NotTo(BeEmpty())

		err = doRetriableUploadAttempt(vi.Status.ImageUploadURLs.External, uploadFilePath)
		Expect(err).NotTo(HaveOccurred(), "upload should succeed")
	})

	By("Waiting for the VirtualImage to be Ready", func() {
		err := obs.WaitFor(viobs.BeReady(), framework.LongTimeout)
		Expect(err).NotTo(HaveOccurred())
	})

	rememberVirtualImageNode(ctx, f, vi)
}

func virtualImageProgressExpectations(vi *v1alpha2.VirtualImage, o progressWaitOptions) viobs.ProgressExpectations {
	if isVirtualImageFromCVI(vi) {
		return minimalVirtualImageProgress()
	}

	if vi.Spec.Storage == v1alpha2.StorageContainerRegistry {
		if o.progressCoverage == progressCoverageMinimal {
			return minimalVirtualImageProgress()
		}

		return intermediateVirtualImageProgress()
	}

	switch o.progressCoverage {
	case progressCoverageMinimal:
		return minimalVirtualImageProgress()
	case progressCoverageIntermediate:
		return intermediateVirtualImageProgress()
	default:
		return viobs.ProgressExpectations{
			RequireZero:    true,
			RequireHundred: true,
		}
	}
}

func minimalVirtualImageProgress() viobs.ProgressExpectations {
	return viobs.ProgressExpectations{
		RequireZero:    true,
		RequireHundred: true,
	}
}

func intermediateVirtualImageProgress() viobs.ProgressExpectations {
	return viobs.ProgressExpectations{
		RequireZero:    true,
		RequireHundred: true,
	}
}

func isVirtualImageFromCVI(vi *v1alpha2.VirtualImage) bool {
	return vi.Spec.DataSource.ObjectRef != nil &&
		vi.Spec.DataSource.ObjectRef.Kind == v1alpha2.VirtualImageObjectRefKindClusterVirtualImage
}

// createVirtualImageAndRunVM provisions a (qcow2) VirtualImage, provisions a VirtualDisk
// from it, and boots a VirtualMachine from that disk. A VirtualImage cannot occupy a VM's
// first block-device slot, so booting always goes through a VirtualDisk; the VM is run
// until it is Running and its guest agent is ready.
func createVirtualImageAndRunVM(ctx context.Context, f *framework.Framework, vi *v1alpha2.VirtualImage, opts ...progressWaitOption) {
	GinkgoHelper()

	createVirtualImageAndWait(ctx, f, vi, opts...)
	runVirtualMachineFromImageDisk(ctx, f, vi, opts...)
}

// runVirtualMachineFromImageDisk provisions a VirtualDisk from the (Ready) VirtualImage
// and boots a VirtualMachine from that disk, waiting until the VM is Running and its guest
// agent is ready.
func runVirtualMachineFromImageDisk(ctx context.Context, f *framework.Framework, vi *v1alpha2.VirtualImage, opts ...progressWaitOption) {
	GinkgoHelper()

	// The disk that boots the VM is the scenario's main resource, so it uses the
	// same default StorageClass as every other resource in this spec.
	vdOpts := []vdbuilder.Option{
		vdbuilder.WithStorageClass(defaultStorageClass()),
	}

	if vi.Spec.Storage == v1alpha2.StoragePersistentVolumeClaim {
		opts = append(opts, withoutDiskStreamingProgress())
	} else {
		opts = append(opts, withIntermediateProgress())
	}

	vd := object.NewVDFromVI("vd-from-"+vi.Name, f.Namespace().Name, vi, vdOpts...)
	createVirtualDiskAndRunVM(ctx, f, vd, opts...)
}

func createSourceVirtualDiskAndWait(ctx context.Context, f *framework.Framework, name string, sc *string, opts ...vdbuilder.Option) *v1alpha2.VirtualDisk {
	GinkgoHelper()

	defaults := []vdbuilder.Option{
		vdbuilder.WithName(name),
		vdbuilder.WithNamespace(f.Namespace().Name),
		// Incidental source disk: provision from a precreated ClusterVirtualImage.
		vdbuilder.WithDataSourceObjectRef(v1alpha2.VirtualDiskObjectRefKindClusterVirtualImage, object.PrecreatedCVICustomBIOS),
		vdbuilder.WithStorageClass(sc),
		vdbuilder.WithSize(ptr.To(resource.MustParse(vdCreationImageSize))),
	}
	vd := object.NewVD(append(defaults, opts...)...)

	obs := startVirtualDisk(ctx, f, vd, withoutStreamingProgress())
	vm := runVirtualMachineFromDisks(ctx, f, observedDisk{vd: vd, obs: obs})

	By("Deleting the temporary VirtualMachine that provisioned the source VirtualDisk", func() {
		err := f.Delete(ctx, vm)
		Expect(err).NotTo(HaveOccurred())
	})

	By("Waiting for the source VirtualDisk to detach", func() {
		err := obs.WaitFor(vdobs.BeDetached(), framework.LongTimeout)
		Expect(err).NotTo(HaveOccurred())
	})

	rememberVirtualDiskNode(ctx, f, vd)

	// The fixture is ready. Some specs explicitly delete it, which changes its
	// phase to Terminating without resetting the completed provisioning progress.
	obs.Stop()

	return vd
}

func defaultStorageClass() *string {
	GinkgoHelper()

	sc := framework.GetConfig().StorageClass.DefaultStorageClass
	Expect(sc).NotTo(BeNil(), "StorageClass not found: set STORAGE_CLASS_NAME or configure a default StorageClass")

	return &sc.Name
}

func virtualImageStorageName(vi *v1alpha2.VirtualImage) string {
	switch vi.Spec.Storage {
	case v1alpha2.StorageContainerRegistry:
		return "DVCR"
	case v1alpha2.StoragePersistentVolumeClaim:
		return "PVC"
	default:
		return string(vi.Spec.Storage)
	}
}
