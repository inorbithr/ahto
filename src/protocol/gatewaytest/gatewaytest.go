// Package gatewaytest is a real in-process gateway for the tests of its clients (the CLI and
// sdk/go/client): a task store behind protocol.ServeListener on a loopback port, and a proxy
// that cuts the answer of the first connection. Test code only.
package gatewaytest

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"

	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/record"
	"github.com/inorbithr/ahto/src/task"
)

// storedMemory is an in-memory request record that says it is stored (record.Stored): the
// test gateway never restarts, so its record is as good as one on disk, and it advertises
// that, as `ahto serve` does. Use plain record.NewMemory for a gateway that keeps nothing.
type storedMemory struct{ *record.Memory }

func (storedMemory) Stored() {}

// TaskGateway serves a task store (the task and the artifact service) through a gateway, as `ahto serve` does, and answers its
// address and the store.
func TaskGateway(t *testing.T) (addr string, st *task.Store) {
	t.Helper()
	st, err := task.Open(t.Context(), task.Settings{Path: filepath.Join(t.TempDir(), "tasks.duckdb")}, task.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv := task.NewServer(st, nil)
	local, err := srv.Local()
	if err != nil {
		t.Fatal(err)
	}
	artifacts, err := srv.Artifacts().Local()
	if err != nil {
		t.Fatal(err)
	}
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local, artifacts}, MCPResult: srv.Artifacts().MCPResult, Records: storedMemory{record.NewMemory()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() { _ = protocol.ServeListener(ctx, g, lis) }()
	return lis.Addr().String(), st
}

// DropFirstAnswer is the address of a proxy to the gateway at addr that cuts the first
// connection when the gateway's answer to the write starts: the HTTP/2 connection frames
// (settings, ping, window update) pass, so does everything on stream 1 (the GetInfo question
// the client asks first, see clientidem), and the first frame of the answer on any later
// stream closes both sides. The write is applied by then. Later connections pass through. conns counts the
// connections the proxy took.
func DropFirstAnswer(t *testing.T, addr string) (proxy string, conns *atomic.Int32) {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lis.Close() })
	conns = new(atomic.Int32)
	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			n := conns.Add(1)
			up, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
			if err != nil {
				_ = c.Close()
				continue
			}
			go func() { _, _ = io.Copy(up, c) }()
			if n == 1 {
				go func() {
					defer func() { _ = c.Close(); _ = up.Close() }()
					var h [9]byte
					for {
						if _, err := io.ReadFull(up, h[:]); err != nil {
							return
						}
						size := int(h[0])<<16 | int(h[1])<<8 | int(h[2])
						body := make([]byte, size)
						if _, err := io.ReadFull(up, body); err != nil {
							return
						}
						if h[3] != 4 && h[3] != 6 && h[3] != 8 && binary.BigEndian.Uint32(h[5:9])&0x7fffffff > 1 {
							return
						}
						if _, err := c.Write(append(h[:], body...)); err != nil {
							return
						}
					}
				}()
				continue
			}
			go func() { _, _ = io.Copy(c, up) }()
		}
	}()
	return lis.Addr().String(), conns
}

// Stub is a gateway of the AddTask write and of GetInfo that models the record rule of one
// generation of gateway, to test what a client does when a connection resets after the write
// was applied (as when the gateway restarted). KeepsRecord is what GetInfo advertises, and
// also what the stub does: true gives the first answer to a repeated key and applies once;
// false (a gateway from before the record, or one that keeps it in memory) ignores the key
// and applies every call. Drops is how many of the first AddTask calls apply the write and
// then end Unavailable with no detail.
type Stub struct {
	KeepsRecord bool
	Drops       int

	mu      sync.Mutex
	seen    map[string]bool
	Applies atomic.Int32 // writes applied
	Calls   atomic.Int32 // AddTask calls received
}

// Serve starts the stub and answers its address.
func (s *Stub) Serve(t *testing.T) string {
	t.Helper()
	s.seen = map[string]bool{}
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		method, _ := grpc.MethodFromServerStream(stream)
		if method == basev1.BaseService_GetInfo_FullMethodName {
			if err := stream.RecvMsg(&basev1.GetInfoRequest{}); err != nil {
				return err
			}
			return stream.SendMsg(&basev1.GetInfoResponse{KeepsRequestRecord: s.KeepsRecord})
		}
		if err := stream.RecvMsg(&taskv1.AddTaskRequest{}); err != nil {
			return err
		}
		md, _ := metadata.FromIncomingContext(stream.Context())
		key := ""
		if v := md.Get("idempotency-key"); len(v) > 0 {
			key = v[0]
		}
		n := int(s.Calls.Add(1))
		s.mu.Lock()
		replay := s.KeepsRecord && key != "" && s.seen[key]
		s.seen[key] = true
		s.mu.Unlock()
		if !replay {
			s.Applies.Add(1)
		}
		if n <= s.Drops {
			return status.Error(codes.Unavailable, "connection reset")
		}
		if replay {
			_ = stream.SetHeader(metadata.Pairs("idempotency-replayed", "true"))
		}
		return stream.SendMsg(&taskv1.AddTaskResponse{})
	}))
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}
