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

package source

import (
	"context"
	"log/slog"
	"testing"

	vsv1 "github.com/kubernetes-csi/external-snapshotter/client/v6/apis/volumesnapshot/v1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	storagefoundationv1alpha1 "github.com/deckhouse/storage-foundation/api/v1alpha1"
	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	ctrlservice "github.com/deckhouse/virtualization-controller/pkg/controller/service"
	"github.com/deckhouse/virtualization-controller/pkg/controller/supplements"
	vdsupplements "github.com/deckhouse/virtualization-controller/pkg/controller/vd/internal/supplements"
	"github.com/deckhouse/virtualization-controller/pkg/eventrecord"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vdcondition"
)

func TestHandlers(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Sources")
}

var _ = Describe("ObjectRef VirtualDiskSnapshot", func() {
	var (
		ctx        context.Context
		scheme     *runtime.Scheme
		vd         *v1alpha2.VirtualDisk
		vs         *vsv1.VolumeSnapshot
		sc         *storagev1.StorageClass
		vdSnapshot *v1alpha2.VirtualDiskSnapshot
		pvc        *corev1.PersistentVolumeClaim
		recorder   eventrecord.EventRecorderLogger
		svc        *ObjectRefVirtualDiskSnapshotDiskServiceMock
	)

	BeforeEach(func() {
		ctx = logger.ToContext(context.TODO(), slog.Default())

		scheme = runtime.NewScheme()
		Expect(v1alpha2.AddToScheme(scheme)).To(Succeed())
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(vsv1.AddToScheme(scheme)).To(Succeed())
		Expect(storagev1.AddToScheme(scheme)).To(Succeed())

		recorder = &eventrecord.EventRecorderLoggerMock{
			EventFunc: func(_ client.Object, _, _, _ string) {},
		}

		svc = &ObjectRefVirtualDiskSnapshotDiskServiceMock{
			GetCapacityFunc: func(_ *corev1.PersistentVolumeClaim) string {
				return "1Mi"
			},
			CleanUpSupplementsFunc: func(_ context.Context, _ supplements.Generator) (bool, string, error) {
				return false, "", nil
			},
			GetVolumeAndAccessModesFunc: func(_ context.Context, _ *storagev1.StorageClass) (corev1.PersistentVolumeMode, corev1.PersistentVolumeAccessMode, error) {
				return corev1.PersistentVolumeFilesystem, corev1.ReadWriteOnce, nil
			},
		}

		sc = &storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name: "sc",
			},
		}

		pvc = &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name: "test-pvc",
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &sc.Name,
			},
			Status: corev1.PersistentVolumeClaimStatus{
				Phase: corev1.ClaimBound,
			},
		}

		vs = &vsv1.VolumeSnapshot{
			ObjectMeta: metav1.ObjectMeta{
				Name: "vs",
				Annotations: map[string]string{
					annotations.AnnStorageClassName: sc.Name,
				},
			},
			Status: &vsv1.VolumeSnapshotStatus{
				ReadyToUse: ptr.To(true),
			},
		}

		vdSnapshot = &v1alpha2.VirtualDiskSnapshot{
			ObjectMeta: metav1.ObjectMeta{
				Name: "vd-snapshot",
				UID:  "11111111-1111-1111-1111-111111111111",
			},
			Spec: v1alpha2.VirtualDiskSnapshotSpec{},
			Status: v1alpha2.VirtualDiskSnapshotStatus{
				Phase:              v1alpha2.VirtualDiskSnapshotPhaseReady,
				VolumeSnapshotName: vs.Name,
			},
		}

		vd = &v1alpha2.VirtualDisk{
			ObjectMeta: metav1.ObjectMeta{
				Name:       "vd",
				Generation: 1,
				UID:        "22222222-2222-2222-2222-222222222222",
			},
			Spec: v1alpha2.VirtualDiskSpec{
				DataSource: &v1alpha2.VirtualDiskDataSource{
					Type: v1alpha2.DataSourceTypeObjectRef,
					ObjectRef: &v1alpha2.VirtualDiskObjectRef{
						Kind: v1alpha2.VirtualDiskObjectRefKindVirtualDiskSnapshot,
						Name: vdSnapshot.Name,
					},
				},
			},
			Status: v1alpha2.VirtualDiskStatus{
				Target: v1alpha2.DiskTarget{
					PersistentVolumeClaim: "test-pvc",
				},
			},
		}
	})

	Context("VirtualDisk has just been created", func() {
		It("must create PVC", func() {
			var pvcCreated bool

			vd.Status = v1alpha2.VirtualDiskStatus{
				Target: v1alpha2.DiskTarget{
					PersistentVolumeClaim: "test-pvc",
				},
			}
			client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(vdSnapshot, vs, sc).
				WithInterceptorFuncs(interceptor.Funcs{
					Create: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
						_, ok := obj.(*corev1.PersistentVolumeClaim)
						Expect(ok).To(BeTrue())

						pvcCreated = true

						return nil
					},
				}).Build()

			syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

			res, err := syncer.Sync(ctx, vd)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.IsZero()).To(BeTrue())

			Expect(pvcCreated).To(BeTrue())

			ExpectCondition(vd, metav1.ConditionFalse, vdcondition.Provisioning, true)
			Expect(vd.Status.SourceUID).ToNot(BeNil())
			Expect(*vd.Status.SourceUID).ToNot(BeEmpty())
			Expect(vd.Status.Phase).To(Equal(v1alpha2.DiskProvisioning))
			Expect(vd.Status.Target.PersistentVolumeClaim).NotTo(BeEmpty())
		})

		DescribeTable("sets PVC size",
			func(vdSize, originalSize, restoreSize, expectedSize string) {
				if vdSize != "" {
					vd.Spec.PersistentVolumeClaim.Size = ptr.To(resource.MustParse(vdSize))
				}

				if originalSize != "" {
					if vs.Annotations == nil {
						vs.Annotations = map[string]string{}
					}

					vs.Annotations[annotations.AnnVirtualDiskOriginalSize] = originalSize
				}

				if restoreSize != "" {
					vs.Status.RestoreSize = ptr.To(resource.MustParse(restoreSize))
				}

				client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(vdSnapshot, vs, sc).
					WithInterceptorFuncs(interceptor.Funcs{
						Create: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
							pvc, ok := obj.(*corev1.PersistentVolumeClaim)
							Expect(ok).To(BeTrue())

							actualSize := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
							Expect(actualSize.String()).To(Equal(expectedSize))

							return nil
						},
					}).Build()

				syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

				res, err := syncer.Sync(ctx, vd)
				Expect(err).ToNot(HaveOccurred())
				Expect(res.IsZero()).To(BeTrue())
			},
			Entry("from original size annotation when VD size is omitted", "", "20Gi", "10Gi", "20Gi"),
			Entry("from VD spec size when it is set", "30Gi", "20Gi", "10Gi", "30Gi"),
			Entry("from restore size when annotation and VD size are omitted", "", "", "10Gi", "10Gi"),
			Entry("grows to restore size when it exceeds the original size", "", "1534Mi", "2Gi", "2Gi"),
			Entry("grows an explicit VD size up to the restore size floor", "1Gi", "", "2Gi", "2Gi"),
		)
	})

	Context("VirtualDisk waits for the PVC to be Bound", func() {
		It("waits for the first consumer", func() {
			pvc.Status.Phase = corev1.ClaimPending
			sc.VolumeBindingMode = ptr.To(storagev1.VolumeBindingWaitForFirstConsumer)
			client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc, sc, vdSnapshot, vs).Build()

			syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

			res, err := syncer.Sync(ctx, vd)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.IsZero()).To(BeTrue())

			ExpectCondition(vd, metav1.ConditionFalse, vdcondition.WaitingForFirstConsumer, true)
			Expect(vd.Status.Phase).To(Equal(v1alpha2.DiskWaitForFirstConsumer))
		})

		It("is in provisioning", func() {
			pvc.Status.Phase = corev1.ClaimPending
			sc.VolumeBindingMode = ptr.To(storagev1.VolumeBindingImmediate)
			client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc, sc, vdSnapshot, vs).Build()

			syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

			res, err := syncer.Sync(ctx, vd)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.IsZero()).To(BeTrue())

			ExpectCondition(vd, metav1.ConditionFalse, vdcondition.Provisioning, true)
			Expect(vd.Status.Phase).To(Equal(v1alpha2.DiskProvisioning))
		})
	})

	Context("VirtualDiskSnapshot is deleted", func() {
		BeforeEach(func() {
			Expect(storagefoundationv1alpha1.AddToScheme(scheme)).To(Succeed())
		})

		It("is not ready before the restore is requested", func() {
			client := fake.NewClientBuilder().WithScheme(scheme).Build()

			syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

			err := syncer.Validate(ctx, vd)
			Expect(err).To(MatchError(NewVirtualDiskSnapshotNotReadyError(vdSnapshot.Name)))
		})

		It("stays valid after the restore is requested", func() {
			vd.Status.SourceUID = ptr.To(vdSnapshot.UID)
			client := fake.NewClientBuilder().WithScheme(scheme).Build()

			syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

			Expect(syncer.Validate(ctx, vd)).To(Succeed())
		})

		It("waits for the PVC to be Bound", func() {
			vd.Status.SourceUID = ptr.To(vdSnapshot.UID)
			pvc.Status.Phase = corev1.ClaimPending
			sc.VolumeBindingMode = ptr.To(storagev1.VolumeBindingImmediate)
			client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc, sc).Build()

			syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

			res, err := syncer.Sync(ctx, vd)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.IsZero()).To(BeTrue())

			ExpectCondition(vd, metav1.ConditionFalse, vdcondition.Provisioning, true)
			Expect(vd.Status.Phase).To(Equal(v1alpha2.DiskProvisioning))
		})

		It("waits for the PVC to be created", func() {
			vd.Status.SourceUID = ptr.To(vdSnapshot.UID)
			client := fake.NewClientBuilder().WithScheme(scheme).Build()

			syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

			res, err := syncer.Sync(ctx, vd)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.IsZero()).To(BeTrue())

			ExpectCondition(vd, metav1.ConditionFalse, vdcondition.Provisioning, true)
			Expect(vd.Status.Phase).To(Equal(v1alpha2.DiskProvisioning))
		})

		It("fails when the requested restore fails", func() {
			vd.Status.SourceUID = ptr.To(vdSnapshot.UID)
			vrr := &storagefoundationv1alpha1.VolumeRestoreRequest{
				ObjectMeta: metav1.ObjectMeta{
					Name:      vdsupplements.NewGenerator(vd).PersistentVolumeClaim().Name,
					Namespace: vd.Namespace,
				},
				Status: storagefoundationv1alpha1.VolumeRestoreRequestStatus{
					Conditions: []metav1.Condition{{
						Type:   storagefoundationv1alpha1.ConditionTypeReady,
						Status: metav1.ConditionFalse,
						Reason: storagefoundationv1alpha1.ConditionReasonInternalError,
					}},
				},
			}
			client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(vrr).Build()

			syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

			res, err := syncer.Sync(ctx, vd)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.IsZero()).To(BeTrue())

			ExpectCondition(vd, metav1.ConditionFalse, vdcondition.ProvisioningFailed, true)
			Expect(vd.Status.Phase).To(Equal(v1alpha2.DiskFailed))
		})
	})

	Context("VirtualDisk is ready", func() {
		It("checks that the VirtualDisk is ready", func() {
			pvc.Status.Phase = corev1.ClaimBound
			client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()

			syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

			res, err := syncer.Sync(ctx, vd)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.IsZero()).To(BeTrue())

			ExpectCondition(vd, metav1.ConditionTrue, vdcondition.Ready, false)
			ExpectStats(vd)
			Expect(vd.Status.Phase).To(Equal(v1alpha2.DiskReady))
		})
	})

	Context("VirtualDisk is lost", func() {
		BeforeEach(func() {
			vd.Status.Progress = "100%"
		})

		It("is lost when PVC is not found", func() {
			vd.Status.Target.PersistentVolumeClaim = pvc.Name
			vd.Status.Conditions = []metav1.Condition{
				{
					Type:   vdcondition.ReadyType.String(),
					Reason: vdcondition.Ready.String(),
					Status: metav1.ConditionTrue,
				},
			}
			client := fake.NewClientBuilder().WithScheme(scheme).WithObjects().Build()

			syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

			res, err := syncer.Sync(ctx, vd)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.IsZero()).To(BeTrue())

			ExpectCondition(vd, metav1.ConditionFalse, vdcondition.Lost, true)
			Expect(vd.Status.Phase).To(Equal(v1alpha2.DiskLost))
			Expect(vd.Status.Target.PersistentVolumeClaim).NotTo(BeEmpty())
		})

		It("is lost when PVC is lost as well", func() {
			pvc.Status.Phase = corev1.ClaimLost
			vd.Status.Target.PersistentVolumeClaim = pvc.Name
			client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()

			syncer := NewObjectRefVirtualDiskSnapshot(recorder, svc, testVDPVCService(client), client)

			res, err := syncer.Sync(ctx, vd)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.IsZero()).To(BeTrue())

			ExpectCondition(vd, metav1.ConditionFalse, vdcondition.Lost, true)
			Expect(vd.Status.Phase).To(Equal(v1alpha2.DiskLost))
			Expect(vd.Status.Target.PersistentVolumeClaim).NotTo(BeEmpty())
		})
	})
})

func ExpectStats(vd *v1alpha2.VirtualDisk) {
	Expect(vd.Status.Target.PersistentVolumeClaim).ToNot(BeEmpty())
	Expect(vd.Status.Capacity).ToNot(BeEmpty())
	Expect(vd.Status.Progress).ToNot(BeEmpty())
	Expect(vd.Status.Phase).ToNot(BeEmpty())
}

func ExpectCondition(vd *v1alpha2.VirtualDisk, status metav1.ConditionStatus, reason vdcondition.ReadyReason, msgExists bool) {
	ready, _ := conditions.GetCondition(vdcondition.Ready, vd.Status.Conditions)
	Expect(ready.Status).To(Equal(status))
	Expect(ready.Reason).To(Equal(reason.String()))
	Expect(ready.ObservedGeneration).To(Equal(vd.Generation))

	if msgExists {
		Expect(ready.Message).ToNot(BeEmpty())
	} else {
		Expect(ready.Message).To(BeEmpty())
	}
}

func testVDPVCService(c client.Client) *ctrlservice.PersistentVolumeClaimService {
	return ctrlservice.NewPersistentVolumeClaimService(c, nil, nil, ctrlservice.DiskImporterConfig{})
}
