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

package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/rpc"
	"os"
	"path/filepath"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	cmdproto "vlctl/pkg/api/generated/cmd/proto"
	infoproto "vlctl/pkg/api/generated/info/proto"
)

var errTransport = errors.New("transport broken")

// fakeCmdClient returns the configured response and error for every call.
// The embedded interface is nil: a call of a method the client does not use panics.
type fakeCmdClient struct {
	cmdproto.CmdClient

	err       error
	domain    *cmdproto.DomainResponse
	stats     *cmdproto.DomainStatsResponse
	blockJobs *cmdproto.BlockJobsStatusResponse
	jobs      *cmdproto.JobsStatusResponse
	guestInfo *cmdproto.GuestInfoResponse
	users     *cmdproto.GuestUserListResponse
	fs        *cmdproto.GuestFilesystemsResponse
	ping      *cmdproto.Response
	qemu      *cmdproto.QemuVersionResponse
	sev       *cmdproto.SEVInfoResponse

	guestPingRequest  *cmdproto.GuestPingRequest
	guestPingDeadline time.Duration
}

func (f *fakeCmdClient) GetDomain(context.Context, *cmdproto.EmptyRequest, ...grpc.CallOption) (*cmdproto.DomainResponse, error) {
	return f.domain, f.err
}

func (f *fakeCmdClient) GetDomainStats(context.Context, *cmdproto.EmptyRequest, ...grpc.CallOption) (*cmdproto.DomainStatsResponse, error) {
	return f.stats, f.err
}

func (f *fakeCmdClient) GetBlockJobsStatus(context.Context, *cmdproto.EmptyRequest, ...grpc.CallOption) (*cmdproto.BlockJobsStatusResponse, error) {
	return f.blockJobs, f.err
}

func (f *fakeCmdClient) GetJobsStatus(context.Context, *cmdproto.EmptyRequest, ...grpc.CallOption) (*cmdproto.JobsStatusResponse, error) {
	return f.jobs, f.err
}

func (f *fakeCmdClient) GetGuestInfo(context.Context, *cmdproto.EmptyRequest, ...grpc.CallOption) (*cmdproto.GuestInfoResponse, error) {
	return f.guestInfo, f.err
}

func (f *fakeCmdClient) GetUsers(context.Context, *cmdproto.EmptyRequest, ...grpc.CallOption) (*cmdproto.GuestUserListResponse, error) {
	return f.users, f.err
}

func (f *fakeCmdClient) GetFilesystems(context.Context, *cmdproto.EmptyRequest, ...grpc.CallOption) (*cmdproto.GuestFilesystemsResponse, error) {
	return f.fs, f.err
}

func (f *fakeCmdClient) Ping(context.Context, *cmdproto.EmptyRequest, ...grpc.CallOption) (*cmdproto.Response, error) {
	return f.ping, f.err
}

func (f *fakeCmdClient) GuestPing(ctx context.Context, in *cmdproto.GuestPingRequest, _ ...grpc.CallOption) (*cmdproto.GuestPingResponse, error) {
	f.guestPingRequest = in
	if deadline, ok := ctx.Deadline(); ok {
		f.guestPingDeadline = time.Until(deadline)
	}
	return &cmdproto.GuestPingResponse{}, f.err
}

func (f *fakeCmdClient) GetQemuVersion(context.Context, *cmdproto.EmptyRequest, ...grpc.CallOption) (*cmdproto.QemuVersionResponse, error) {
	return f.qemu, f.err
}

func (f *fakeCmdClient) GetSEVInfo(context.Context, *cmdproto.EmptyRequest, ...grpc.CallOption) (*cmdproto.SEVInfoResponse, error) {
	return f.sev, f.err
}

var (
	ok     = &cmdproto.Response{Success: true}
	failed = &cmdproto.Response{Success: false, Message: "boom"}
)

type fakeInfoServer struct {
	infoproto.UnimplementedCmdInfoServer
	versions []uint32
}

func (s *fakeInfoServer) Info(context.Context, *infoproto.CmdInfoRequest) (*infoproto.CmdInfoResponse, error) {
	return &infoproto.CmdInfoResponse{SupportedCmdVersions: s.versions}, nil
}

type fakeCmdServer struct {
	cmdproto.UnimplementedCmdServer
}

func (s *fakeCmdServer) Ping(context.Context, *cmdproto.EmptyRequest) (*cmdproto.Response, error) {
	return ok, nil
}

// startServer serves the launcher API on a unix socket and returns the socket path.
// A nil info server leaves the Info method unregistered.
func startServer(info infoproto.CmdInfoServer) string {
	socketPath := filepath.Join(GinkgoT().TempDir(), "s.sock")
	lis, err := net.Listen("unix", socketPath)
	Expect(err).NotTo(HaveOccurred())

	srv := grpc.NewServer()
	if info != nil {
		infoproto.RegisterCmdInfoServer(srv, info)
	}
	cmdproto.RegisterCmdServer(srv, &fakeCmdServer{})
	go func() { _ = srv.Serve(lis) }()
	DeferCleanup(srv.Stop)

	return socketPath
}

var _ = Describe("NewClient", func() {
	It("returns a working client when the server supports version 1", func() {
		socketPath := startServer(&fakeInfoServer{versions: []uint32{1}})

		c, err := NewClient(socketPath)
		Expect(err).NotTo(HaveOccurred())
		defer c.Close()

		Expect(c.Ping()).To(Succeed())
	})

	It("fails when the server has no compatible version", func() {
		socketPath := startServer(&fakeInfoServer{versions: []uint32{2, 3}})

		_, err := NewClient(socketPath)
		Expect(err).To(MatchError(ContainSubstring("no compatible version found")))
	})

	It("fails when the server does not answer the version request", func() {
		socketPath := startServer(nil)

		_, err := NewClient(socketPath)
		Expect(err).To(MatchError(ContainSubstring("could not check cmd server version")))
	})

	It("fails when the socket does not exist", func() {
		_, err := NewClient(filepath.Join(GinkgoT().TempDir(), "missing.sock"))
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("DialSocketWithTimeout", func() {
	It("connects with an extra timeout", func() {
		socketPath := startServer(&fakeInfoServer{versions: []uint32{1}})

		conn, err := DialSocketWithTimeout(socketPath, 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(conn.GetState()).To(Equal(connectivity.Ready))
		Expect(conn.Close()).To(Succeed())
	})
})

var _ = Describe("GetHighestCompatibleVersion", func() {
	It("selects the highest version that both sides support", func() {
		Expect(GetHighestCompatibleVersion([]uint32{1, 3, 2}, []uint32{1, 2})).To(Equal(uint32(2)))
	})

	It("fails when the sides have no common version", func() {
		_, err := GetHighestCompatibleVersion([]uint32{2}, []uint32{1})
		Expect(err).To(MatchError(ContainSubstring("no compatible version found")))
	})
})

var _ = Describe("Error helpers", func() {
	DescribeTable("IsDisconnected",
		func(err error, expected bool) {
			Expect(IsDisconnected(err)).To(Equal(expected))
		},
		Entry("nil", nil, false),
		Entry("rpc shutdown", rpc.ErrShutdown, true),
		Entry("wrapped unexpected EOF", fmt.Errorf("read: %w", io.ErrUnexpectedEOF), true),
		Entry("EOF", io.EOF, true),
		Entry("connection reset by peer",
			&net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ECONNRESET)}, true),
		Entry("other syscall error",
			&net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.EPIPE)}, false),
		Entry("canceled gRPC call", status.Error(codes.Canceled, "closing"), true),
		Entry("other gRPC code", status.Error(codes.Internal, "internal"), false),
		Entry("plain error", errTransport, false),
	)

	DescribeTable("IsUnimplemented",
		func(err error, expected bool) {
			Expect(IsUnimplemented(err)).To(Equal(expected))
		},
		Entry("unimplemented", status.Error(codes.Unimplemented, "no"), true),
		Entry("other gRPC code", status.Error(codes.Internal, "internal"), false),
		Entry("plain error", errTransport, false),
	)

	It("passes a disconnect error through", func() {
		Expect(handleError(io.EOF, "Cmd", nil)).To(Equal(io.EOF))
	})

	It("passes an unimplemented error through", func() {
		err := status.Error(codes.Unimplemented, "no")
		Expect(handleError(err, "Cmd", nil)).To(Equal(err))
	})

	It("wraps an unknown error with the command name", func() {
		Expect(handleError(errTransport, "Cmd", nil)).To(
			MatchError("unknown error encountered sending command Cmd: transport broken"))
	})

	It("reports a failed server response", func() {
		Expect(handleError(nil, "Cmd", failed)).To(MatchError(`server error. command Cmd failed: "boom"`))
	})

	It("accepts a successful or missing response", func() {
		Expect(handleError(nil, "Cmd", ok)).To(Succeed())
		Expect(handleError(nil, "Cmd", nil)).To(Succeed())
	})
})

var _ = Describe("VirtLauncherClient", func() {
	var fake *fakeCmdClient

	newClient := func() LauncherClient {
		return newV1Client(fake, nil)
	}

	BeforeEach(func() {
		fake = &fakeCmdClient{}
	})

	Describe("GetDomain", func() {
		It("decodes the domain", func() {
			fake.domain = &cmdproto.DomainResponse{Response: ok, Domain: `{"Spec":{"name":"vm"}}`}

			domain, exists, err := newClient().GetDomain()
			Expect(err).NotTo(HaveOccurred())
			Expect(exists).To(BeTrue())
			Expect(domain.Spec.Name).To(Equal("vm"))
		})

		It("reports a missing domain", func() {
			fake.domain = &cmdproto.DomainResponse{Response: ok}

			domain, exists, err := newClient().GetDomain()
			Expect(err).NotTo(HaveOccurred())
			Expect(exists).To(BeFalse())
			Expect(domain).NotTo(BeNil())
		})

		It("returns nothing for an empty reply", func() {
			domain, exists, err := newClient().GetDomain()
			Expect(err).NotTo(HaveOccurred())
			Expect(exists).To(BeFalse())
			Expect(domain).To(BeNil())
		})

		It("fails on a server error", func() {
			fake.domain = &cmdproto.DomainResponse{Response: failed}

			_, _, err := newClient().GetDomain()
			Expect(err).To(MatchError(ContainSubstring("command GetDomain failed")))
		})

		It("fails on a transport error", func() {
			fake.err = errTransport

			_, _, err := newClient().GetDomain()
			Expect(err).To(MatchError(ContainSubstring("sending command GetDomain")))
		})

		It("fails on a malformed domain", func() {
			fake.domain = &cmdproto.DomainResponse{Response: ok, Domain: "{"}

			_, _, err := newClient().GetDomain()
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("GetDomainStats", func() {
		It("decodes the stats", func() {
			fake.stats = &cmdproto.DomainStatsResponse{Response: ok, DomainStats: `{"Name":"vm"}`}

			stats, exists, err := newClient().GetDomainStats()
			Expect(err).NotTo(HaveOccurred())
			Expect(exists).To(BeTrue())
			Expect(stats.Name).To(Equal("vm"))
		})

		It("reports missing stats", func() {
			fake.stats = &cmdproto.DomainStatsResponse{Response: ok}

			_, exists, err := newClient().GetDomainStats()
			Expect(err).NotTo(HaveOccurred())
			Expect(exists).To(BeFalse())
		})

		It("fails on a server error", func() {
			fake.stats = &cmdproto.DomainStatsResponse{Response: failed}

			_, _, err := newClient().GetDomainStats()
			Expect(err).To(MatchError(ContainSubstring("command GetDomainStats failed")))
		})

		It("fails on malformed stats", func() {
			fake.stats = &cmdproto.DomainStatsResponse{Response: ok, DomainStats: "{"}

			_, _, err := newClient().GetDomainStats()
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("GetBlockJobsStatus", func() {
		It("decodes the block jobs", func() {
			fake.blockJobs = &cmdproto.BlockJobsStatusResponse{
				Response:        ok,
				BlockJobsStatus: `{"return":[{"device":"disk0","type":"mirror","offset":5,"len":10}],"id":"q1"}`,
			}

			jobs, err := newClient().GetBlockJobsStatus()
			Expect(err).NotTo(HaveOccurred())
			Expect(jobs.ID).To(Equal("q1"))
			Expect(jobs.Return).To(HaveLen(1))
			Expect(jobs.Return[0].Device).To(Equal("disk0"))
			Expect(jobs.Return[0].Offset).To(Equal(int64(5)))
		})

		It("returns an empty status for an empty payload", func() {
			fake.blockJobs = &cmdproto.BlockJobsStatusResponse{Response: ok}

			jobs, err := newClient().GetBlockJobsStatus()
			Expect(err).NotTo(HaveOccurred())
			Expect(jobs.Return).To(BeEmpty())
		})

		It("fails on a server error", func() {
			fake.blockJobs = &cmdproto.BlockJobsStatusResponse{Response: failed}

			_, err := newClient().GetBlockJobsStatus()
			Expect(err).To(MatchError(ContainSubstring("command GetBlockJobsStatus failed")))
		})

		It("fails on a malformed payload", func() {
			fake.blockJobs = &cmdproto.BlockJobsStatusResponse{Response: ok, BlockJobsStatus: "{"}

			_, err := newClient().GetBlockJobsStatus()
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("GetJobsStatus", func() {
		It("decodes the jobs", func() {
			fake.jobs = &cmdproto.JobsStatusResponse{
				Response:   ok,
				JobsStatus: `{"return":[{"id":"job1","status":"running","current-progress":3,"total-progress":9}]}`,
			}

			jobs, err := newClient().GetJobsStatus()
			Expect(err).NotTo(HaveOccurred())
			Expect(jobs.Return).To(HaveLen(1))
			Expect(jobs.Return[0].Status).To(Equal("running"))
			Expect(jobs.Return[0].TotalProgress).To(Equal(int64(9)))
		})

		It("returns an empty status for an empty payload", func() {
			fake.jobs = &cmdproto.JobsStatusResponse{Response: ok}

			jobs, err := newClient().GetJobsStatus()
			Expect(err).NotTo(HaveOccurred())
			Expect(jobs.Return).To(BeEmpty())
		})

		It("fails on a server error", func() {
			fake.jobs = &cmdproto.JobsStatusResponse{Response: failed}

			_, err := newClient().GetJobsStatus()
			Expect(err).To(MatchError(ContainSubstring("command GetJobsStatus failed")))
		})

		It("fails on a malformed payload", func() {
			fake.jobs = &cmdproto.JobsStatusResponse{Response: ok, JobsStatus: "{"}

			_, err := newClient().GetJobsStatus()
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("GetGuestInfo", func() {
		It("decodes the guest info", func() {
			fake.guestInfo = &cmdproto.GuestInfoResponse{Response: ok, GuestInfoResponse: `{"hostname":"guest"}`}

			info, err := newClient().GetGuestInfo()
			Expect(err).NotTo(HaveOccurred())
			Expect(info.Hostname).To(Equal("guest"))
		})

		It("returns empty info for an empty payload", func() {
			fake.guestInfo = &cmdproto.GuestInfoResponse{Response: ok}

			info, err := newClient().GetGuestInfo()
			Expect(err).NotTo(HaveOccurred())
			Expect(info.Hostname).To(BeEmpty())
		})

		It("fails on a server error", func() {
			fake.guestInfo = &cmdproto.GuestInfoResponse{Response: failed}

			_, err := newClient().GetGuestInfo()
			Expect(err).To(MatchError(ContainSubstring("command GetGuestInfo failed")))
		})

		It("fails on a malformed payload", func() {
			fake.guestInfo = &cmdproto.GuestInfoResponse{Response: ok, GuestInfoResponse: "{"}

			_, err := newClient().GetGuestInfo()
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("GetUsers", func() {
		It("decodes the users", func() {
			fake.users = &cmdproto.GuestUserListResponse{Response: ok, GuestUserListResponse: `[{"userName":"root"}]`}

			users, err := newClient().GetUsers()
			Expect(err).NotTo(HaveOccurred())
			Expect(users.Items).To(HaveLen(1))
			Expect(users.Items[0].UserName).To(Equal("root"))
		})

		It("returns an empty list for an empty payload", func() {
			fake.users = &cmdproto.GuestUserListResponse{Response: ok}

			users, err := newClient().GetUsers()
			Expect(err).NotTo(HaveOccurred())
			Expect(users.Items).To(BeEmpty())
		})

		It("fails on a server error", func() {
			fake.users = &cmdproto.GuestUserListResponse{Response: failed}

			_, err := newClient().GetUsers()
			Expect(err).To(MatchError(ContainSubstring("command GetUsers failed")))
		})

		It("fails on a malformed payload", func() {
			fake.users = &cmdproto.GuestUserListResponse{Response: ok, GuestUserListResponse: "{"}

			_, err := newClient().GetUsers()
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("GetFilesystems", func() {
		It("decodes the filesystems", func() {
			fake.fs = &cmdproto.GuestFilesystemsResponse{
				Response:                 ok,
				GuestFilesystemsResponse: `[{"diskName":"vda1","mountPoint":"/"}]`,
			}

			fs, err := newClient().GetFilesystems()
			Expect(err).NotTo(HaveOccurred())
			Expect(fs.Items).To(HaveLen(1))
			Expect(fs.Items[0].MountPoint).To(Equal("/"))
		})

		It("returns an empty list for an empty payload", func() {
			fake.fs = &cmdproto.GuestFilesystemsResponse{Response: ok}

			fs, err := newClient().GetFilesystems()
			Expect(err).NotTo(HaveOccurred())
			Expect(fs.Items).To(BeEmpty())
		})

		It("fails on a server error", func() {
			fake.fs = &cmdproto.GuestFilesystemsResponse{Response: failed}

			_, err := newClient().GetFilesystems()
			Expect(err).To(MatchError(ContainSubstring("command GetFilesystems failed")))
		})

		It("fails on a malformed payload", func() {
			fake.fs = &cmdproto.GuestFilesystemsResponse{Response: ok, GuestFilesystemsResponse: "{"}

			_, err := newClient().GetFilesystems()
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("Ping", func() {
		It("succeeds on a successful response", func() {
			fake.ping = ok
			Expect(newClient().Ping()).To(Succeed())
		})

		It("fails on a server error", func() {
			fake.ping = failed
			Expect(newClient().Ping()).To(MatchError(ContainSubstring("command Ping failed")))
		})
	})

	Describe("GuestPing", func() {
		It("sends the domain name and gives the call more time than the ping timeout", func() {
			Expect(newClient().GuestPing("vm", 10)).To(Succeed())

			Expect(fake.guestPingRequest.DomainName).To(Equal("vm"))
			Expect(fake.guestPingRequest.TimeoutSeconds).To(Equal(int32(10)))
			Expect(fake.guestPingDeadline).To(BeNumerically(">", 10*time.Second))
			Expect(fake.guestPingDeadline).To(BeNumerically("<=", 10*time.Second+shortTimeout))
		})

		It("returns the call error as is", func() {
			fake.err = errTransport
			Expect(newClient().GuestPing("vm", 1)).To(Equal(errTransport))
		})
	})

	Describe("GetQemuVersion", func() {
		It("returns the version", func() {
			fake.qemu = &cmdproto.QemuVersionResponse{Response: ok, Version: "9.2.0"}

			Expect(newClient().GetQemuVersion()).To(Equal("9.2.0"))
		})

		It("fails on an empty version", func() {
			fake.qemu = &cmdproto.QemuVersionResponse{Response: ok}

			_, err := newClient().GetQemuVersion()
			Expect(err).To(MatchError("error getting the qemu version"))
		})

		It("fails on a server error", func() {
			fake.qemu = &cmdproto.QemuVersionResponse{Response: failed}

			_, err := newClient().GetQemuVersion()
			Expect(err).To(MatchError(ContainSubstring("command GetQemuVersion failed")))
		})
	})

	Describe("GetSEVInfo", func() {
		It("decodes the SEV platform info", func() {
			fake.sev = &cmdproto.SEVInfoResponse{Response: ok, SevInfo: []byte(`{"pdh":"key"}`)}

			info, err := newClient().GetSEVInfo()
			Expect(err).NotTo(HaveOccurred())
			Expect(info.PDH).To(Equal("key"))
		})

		It("fails on a server error", func() {
			fake.sev = &cmdproto.SEVInfoResponse{Response: failed}

			_, err := newClient().GetSEVInfo()
			Expect(err).To(MatchError(ContainSubstring("command GetSEVInfo failed")))
		})

		It("fails on a malformed payload", func() {
			fake.sev = &cmdproto.SEVInfoResponse{Response: ok, SevInfo: []byte("{")}

			_, err := newClient().GetSEVInfo()
			Expect(err).To(HaveOccurred())
		})
	})

	It("closes the connection", func() {
		conn, err := grpc.NewClient("passthrough:///unused", grpc.WithTransportCredentials(insecure.NewCredentials()))
		Expect(err).NotTo(HaveOccurred())

		newV1Client(fake, conn).Close()
		Expect(conn.GetState()).To(Equal(connectivity.Shutdown))
	})
})
