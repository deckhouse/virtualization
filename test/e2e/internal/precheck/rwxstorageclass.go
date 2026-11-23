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

package precheck

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"

	"github.com/deckhouse/virtualization/test/e2e/internal/config"
	"github.com/deckhouse/virtualization/test/e2e/internal/framework"
)

const rwxStorageClassPrecheckEnvName = "RWX_STORAGE_CLASS_PRECHECK"

// rwxStorageClassPrecheck requires the suite StorageClass to give ReadWriteMany disks.
type rwxStorageClassPrecheck struct{}

func (c *rwxStorageClassPrecheck) Label() string {
	return PrecheckRWXStorageClass
}

func (c *rwxStorageClassPrecheck) Run(ctx context.Context, f *framework.Framework) error {
	if !isCheckEnabled(rwxStorageClassPrecheckEnvName) {
		return nil
	}

	var scList storagev1.StorageClassList
	if err := f.GenericClient().List(ctx, &scList); err != nil {
		return fmt.Errorf("%s=no to disable this precheck: list StorageClasses: %w", rwxStorageClassPrecheckEnvName, err)
	}

	sc, err := config.ResolveDefaultStorageClass(&scList)
	if err != nil {
		return fmt.Errorf("%s=no to disable this precheck: %w", rwxStorageClassPrecheckEnvName, err)
	}

	if sc == nil {
		// No suite StorageClass at all: defaultStorageClassPrecheck reports that.
		return nil
	}

	accessMode, err := storageClassAccessMode(ctx, f, sc)
	if err != nil {
		return fmt.Errorf("%s=no to disable this precheck: resolve access mode for StorageClass %q: %w", rwxStorageClassPrecheckEnvName, sc.Name, err)
	}

	if accessMode == corev1.ReadWriteMany {
		return nil
	}

	return fmt.Errorf("%s=no to disable this precheck: StorageClass %q gives %s disks, the specs labelled %q need %s ones: "+
		"set %s to a %s StorageClass or exclude these specs with LABELS='!%s'",
		rwxStorageClassPrecheckEnvName, sc.Name, accessMode, PrecheckRWXStorageClass, corev1.ReadWriteMany,
		config.StorageClassNameEnv, corev1.ReadWriteMany, PrecheckRWXStorageClass)
}

func init() {
	RegisterPrecheck(&rwxStorageClassPrecheck{}, false)
}
