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

package workloadupdater

import (
	"context"
	"time"

	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/deckhouse/deckhouse/pkg/log"
	commonvmop "github.com/deckhouse/virtualization-controller/pkg/common/vmop"
	"github.com/deckhouse/virtualization-controller/pkg/controller/service/inplaceresize"
	"github.com/deckhouse/virtualization-controller/pkg/controller/workload-updater/internal/handler"
	"github.com/deckhouse/virtualization-controller/pkg/controller/workload-updater/internal/service"
	"github.com/deckhouse/virtualization-controller/pkg/eventrecord"
	"github.com/deckhouse/virtualization-controller/pkg/featuregates"
	"github.com/deckhouse/virtualization-controller/pkg/logger"
)

const (
	ControllerName = "workload-updater-controller"
)

func SetupController(
	ctx context.Context,
	mgr manager.Manager,
	log *log.Logger,
	firmwareImage,
	namespace,
	virtControllerName string,
	disableFirmwareUpdate bool,
) error {
	client := mgr.GetClient()
	recorder := eventrecord.NewEventRecorderLogger(mgr, ControllerName)
	virtHandlerReadiness := handler.NewVirtHandlerReadiness(client, namespace)

	handlers := []Handler{
		handler.NewFirmwareHandler(client, service.NewOneShotMigrationService(client, recorder, commonvmop.FirmwareUpdatePrefix), firmwareImage, namespace, virtControllerName, disableFirmwareUpdate),
		handler.NewNodePlacementHandler(client, service.NewOneShotMigrationService(client, recorder, commonvmop.NodePlacementUpdatePrefix), handler.NewVirtControllerReadiness(client, firmwareImage, namespace, virtControllerName), virtHandlerReadiness),
	}
	isMemoryHotplug := featuregates.Default().Enabled(featuregates.HotplugMemoryWithLiveMigration)

	isCPUHotplug := featuregates.Default().Enabled(featuregates.HotplugCPUWithLiveMigration)
	if isMemoryHotplug || isCPUHotplug {
		hotplugHandler := handler.NewHotplugHandler(
			client,
			mgr.GetAPIReader(),
			service.NewOneShotMigrationService(client, recorder, commonvmop.HotplugResourcesPrefix),
			virtHandlerReadiness,
			inplaceresize.New(featuregates.Default(), client),
			featuregates.Default(),
			recorder,
		)
		handlers = append(handlers, hotplugHandler)
	}

	r := NewReconciler(client, handlers)

	c, err := controller.New(ControllerName, mgr, controller.Options{
		Reconciler:       r,
		RecoverPanic:     ptr.To(true),
		LogConstructor:   logger.NewConstructor(log),
		CacheSyncTimeout: 10 * time.Minute,
		UsePriorityQueue: ptr.To(true),
	})
	if err != nil {
		return err
	}

	if err = r.SetupController(ctx, mgr, c); err != nil {
		return err
	}

	log.Info("Initialized workload-updater controller")

	return nil
}
