package protocol

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/sdk/go/client"
	"github.com/inorbithr/ahto/src/base"
	"github.com/inorbithr/ahto/src/inproc"
	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/protocol/keyrule"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// MaxBodyBytes is the largest request body the REST surface reads, and the largest message
// of a call through the gateway's loopback: one number, inproc.DefaultMaxRecv.
const MaxBodyBytes = inproc.DefaultMaxRecv

// MaxLocalMsgBytes is the largest request a local service takes in-process. The built-in
// surfaces stop at MaxBodyBytes; a program's own surface may send more, up to this (the
// function service's upload surface takes a module of up to 64 MiB).
const MaxLocalMsgBytes = client.MaxAnswerBytes

// Router returns the HTTP handler of the gateway:
//
//	GET /healthz   the process is up; ?verbose adds the start time and the restart record
//	GET /readyz    200 when every backend is ready, else 503; the body lists them, with the
//	               reason in the error of one that is connected but still loading
//
// and every surface that is on, at its path (see Surfaces). By default:
//
//	/mcp           MCP over streamable HTTP
//	/sse           MCP over HTTP with server-sent events (the 2024-11-05 transport)
//	/rpc           JSON-RPC 2.0
//	/openapi.json  the OpenAPI document of the REST routes
//	/ws            calls and streams as JSON frames over one WebSocket
//	/graphql       GraphQL: queries and mutations
//	/mqtt          MQTT 3.1.1 and 5 over WebSocket: publish to rpc/<name>
//	/...           the google.api.http routes of the backends
//
// A gRPC call (HTTP/2, content type application/grpc) to any path is passed to the
// backend that has the method, unless the "grpc" surface is off. With Options.UI the web
// app answers the other GET paths and all of the above is also below /api (ui.go).
func (g *Gateway) Router() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", g.healthz)
	mux.HandleFunc("GET /readyz", g.ready)
	g.mount(mux)
	var h http.Handler = mux
	if g.enabled(SurfaceGRPC) {
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isGRPC(r) {
				g.passthru.ServeHTTP(w, r)
				return
			}
			mux.ServeHTTP(w, r)
		})
	}
	return g.guard(g.withUI(mux, h))
}

// guard refuses requests that did not start on this machine, unless allow_remote is
// set. A page on another site can make the browser call a loopback address (DNS
// rebinding, cross-site requests); the Host and Origin headers give that away. The
// socket peer must be loopback too: a Host header is the caller's to choose. This is
// not authentication: it hands the request's Caller to Invoke, where Options.Authorize
// decides when it is set, and which passes the Caller on to the backend either way.
func (g *Gateway) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		local := loopback.Addr(r.RemoteAddr) && loopback.Addr(r.Host) && (origin == "" || LoopbackOrigin(origin))
		// A WebSocket upgrade (/ws, /mqtt) has no CORS: a page on another loopback port could open it and
		// read every answer, which HTTP does not allow. It takes an upgrade with no Origin (a program) or
		// from the gateway's own page.
		if local && origin != "" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && !OwnOrigin(origin, r.Host) {
			local = false
		}
		// A proxy on this machine forwards every caller from a loopback socket, and it may set
		// Host to the loopback address. So a request a proxy marks as forwarded (any forwarding
		// header), or with allow_remote one whose socket peer is in protocol.trusted_proxies,
		// is not local. A header can take locality away here, never give it: the socket peer
		// must be loopback. Without allow_remote such a request is refused: a gateway behind a
		// proxy sets allow_remote.
		proxied := forwarded(r)
		if local && (proxied || (g.settings.AllowRemote && g.trustedPeer(r.RemoteAddr))) {
			local = false
		}
		if !g.settings.AllowRemote && !local {
			msg := "the request did not come from this machine; set protocol.allow_remote to accept it"
			if proxied {
				msg = "the request came through a proxy (it carries a forwarding header); a gateway behind a proxy needs protocol.allow_remote"
			}
			writeProblem(w, FromError(status.Error(codes.PermissionDenied, msg)))
			return
		}
		v := &visit{client: clientOf(r), header: w.Header(), key: r.Header.Get(HeaderIdempotencyKey)}
		caller := callerOf(w, r, local)
		if g.opts.Tester != nil && v.client != "" && caller.HasSession {
			v.tester = g.opts.Tester(caller)
		}
		if g.testerLink != nil && v.tester == "" {
			if v.tester = g.testerLink.of(r, v.client); v.tester != "" {
				v.link = true
			}
		}
		if !g.admitRequest(w, v) {
			return
		}
		if _, set := r.Header[HeaderIdempotencyKey]; set && !keyrule.ValidKey(v.key) {
			writeProblem(w, FromError(errBadKey(HeaderIdempotencyKey)))
			return
		}
		g.refreshSoon()
		caller.SocketLocal = local
		// A published port of a container reaches the gateway from the bridge, not from loopback. Such a
		// request is this machine's browser or program when its Host and Origin are this machine's and no
		// proxy marked it, and the socket peer is the one address a setting names. Two settings do, each
		// for its own routes: protocol.sign_in_peers for /signin/, and Options.PublishedPeers
		// (history.container_peer) for PublishedLocal. Neither makes the caller Loopback.
		published := !local && len(g.signInPeer)+len(g.opts.PublishedPeers) > 0 && !proxied && !isGRPC(r) && loopback.Addr(r.Host) && (origin == "" || LoopbackOrigin(origin)) && !g.trustedPeer(r.RemoteAddr)
		caller.SignInLocal = published && strings.HasPrefix(path.Clean(r.URL.Path), "/signin/") && g.signInPeerAddr(r.RemoteAddr)
		caller.PublishedLocal = published && inPrefixes(g.opts.PublishedPeers, r.RemoteAddr)
		caller.ConsoleToken = local && g.consoleTokenOK(caller.WriteToken)
		caller.Host = g.reachedAt(r)
		caller.Addr = v.client
		caller.remotePublic = g.opts.Public && !local // a public node sits behind a proxy that ends TLS: its session cookie is Secure whatever the hop to it
		// With allow_remote a proxy on this machine that adds no forwarding header and is not
		// in trusted_proxies still connects from loopback. So a caller counts as on this
		// machine (Caller.Loopback, the ahto-loopback metadata) only when it also sends the
		// gateway's write token, which the CLI on this machine reads from the data dir. The
		// Origin kept for passkeys still follows the socket (callerOf).
		if caller.Loopback && g.settings.AllowRemote && (g.writeToken == "" || !g.writeTokenOK(caller.WriteToken)) {
			caller.Loopback = false
		}
		if sessionWriteRefused(r, caller) || (strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && cookieOriginRefused(r, caller)) {
			writeProblem(w, errForeignOrigin())
			return
		}
		ctx := WithCaller(withVisit(r.Context(), v), caller)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// sessionWriteRefused reports whether r is a write the browser attached the session cookie to from a
// page that is not the gateway's own. A cookie rides along on a request from any page on the same site,
// and a port is not part of a site, so a state-changing request (any method but GET, HEAD and OPTIONS,
// the JSON-RPC and MCP posts included) that is authenticated by the cookie alone names its own origin:
// Origin equals the Host it was sent to (or X-Forwarded-Host behind a proxy, which a page cannot set
// without a preflight), or, with no Origin, Sec-Fetch-Site is same-origin or none. A request with
// neither header is a program with a cookie jar. A session in the header (it wins over a cookie sent with it) and a write
// token are not attached by a browser, so they pass. A WebSocket upgrade is a GET that holds the same
// open connection for writes, so the guard asks the same of one (cookieOriginRefused).
func sessionWriteRefused(r *http.Request, c *Caller) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return cookieOriginRefused(r, c)
}

// errForeignOrigin is the refusal of the origin rule.
func errForeignOrigin() Problem {
	return FromError(ReasonStatus(codes.PermissionDenied, ReasonForeignOrigin,
		"a request that carries the session cookie must come from the gateway's own origin", nil))
}

// cookieOriginRefused is the origin rule alone, with no method: r is authenticated by the session
// cookie (no session header, which wins over the cookie and is not attached by a browser) and names
// an origin that is neither its Host nor its X-Forwarded-Host.
func cookieOriginRefused(r *http.Request, c *Caller) bool {
	if !c.HasSession || r.Header.Get(SessionHeader) != "" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		return !OwnOrigin(origin, r.Host) && !OwnOrigin(origin, r.Header.Get("X-Forwarded-Host"))
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return false
	}
	return true
}

// forwarded reports whether r carries a header a proxy adds for what it forwards:
// Forwarded, any X-Forwarded-*, X-Real-IP or CF-Connecting-IP (clientOf reads some of them).
// reachedAt is the address the caller reached the gateway on: the Host header, or the first
// X-Forwarded-Host when allow_remote is on and the socket peer is on this machine or in
// trusted_proxies. Any other peer's forwarding header is the caller's to choose and is ignored.
func (g *Gateway) reachedAt(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-Host"); f != "" && g.settings.AllowRemote && (loopback.Addr(r.RemoteAddr) || g.trustedPeer(r.RemoteAddr)) {
		first, _, _ := strings.Cut(f, ",")
		return strings.TrimSpace(first)
	}
	return r.Host
}

func forwarded(r *http.Request) bool {
	for k := range r.Header {
		switch k = http.CanonicalHeaderKey(k); {
		case k == "Forwarded", k == "X-Real-Ip", k == "Cf-Connecting-Ip", strings.HasPrefix(k, "X-Forwarded-"):
			return true
		}
	}
	return false
}

// healthz answers {"status":"ok"}; with ?verbose it adds the start time, the restart
// record and the build record (index builds, warm-ups, spill cap hits), so a restart loop shows in a plain curl.
func (g *Gateway) healthz(w http.ResponseWriter, r *http.Request) {
	if !r.URL.Query().Has("verbose") {
		WriteJSON(w, http.StatusOK, []byte(`{"status":"ok"}`))
		return
	}
	// The build record is public-safe by construction (buildhealth): kinds, display names,
	// counts, times and an outcome, never an error text. The names go only to a caller who may
	// list repositories (namesVisible); a public gateway lists them to everyone, so it shows them.
	type build struct {
		Kind                string `json:"kind"`
		Name                string `json:"name,omitempty"`
		FailuresSinceStart  int32  `json:"failures_since_start"`
		ConsecutiveFailures int32  `json:"consecutive_failures"`
		LastOK              string `json:"last_ok"`
		LastFailure         string `json:"last_failure"`
		LastOutcome         string `json:"last_outcome"`
	}
	builds := []build{}
	if g.opts.Builds != nil {
		for _, b := range base.WithoutNames(g.opts.Builds(), g.namesVisible(r)) {
			builds = append(builds, build{b.GetKind(), b.GetName(), b.GetFailuresSinceStart(), b.GetConsecutiveFailures(), b.GetLastOk(), b.GetLastFailure(), b.GetLastOutcome()})
		}
	}
	var spill, spillHour int
	if g.opts.SpillHits != nil {
		spill, spillHour = g.opts.SpillHits()
	}
	body, err := json.Marshal(struct {
		Status                 string  `json:"status"`
		Version                string  `json:"version"`
		StartedAt              string  `json:"started_at"`
		RestartsRecent         int     `json:"restarts_recent"`
		LastUncleanStop        string  `json:"last_unclean_stop"`
		IndexBuilds            []build `json:"index_builds"`
		SpillCapHitsSinceStart int     `json:"spill_cap_hits_since_start"`
		SpillCapHitsLastHour   int     `json:"spill_cap_hits_last_hour"`
	}{"ok", g.opts.Version, g.started.UTC().Format(time.RFC3339), g.opts.RestartsRecent, g.opts.LastUncleanStop, builds, spill, spillHour})
	if err != nil {
		writeProblem(w, FromError(err))
		return
	}
	WriteJSON(w, http.StatusOK, body)
}

// namesVisible says whether the caller of r may see repository names: as ListRepositories
// decides it (Options.NamesVisible), so an anonymous caller of a sign-in gateway gets none.
func (g *Gateway) namesVisible(r *http.Request) bool {
	if g.opts.NamesVisible == nil {
		return true
	}
	ctx := r.Context()
	if c := CallerOf(ctx); c != nil && c.HasSession {
		ctx = metadata.NewIncomingContext(ctx, metadata.Pairs(MDSession, hex.EncodeToString(c.Session[:])))
	}
	return g.opts.NamesVisible(ctx)
}

func (g *Gateway) ready(w http.ResponseWriter, _ *http.Request) {
	backends := g.Backends()
	code := http.StatusOK
	var name, reason string
	if g.opts.NotReady != nil {
		name, reason = g.opts.NotReady()
	}
	for _, b := range backends {
		if reason != "" && b.GetName() == name {
			b.Ready, b.Error = false, reason
		}
		if !b.GetReady() {
			code = http.StatusServiceUnavailable
		}
	}
	body, err := transcode.ToJSON(&basev1.ListServicesResponse{Backends: backends})
	if err != nil {
		writeProblem(w, FromError(err))
		return
	}
	WriteJSON(w, code, body)
}

func (g *Gateway) restHandler() http.Handler { return http.HandlerFunc(g.rest) }

// RESTHandler is the REST surface's handler, for a program that wraps it in a surface of
// the same name.
func (g *Gateway) RESTHandler() http.Handler { return g.restHandler() }

// Write sends the problem as the gateway's surfaces do: JSON with its status.
func (p Problem) Write(w http.ResponseWriter) { writeProblem(w, p) }

// rest serves the route that matches the path and the verb. When several match, the one
// with the most literal segments wins (/v1/tasks/tree before /v1/tasks/{id}); a tie goes
// to the first in the table.
func (g *Gateway) rest(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	found := false
	var (
		best     *transcode.Rpc
		bestB    transcode.Binding
		bestVars map[string]string
		bestLit  = -1
	)
	for _, rpc := range g.table.Load().rpcs {
		for _, b := range rpc.Bindings {
			vars, ok := b.Template.Match(path)
			if !ok {
				continue
			}
			found = true
			if b.Verb == r.Method && b.Template.Literals() > bestLit {
				best, bestB, bestVars, bestLit = rpc, b, vars, b.Template.Literals()
			}
		}
	}
	// A read-only route is exempt from the origin rule. A route its proto declares a write (read_only
	// false, or a POST first binding) is held to it whatever the verb it was sent with.
	if best != nil && !ReadOnly(best) && cookieOriginRefused(r, CallerOf(r.Context())) {
		writeProblem(w, errForeignOrigin())
		return
	}
	if best != nil {
		g.serve(w, r, best, bestB, bestVars)
		return
	}
	if found {
		writeProblem(w, Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "the route does not take " + r.Method})
		return
	}
	if off := g.opts.IdentityOff; off != nil && g.identityRoute(r.Method, path) {
		reason, msg := off(r.Context())
		writeProblem(w, FromError(ReasonStatus(codes.FailedPrecondition, reason, msg, nil)))
		return
	}
	writeProblem(w, FromError(status.Error(codes.NotFound, "no route matches the path")))
}

// identityRoutes is every REST route of the identity service, for the gateway that has none to
// serve: the answer for them says why (Options.IdentityOff).
var identityRoutes = sync.OnceValue(func() []*transcode.Rpc {
	var out []*transcode.Rpc
	for _, rpc := range CatalogRpcs() {
		if rpc.Backend == "identity" {
			out = append(out, rpc)
		}
	}
	return out
})

// identityRoute reports whether verb and path are a route of the identity service this gateway
// does not serve.
func (g *Gateway) identityRoute(verb, path string) bool {
	for _, b := range g.backends {
		if b.name == "identity" {
			return false
		}
	}
	for _, rpc := range identityRoutes() {
		for _, bd := range rpc.Bindings {
			if _, ok := bd.Template.Match(path); ok && bd.Verb == verb {
				return true
			}
		}
	}
	return false
}

func (g *Gateway) serve(w http.ResponseWriter, r *http.Request, rpc *transcode.Rpc, b transcode.Binding, vars map[string]string) {
	var body []byte
	if b.Body != "" {
		var err error
		body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
		if err != nil {
			p := FromError(invalid(err))
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				p.Status, p.Message = http.StatusRequestEntityTooLarge, fmt.Sprintf("the body is larger than %d bytes", MaxBodyBytes)
			}
			writeProblem(w, p)
			return
		}
	}
	query := r.URL.Query()
	if last := r.Header.Get("Last-Event-ID"); last != "" && rpc.Streaming() && query.Get("after_seq") == "" &&
		rpc.Method.Input().Fields().ByName("after_seq") != nil {
		// A server-sent events client that reconnects says where it was (RFC 0030).
		query.Set("after_seq", last)
	}
	req, err := transcode.Bind(rpc.Method.Input(), b, vars, query, body)
	if err != nil {
		writeProblem(w, FromError(invalid(err)))
		return
	}
	if !rpc.Streaming() {
		out, err := g.Call(r.Context(), SurfaceREST, rpc, req)
		if err != nil {
			writeProblem(w, FromError(err))
			return
		}
		if rpc.FullMethod() == getBlobMethod {
			blobHeaders(w)
		}
		WriteJSON(w, http.StatusOK, out)
		return
	}

	// A stream goes out as server-sent events.
	call, err := g.Invoke(r.Context(), SurfaceREST, rpc, req)
	if err != nil {
		writeProblem(w, FromError(err))
		return
	}
	defer call.Close()
	writeEvents(w, call)
}

// writeEvents is the one writer of server-sent events. The first answer is waited for
// up to openAfter before any header, so a call that fails at once gets a plain error
// response; a call that is quiet that long gets its headers and a ": open" comment, so
// a proxy with a header timeout does not cut a reattach to a quiet stream. After that
// a quiet stream writes a comment line every heartbeatEvery, so a proxy does not close
// an idle call and a client sees the connection live. The goroutine that reads the
// call ends with the call (done) or the stream.
func writeEvents(w http.ResponseWriter, call *Stream) {
	flush := http.NewResponseController(w)
	send := func(event string, data []byte) bool {
		//nolint:gosec // G705: an event stream of protojson, not HTML
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
			return false
		}
		return flush.Flush() == nil
	}
	comment := func(text string) bool {
		//nolint:gosec // G705: a fixed comment line, not HTML
		if _, err := fmt.Fprintf(w, ": %s\n\n", text); err != nil {
			return false
		}
		return flush.Flush() == nil
	}
	opened := false
	open := func() {
		opened = true
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
	}
	type answer struct {
		msg proto.Message
		err error
	}
	next := make(chan answer)
	done := make(chan struct{})
	reader := make(chan struct{})
	// The reader goroutine must be gone before this returns: the caller's Close reads
	// the fields Recv writes. Canceling the call unblocks a Recv that waits on the backend.
	defer func() {
		close(done)
		call.cancel()
		<-reader
	}()
	go func() {
		defer close(reader)
		for {
			msg, err := call.Recv()
			select {
			case next <- answer{msg, err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	first := time.NewTimer(openAfter)
	defer first.Stop()
	beat := time.NewTicker(heartbeatEvery)
	defer beat.Stop()
	for {
		select {
		case <-first.C:
			if !opened {
				open()
				if !comment("open") {
					return
				}
			}
		case <-beat.C:
			if opened && !comment("heartbeat") {
				return
			}
		case a := <-next:
			if a.err != nil && !opened && !errors.Is(a.err, io.EOF) {
				writeProblem(w, FromError(a.err))
				return
			}
			if !opened {
				open()
			}
			if a.err != nil {
				if !errors.Is(a.err, io.EOF) {
					send("error", FromError(a.err).JSON())
					return
				}
				send("end", []byte("{}"))
				return
			}
			out, jerr := transcode.ToJSON(a.msg)
			if jerr != nil {
				send("error", FromError(jerr).JSON())
				return
			}
			if !sendMessage(w, flush, a.msg, out) {
				return
			}
		}
	}
}

// openAfter is the longest a stream waits for its first answer before it sends headers.
var openAfter = 2 * time.Second

// heartbeatEvery is how often an event stream with nothing to say writes a comment line.
var heartbeatEvery = 15 * time.Second

// sendMessage writes one message event. A message with a positive int64 field seq also
// gets an id: line of it, so a client that reconnects sends Last-Event-ID (RFC 0030).
func sendMessage(w http.ResponseWriter, flush *http.ResponseController, msg proto.Message, data []byte) bool {
	m := msg.ProtoReflect()
	if f := m.Descriptor().Fields().ByName("seq"); f != nil && f.Kind() == protoreflect.Int64Kind {
		if seq := m.Get(f).Int(); seq > 0 {
			//nolint:gosec // G705: a number in an event stream, not HTML
			if _, err := fmt.Fprintf(w, "id: %d\n", seq); err != nil {
				return false
			}
		}
	}
	//nolint:gosec // G705: an event stream of protojson, not HTML
	if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", data); err != nil {
		return false
	}
	return flush.Flush() == nil
}

// getBlobMethod is the artifact service's blob read, whose REST answer carries bytes.
const getBlobMethod = "/ahto.artifact.v1.ArtifactService/GetBlob"

// blobHeaders mark the answer of GetBlob as a download that is never shown: attachment,
// nosniff (WriteJSON sets it) and a sandbox policy as a second guard (RFC 0066, Blobs).
func blobHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("Content-Security-Policy", "sandbox")
}

// WriteJSON answers body as JSON with code, and nosniff so a browser never reads it as
// anything else.
func WriteJSON(w http.ResponseWriter, code int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_, _ = w.Write(body) //nolint:gosec // G705: the body is JSON, served as JSON with nosniff
}

func writeProblem(w http.ResponseWriter, p Problem) {
	if p.RetryAfter > 0 {
		// The backend said the work goes on (a repository still being read): the client asks
		// again then, and a proxy or an agent knows when. A 503 that says nothing (a refusal
		// that will not change) carries no Retry-After.
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(p.RetryAfter.Seconds()))))
	}
	WriteJSON(w, p.Status, p.JSON())
}
