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
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	virtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
	"github.com/deckhouse/virtualization-controller/pkg/common/object"
	"github.com/deckhouse/virtualization-controller/pkg/controller/conditions"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

const (
	nodePlacementHandler = "NodePlacementHandler"

	nodePlacementMigrationSettleDelay = time.Minute
)

func NewNodePlacementHandler(client client.Client, migration OneShotMigration, virtController virtControllerReadiness, virtHandler virtHandlerReadiness) *NodePlacementHandler {
	return &NodePlacementHandler{
		client:           client,
		oneShotMigration: migration,
		virtController:   virtController,
		virtHandler:      virtHandler,
	}
}

type NodePlacementHandler struct {
	client           client.Client
	oneShotMigration OneShotMigration
	virtController   virtControllerReadiness
	virtHandler      virtHandlerReadiness
}

func (h *NodePlacementHandler) Handle(ctx context.Context, vm *v1alpha2.VirtualMachine) (reconcile.Result, error) {
	if vm == nil || !vm.GetDeletionTimestamp().IsZero() {
		return reconcile.Result{}, nil
	}

	kvvmi := &virtv1.VirtualMachineInstance{}
	if err := h.client.Get(ctx, object.NamespacedName(vm), kvvmi); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}

	cond, _ := conditions.GetKVVMICondition(conditions.VirtualMachineInstanceNodePlacementNotMatched, kvvmi.Status.Conditions)
	if cond.Status != corev1.ConditionTrue {
		return reconcile.Result{}, nil
	}

	// Skip nodeplacement migration while the components that run it are being updated.
	if ready, err := h.virtController.IsUpToDate(ctx); err != nil {
		return reconcile.Result{}, err
	} else if !ready {
		return reconcile.Result{RequeueAfter: readinessRequeueInterval}, nil
	}

	if ready, err := h.virtHandler.IsUpToDate(ctx); err != nil {
		return reconcile.Result{}, err
	} else if !ready {
		return reconcile.Result{RequeueAfter: readinessRequeueInterval}, nil
	}

	// A node placement update is fulfilled via live migration. If the VMI can
	// be migrated neither live (shared disks) nor with a storage migration of
	// its local disks, the placement can never be reconciled, so never trigger
	// it. The placement sum is intentionally not recorded here: once the VMI
	// becomes migratable again, the migration must still be able to fire.
	if !isLiveMigratable(kvvmi) {
		return reconcile.Result{}, nil
	}

	// Do not trigger a node placement migration while a volume migration or a
	// live migration is in progress: a concurrent migration cannot be started
	// and OnceMigrate already deduplicates against in-flight migrations.
	if result, skip := shouldSkipNodePlacementMigration(kvvmi); skip {
		return result, nil
	}

	sum, err := genNodePlacementSum(kvvmi)
	if err != nil {
		return reconcile.Result{}, err
	}

	log := logger.FromContext(ctx).With(logger.SlogHandler(nodePlacementHandler))
	ctx = logger.ToContext(ctx, log)

	migrate, err := h.oneShotMigration.OnceMigrate(ctx, vm, annotations.AnnVMOPWorkloadUpdateNodePlacementSum, sum)
	if migrate {
		log.Info("The virtual machine was triggered to migrate by the nodeplacement handler.")
	}

	return reconcile.Result{}, err
}

func (h *NodePlacementHandler) Name() string {
	return nodePlacementHandler
}

func shouldSkipNodePlacementMigration(kvvmi *virtv1.VirtualMachineInstance) (reconcile.Result, bool) {
	volumesChange, _ := conditions.GetKVVMICondition(virtv1.VirtualMachineInstanceVolumesChange, kvvmi.Status.Conditions)
	if volumesChange.Status == corev1.ConditionTrue || len(kvvmi.Status.MigratedVolumes) > 0 {
		return reconcile.Result{}, true
	}

	migrationState := kvvmi.Status.MigrationState
	if migrationState == nil || migrationState.StartTimestamp == nil {
		return reconcile.Result{}, false
	}

	if migrationState.EndTimestamp == nil {
		return reconcile.Result{}, true
	}

	settleUntil := migrationState.EndTimestamp.Add(nodePlacementMigrationSettleDelay)
	if requeueAfter := time.Until(settleUntil); requeueAfter > 0 {
		return reconcile.Result{RequeueAfter: requeueAfter}, true
	}

	return reconcile.Result{}, false
}

func isLiveMigratable(kvvmi *virtv1.VirtualMachineInstance) bool {
	// There is no node to migrate to right now — either no node matches the placement rules, or the
	// matching ones cannot take the machine at the moment: the migration would only create a target
	// pod that no node can accept, so it must not be triggered. The condition turns back to true
	// once such a node appears, and the migration fires then.
	targetCond, _ := conditions.GetKVVMICondition(virtv1.VirtualMachineInstanceMigrationTargetAvailable, kvvmi.Status.Conditions)
	if targetCond.Status == corev1.ConditionFalse {
		return false
	}

	cond, _ := conditions.GetKVVMICondition(virtv1.VirtualMachineInstanceIsMigratable, kvvmi.Status.Conditions)
	if cond.Status == corev1.ConditionTrue {
		return true
	}

	// A VMI with local (non-shared) disks is not live-migratable by itself,
	// but the evict operation migrates its volumes along; that ability is
	// reported by the StorageLiveMigratable condition.
	storageCond, _ := conditions.GetKVVMICondition(virtv1.VirtualMachineInstanceIsStorageLiveMigratable, kvvmi.Status.Conditions)

	return storageCond.Status == corev1.ConditionTrue
}

func genNodePlacementSum(kvvmi *virtv1.VirtualMachineInstance) (string, error) {
	if kvvmi == nil {
		return "", fmt.Errorf("kvvmi is nil")
	}

	np := &nodePlacement{
		NodeSelector: kvvmi.Spec.NodeSelector,
		Affinity:     kvvmi.Spec.Affinity,
	}

	b, err := json.Marshal(np)
	if err != nil {
		return "", err
	}

	hasher := md5.New()
	hasher.Write(b)
	hashInBytes := hasher.Sum(nil)

	return hex.EncodeToString(hashInBytes), nil
}

type nodePlacement struct {
	NodeSelector map[string]string `json:"nodeSelector"`
	Affinity     *corev1.Affinity  `json:"affinity"`
}
