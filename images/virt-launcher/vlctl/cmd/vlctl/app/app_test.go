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

package app

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc"

	cmdproto "vlctl/pkg/api/generated/cmd/proto"
	infoproto "vlctl/pkg/api/generated/info/proto"
)

// fakeLauncher serves the virt-launcher command API with fixed data.
type fakeLauncher struct {
	cmdproto.UnimplementedCmdServer
	infoproto.UnimplementedCmdInfoServer

	// fail makes every call return a failed response.
	fail bool
	// noDomain makes the launcher report no domain and no domain stats.
	noDomain     bool
	guestPingErr error

	guestPingDomain string
}

func (f *fakeLauncher) response() *cmdproto.Response {
	if f.fail {
		return &cmdproto.Response{Success: false, Message: "boom"}
	}
	return &cmdproto.Response{Success: true}
}

func (f *fakeLauncher) Info(context.Context, *infoproto.CmdInfoRequest) (*infoproto.CmdInfoResponse, error) {
	return &infoproto.CmdInfoResponse{SupportedCmdVersions: []uint32{1}}, nil
}

func (f *fakeLauncher) GetDomain(context.Context, *cmdproto.EmptyRequest) (*cmdproto.DomainResponse, error) {
	if f.noDomain {
		return &cmdproto.DomainResponse{Response: f.response()}, nil
	}
	return &cmdproto.DomainResponse{
		Response: f.response(),
		Domain:   `{"Spec":{"XMLName":{"Local":"domain"},"type":"kvm","name":"d8v-vm"}}`,
	}, nil
}

func (f *fakeLauncher) GetDomainStats(context.Context, *cmdproto.EmptyRequest) (*cmdproto.DomainStatsResponse, error) {
	if f.noDomain {
		return &cmdproto.DomainStatsResponse{Response: f.response()}, nil
	}
	return &cmdproto.DomainStatsResponse{Response: f.response(), DomainStats: `{"Name":"d8v-vm"}`}, nil
}

func (f *fakeLauncher) GetBlockJobsStatus(context.Context, *cmdproto.EmptyRequest) (*cmdproto.BlockJobsStatusResponse, error) {
	return &cmdproto.BlockJobsStatusResponse{
		Response:        f.response(),
		BlockJobsStatus: `{"return":[{"device":"disk0","type":"mirror"}]}`,
	}, nil
}

func (f *fakeLauncher) GetJobsStatus(context.Context, *cmdproto.EmptyRequest) (*cmdproto.JobsStatusResponse, error) {
	return &cmdproto.JobsStatusResponse{
		Response:   f.response(),
		JobsStatus: `{"return":[{"id":"job1","status":"running"}]}`,
	}, nil
}

func (f *fakeLauncher) GetGuestInfo(context.Context, *cmdproto.EmptyRequest) (*cmdproto.GuestInfoResponse, error) {
	return &cmdproto.GuestInfoResponse{Response: f.response(), GuestInfoResponse: `{"hostname":"guest-host"}`}, nil
}

func (f *fakeLauncher) GetUsers(context.Context, *cmdproto.EmptyRequest) (*cmdproto.GuestUserListResponse, error) {
	return &cmdproto.GuestUserListResponse{Response: f.response(), GuestUserListResponse: `[{"userName":"root"}]`}, nil
}

func (f *fakeLauncher) GetFilesystems(context.Context, *cmdproto.EmptyRequest) (*cmdproto.GuestFilesystemsResponse, error) {
	return &cmdproto.GuestFilesystemsResponse{
		Response:                 f.response(),
		GuestFilesystemsResponse: `[{"diskName":"vda1","mountPoint":"/boot"}]`,
	}, nil
}

func (f *fakeLauncher) Ping(context.Context, *cmdproto.EmptyRequest) (*cmdproto.Response, error) {
	return f.response(), nil
}

func (f *fakeLauncher) GuestPing(_ context.Context, in *cmdproto.GuestPingRequest) (*cmdproto.GuestPingResponse, error) {
	f.guestPingDomain = in.DomainName
	return &cmdproto.GuestPingResponse{Response: f.response()}, f.guestPingErr
}

func (f *fakeLauncher) GetQemuVersion(context.Context, *cmdproto.EmptyRequest) (*cmdproto.QemuVersionResponse, error) {
	return &cmdproto.QemuVersionResponse{Response: f.response(), Version: "9.2.0"}, nil
}

func (f *fakeLauncher) GetSEVInfo(context.Context, *cmdproto.EmptyRequest) (*cmdproto.SEVInfoResponse, error) {
	return &cmdproto.SEVInfoResponse{Response: f.response(), SevInfo: []byte(`{"pdh":"pdh-key"}`)}, nil
}

// serve starts the launcher on a unix socket and returns the socket path.
// Without the info service the client fails at once, before any command.
func serve(launcher *fakeLauncher, withInfo bool) string {
	socketPath := filepath.Join(GinkgoT().TempDir(), "s.sock")
	lis, err := net.Listen("unix", socketPath)
	Expect(err).NotTo(HaveOccurred())

	srv := grpc.NewServer()
	cmdproto.RegisterCmdServer(srv, launcher)
	if withInfo {
		infoproto.RegisterCmdInfoServer(srv, launcher)
	}
	go func() { _ = srv.Serve(lis) }()
	DeferCleanup(srv.Stop)

	return socketPath
}

// run executes vlctl with the arguments and returns what it printed to stdout.
func run(args ...string) (string, error) {
	r, w, err := os.Pipe()
	Expect(err).NotTo(HaveOccurred())

	stdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = stdout }()

	out := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		out <- string(b)
	}()

	cmd := NewVlctlCommand()
	cmd.SetArgs(args)
	cmdErr := cmd.ExecuteContext(context.Background())

	Expect(w.Close()).To(Succeed())
	return <-out, cmdErr
}

var _ = Describe("vlctl", func() {
	var (
		launcher   *fakeLauncher
		socketPath string
	)

	BeforeEach(func() {
		launcher = &fakeLauncher{}
		socketPath = serve(launcher, true)
	})

	vlctl := func(args ...string) (string, error) {
		return run(append([]string{"--socket", socketPath}, args...)...)
	}

	Describe("output formats", func() {
		It("prints the domain as XML by default", func() {
			out, err := vlctl("domain")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(ContainSubstring(`<domain type="kvm">`))
			Expect(out).To(ContainSubstring("<name>d8v-vm</name>"))
		})

		It("prints the domain as JSON", func() {
			out, err := vlctl("domain", "-o", "json")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(ContainSubstring(`"Name": "d8v-vm"`))
		})

		It("prints the domain as YAML", func() {
			out, err := vlctl("domain", "-o", "yaml")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(ContainSubstring("name: d8v-vm"))
		})
	})

	DescribeTable("prints the data from virt-launcher",
		func(expected string, args ...string) {
			out, err := vlctl(args...)
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(ContainSubstring(expected))
		},
		Entry("domain stats", `"Name": "d8v-vm"`, "domain", "stats", "-o", "json"),
		Entry("block jobs", `"device": "disk0"`, "domain", "block-jobs", "-o", "json"),
		Entry("jobs", `"status": "running"`, "domain", "jobs", "-o", "json"),
		Entry("guest info", `"hostname": "guest-host"`, "guest", "info", "-o", "json"),
		Entry("guest users", `"userName": "root"`, "guest", "users", "-o", "json"),
		Entry("guest filesystems", `"mountPoint": "/boot"`, "guest", "filesystems", "-o", "json"),
		Entry("ping", "PONG", "ping"),
		Entry("QEMU version", "9.2.0", "qemu", "version"),
		Entry("SEV info", `"pdh": "pdh-key"`, "sev", "-o", "json"),
	)

	It("pings the guest agent of the domain", func() {
		out, err := vlctl("guest", "ping", "--timeout", "1")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("PONG\n"))
		Expect(launcher.guestPingDomain).To(Equal("d8v-vm"))
	})

	It("reports a guest agent that does not answer", func() {
		launcher.guestPingErr = errors.New("agent not connected")

		_, err := vlctl("guest", "ping")
		Expect(err).To(MatchError(ContainSubstring("failed to ping")))
	})

	DescribeTable("reports a missing domain",
		func(expected string, args ...string) {
			launcher.noDomain = true

			_, err := vlctl(args...)
			Expect(err).To(MatchError(expected))
		},
		Entry("domain", "domain does not exist", "domain"),
		Entry("domain stats", "domain stats does not exist", "domain", "stats"),
		Entry("guest ping", "domain does not exist", "guest", "ping"),
	)

	DescribeTable("reports a failed virt-launcher call",
		func(expected string, args ...string) {
			launcher.fail = true

			_, err := vlctl(args...)
			Expect(err).To(MatchError(ContainSubstring(expected)))
		},
		Entry("domain", "failed to get domain", "domain"),
		Entry("domain stats", "failed to get domain stats", "domain", "stats"),
		Entry("block jobs", "failed to get block jobs status", "domain", "block-jobs"),
		Entry("jobs", "failed to get jobs status", "domain", "jobs"),
		Entry("guest info", "failed to get guest info", "guest", "info"),
		Entry("guest users", "failed to get users", "guest", "users"),
		Entry("guest filesystems", "failed to get filesystems", "guest", "filesystems"),
		Entry("guest ping", "failed to get domain", "guest", "ping"),
		Entry("ping", "failed to ping", "ping"),
		Entry("QEMU version", "failed to get QEMU version", "qemu", "version"),
		Entry("SEV info", "failed to get SEV info", "sev"),
	)

	commands := [][]string{
		{"domain"},
		{"domain", "stats"},
		{"domain", "block-jobs"},
		{"domain", "jobs"},
		{"guest", "info"},
		{"guest", "users"},
		{"guest", "filesystems"},
		{"guest", "ping"},
		{"ping"},
		{"qemu", "version"},
		{"sev"},
	}

	It("checks the options before it connects", func() {
		for _, args := range commands {
			_, err := vlctl(append(args, "-o", "toml")...)
			Expect(err).To(MatchError("unsupported output: toml"), "vlctl %v", args)

			_, err = run(append(args, "--socket", "")...)
			Expect(err).To(MatchError("socket cannot be empty"), "vlctl %v", args)
		}
	})

	It("reports a virt-launcher it cannot talk to", func() {
		socketPath = serve(&fakeLauncher{}, false)

		for _, args := range commands {
			_, err := vlctl(args...)
			Expect(err).To(MatchError(ContainSubstring("failed to create client")), "vlctl %v", args)
		}
	})

	It("rejects a non-XML output for the domain from a file", func() {
		_, err := vlctl("domain", "--from-file", "-o", "json")
		Expect(err).To(MatchError("output format must be xml when reading from file"))
	})
})

var _ = Describe("BaseOptions", func() {
	It("returns empty options for a context without them", func() {
		Expect(BaseOptionsFromContext(context.Background())).To(Equal(BaseOptions{}))
	})

	It("rejects an unknown output format when it marshals", func() {
		opts := BaseOptions{Output: "toml"}
		_, err := opts.MarshalOutput("data")
		Expect(err).To(MatchError("unknown output format: toml"))
	})

	It("reports data it cannot marshal", func() {
		opts := BaseOptions{Output: outputJson}
		Expect(marshalAndPrintOutput(&opts, func() {})).To(MatchError(ContainSubstring("failed to marshal output")))
	})
})
