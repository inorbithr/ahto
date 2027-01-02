package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/nodestats"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/testwait"
)

// remoteOrigin is the site a remote browser calls the gateway from.
const remoteOrigin = "https://ahto.example"

// authorityConfig is the authority block serveIdentity writes; a test sets it before the call.
var authorityConfig = "{member: true}"

// identityDir is the p2p folder of the last serveIdentity, where the node key is.
var identityDir string

// serveIdentity runs the command line with the node and the gateway built as `ahto serve`
// builds them, from a config with p2p on, this node an authority member and
// protocol.allow_remote as given, and hands the run's context, the member and the
// gateway's router to check once the group has elected itself. With found, `ahto p2p ca
// init` founds the network first, as a person sets up a fresh node, and check runs once
// the founding is committed and the lease holds.
func serveIdentity(t *testing.T, allowRemote, found bool, check func(ctx context.Context, m *member, h http.Handler)) {
	t.Helper()
	p2pEnv(t)
	dir := t.TempDir()
	if _, _, err := p2p.LoadKey(filepath.Join(dir, "p2p", "acme.key"), true); err != nil {
		t.Fatal(err)
	}
	identityDir = filepath.Join(dir, "p2p")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf(`protocol:
  allow_remote: %t
p2p:
  enabled: true
  dir: %s
  listen: [/ip4/127.0.0.1/tcp/0]
  nat: {port_map: false, autonat: false, hole_punching: false}
  networks:
    - id: acme
      authority: %s
`, allowRemote, filepath.Join(dir, "p2p"), authorityConfig))
	if found {
		init := New("test")
		init.Writer, init.ErrWriter = &bytes.Buffer{}, &bytes.Buffer{}
		if err := init.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p", "ca", "init"}); err != nil {
			t.Fatal(err)
		}
	}
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			who, net, stop, err := serveP2P(ctx)
			if err != nil {
				return err
			}
			defer stop()
			m := who.member()
			if m == nil {
				return fmt.Errorf("authority.member set, identity off")
			}
			g, _, closeAll, err := gateway(ctx, cmd, who, net)
			if err != nil {
				return err
			}
			defer closeAll()
			testwait.Eventually(t, "the group of one elected no leader", func() bool { return m.group.State() == raft.Leader })
			if found {
				testwait.Eventually(t, "the founding did not commit", func() bool { // its last entry is the first certificate
					return m.log.Snapshot().Cert().Epoch == 1 &&
						m.svc.AuthorityStatus().GetLeaseState() == identityv1.GetAuthorityStatusResponse_LEASE_STATE_OK
				})
			}
			check(ctx, m, g.Router())
			return nil
		},
	}
	args := []string{"ahto", "--config", cfgPath, "--log-level", "error", "--lake", filepath.Join(dir, "lake")}
	if err := cmd.Run(t.Context(), args); err != nil {
		t.Fatal(err)
	}
}

// remote is one request from another machine, carrying the session cookie if any.
func remote(t *testing.T, h http.Handler, method, path, body, cookie string) reply {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "http://ahto.example"+path, strings.NewReader(body))
	req.Header.Set("Origin", remoteOrigin)
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		asPage(req, cookie)
	}
	rec := httptest.NewRecorder() // RemoteAddr stays httptest's 192.0.2.1: not loopback
	h.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()
	return read(path, res)
}

// reply is what a test request got back, read whole so no body stays open.
type reply struct {
	path   string
	code   int
	body   []byte
	cookie string // the session secret it set, "" for none
}

func read(path string, res *http.Response) reply {
	var b bytes.Buffer
	_, _ = b.ReadFrom(res.Body)
	r := reply{path: path, code: res.StatusCode, body: b.Bytes()}
	for _, c := range res.Cookies() {
		if strings.HasPrefix(c.Name, protocol.SessionCookie) {
			r.cookie = c.Value + secondPart(r.body)
		}
	}
	return r
}

// asPage puts the session a page holds on req: the first part in the cookie of the gateway's port, the
// second in the header. secret is both, as read keeps them.
func asPage(req *http.Request, secret string) {
	port := req.URL.Port()
	if port == "" {
		port = "page"
	}
	req.AddCookie(&http.Cookie{Name: protocol.SessionCookie + "_" + port, Value: secret[:min(64, len(secret))]})
	req.Header.Set(protocol.PageHeader, cmp.Or(secret[min(64, len(secret)):], protocol.PageNew))
}

// secondPart is page_secret in the answer that opened a page's session, "" in any other.
func secondPart(body []byte) string {
	var a struct {
		Session struct {
			PageSecret string `json:"page_secret"`
		} `json:"session"`
	}
	_ = json.Unmarshal(body, &a)
	return a.Session.PageSecret
}

// decode reads a 200 reply into out.
func decode(t *testing.T, r reply, out proto.Message) {
	t.Helper()
	if r.code != http.StatusOK {
		t.Fatalf("%s: %d: %s", r.path, r.code, r.body)
	}
	if err := protojson.Unmarshal(r.body, out); err != nil {
		t.Fatal(err)
	}
}

// `ahto serve` on an authority member founded by `ahto p2p ca init`: the gateway asks a
// remote caller for a session; the owner signs in with the node's key and invites a person,
// whose new device key joins with the invite from another machine, signs in again later,
// and is refused on the next call once its credential is revoked in the log the group
// commits. Nothing is written to the log by hand but the revoke.
func TestServeSignIn(t *testing.T) {
	// No identity yet: the network has no genesis, and the gateway answers nobody.
	serveIdentity(t, true, false, func(_ context.Context, _ *member, h http.Handler) {
		if code := remote(t, h, http.MethodGet, "/v1/base/info", "", "").code; code == http.StatusOK {
			t.Errorf("a remote call on a network with no genesis: %d", code)
		}
	})
	serveIdentity(t, true, true, func(_ context.Context, m *member, h http.Handler) {
		info := func(cookie string) int {
			t.Helper()
			return remote(t, h, http.MethodGet, "/v1/base/info", "", cookie).code
		}
		if code := info(""); code != http.StatusUnauthorized {
			t.Errorf("a remote call without a session: %d", code)
		}
		// challenge signs text over a fresh challenge with k, returning the nonce and signature.
		challenge := func(k crypto.Signer, text func(fp string, nonce []byte, audience string) []byte) ([]byte, []byte) {
			t.Helper()
			var ch identityv1.CreateSignInChallengeResponse
			decode(t, remote(t, h, http.MethodPost, "/v1/identity/signin/challenge", "{}", ""), &ch)
			digest := sha256.Sum256(text(ch.GetNetworkFingerprint(), ch.GetNonce(), ch.GetAudience()))
			sig, err := k.Sign(rand.Reader, digest[:], crypto.Hash(0))
			if err != nil {
				t.Fatal(err)
			}
			return ch.GetNonce(), sig
		}
		signIn := func(k crypto.Signer, key []byte) string {
			t.Helper()
			nonce, sig := challenge(k, func(fp string, n []byte, aud string) []byte { return identity.SignText(fp, n, remoteOrigin, aud) })
			body, _ := protojson.Marshal(&identityv1.VerifySignInRequest{
				Nonce: nonce,
				Proof: &identityv1.VerifySignInRequest_Key{Key: &identityv1.KeySignature{CredentialId: hex.EncodeToString(key), Signature: sig}},
			})
			res := remote(t, h, http.MethodPost, "/v1/identity/signin", string(body), "")
			decode(t, res, &identityv1.VerifySignInResponse{})
			return res.cookie
		}
		owner := signIn(m.key, m.owner)

		var inv identityv1.CreateInviteResponse
		decode(t, remote(t, h, http.MethodPost, "/v1/identity/invites", `{"role":"ROLE_MEMBER"}`, owner), &inv)
		_, dev, _ := ed25519.GenerateKey(rand.Reader)
		key, _ := p2p.KeyV2(dev)
		nonce, sig := challenge(dev, func(fp string, n []byte, _ string) []byte { return identity.PossessionText(fp, n, key) })
		body, _ := protojson.Marshal(&identityv1.AcceptInviteRequest{Token: inv.GetToken(), Nonce: nonce,
			Credential: &identityv1.NewCredential{Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{
				KeyType: identityv1.KeyType(key[0]), PublicKey: key[1:], Signature: sig,
			}}}})
		res := remote(t, h, http.MethodPost, "/v1/identity/invites/accept", string(body), "")
		var joined identityv1.AcceptInviteResponse
		decode(t, res, &joined)
		cred := m.log.Head()
		var got identityv1.GetSessionResponse
		decode(t, remote(t, h, http.MethodGet, "/v1/identity/session", "", res.cookie), &got)
		if p := got.GetPerson().GetId(); p == "" || p != joined.GetPerson().GetId() {
			t.Fatalf("joined as %v, signed in as %v", &joined, &got)
		}

		secret := signIn(dev, key)
		decode(t, remote(t, h, http.MethodGet, "/v1/identity/session", "", secret), &got)
		if got.GetPerson().GetId() != joined.GetPerson().GetId() {
			t.Fatalf("signed in as %v", &got)
		}
		if code := info(secret); code != http.StatusOK {
			t.Errorf("a signed-in remote read: %d", code)
		}
		// The p2p service links this node across its networks (RFC 0034): a member may
		// not read it, the owner (a network admin) may.
		for _, path := range []string{"/v1/p2p/networks", "/v1/p2p/networks/acme/members", "/v1/p2p/networks/acme/peers/watch"} {
			if code := remote(t, h, http.MethodGet, path, "", secret).code; code != http.StatusForbidden {
				t.Errorf("a member read %s: %d, want 403", path, code)
			}
		}
		decode(t, remote(t, h, http.MethodGet, "/v1/p2p/networks", "", owner), &p2pv1.ListNetworksResponse{})

		// The node's stats name its build, memory and disk (RFC 0037): admin only, signed
		// by the node, and the debug methods that read its data stay denied remotely.
		if code := remote(t, h, http.MethodGet, "/v1/debug/node/stats?window_seconds=1", "", secret).code; code != http.StatusForbidden {
			t.Errorf("a member read the node stats: %d, want 403", code)
		}
		if code := remote(t, h, http.MethodGet, "/v1/debug/node/stats?window_seconds=1", "", "").code; code != http.StatusUnauthorized {
			t.Errorf("node stats without a session: %d, want 401", code)
		}
		var stats debugv1.GetNodeStatsResponse
		decode(t, remote(t, h, http.MethodGet, "/v1/debug/node/stats?window_seconds=1", "", owner), &stats)
		if _, err := nodestats.Verify(&nodestats.Document{Schema: stats.GetSchema(), Body: stats.GetBody(), Fingerprint: stats.GetFingerprint(), Key: stats.GetKey(), Signature: stats.GetSignature()}); err != nil {
			t.Errorf("the owner's node stats do not verify: %v", err)
		}
		var gi basev1.GetInfoResponse
		decode(t, remote(t, h, http.MethodGet, "/v1/base/info", "", owner), &gi)
		for _, d := range gi.GetDeniedRpcs() {
			if strings.HasSuffix(d, "GetNodeStats") {
				t.Errorf("denied_rpcs lists GetNodeStats on a signed-in gateway: %v", gi.GetDeniedRpcs())
			}
		}

		if _, err := m.group.Add(m.key, p2p.Draft{Kind: p2p.KindRevokeCredential, F: [][]byte{key, cred[:]}}, 5*time.Second); err != nil {
			t.Fatal(err)
		}
		if code := info(secret); code != http.StatusUnauthorized {
			t.Errorf("the call after the revoke: %d", code)
		}
	})
}

// A fresh node, founded by `ahto p2p ca init` and nothing else, against `ahto ui` on
// loopback: the node's key mints a code, the code signs a browser on this machine in once
// as the node's owner, who can then make a signed-in call, and a gateway that allows remote
// callers mints none.
func TestUICode(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h) // a real loopback socket: the guard lets it in
		defer srv.Close()
		local := func(method, path, body, cookie string) reply {
			t.Helper()
			req, _ := http.NewRequestWithContext(ctx, method, srv.URL+path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(protocol.PageHeader, protocol.PageNew)
			if cookie != "" {
				asPage(req, cookie)
			}
			res, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = res.Body.Close() }()
			return read(path, res)
		}

		got, err := mintCode(ctx, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		redeem, _ := protojson.Marshal(&identityv1.VerifySignInRequest{Proof: &identityv1.VerifySignInRequest_OneTimeCode{OneTimeCode: got.GetCode()}})
		res := local(http.MethodPost, "/v1/identity/signin", string(redeem), "")
		decode(t, res, &identityv1.VerifySignInResponse{})
		var me identityv1.GetSessionResponse
		decode(t, local(http.MethodGet, "/v1/identity/session", "", res.cookie), &me)
		if base := "http://" + listenTarget(""); !strings.HasPrefix(base, "http://127.0.0.1:") {
			t.Errorf("without a setting the page opens at %s, want the address by number", base)
		}
		if me.GetPerson().GetId() != "owner" || me.GetSession().GetCredentialId() != hex.EncodeToString(m.owner) {
			t.Fatalf("the code signed in %v", &me)
		}
		if res := local(http.MethodGet, "/v1/base/info", "", res.cookie); res.code != http.StatusOK {
			t.Errorf("the owner's signed-in call: %d", res.code)
		}
		if res := local(http.MethodPost, "/v1/identity/signin", string(redeem), ""); res.code != http.StatusUnauthorized {
			t.Errorf("the code a second time: %d", res.code)
		}
		const deadURL = "http://127.0.0.1:1" // a refused connection
		if _, err := mintCode(ctx, deadURL); err == nil || !strings.Contains(err.Error(), "is `ahto serve` running?") {
			t.Errorf("mintCode on a refused connection: %v", err)
		}
	})
	serveIdentity(t, true, true, func(ctx context.Context, m *member, h http.Handler) {
		srv := httptest.NewServer(h)
		defer srv.Close()
		if _, err := mintCode(ctx, srv.URL); err == nil || !strings.Contains(err.Error(), "one-time codes are off") {
			t.Errorf("a code from a gateway that allows remote callers: %v", err)
		}
	})
}

// TestDispatchShareGate: what `ahto serve` hands the agent service carries the authority
// member's network (never empty with identity on) and the one share list a reload changes,
// so a dispatched run is gated (RFC 0034, finding of 2026-12-02). A command that is not serve,
// a node with no p2p server and a node with no identity carry neither: Network "" and nil
// Shares, which the agent service refuses for every dispatched run.
func TestDispatchShareGate(t *testing.T) {
	serveIdentity(t, false, false, func(ctx context.Context, m *member, _ http.Handler) {
		shares := p2p.NewShares([]p2p.Network{{ID: "acme", Share: []p2p.Share{{Repo: "*/*/*", Access: "run"}}}})
		net := p2p.NewServer(nil, shares)
		serve := &ucli.Command{Name: "serve"}
		o := withMember(serve, dispatchOptions(ctx, serve, Settings{}, nil), m, net)
		if o.Network != "acme" || o.Shares != shares {
			t.Errorf("serve: Network = %q, Shares set = %v; want %q and the reloadable list", o.Network, o.Shares == shares, "acme")
		}
		if !o.Shares.Allows(o.Network, "example.com/a/b", p2p.AccessRun) {
			t.Error("the member's network does not reach its share")
		}
		if o.SignIn == nil || o.Recheck == nil {
			t.Error("the member's sign-in and recheck are not set")
		}
		other := &ucli.Command{Name: "agent"}
		if o := withMember(other, dispatchOptions(ctx, other, Settings{}, nil), m, net); o.Network != "" || o.Shares != nil {
			t.Errorf("not serve: Network %q, Shares %v; want empty", o.Network, o.Shares)
		}
		if o := withMember(serve, agent.DispatchOptions{}, m, nil); o.Network != "" || o.Shares != nil {
			t.Errorf("without a p2p server: Network %q, Shares %v; want empty", o.Network, o.Shares)
		}
	})
	if o := withMember(&ucli.Command{Name: "serve"}, agent.DispatchOptions{}, nil, nil); o.Network != "" || o.Shares != nil || o.SignIn != nil {
		t.Errorf("without identity the options are not empty: %+v", o)
	}
}
