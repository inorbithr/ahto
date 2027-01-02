package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	lcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
)

// The admin's round: `ca init` makes the CA and the log once; `admit` and `revoke` sign
// entries; `network` prints them; `publish` hands the log to a live bootstrap node that
// started from a copy of the log; `psk` writes a key once and never replaces it.
func TestP2PMembersCommands(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n  networks:\n    - id: acme\n", keys))
	ahto := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		cmd := New("test")
		cmd.Writer, cmd.ErrWriter = &out, &errOut
		err := cmd.Run(t.Context(), append([]string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p"}, args...))
		return out.String(), err
	}

	if _, err := ahto("admit", "12D3KooWNotYet"); err == nil {
		t.Error("admit before ca init")
	}
	out, err := ahto("ca", "init")
	ca := regexp.MustCompile(`(?m)^ca: (ed25519:\S+)$`).FindStringSubmatch(out)
	if err != nil || ca == nil || !strings.Contains(out, "fingerprint: ") {
		t.Fatalf("ca init: %q %v", out, err)
	}
	if again, err := ahto("ca", "init"); err != nil || again != out {
		t.Errorf("a second ca init changed something: %q %v", again, err)
	}

	// The admin node's own key, and a bootstrap node with its key in another directory.
	if _, err := ahto("init"); err != nil {
		t.Fatal(err)
	}
	_, admin, err := p2p.LoadKey(filepath.Join(keys, "acme.key"), false)
	if err != nil {
		t.Fatal(err)
	}
	bs := p2p.Settings{Mode: p2p.ModeServer, Dir: filepath.Join(dir, "boot"), Listen: []string{"/ip4/127.0.0.1/tcp/0"}}
	bs.NAT = p2p.NAT{PortMap: new(false), AutoNAT: new(false), HolePunching: new(false)}
	_, boot, err := p2p.LoadKey(filepath.Join(bs.Dir, "acme.key"), true)
	if err != nil {
		t.Fatal(err)
	}

	if out, err := ahto("admit", boot.String(), "--name", "boot-1", "--role", "bootstrap", "--role", "relay", "--expires", "30d"); err != nil ||
		!strings.Contains(out, "entry 1: admit "+boot.String()+" (boot-1), roles bootstrap,relay, expires 20") {
		t.Fatalf("admit: %q %v", out, err)
	}
	if _, err := ahto("admit", admin.String(), "--name", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := ahto("admit", "not-a-peer"); err == nil {
		t.Error("admit took a bad peer id")
	}
	if _, err := ahto("admit", boot.String(), "--expires", "soon"); err == nil || !strings.Contains(err.Error(), "--expires") {
		t.Errorf("admit took a bad --expires: %v", err)
	}
	if _, err := ahto("admit", boot.String(), "--role", "root"); err == nil {
		t.Error("admit took an unknown role")
	}

	// The bootstrap node starts from a copy of the log, as the docs say for the first time.
	log, err := os.ReadFile(filepath.Join(keys, "acme.members"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bs.Dir, "acme.members"), log, 0o600); err != nil {
		t.Fatal(err)
	}
	bs.Networks = []p2p.Network{{ID: "acme", CA: ca[1]}}
	bs.SetDefaults()
	bn, err := p2p.New(bs, bs.Networks[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bn.Close() })
	to := fmt.Sprintf("%s/p2p/%s", bn.Host().Addrs()[0], boot)

	_, newcomer, err := p2p.LoadKey(filepath.Join(dir, "laptop", "acme.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ahto("admit", newcomer.String(), "--name", "laptop-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := ahto("revoke", newcomer.String()); err != nil {
		t.Fatal(err)
	}
	out, err = ahto("network")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"network: acme", "ca: " + ca[1], "entries: 5,", "boot-1", "admin", "laptop-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("network output lacks %q:\n%s", want, out)
		}
	}
	if !regexp.MustCompile(`(?m)^laptop-1 .*never +revoked$`).MatchString(out) {
		t.Errorf("laptop-1 is not shown revoked:\n%s", out)
	}

	out, err = ahto("publish", "--to", to)
	if err != nil || !strings.Contains(out, boot.String()+": ok") || !strings.Contains(out, "log: 5 entries") {
		t.Fatalf("publish: %q %v", out, err)
	}
	if n := bn.Log().Len(); n != 5 {
		t.Errorf("the bootstrap node has %d entries after publish, want 5", n)
	}
	if m, ok := bn.Log().Member(newcomer); !ok || !m.Revoked {
		t.Errorf("the bootstrap node does not know laptop-1 is revoked: %+v %v", m, ok)
	}
	// The CA machine that also runs the bootstrap cannot dial itself: publish says to send
	// SIGHUP, and skips its own address when another target is given.
	self := "/ip4/127.0.0.1/tcp/4100/p2p/" + admin.String()
	if _, err := ahto("publish", "--to", self); err == nil || !strings.Contains(err.Error(), "SIGHUP") {
		t.Errorf("publish to this node itself: %v", err)
	}
	if out, err := ahto("publish", "--to", self, "--to", to); err != nil || !strings.Contains(out, boot.String()+": ok") || strings.Contains(out, admin.String()) {
		t.Errorf("publish with this node and another target: %q %v", out, err)
	}
	if _, err := ahto("publish"); err == nil || !strings.Contains(err.Error(), "--to") {
		t.Errorf("publish with no bootstrap and no --to: %v", err)
	}

	out, err = ahto("psk")
	if err != nil || !strings.Contains(out, "psk: "+filepath.Join(keys, "acme.psk")) {
		t.Fatalf("psk: %q %v", out, err)
	}
	if _, err := p2p.LoadPSK(filepath.Join(keys, "acme.psk")); err != nil {
		t.Errorf("the psk file does not load: %v", err)
	}
	if _, err := ahto("psk"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("a second psk: %v", err)
	}
}

func TestParseExpires(t *testing.T) {
	now := time.Date(2026, 11, 24, 10, 0, 0, 500, time.UTC)
	for in, want := range map[string]time.Time{
		"":                          {},
		"30d":                       now.Add(30 * 24 * time.Hour).Truncate(time.Second),
		"720h":                      now.Add(720 * time.Hour).Truncate(time.Second),
		"2027-01-31":                time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC),
		"2027-01-31T08:00:00+02:00": time.Date(2027, 1, 31, 6, 0, 0, 0, time.UTC),
	} {
		if got, err := parseExpires(in, now); err != nil || !got.Equal(want) {
			t.Errorf("parseExpires(%q) = %v %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"soon", "0d", "-1h", "-3d", "31/01/2027"} {
		if _, err := parseExpires(in, now); err == nil {
			t.Errorf("parseExpires(%q) took it", in)
		}
	}
}

// `ca init` on an authority member founds the network once (RFC 0014): a member the v1 log
// admitted before it is a workload of the founding log, the node key is the owner's
// credential with the admin role, the first certificate is epoch 1, and a second run
// changes no byte.
func TestCAInitFounds(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	cfg := "p2p:\n  dir: %s\n  networks:\n    - id: acme\n%s"
	writeConfig(t, cfgPath, fmt.Sprintf(cfg, keys, ""))
	ahto := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		cmd := New("test")
		cmd.Writer, cmd.ErrWriter = &out, &errOut
		err := cmd.Run(t.Context(), append([]string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p"}, args...))
		return out.String(), err
	}
	if _, err := ahto("ca", "init"); err != nil {
		t.Fatal(err)
	}
	_, pub, _ := lcrypto.GenerateEd25519Key(rand.Reader)
	build, _ := peer.IDFromPublicKey(pub)
	if _, err := ahto("admit", build.String(), "--name", "build-1", "--role", "relay"); err != nil {
		t.Fatal(err)
	}

	writeConfig(t, cfgPath, fmt.Sprintf(cfg, keys, "      authority: {member: true}\n"))
	out, err := ahto("ca", "init")
	m := regexp.MustCompile(`(?m)^genesis: (\S+) `).FindStringSubmatch(out)
	if err != nil || m == nil {
		t.Fatalf("ca init on an authority member: %q %v", out, err)
	}
	first, err := os.ReadFile(m[1])
	if err != nil {
		t.Fatal(err)
	}
	if again, err := ahto("ca", "init"); err != nil || again != out {
		t.Errorf("a second ca init printed something else: %q %v", again, err)
	}
	if !strings.Contains(out, "Recovery is not ready: this node is the one guardian (1 of 1)") {
		t.Errorf("ca init does not say recovery still needs guardians:\n%s", out)
	}
	// --wait with the node down waits quietly until it is stopped.
	defer func(d time.Duration) { recoveryPoll = d }(recoveryPoll)
	recoveryPoll = 5 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	var waited bytes.Buffer
	wait := New("test")
	wait.Writer, wait.ErrWriter = &waited, io.Discard
	err = wait.Run(ctx, []string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p", "ca", "init", "--wait", "--listen", "127.0.0.1:1"})
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(waited.String(), "recovery:") {
		t.Errorf("ca init --wait with no node: %v\n%s", err, waited.String())
	}
	if b, err := os.ReadFile(m[1]); err != nil || !bytes.Equal(b, first) {
		t.Errorf("a second ca init changed the founding log: %v", err)
	}

	l, err := p2p.LoadLogV2(m[1], "acme", nil)
	if err != nil {
		t.Fatal(err)
	}
	snap := l.Snapshot()
	if g, ok := snap.Lookup(build); !ok || !g.Live || g.Person != string(build) || g.Transport != 1<<slices.Index(p2p.Roles, p2p.RoleRelay) {
		t.Errorf("the v1 member as a workload: %+v %t", g, ok)
	}
	nk, self, err := p2p.LoadKey(filepath.Join(keys, "acme.key"), false)
	if err != nil {
		t.Fatal(err)
	}
	node, _ := p2p.Ed25519(nk)
	cred, _ := p2p.KeyV2(node)
	if g, ok := snap.Credential(cred); !ok || !g.Live || g.Person != "owner" || g.Roles&identity.RoleAdmin == 0 {
		t.Errorf("the node key as the owner's admin credential: %+v %t", g, ok)
	}
	if c := snap.Cert(); c.Epoch != 1 || !c.Holds(self) || snap.Profile() != p2p.ProfilePersonal {
		t.Errorf("the first certificate %d and profile %q", c.Epoch, snap.Profile())
	}

	// The first start with sign-in brings the founding up to date with the member log, once: after its
	// group ran, the group's log is the one that counts.
	_, pub, _ = lcrypto.GenerateEd25519Key(rand.Reader)
	late, _ := peer.IDFromPublicKey(pub)
	writeConfig(t, cfgPath, fmt.Sprintf(cfg, keys, ""))
	for _, args := range [][]string{{"revoke", build.String()}, {"admit", late.String(), "--name", "late"}} {
		if _, err := ahto(args...); err != nil {
			t.Fatal(err)
		}
	}
	s := p2p.Settings{Dir: keys, Networks: []p2p.Network{{ID: "acme", Authority: p2p.Authority{Member: true}}}}
	s.SetDefaults()
	fresh := func() []byte {
		t.Helper()
		if err := freshFounding(s, s.Networks[0]); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(m[1])
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	now := fresh()
	if l, err = p2p.LoadLogV2(m[1], "acme", nil); err != nil || !bytes.HasPrefix(now, first) {
		t.Fatalf("the founding was not only added to: %v", err)
	}
	if gone, _ := l.Snapshot().Admits(build); gone {
		t.Error("the founding admits a member the member log removed")
	}
	if in, _ := l.Snapshot().Admits(late); !in {
		t.Error("the founding lacks a member the member log admitted")
	}
	if !bytes.Equal(fresh(), now) {
		t.Error("a second start added to the founding again")
	}
	// A member log that is not there takes nobody out.
	v1 := s.LogPath(s.Networks[0])
	if err := os.Rename(v1, v1+".away"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fresh(), now) {
		t.Error("a missing member log changed the founding")
	}
	if _, err := ahto("ca", "init"); err != nil { // begins the log again
		t.Fatal(err)
	}
	if !bytes.Equal(fresh(), now) {
		t.Error("a member log begun again changed the founding")
	}
	otherCA, err := p2p.PublicCA(nk)
	if err != nil {
		t.Fatal(err)
	}
	other := p2p.NewLog("acme", nil)
	if _, err := other.Add(nk, p2p.Entry{Action: p2p.ActGenesis, Key: otherCA}); err != nil {
		t.Fatal(err)
	}
	if err := other.Save(v1); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fresh(), now) {
		t.Error("the member log of another CA changed the founding")
	}
	if err := os.Rename(v1+".away", v1); err != nil {
		t.Fatal(err)
	}
	if _, err := ahto("revoke", late.String()); err != nil {
		t.Fatal(err)
	}
	// A founding whose last entry is later than this node's clock, as the clock was ahead, is added to all the same.
	ahead := p2p.Draft{Kind: p2p.KindPerson, Time: uint64(time.Now().Add(10 * time.Second).Unix()), F: [][]byte{[]byte("p"), []byte("p")}}
	if _, err := l.Add(node, ahead); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(m[1]); err != nil {
		t.Fatal(err)
	}
	now = fresh()
	if l, err = p2p.LoadLogV2(m[1], "acme", nil); err != nil {
		t.Fatal(err)
	}
	if gone, _ := l.Snapshot().Admits(late); gone {
		t.Error("with the clock behind the founding, a removed member stays")
	}
	if _, err := ahto("admit", build.String(), "--name", "build-1"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(s.AuthorityDir(s.Networks[0]), "raft"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fresh(), now) {
		t.Error("the founding changed after its group ran")
	}

	// From then on the identity log says who is a member: the command signs nothing and says where to go,
	// as RevokeMember does. Without sign-in it signs as before.
	members, err := os.ReadFile(v1)
	if err != nil {
		t.Fatal(err)
	}
	writeConfig(t, cfgPath, fmt.Sprintf(cfg, keys, "      authority: {member: true}\n"))
	// The setting put on by hand after a first key that did not finish: the group's files say it ran.
	if err := markBegan(s, s.Networks[0], beganPending); err != nil {
		t.Fatal(err)
	}
	_, err = ahto("revoke", build.String())
	if p2p.ReasonOf(err) != p2p.ReasonIdentityMember || !strings.Contains(err.Error(), "/v1/p2p/networks/acme/members/"+build.String()+":revoke") || !strings.Contains(err.Error(), "/v1/identity/revoke") {
		t.Errorf("a revoke with sign-in on: %v", err)
	}
	if b, err := os.ReadFile(v1); err != nil || !bytes.Equal(b, members) {
		t.Errorf("the refused revoke changed the member log: %v", err)
	}
	writeConfig(t, cfgPath, fmt.Sprintf(cfg, keys, ""))
	if _, err := ahto("revoke", build.String()); err != nil {
		t.Errorf("a revoke without sign-in: %v", err)
	}
}

// TestRekeyLandStopsWithCtx proves the wait after a rekey ends at once, with the cancel error,
// when the context is cancelled, instead of sitting out its second.
func TestRekeyLandStopsWithCtx(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	err := rekeyLand(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("rekeyLand on a cancelled ctx = %v, want context.Canceled", err)
	}
	if d := time.Since(start); d >= 900*time.Millisecond {
		t.Fatalf("rekeyLand took %v on a cancelled ctx, want far under its second", d)
	}
}

// TestRekeyLandedSaysTheRekeyLanded proves a cancel during the wait after a landed rekey
// names the rekey entry and that only the wait stopped, and still wraps the cancel error.
func TestRekeyLandedSaysTheRekeyLanded(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := rekeyLanded(ctx, &identityv1.RekeyCAResponse{RekeyAt: 7})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want it to wrap context.Canceled", err)
	}
	for _, want := range []string{"rekeyed at entry 7", "only the wait"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to contain %q", err, want)
		}
	}
}
