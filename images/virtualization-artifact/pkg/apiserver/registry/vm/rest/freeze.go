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

package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apiserver/pkg/registry/rest"

	"github.com/deckhouse/virtualization-controller/pkg/controller/kvbuilder"
	"github.com/deckhouse/virtualization-controller/pkg/tls/certmanager"
	virtlisters "github.com/deckhouse/virtualization/api/client/generated/listers/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/subresources"
	subv1alpha2 "github.com/deckhouse/virtualization/api/subresources/v1alpha2"
)

type FreezeREST struct {
	*BaseREST
}

var (
	_ rest.Storage   = &FreezeREST{}
	_ rest.Connecter = &FreezeREST{}
)

func NewFreezeREST(baseREST *BaseREST) *FreezeREST {
	return &FreezeREST{baseREST}
}

func (r FreezeREST) New() runtime.Object {
	return &subresources.VirtualMachineFreeze{}
}

func (r FreezeREST) Destroy() {
}

func (r FreezeREST) Connect(ctx context.Context, name string, opts runtime.Object, responder rest.Responder) (http.Handler, error) {
	options, ok := opts.(*subresources.VirtualMachineFreeze)
	if !ok {
		return nil, fmt.Errorf("invalid options object: %#v", opts)
	}

	if err := r.checkAccessLock(ctx, name, options.ClaimUID); err != nil {
		return nil, err
	}

	location, transport, err := FreezeLocation(ctx, r.vmLister, name, r.kubevirt, r.proxyCertManager)
	if err != nil {
		return nil, err
	}

	return convertFreezeResult(responder, func(proxyResponder rest.Responder) http.Handler {
		return newThrottledUpgradeAwareProxyHandler(location, transport, false, proxyResponder, r.kubevirt.ServiceAccount,
			dropClaimUIDParam, freezeDisksHook(options.VirtualDisks))
	}), nil
}

// NewConnectOptions implements rest.Connecter interface
func (r FreezeREST) NewConnectOptions() (runtime.Object, bool, string) {
	return &subresources.VirtualMachineFreeze{}, false, ""
}

// ConnectMethods implements rest.Connecter interface
func (r FreezeREST) ConnectMethods() []string {
	return []string{http.MethodPut}
}

func FreezeLocation(
	ctx context.Context,
	getter virtlisters.VirtualMachineLister,
	name string,
	kubevirt KubevirtAPIServerConfig,
	proxyCertManager certmanager.CertificateManager,
) (*url.URL, *http.Transport, error) {
	return streamLocation(
		ctx,
		getter,
		name,
		newKVVMIPather("freeze"),
		kubevirt,
		proxyCertManager,
		virtualMachineShouldBeRunning,
	)
}

// freezeDisksHook is a request rewriter that converts disk names in virtualization-api request
// (disk names in query parameters) into kubevirt compatible request (disk names in the request body).
func freezeDisksHook(virtualDisks []string) mutateRequestHook {
	return func(req *http.Request) error {
		query := req.URL.Query()
		query.Del(subv1alpha2.VirtualDisksParam)
		req.URL.RawQuery = query.Encode()

		if len(virtualDisks) == 0 {
			return nil
		}

		body := map[string]any{}

		if req.Body != nil {
			raw, err := io.ReadAll(req.Body)
			if err != nil {
				return fmt.Errorf("read the freeze request: %w", err)
			}

			if len(bytes.TrimSpace(raw)) > 0 {
				if err = json.Unmarshal(raw, &body); err != nil {
					return fmt.Errorf("parse the freeze request: %w", err)
				}
			}
		}

		disks := make([]string, 0, len(virtualDisks))
		for _, name := range virtualDisks {
			disks = append(disks, kvbuilder.GenerateVDDiskName(name))
		}

		body["disks"] = disks

		newBody, err := json.Marshal(body)
		if err != nil {
			return err
		}

		return rewriteBody(req, newBody)
	}
}

// kvFreezeScopeDisks is the copy from KubeVirt, should be in sync with the virt-api.
const kvFreezeScopeDisks = "Disks"

// convertFreezeResult returns the KubeVirt freeze result in the terms of the virtual machine.
// The responder writes to the response directly, so the proxy gets a responder that only keeps the failure,
// and the failure goes to the real responder once the proxy returns, with nothing else written.
func convertFreezeResult(responder rest.Responder, newProxy func(proxyResponder rest.Responder) http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		failure := &proxyFailure{}
		rec := &bufferedResponse{header: w.Header(), status: http.StatusOK}
		newProxy(failure).ServeHTTP(rec, r)

		if failure.err != nil {
			responder.Error(failure.err)
			return
		}

		body := rec.body.Bytes()
		if rec.status/100 == 2 && len(bytes.TrimSpace(body)) > 0 {
			converted, err := convertFreezeBody(body)
			if err != nil {
				http.Error(w, fmt.Sprintf("parse the freeze result %q: %s", body, err), http.StatusBadGateway)
				return
			}

			body = converted

			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		}

		w.WriteHeader(rec.status)
		_, _ = w.Write(body)
	})
}

func convertFreezeBody(body []byte) ([]byte, error) {
	var kv struct {
		Scope  string `json:"scope"`
		Reason string `json:"reason,omitempty"`
	}
	if err := json.Unmarshal(body, &kv); err != nil {
		return nil, err
	}

	result := subv1alpha2.VirtualMachineFreezeResult{Reason: kv.Reason}

	if kv.Scope == kvFreezeScopeDisks {
		result.Scope = subv1alpha2.FreezeScopeVirtualDisks
	} else {
		result.Scope = subv1alpha2.FreezeScopeVirtualMachine
	}

	return json.Marshal(result)
}

// proxyFailure is the rest.Responder of the proxy that keeps the error instead
// of immediate writing.
type proxyFailure struct {
	err error
}

func (f *proxyFailure) Object(_ int, _ runtime.Object) {}

func (f *proxyFailure) Error(err error) { f.err = err }

// bufferedResponse holds a response from virt-api.
// It expects only small JSON body, so it implements neither http.Flusher nor http.Hijacker.
type bufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *bufferedResponse) Header() http.Header { return b.header }

func (b *bufferedResponse) WriteHeader(status int) { b.status = status }

func (b *bufferedResponse) Write(p []byte) (int, error) { return b.body.Write(p) }
