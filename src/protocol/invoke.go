package protocol

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/inorbithr/ahto/src/protocol/record"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// Stream is one forwarded call. A unary call is a stream of one message.
type Stream struct {
	gateway  *Gateway
	identity *Identity // the one the call began with
	surface  string
	rpc      *transcode.Rpc
	caller   *Caller
	ctx      context.Context // the surface's, where a session answer is set
	person   string          // whom Options.Authorize let the call run as
	call     grpc.ClientStream
	answer   proto.Message // a direct unary call's answer, for Recv
	header   metadata.MD   // a direct unary call's header metadata
	cancel   context.CancelFunc
	start    time.Time
	items    int
	done     bool
	err      error
	ownErr   bool // err came from the recheck, not from the backend's answer
	unsent   bool // the call failed before anything reached the backend
	once     sync.Once
	mu       sync.Mutex                // guards items, err and ownErr, which Recv writes and Close reads from another goroutine
	req      proto.Message             // what Authorize let through, for Options.Recheck
	revoked  atomic.Pointer[error]     // why the recheck ended an open stream
	unhook   func() bool               // of the hook that ends an open stream with the sign-in it began with
	claim    *idemClaim                // a keyed write that runs (atlas/rfc/0032)
	replay   proto.Message             // the kept answer of a keyed write sent again
	holdKey  string                    // whose open-stream slot this call holds, "" for none
	redact   func(proto.Message) error // edits each answer and error detail (Options.Redact), nil for none
	short    bool                      // the request asked for a short answer (short.go)
	kicked   bool                      // the stream is in Gateway.open, until Close
}

// noCancel is the cancel of a unary call that has no context of its own yet.
func noCancel() {}

// Invoke forwards one call to the backend of the rpc. Every surface goes through here.
// The caller reads the answers with Recv and must call Close. A unary call is bounded by
// the backend's timeout; a stream lives until ctx ends. With Identity.Authorize set, the
// call runs only when it passes. Either way the backend reads its caller (the browser's
// Origin, the client, and the person when sign-in is on) from the metadata in
// principal.go.
// allowWrite gates one write (a non-read-only rpc) when the gateway has no identity to
// authorize it. With Identity.Authorize set, identity has already decided every call, so
// the gate is off. Without it, a loopback gateway still carries a write token (the CLI
// mints one): the write must present it in the Ahto-Write header, which a cross-site page
// or a DNS-rebinding attacker can neither set nor read. A call with no Caller is the
// program's own (a self-call) and passes. The comparison is constant time.
//
// A gateway that accepts remote callers (protocol.allow_remote) with sign-in off needs the
// configured protocol.write_token on every write, whatever its listen address and whoever
// its socket peer is (atlas/adr/0071). A loopback listen address does not make its callers
// local: a proxy on the same machine forwards every caller from a loopback socket. Neither
// a loopback peer nor a peer in protocol.trusted_proxies opens a write: the gateway cannot
// see whether a proxy authenticated the caller. With no write token such a gateway refuses
// every write (New refuses to start it while a write rpc is listed). On such a gateway a
// read-only rpc that runs code the caller sends (RunsCallerCode) passes this gate too; it is
// not in openWrites, so a gateway without a token still starts and refuses it per call.
//
// A write token that was sent and is not the gateway's is refused as write_token_invalid
// and counts against the client's wrong-token limit (Limits.WrongToken); none sent keeps
// remote_write or write_token_required.
func (g *Gateway) allowWrite(ctx context.Context, id *Identity, surface string, c *Caller) error {
	if id.on() || c == nil {
		return nil
	}
	if g.writeToken != "" && c.WriteToken != "" {
		return g.checkWriteToken(ctx, surface, c.WriteToken)
	}
	switch {
	case g.settings.AllowRemote:
		return errRemoteWrite
	case g.writeToken == "":
		return nil
	}
	return errWriteToken
}

// allowHere gates every call of a Local.ThisMachineOnly service: the caller is on this
// machine, and with sign-in off it sends the gateway's write token, reads too, because a
// loopback or published-port address alone proves nothing behind a proxy or in a container.
// A call with no Caller is refused.
func (g *Gateway) allowHere(ctx context.Context, id *Identity, surface string, c *Caller) error {
	switch {
	case !c.ThisMachine():
		return errNotThisMachine
	case id.on():
		return nil
	case g.writeToken == "" || c.WriteToken == "":
		return errHereToken
	}
	return g.checkWriteToken(ctx, surface, c.WriteToken)
}

var (
	errNotThisMachine = ReasonStatus(codes.PermissionDenied, ReasonNotThisMachine, "this service answers only callers on the machine that runs the gateway", nil)
	errHereToken      = ReasonStatus(codes.PermissionDenied, ReasonWriteToken, "sign-in is off, so every call to this service, reads too, needs the gateway's write token in the Ahto-Write header. `ahto write-token` prints it", nil)
)

// gate holds a call to the write gate (allowWrite) when it changes something. On a gateway
// that accepts remote callers two kinds of read are held to it as well: one that runs the
// caller's code (RunsCallerCode), and one that asks for what is private to somebody else
// (AsksPrivate). With sign-in on Identity.Authorize decides, and the gate is off.
func (g *Gateway) gate(ctx context.Context, id *Identity, surface string, c *Caller, rpc *transcode.Rpc, req proto.Message) error {
	private := g.settings.AllowRemote && AsksPrivate(req)
	if ChangesNothing(rpc, req, g.opts.Builtin) && !private && (!g.settings.AllowRemote || !RunsCallerCode(rpc)) {
		return nil
	}
	err := g.allowWrite(ctx, id, surface, c)
	if private && errors.Is(err, errRemoteWrite) {
		return errRemotePrivate
	}
	return err
}

// trustedPeer reports whether the socket address addr is in protocol.trusted_proxies.
func (g *Gateway) trustedPeer(addr string) bool { return inPrefixes(g.trusted, addr) }

// signInPeer reports whether the socket address addr is in protocol.sign_in_peers.
func (g *Gateway) signInPeerAddr(addr string) bool { return inPrefixes(g.signInPeer, addr) }

// inPrefixes reports whether the IP of the socket address addr lies in one of list.
func inPrefixes(list []netip.Prefix, addr string) bool {
	if len(list) == 0 {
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
	for _, p := range list {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// errRemoteWrite is the refusal of a write on a gateway that accepts remote callers with
// sign-in off, from a caller without the gateway's write token.
var errRemoteWrite = ReasonStatus(codes.PermissionDenied, ReasonRemoteWrite, "this gateway is open to the network (protocol.allow_remote) and sign-in is off, so every write needs the gateway's write token. Fix one of: turn sign-in on, or set protocol.write_token and send it in the Ahto-Write header", nil)

// errRemotePrivate is errRemoteWrite for a call with include_private.
var errRemotePrivate = ReasonStatus(codes.PermissionDenied, ReasonRemoteWrite, "this gateway is open to the network (protocol.allow_remote) and sign-in is off, so a call with include_private needs the gateway's write token. Fix one of: turn sign-in on, or set protocol.write_token and send it in the Ahto-Write header", nil)

// errWriteToken is the refusal of a write that lacks the gateway's write token, on every
// surface.
var errWriteToken = ReasonStatus(codes.PermissionDenied, ReasonWriteToken, "this write needs the gateway's write token in the Ahto-Write header (on /ws, in an auth frame sent first): identity is off on this loopback gateway. `ahto write-token` prints it; register your MCP client with that header, for example claude mcp add --transport http ahto <url> --header \"Ahto-Write: $(ahto write-token)\"", nil)

// errWriteTokenInvalid is the refusal of a write that sent a token that is not the
// gateway's. It says nothing of the token.
var errWriteTokenInvalid = ReasonStatus(codes.PermissionDenied, ReasonWriteTokenInvalid, "the write token sent is not this gateway's: check the Ahto-Write header (on /ws, the auth frame). `ahto write-token` prints the right one on the machine that runs the gateway", nil)

// WritesNeedToken reports whether every write needs the write token: the gateway accepts
// remote callers (protocol.allow_remote), sign-in is off and a write token is set. It is the
// condition allowWrite enforces, and GetInfo.writes_need_token says it to the page.
func (g *Gateway) WritesNeedToken() bool {
	return !g.identity().on() && g.settings.AllowRemote && g.writeToken != ""
}

// KeepsRecord reports whether the request record is stored on disk (record.Stored), so a key
// survives a restart. GetInfo.keeps_request_record says it to a client, which sends a keyed
// write again after a lost connection only when it is true.
func (g *Gateway) KeepsRecord() bool {
	_, stored := g.opts.Records.(record.Stored)
	return stored
}

// checkWriteToken checks a token that was sent. The constant-time compare runs first: a
// correct token always passes, takes nothing from the wrong-token limit and is not delayed,
// so clients behind one address cannot lock each other (or an operator) out. Only a wrong
// token takes from the client's budget (Limits.WrongToken); when it is empty the answer is
// ResourceExhausted with when to retry, else write_token_invalid. A request from this
// machine that names no client is not limited (clientOf).
func (g *Gateway) checkWriteToken(ctx context.Context, surface, tok string) error {
	if g.writeTokenOK(tok) {
		return nil
	}
	if v := visitOf(ctx); v != nil && v.client != "" {
		if wait := g.wrongTokens.take(v.client, time.Now()); wait > 0 {
			v.setHeader(surface, "Retry-After", strconv.Itoa(retryAfter(wait)))
			return tooMany("wrong write tokens", wait)
		}
	}
	return errWriteTokenInvalid
}

// consoleTokenOK reports whether tok is the console token (Caller.Console), in constant time.
// It is never a write gate.
func (g *Gateway) consoleTokenOK(tok string) bool {
	return g.consoleToken != "" && sameToken(tok, g.consoleToken)
}

// sameToken compares two tokens in constant time.
func sameToken(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// writeTokenOK reports whether tok is the gateway's write token, in constant time.
func (g *Gateway) writeTokenOK(tok string) bool {
	return sameToken(tok, g.writeToken)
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
	v, id := visitOf(ctx), g.identity()
	v.decidedBy(id)
	if err := g.admitCall(v, surface); err != nil {
		return nil, err
	}
	if err := g.gate(ctx, id, surface, CallerOf(ctx), rpc, req); err != nil {
		return nil, err
	}
	// After the write gate, so a remote write is refused with the same answer everywhere.
	if b.here {
		if err := g.allowHere(ctx, id, surface, CallerOf(ctx)); err != nil {
			return nil, err
		}
	}
	s := &Stream{gateway: g, identity: id, surface: surface, rpc: rpc, caller: CallerOf(ctx), ctx: ctx, start: time.Now(), short: asksShort(req)}
	if rpc.Streaming() {
		ctx, s.cancel = context.WithCancel(ctx)
	} else {
		s.cancel = noCancel // the call's limit is derived once, after the claim
	}
	var err error
	if n, _ := ctx.Value(noteKey{}).(*CallNote); n != nil && s.caller != nil {
		s.caller = s.caller.WithNote(n)
	}
	if id.on() {
		s.person, err = id.Authorize(s.caller, rpc, req)
	}
	if err == nil && id.Redact != nil {
		s.redact = id.Redact(s.caller, rpc)
	}
	noFiles := g.noFiles(surface)
	if filtered := s.redact != nil && !rpc.Streaming(); err == nil && (s.caller != nil || filtered || noFiles != "") {
		c := s.caller
		if c == nil {
			c = &Caller{}
		}
		ctx = c.outgoing(ctx, s.person, surface, noFiles, filtered)
	}
	if err == nil && rpc.Streaming() && LongLived(rpc) {
		// A stream that stays open (a watch of a run) polls its source for as long as it
		// lasts, so one person holds a few at most. A stream that ends by itself is bounded
		// by the call limiter and does not count.
		key := s.person
		if key == "" && v != nil {
			key = v.client
		}
		if key != "" {
			if !g.streams.acquire(key, g.settings.Limits.Streams) {
				err = errTooManyStreams(g.settings.Limits.Streams)
			} else {
				s.holdKey = key
			}
		}
	}
	if err == nil {
		// The claim, and the Outcome call of a stale row, have a bound of their own
		// (claimLimit), apart from the call's limit: a stuck record store ends the call and
		// never holds a goroutine, and a slow one does not spend the call's time.
		cctx, stop := ctx, context.CancelFunc(nil)
		if v != nil && v.key != "" {
			cctx, stop = context.WithTimeout(ctx, g.claimLimit)
		}
		s.claim, s.replay, err = g.claim(cctx, id, v, surface, s.person, writeTokenOf(s.caller), rpc, req)
		if stop != nil {
			stop()
		}
		if s.replay != nil {
			return s, nil
		}
	}
	if err == nil && !rpc.Streaming() {
		// The call's limit starts here, after the record of the key is written: a slow
		// store spends the caller's time, never the backend's, and a call that never ran
		// does not end as a deadline.
		limit, own := b.times[string(rpc.Method.Name())]
		if !own {
			limit = b.timeout
		}
		ctx, s.cancel = context.WithTimeout(ctx, limit)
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
		s.unsent = err != nil
	}
	if err == nil {
		// io.EOF from SendMsg means the call already ended: Recv has the reason.
		if err = call.SendMsg(req); errors.Is(err, io.EOF) {
			err = nil
		}
		s.unsent = err != nil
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
	if rpc.Streaming() {
		s.unhook = context.AfterFunc(id.over, s.switched)
	}
	if rpc.Streaming() && id.Recheck != nil && s.caller != nil {
		s.req = req
		if s.person != "" {
			g.open.add(s.person, s)
			s.kicked = true
		}
		go s.watch(ctx)
	}
	return s, nil
}

// DefaultRecheckEvery is the longest an idle stream goes between rechecks of its caller's
// grants: the bound within which a revoke or an ungrant that reached this node ends it.
const DefaultRecheckEvery = 30 * time.Second

// switched ends the stream because the sign-in it began with is no longer in force.
func (s *Stream) switched() {
	s.revoked.CompareAndSwap(nil, &errIdentitySwitched)
	s.cancel()
}

// recheck asks Identity.Recheck whether the caller may still hold the stream. A refusal is
// kept as the reason the stream ends, once.
func (s *Stream) recheck() error {
	err := s.identity.Recheck(s.caller, s.rpc, s.req)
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
		s.done = true
		s.setItems(1)
		if s.short {
			shorten(s.replay) // a stale row's answer can come from Options.Outcome, whole
		}
		return s.replay, nil
	}
	if s.call == nil { // a direct call: it has answered already
		s.done = true
		if s.err != nil {
			s.fail(s.fault(s.err))
			return nil, s.err
		}
		s.setItems(1)
		s.session(s.header)
		return s.answered(s.answer)
	}
	for {
		out := dynamicpb.NewMessage(s.rpc.Method.Output())
		err := s.call.RecvMsg(out)
		if err == nil && s.rpc.Streaming() && s.identity.over.Err() != nil {
			s.switched() // before its own hook ran: nothing goes out after the switch
		}
		if r := s.revoked.Load(); r != nil {
			err = *r // the recheck ended the stream: that is its status, not the cancel's
			s.setOwn()
		} else if err == nil && s.req != nil {
			if rerr := s.recheck(); rerr != nil {
				err = rerr
				s.setOwn()
			}
		}
		if err == nil {
			s.setItems(s.items + 1)
			if s.rpc.Streaming() {
				if s.edit(out) != nil {
					continue // an answer the caller may not see: the stream goes on without it
				}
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
				return s.answered(out)
			}
		} else if errors.Is(err, io.EOF) && !s.rpc.Streaming() {
			err = status.Error(codes.Internal, "the backend ended the call without an answer")
		}
		s.done = true
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		err = s.fault(err)
		s.fail(err)
		return nil, err
	}
}

// answered ends a call with one answer: m as Redact's function leaves it, or the error the
// function gives in its place.
func (s *Stream) answered(m proto.Message) (proto.Message, error) {
	if err := s.edit(m); err != nil {
		s.setOwn()
		s.fail(err)
		return nil, err
	}
	if s.short {
		shorten(m)
	}
	s.claim.finish(m)
	return m, nil
}

func (s *Stream) fail(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
}

// setItems, setOwn: Recv's writes of what Close reads, under mu.
func (s *Stream) setItems(n int) {
	s.mu.Lock()
	s.items = n
	s.mu.Unlock()
}

func (s *Stream) setOwn() {
	s.mu.Lock()
	s.ownErr = true
	s.mu.Unlock()
}

// edit gives one answer to Identity.Redact's function for the call, when it has one.
func (s *Stream) edit(m proto.Message) error {
	if s.redact == nil {
		return nil
	}
	return s.redact(m)
}

// errorCut is the message of an error that lost something to Identity.Redact's function: the one
// it had may name what was taken out, so it is replaced whole.
const errorCut = "the call was refused; part of what the error names is not shown to you"

// fault is a backend's error as the caller may see it. An error follows the same rules as an
// answer: each of its details goes through the function that edits the answers. When that takes
// anything out, the message is a fixed one, after the detail's guard when it has one. A detail
// that cannot be read is left out the same way. Otherwise err is returned as it is.
func (s *Stream) fault(err error) error {
	if s.redact == nil {
		return err
	}
	st, ok := status.FromError(err)
	if !ok {
		return err
	}
	p := st.Proto() // a copy
	if len(p.GetDetails()) == 0 {
		return err
	}
	cut, guard := false, ""
	var kept []proto.Message
	for _, a := range p.GetDetails() {
		m, uerr := a.UnmarshalNew()
		if uerr != nil {
			cut = true
			continue
		}
		c := proto.Clone(m)
		if s.redact(c) != nil {
			cut = true
			continue
		}
		if !proto.Equal(c, m) {
			cut = true
			if proto.Size(c) == 0 {
				continue
			}
		}
		if g := stringOf(c, "guard"); g != "" {
			guard = g + ": "
		}
		kept = append(kept, c)
	}
	if !cut {
		return err
	}
	p.Message, p.Details = guard+errorCut, nil
	for _, m := range kept {
		// A detail's own message is a copy of the status's.
		if stringOf(m, "message") != "" {
			r := m.ProtoReflect()
			r.Set(r.Descriptor().Fields().ByName("message"), protoreflect.ValueOfString(errorCut))
		}
		a, aerr := anypb.New(m)
		if aerr != nil {
			continue
		}
		p.Details = append(p.Details, a)
	}
	return status.ErrorProto(p)
}

// stringOf is m's single string field of that name, or "".
func stringOf(m proto.Message, name protoreflect.Name) string {
	r := m.ProtoReflect()
	fd := r.Descriptor().Fields().ByName(name)
	if fd == nil || fd.Kind() != protoreflect.StringKind || fd.IsList() {
		return ""
	}
	return r.Get(fd).String()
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

// refusedBeforeEffect says whether err proves the backend changed nothing, so the key of a
// keyed write may be used again: the codes a service answers before it acts, and any answer
// that carries a RetryInfo (the backend's "ask again"). A deadline, a cancel, Unavailable,
// Internal, Unknown, a call that was never read to the end (nil) and any other code leave
// the outcome unknown (atlas/rfc/0049, A2).
func refusedBeforeEffect(err error) bool {
	if err == nil {
		return false
	}
	st, ok := status.FromError(err)
	if !ok {
		return false
	}
	switch st.Code() {
	case codes.InvalidArgument, codes.NotFound, codes.PermissionDenied, codes.FailedPrecondition,
		codes.Unauthenticated, codes.ResourceExhausted:
		return true
	}
	for _, d := range st.Details() {
		if _, ok := d.(*errdetails.RetryInfo); ok {
			return true
		}
	}
	return false
}

// Close ends the call and writes its log line: what was called and how it went, never
// the arguments or the answers.
func (s *Stream) Close() {
	s.once.Do(func() {
		if s.unhook != nil {
			s.unhook()
		}
		s.cancel()
		if s.kicked {
			s.gateway.open.del(s.person, s)
		}
		s.mu.Lock()
		err, own, items := s.err, s.ownErr, s.items
		s.mu.Unlock()
		if !s.unsent && (own || !refusedBeforeEffect(err)) { // unsent: nothing reached the backend, so the key is free
			s.claim.lose() // the backend may have applied the write: the key stays used
		} else {
			s.claim.drop()
		}
		if s.holdKey != "" {
			s.gateway.streams.release(s.holdKey)
		}
		code := status.Code(err)
		// The reason is a stable code, safe to log for every call; the message never is.
		ev := callEvent(s.gateway.opts.Logger, code)
		if err != nil { // answered calls pay nothing
			if r := Reason(err); r != "" {
				ev = ev.Str("reason", r)
			}
		}
		ev.Str("surface", s.surface).
			Str("backend", s.rpc.Backend).
			Str("rpc", s.rpc.FullMethod()).
			Str("tool", s.rpc.Tool).
			Str("person", s.person).
			Str("code", transcode.Snake(code.String())).
			Int("items", items).
			Bool("replayed", s.replay != nil).
			Dur("duration", time.Since(s.start)).
			Msg("call")
	})
}
