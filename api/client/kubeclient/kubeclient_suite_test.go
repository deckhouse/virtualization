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
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/client-go/rest"
)

func TestKubeclient(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Kubeclient Suite")
}

const vmPath = "/apis/subresources.virtualization.deckhouse.io/v1alpha2/namespaces/ns/virtualmachines/vm/"

type request struct {
	method      string
	path        string
	query       url.Values
	contentType string
	body        string
}

// apiServer is a fake API server: it records every request and answers with the handler of the test.
type apiServer struct {
	*httptest.Server

	mu       sync.Mutex
	requests []request
	handler  http.HandlerFunc
}

func newAPIServer() *apiServer {
	s := &apiServer{handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

		s.mu.Lock()
		s.requests = append(s.requests, request{
			method:      r.Method,
			path:        r.URL.Path,
			query:       r.URL.Query(),
			contentType: r.Header.Get("Content-Type"),
			body:        string(body),
		})
		handler := s.handler
		s.mu.Unlock()

		handler(w, r)
	}))
	DeferCleanup(s.Close)

	return s
}

func (s *apiServer) handle(handler http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.handler = handler
}

func (s *apiServer) lastRequest() request {
	s.mu.Lock()
	defer s.mu.Unlock()

	Expect(s.requests).NotTo(BeEmpty())

	return s.requests[len(s.requests)-1]
}

func (s *apiServer) client() Client {
	c, err := GetClientFromRESTConfig(&rest.Config{Host: s.URL})
	Expect(err).NotTo(HaveOccurred())

	return c
}

// respond answers with a body of the given content type.
func respond(code int, contentType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

func statusJSON(code int, reason, message string) string {
	return fmt.Sprintf(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":%q,"message":%q,"code":%d}`,
		reason, message, code)
}
