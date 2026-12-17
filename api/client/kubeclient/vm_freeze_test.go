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

package kubeclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"

	subv1alpha2 "github.com/deckhouse/virtualization/api/subresources/v1alpha2"
)

var _ = Describe("Freeze", func() {
	var (
		server  *httptest.Server
		request *http.Request
		body    string
		status  int
		reply   string
	)

	BeforeEach(func() {
		request, body, status, reply = nil, "", http.StatusAccepted, ""

		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, err := io.ReadAll(r.Body)
			Expect(err).NotTo(HaveOccurred())

			request, body = r, string(raw)

			w.WriteHeader(status)
			_, _ = w.Write([]byte(reply))
		}))
		DeferCleanup(server.Close)
	})

	freeze := func(opts subv1alpha2.VirtualMachineFreeze) (*subv1alpha2.VirtualMachineFreezeResult, error) {
		restClient, err := rest.UnversionedRESTClientFor(&rest.Config{
			Host:          server.URL,
			ContentConfig: rest.ContentConfig{NegotiatedSerializer: scheme.Codecs.WithoutConversion()},
		})
		Expect(err).NotTo(HaveOccurred())

		return vm{restClient: restClient, namespace: "ns", resource: "virtualmachines"}.Freeze(context.Background(), "vm-1", opts)
	}

	It("sends the unfreeze timeout in the body and the claim and the virtual disks in the query", func() {
		_, err := freeze(subv1alpha2.VirtualMachineFreeze{
			UnfreezeTimeout: &metav1.Duration{Duration: 3 * time.Minute},
			ClaimUID:        "claim-uid",
			VirtualDisks:    []string{"data", "logs"},
		})

		Expect(err).NotTo(HaveOccurred())
		Expect(request.Method).To(Equal(http.MethodPut))
		Expect(request.URL.Path).To(Equal("/apis/subresources.virtualization.deckhouse.io/v1alpha2/namespaces/ns/virtualmachines/vm-1/freeze"))
		Expect(request.URL.Query()["claimUID"]).To(ConsistOf("claim-uid"))
		Expect(request.URL.Query()["virtualDisks"]).To(ConsistOf("data", "logs"))
		Expect(body).To(MatchJSON(`{"unfreezeTimeout":"3m0s"}`))
	})

	It("sends neither the claim nor the disks when there are none", func() {
		_, err := freeze(subv1alpha2.VirtualMachineFreeze{})

		Expect(err).NotTo(HaveOccurred())
		Expect(request.URL.Query()).To(BeEmpty())
		Expect(body).To(MatchJSON(`{"unfreezeTimeout":"0s"}`))
	})

	It("returns the result of the freeze", func() {
		reply = `{"scope":"VirtualDisks"}`

		result, err := freeze(subv1alpha2.VirtualMachineFreeze{})

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(&subv1alpha2.VirtualMachineFreezeResult{Scope: subv1alpha2.FreezeScopeVirtualDisks}))
	})

	It("returns no result for an empty response, as an apiserver without the freeze result answers", func() {
		result, err := freeze(subv1alpha2.VirtualMachineFreeze{})

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(BeNil())
	})

	It("fails on a response that is not a freeze result", func() {
		reply = "not json"

		result, err := freeze(subv1alpha2.VirtualMachineFreeze{})

		Expect(result).To(BeNil())
		Expect(err).To(MatchError(ContainSubstring("parse the freeze result")))
	})

	It("fails when the apiserver rejects the freeze", func() {
		status = http.StatusConflict

		result, err := freeze(subv1alpha2.VirtualMachineFreeze{})

		Expect(result).To(BeNil())
		Expect(err).To(HaveOccurred())
	})
})
