package protocol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/keyrule"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// The metadata the gateway sends a backend about its caller, and the header a backend
// answers with to set or clear the caller's session. The gateway forwards no metadata of
// its own callers and Caller.outgoing replaces any value already under these keys, so a
// backend reads these only as the gateway wrote them.
const (
	MDSession    = "ahto-session-id"  // hex SHA-256 of the caller's session secret
	MDOrigin     = "ahto-origin"      // the browser's Origin, empty for other clients
	MDPerson     = "ahto-person"      // the person the gateway authorized, empty for none
	MDClient     = "ahto-client"      // the caller's User-Agent
	MDAddr       = "ahto-addr"        // the caller's address as the limiter keys it, empty on this machine
	MDLoopback   = "ahto-loopback"    // "1" when the caller is on this machine, empty otherwise
	MDSurface    = "ahto-surface"     // the surface the call came in on (SurfaceREST, SurfaceGRPC, SurfaceMCP, ...)
	MDFiltered   = "ahto-filtered"    // "1" when Options.Redact edits the answer (Filtered), absent otherwise
	MDNoFiles    = "ahto-no-files"    // the setting that denies source.GetFile on the call's surface, absent otherwise
	MDPage       = "ahto-page"        // "1" when the caller is a web page in a browser, absent otherwise
	MDSetSession = "ahto-set-session" // a new session secret in hex; empty clears it
)

// How a caller carries its session secret: a program in the header SessionHeader (gRPC metadata
// of the same name) or the cookie SessionCookie that handed it over. A web page's secret is in two
// parts, and the session is the one both together name: the first in a cookie (pageCookie), the
// second in the header PageHeader, or on a WebSocket as an offered subprotocol. For a page a
// cookie alone is never a session.
const (
	SessionCookie = "ahto_session"
	SessionHeader = "ahto-session"
	PageHeader    = "ahto-page"
	// PageNew is the PageHeader value of a page that holds no second part yet.
	PageNew = "new"
	// pageProtocol opens the subprotocol that carries the second part on a WebSocket, whose
	// opening request takes no header from a page. The answer never names it.
	pageProtocol = "ahto-page."
	// The two headers as an http.Header keys them: read on every request, with no new string for it.
	sessionKey, pageKey = "Ahto-Session", "Ahto-Page"
	// WriteHeader carries the gateway's write token. On a loopback gateway with identity
	// off, a write (a non-read-only rpc) must send it, and the gateway checks it here and
	// never forwards it to a backend. A page from another origin, or a DNS-rebinding
	// attacker, can reach the loopback port but cannot set this custom header or read the
	// token cross-origin, so it cannot forge a write.
	WriteHeader = keyrule.WriteHeader
	// sessionService is the one service whose answers may set a caller's session.
	sessionService = keyrule.SessionService
	// cookieAge is the cookie's own limit; the node ends an idle session itself.
	cookieAge = 400 * 24 * 60 * 60
)

// Caller is who sent a call, as the gateway's guard saw the request. A call with no
// Caller (one the program makes itself) has no session and is not loopback.
type Caller struct {
	note       *CallNote // set per call by Invoke, when the call log asked
	Session    [32]byte  // SHA-256 of the session secret the caller sent, both parts of a page's
	HasSession bool
	Page       bool   // a web page in a browser: a session it opens has a secret in two parts
	host       string // the Host it came to, which names a page's cookie
	Origin     string // the Origin header, empty for clients that are not browsers
	Client     string // the User-Agent
	WriteToken string // the Ahto-Write header, checked against the gateway's when identity is off
	// Loopback: the socket peer, the Host and any Origin are this machine, and no proxy
	// marked the request (a forwarding header, or with allow_remote a peer in
	// protocol.trusted_proxies); with allow_remote the gateway's write token is sent too
	// (guard). It never opens a write on a gateway with allow_remote (allowWrite).
	Loopback bool
	// SocketLocal is Loopback without the write token: the socket, Host and Origin are this
	// machine and no proxy marked the request. Only identity reads it (LocalSocket), for
	// the lease check and the one-time code of `ahto ui`; it never opens a write.
	SocketLocal bool
	// SignInLocal: the request came to a published port of a container (the socket peer is in
	// protocol.sign_in_peers) with a loopback Host and Origin and no forwarding header. Only the
	// sign-in routes read it (LocalBrowser); it is never Loopback and opens nothing else.
	SignInLocal bool
	// PublishedLocal: the same, with the socket peer in Options.PublishedPeers, on any route. Only
	// ThisMachine reads it; it is never Loopback and opens no write by itself.
	PublishedLocal bool
	// ConsoleToken: the request is on this machine's socket (Loopback or SocketLocal) and sends
	// the gateway's write token, whatever allow_remote says (guard). Only identity reads it, to
	// tell the node's own console from a loopback hop that any forwarder looks like.
	ConsoleToken bool
	TLS          bool
	// remotePublic: a public node answers a caller that is not on this machine, so the session cookie is
	// Secure even when TLS ended at a proxy in front.
	remotePublic bool
	// Addr is the client key of the request (clientOf), "" for a person at this machine.
	Addr string
	// Host is the address the caller reached the gateway on: the Host header, or X-Forwarded-Host
	// when the socket peer is on this machine or in protocol.trusted_proxies and allow_remote is on.
	Host string
	grpc bool
	w    http.ResponseWriter
}

// IsLoopback reports whether c is Loopback (on this machine, and with allow_remote on, with the
// write token). False for nil.
func (c *Caller) IsLoopback() bool { return c != nil && c.Loopback }

// ThisMachine reports whether c is on this machine for a service that serves no one else
// (history): Loopback (with allow_remote on that needs the write token), or PublishedLocal. With
// sign-in off such a service asks for the write token too (SentWriteToken): the address alone
// proves nothing behind a proxy or in a container. False for nil.
func (c *Caller) ThisMachine() bool { return c != nil && (c.Loopback || c.PublishedLocal) }

// SentWriteToken reports whether c sent token in Ahto-Write, in constant time. False for nil and
// for an empty token.
func (c *Caller) SentWriteToken(token string) bool {
	return c != nil && token != "" && sameToken(c.WriteToken, token)
}

// ReachedAt is the address the caller reached the gateway on (Host), "" for none. A published
// port of a gateway in a container shows here as the host's address, not the container's.
func (c *Caller) ReachedAt() string {
	if c == nil {
		return ""
	}
	return c.Host
}

// LocalSocket reports whether c came from this machine's socket with no proxy marking it
// (SocketLocal), or is Loopback. False for nil.
func (c *Caller) LocalSocket() bool { return c != nil && (c.Loopback || c.SocketLocal) }

// LocalBrowser reports whether c is a browser the sign-in routes may answer: LocalSocket, or
// SignInLocal. False for nil.
func (c *Caller) LocalBrowser() bool { return c.LocalSocket() || c != nil && c.SignInLocal }

// Console reports whether c is the node's own console: on this machine's socket and carrying
// the gateway's write token (ConsoleToken). False for nil.
func (c *Caller) Console() bool { return c != nil && c.ConsoleToken && c.LocalSocket() }

// Authorize decides one call before it reaches its backend: the person it runs as ("" for
// none), or the status that refuses it. c is nil for a call with no Caller. It runs on
// every call, so it must not lock or allocate.
type Authorize func(c *Caller, rpc *transcode.Rpc, req proto.Message) (string, error)

type callerKey struct{}

// CallNote is what Identity.Authorize learned about one call, for the MCP call log (atlas/rfc/0047,
// P7): the person the call was made as and the grant it relied on, "" for none. It is set
// for refused calls too, with no grant.
type CallNote struct {
	Person, Grant string
	// Private: the call asked for what is private to somebody else (AsksPrivate).
	Private bool
}

type noteKey struct{}

// WithCallNote is ctx asking Invoke to fill n for the call made under it.
func WithCallNote(ctx context.Context, n *CallNote) context.Context {
	return context.WithValue(ctx, noteKey{}, n)
}

// WithNote is a copy of c that notes into n: the note is per call, and a Caller can be a
// whole connection's.
func (c *Caller) WithNote(n *CallNote) *Caller {
	own := *c
	own.note = n
	return &own
}

// Note records who c is and the grant a decision relied on, for the call log. It does
// nothing for a call that asked for no note, and c may be nil.
func (c *Caller) Note(person, grant string) {
	if c != nil && c.note != nil {
		c.note.Person, c.note.Grant = person, grant
	}
}

// WithCaller is ctx carrying c.
func WithCaller(ctx context.Context, c *Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// CallerOf is the Caller in ctx, nil for none.
func CallerOf(ctx context.Context) *Caller {
	c, _ := ctx.Value(callerKey{}).(*Caller)
	return c
}

// callerOf reads the Caller of a request the guard let in.
func callerOf(w http.ResponseWriter, r *http.Request, loopback bool) *Caller {
	c := &Caller{
		Origin: r.Header.Get("Origin"), Client: r.UserAgent(), WriteToken: r.Header.Get(WriteHeader),
		Loopback: loopback, TLS: r.TLS != nil, grpc: isGRPC(r), w: w,
	}
	if LoopbackOrigin(c.Origin) && (!loopback || !OwnOrigin(c.Origin, r.Host)) {
		// A remote caller does not speak for this machine's pages, or their passkeys; nor does a page on
		// another port of this machine: a passkey is bound to the gateway's own origin.
		c.Origin = ""
	}
	part := pagePart(r)
	// Sec-Fetch-Mode or a cookie makes no page: some programs' HTTP clients send them.
	c.Page = part != "" || r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != ""
	c.host = r.Host
	var b [64]byte
	secret := first(r.Header[sessionKey])
	if secret == "" && !c.Page {
		if ck, err := r.Cookie(SessionCookie); err == nil {
			secret = ck.Value
		}
	}
	if secret != "" {
		if hexKey(b[:32], secret) {
			c.Session, c.HasSession = sha256.Sum256(b[:32]), true
		}
	} else if hexKey(b[32:], part) {
		if ck, err := r.Cookie(pageCookie(r.Host)); err == nil && hexKey(b[:32], ck.Value) {
			c.Session, c.HasSession = sha256.Sum256(b[:]), true
		}
	}
	return c
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

// hexKey reads the 32 bytes s holds in hex into dst and reports whether s is just that.
func hexKey(dst []byte, s string) bool {
	if len(s) != 2*len(dst) {
		return false
	}
	_, err := hex.Decode(dst, []byte(s))
	return err == nil
}

// pagePart is the second part of a page's session secret in r, PageNew from a page that holds
// none, "" from a caller that says neither.
func pagePart(r *http.Request) string {
	if v := first(r.Header[pageKey]); v != "" {
		return v
	}
	for _, v := range r.Header["Sec-Websocket-Protocol"] {
		for p := range strings.SplitSeq(v, ",") {
			if part, ok := strings.CutPrefix(strings.TrimSpace(p), pageProtocol); ok {
				return part
			}
		}
	}
	return ""
}

// pageCookie is the name of the cookie a page at host has: with the port, so that two gateways on
// one host keep a session each.
func pageCookie(host string) string {
	port := "page"
	if _, p, err := net.SplitHostPort(host); err == nil && p != "" && strings.Trim(p, "0123456789") == "" {
		port = p
	}
	return SessionCookie + "_" + port
}

// FromGateway is the first value of one of the MD keys the gateway sent a backend, ""
// when it sent none.
func FromGateway(ctx context.Context, key string) string {
	if v := metadata.ValueFromIncomingContext(ctx, key); len(v) > 0 {
		return v[0]
	}
	return ""
}

// outgoing is ctx with the metadata a backend reads about c, the person and the surface.
// The gateway owns these keys: each one replaces any value already in the outgoing
// metadata (Set), and a key the gateway sends nothing for (address, session, loopback) is
// dropped, so FromGateway reads only the gateway's value. Other keys (a trace id) stay.
func (c *Caller) outgoing(ctx context.Context, person, surface, noFiles string, filtered bool) context.Context {
	md, _ := metadata.FromOutgoingContext(ctx) // already a copy: ctx's own MD is not touched
	if md == nil {
		md = make(metadata.MD, 8)
	}
	// One backing array for every single-value key: one allocation, not one per key.
	vals := new([10]string)
	set := func(i int, key, v string) { vals[i] = v; md[key] = vals[i : i+1 : i+1] }
	set(0, MDOrigin, c.Origin)
	set(1, MDClient, c.Client)
	set(2, MDPerson, person)
	set(3, MDSurface, surface)
	if c.Addr != "" {
		set(4, MDAddr, c.Addr)
	} else {
		delete(md, MDAddr)
	}
	if c.HasSession {
		set(5, MDSession, hex.EncodeToString(c.Session[:]))
	} else {
		delete(md, MDSession)
	}
	if c.Loopback {
		set(6, MDLoopback, "1")
	} else {
		delete(md, MDLoopback)
	}
	if filtered {
		set(7, MDFiltered, "1")
	} else {
		delete(md, MDFiltered)
	}
	if c.Page {
		set(8, MDPage, "1")
	} else {
		delete(md, MDPage)
	}
	if noFiles != "" {
		set(9, MDNoFiles, noFiles)
	} else {
		delete(md, MDNoFiles)
	}
	return metadata.NewOutgoingContext(ctx, md)
}

// Filtered says, in a backend, whether the gateway takes the records of some repositories out of
// this call's answer (Identity.Redact). A backend that counts, searches or pages its records leaves
// those out itself, so that a total, a page token or a query says nothing about them.
func Filtered(ctx context.Context) bool {
	md, _ := metadata.FromIncomingContext(ctx)
	v := md.Get(MDFiltered)
	return len(v) > 0 && v[0] == "1"
}

// setSession hands the caller the session secret a sign-in answered with, or clears it
// for "": a gRPC client gets the header, a browser the cookie.
func (c *Caller) setSession(ctx context.Context, secret string) {
	if c.grpc {
		_ = grpc.SetHeader(ctx, metadata.Pairs(SessionHeader, secret))
		return
	}
	if c.w == nil {
		return
	}
	age := cookieAge
	if secret == "" {
		age = -1
	}
	name := SessionCookie
	if c.Page {
		name = pageCookie(c.host)
	}
	//nolint:gosec // G124: Secure follows TLS, and a public node's remote callers (a proxy ends TLS in front of it); a loopback gateway serves plain HTTP
	http.SetCookie(c.w, &http.Cookie{
		Name: name, Value: secret, Path: "/", MaxAge: age,
		HttpOnly: true, Secure: c.TLS || c.remotePublic, SameSite: http.SameSiteStrictMode,
	})
}
