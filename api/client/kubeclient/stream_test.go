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
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/client-go/rest"

	virtualizationv1alpha2 "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/typed/core/v1alpha2"
	subv1alpha2 "github.com/deckhouse/virtualization/api/subresources/v1alpha2"
)

// upgrade accepts the connection as the virtualization API server does and passes it to serve.
func upgrade(serve func(conn *websocket.Conn)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		conn, err := NewUpgrader().Upgrade(w, r, nil)
		if err != nil {
			return
		}

		defer func() { _ = conn.Close() }()

		serve(conn)
	}
}

// echo sends back every message until the client goes away.
func echo(conn *websocket.Conn) {
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			return
		}

		if err := conn.WriteMessage(kind, data); err != nil {
			return
		}
	}
}

// send writes the messages and closes the connection with the code.
func send(code int, messages ...string) func(conn *websocket.Conn) {
	return func(conn *websocket.Conn) {
		for _, m := range messages {
			kind := websocket.BinaryMessage
			if strings.HasPrefix(m, "text:") {
				kind = websocket.TextMessage
			}

			_ = conn.WriteMessage(kind, []byte(strings.TrimPrefix(m, "text:")))
		}

		_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""))
		_, _, _ = conn.ReadMessage()
	}
}

func roundTrip(conn io.ReadWriter, message string) string {
	_, err := conn.Write([]byte(message))
	Expect(err).NotTo(HaveOccurred())

	got := make([]byte, len(message))
	_, err = io.ReadFull(conn, got)
	Expect(err).NotTo(HaveOccurred())

	return string(got)
}

var _ = Describe("Virtual machine streams", func() {
	var (
		ctx    context.Context
		server *apiServer
		vms    virtualizationv1alpha2.VirtualMachineInterface
	)

	BeforeEach(func() {
		ctx = context.Background()
		server = newAPIServer()
		server.handle(upgrade(echo))
		vms = server.client().VirtualMachines("ns")
	})

	It("connects to the VNC", func() {
		stream, session, err := vms.VNC(ctx, "vm", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(session).To(BeNil())

		conn := stream.AsConn()
		DeferCleanup(conn.Close)
		Expect(conn.SetDeadline(time.Now().Add(10 * time.Second))).To(Succeed())
		Expect(roundTrip(conn, "ping")).To(Equal("ping"))

		Expect(server.lastRequest().path).To(Equal(vmPath + "vnc"))
	})

	It("connects to the SPICE", func() {
		stream, session, err := vms.SPICE(ctx, "vm", &virtualizationv1alpha2.SPICEOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(session).To(BeNil())

		conn := stream.AsConn()
		DeferCleanup(conn.Close)
		Expect(roundTrip(conn, "ping")).To(Equal("ping"))

		Expect(server.lastRequest().path).To(Equal(vmPath + "spice"))
	})

	It("forwards a port of the virtual machine", func() {
		stream, err := vms.PortForward("vm", subv1alpha2.VirtualMachinePortForward{Port: 22, Protocol: "tcp"})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(stream.AsConn().Close)

		req := server.lastRequest()
		Expect(req.path).To(Equal(vmPath + "portforward"))
		Expect(req.query).To(Equal(url.Values{"port": {"22"}, "protocol": {"tcp"}}))
	})

	It("forwards a port without the port and the protocol", func() {
		stream, err := vms.PortForward("vm", subv1alpha2.VirtualMachinePortForward{})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(stream.AsConn().Close)

		Expect(server.lastRequest().query).To(BeEmpty())
	})

	Describe("serial console", func() {
		It("copies the output of the console until the server closes it", func() {
			server.handle(upgrade(send(websocket.CloseNormalClosure, "text:ignored", "login: ", "root")))

			stream, session, err := vms.SerialConsole(ctx, "vm", nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(session).To(BeNil())

			in, inWriter := io.Pipe()
			DeferCleanup(inWriter.Close)

			var out bytes.Buffer
			Expect(stream.Stream(virtualizationv1alpha2.StreamOptions{In: in, Out: &out})).To(Succeed())
			Expect(out.String()).To(Equal("login: root"))
			Expect(server.lastRequest().path).To(Equal(vmPath + "console"))
		})

		It("sends the input to the console", func() {
			stream, _, err := vms.SerialConsole(ctx, "vm", &virtualizationv1alpha2.SerialConsoleOptions{})
			Expect(err).NotTo(HaveOccurred())

			conn := stream.AsConn()
			DeferCleanup(conn.Close)
			Expect(roundTrip(conn, "uptime\n")).To(Equal("uptime\n"))
		})

		It("reports an abnormal close of the console", func() {
			server.handle(upgrade(send(websocket.CloseGoingAway)))

			stream, _, err := vms.SerialConsole(ctx, "vm", nil)
			Expect(err).NotTo(HaveOccurred())

			in, inWriter := io.Pipe()
			DeferCleanup(inWriter.Close)

			err = stream.Stream(virtualizationv1alpha2.StreamOptions{In: in, Out: io.Discard})

			var closeErr *websocket.CloseError
			Expect(errors.As(err, &closeErr)).To(BeTrue(), "unexpected error: %v", err)
			Expect(closeErr.Code).To(Equal(websocket.CloseGoingAway))
		})

		It("retries while the console is not ready", func() {
			var calls atomic.Int32

			server.handle(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					http.Error(w, "not ready", http.StatusBadRequest)
					return
				}

				upgrade(echo)(w, r)
			})

			stream, _, err := vms.SerialConsole(ctx, "vm", &virtualizationv1alpha2.SerialConsoleOptions{ConnectionTimeout: time.Minute})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(stream.AsConn().Close)
			Expect(calls.Load()).To(BeEquivalentTo(2))
		})

		It("stops to retry after the connection timeout", func() {
			server.handle(respond(http.StatusBadRequest, "text/plain", "not ready"))

			_, _, err := vms.SerialConsole(ctx, "vm", &virtualizationv1alpha2.SerialConsoleOptions{ConnectionTimeout: 500 * time.Millisecond})
			Expect(err).To(MatchError("timeout trying to connect to the virtual machine instance"))
		})

		It("does not retry an error other than a bad request", func() {
			server.handle(respond(http.StatusNotFound, "application/json",
				statusJSON(http.StatusNotFound, "NotFound", `virtualmachines "vm" not found`)))

			_, _, err := vms.SerialConsole(ctx, "vm", &virtualizationv1alpha2.SerialConsoleOptions{ConnectionTimeout: time.Minute})
			Expect(err).To(MatchError(`virtualmachines "vm" not found`))
		})
	})

	Describe("connection errors", func() {
		It("returns the status of the API server", func() {
			server.handle(respond(http.StatusNotFound, "application/json",
				statusJSON(http.StatusNotFound, "NotFound", `virtualmachines "vm" not found`)))

			_, _, err := vms.VNC(ctx, "vm", nil)

			var asyncErr *AsyncSubresourceError
			Expect(errors.As(err, &asyncErr)).To(BeTrue(), "unexpected error: %v", err)
			Expect(asyncErr.GetStatusCode()).To(Equal(http.StatusNotFound))
			Expect(asyncErr).To(MatchError(`virtualmachines "vm" not found`))
		})

		It("returns the HTTP status when the answer has no status", func() {
			server.handle(respond(http.StatusInternalServerError, "text/plain", "boom"))

			_, _, err := vms.VNC(ctx, "vm", nil)
			Expect(err).To(MatchError("can't connect to websocket (500): websocket: bad handshake"))
		})

		It("reports a server that does not answer", func() {
			c, err := GetClientFromRESTConfig(&rest.Config{Host: "http://127.0.0.1:1"})
			Expect(err).NotTo(HaveOccurred())

			_, _, err = c.VirtualMachines("ns").VNC(ctx, "vm", nil)

			var asyncErr *AsyncSubresourceError
			Expect(errors.As(err, &asyncErr)).To(BeTrue(), "unexpected error: %v", err)
			Expect(asyncErr.GetStatusCode()).To(BeZero())
			Expect(asyncErr).To(MatchError(ContainSubstring("can't connect to websocket: dial tcp")))
		})

		It("needs the TLS files of the config", func() {
			v := vm{config: &rest.Config{Host: server.URL, TLSClientConfig: rest.TLSClientConfig{CAFile: "/nonexistent/ca.crt"}}}

			_, _, err := v.VNC(ctx, "vm", nil)
			Expect(err).To(MatchError(ContainSubstring("unable to create round tripper for remote execution")))
		})

		It("needs an HTTP address of the API server", func() {
			v := vm{config: &rest.Config{Host: "ftp://example.com"}}

			_, _, err := v.VNC(ctx, "vm", nil)
			Expect(err).To(MatchError("unable to create request for remote execution: unsupported Protocol ftp"))
		})
	})
})

var _ = Describe("Websocket request", func() {
	It("uses wss for an HTTPS API server and keeps its path", func() {
		req, err := RequestFromConfig(&rest.Config{Host: "https://api.example.com/k8s"}, "virtualmachines", "vm", "ns", "vnc", url.Values{"a": {"1"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(req.Method).To(Equal(http.MethodGet))
		Expect(req.URL.String()).To(Equal("wss://api.example.com/k8s" + vmPath + "vnc?a=1"))
	})

	It("uses ws for an HTTP API server", func() {
		req, err := RequestFromConfig(&rest.Config{Host: "http://api.example.com"}, "virtualmachines", "vm", "ns", "console", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(req.URL.String()).To(Equal("ws://api.example.com" + vmPath + "console"))
	})

	It("rejects an address that is not a URL", func() {
		_, err := RequestFromConfig(&rest.Config{Host: "http://[::1"}, "virtualmachines", "vm", "ns", "vnc", nil)
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("Status in the websocket answer", func() {
	httpErr := errors.New("websocket: bad handshake")

	answer := func(contentType, body string) *http.Response {
		return &http.Response{
			StatusCode: http.StatusForbidden,
			Header:     http.Header{"Content-Type": {contentType}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
	}

	It("keeps the error without an answer", func() {
		Expect(enrichError(httpErr, nil)).To(BeIdenticalTo(httpErr))
	})

	It("adds the HTTP status to an answer that is not JSON", func() {
		Expect(enrichError(httpErr, answer("text/plain", "denied"))).To(MatchError("can't connect to websocket (403): websocket: bad handshake"))
	})

	It("adds the HTTP status to an empty answer", func() {
		Expect(enrichError(httpErr, answer("application/json", ""))).To(MatchError("can't connect to websocket (403): websocket: bad handshake"))
	})

	It("reports an answer that is not valid JSON", func() {
		Expect(enrichError(httpErr, answer("application/json", "{"))).To(MatchError(ContainSubstring("unexpected end of JSON input")))
	})

	It("adds the HTTP status to JSON that is not a status", func() {
		Expect(enrichError(httpErr, answer("application/json", `{"kind":"VirtualMachine"}`))).To(MatchError("can't connect to websocket (403): websocket: bad handshake"))
	})

	It("adds the HTTP status to a successful status", func() {
		Expect(enrichError(httpErr, answer("application/json", `{"kind":"Status","apiVersion":"v1","status":"Success"}`))).
			To(MatchError("can't connect to websocket (403): websocket: bad handshake"))
	})

	It("returns the message of a failed status", func() {
		Expect(enrichError(httpErr, answer("application/json", statusJSON(http.StatusForbidden, "Forbidden", "vnc is forbidden")))).
			To(MatchError("vnc is forbidden"))
	})
})

var _ = Describe("Websocket helpers", func() {
	It("dials with the plain stream protocol", func() {
		server := newAPIServer()
		server.handle(upgrade(echo))

		conn, _, err := Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(conn.Close)
		Expect(conn.Subprotocol()).To(Equal(PlainStreamProtocolName))

		_, err = CopyTo(conn, strings.NewReader("ping"))
		Expect(err).NotTo(HaveOccurred())

		kind, data, err := conn.ReadMessage()
		Expect(err).NotTo(HaveOccurred())
		Expect(kind).To(Equal(websocket.BinaryMessage))
		Expect(string(data)).To(Equal("ping"))
	})

	It("streams over a connection of the caller", func() {
		server := newAPIServer()
		server.handle(upgrade(send(websocket.CloseNormalClosure, "hello")))

		conn, _, err := Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		Expect(err).NotTo(HaveOccurred())

		in, inWriter := io.Pipe()
		DeferCleanup(inWriter.Close)

		var out bytes.Buffer
		Expect(NewWebsocketStreamer(conn, make(chan struct{})).Stream(virtualizationv1alpha2.StreamOptions{In: in, Out: &out})).To(Succeed())
		Expect(out.String()).To(Equal("hello"))
	})
})
