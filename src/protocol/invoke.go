package protocol

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// Stream is one forwarded call. A unary call is a stream of one message.
type Stream struct {
	gateway *Gateway
	surface string
	rpc     *transcode.Rpc
	caller  *Caller
	ctx     context.Context // the surface's, where a session answer is set
	person  string          // whom Options.Authorize let the call run as
	call    grpc.ClientStream
	answer  proto.Message // a direct unary call's answer, for Recv
	header  metadata.MD   // a direct unary call's header metadata
	cancel  context.CancelFunc
	start   time.Time
	items   int
	done    bool
	err     error
	once    sync.Once
	req     proto.Message         // what Authorize let through, for Options.Recheck
	revoked atomic.Pointer[error] // why the recheck ended an open stream
	claim   *idemClaim            // a keyed write that runs (atlas/rfc/0032)
	replay  proto.Message         // the kept answer of a keyed write sent again
}

// Invoke forwards one call to the backend of the rpc. Every surface goes through here.
// The caller reads the answers with Recv and must call Close. A unary call is bounded by
// the backend's timeout; a stream lives until ctx ends. With Options.Authorize set, the
// call runs only when it passes. Either way the backend reads its caller (the browser's
// Origin, the client, and the person when sign-in is on) from the metadata in
// principal.go.
// allowWrite gates one write (a non-read-only rpc) when the gateway has no identity to
// authorize it. With Options.Authorize set, identity has already decided every call, so
// the gate is off. Without it, a loopback gateway still carries a write token (the CLI
// mints one): the write must present it in the Ahto-Write header, which a cross-site page
// or a DNS-rebinding attacker can neither set nor read. A call with no Caller is the
// program's own (a self-call) and passes. The comparison is constant time.
//
// A gateway that is open to the network (protocol.allow_remote with a bind that is not
// loopback) mints no write token. With sign-in off it refuses a write unless the caller
// is on this machine (Caller.Loopback) or its socket peer is in protocol.trusted_proxies
// (atlas/adr/0071). A configured write token still decides alone, as before.
func (g *Gateway) allowWrite(c *Caller) error {
	if c != nil && g.opts.RefuseWriteFrom != nil && loopback.Addr(c.peer) && g.opts.RefuseWriteFrom(c.peer) {
		return errLocalProgram
	}
	if g.opts.Authorize != nil || c == nil {
		return nil
	}
	if g.writeToken == "" {
		if g.remoteBind() && !c.Loopback && !c.Trusted {
			return errRemoteWrite
		}
		return nil
	}
	if g.writeTokenOK(c.WriteToken) {
		return nil
	}
	return errWriteToken
}

// remoteBind reports whether the gateway is open to the network: allow_remote, and a
// listen address that is not loopback (an empty host listens on every address).
func (g *Gateway) remoteBind() bool {
	if !g.settings.AllowRemote {
		return false
	}
	host, _, err := net.SplitHostPort(g.settings.Listen)
	return err != nil || !loopback.Host(host)
}

// trustedPeer reports whether the socket address addr is in protocol.trusted_proxies.
func (g *Gateway) trustedPeer(addr string) bool {
	if len(g.trusted) == 0 {
		return false
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	for _, p := range g.trusted {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// errRemoteWrite is the refusal of a write on a gateway open to the network with sign-in
// off, from a caller that is not on this machine and carries no write token.
var errRemoteWrite = status.Error(codes.PermissionDenied, "this gateway is open to the network and sign-in is off, so it refuses writes from other machines. Fix one of: turn sign-in on, set protocol.write_token and send it in the Ahto-Write header, or make the call from the machine that runs the gateway (a proxy on that machine can be named in protocol.trusted_proxies)")

// errLocalProgram is the refusal of a write from the user the agents' programs run as
// (agents.run_as): that program shares the gateway's loopback, which needs no sign-in, so
// it may read and use the MCP route but not write.
var errLocalProgram = status.Error(codes.PermissionDenied, "writes are refused for the user the agents' programs run as (agents.run_as)")

// errWriteToken is the refusal of a write that lacks the gateway's write token, on every
// surface.
var errWriteToken = status.Error(codes.PermissionDenied, "this write needs the gateway's write token in the Ahto-Write header (on /ws, in an auth frame sent first): identity is off on this loopback gateway. `ahto write-token` prints it; register your MCP client with that header, for example claude mcp add --transport http ahto <url> --header \"Ahto-Write: $(ahto write-token)\"")

// writeTokenOK reports whether tok is the gateway's write token, in constant time.
func (g *Gateway) writeTokenOK(tok string) bool {
	return subtle.ConstantTimeCompare([]byte(tok), []byte(g.writeToken)) == 1
}

func (g *Gateway) Invoke(ctx context.Context, surface string, rpc *transcode.Rpc, req proto.Message) (*Stream, error) {
	var b *backend
	for _, c := range g.backends {
		if c.name == rpc.Backend {
			b = c
		}
	}
	if b == nil {
		return nil, status.Errorf(codes.Unavailable, "backend %q is not registered", rpc.Backend)
	}
	v := visitOf(ctx)
	if err := g.admitCall(v, surface); err != nil {
		return nil, err
	}
	if !ChangesNothing(rpc, req, g.opts.Builtin) {
		if err := g.allowWrite(CallerOf(ctx)); err != nil {
			return nil, err
		}
	}
	s := &Stream{gateway: g, surface: surface, rpc: rpc, caller: CallerOf(ctx), ctx: ctx, start: time.Now()}
	if rpc.Streaming() {
		ctx, s.cancel = context.WithCancel(ctx)
	} else {
		ctx, s.cancel = context.WithTimeout(ctx, b.timeout)
	}
	var err error
	if n, _ := ctx.Value(noteKey{}).(*CallNote); n != nil && s.caller != nil {
		s.caller = s.caller.WithNote(n)
	}
	if g.opts.Authorize != nil {
		s.person, err = g.opts.Authorize(s.caller, rpc, req)
	}
	if err == nil && s.caller != nil {
		ctx = s.caller.outgoing(ctx, s.person, surface)
	}
	if err == nil {
		s.claim, s.replay, err = g.claim(v, surface, s.person, rpc, req)
		if s.replay != nil {
			return s, nil
		}
	}
	if err == nil && b.unary != nil && !rpc.Streaming() {
		// A local service answers in this goroutine (atlas/rfc/0043, D4). Its error is
		// the call's status, which Recv returns, as it does over a stream.
		out := dynamicpb.NewMessage(rpc.Method.Output())
		if s.err = b.unary.Invoke(ctx, rpc.FullMethod(), req, out, grpc.Header(&s.header)); s.err == nil {
			s.answer = out
		}
		return s, nil
	}
	var call grpc.ClientStream
	if err == nil {
		call, err = b.conn.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true}, rpc.FullMethod())
	}
	if err == nil {
		// io.EOF from SendMsg means the call already ended: Recv has the reason.
		if err = call.SendMsg(req); errors.Is(err, io.EOF) {
			err = nil
		}
	}
	if err == nil {
		err = call.CloseSend()
	}
	if err != nil {
		s.err = err
		s.Close()
		return nil, err
	}
	s.call = call
	if rpc.Streaming() && g.opts.Recheck != nil && s.caller != nil {
		s.req = req
		go s.watch(ctx)
	}
	return s, nil
}

// DefaultRecheckEvery is the longest an idle stream goes between rechecks of its caller's
// grants: the bound within which a revoke or an ungrant that reached this node ends it.
const DefaultRecheckEvery = 30 * time.Second

// recheck asks Options.Recheck whether the caller may still hold the stream. A refusal is
// kept as the reason the stream ends, once.
func (s *Stream) recheck() error {
	err := s.gateway.opts.Recheck(s.caller, s.rpc, s.req)
	if err != nil {
		s.revoked.CompareAndSwap(nil, &err)
	}
	return err
}

// watch rechecks an idle stream every RecheckEvery, until ctx ends, and cancels it with the
// reason the recheck gave (Recv returns it). The stream rechecks on each message too.
func (s *Stream) watch(ctx context.Context) {
	every := s.gateway.opts.RecheckEvery
	if every <= 0 {
		every = DefaultRecheckEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if s.recheck() != nil {
				s.cancel()
				return
			}
		}
	}
}

// Recv returns the next answer, or io.EOF when the call ended well. Any other error is
// the status of the call.
func (s *Stream) Recv() (proto.Message, error) {
	if s.done {
		if s.err != nil {
			return nil, s.err
		}
		return nil, io.EOF
	}
	if s.replay != nil {
		s.done, s.items = true, 1
		return s.replay, nil
	}
	if s.call == nil { // a direct call: it has answered already
		s.done = true
		if s.err != nil {
			return nil, s.err
		}
		s.items = 1
		s.session(s.header)
		s.claim.finish(s.answer)
		return s.answer, nil
	}
	out := dynamicpb.NewMessage(s.rpc.Method.Output())
	err := s.call.RecvMsg(out)
	if r := s.revoked.Load(); r != nil {
		err = *r // the recheck ended the stream: that is its status, not the cancel's
	} else if err == nil && s.req != nil {
		if rerr := s.recheck(); rerr != nil {
			err = rerr
		}
	}
	if err == nil {
		s.items++
		if s.rpc.Streaming() {
			return out, nil
		}
		// A unary call: read the status that follows the one answer.
		err = s.call.RecvMsg(dynamicpb.NewMessage(s.rpc.Method.Output()))
		if err == nil {
			err = status.Error(codes.Internal, "the backend sent two answers to a unary call")
		}
		if errors.Is(err, io.EOF) {
			s.done = true
			md, herr := s.call.Header()
			if herr != nil {
				md = nil
			}
			s.session(md)
			s.claim.finish(out)
			return out, nil
		}
	} else if errors.Is(err, io.EOF) && !s.rpc.Streaming() {
		err = status.Error(codes.Internal, "the backend ended the call without an answer")
	}
	s.done = true
	if errors.Is(err, io.EOF) {
		return nil, io.EOF
	}
	s.err = err
	return nil, err
}

// session hands the caller the session a sign-in or sign-out of the identity service
// answered with (MDSetSession); no other backend can set one.
func (s *Stream) session(header metadata.MD) {
	if s.caller == nil || s.rpc.Method.Parent().FullName() != sessionService {
		return
	}
	if v := header.Get(MDSetSession); len(v) > 0 {
		s.caller.setSession(s.ctx, v[0])
	}
}

// callEvent is the level of a call's log line: a warning for a call that failed, info for
// one that answered or that its caller or a stopping gateway canceled. A closed tab ends
// a watch that way, and Ctrl-C ends every open one.
func callEvent(l zerolog.Logger, code codes.Code) *zerolog.Event {
	if code == codes.OK || code == codes.Canceled {
		return l.Info()
	}
	return l.Warn()
}

// Close ends the call and writes its log line: what was called and how it went, never
// the arguments or the answers.
func (s *Stream) Close() {
	s.once.Do(func() {
		s.cancel()
		s.claim.drop()
		code := status.Code(s.err)
		callEvent(s.gateway.opts.Logger, code).Str("surface", s.surface).
			Str("backend", s.rpc.Backend).
			Str("rpc", s.rpc.FullMethod()).
			Str("tool", s.rpc.Tool).
			Str("person", s.person).
			Str("code", transcode.Snake(code.String())).
			Int("items", s.items).
			Bool("replayed", s.replay != nil).
			Dur("duration", time.Since(s.start)).
			Msg("call")
	})
}
