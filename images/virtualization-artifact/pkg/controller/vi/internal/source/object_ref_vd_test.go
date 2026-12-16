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

package source

import (
	"context"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	servicestat "github.com/deckhouse/virtualization-controller/pkg/controller/service/stat"
	"github.com/deckhouse/virtualization-controller/pkg/controller/supplements"
	"github.com/deckhouse/virtualization-controller/pkg/dvcr"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vicondition"
)

var _ = Describe("Importing a VirtualDisk to the registry after source deletion", func() {
	const registryURL = "dvcr.example/vi/test/image:uid"

	type variation struct {
		sourceAbsent    bool
		sourceRecreated bool
		sourceUnready   bool
		registryError   error
		missingURL      bool
		cleanupError    error
	}

	DescribeTable("reconciles the existing importer without requiring a ready source",
		func(ctx SpecContext, podPhase corev1.PodPhase, initialPhase v1alpha2.ImagePhase, sourceAge time.Duration, registryHasImage bool, wantPhase v1alpha2.ImagePhase, wantReason string, wantCleanup bool, variations ...variation) {
			var inputs variation
			if len(variations) != 0 {
				inputs = variations[0]
			}

			sourceUID := types.UID("source-uid")

			scheme := runtime.NewScheme()
			Expect(v1alpha2.AddToScheme(scheme)).To(Succeed())
			disk := &v1alpha2.VirtualDisk{ObjectMeta: metav1.ObjectMeta{
				Name: "source", Namespace: "test", UID: sourceUID, Finalizers: []string{"test"},
				DeletionTimestamp: ptr.To(metav1.NewTime(time.Now().Add(-sourceAge))),
			}}
			vi := &v1alpha2.VirtualImage{
				ObjectMeta: metav1.ObjectMeta{Name: "image", Namespace: disk.Namespace, Generation: 1},
				Spec: v1alpha2.VirtualImageSpec{DataSource: v1alpha2.VirtualImageDataSource{
					Type:      v1alpha2.DataSourceTypeObjectRef,
					ObjectRef: &v1alpha2.VirtualImageObjectRef{Kind: v1alpha2.VirtualDiskKind, Name: disk.Name},
				}},
				Status: v1alpha2.VirtualImageStatus{Phase: initialPhase},
			}

			if initialPhase == v1alpha2.ImageLost {
				vi.Status.Conditions = []metav1.Condition{{
					Type: vicondition.ReadyType.String(), Status: metav1.ConditionFalse,
					Reason: vicondition.ImageLost.String(), Message: "Image data is no longer available.",
				}}
			}

			clientBuilder := fake.NewClientBuilder().WithScheme(scheme)

			switch {
			case inputs.sourceAbsent:
			case inputs.sourceRecreated:
				vi.Status.SourceUID = ptr.To(sourceUID)
				disk.UID = "replacement-uid"
				disk.DeletionTimestamp = nil
				disk.Status.Phase = v1alpha2.DiskReady
				vi.Status.Conditions = []metav1.Condition{
					{Type: vicondition.DatasourceReadyType.String(), Status: metav1.ConditionTrue, ObservedGeneration: vi.Generation, LastTransitionTime: metav1.Now()},
				}

				clientBuilder.WithObjects(disk)
			case inputs.sourceUnready:
				disk.DeletionTimestamp = nil
				disk.Status.Phase = v1alpha2.DiskPending
				clientBuilder.WithObjects(disk)
			default:
				clientBuilder.WithObjects(disk)
			}

			var pod *corev1.Pod
			if podPhase != "" {
				pod = &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(time.Now().Add(-sourceAge))},
					Status:     corev1.PodStatus{Phase: podPhase},
				}
			}

			cleanupAttempts := 0
			importer := &ImporterMock{
				GetPodFunc:  func(context.Context, supplements.Generator) (*corev1.Pod, error) { return pod, nil },
				ProtectFunc: func(context.Context, *corev1.Pod, supplements.Generator) error { return nil },
				CleanUpSupplementsFunc: func(context.Context, supplements.Generator) (bool, string, error) {
					cleanupAttempts++
					if cleanupAttempts == 1 && inputs.cleanupError != nil {
						return false, "", inputs.cleanupError
					}

					return pod != nil, "", nil
				},
			}
			checker := &dvcr.ImageCheckerMock{CheckImageExistsFunc: func(ctx context.Context, imageURL string) (bool, error) {
				Expect(imageURL).To(Equal(registryURL))

				deadline, hasDeadline := ctx.Deadline()
				Expect(hasDeadline).To(BeTrue(), "registry requests must have a deadline")
				Expect(time.Until(deadline)).To(BeNumerically("<=", diskImportRegistryCheckTimeout))

				return registryHasImage, inputs.registryError
			}}
			ds := ObjectRefVirtualDisk{
				client:          clientBuilder.Build(),
				importerService: importer,
				imageChecker:    checker,
				statService: &StatMock{
					CheckPodFunc: func(*corev1.Pod) error { return nil },
					GetDVCRImageNameFunc: func(*corev1.Pod) string {
						if inputs.missingURL {
							return ""
						}

						return registryURL
					},
					GetSizeFunc:     func(*corev1.Pod) v1alpha2.ImageStatusSize { return v1alpha2.ImageStatusSize{} },
					GetCDROMFunc:    func(*corev1.Pod) bool { return false },
					GetFormatFunc:   func(*corev1.Pod) string { return "raw" },
					GetProgressFunc: func(types.UID, *corev1.Pod, string, ...servicestat.GetProgressOption) string { return "25%" },
				},
			}
			cb := conditions.NewConditionBuilder(vicondition.ReadyType).Generation(vi.Generation)
			result, err := ds.StoreToDVCR(ctx, vi, cb)
			Expect(vi.Status.Phase).To(Equal(wantPhase))
			Expect(importer.StartWithPodSettingCalls()).To(BeEmpty(), "must not start another importer")
			Expect(len(importer.CleanUpSupplementsCalls()) > 0).To(Equal(wantCleanup))

			if inputs.cleanupError != nil {
				Expect(err).To(MatchError(inputs.cleanupError))
				conditions.SetCondition(cb, &vi.Status.Conditions)
				failed, _ := conditions.GetCondition(vicondition.ReadyType, vi.Status.Conditions)
				pod.Status.Phase = corev1.PodSucceeded
				pod.DeletionTimestamp = ptr.To(metav1.Now())
				cb = conditions.NewConditionBuilder(vicondition.ReadyType).Generation(vi.Generation)
				result, err = ds.StoreToDVCR(ctx, vi, cb)
				Expect(err).NotTo(HaveOccurred())
				Expect(importer.CleanUpSupplementsCalls()).To(HaveLen(2))
				Expect(checker.CheckImageExistsCalls()).To(BeEmpty(), "must not reconsider an import that failed")
				Expect(vi.Status.Phase).To(Equal(v1alpha2.ImageFailed))
				Expect(cb.Condition().Message).To(Equal(failed.Message))
			}

			if inputs.registryError != nil && wantPhase == v1alpha2.ImageProvisioning {
				Expect(err).To(MatchError(inputs.registryError), "must retry a registry failure before the deadline")
				Expect(cb.Condition().Reason).To(Equal(vicondition.Provisioning.String()))

				return
			}

			Expect(err).NotTo(HaveOccurred())

			if inputs.missingURL {
				Expect(checker.CheckImageExistsCalls()).To(BeEmpty(), "must not check a registry URL that the importer did not report")
			}

			conditions.SetCondition(cb, &vi.Status.Conditions)
			ready, found := conditions.GetCondition(vicondition.ReadyType, vi.Status.Conditions)
			Expect(found).To(BeTrue())
			Expect(ready.Reason).To(Equal(wantReason))

			if pod != nil {
				Expect(result.RequeueAfter).To(BeNumerically(">", 0))
			}
		},
		Entry("lets a running importer finish", corev1.PodRunning, v1alpha2.ImageProvisioning, time.Second, false, v1alpha2.ImageProvisioning, "Provisioning", false),
		Entry("records the upload result before releasing the source PVC", corev1.PodSucceeded, v1alpha2.ImageProvisioning, time.Second, true, v1alpha2.ImageReady, "Ready", false),
		Entry("does not mark a missing registry image ready", corev1.PodSucceeded, v1alpha2.ImageProvisioning, time.Second, false, v1alpha2.ImageFailed, "ProvisioningFailed", true),
		Entry("cleans up a failed importer", corev1.PodFailed, v1alpha2.ImageProvisioning, time.Second, false, v1alpha2.ImageFailed, "ProvisioningFailed", true),
		Entry("cancels the import when the deletion grace period expires", corev1.PodRunning, v1alpha2.ImageProvisioning, diskDeletionImportGracePeriod+time.Minute, false, v1alpha2.ImageFailed, "ProvisioningFailed", true),
		Entry("does not start an importer with a deleting source", corev1.PodPhase(""), v1alpha2.ImagePending, time.Second, false, v1alpha2.ImagePending, "DatasourceNotReady", false),
		Entry("preserves a ready image and releases the source PVC", corev1.PodSucceeded, v1alpha2.ImageReady, time.Second, true, v1alpha2.ImageReady, "Ready", true),
		Entry("salvages a completed upload after the source disappears", corev1.PodSucceeded, v1alpha2.ImageProvisioning, time.Second, true, v1alpha2.ImageReady, "Ready", false, variation{sourceAbsent: true}),
		Entry("falls back to the importer's age if the source disappears", corev1.PodRunning, v1alpha2.ImageProvisioning, diskDeletionImportGracePeriod+time.Minute, false, v1alpha2.ImageFailed, "ProvisioningFailed", true, variation{sourceAbsent: true}),
		Entry("fails if a started import loses both the source and importer", corev1.PodPhase(""), v1alpha2.ImageProvisioning, time.Second, false, v1alpha2.ImageFailed, "ProvisioningFailed", true, variation{sourceAbsent: true}),
		Entry("does not substitute a different disk with the same name", corev1.PodPhase(""), v1alpha2.ImageProvisioning, time.Second, false, v1alpha2.ImageFailed, "ProvisioningFailed", true, variation{sourceRecreated: true}),
		Entry("continues reading the original PVC after a disk with the same name appears", corev1.PodRunning, v1alpha2.ImageProvisioning, time.Second, false, v1alpha2.ImageProvisioning, "Provisioning", false, variation{sourceRecreated: true}),
		Entry("keeps the original import result even if the replacement disk is ready", corev1.PodSucceeded, v1alpha2.ImageProvisioning, time.Second, true, v1alpha2.ImageReady, "Ready", false, variation{sourceRecreated: true}),
		Entry("retains an in-flight import during a temporary source failure", corev1.PodRunning, v1alpha2.ImageProvisioning, diskDeletionImportGracePeriod+time.Minute, false, v1alpha2.ImageProvisioning, "Provisioning", false, variation{sourceUnready: true}),
		Entry("does not start an import while the source is unready", corev1.PodPhase(""), v1alpha2.ImagePending, time.Second, false, v1alpha2.ImagePending, "DatasourceNotReady", false, variation{sourceUnready: true}),
		Entry("does not accept an upload without a registry URL", corev1.PodSucceeded, v1alpha2.ImageProvisioning, time.Second, true, v1alpha2.ImageFailed, "ProvisioningFailed", true, variation{missingURL: true}),
		Entry("retains the completed importer while the registry is unreachable", corev1.PodSucceeded, v1alpha2.ImageProvisioning, time.Second, false, v1alpha2.ImageProvisioning, "", false, variation{registryError: errors.New("registry unavailable")}),
		Entry("releases a completed import if registry verification cannot finish by the deadline", corev1.PodSucceeded, v1alpha2.ImageProvisioning, diskDeletionImportGracePeriod+time.Minute, false, v1alpha2.ImageFailed, "ProvisioningFailed", true, variation{registryError: errors.New("registry unavailable")}),
		Entry("preserves the timeout failure when the importer succeeds during cleanup", corev1.PodRunning, v1alpha2.ImageProvisioning, diskDeletionImportGracePeriod+time.Minute, true, v1alpha2.ImageFailed, "ProvisioningFailed", true, variation{cleanupError: errors.New("pod deletion unavailable")}),
		Entry("releases the source PVC after the image becomes lost", corev1.PodSucceeded, v1alpha2.ImageLost, time.Second, false, v1alpha2.ImageLost, "ImageLost", true),
	)
})
