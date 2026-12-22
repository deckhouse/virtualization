/*
Copyright 2025 Flant JSC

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

package handler

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/core/v1alpha2/vmcondition"
)

const (
	firmwareHandler = "FirmwareHandler"

	// readinessRequeueInterval is how long a handler waits before rechecking virt-controller and virt-handler readiness.
	readinessRequeueInterval = 60 * time.Second

	// migrationTargetRequeueInterval is how long a handler waits before rechecking whether a node is available for migration.
	migrationTargetRequeueInterval = 60 * time.Second
)

type firmwareMigration interface {
	OnceMigrate(ctx context.Context, vm *v1alpha2.VirtualMachine, annotationKey, annotationExpectedValue string) (bool, error)
}

func NewFirmwareHandler(client client.Client, migration firmwareMigration, firmwareImage, namespace, virtControllerName string, disableFirmwareUpdate bool) *FirmwareHandler {
	return &FirmwareHandler{
		client:                client,
		oneShotMigration:      migration,
		virtController:        NewVirtControllerReadiness(client, firmwareImage, namespace, virtControllerName),
		virtHandler:           NewVirtHandlerReadiness(client, namespace),
		firmwareImage:         firmwareImage,
		disableFirmwareUpdate: disableFirmwareUpdate,
	}
}

type FirmwareHandler struct {
	client                client.Client
	oneShotMigration      firmwareMigration
	virtController        virtControllerReadiness
	virtHandler           virtHandlerReadiness
	firmwareImage         string
	disableFirmwareUpdate bool
}

func (h *FirmwareHandler) Handle(ctx context.Context, vm *v1alpha2.VirtualMachine) (reconcile.Result, error) {
	if vm == nil || !vm.GetDeletionTimestamp().IsZero() {
		return reconcile.Result{}, nil
	}

	if !h.needUpdate(vm) {
		return reconcile.Result{}, nil
	}

	log := logger.FromContext(ctx).With(logger.SlogHandler(firmwareHandler))
	ctx = logger.ToContext(ctx, log)

	if h.disableFirmwareUpdate {
		log.Info("Automatic firmware update is disabled by environment")
		return reconcile.Result{}, nil
	}

	if ready, err := h.virtController.IsUpToDate(ctx); err != nil {
		return reconcile.Result{}, err
	} else if !ready {
		log.Debug("Wait for virt-controller to be ready")
		return reconcile.Result{RequeueAfter: readinessRequeueInterval}, nil
	}

	if ready, err := h.virtHandler.IsUpToDate(ctx); err != nil {
		return reconcile.Result{}, err
	} else if !ready {
		log.Debug("Wait for virt-handler to be ready")
		return reconcile.Result{RequeueAfter: readinessRequeueInterval}, nil
	}

	if blocked, err := h.isFirmwareUpdateMigrationBlocked(ctx, vm); err != nil {
		return reconcile.Result{}, err
	} else if blocked {
		log.Debug("Wait for a node to migrate the virtual machine to")
		return reconcile.Result{RequeueAfter: migrationTargetRequeueInterval}, nil
	}

	migrate, err := h.oneShotMigration.OnceMigrate(ctx, vm, annotations.AnnVMOPWorkloadUpdateImage, h.firmwareImage)
	if migrate {
		log.Info("The virtual machine was triggered to migrate by the firmware handler.")
	}

	return reconcile.Result{}, err
}

func (h *FirmwareHandler) Name() string {
	return firmwareHandler
}

func (h *FirmwareHandler) needUpdate(vm *v1alpha2.VirtualMachine) bool {
	if upToDate, exists := conditions.GetCondition(vmcondition.TypeFirmwareUpToDate, vm.Status.Conditions); exists {
		return upToDate.Status == metav1.ConditionFalse
	}

	return false
}

// isFirmwareUpdateMigrationBlocked reports whether KVVMI explicitly states that there is no node to migrate to.
// It returns false when the state is unknown (no KVVMI, no condition, the condition is not False),
// so the migration is attempted in that case.
// A KVVMI that already carries the firmware image annotation is never blocked: its update was handled.
func (h *FirmwareHandler) isFirmwareUpdateMigrationBlocked(ctx context.Context, vm *v1alpha2.VirtualMachine) (bool, error) {
	kvvmi := &virtv1.VirtualMachineInstance{}
	if err := h.client.Get(ctx, client.ObjectKeyFromObject(vm), kvvmi); err != nil {
		return false, client.IgnoreNotFound(err)
	}

	if kvvmi.GetAnnotations()[annotations.AnnVMOPWorkloadUpdateImage] == h.firmwareImage {
		return false, nil
	}

	cond, exists := conditions.GetKVVMICondition(virtv1.VirtualMachineInstanceMigrationTargetAvailable, kvvmi.Status.Conditions)

	return exists && cond.Status == corev1.ConditionFalse, nil
}
