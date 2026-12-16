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
	"errors"
	"fmt"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common"
	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/common/datasource"
	"github.com/deckhouse/virtualization-controller/pkg/common/object"
	podutil "github.com/deckhouse/virtualization-controller/pkg/common/pod"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/importer"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service"
	servicestat "github.com/deckhouse/virtualization-controller/pkg/controller/service/stat"
	"github.com/deckhouse/virtualization-controller/pkg/controller/supplements"
	"github.com/deckhouse/virtualization-controller/pkg/dvcr"
	"github.com/deckhouse/virtualization-controller/pkg/eventrecord"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vdcondition"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vicondition"
)

// Source deletion must not make an importer hold the disk PVC indefinitely.
const diskDeletionImportGracePeriod = 30 * time.Minute

// One registry request must not consume the entire grace period.
const diskImportRegistryCheckTimeout = 10 * time.Second

type ObjectRefVirtualDisk struct {
	importerService Importer
	bounderService  Bounder
	diskService     *service.DiskService
	statService     Stat
	imageChecker    dvcr.ImageChecker
	dvcrSettings    *dvcr.Settings
	client          client.Client
	recorder        eventrecord.EventRecorderLogger
}

func NewObjectRefVirtualDisk(
	recorder eventrecord.EventRecorderLogger,
	importerService Importer,
	bounderService Bounder,
	client client.Client,
	diskService *service.DiskService,
	dvcrSettings *dvcr.Settings,
	statService Stat,
) *ObjectRefVirtualDisk {
	return &ObjectRefVirtualDisk{
		importerService: importerService,
		bounderService:  bounderService,
		client:          client,
		recorder:        recorder,
		diskService:     diskService,
		statService:     statService,
		imageChecker:    dvcr.NewImageChecker(client, dvcrSettings),
		dvcrSettings:    dvcrSettings,
	}
}

func (ds ObjectRefVirtualDisk) StoreToDVCR(ctx context.Context, vi *v1alpha2.VirtualImage, cb *conditions.ConditionBuilder) (reconcile.Result, error) {
	log, ctx := logger.GetDataSourceContext(ctx, "objectref")

	supgen := supplements.NewGenerator(annotations.VIShortName, vi.Name, vi.Namespace, vi.UID)

	pod, err := ds.importerService.GetPod(ctx, supgen)
	if err != nil {
		return reconcile.Result{}, err
	}

	condition, _ := conditions.GetCondition(vicondition.ReadyType, vi.Status.Conditions)

	diskKey := types.NamespacedName{Name: vi.Spec.DataSource.ObjectRef.Name, Namespace: vi.Namespace}

	vdRef, err := object.FetchObject(ctx, diskKey, ds.client, &v1alpha2.VirtualDisk{})
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("fetch source VirtualDisk %s: %w", diskKey, err)
	}

	sourceReady, _ := conditions.GetCondition(vicondition.DatasourceReadyType, vi.Status.Conditions)

	sourceLost := vdRef == nil || object.IsTerminating(vdRef) ||
		(vi.Status.SourceUID != nil && vdRef.UID != *vi.Status.SourceUID)
	if vi.Status.Phase == v1alpha2.ImageLost {
		cb.Status(metav1.ConditionFalse).Reason(vicondition.ImageLost).Message(condition.Message)

		if sourceLost {
			return ds.cleanUpDVCRImporter(ctx, supgen)
		}

		return reconcile.Result{}, nil
	}

	if sourceLost && vi.Status.Phase == v1alpha2.ImageFailed && condition.Reason == vicondition.ProvisioningFailed.String() {
		cb.Status(metav1.ConditionFalse).Reason(vicondition.ProvisioningFailed).Message(condition.Message)

		return ds.cleanUpDVCRImporter(ctx, supgen)
	}

	if vi.Status.Phase == v1alpha2.ImageReady || IsImageProvisioningFinished(condition) {
		cb.Status(metav1.ConditionTrue).Reason(vicondition.Ready).Message("")

		if sourceLost {
			return ds.cleanUpDVCRImporter(ctx, supgen)
		}

		if err := ds.importerService.Unprotect(ctx, pod, supgen); err != nil {
			return reconcile.Result{}, err
		}

		return CleanUpSupplements(ctx, vi, ds)
	}

	var sourceDeletionDeadline time.Time

	if sourceLost {
		message := fmt.Sprintf("The image import did not complete because the source VirtualDisk %q is no longer available.", diskKey.Name)

		if pod == nil {
			if vi.Status.Phase == v1alpha2.ImageProvisioning || vi.Status.SourceUID != nil {
				return ds.failDVCRImport(ctx, vi, cb, supgen, message)
			}
		} else {
			// Anchor the grace period at the moment the source became unavailable,
			// not at the DatasourceReady condition's transition time. That condition
			// turns Ready well before the importer pod starts or the user deletes the
			// disk, so its timestamp would shorten the grace period for no reason.
			unavailableSince := pod.CreationTimestamp.Time
			if vdRef != nil && object.IsTerminating(vdRef) && vdRef.DeletionTimestamp != nil && vdRef.DeletionTimestamp.After(unavailableSince) {
				unavailableSince = vdRef.DeletionTimestamp.Time
			}

			sourceDeletionDeadline = unavailableSince.Add(diskDeletionImportGracePeriod)
			if !podutil.IsPodComplete(pod) && (pod.Status.Phase == corev1.PodFailed || object.IsTerminating(pod) || time.Until(sourceDeletionDeadline) <= 0) {
				return ds.failDVCRImport(ctx, vi, cb, supgen, message)
			}
		}
	}

	switch {
	case object.IsTerminating(pod):
		vi.Status.Phase = v1alpha2.ImagePending
		vi.Status.Progress = ""

		log.Info("Cleaning up...")
	case pod == nil:
		if sourceLost || vdRef.Status.Phase != v1alpha2.DiskReady ||
			sourceReady.Status != metav1.ConditionTrue || !conditions.IsLastUpdated(sourceReady, vi) {
			cb.Status(metav1.ConditionFalse).Reason(vicondition.DatasourceNotReady).Message("Datasource is not ready.")
			return reconcile.Result{}, nil
		}

		if vi.Status.Progress == "" {
			vi.Status.Progress = "0%"
		}

		vi.Status.Target.RegistryURL = ds.statService.GetDVCRImageName(pod)

		pvc := &corev1.PersistentVolumeClaim{}

		err := ds.client.Get(ctx, types.NamespacedName{Name: vdRef.Status.Target.PersistentVolumeClaim, Namespace: vdRef.Namespace}, pvc)
		if err != nil {
			return reconcile.Result{}, err
		}

		envSettings := ds.getEnvSettings(vi, supgen, pvc.Spec.VolumeMode)
		ownerRef := metav1.NewControllerRef(vi, vi.GroupVersionKind())
		podSettings := ds.importerService.GetPodSettingsWithPVC(ownerRef, supgen, vdRef.Status.Target.PersistentVolumeClaim, vdRef.Namespace)

		err = ds.importerService.StartWithPodSetting(ctx, envSettings, supgen, datasource.NewCABundleForVMI(vi.GetNamespace(), vi.Spec.DataSource), podSettings, service.WithSystemNodeToleration())
		switch {
		case err == nil:
			// OK.
		case common.ErrQuotaExceeded(err):
			ds.recorder.Event(vi, corev1.EventTypeWarning, v1alpha2.ReasonDataSourceQuotaExceeded, "DataSource quota exceed")
			return setQuotaExceededPhaseCondition(cb, &vi.Status.Phase, err, vi.CreationTimestamp), nil
		default:
			setPhaseConditionToFailed(cb, &vi.Status.Phase, fmt.Errorf("unexpected error: %w", err))
			return reconcile.Result{}, err
		}

		vi.Status.SourceUID = ptr.To(vdRef.UID)
		vi.Status.Phase = v1alpha2.ImageProvisioning
		cb.
			Status(metav1.ConditionFalse).
			Reason(vicondition.Provisioning).
			Message("Preparing to import the image.")

		log.Info("Create importer pod...", "progress", vi.Status.Progress, "pod.phase", "nil")

		return reconcile.Result{RequeueAfter: time.Second}, nil
	case podutil.IsPodComplete(pod):
		err = ds.statService.CheckPod(pod)
		if err != nil {
			vi.Status.Phase = v1alpha2.ImageFailed

			switch {
			case errors.Is(err, servicestat.ErrProvisioningFailed):
				if sourceLost {
					return ds.failDVCRImport(ctx, vi, cb, supgen, fmt.Sprintf("The image import failed after the source VirtualDisk %q became unavailable.", diskKey.Name))
				}

				ds.recorder.Event(vi, corev1.EventTypeWarning, v1alpha2.ReasonDataSourceDiskProvisioningFailed, "Disk provisioning failed")
				cb.
					Status(metav1.ConditionFalse).
					Reason(vicondition.ProvisioningFailed).
					Message(service.CapitalizeFirstLetter(err.Error() + "."))

				return reconcile.Result{}, nil
			default:
				return reconcile.Result{}, err
			}
		}

		registryURL := ds.statService.GetDVCRImageName(pod)
		if sourceLost {
			if registryURL == "" {
				return ds.failDVCRImport(ctx, vi, cb, supgen, "The imported image is not available in the cluster image storage.")
			}

			const unverifiedImage = "The cluster image storage did not confirm the imported image before the source disk deletion timeout."

			remaining := time.Until(sourceDeletionDeadline)
			if remaining <= 0 {
				return ds.failDVCRImport(ctx, vi, cb, supgen, unverifiedImage)
			}

			checkCtx, cancel := context.WithTimeout(ctx, min(remaining, diskImportRegistryCheckTimeout))
			exists, err := ds.imageChecker.CheckImageExists(checkCtx, registryURL)

			cancel()

			if err != nil {
				if time.Until(sourceDeletionDeadline) <= 0 {
					return ds.failDVCRImport(ctx, vi, cb, supgen, unverifiedImage)
				}

				cb.Status(metav1.ConditionFalse).Reason(vicondition.Provisioning).Message("Waiting for the cluster image storage to confirm the imported image.")

				return reconcile.Result{}, fmt.Errorf("verify the imported image: %w", err)
			}

			if !exists {
				return ds.failDVCRImport(ctx, vi, cb, supgen, "The imported image is not available in the cluster image storage.")
			}
		}

		cb.
			Status(metav1.ConditionTrue).
			Reason(vicondition.Ready).
			Message("")

		vi.Status.Phase = v1alpha2.ImageReady
		vi.Status.Size = ds.statService.GetSize(pod)
		vi.Status.CDROM = ds.statService.GetCDROM(pod)
		vi.Status.Format = ds.statService.GetFormat(pod)
		vi.Status.Progress = "100%"
		vi.Status.Target.RegistryURL = registryURL

		log.Info("Ready", "progress", vi.Status.Progress, "pod.phase", pod.Status.Phase)
		// Keep the successful importer until Ready has been saved.
	default:
		err = ds.statService.CheckPod(pod)
		if err != nil {
			vi.Status.Phase = v1alpha2.ImageFailed

			switch {
			case errors.Is(err, servicestat.ErrNotInitialized), errors.Is(err, servicestat.ErrNotScheduled):
				if sourceLost {
					vi.Status.Phase = v1alpha2.ImageProvisioning
					cb.Status(metav1.ConditionFalse).Reason(vicondition.Provisioning).Message("The image import has not completed.")

					return reconcile.Result{RequeueAfter: time.Second}, nil
				}

				cb.
					Status(metav1.ConditionFalse).
					Reason(vicondition.ProvisioningNotStarted).
					Message(service.CapitalizeFirstLetter(err.Error() + "."))

				return reconcile.Result{}, nil
			case errors.Is(err, servicestat.ErrProvisioningFailed):
				if sourceLost {
					return ds.failDVCRImport(ctx, vi, cb, supgen, fmt.Sprintf("The image import failed after the source VirtualDisk %q became unavailable.", diskKey.Name))
				}

				ds.recorder.Event(vi, corev1.EventTypeWarning, v1alpha2.ReasonDataSourceDiskProvisioningFailed, "Disk provisioning failed")
				cb.
					Status(metav1.ConditionFalse).
					Reason(vicondition.ProvisioningFailed).
					Message(service.CapitalizeFirstLetter(err.Error() + "."))

				return reconcile.Result{}, nil
			default:
				return reconcile.Result{}, err
			}
		}

		err = ds.importerService.Protect(ctx, pod, supgen)
		if err != nil {
			return reconcile.Result{}, err
		}

		cb.
			Status(metav1.ConditionFalse).
			Reason(vicondition.Provisioning).
			Message("The image is being imported.")

		vi.Status.Phase = v1alpha2.ImageProvisioning
		vi.Status.Progress = servicestat.CapProgressBelow(ds.statService.GetProgress(vi.GetUID(), pod, vi.Status.Progress), 100)
		vi.Status.Target.RegistryURL = ds.statService.GetDVCRImageName(pod)

		log.Info("Provisioning...", "progress", vi.Status.Progress, "pod.phase", pod.Status.Phase)
	}

	return reconcile.Result{RequeueAfter: time.Second}, nil
}

func (ds ObjectRefVirtualDisk) failDVCRImport(ctx context.Context, vi *v1alpha2.VirtualImage, cb *conditions.ConditionBuilder, supgen supplements.Generator, message string) (reconcile.Result, error) {
	vi.Status.Phase = v1alpha2.ImageFailed
	vi.Status.Progress = ""
	cb.Status(metav1.ConditionFalse).Reason(vicondition.ProvisioningFailed).Message(message)

	return ds.cleanUpDVCRImporter(ctx, supgen)
}

func (ds ObjectRefVirtualDisk) cleanUpDVCRImporter(ctx context.Context, supgen supplements.Generator) (reconcile.Result, error) {
	// The importer holds the source PVC even after it exits. Do not retain it.
	requeue, _, err := ds.importerService.CleanUpSupplements(ctx, supgen)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("clean up disk importer: %w", err)
	}

	if requeue {
		return reconcile.Result{RequeueAfter: time.Second}, nil
	}

	return reconcile.Result{}, nil
}

func (ds ObjectRefVirtualDisk) StoreToPVC(ctx context.Context, vi *v1alpha2.VirtualImage, vdRef *v1alpha2.VirtualDisk, cb *conditions.ConditionBuilder) (reconcile.Result, error) {
	log, ctx := logger.GetDataSourceContext(ctx, objectRefDataSource)

	supgen := supplements.NewGenerator(annotations.VIShortName, vi.Name, vi.Namespace, vi.UID)

	pvc, err := ds.diskService.GetPersistentVolumeClaim(ctx, supgen)
	if err != nil {
		return reconcile.Result{}, err
	}

	condition, _ := conditions.GetCondition(vicondition.ReadyType, vi.Status.Conditions)
	switch {
	case IsImageProvisioningFinished(condition):
		log.Info("Disk provisioning finished: clean up")

		setPhaseConditionForFinishedImage(pvc, cb, &vi.Status.Phase, supgen)

		err = ds.diskService.Unprotect(ctx, supgen)
		if err != nil {
			return reconcile.Result{}, err
		}

		return CleanUpSupplements(ctx, vi, ds)
	case object.AnyTerminating(pvc):
		log.Info("Waiting for supplements to be terminated")
	default:
		ds.recorder.Event(
			vi,
			corev1.EventTypeNormal,
			v1alpha2.ReasonDataSourceSyncStarted,
			"The ObjectRef DataSource import has started",
		)

		if vi.Status.Progress == "" {
			vi.Status.Progress = "0%"
		}

		vi.Status.SourceUID = ptr.To(vdRef.GetUID())

		source := service.NewPVCPVCImportSource(vdRef.Status.Target.PersistentVolumeClaim, vdRef.Namespace)

		var size resource.Quantity

		size, err = resource.ParseQuantity(vdRef.Status.Capacity)
		if err != nil {
			return reconcile.Result{}, err
		}

		// A same-CSI PVC source is provisioned via a smart clone (no importer pod).
		// On a WaitForFirstConsumer storage class the target PVC needs a consumer to
		// bind; create a bounder pod to trigger it, since a VirtualImage never gets a
		// VirtualMachine consumer of its own.
		if err = ds.ensureBounder(ctx, vi, pvc, supgen); err != nil {
			return reconcile.Result{}, err
		}

		return reconcilePVCImportFromReadySource(ctx, vi, pvc, source, size, cb, supgen, ds.statService, ds.diskService, func() {
			ds.recorder.Event(vi, corev1.EventTypeNormal, v1alpha2.ReasonDataSourceSyncCompleted, "The ObjectRef DataSource import has completed")

			q, err := resource.ParseQuantity(vdRef.Status.Capacity)
			if err != nil {
				return
			}

			intQ, ok := q.AsInt64()
			if !ok {
				return
			}

			vi.Status.Size = v1alpha2.ImageStatusSize{
				Stored:        vdRef.Status.Capacity,
				StoredBytes:   strconv.FormatInt(intQ, 10),
				Unpacked:      vdRef.Status.Capacity,
				UnpackedBytes: strconv.FormatInt(intQ, 10),
			}
		})
	}

	return reconcile.Result{RequeueAfter: time.Second}, nil
}

func (ds ObjectRefVirtualDisk) CleanUpSupplements(ctx context.Context, vi *v1alpha2.VirtualImage) (reconcile.Result, error) {
	supgen := supplements.NewGenerator(annotations.VIShortName, vi.Name, vi.Namespace, vi.UID)

	importerRequeue, importerReason, err := ds.importerService.CleanUpSupplements(ctx, supgen)
	if err != nil {
		return reconcile.Result{}, err
	}

	bounderRequeue, bounderReason, err := ds.bounderService.CleanUpSupplements(ctx, supgen)
	if err != nil {
		return reconcile.Result{}, err
	}

	diskRequeue, diskReason, err := ds.diskService.CleanUpSupplements(ctx, supgen)
	if err != nil {
		return reconcile.Result{}, err
	}

	if reason := service.MergeCleanUpReasons(importerReason, bounderReason, diskReason); reason != "" || importerRequeue || bounderRequeue || diskRequeue {
		return reconcile.Result{RequeueAfter: time.Second}, nil
	} else {
		return reconcile.Result{}, nil
	}
}

// ensureBounder creates a bounder pod when the target PVC is a smart clone on a
// WaitForFirstConsumer storage class, so its provisioning is triggered. The
// bounder pod is quota-excluded and owned by the target, and is removed by
// CleanUpSupplements once the image is Ready.
func (ds ObjectRefVirtualDisk) ensureBounder(ctx context.Context, vi *v1alpha2.VirtualImage, pvc *corev1.PersistentVolumeClaim, supgen supplements.Generator) error {
	need, err := needBounderForClone(ctx, ds.client, pvc)
	if err != nil || !need {
		return err
	}

	ownerRef := metav1.NewControllerRef(vi, vi.GroupVersionKind())

	return ds.bounderService.Start(ctx, ownerRef, supgen, service.WithSystemNodeToleration())
}

func (ds ObjectRefVirtualDisk) CleanUp(ctx context.Context, vi *v1alpha2.VirtualImage) (requeue bool, reason string, err error) {
	supgen := supplements.NewGenerator(annotations.VIShortName, vi.Name, vi.Namespace, vi.UID)

	importerRequeue, importerReason, err := ds.importerService.CleanUp(ctx, supgen)
	if err != nil {
		return false, "", err
	}

	bounderRequeue, bounderReason, err := ds.bounderService.CleanUp(ctx, supgen)
	if err != nil {
		return false, "", err
	}

	diskRequeue, diskReason, err := ds.diskService.CleanUp(ctx, supgen)
	if err != nil {
		return false, "", err
	}

	return importerRequeue || bounderRequeue || diskRequeue, service.MergeCleanUpReasons(importerReason, bounderReason, diskReason), nil
}

func (ds ObjectRefVirtualDisk) getEnvSettings(vi *v1alpha2.VirtualImage, sup supplements.Generator, volumeMode *corev1.PersistentVolumeMode) *importer.Settings {
	var settings importer.Settings

	if volumeMode != nil && *volumeMode == corev1.PersistentVolumeBlock {
		importer.ApplyBlockDeviceSourceSettings(&settings)
	} else {
		importer.ApplyFilesystemSourceSettings(&settings)
	}

	importer.ApplyDVCRDestinationSettings(
		&settings,
		ds.dvcrSettings,
		sup,
		ds.dvcrSettings.RegistryImageForVI(vi),
	)

	return &settings
}

func (ds ObjectRefVirtualDisk) Validate(ctx context.Context, vi *v1alpha2.VirtualImage) error {
	if vi.Spec.DataSource.ObjectRef == nil || vi.Spec.DataSource.ObjectRef.Kind != v1alpha2.VirtualImageObjectRefKindVirtualDisk {
		return fmt.Errorf("not a %s data source", v1alpha2.VirtualImageObjectRefKindVirtualDisk)
	}

	vd, err := object.FetchObject(ctx, types.NamespacedName{Name: vi.Spec.DataSource.ObjectRef.Name, Namespace: vi.Namespace}, ds.client, &v1alpha2.VirtualDisk{})
	if err != nil {
		return err
	}

	if vd == nil || vd.Status.Phase != v1alpha2.DiskReady {
		return NewVirtualDiskNotReadyError(vi.Spec.DataSource.ObjectRef.Name)
	}

	if vi.Status.Phase != v1alpha2.ImageReady {
		inUseCondition, _ := conditions.GetCondition(vdcondition.InUseType, vd.Status.Conditions)
		if inUseCondition.Status != metav1.ConditionTrue || !conditions.IsLastUpdated(inUseCondition, vd) {
			return NewVirtualDiskNotReadyForUseError(vd.Name)
		}

		switch inUseCondition.Reason {
		case vdcondition.UsedForImageCreation.String():
			return nil
		case vdcondition.AttachedToVirtualMachine.String():
			return NewVirtualDiskAttachedToVirtualMachineError(vd.Name)
		default:
			return NewVirtualDiskNotReadyForUseError(vd.Name)
		}
	}

	return nil
}
