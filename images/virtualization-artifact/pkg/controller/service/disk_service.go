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

package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	vsv1 "github.com/kubernetes-csi/external-snapshotter/client/v6/apis/volumesnapshot/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	storagev1alpha1 "github.com/deckhouse/virtualization-controller/pkg/apis/storage/v1alpha1"
	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	networkpolicy "github.com/deckhouse/virtualization-controller/pkg/common/network_policy"
	"github.com/deckhouse/virtualization-controller/pkg/common/object"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service/volumemode"
	"github.com/deckhouse/virtualization-controller/pkg/controller/supplements"
	"github.com/deckhouse/virtualization-controller/pkg/dvcr"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

type DiskService struct {
	client         client.Client
	dvcrSettings   *dvcr.Settings
	protection     *ProtectionService
	controllerName string
	pvc            *PersistentVolumeClaimService

	volumeAndAccessModesGetter volumemode.VolumeAndAccessModesGetter
}

type DiskImporterConfig struct {
	Image                string
	ResourceRequirements corev1.ResourceRequirements
	PullPolicy           string
	Verbose              string
}

func NewDiskService(
	client client.Client,
	dvcrSettings *dvcr.Settings,
	protection *ProtectionService,
	controllerName string,
	diskImporterConfig ...DiskImporterConfig,
) *DiskService {
	var cfg DiskImporterConfig
	if len(diskImporterConfig) > 0 {
		cfg = diskImporterConfig[0]
	}

	return &DiskService{
		client:                     client,
		dvcrSettings:               dvcrSettings,
		protection:                 protection,
		controllerName:             controllerName,
		pvc:                        NewPersistentVolumeClaimService(client, dvcrSettings, protection, cfg),
		volumeAndAccessModesGetter: volumemode.NewVolumeAndAccessModesGetter(client, nil),
	}
}

func (s DiskService) Client() client.Client {
	return s.client
}

// PersistentVolumeClaim returns the PersistentVolumeClaimService that this
// DiskService delegates target-PVC creation and import orchestration to.
// Steps and data sources should call PersistentVolumeClaim().Import to drive
// a target PVC towards Bound + populated state instead of orchestrating
// scratch PVCs / pvc-importer pods themselves.
func (s DiskService) PersistentVolumeClaim() *PersistentVolumeClaimService {
	return s.pvc
}

func (s DiskService) GetVolumeAndAccessModes(ctx context.Context, sc *storagev1.StorageClass) (corev1.PersistentVolumeMode, corev1.PersistentVolumeAccessMode, error) {
	return s.volumeAndAccessModesGetter.GetVolumeAndAccessModes(ctx, sc)
}

// GetPVCImporterPod returns the pod that writes into the prime PVC, or nil when
// it has not been created yet. Host-assigned PVC-to-PVC clones use the
// pvc-target-importer pod; DVCR imports keep the legacy pvc-importer name.
func (s DiskService) GetPVCImporterPod(ctx context.Context, sup supplements.Generator) (*corev1.Pod, error) {
	pod, err := object.FetchObject(ctx, sup.PVCTargetImporterPod(), s.client, &corev1.Pod{})
	if err != nil || pod != nil {
		return pod, err
	}

	return object.FetchObject(ctx, sup.PVCImporterPod(), s.client, &corev1.Pod{})
}

func (s DiskService) CheckProvisioning(ctx context.Context, pvc *corev1.PersistentVolumeClaim) error {
	if pvc == nil || pvc.Status.Phase == corev1.ClaimBound {
		return nil
	}

	podName, ok := pvc.Annotations[annotations.AnnProvisionerName]

	if !ok || podName == "" {
		podName, ok = pvc.Annotations[annotations.AnnProvisionerNameLegacy]
	}

	if !ok || podName == "" {
		return nil
	}

	pod, err := object.FetchObject(ctx, types.NamespacedName{Name: podName, Namespace: pvc.Namespace}, s.client, &corev1.Pod{})
	if err != nil {
		return fmt.Errorf("failed to fetch pvc provisioner %s: %w", podName, err)
	}

	if pod == nil {
		return nil
	}

	scheduled, _ := conditions.GetPodCondition(corev1.PodScheduled, pod.Status.Conditions)
	if scheduled.Status == corev1.ConditionFalse && scheduled.Reason == corev1.PodReasonUnschedulable {
		return ErrProvisionerUnschedulable
	}

	return nil
}

func (s DiskService) CreatePersistentVolumeClaim(ctx context.Context, pvc *corev1.PersistentVolumeClaim) error {
	err := s.client.Create(ctx, pvc)
	if err != nil && !k8serrors.IsAlreadyExists(err) {
		return err
	}

	return nil
}

func (s DiskService) CleanUp(ctx context.Context, sup supplements.Generator) (requeue bool, reason string, err error) {
	subResourcesRequeue, subResourcesReason, err := s.CleanUpSupplements(ctx, sup)
	if err != nil {
		return false, "", err
	}

	pvc, err := s.GetPersistentVolumeClaim(ctx, sup)
	if err != nil {
		return false, "", err
	}

	// A claim that no longer names the owner in its owner references is not the disk's to delete.
	if pvc != nil && isOwnedBy(pvc, sup.UID()) {
		reason = CleanUpReasonForObject(CleanUpRolePersistentVolumeClaim, pvc)

		err = s.protection.RemoveProtection(ctx, pvc)
		if err != nil {
			return false, "", err
		}

		err = s.client.Delete(ctx, pvc)
		if err != nil && !k8serrors.IsNotFound(err) {
			return false, "", err
		}
	}

	return reason != "" || subResourcesRequeue, MergeCleanUpReasons(reason, subResourcesReason), nil
}

func (s DiskService) CleanUpSupplements(ctx context.Context, sup supplements.Generator) (requeue bool, reason string, err error) {
	target := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      sup.PersistentVolumeClaim().Name,
			Namespace: sup.PersistentVolumeClaim().Namespace,
		},
	}

	importSupplementsDeleted, err := s.pvc.Cleanup(ctx, sup, target)
	if err != nil {
		return false, "", fmt.Errorf("delete pvc import supplements: %w", err)
	}

	networkPolicy, err := networkpolicy.GetNetworkPolicy(ctx, s.client, sup.LegacyCommonResourceName(), sup)
	if err != nil {
		return false, "", err
	}

	var networkPolicyReason string
	if networkPolicy != nil {
		networkPolicyReason = CleanUpReasonForObject(CleanUpRoleNetworkPolicy, networkPolicy)

		err = s.protection.RemoveProtection(ctx, networkPolicy)
		if err != nil {
			return false, "", fmt.Errorf("remove protection from network policy: %w", err)
		}

		err = s.client.Delete(ctx, networkPolicy)
		if err != nil && !k8serrors.IsNotFound(err) {
			return false, "", fmt.Errorf("delete network policy: %w", err)
		}
	}

	return importSupplementsDeleted || networkPolicy != nil, networkPolicyReason, nil
}

func (s DiskService) Unprotect(_ context.Context, _ supplements.Generator) error {
	return nil
}

func (s DiskService) Resize(ctx context.Context, pvc *corev1.PersistentVolumeClaim, newSize resource.Quantity) error {
	if pvc == nil {
		return errors.New("got nil pvc")
	}

	curSize := pvc.Spec.Resources.Requests[corev1.ResourceStorage]

	// newSize <= curSize
	if newSize.Cmp(curSize) != 1 {
		return fmt.Errorf("new pvc %s/%s size %s is too low: should be > %s", pvc.Namespace, pvc.Name, newSize.String(), curSize.String())
	}

	pvc.Spec.Resources.Requests[corev1.ResourceStorage] = newSize

	err := s.client.Update(ctx, pvc)
	if err != nil {
		return fmt.Errorf("failed to increase size for pvc %s/%s from %s to %s : %w", pvc.Namespace, pvc.Name, curSize.String(), newSize.String(), err)
	}

	return nil
}

func (s DiskService) GetCapacity(pvc *corev1.PersistentVolumeClaim) string {
	if pvc != nil && pvc.Status.Phase == corev1.ClaimBound {
		return ptr.To(pvc.Status.Capacity[corev1.ResourceStorage]).String()
	}

	return ""
}

func (s DiskService) GetStorageProfile(ctx context.Context, name string) (*storagev1alpha1.StorageProfile, error) {
	return object.FetchObject(ctx, types.NamespacedName{Name: name}, s.client, &storagev1alpha1.StorageProfile{})
}

func (s DiskService) GetStorageClass(ctx context.Context, scName string) (*storagev1.StorageClass, error) {
	return object.FetchObject(ctx, types.NamespacedName{Name: scName}, s.client, &storagev1.StorageClass{})
}

func (s DiskService) GetPersistentVolumeClaim(ctx context.Context, sup supplements.Generator) (*corev1.PersistentVolumeClaim, error) {
	return supplements.FetchSupplement(ctx, s.client, sup, supplements.SupplementPVC, &corev1.PersistentVolumeClaim{})
}

func (s DiskService) GetVolumeSnapshot(ctx context.Context, name, namespace string) (*vsv1.VolumeSnapshot, error) {
	return object.FetchObject(ctx, types.NamespacedName{Name: name, Namespace: namespace}, s.client, &vsv1.VolumeSnapshot{})
}

func (s DiskService) GetVirtualImage(ctx context.Context, name, namespace string) (*v1alpha2.VirtualImage, error) {
	return object.FetchObject(ctx, types.NamespacedName{Name: name, Namespace: namespace}, s.client, &v1alpha2.VirtualImage{})
}

func (s DiskService) GetClusterVirtualImage(ctx context.Context, name string) (*v1alpha2.ClusterVirtualImage, error) {
	return object.FetchObject(ctx, types.NamespacedName{Name: name}, s.client, &v1alpha2.ClusterVirtualImage{})
}

func (s DiskService) ListVirtualDiskSnapshots(ctx context.Context, namespace string) ([]v1alpha2.VirtualDiskSnapshot, error) {
	var vdSnapshots v1alpha2.VirtualDiskSnapshotList

	err := s.client.List(ctx, &vdSnapshots, &client.ListOptions{
		Namespace: namespace,
	})
	if err != nil {
		return nil, err
	}

	return vdSnapshots.Items, nil
}

func (s DiskService) GetVirtualDiskSnapshot(ctx context.Context, name, namespace string) (*v1alpha2.VirtualDiskSnapshot, error) {
	return object.FetchObject(ctx, types.NamespacedName{Name: name, Namespace: namespace}, s.client, &v1alpha2.VirtualDiskSnapshot{})
}

var ErrInsufficientPVCSize = errors.New("the specified pvc size is insufficient")

// DefaultAlignBlockSize is the alignment used for image-derived volume sizes.
// It mirrors CDI's util.DefaultAlignBlockSize (1 MiB), a multiple of all known
// hardware block sizes (512/4k/8k/32k/64k).
const DefaultAlignBlockSize int64 = 1024 * 1024

// alignUpToBlockSize rounds size up to the next multiple of DefaultAlignBlockSize.
//
// qemu-img convert aligns the produced image's virtual size up to a block
// boundary, so the converted image can end up slightly larger than the raw size
// reported for the source. Sizing the target volume from the unaligned size can
// therefore leave it a few bytes too small and make the importer fail with
// "virtual image size ... is larger than the reported available storage". CDI
// solves this by aligning the required space the same way (see
// GetRequiredSpace), and we mirror it here.
func alignUpToBlockSize(size int64) int64 {
	if size <= 0 {
		return size
	}

	blocks := (size + DefaultAlignBlockSize - 1) / DefaultAlignBlockSize

	return blocks * DefaultAlignBlockSize
}

func GetValidatedPVCSize(pvcSize *resource.Quantity, requiredSize resource.Quantity) (resource.Quantity, error) {
	if requiredSize.IsZero() {
		return resource.Quantity{}, errors.New("got zero size from data source, please report a bug")
	}

	// Align the image-derived required size up to the block boundary to absorb
	// the size growth that qemu-img convert introduces during provisioning. Keep
	// the original quantity untouched when it is already aligned to preserve its
	// representation.
	if aligned := alignUpToBlockSize(requiredSize.Value()); aligned != requiredSize.Value() {
		requiredSize = *resource.NewQuantity(aligned, resource.BinarySI)
	}

	if pvcSize == nil {
		return requiredSize, nil
	}

	if pvcSize.IsZero() {
		return resource.Quantity{}, errors.New("cannot create disk with zero pvc size")
	}

	switch pvcSize.Cmp(requiredSize) {
	case -1:
		specPart := strconv.FormatUint(uint64(pvcSize.Value()), 10)
		if specPart != pvcSize.String() {
			specPart += fmt.Sprintf(" (%s)", pvcSize.String())
		}

		return resource.Quantity{}, fmt.Errorf("%w: %s < %d", ErrInsufficientPVCSize, specPart, requiredSize.Value())
	case 1:
		return *pvcSize, nil
	default:
		return requiredSize, nil
	}
}

func isOwnedBy(obj client.Object, uid types.UID) bool {
	for _, ref := range obj.GetOwnerReferences() {
		if ref.UID == uid {
			return true
		}
	}

	return false
}
