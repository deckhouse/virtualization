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

package rest

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apiserver/pkg/registry/rest"
)

type recordingResponder struct {
	errs []error
}

func (r *recordingResponder) Object(_ int, _ runtime.Object) {}

func (r *recordingResponder) Error(err error) { r.errs = append(r.errs, err) }

// countingResponseWriter counts the calls that write the response.
type countingResponseWriter struct {
	*httptest.ResponseRecorder
	writes int
}

func (w *countingResponseWriter) WriteHeader(status int) {
	w.writes++
	w.ResponseRecorder.WriteHeader(status)
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.ResponseRecorder.Write(p)
}

var _ = Describe("Freeze", func() {
	Context("freezeDisksHook", func() {
		mutate := func(virtualDisks []string, body string) (*http.Request, string) {
			req := httptest.NewRequest(http.MethodPut, "/freeze?virtualDisks=data&other=1", strings.NewReader(body))
			Expect(freezeDisksHook(virtualDisks)(req)).To(Succeed())

			got, err := io.ReadAll(req.Body)
			Expect(err).NotTo(HaveOccurred())

			return req, string(got)
		}

		It("passes the disks of the virtual disks to KubeVirt and keeps the unfreeze timeout", func() {
			req, body := mutate([]string{"data"}, `{"unfreezeTimeout":"3m"}`)

			Expect(body).To(MatchJSON(`{"unfreezeTimeout":"3m","disks":["vd-data"]}`))
			Expect(req.ContentLength).To(BeEquivalentTo(len(body)))
			Expect(req.URL.Query().Has("virtualDisks")).To(BeFalse())
			Expect(req.URL.Query().Get("other")).To(Equal("1"))
		})

		It("leaves the body alone without virtual disks", func() {
			req, body := mutate(nil, `{"unfreezeTimeout":"3m"}`)

			Expect(body).To(Equal(`{"unfreezeTimeout":"3m"}`))
			Expect(req.URL.Query().Has("virtualDisks")).To(BeFalse())
		})
	})

	Context("convertFreezeResult", func() {
		serve := func(status int, body string) *httptest.ResponseRecorder {
			upstream := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			})

			rec := httptest.NewRecorder()
			convertFreezeResult(&recordingResponder{}, func(rest.Responder) http.Handler { return upstream }).
				ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/freeze", nil))

			return rec
		}

		DescribeTable("returns the result in the terms of the virtual machine",
			func(kubevirt, expected string) {
				rec := serve(http.StatusOK, kubevirt)

				Expect(rec.Code).To(Equal(http.StatusOK))
				Expect(rec.Body.String()).To(MatchJSON(expected))
			},
			Entry("disks", `{"scope":"Disks"}`, `{"scope":"VirtualDisks"}`),
			Entry("all with a reason", `{"scope":"All","reason":"FilesystemNotFound"}`, `{"scope":"VirtualMachine","reason":"FilesystemNotFound"}`),
			Entry("an unknown scope as a freeze of the virtual machine", `{"scope":"Foo"}`, `{"scope":"VirtualMachine"}`),
		)

		It("fails a response that is not a freeze result", func() {
			rec := serve(http.StatusOK, `not json`)

			Expect(rec.Code).To(Equal(http.StatusBadGateway))
		})

		It("passes an empty response through, as KubeVirt without the freeze of disks returns", func() {
			rec := serve(http.StatusOK, "")

			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(rec.Body.String()).To(BeEmpty())
		})

		It("passes a failure of the proxy to the responder without writing the response itself", func() {
			failure := errors.New("virt-api is unavailable")
			responder := &recordingResponder{}
			upstream := func(proxyResponder rest.Responder) http.Handler {
				return http.HandlerFunc(func(http.ResponseWriter, *http.Request) { proxyResponder.Error(failure) })
			}

			w := &countingResponseWriter{ResponseRecorder: httptest.NewRecorder()}
			convertFreezeResult(responder, upstream).ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/freeze", nil))

			Expect(responder.errs).To(ConsistOf(failure))
			Expect(w.writes).To(BeZero())
		})

		It("passes an error through", func() {
			rec := serve(http.StatusConflict, `{"kind":"Status","scope":"Disks"}`)

			Expect(rec.Code).To(Equal(http.StatusConflict))
			Expect(rec.Body.String()).To(Equal(`{"kind":"Status","scope":"Disks"}`))
		})
	})
})
