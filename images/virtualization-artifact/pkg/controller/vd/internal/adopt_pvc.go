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

package internal

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/controller/reconciler"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vdcondition"
)

// AdoptPVCHandler transfers an unused claim without provisioning or modifying its data.
type AdoptPVCHandler struct {
	client client.Client
	reader client.Reader
}

func NewAdoptPVCHandler(c client.Client, r client.Reader) *AdoptPVCHandler {
	return &AdoptPVCHandler{client: c, reader: r}
}

func (h *AdoptPVCHandler) Handle(ctx context.Context, vd *v1alpha2.VirtualDisk) (reconcile.Result, error) {
	name, requested := vd.Annotations[annotations.AnnAdoptPVC]
	if !requested || vd.Status.Target.PersistentVolumeClaim != "" || vd.DeletionTimestamp != nil {
		return reconcile.Result{}, nil
	}

	if name == "" || vd.Spec.DataSource != nil {
		return setPendingCondition(vd, "Adopting a PersistentVolumeClaim requires a blank VirtualDisk and a claim name.")
	}

	pvc, err := h.getPVC(ctx, vd, name)
	if err != nil {
		return reconcile.Result{}, err
	}

	if pvc == nil {
		return setPendingCondition(vd, fmt.Sprintf("PersistentVolumeClaim %q was not found.", name))
	}

	pendingMessage := h.checkPVCIsAdoptable(vd, pvc)
	if pendingMessage != "" {
		return setPendingCondition(vd, pendingMessage)
	}

	// Use live reads: adoption must not depend on stale cache observations of consumers.
	pods := &corev1.PodList{}
	if err := h.reader.List(ctx, pods, client.InNamespace(vd.Namespace)); err != nil {
		return reconcile.Result{}, err
	}

	for _, pod := range pods.Items {
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}

		for _, volume := range pod.Spec.Volumes {
			if volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == name {
				return setPendingCondition(vd, fmt.Sprintf("adopted PersistentVolumeClaim %q is still used by Pod %q.", name, pod.Name))
			}
		}
	}

	attachments := &storagev1.VolumeAttachmentList{}
	if err := h.reader.List(ctx, attachments); err != nil {
		return reconcile.Result{}, err
	}

	for _, a := range attachments.Items {
		if a.Spec.Source.PersistentVolumeName != nil && *a.Spec.Source.PersistentVolumeName == pvc.Spec.VolumeName {
			return setPendingCondition(vd, fmt.Sprintf("adopted PersistentVolumeClaim %q is still attached to a node.", name))
		}
	}

	before := pvc.DeepCopy()
	if err := controllerutil.SetControllerReference(vd, pvc, h.client.Scheme()); err != nil {
		return reconcile.Result{}, err
	}

	controllerutil.AddFinalizer(vd, v1alpha2.FinalizerVDCleanup)

	if err := h.client.Patch(ctx, pvc, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return reconcile.Result{}, err
	}

	vd.Status.Target.PersistentVolumeClaim = name

	return reconcile.Result{RequeueAfter: 100 * time.Millisecond}, reconciler.ErrStopHandlerChain
}

func setPendingCondition(vd *v1alpha2.VirtualDisk, message string) (reconcile.Result, error) {
	vd.Status.Phase = v1alpha2.DiskPending
	cb := conditions.NewConditionBuilder(vdcondition.ReadyType).Generation(vd.Generation).Status(metav1.ConditionFalse).Reason(vdcondition.Provisioning).Message(message)
	conditions.SetCondition(cb, &vd.Status.Conditions)

	return reconcile.Result{RequeueAfter: 5 * time.Second}, reconciler.ErrStopHandlerChain
}

func (h *AdoptPVCHandler) getPVC(ctx context.Context, vd *v1alpha2.VirtualDisk, name string) (*corev1.PersistentVolumeClaim, error) {
	pvc := &corev1.PersistentVolumeClaim{}
	if err := h.reader.Get(ctx, client.ObjectKey{Namespace: vd.Namespace, Name: name}, pvc); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return pvc, nil
}

func (h *AdoptPVCHandler) checkPVCIsAdoptable(vd *v1alpha2.VirtualDisk, pvc *corev1.PersistentVolumeClaim) string {
	name := pvc.GetName()

	if pvc.DeletionTimestamp != nil {
		return fmt.Sprintf("adopted PersistentVolumeClaim %q must not be terminating.", name)
	}

	if pvc.Status.Phase != corev1.ClaimBound {
		return fmt.Sprintf("adopted PersistentVolumeClaim %q must be Bound (got %s).", name, pvc.Status.Phase)
	}

	if pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName == "" {
		return fmt.Sprintf("adopted PersistentVolumeClaim %q must have a StorageClass.", name)
	}

	if sc := vd.Spec.PersistentVolumeClaim.StorageClass; sc != nil && *sc != "" && *sc != *pvc.Spec.StorageClassName {
		return "The VirtualDisk and the adopted PersistentVolumeClaim must use the same StorageClass."
	}

	size := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
	if vd.Spec.PersistentVolumeClaim.Size == nil || vd.Spec.PersistentVolumeClaim.Size.Cmp(size) != 0 {
		return "The VirtualDisk size must match the adopted PersistentVolumeClaim storage request."
	}

	for _, ref := range pvc.OwnerReferences {
		if ref.UID != vd.UID || ref.Kind != v1alpha2.VirtualDiskKind || ref.APIVersion != v1alpha2.SchemeGroupVersion.String() {
			return fmt.Sprintf("adopted PersistentVolumeClaim %q already has an owner.", name)
		}
	}

	return ""
}
