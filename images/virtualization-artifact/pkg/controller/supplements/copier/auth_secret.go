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

package copier

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/virtualization-controller/pkg/dvcr/registrytoken"
)

// ScopedTokenUsername is the Basic-auth username presented alongside a scoped
// DVCR token. The registry authorizes on the token in the password; the username
// is a fixed, human-readable marker.
const ScopedTokenUsername = "dvcr-jwt"

// scopedTokenExpiryAnnotation records the token expiry (RFC3339) so a reconcile
// re-mints only when it is close to expiring, not on every pass.
const scopedTokenExpiryAnnotation = "dvcr.deckhouse.io/scoped-token-expires-at"

// scopedTokenRefreshThreshold: re-mint once validity drops below this. Reconciles
// run far more often than an hour, so a valid token stays available cheaply.
const scopedTokenRefreshThreshold = time.Hour

// AuthSecret copies auth credentials from the source Secret into
// Destination Secret in the accessKeyId/secretKey format:
// type: Opaque
// data:
//
//	accessKeyId: ""  # <optional: your key or username, base64 encoded>
//	secretKey:   "" # <optional: your secret or password, base64 encoded>
//
// Additionally OwnerRef, Annotations, and Labels may be passed.
type AuthSecret struct {
	Secret
}

// CreateScopedTokenForPVCImporter mints a scoped DVCR token for access and stores it
// in an Opaque Secret (accessKeyId/secretKey) for the PVC importer. The importer Pod
// authenticates to DVCR with a credential scoped to exactly the repositories in
// access, instead of the shared read-write credential.
func (a AuthSecret) CreateScopedTokenForPVCImporter(ctx context.Context, client client.Client, signer *registrytoken.Signer, access []registrytoken.Access) error {
	return a.ensureScopedToken(ctx, client, signer, access, func(raw string) (map[string][]byte, corev1.SecretType, error) {
		return map[string][]byte{
			"accessKeyId": []byte(ScopedTokenUsername),
			"secretKey":   []byte(raw),
		}, corev1.SecretTypeOpaque, nil
	})
}

// CreateScopedTokenDockerConfig mints a scoped DVCR token for access and stores
// it as a dockerconfigjson Secret keyed by registryURL, so the dvcr-artifact
// importer/uploader Pod reads it through the standard destination auth config.
func (a AuthSecret) CreateScopedTokenDockerConfig(ctx context.Context, client client.Client, signer *registrytoken.Signer, access []registrytoken.Access, registryURL string) error {
	return a.ensureScopedToken(ctx, client, signer, access, func(raw string) (map[string][]byte, corev1.SecretType, error) {
		cfg, err := dockerConfigJSON(registryURL, ScopedTokenUsername, raw)
		if err != nil {
			return nil, "", err
		}

		return map[string][]byte{corev1.DockerConfigJsonKey: cfg}, corev1.SecretTypeDockerConfigJson, nil
	})
}

// ensureScopedToken writes the destination Secret with a freshly minted token
// only when it is missing or near expiry, so an import that outlives one token
// gets a valid one on a later reconcile instead of a stale 403.
func (a AuthSecret) ensureScopedToken(ctx context.Context, client client.Client, signer *registrytoken.Signer, access []registrytoken.Access, build func(raw string) (map[string][]byte, corev1.SecretType, error)) error {
	now := time.Now()

	existing := &corev1.Secret{}

	err := client.Get(ctx, a.Destination, existing)
	switch {
	case err == nil:
		if scopedTokenValidFor(existing, now) > scopedTokenRefreshThreshold {
			return nil
		}
	case !k8serrors.IsNotFound(err):
		return err
	}

	raw, err := signer.Sign(access, now)
	if err != nil {
		return fmt.Errorf("mint scoped DVCR token: %w", err)
	}

	data, secretType, err := build(raw)
	if err != nil {
		return err
	}

	secret := a.makeSecret(data, secretType)
	secret.Annotations[scopedTokenExpiryAnnotation] = now.Add(registrytoken.DefaultTTL).Format(time.RFC3339)

	if createErr := client.Create(ctx, secret); createErr != nil {
		if !k8serrors.IsAlreadyExists(createErr) {
			return createErr
		}

		// The lookup missed a secret another reconcile has just created with a fresh token.
		if existing.ResourceVersion == "" {
			return nil
		}

		existing.Data = secret.Data
		if existing.Annotations == nil {
			existing.Annotations = map[string]string{}
		}

		existing.Annotations[scopedTokenExpiryAnnotation] = secret.Annotations[scopedTokenExpiryAnnotation]

		return client.Update(ctx, existing)
	}

	return nil
}

// scopedTokenValidFor returns how long the Secret's scoped token stays valid, or
// zero if the expiry annotation is missing, unparseable, or already past.
func scopedTokenValidFor(secret *corev1.Secret, now time.Time) time.Duration {
	raw := secret.Annotations[scopedTokenExpiryAnnotation]
	if raw == "" {
		return 0
	}

	exp, err := time.Parse(time.RFC3339, raw)
	if err != nil || exp.Before(now) {
		return 0
	}

	return exp.Sub(now)
}

// dockerConfigJSON builds a minimal ~/.docker/config.json for a single registry.
func dockerConfigJSON(registryURL, username, password string) ([]byte, error) {
	entry := map[string]string{
		"username": username,
		"password": password,
		"auth":     base64.StdEncoding.EncodeToString([]byte(username + ":" + password)),
	}

	return json.Marshal(map[string]any{
		"auths": map[string]any{registryURL: entry},
	})
}
