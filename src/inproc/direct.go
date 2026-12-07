package inproc

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/encoding/proto"
	"google.golang.org/grpc/mem"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// Direct is a unary channel to the Pipe's server that calls the handler in the caller's
// goroutine: no HTTP/2 frames, no transport, no second goroutine (atlas/rfc/0043, D4).
// What the handler and the caller see is what they see over Pipe.Conn:
//
//   - the server's unary interceptors run, in the order given to New;
//   - the handler reads the incoming metadata the bufconn server would build from the
//     outgoing metadata in ctx, and nothing else of the caller's ctx: a fresh context
//     carries only the caller's deadline and cancellation, so a gateway calling with an
//     external caller's server context does not hand that caller's metadata through;
//   - grpc.SetHeader, SendHeader and SetTrailer work, and grpc.Header and grpc.Trailer
//     call options receive them;
//   - errors are the same status, code and message, size limits included: the server's
//     receive limit on the request, the client's (4 MiB unless the call option says
//     otherwise) on the reply.
//
// Aliasing: the request is encoded and decoded once, and so is the reply, with grpc's own
// proto codec. Handing the caller's message to the handler (or the handler's reply to the
// caller) would share memory a handler may keep or a caller may change, and the gateway
// sends a dynamicpb request and wants a dynamicpb reply while the handler speaks the
// generated types, which proto.Merge cannot copy across. Going through the codec keeps
// UTF-8 validation, the size limits and every error text identical to the bufconn path.
// BenchmarkDirect measures what the copy costs.
//
// One difference remains, by design: the call returns when the handler does. A handler
// that ignores its ctx holds the caller past its deadline, where bufconn would return at
// the deadline and leave the handler running.
//
// Streams, methods no service registered through Pipe.RegisterService, and calls after
// Close go to Pipe.Conn.
type Direct struct {
	conn    *grpc.ClientConn
	codec   encoding.CodecV2
	maxRecv int // the server's limit on a request
	unary   grpc.UnaryServerInterceptor

	mu      sync.RWMutex
	methods map[string]direct // by full method, "/pkg.Service/Method"
	closed  atomic.Bool
}

// direct is one unary method a service registered.
type direct struct {
	impl any
	desc *grpc.MethodDesc
}

// DefaultMaxRecv is grpc's default receive limit, on the server and on the client: the
// most a message of a loopback call may be unless a call or Option says more. The
// protocol package's MaxBodyBytes is this number, so a limit that is built on it (a
// built-in's largest answer) cannot drift from the loopback's.
const DefaultMaxRecv = 4 << 20

func newDirect(conn *grpc.ClientConn, c config) *Direct {
	return &Direct{conn: conn, codec: encoding.GetCodecV2(proto.Name), maxRecv: c.maxRecv, unary: chain(c.unary), methods: map[string]direct{}}
}

// register records the unary methods of a service.
func (d *Direct) register(sd *grpc.ServiceDesc, impl any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range sd.Methods {
		d.methods["/"+sd.ServiceName+"/"+sd.Methods[i].MethodName] = direct{impl: impl, desc: &sd.Methods[i]}
	}
}

// NewStream opens the stream on Pipe.Conn: Direct carries unary calls only.
func (d *Direct) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	return d.conn.NewStream(ctx, desc, method, opts...)
}

// Invoke calls the unary method in this goroutine.
func (d *Direct) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	d.mu.RLock()
	m, ok := d.methods[method]
	d.mu.RUnlock()
	if !ok || d.closed.Load() {
		return d.conn.Invoke(ctx, method, args, reply, opts...)
	}

	var header, trailer *metadata.MD
	maxRecv, maxSend := DefaultMaxRecv, math.MaxInt32
	for _, o := range opts {
		switch o := o.(type) {
		case grpc.HeaderCallOption:
			header = o.HeaderAddr
		case grpc.TrailerCallOption:
			trailer = o.TrailerAddr
		case grpc.MaxRecvMsgSizeCallOption:
			maxRecv = o.MaxRecvMsgSize
		case grpc.MaxSendMsgSizeCallOption:
			maxSend = o.MaxSendMsgSize
		}
	}

	// The client: outgoing metadata, then the request.
	out, _ := metadata.FromOutgoingContext(ctx)
	if err := validate(out); err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	if err := ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	req, err := d.codec.Marshal(args)
	if err != nil {
		return status.Errorf(codes.Internal, "grpc: error while marshaling: %v", err)
	}
	defer req.Free()
	if n := req.Len(); n > maxSend {
		return status.Errorf(codes.ResourceExhausted, "trying to send message larger than max (%d vs. %d)", n, maxSend)
	}

	// The server: a context of its own, ended with the caller's.
	sctx, cancel := context.WithCancel(context.Background())
	if dl, ok := ctx.Deadline(); ok {
		sctx, cancel = context.WithDeadline(context.Background(), dl)
	}
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	stream := &stream{method: method}
	sctx = metadata.NewIncomingContext(sctx, incoming(out))
	sctx = grpc.NewContextWithServerTransportStream(sctx, stream)
	sctx = peer.NewContext(sctx, &peer.Peer{Addr: addr{}, LocalAddr: addr{}})
	dec := func(v any) error {
		if n := req.Len(); n > d.maxRecv {
			return status.Errorf(codes.ResourceExhausted, "grpc: received message larger than max (%d vs. %d)", n, d.maxRecv)
		}
		if err := d.codec.Unmarshal(req, v); err != nil {
			return status.Errorf(codes.Internal, "grpc: failed to unmarshal the received message: %v", err)
		}
		return nil
	}
	answer, err := m.desc.Handler(m.impl, sctx, dec, d.unary)
	var res mem.BufferSlice
	if err == nil {
		if res, err = d.codec.Marshal(answer); err != nil {
			err = status.Errorf(codes.Internal, "grpc: error while marshaling: %v", err)
		}
		defer res.Free()
	}
	if err != nil {
		if _, ok := status.FromError(err); !ok {
			err = status.FromContextError(err).Err()
		}
	}
	stream.done(header, trailer)

	// The client again: its own ctx ends the call first, then the reply.
	if cerr := ctx.Err(); cerr != nil {
		return status.FromContextError(cerr).Err()
	}
	if err != nil {
		return err
	}
	if n := res.Len(); n > maxRecv {
		return status.Errorf(codes.ResourceExhausted, "grpc: received message larger than max (%d vs. %d)", n, maxRecv)
	}
	if err := d.codec.Unmarshal(res, reply); err != nil {
		return status.Errorf(codes.Internal, "grpc: failed to unmarshal the received message: %v", err)
	}
	return nil
}

// close sends every later call to the bufconn connection, which answers that it is closing.
func (d *Direct) close() { d.closed.Store(true) }

// incoming is the metadata the bufconn server hands the handler: the caller's outgoing
// pairs without the reserved transport headers, and the ones the transport adds.
func incoming(out metadata.MD) metadata.MD {
	md := make(metadata.MD, len(out)+3)
	for k, v := range out {
		if reserved(k) {
			continue
		}
		md[k] = v
	}
	md[":authority"] = []string{authority}
	md["content-type"] = []string{"application/grpc"}
	md["user-agent"] = []string{"grpc-go/" + grpc.Version}
	return md
}

// reserved is grpc's list of headers the transport sets itself, so a caller's are dropped.
func reserved(k string) bool {
	if k != "" && k[0] == ':' {
		return true
	}
	switch k {
	case "content-type", "user-agent", "grpc-message-type", "grpc-encoding", "grpc-message", "grpc-status", "grpc-timeout", "te":
		return true
	}
	return false
}

// validate is grpc's check of outgoing metadata: keys in [0-9a-z-_.], printable values
// unless the key ends in -bin.
func validate(md metadata.MD) error {
	for k, vals := range md {
		if k == "" {
			return fmt.Errorf("there is an empty key in the header")
		}
		if k[0] == ':' {
			continue
		}
		for i := 0; i < len(k); i++ {
			if r := k[i]; (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '-' && r != '_' {
				return fmt.Errorf("header key %q contains illegal characters not in [0-9a-z-_.]", k)
			}
		}
		if strings.HasSuffix(k, "-bin") {
			continue
		}
		for _, v := range vals {
			for i := 0; i < len(v); i++ {
				if v[i] < 0x20 || v[i] > 0x7E {
					return fmt.Errorf("header key %q contains value with non-printable ASCII characters", k)
				}
			}
		}
	}
	return nil
}

// chain joins the interceptors the way grpc.ChainUnaryInterceptor does.
func chain(ints []grpc.UnaryServerInterceptor) grpc.UnaryServerInterceptor {
	switch len(ints) {
	case 0:
		return nil
	case 1:
		return ints[0]
	}
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		return ints[0](ctx, req, info, next(ints, 0, info, handler))
	}
}

func next(ints []grpc.UnaryServerInterceptor, i int, info *grpc.UnaryServerInfo, final grpc.UnaryHandler) grpc.UnaryHandler {
	if i == len(ints)-1 {
		return final
	}
	return func(ctx context.Context, req any) (any, error) {
		return ints[i+1](ctx, req, info, next(ints, i+1, info, final))
	}
}

// stream is the grpc.ServerTransportStream a direct call's handler sees: it collects the
// header and trailer metadata for the caller's call options.
type stream struct {
	method          string
	mu              sync.Mutex
	header, trailer metadata.MD
	sent, finished  bool
}

// errHeaderSent is the transport's answer to a header set after it went out.
var errHeaderSent = status.Error(codes.Internal, "transport: SendHeader called multiple times")

func (s *stream) Method() string { return s.method }

func (s *stream) SetHeader(md metadata.MD) error {
	if md.Len() == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sent || s.finished {
		return errHeaderSent
	}
	s.header = metadata.Join(s.header, md)
	return nil
}

func (s *stream) SendHeader(md metadata.MD) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sent || s.finished {
		return errHeaderSent
	}
	s.header = metadata.Join(s.header, md)
	s.sent = true
	return nil
}

func (s *stream) SetTrailer(md metadata.MD) error {
	if md.Len() == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		return errHeaderSent
	}
	s.trailer = metadata.Join(s.trailer, md)
	return nil
}

// done ends the call and hands the metadata to the call options, as the client reads it:
// the header with its content-type.
func (s *stream) done(header, trailer *metadata.MD) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finished = true
	if header != nil {
		h := metadata.Join(s.header)
		h["content-type"] = []string{"application/grpc"}
		*header = h
	}
	if trailer != nil {
		*trailer = metadata.Join(s.trailer)
	}
}

// addr is the peer address of a direct call, the one bufconn reports.
type addr struct{}

func (addr) Network() string { return "bufconn" }
func (addr) String() string  { return "bufconn" }
