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

package project

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/deckhouse/virtualization/test/e2e/internal/framework"
	"github.com/deckhouse/virtualization/test/e2e/internal/observer"
)

const (
	quotaLabel         = "projects.deckhouse.io/quota"
	quotaLabelEnforced = "enforced"
)

// WaitForQuota waits until the quota of the Project is calculated: a Deployed Project
// does not have it yet, and every create in its namespace is rejected until then.
func WaitForQuota(ctx context.Context, f *framework.Framework, name string, timeout time.Duration) error {
	obs, err := observer.New[*corev1.Namespace](ctx, f.KubeClient().CoreV1().Namespaces(), name, "")
	if err != nil {
		return fmt.Errorf("start observer for the namespace of Project %q: %w", name, err)
	}
	defer obs.Stop()

	return obs.WaitFor(func(ns *corev1.Namespace) (bool, error) {
		return ns.Labels[quotaLabel] == quotaLabelEnforced, nil
	}, timeout)
}
