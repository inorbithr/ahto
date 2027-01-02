package identity

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
)

// logWriter commits straight to the fixture's log, as the authority group does once the
// entry is committed.
type logWriter struct{ l *p2p.LogV2 }

func (w logWriter) Add(key crypto.Signer, d p2p.Draft, _ time.Duration) ([]byte, error) {
	return w.l.Add(key, d)
}

// writes lets the fixture's service commit invites, as the admin of its network.
func (f *fixture) writes() { f.svc.Writer, f.svc.Key = logWriter{f.log}, f.admin }

// accept joins with token and a fresh dev key over a challenge of origin, proving the key
// with sign; it returns the key, the answer and the session secret.
func (f *fixture) accept(c context.Context, token string, dev crypto.Signer, sign func(fp string, nonce, key []byte) []byte) (*identityv1.AcceptInviteResponse, string, error) {
	return f.acceptCode(c, token, "", dev, sign)
}

// acceptCode is accept with the invite's code.
func (f *fixture) acceptCode(c context.Context, token, code string, dev crypto.Signer, sign func(fp string, nonce, key []byte) []byte) (*identityv1.AcceptInviteResponse, string, error) {
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		return nil, "", err
	}
	key, _ := p2p.KeyV2(dev)
	digest := sha256.Sum256(sign(ch.GetNetworkFingerprint(), ch.GetNonce(), key))
	sig, err := dev.Sign(rand.Reader, digest[:], crypto.Hash(0))
	if err != nil {
		return nil, "", err
	}
	var hdr metadata.MD
	resp, err := f.client.AcceptInvite(c, &identityv1.AcceptInviteRequest{
		Token: token, Nonce: ch.GetNonce(), Code: code,
		Credential: &identityv1.NewCredential{Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{
			KeyType: identityv1.KeyType(key[0]), PublicKey: key[1:], Signature: sig,
		}}},
	}, grpc.Header(&hdr))
	return resp, setSession(hdr), err
}

func newDevice(t *testing.T) crypto.Signer {
	t.Helper()
	_, dev, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return dev
}

func possession(fp string, nonce, key []byte) []byte { return PossessionText(fp, nonce, key) }

// An admin invites; a new device key joins with the token once, signed in at once, and
// signs in again later as that person. A used, expired, tampered or unknown token, a
// sign-in signature in place of a proof of possession, and a node's transport role are
// refused.
func TestInvite(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))

	inv, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := base64.RawURLEncoding.DecodeString(inv.GetToken())
	if err != nil || len(tok) != 32 {
		t.Fatalf("token %q is not 256 bits of base64url", inv.GetToken())
	}
	i := inv.GetInvite()
	if i.GetRole() != identityv1.Role_ROLE_MEMBER || i.GetCreatedByPersonId() != "p1" || i.GetState() != identityv1.State_STATE_ACTIVE ||
		i.GetExpiresAt().AsTime().Sub(f.clock) != testerInviteTTL || i.GetUsedByPersonId() != "" {
		t.Fatalf("invite %v", i)
	}

	c := ctx(origin, "")
	dev := newDevice(t)
	// A sign-in signature over the same challenge proves nothing here.
	signin := func(fp string, nonce, _ []byte) []byte { return SignText(fp, nonce, origin, f.svc.Self) }
	if _, _, err := f.accept(c, inv.GetToken(), dev, signin); err == nil {
		t.Fatal("a sign-in signature stood as a proof of possession")
	}
	tampered := []byte(inv.GetToken())
	tampered[0] ^= 1
	for _, bad := range []string{string(tampered), base64.RawURLEncoding.EncodeToString(make([]byte, 32)), "", "!"} {
		_, _, err := f.accept(c, bad, newDevice(t), possession)
		code(t, err, codes.Unauthenticated)
	}

	resp, secret, err := f.accept(c, inv.GetToken(), dev, possession)
	if err != nil {
		t.Fatal(err)
	}
	p := resp.GetPerson().GetId()
	if len(p) != 32 || resp.GetSession().GetId() != sessionID(t, secret) || resp.GetSession().GetPersonId() != p {
		t.Fatalf("joined as %v", resp)
	}
	key, _ := p2p.KeyV2(dev)
	if g, ok := f.log.Snapshot().Credential(key); !ok || g.Person != p || g.Roles != RoleMember {
		t.Fatalf("the log binds %v %v", g, ok)
	}
	again, _, err := f.signIn(c, dev, origin)
	if err != nil || again.GetPerson().GetId() != p {
		t.Fatalf("sign-in with the joined key: %v %v", again, err)
	}

	_, _, err = f.accept(c, inv.GetToken(), newDevice(t), possession)
	code(t, err, codes.Unauthenticated)
	list, err := f.client.ListInvites(as, &identityv1.ListInvitesRequest{})
	if err != nil || len(list.GetInvites()) != 1 || list.GetInvites()[0].GetUsedByPersonId() != p ||
		list.GetInvites()[0].GetState() != identityv1.State_STATE_EXPIRED {
		t.Fatalf("listed %v %v", list, err)
	}

	short, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_ADMIN, Ttl: durationpb.New(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(time.Hour)
	as = ctx(origin, sessionID(t, f.session(t, admin)))
	_, _, err = f.accept(ctx(origin, ""), short.GetToken(), newDevice(t), possession)
	code(t, err, codes.Unauthenticated)

	for _, bad := range []*identityv1.CreateInviteRequest{
		{},
		{Role: identityv1.Role_ROLE_MEMBER, Ttl: durationpb.New(-time.Second)},
		{Role: identityv1.Role_ROLE_MEMBER, Ttl: durationpb.New(inviteMax + time.Second)},
	} {
		_, err := f.client.CreateInvite(as, bad)
		code(t, err, codes.InvalidArgument)
	}

	node, err := f.client.CreateInvite(as, &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	p256, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pk, _ := p2p.KeyV2(p256)
	digest := sha256.Sum256(PossessionText(ch.GetNetworkFingerprint(), ch.GetNonce(), pk))
	r, ss, _ := ecdsa.Sign(rand.Reader, p256, digest[:])
	sig := make([]byte, 64) // a P-256 key signs r||s, 32 bytes each, as the log verifies
	r.FillBytes(sig[:32])
	ss.FillBytes(sig[32:])
	dk := &identityv1.DeviceKey{KeyType: identityv1.KeyType(pk[0]), PublicKey: pk[1:], Signature: sig, TransportRole: identityv1.TransportRole_TRANSPORT_ROLE_MEMBER}
	req := &identityv1.AcceptInviteRequest{Token: node.GetToken(), Nonce: ch.GetNonce(),
		Credential: &identityv1.NewCredential{Key: &identityv1.NewCredential_DeviceKey{DeviceKey: dk}}}
	_, err = f.client.AcceptInvite(c, req)
	code(t, err, codes.Unimplemented)
	dk.TransportRole = identityv1.TransportRole_TRANSPORT_ROLE_UNSPECIFIED
	if resp, err := f.client.AcceptInvite(c, req); err != nil || f.log.Snapshot().Invites()[2].UsedBy != resp.GetPerson().GetId() {
		t.Fatalf("a P-256 key joins: %v %v", resp, err)
	}
	_, err = f.client.AcceptInvite(c, req)
	code(t, err, codes.Unauthenticated) // the challenge is spent, the invite used
}

// Only an admin creates or lists invites; anyone may accept one.
func TestInviteAuthorize(t *testing.T) {
	f := newFixture(t)
	g, _ := f.gateway(t)
	m := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	a := caller(t, f.session(t, f.person(t, "p2", RoleAdmin, "")))
	for _, r := range []struct {
		c    *protocol.Caller
		rpc  string
		want codes.Code
	}{
		{m, "identity.CreateInvite", codes.PermissionDenied},
		{m, "identity.ListInvites", codes.PermissionDenied},
		{a, "identity.CreateInvite", codes.OK},
		{a, "identity.ListInvites", codes.OK},
		{&protocol.Caller{Loopback: true}, "identity.AcceptInvite", codes.OK},
		{&protocol.Caller{Loopback: true}, "identity.CreateInvite", codes.Unauthenticated},
	} {
		rpc, ok := g.Lookup(r.rpc)
		if !ok {
			t.Fatalf("no rpc %s", r.rpc)
		}
		_, err := f.svc.Authorize(r.c, rpc, nil)
		code(t, err, r.want)
	}
}

// The calls that finish a join are admin-only: a member is refused, an admin passes.
func TestP2PJoinCallsAdminOnly(t *testing.T) {
	f := newFixture(t)
	pl, err := p2p.NewServer(nil, nil).Local()
	if err != nil {
		t.Fatal(err)
	}
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{
		Version: "test", Environment: "development", Logger: f.logger,
		Local: []protocol.Local{f.svc.Local(), pl}, Identity: protocol.Identity{Authorize: f.svc.Authorize},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	m := caller(t, f.session(t, f.person(t, "p1", RoleMember, "")))
	a := caller(t, f.session(t, f.person(t, "p2", RoleAdmin, "")))
	// A read-only p2p RPC is refused to a member only by the admin-only service gate; the
	// write fallthrough would let a member read it.
	for _, name := range []string{"p2p.ListNetworks", "p2p.AdmitMember", "p2p.PublishLog", "p2p.FinishJoin"} {
		rpc, ok := g.Lookup(name)
		if !ok {
			t.Fatalf("no rpc %s", name)
		}
		_, err := f.svc.Authorize(m, rpc, nil)
		code(t, err, codes.PermissionDenied)
		_, err = f.svc.Authorize(a, rpc, nil)
		code(t, err, codes.OK)
	}
}

// An invite's token reaches no log: not the membership log, not the gateway's, not slog;
// only the answer that made it.
func TestInviteNotLogged(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	f := newFixture(t)
	f.writes()
	f.logger = zerolog.New(&logs).Level(zerolog.TraceLevel)
	_, url := f.gateway(t)
	ck := f.session(t, f.person(t, "p1", RoleAdmin, ""))

	var inv identityv1.CreateInviteResponse
	send(t, http.MethodPost, url+"/v1/identity/invites", `{"role":"ROLE_MEMBER"}`, url, ck).decode(t, &inv)
	var ch identityv1.CreateSignInChallengeResponse
	send(t, http.MethodPost, url+"/v1/identity/signin/challenge", "{}", url, "").decode(t, &ch)
	dev := newDevice(t)
	key, _ := p2p.KeyV2(dev)
	digest := sha256.Sum256(PossessionText(ch.GetNetworkFingerprint(), ch.GetNonce(), key))
	sig, _ := dev.Sign(rand.Reader, digest[:], crypto.Hash(0))
	body, _ := protojson.Marshal(&identityv1.AcceptInviteRequest{Token: inv.GetToken(), Nonce: ch.GetNonce(),
		Credential: &identityv1.NewCredential{Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{
			KeyType: identityv1.KeyType(key[0]), PublicKey: key[1:], Signature: sig,
		}}}})
	res := send(t, http.MethodPost, url+"/v1/identity/invites/accept", string(body), url, "")
	res.decode(t, &identityv1.AcceptInviteResponse{})
	if res.cookie == nil {
		t.Fatal("accepting signed nobody in")
	}
	// Reused, it is refused; the refusal does not quote it either.
	again := send(t, http.MethodPost, url+"/v1/identity/invites/accept", string(body), url, "")
	if again.code == http.StatusOK || strings.Contains(again.body, inv.GetToken()) {
		t.Fatalf("a reused invite: %d %s", again.code, again.body)
	}
	list := send(t, http.MethodGet, url+"/v1/identity/invites", "", url, ck)

	tok, _ := base64.RawURLEncoding.DecodeString(inv.GetToken())
	if logs.Len() == 0 {
		t.Fatal("the gateway logged nothing; the check would prove nothing")
	}
	for name, b := range map[string][]byte{"logs": logs.Bytes(), "membership log": f.log.Encode(), "list": []byte(list.body)} {
		if bytes.Contains(b, []byte(inv.GetToken())) || bytes.Contains(b, tok) {
			t.Errorf("the token is in the %s", name)
		}
	}
}

// A display name is at most maxName bytes of valid UTF-8 with no control characters; a
// name outside that is refused before the challenge is looked at.
func TestDisplayName(t *testing.T) {
	f := newFixture(t)
	c := ctx(origin, "")
	for _, c2 := range []struct {
		name string
		code codes.Code
	}{
		{"Ana Kovač", codes.Unauthenticated},
		{strings.Repeat("ž", 32), codes.Unauthenticated},
		{strings.Repeat("a", 65), codes.InvalidArgument},
		{"Ana\nKovač", codes.InvalidArgument},
		{"Ana\u0085Kovač", codes.InvalidArgument},
	} {
		_, err := f.client.AcceptInvite(c, &identityv1.AcceptInviteRequest{DisplayName: c2.name, Nonce: make([]byte, nonceLen)})
		if status.Code(err) != c2.code {
			t.Errorf("%q: %v, want %v", c2.name, err, c2.code)
		}
	}
}
