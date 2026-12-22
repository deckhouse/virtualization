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

package handler

import (
	"context"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type virtControllerReadiness interface {
	IsUpToDate(ctx context.Context) (bool, error)
}

func NewVirtControllerReadiness(client client.Client, launcherImage, namespace, name string) *VirtControllerReadiness {
	return &VirtControllerReadiness{
		client:        client,
		launcherImage: launcherImage,
		namespace:     namespace,
		name:          name,
	}
}

// VirtControllerReadiness tells whether the virt-controller Deployment has finished rolling out
// the launcher image of the current module version.
type VirtControllerReadiness struct {
	client        client.Client
	launcherImage string
	namespace     string
	name          string
}

// IsUpToDate reports whether the virt-controller is updated and use the current virt-launcher image.
func (r *VirtControllerReadiness) IsUpToDate(ctx context.Context) (ready bool, err error) {
	deploy := &appsv1.Deployment{}
	if err = r.client.Get(ctx, client.ObjectKey{
		Name:      r.name,
		Namespace: r.namespace,
	}, deploy); err != nil {
		return false, err
	}

	replicas := ptr.Deref(deploy.Spec.Replicas, 1)
	if replicas == 0 ||
		deploy.Status.ObservedGeneration < deploy.Generation ||
		deploy.Status.UpdatedReplicas != replicas ||
		deploy.Status.Replicas != replicas ||
		deploy.Status.ReadyReplicas != replicas ||
		deploy.Status.AvailableReplicas != replicas {
		return false, nil
	}

	return getVirtLauncherImage(deploy) == r.launcherImage, nil
}

func getVirtLauncherImage(deploy *appsv1.Deployment) string {
	for _, container := range deploy.Spec.Template.Spec.Containers {
		if container.Name != "virt-controller" {
			continue
		}

		allArgs := slices.Concat(container.Command, container.Args)

		for i, arg := range allArgs {
			if strings.HasPrefix(arg, "--launcher-image=") {
				return strings.TrimPrefix(arg, "--launcher-image=")
			} else if arg == "--launcher-image" {
				if i+1 < len(allArgs) {
					return allArgs[i+1]
				}
			}
		}
	}

	return ""
}
