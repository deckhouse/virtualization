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

	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const virtHandlerDaemonSetName = "virt-handler"

type virtHandlerReadiness interface {
	IsUpToDate(ctx context.Context) (bool, error)
}

func NewVirtHandlerReadiness(client client.Client, namespace string) *VirtHandlerReadiness {
	return &VirtHandlerReadiness{
		client:    client,
		namespace: namespace,
		name:      virtHandlerDaemonSetName,
	}
}

// VirtHandlerReadiness tells whether the virt-handler DaemonSet has finished rolling out.
type VirtHandlerReadiness struct {
	client    client.Client
	namespace string
	name      string
}

// IsUpToDate reports whether every desired virt-handler pod is updated, ready and available.
func (r *VirtHandlerReadiness) IsUpToDate(ctx context.Context) (bool, error) {
	ds := &appsv1.DaemonSet{}
	if err := r.client.Get(ctx, client.ObjectKey{Name: r.name, Namespace: r.namespace}, ds); err != nil {
		return false, err
	}

	desired := ds.Status.DesiredNumberScheduled
	if desired == 0 || ds.Status.ObservedGeneration < ds.Generation {
		return false, nil
	}

	return ds.Status.UpdatedNumberScheduled == desired &&
		ds.Status.NumberReady == desired &&
		ds.Status.NumberAvailable == desired &&
		ds.Status.NumberUnavailable == 0, nil
}
