package protocol

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	rpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/0x19/ahto/src/base"
	"github.com/0x19/ahto/src/pb"
	basev1 "github.com/0x19/ahto/src/pb/ahto/base/v1"
	"github.com/0x19/ahto/src/protocol/transcode"
)

const (
	// loadTimeout bounds reading the descriptors of one backend.
	loadTimeout = 5 * time.Second
	// retryEvery is the shortest time between two tries to load a backend that failed.
	retryEvery = 5 * time.Second
)

// Options is what the gateway needs besides its settings.
type Options struct {
	// Version and Environment are reported by the base service and the MCP server.
	Version, Environment string
	// Logger receives one line per forwarded call and the registry's warnings.
	Logger zerolog.Logger
}

// Gateway holds the backends and the table of what they offer.
type Gateway struct {
	settings Settings
	opts     Options
	backends []*backend // base first, then by name; the slice never changes
	inproc   *grpc.Server
	ctx      context.Context
	cancel   context.CancelFunc

	mu      sync.Mutex // guards the mutable fields of the backends and lastTry
	lastTry time.Time
	table   atomic.Pointer[table]
}

// backend is one gRPC server. name, address, descriptors, timeout and conn are set once.
type backend struct {
	name, address, descriptors string
	timeout                    time.Duration
	conn                       *grpc.ClientConn

	services []protoreflect.ServiceDescriptor
	err      error
	loaded   bool
}

// table is one consistent view of the backends: surfaces load it once per request.
type table struct {
	rpcs     []*transcode.Rpc
	tools    []*mcp.Tool // the listed tools, by name
	backends []backendStatus
	failed   bool
	mcp      *mcp.Server
}

type backendStatus struct {
	backend  *backend
	services []string
	err      string
	loaded   bool
}

// New connects the backends of the settings and the built-in base service, and reads
// their descriptors. A backend whose descriptors cannot be read does not stop the
// gateway: it is reported as not ready, has no tools, and is tried again later.
func New(ctx context.Context, settings Settings, opts Options) (*Gateway, error) {
	settings.SetDefaults()
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	g := &Gateway{settings: settings, opts: opts}
	g.ctx, g.cancel = context.WithCancel(context.WithoutCancel(ctx))

	// The base service runs in this process, on a listener that lives in memory.
	lis := bufconn.Listen(1 << 20)
	g.inproc = grpc.NewServer()
	basev1.RegisterBaseServiceServer(g.inproc, &base.Service{Version: opts.Version, Environment: opts.Environment, Backends: g.Backends})
	go func() { _ = g.inproc.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///"+BaseBackend,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		g.Close()
		return nil, fmt.Errorf("protocol: base service: %w", err)
	}
	g.backends = append(g.backends, &backend{name: BaseBackend, address: "in-process", descriptors: DescriptorsEmbedded, timeout: DefaultTimeout, conn: conn})

	for _, name := range slices.Sorted(maps.Keys(settings.Services)) {
		svc := settings.Services[name]
		conn, err := grpc.NewClient(svc.Address, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			g.Close()
			return nil, fmt.Errorf("protocol.services.%s.address %q: %w", name, svc.Address, err)
		}
		b := &backend{name: name, address: svc.Address, descriptors: svc.Descriptors, timeout: svc.Timeout, conn: conn}
		if b.descriptors == "" {
			b.descriptors = DescriptorsReflection
		}
		if b.timeout == 0 {
			b.timeout = DefaultTimeout
		}
		g.backends = append(g.backends, b)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.load(ctx)
	return g, nil
}

// Close stops the base service and closes every connection.
func (g *Gateway) Close() {
	g.cancel()
	for _, b := range g.backends {
		_ = b.conn.Close()
	}
	if g.inproc != nil {
		g.inproc.Stop()
	}
}

// Refresh tries again the backends whose descriptors could not be read, at most once
// per retryEvery, and rebuilds the table when it did.
func (g *Gateway) Refresh(ctx context.Context) {
	if !g.mu.TryLock() {
		return
	}
	defer g.mu.Unlock()
	if time.Since(g.lastTry) < retryEvery {
		return
	}
	g.load(ctx)
}

// refreshSoon starts a Refresh in the background when a backend is waiting for one.
func (g *Gateway) refreshSoon() {
	if g.table.Load().failed {
		go g.Refresh(g.ctx)
	}
}

// load reads the descriptors of every backend that has none and stores a new table.
// The caller holds g.mu.
func (g *Gateway) load(ctx context.Context) {
	g.lastTry = time.Now()
	for _, b := range g.backends {
		if b.loaded {
			continue
		}
		lctx, cancel := context.WithTimeout(ctx, loadTimeout)
		b.services, b.err = b.describe(lctx)
		cancel()
		b.loaded = b.err == nil
		if b.err != nil {
			g.opts.Logger.Warn().Str("backend", b.name).Str("address", b.address).Err(b.err).Msg("backend has no descriptors; it has no tools until they load")
		}
	}

	t := &table{}
	byName := map[string]*transcode.Rpc{}
	for _, b := range g.backends {
		st := backendStatus{backend: b, loaded: b.loaded}
		if b.err != nil {
			st.err = b.err.Error()
			t.failed = true
		}
		rpcs, err := transcode.Rpcs(b.name, b.services)
		if err != nil {
			st.err, st.loaded, rpcs = err.Error(), false, nil
			g.opts.Logger.Warn().Str("backend", b.name).Err(err).Msg("backend has a route the gateway cannot read")
		}
		if st.loaded {
			for _, sd := range b.services {
				st.services = append(st.services, string(sd.FullName()))
			}
		}
		for i := range rpcs {
			rpc := &rpcs[i]
			if _, taken := byName[rpc.Tool]; taken {
				// Two services of one backend have a method of the same name.
				long := b.name + "_" + transcode.Snake(string(rpc.Method.Parent().Name())) + "_" + transcode.Snake(string(rpc.Method.Name()))
				g.opts.Logger.Warn().Str("tool", rpc.Tool).Str("renamed", long).Str("rpc", rpc.FullMethod()).Msg("tool name is taken")
				rpc.Tool = long
			}
			if _, taken := byName[rpc.Tool]; taken {
				g.opts.Logger.Warn().Str("tool", rpc.Tool).Str("rpc", rpc.FullMethod()).Msg("tool name is taken; the rpc is left out")
				continue
			}
			byName[rpc.Tool] = rpc
			t.rpcs = append(t.rpcs, rpc)
		}
		t.backends = append(t.backends, st)
	}
	g.buildMCP(t)
	g.table.Store(t)
}

// Backends reports every backend and whether it is ready: its descriptors are loaded
// and its connection is not failing. A connection that was never used counts as ready.
func (g *Gateway) Backends() []*basev1.Backend {
	t := g.table.Load()
	if t == nil {
		return nil
	}
	out := make([]*basev1.Backend, len(t.backends))
	for i, st := range t.backends {
		state := st.backend.conn.GetState()
		out[i] = &basev1.Backend{
			Name:     st.backend.name,
			Address:  st.backend.address,
			Services: st.services,
			Ready:    st.loaded && state != connectivity.TransientFailure && state != connectivity.Shutdown,
			Error:    st.err,
		}
	}
	return out
}

// describe reads the service descriptors of the backend from where its config says.
func (b *backend) describe(ctx context.Context) ([]protoreflect.ServiceDescriptor, error) {
	switch b.descriptors {
	case DescriptorsReflection:
		return reflectServices(ctx, b.conn)
	case DescriptorsEmbedded:
		files, err := pb.Files()
		if err != nil {
			return nil, err
		}
		return services(files), nil
	}
	raw, err := os.ReadFile(b.descriptors) //nolint:gosec // the path comes from the operator's config
	if err != nil {
		return nil, err
	}
	files, err := pb.ParseFiles(raw)
	if err != nil {
		return nil, err
	}
	return services(files), nil
}

// services lists every service of a set of files, by full name.
func services(files *protoregistry.Files) []protoreflect.ServiceDescriptor {
	var out []protoreflect.ServiceDescriptor
	files.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		for i := range fd.Services().Len() {
			out = append(out, fd.Services().Get(i))
		}
		return true
	})
	slices.SortFunc(out, func(a, b protoreflect.ServiceDescriptor) int {
		return strings.Compare(string(a.FullName()), string(b.FullName()))
	})
	return out
}

// reflectServices asks a backend for its services over gRPC reflection (v1), leaving
// out reflection and health themselves.
func reflectServices(ctx context.Context, conn *grpc.ClientConn) ([]protoreflect.ServiceDescriptor, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := rpb.NewServerReflectionClient(conn).ServerReflectionInfo(ctx)
	if err != nil {
		return nil, fmt.Errorf("reflection: %w", err)
	}
	ask := func(req *rpb.ServerReflectionRequest) (*rpb.ServerReflectionResponse, error) {
		if err := stream.Send(req); err != nil {
			return nil, fmt.Errorf("reflection: %w", err)
		}
		resp, err := stream.Recv()
		if err != nil {
			return nil, fmt.Errorf("reflection: %w", err)
		}
		if e := resp.GetErrorResponse(); e != nil {
			return nil, fmt.Errorf("reflection: %s", e.GetErrorMessage())
		}
		return resp, nil
	}

	resp, err := ask(&rpb.ServerReflectionRequest{MessageRequest: &rpb.ServerReflectionRequest_ListServices{}})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, s := range resp.GetListServicesResponse().GetService() {
		if n := s.GetName(); !strings.HasPrefix(n, "grpc.reflection.") && !strings.HasPrefix(n, "grpc.health.") {
			names = append(names, n)
		}
	}
	slices.Sort(names)

	seen := map[string]*descriptorpb.FileDescriptorProto{}
	add := func(resp *rpb.ServerReflectionResponse) error {
		for _, raw := range resp.GetFileDescriptorResponse().GetFileDescriptorProto() {
			fd := &descriptorpb.FileDescriptorProto{}
			if err := proto.Unmarshal(raw, fd); err != nil {
				return fmt.Errorf("reflection: %w", err)
			}
			seen[fd.GetName()] = fd
		}
		return nil
	}
	for _, n := range names {
		resp, err := ask(&rpb.ServerReflectionRequest{MessageRequest: &rpb.ServerReflectionRequest_FileContainingSymbol{FileContainingSymbol: n}})
		if err != nil {
			return nil, err
		}
		if err := add(resp); err != nil {
			return nil, err
		}
	}
	// A server may answer with the one file only: fetch the imports it left out.
	for {
		var missing []string
		for _, fd := range seen {
			for _, dep := range fd.GetDependency() {
				if _, ok := seen[dep]; !ok {
					missing = append(missing, dep)
				}
			}
		}
		if len(missing) == 0 {
			break
		}
		for _, dep := range missing {
			resp, err := ask(&rpb.ServerReflectionRequest{MessageRequest: &rpb.ServerReflectionRequest_FileByFilename{FileByFilename: dep}})
			if err != nil {
				return nil, err
			}
			if err := add(resp); err != nil {
				return nil, err
			}
			if _, ok := seen[dep]; !ok {
				return nil, fmt.Errorf("reflection: the backend did not send %s", dep)
			}
		}
	}

	set := &descriptorpb.FileDescriptorSet{}
	for _, name := range slices.Sorted(maps.Keys(seen)) {
		set.File = append(set.File, seen[name])
	}
	files, err := protodesc.NewFiles(set)
	if err != nil {
		return nil, fmt.Errorf("reflection: %w", err)
	}
	out := make([]protoreflect.ServiceDescriptor, 0, len(names))
	for _, n := range names {
		d, err := files.FindDescriptorByName(protoreflect.FullName(n))
		if err != nil {
			return nil, fmt.Errorf("reflection: %w", err)
		}
		sd, ok := d.(protoreflect.ServiceDescriptor)
		if !ok {
			return nil, errors.New("reflection: " + n + " is not a service")
		}
		out = append(out, sd)
	}
	return out, nil
}
