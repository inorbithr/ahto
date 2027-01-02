package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

// mint asks for the one-time code with dev's signature over a fresh challenge.
func (f *fixture) mint(t *testing.T, dev crypto.Signer) (string, error) {
	t.Helper()
	c := ctx(origin, "")
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	key, _ := p2p.KeyV2(dev)
	digest := sha256.Sum256(SignText(ch.GetNetworkFingerprint(), ch.GetNonce(), origin, ch.GetAudience()))
	sig, err := dev.Sign(rand.Reader, digest[:], crypto.Hash(0))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := f.client.CreateOneTimeCode(c, &identityv1.CreateOneTimeCodeRequest{
		Nonce: ch.GetNonce(), Key: &identityv1.KeySignature{CredentialId: hexKey(key), Signature: sig},
	})
	return resp.GetCode(), err
}

// redeem signs in with a one-time code from a call carrying session, if any, and returns
// the response and the new session's secret.
func (f *fixture) redeem(c context.Context, otc string) (*identityv1.VerifySignInResponse, string, error) {
	var hdr metadata.MD
	resp, err := f.client.VerifySignIn(c, codeReq(otc), grpc.Header(&hdr))
	return resp, setSession(hdr), err
}

// The code of `ahto ui`: only the node's own key mints it; it signs a browser in as the
// node owner once, within five minutes, never as a reauthentication; a few hold at once;
// a wrong guess spends them all; with allow_remote (no Owner) there are none.
func TestOneTimeCode(t *testing.T) {
	f := newFixture(t)
	owner := f.person(t, "owner", RoleAdmin, "")
	other := f.person(t, "p2", RoleAdmin, "")
	f.svc.Owner, _ = p2p.KeyV2(owner)

	_, err := f.mint(t, other)
	code(t, err, codes.PermissionDenied)

	c1, err := f.mint(t, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(c1) != 8 {
		t.Fatalf("code %q is not 8 characters", c1)
	}
	resp, secret, err := f.redeem(ctx(origin, ""), c1)
	if err != nil {
		t.Fatal(err)
	}
	if secret == "" || resp.GetPerson().GetId() != "owner" || resp.GetSession().GetCredentialId() != hexKey(f.svc.Owner) {
		t.Fatalf("redeemed into %v, secret %t", resp, secret != "")
	}
	_, _, err = f.redeem(ctx(origin, ""), c1)
	code(t, err, codes.Unauthenticated) // a second time

	// With a session present the code is refused and stays live for the browser.
	c2, err := f.mint(t, owner)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = f.redeem(ctx(origin, sessionID(t, secret)), c2)
	code(t, err, codes.PermissionDenied)
	if _, _, err = f.redeem(ctx(origin, ""), c2); err != nil {
		t.Fatal(err)
	}

	c3, err := f.mint(t, owner)
	if err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(codeLife)
	_, _, err = f.redeem(ctx(origin, ""), c3)
	code(t, err, codes.Unauthenticated) // expired

	c4, err := f.mint(t, owner)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = f.redeem(ctx(origin, ""), "AAAAAAAA")
	code(t, err, codes.Unauthenticated)
	_, _, err = f.redeem(ctx(origin, ""), c4)
	code(t, err, codes.Unauthenticated) // the wrong guess spent it

	// Commands run side by side each redeem their own code; one past liveCodes pushes out
	// the oldest, and a wrong guess spends every live code.
	var live []string
	for range liveCodes + 1 {
		c, err := f.mint(t, owner)
		if err != nil {
			t.Fatal(err)
		}
		live = append(live, c)
	}
	_, _, err = f.redeem(ctx(origin, ""), live[0])
	code(t, err, codes.Unauthenticated) // pushed out, and it spent the others
	for range 2 {
		c, err := f.mint(t, owner)
		if err != nil {
			t.Fatal(err)
		}
		live = append(live, c)
	}
	for _, c := range live[len(live)-2:] {
		if _, _, err := f.redeem(ctx(origin, ""), c); err != nil {
			t.Fatalf("a code minted beside another: %v", err)
		}
	}

	f.svc.Owner = nil
	_, err = f.mint(t, owner)
	code(t, err, codes.FailedPrecondition)
	_, _, err = f.redeem(ctx(origin, ""), "AAAAAAAA")
	code(t, err, codes.FailedPrecondition)
}

// Through the gateway's handler with protocol.allow_remote on (atlas/adr/0071): a browser on
// this machine sends no write token, so the gateway does not mark it Loopback, but it comes
// from a loopback socket with no forwarding header (SocketLocal). The one-time code of
// `ahto ui` still redeems from it, and the lease check of a non-voter lets it through. A
// request a proxy marked (X-Forwarded-For) is refused the code (errLocal) and waits for the
// lease like a remote caller.
func TestOneTimeCodeAndLeaseThroughHandlerWithAllowRemote(t *testing.T) {
	f := newFixture(t)
	owner := f.person(t, "owner", RoleAdmin, "")
	f.svc.Owner, _ = p2p.KeyV2(owner)
	g, err := protocol.New(t.Context(), protocol.Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: "s3cret-write-token"}, protocol.Options{
		Version: "test", Environment: "development", Logger: f.logger,
		Local: []protocol.Local{f.svc.Local()}, Identity: protocol.Identity{Authorize: f.svc.Authorize},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	post := func(body string, header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:8080/v1/identity/signin", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:5000"
		req.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		rec := httptest.NewRecorder()
		g.Router().ServeHTTP(rec, req)
		return rec
	}
	c1, err := f.mint(t, owner)
	if err != nil {
		t.Fatal(err)
	}
	if rec := post(`{"one_time_code":"`+c1+`"}`, "X-Forwarded-For", "198.51.100.5"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "loopback only") {
		t.Errorf("a forwarded redeem: %d %s, want the loopback-only refusal", rec.Code, rec.Body)
	}
	if rec := post(`{"one_time_code":"` + c1 + `"}`); rec.Code != http.StatusOK {
		t.Errorf("a redeem from this machine's socket without the token: %d %s", rec.Code, rec.Body)
	}

	l := f.svc.lease.(*testLease)
	l.serving, l.nonVoter = false, true
	ping := `{"one_time_code":"AAAAAAAA"}` // any identity call: the lease check comes first
	if rec := post(ping, "X-Forwarded-For", "198.51.100.5"); !strings.Contains(rec.Body.String(), "authority.voters") {
		t.Errorf("a forwarded call on a non-voter: %d %s, want the non-voter refusal", rec.Code, rec.Body)
	}
	if rec := post(ping); strings.Contains(rec.Body.String(), "authority.voters") || strings.Contains(rec.Body.String(), "lease") {
		t.Errorf("a call from this machine's socket on a non-voter waited for the lease: %d %s", rec.Code, rec.Body)
	}
}
