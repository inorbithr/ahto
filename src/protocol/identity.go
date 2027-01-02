package protocol

import (
	"context"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// Identity is every decision sign-in takes for the gateway, as one value that never changes. The
// gateway holds one at a time. A call reads it once, where it begins, and keeps it to its end, so
// no call is judged half by one and half by another (atlas/rfc/0059). The zero value is sign-in off.
type Identity struct {
	// Authorize, when set, decides every call before Invoke forwards it (principal.go).
	// Nil lets every call through, as the gateway did before sign-in.
	Authorize Authorize
	// Hide, when set, says whether MCP's tools/list leaves rpc out for the caller c, because
	// c may not call it (atlas/rfc/0047, D6). It only hides: Authorize still decides a call.
	// Nil lists every tool.
	Hide func(c *Caller, rpc *transcode.Rpc) bool
	// Holds, when set, says whether MCP's tools/list adds rpc, a tool the view does not
	// list, for the caller c: c holds the write grant rpc needs, so it may call it. Without
	// it a core list never shows task_add_task to a credential with tasks.write, and a client
	// that calls only listed tools cannot call it. Nil adds nothing.
	Holds func(c *Caller, rpc *transcode.Rpc) bool
	// Recheck, when set, asks again whether the caller of a stream that is still open may
	// still call its rpc, with the request Authorize let through. It runs on every message
	// the stream sends and at least every RecheckEvery while it is idle, and a refusal ends
	// the stream with that status (atlas/rfc/0047, P4). It decides as Authorize does and
	// journals nothing. Nil leaves a stream as Authorize found it when it opened.
	Recheck func(c *Caller, rpc *transcode.Rpc, req proto.Message) error
	// Redact, when set, is asked once for each call Authorize let through and may return a
	// function that edits each answer of the call before any surface sends it, for the records the
	// caller may not see (identity.Service.Redact, the never_share list). An error it returns takes
	// the answer's place: it is the status of a call with one answer, and a stream goes on with its
	// next answer. Nil, or a nil return, leaves the answers as the backend sent them.
	Redact func(c *Caller, rpc *transcode.Rpc) func(proto.Message) error
	// SessionError says why the session a request carries cannot make a call, nil when it
	// can or the request carries none (identity.Service.SessionError). The MCP transports
	// answer an error with HTTP 401, so a client that fetches its headers from a command
	// fetches them again. Nil checks nothing.
	SessionError func(c *Caller) error
	// Tester, when set, names the person a signed-in caller is limited as: the id of a person
	// who may only read, "" for every other caller. Such a caller is counted by person against
	// protocol.limits.tester and not by address against the client limits. It is ignored unless protocol.limits.tester is set. It only raises a
	// rate; Authorize still decides every call, and a caller it names no one for is limited as
	// before (atlas/prd/0017).
	Tester func(c *Caller) string
	// NamesVisible says whether the caller of ctx may see repository names in the build record,
	// as it may list repositories (identity.Service.MayListRepositories). Nil shows them (identity
	// off); a caller it refuses sees kinds, counts, times and outcomes only.
	NamesVisible func(ctx context.Context) bool
	// Authority is the network authority the base service's WatchStatus reports
	// (identity.Service.AuthorityStatus). Nil leaves it out.
	Authority func() *identityv1.GetAuthorityStatusResponse
	// Grants names the grants the caller of a GetInfo holds (identity.Service.Grants).
	Grants func(ctx context.Context) []string
	// Deny are rpcs left out of the catalog while this value is in force, besides those of
	// Settings.Rpcs, by the same rules.
	Deny []string

	// over ends when another value takes this one's place, and with it what stays open.
	over context.Context
	end  context.CancelFunc
}

// on reports whether sign-in is on: every call is decided by Authorize.
func (id *Identity) on() bool { return id.Authorize != nil }

// identity is the value in force now. A caller that asks more than one thing of it keeps it.
func (g *Gateway) identity() *Identity { return g.signIn.Load() }

// setIdentity puts id in force, for the calls that begin after it: the one way a value gets there.
func (g *Gateway) setIdentity(id Identity) {
	if !g.settings.Limits.Tester.On() {
		id.Tester = nil // no tester tier unless the gateway sets protocol.limits.tester
	}
	id.over, id.end = context.WithCancel(context.Background())
	g.signIn.Store(&id)
}

// SwitchIdentity puts id in force while the gateway runs, for turning sign-in on: every call that
// begins after it is judged by id, and the catalog is made again for it. A call with one answer that
// began before ends as it began. What stays open (a stream, a WebSocket, an MQTT connection, an event
// stream of MCP) ends now: it holds the value it began with and ends with it, so one that opens during
// the switch cannot be missed (atlas/rfc/0059).
func (g *Gateway) SwitchIdentity(ctx context.Context, id Identity) {
	g.mu.Lock()
	defer g.mu.Unlock()
	old := g.identity()
	g.setIdentity(id)
	old.end()
	g.load(ctx)
}

// errIdentitySwitched ends a stream that began before the sign-in of the gateway changed.
var errIdentitySwitched = ReasonStatus(codes.Unauthenticated, ReasonIdentitySwitched, "sign-in was turned on at this gateway since the stream began: sign in and open it again", nil)

// whileInForce is h for a connection that stays open: its request ends when the sign-in it began with does.
func (g *Gateway) whileInForce(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		defer context.AfterFunc(g.identity().over, cancel)()
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

// admittedBy is the value that let the request of ctx in, which may be another than the one in force
// by the time its answer is written; the one in force for a request that no call has decided.
func (g *Gateway) admittedBy(ctx context.Context) *Identity {
	if v := visitOf(ctx); v != nil {
		if id := v.by.Load(); id != nil {
			return id
		}
	}
	return g.identity()
}

// authority, grants and mayName are what the base service asks, each of the value in force.
func (g *Gateway) authority() *identityv1.GetAuthorityStatusResponse {
	if f := g.identity().Authority; f != nil {
		return f()
	}
	return nil
}

func (g *Gateway) grants(ctx context.Context) []string {
	if f := g.identity().Grants; f != nil {
		return f(ctx)
	}
	return nil
}

func (g *Gateway) mayName(ctx context.Context) bool {
	f := g.identity().NamesVisible
	return f == nil || f(ctx)
}
