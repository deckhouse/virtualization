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

package deviceclaim

import (
	"context"
	"fmt"

	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/virtualization-controller/pkg/common/annotations"
)

// TemplateLabels are the labels of a template the controller keeps. The Deckhouse policy
// label-objects.deckhouse.io lets only system users change or delete an object with the heritage
// label. A dev build of Deckhouse does not bind this policy.
func TemplateLabels() map[string]string {
	return map[string]string{annotations.HeritageLabel: annotations.HeritageValue}
}

// EnsureHeritageLabel adds the heritage label to the template if the template has no such label.
func EnsureHeritageLabel(ctx context.Context, c client.Client, template *resourcev1.ResourceClaimTemplate) error {
	if template.Labels[annotations.HeritageLabel] == annotations.HeritageValue {
		return nil
	}

	patch := client.MergeFrom(template.DeepCopy())
	if template.Labels == nil {
		template.Labels = map[string]string{}
	}

	template.Labels[annotations.HeritageLabel] = annotations.HeritageValue

	if err := c.Patch(ctx, template, patch); err != nil {
		return fmt.Errorf("failed to add the heritage label to ResourceClaimTemplate %s: %w", template.Name, err)
	}

	return nil
}

// EnsureLegacyTemplate keeps the template with the name of the releases before the d8v- prefix.
// Virtual machines that started before the update migrate through it, so it gets the heritage label.
// A template with this name that the device does not control is deleted and not created again.
func EnsureLegacyTemplate(ctx context.Context, c client.Client, device client.Object) error {
	template := &resourcev1.ResourceClaimTemplate{}
	key := types.NamespacedName{Name: LegacyTemplateName(device.GetName()), Namespace: device.GetNamespace()}

	if err := c.Get(ctx, key, template); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("failed to get ResourceClaimTemplate %s: %w", key.Name, err)
	}

	if !metav1.IsControlledBy(template, device) {
		if err := c.Delete(ctx, template); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to delete ResourceClaimTemplate %s: %w", key.Name, err)
		}

		return nil
	}

	return EnsureHeritageLabel(ctx, c, template)
}
