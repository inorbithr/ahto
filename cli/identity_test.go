package cli

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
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

	"github.com/0x19/ahto/src/identity"
	"github.com/0x19/ahto/src/p2p"
	identityv1 "github.com/0x19/ahto/src/pb/ahto/identity/v1"
	"github.com/0x19/ahto/src/protocol"
)

// remoteOrigin is the site a remote browser calls the gateway from.
const remoteOrigin = "https://ahto.example"

// serveIdentity runs the command line with the node and the gateway built as `ahto serve`
// builds them, from a config with p2p on, this node an authority member and
// protocol.allow_remote as given, and hands the run's context, the member and the
// gateway's router to check once the group has elected itself.
func serveIdentity(t *testing.T, allowRemote bool, check func(ctx context.Context, m *member, h http.Handler)) {
	t.Helper()
	p2pEnv(t)
	dir := t.TempDir()
	if _, _, err := p2p.LoadKey(filepath.Join(dir, "p2p", "acme.key"), true); err != nil {
		t.Fatal(err)
	}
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
      authority: {member: true}
`, allowRemote, filepath.Join(dir, "p2p")))
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			m, stop, err := serveP2P(ctx)
			if err != nil {
				return err
			}
			defer stop()
			if m == nil {
				return fmt.Errorf("authority.member set, identity off")
			}
			g, _, closeAll, err := gateway(ctx, cmd, m)
			if err != nil {
				return err
			}
			defer closeAll()
			waitFor(t, m, "the group of one elected no leader", func() bool { return m.group.State() == raft.Leader })
			check(ctx, m, g.Router())
			return nil
		},
	}
	args := []string{"ahto", "--config", cfgPath, "--log-level", "error", "--lake", filepath.Join(dir, "lake")}
	if err := cmd.Run(t.Context(), args); err != nil {
		t.Fatal(err)
	}
}

// waitFor polls ok for ten seconds, failing with what and the group's state.
func waitFor(t *testing.T, m *member, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: %v %v", what, m.group.State(), m.svc.AuthorityStatus())
		}
	}
}

// seed writes a network's first entries through the group, as the fixture of
// src/identity writes them: genesis, an admin, and a member person with the one device
// key given. It returns the admin's key, the credential's entry hash, and add.
func seed(t *testing.T, m *member, person string, key []byte) (admin crypto.Signer, cred [32]byte, add func(crypto.Signer, p2p.Draft)) {
	t.Helper()
	_, ca, _ := ed25519.GenerateKey(rand.Reader)
	admin, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	var gpub []byte
	for range 4 {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		gpub = append(gpub, pub...)
	}
	caKey, _ := p2p.KeyV2(ca)
	adminKey, _ := p2p.KeyV2(admin)
	add = func(k crypto.Signer, d p2p.Draft) {
		t.Helper()
		if err := m.group.Add(k, d, 5*time.Second); err != nil {
			t.Fatalf("kind %d: %v", d.Kind, err)
		}
	}
	add(ca, p2p.Draft{Kind: p2p.KindGenesis, Arg: 3, F: [][]byte{caKey, gpub}})
	add(ca, p2p.Draft{Kind: p2p.KindDelegate, F: [][]byte{adminKey}})
	add(admin, p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte(person), []byte(person)}})
	add(admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte(person), key}})
	cred = m.log.Head()
	add(admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(identity.RoleMember), F: [][]byte{[]byte(person), nil}})
	return admin, cred, add
}

// remote is one request from another machine, carrying the session cookie if any.
func remote(t *testing.T, h http.Handler, method, path, body, cookie string) reply {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "http://ahto.example"+path, strings.NewReader(body))
	req.Header.Set("Origin", remoteOrigin)
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: protocol.SessionCookie, Value: cookie})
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
		if c.Name == protocol.SessionCookie {
			r.cookie = c.Value
		}
	}
	return r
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

// `ahto serve` on an authority member: the gateway asks a remote caller for a session,
// lets a signed-in one through, and refuses it on the next call once its credential is
// revoked in the log the group commits.
func TestServeSignIn(t *testing.T) {
	serveIdentity(t, true, func(_ context.Context, m *member, h http.Handler) {
		info := func(cookie string) int {
			t.Helper()
			return remote(t, h, http.MethodGet, "/v1/base/info", "", cookie).code
		}
		// No identity yet: the network has no genesis, and the gateway answers nobody.
		if code := info(""); code == http.StatusOK {
			t.Errorf("a remote call on a network with no genesis: %d", code)
		}

		_, dev, _ := ed25519.GenerateKey(rand.Reader)
		key, _ := p2p.KeyV2(dev)
		admin, cred, add := seed(t, m, "p1", key)
		waitFor(t, m, "the lease does not hold", func() bool {
			return m.svc.AuthorityStatus().GetLeaseState() == identityv1.GetAuthorityStatusResponse_LEASE_STATE_OK
		})
		if code := info(""); code != http.StatusUnauthorized {
			t.Errorf("a remote call without a session: %d", code)
		}

		var ch identityv1.CreateSignInChallengeResponse
		decode(t, remote(t, h, http.MethodPost, "/v1/identity/signin/challenge", "{}", ""), &ch)
		digest := sha256.Sum256(identity.SignText(ch.GetNetworkFingerprint(), ch.GetNonce(), remoteOrigin))
		sig, err := dev.Sign(rand.Reader, digest[:], crypto.Hash(0))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := protojson.Marshal(&identityv1.VerifySignInRequest{
			Nonce: ch.GetNonce(),
			Proof: &identityv1.VerifySignInRequest_Key{Key: &identityv1.KeySignature{CredentialId: hex.EncodeToString(key), Signature: sig}},
		})
		res := remote(t, h, http.MethodPost, "/v1/identity/signin", string(body), "")
		decode(t, res, &identityv1.VerifySignInResponse{})
		secret := res.cookie
		var got identityv1.GetSessionResponse
		decode(t, remote(t, h, http.MethodGet, "/v1/identity/session", "", secret), &got)
		if got.GetPerson().GetId() != "p1" {
			t.Fatalf("signed in as %v", &got)
		}
		if code := info(secret); code != http.StatusOK {
			t.Errorf("a signed-in remote read: %d", code)
		}

		add(admin, p2p.Draft{Kind: p2p.KindRevokeCredential, F: [][]byte{key, cred[:]}})
		if code := info(secret); code != http.StatusUnauthorized {
			t.Errorf("the call after the revoke: %d", code)
		}
	})
}

// `ahto ui` against `ahto serve` on loopback: the node's key mints a code, the code signs
// a browser on this machine in once as the node's owner, and a gateway that allows
// remote callers mints none.
func TestUICode(t *testing.T) {
	serveIdentity(t, false, func(ctx context.Context, m *member, h http.Handler) {
		seed(t, m, "owner", m.owner)
		srv := httptest.NewServer(h) // a real loopback socket: the guard lets it in
		defer srv.Close()
		local := func(method, path, body, cookie string) reply {
			t.Helper()
			req, _ := http.NewRequestWithContext(ctx, method, srv.URL+path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			if cookie != "" {
				req.AddCookie(&http.Cookie{Name: protocol.SessionCookie, Value: cookie})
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
		if me.GetPerson().GetId() != "owner" || me.GetSession().GetCredentialId() != hex.EncodeToString(m.owner) {
			t.Fatalf("the code signed in %v", &me)
		}
		if res := local(http.MethodPost, "/v1/identity/signin", string(redeem), ""); res.code != http.StatusUnauthorized {
			t.Errorf("the code a second time: %d", res.code)
		}
	})
	serveIdentity(t, true, func(ctx context.Context, m *member, h http.Handler) {
		seed(t, m, "owner", m.owner)
		srv := httptest.NewServer(h)
		defer srv.Close()
		if _, err := mintCode(ctx, srv.URL); err == nil || !strings.Contains(err.Error(), "one-time codes are off") {
			t.Errorf("a code from a gateway that allows remote callers: %v", err)
		}
	})
}
