package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"sync/atomic"

	"google.golang.org/grpc/codes"

	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// signIn holds the gateway's identity, nil while sign-in is off. What depends on sign-in asks it at
// each call and not once at the start, so sign-in can go on while the gateway runs (atlas/rfc/0059).
// It goes from off to on only: a call the gateway let in before that and that asks here after it
// has no person, and gets the refusal of a caller who is not signed in, never more than before.
type signIn struct {
	m    atomic.Pointer[member]
	page atomic.Pointer[http.Handler] // the browser's routes of the provider sign-in, once sign-in went on
	// enter puts m in force in the running gateway; nil before the gateway is built. left ends, just before
	// that, what answers without a session.
	enter func(m *member) error
	// start starts the sign-in service of n, which runs here, and puts it in force (p2pRuntime.turnOn).
	start func(ctx context.Context, s p2p.Settings, n p2p.Network, first *firstStart) error
	left  []func()
}

func signInOf(m *member) *signIn {
	w := &signIn{}
	w.m.Store(m)
	return w
}

// member is the identity now, nil while sign-in is off.
func (w *signIn) member() *member {
	if w == nil {
		return nil
	}
	return w.m.Load()
}

func (w *signIn) on() bool { return w.member() != nil }

// standing is identity's Standing. With sign-in off every caller is the owner's own machine: it
// answers no person and admin, as Standing does for identity off.
func (w *signIn) standing(ctx context.Context) (person string, admin bool, err error) {
	if m := w.member(); m != nil {
		return m.svc.Standing(ctx)
	}
	return "", true, nil
}

// admin says whether the caller of ctx is a signed-in admin network-wide, for the settings that hide
// server paths from anyone else. With sign-in off nobody is.
func (w *signIn) admin(ctx context.Context) bool { return adminFrom(w.standing)(ctx) }

// mayWriteTask and mayReadBlob are the grants of the caller of ctx; with sign-in off every caller has both.
func (w *signIn) mayWriteTask(ctx context.Context, id string) bool {
	m := w.member()
	return m == nil || m.svc.MayWriteTask(ctx, id)
}

func (w *signIn) mayReadBlob(ctx context.Context, sha string) bool {
	m := w.member()
	return m == nil || m.svc.MayReadBlob(ctx, sha)
}

// snapshot is the membership snapshot of the log the gateway authorizes with, nil while sign-in is off.
func (w *signIn) snapshot() *p2p.Snapshot {
	if m := w.member(); m != nil {
		return m.log.Snapshot()
	}
	return nil
}

// service is the identity service now, nil while sign-in is off.
func (w *signIn) service() *identity.Service {
	if m := w.member(); m != nil {
		return m.svc
	}
	return nil
}

// credential is the gateway's own node key as a credential id in hex, "" while sign-in is off.
func (w *signIn) credential() string {
	if m := w.member(); m != nil {
		return hex.EncodeToString(m.owner)
	}
	return ""
}

// surface is identity's SignInSurface for a gateway that starts without sign-in: closed until it is on.
func (w *signIn) surface() protocol.Surface {
	return protocol.NewPublicSurface("signin", "/signin/", func(*protocol.Gateway) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if h := w.page.Load(); h != nil {
				(*h).ServeHTTP(rw, r)
				return
			}
			protocol.FromError(protocol.ReasonStatus(codes.FailedPrecondition, protocol.ReasonIdentityOff, "sign-in is off on this gateway", nil)).Write(rw)
		})
	})
}

// turnOn puts m, a sign-in service that is ready, in force while the gateway runs. After an error
// nothing changed: the gateway goes on without sign-in.
func (w *signIn) turnOn(m *member) error {
	switch {
	case w.on():
		return errors.New("sign-in is on already")
	case w.enter == nil:
		return errors.New("the gateway is not up yet")
	}
	return w.enter(m)
}
