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

package vnc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	virtualizationfake "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/fake"
	virtualizationv1alpha2 "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/typed/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/client/kubeclient"
)

type fakeClient struct {
	*k8sfake.Clientset
	virtualizationv1alpha2.VirtualizationV1alpha2Interface
}

func newFakeClient() *fakeClient {
	return &fakeClient{
		Clientset:                       k8sfake.NewSimpleClientset(),
		VirtualizationV1alpha2Interface: virtualizationfake.NewSimpleClientset().VirtualizationV1alpha2(),
	}
}

// syncBuffer is the output of a command that Run writes in another goroutine
// while the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()

	return bytes.Clone(b.buf.Bytes())
}

func (b *syncBuffer) String() string {
	return string(b.Bytes())
}

func TestVNC(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "VNC Command Suite")
}

var _ = Describe("findMacOSVNCViewer", func() {
	const (
		port           = 5901
		tigerVNC114    = "TigerVNC Viewer 1.14.1.app/Contents/MacOS/TigerVNC Viewer"
		tigerVNC115    = "TigerVNC viewer 1.15.0.app/Contents/MacOS/TigerVNC viewer"
		tigerVNC116    = "TigerVNC.app/Contents/MacOS/vncviewer"
		chickenVNC     = "Chicken.app/Contents/MacOS/Chicken"
		classicRealVNC = "VNC Viewer.app/Contents/MacOS/vncviewer"
		realVNC8       = "RealVNC Connect Viewer.app/Contents/MacOS/rvncconnect"
	)

	var applicationsDir string

	BeforeEach(func() {
		if runtime.GOOS == "windows" {
			Skip("macOS viewer lookup uses Unix execute permissions")
		}

		oldListenAddressFmt := listenAddressFmt
		listenAddressFmt = "127.0.0.1:%d"

		DeferCleanup(func() { listenAddressFmt = oldListenAddressFmt })

		applicationsDir = GinkgoT().TempDir()
		GinkgoT().Setenv("PATH", applicationsDir)
	})

	writeFile := func(relativePath string, mode os.FileMode) {
		path := filepath.Join(applicationsDir, relativePath)
		Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
		Expect(os.WriteFile(path, nil, mode)).To(Succeed())
	}

	type viewer struct {
		name string
		path string
		args func(int) []string
	}

	// List the candidates from highest to lowest expected priority.
	viewers := []viewer{
		{"TigerVNC 1.16 or later", tigerVNC116, tigerVncArgs},
		{"TigerVNC 1.15", tigerVNC115, tigerVncArgs},
		{"TigerVNC 1.14.1", tigerVNC114, tigerVncArgs},
		{"Chicken", chickenVNC, chickenVncArgs},
		{"classic RealVNC Viewer", classicRealVNC, realVncArgs},
		{"remote-viewer", RemoteViewer, remoteViewerArgs},
		{"RealVNC Connect Viewer 8", realVNC8, realVncArgs},
	}

	// Each nonzero mask selects one set of installed executables.
	var priorityEntries []TableEntry

	for mask := 1; mask < 1<<len(viewers); mask++ {
		var (
			names, paths []string
			expected     viewer
		)

		for index, candidate := range viewers {
			if mask&(1<<index) == 0 {
				continue
			}

			if len(paths) == 0 {
				expected = candidate
			}

			names = append(names, candidate.name)
			paths = append(paths, candidate.path)
		}

		priorityEntries = append(priorityEntries, Entry(strings.Join(names, " + "), paths, expected.path, expected.args))
	}

	DescribeTable("selects an installed viewer",
		func(installedPaths []string, expectedPath string, expectedArgs func(int) []string) {
			for _, relativePath := range installedPaths {
				writeFile(relativePath, 0o755)
			}

			if expectedPath != RemoteViewer {
				expectedPath = filepath.Join(applicationsDir, expectedPath)
			}

			path, args, err := findMacOSVNCViewer(applicationsDir, port)
			Expect(err).NotTo(HaveOccurred())
			Expect(path).To(Equal(expectedPath))
			Expect(args).To(Equal(expectedArgs(port)))
		},
		priorityEntries,
		Entry("finds the older TigerVNC when the new bundle has no binary", []string{"TigerVNC.app/Contents/Info.plist", tigerVNC114}, tigerVNC114, tigerVncArgs),
		Entry("finds the older TigerVNC when the new binary is a directory", []string{tigerVNC116 + "/placeholder", tigerVNC114}, tigerVNC114, tigerVncArgs),
		Entry("finds the older TigerVNC when the new bundle path is a file", []string{"TigerVNC.app", tigerVNC114}, tigerVNC114, tigerVncArgs),
	)

	It("uses the older TigerVNC when TigerVNC 1.15 is not executable", func() {
		writeFile(tigerVNC115, 0o644)
		writeFile(tigerVNC114, 0o755)

		path, args, err := findMacOSVNCViewer(applicationsDir, port)
		Expect(err).NotTo(HaveOccurred())
		Expect(path).To(Equal(filepath.Join(applicationsDir, tigerVNC114)))
		Expect(args).To(Equal(tigerVncArgs(port)))
	})

	DescribeTable("uses RealVNC Connect Viewer when an earlier viewer is not executable",
		func(earlierPath string) {
			writeFile(earlierPath, 0o644)
			writeFile(realVNC8, 0o755)

			path, args, err := findMacOSVNCViewer(applicationsDir, port)
			Expect(err).NotTo(HaveOccurred())
			Expect(path).To(Equal(filepath.Join(applicationsDir, realVNC8)))
			Expect(args).To(Equal(realVncArgs(port)))
		},
		Entry("TigerVNC 1.16 or later", tigerVNC116),
		Entry("TigerVNC 1.15", tigerVNC115),
		Entry("TigerVNC 1.14.1", tigerVNC114),
		Entry("Chicken", chickenVNC),
		Entry("classic RealVNC", classicRealVNC),
		Entry("remote-viewer", RemoteViewer),
	)

	DescribeTable("returns an error when no usable viewer is found",
		func(nonExecutablePath string) {
			if nonExecutablePath != "" {
				writeFile(nonExecutablePath, 0o644)
			}

			path, _, err := findMacOSVNCViewer(applicationsDir, port)
			Expect(path).To(BeEmpty())
			Expect(err).To(MatchError(exec.ErrNotFound))
		},
		Entry("no viewer is installed", ""),
		Entry("RealVNC Connect Viewer is not executable", realVNC8),
	)

	It("returns a filesystem error from the new TigerVNC path", func() {
		path := filepath.Join(applicationsDir, tigerVNC116)
		Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
		Expect(os.Symlink(filepath.Base(path), path)).To(Succeed())
		writeFile(tigerVNC114, 0o755)

		_, _, err := findMacOSVNCViewer(applicationsDir, port)
		Expect(err).To(MatchError(syscall.ELOOP))
	})
})

var _ = Describe("VNC", func() {
	var (
		oldProxyOnly                     bool
		oldCustomPort                    int
		oldListenAddress                 string
		oldClientAndNamespaceFromContext func(context.Context) (kubeclient.Client, string, bool, error)
		oldConnectFunc                   func(context.Context, *net.TCPListener, kubeclient.Client, *cobra.Command, string, string) error
	)

	BeforeEach(func() {
		oldProxyOnly = proxyOnly
		oldCustomPort = customPort
		oldListenAddress = listenAddress
		oldClientAndNamespaceFromContext = clientAndNamespaceFromContext
		oldConnectFunc = connectFunc
	})

	AfterEach(func() {
		proxyOnly = oldProxyOnly
		customPort = oldCustomPort
		listenAddress = oldListenAddress
		clientAndNamespaceFromContext = oldClientAndNamespaceFromContext
		connectFunc = oldConnectFunc
	})

	Describe("Run", func() {
		It("refreshes client before reconnect", func() {
			proxyOnly = true
			customPort = 0
			listenAddress = "127.0.0.1"

			var clientCalls int

			clientAndNamespaceFromContext = func(context.Context) (kubeclient.Client, string, bool, error) {
				clientCalls++
				return newFakeClient(), "default", false, nil
			}

			var connectCalls int

			connectFunc = func(_ context.Context, ln *net.TCPListener, _ kubeclient.Client, _ *cobra.Command, namespace, vmName string) error {
				connectCalls++

				Expect(ln).NotTo(BeNil())
				Expect(namespace).To(Equal("default"))
				Expect(vmName).To(Equal("test-vm"))

				if connectCalls == 1 {
					return errors.New("temporary error")
				}

				return nil
			}

			cmd := &cobra.Command{}
			stdout := &bytes.Buffer{}
			cmd.SetOut(stdout)
			cmd.SetErr(stdout)
			cmd.SetContext(context.Background())

			err := (&VNC{}).Run(cmd, []string{"test-vm"})
			Expect(err).NotTo(HaveOccurred())
			Expect(connectCalls).To(Equal(2))
			// One client for asking who holds the VNC, then one per connection attempt.
			Expect(clientCalls).To(Equal(3))
		})

		It("keeps proxy listener alive until context is canceled", func() {
			proxyOnly = true
			customPort = 0
			listenAddress = "127.0.0.1"

			clientAndNamespaceFromContext = func(context.Context) (kubeclient.Client, string, bool, error) {
				return newFakeClient(), "default", false, nil
			}

			connectDone := make(chan struct{})
			connectFunc = func(ctx context.Context, ln *net.TCPListener, _ kubeclient.Client, cmd *cobra.Command, _, _ string) error {
				// Mirror real connect(): in proxy-only mode the listener must
				// stay alive until ctx is canceled, not return immediately.
				port := ln.Addr().(*net.TCPAddr).Port
				Expect(port).To(BeNumerically(">", 0))
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "{\"port\":%d}\n", port)

				<-ctx.Done()
				close(connectDone)

				return ctx.Err()
			}

			ctx, cancel := context.WithCancel(context.Background())
			cmd := &cobra.Command{}
			stdout := &syncBuffer{}
			cmd.SetOut(stdout)
			cmd.SetErr(stdout)
			cmd.SetContext(ctx)

			runDone := make(chan error, 1)

			go func() { runDone <- (&VNC{}).Run(cmd, []string{"test-vm"}) }()

			// Listener must be reachable after the port is printed.
			Eventually(stdout).Should(ContainSubstring(`"port"`))

			var port int

			for _, line := range bytes.Split(stdout.Bytes(), []byte("\n")) {
				if bytes.Contains(line, []byte(`"port"`)) {
					Expect(json.Unmarshal(line, &struct {
						Port *int `json:"port"`
					}{Port: &port})).To(Succeed())

					break
				}
			}

			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
			Expect(err).NotTo(HaveOccurred())
			conn.Close()

			// Run must not return on its own: proxy stays up until ctx cancel.
			Consistently(runDone, 200*time.Millisecond).ShouldNot(Receive())

			cancel()
			Eventually(connectDone).Should(BeClosed())
			// Well below the one-second retry delay: Run exits on cancel at once.
			Eventually(runDone, 300*time.Millisecond).Should(Receive(BeNil()))
		})

		It("exits during the retry delay when the context is canceled", func() {
			proxyOnly = true
			customPort = 0
			listenAddress = "127.0.0.1"

			clientAndNamespaceFromContext = func(context.Context) (kubeclient.Client, string, bool, error) {
				return newFakeClient(), "default", false, nil
			}

			failed := make(chan struct{})

			var connectCalls int

			connectFunc = func(context.Context, *net.TCPListener, kubeclient.Client, *cobra.Command, string, string) error {
				connectCalls++
				if connectCalls == 1 {
					close(failed)
				}

				return errors.New("temporary error")
			}

			ctx, cancel := context.WithCancel(context.Background())
			cmd := &cobra.Command{}
			stdout := &syncBuffer{}
			cmd.SetOut(stdout)
			cmd.SetErr(stdout)
			cmd.SetContext(ctx)

			runDone := make(chan error, 1)

			go func() { runDone <- (&VNC{}).Run(cmd, []string{"test-vm"}) }()

			Eventually(failed).Should(BeClosed())
			cancel()

			Eventually(runDone, 300*time.Millisecond).Should(Receive(BeNil()))
			Expect(connectCalls).To(Equal(1))
		})
	})
})
