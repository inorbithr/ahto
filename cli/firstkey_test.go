package cli

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	ucli "github.com/urfave/cli/v3"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/testwait"
)

// personKey is a new P-256 key as an app of a person makes it, and its form in the log.
func personKey(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := p2p.KeyV2(k)
	if err != nil {
		t.Fatal(err)
	}
	return k, id
}

func newPeer(t *testing.T) peer.ID {
	t.Helper()
	k, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// The founding of a first key that never came into force belongs to that key: a second try with
// it goes on from there, and no other way to begin the network makes it an owner unseen.
func TestAFoundingBelongsToItsFirstKey(t *testing.T) {
	t.Parallel()
	s := p2p.Settings{Dir: t.TempDir(), Networks: []p2p.Network{{ID: "home", Authority: p2p.Authority{Member: true}}}}
	s.SetDefaults()
	n := s.Networks[0]
	made, err := initCA(s, n, "", "")
	if err != nil {
		t.Fatal(err)
	}
	admit := func(id peer.ID, action, name string) {
		t.Helper()
		if _, err := made.Log.Add(made.Key, p2p.Entry{Action: action, Peer: id.String(), Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	stays, leaves, comes := newPeer(t), newPeer(t), newPeer(t)
	admit(stays, p2p.ActAdmit, "stays")
	admit(leaves, p2p.ActAdmit, "leaves")
	_, first := personKey(t)
	_, other := personKey(t)
	founding := func() *p2p.LogV2 {
		t.Helper()
		f, err := p2p.LoadLogV2(s.GenesisPath(n), n.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	if err := foundNetwork(s, n, made.Key, made.Log, first); err != nil {
		t.Fatal(err)
	}
	was := founding()
	if g, ok := was.Snapshot().Credential(first); !ok || g.Person != foundingPerson {
		t.Fatalf("the first key is no credential of the owner: %+v", g)
	}
	if n := len(slices.Collect(func(yield func(string) bool) {
		for k := range was.Snapshot().Credentials() {
			if !yield(k) {
				return
			}
		}
	})); n != 2 {
		t.Fatalf("%d keys of the owner, want the node's and the person's", n)
	}

	// Each other way to begin: `p2p ca init` and CreateNetwork bring no key, a first key brings
	// another one, and a start with authority.member set by hand reads the founding.
	for name, key := range map[string][]byte{"no key": nil, "another key": other} {
		if err := foundNetwork(s, n, made.Key, made.Log, key); !errors.Is(err, errOtherFirstKey) {
			t.Errorf("%s: %v, want %v", name, err, errOtherFirstKey)
		}
	}
	if _, _, err := p2p.LoadKey(s.KeyPath(n), false); err != nil {
		t.Fatal(err)
	}
	s.Mode, s.Listen = p2p.ModeServer, []string{"/ip4/127.0.0.1/tcp/0"}
	nd, err := p2p.New(s, n)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nd.Close() }()
	if m, err := authorityMember(s, n, nd, nil); !errors.Is(err, errOtherFirstKey) {
		if m != nil {
			m.close()
		}
		t.Errorf("a start by hand: %v, want %v", err, errOtherFirstKey)
	}
	if founding().Head() != was.Head() {
		t.Error("a refused start changed the founding")
	}

	// The second try with the same key: the devices are as they are now, and it is the same log.
	admit(leaves, p2p.ActRevoke, "")
	admit(comes, p2p.ActAdmit, "comes")
	admit(stays, p2p.ActAdmit, "renamed")
	if err := foundNetwork(s, n, made.Key, made.Log, first); err != nil {
		t.Fatal(err)
	}
	now := founding()
	if h, ok := now.HeadAt(was.Len()); !ok || h != was.Head() || now.Len() == was.Len() {
		t.Error("the second try is not the first one with entries added")
	}
	for id, want := range map[peer.ID]bool{stays: true, leaves: false, comes: true} {
		if live, _ := now.Snapshot().Admits(id); live != want {
			t.Errorf("device %s: admitted %v, want %v", id, live, want)
		}
	}
	if err := foundNetwork(s, n, made.Key, made.Log, first); err != nil || founding().Head() != now.Head() {
		t.Errorf("a third try with nothing new added entries: %v", err)
	}

	// Once sign-in was on with it, the founding is the network's.
	if err := markBegan(s, n, beganOn); err != nil {
		t.Fatal(err)
	}
	if err := foundNetwork(s, n, made.Key, made.Log, nil); err != nil {
		t.Errorf("after sign-in was on: %v", err)
	}
}

// firstKeyRun is a gateway without sign-in that made network home, which takes invites, as the setup
// does; do gets its first keys. It answers how to run the gateway again on the same files.
type firstKeyRun struct {
	*testing.T
	dir, saved string
}

func newFirstKeyRun(t *testing.T) firstKeyRun {
	t.Helper()
	p2pEnv(t)
	dir := t.TempDir()
	r := firstKeyRun{T: t, dir: dir, saved: filepath.Join(dir, "settings.yaml")}
	t.Setenv(EnvPrefix+"SETTINGS_FILE", r.saved)
	writeConfig(t, filepath.Join(dir, "ahto.yaml"), fmt.Sprintf(`p2p:
  dir: %s
  listen: [/ip4/127.0.0.1/tcp/0]
  nat: {port_map: false, autonat: false, hole_punching: false}
`, filepath.Join(dir, "p2p")))
	return r
}

func (r firstKeyRun) run(do func(ctx context.Context, who *signIn, net *p2p.Server, f *firstKeys, call func(method, path string) int)) {
	r.Helper()
	r.gateway(func(ctx context.Context, who *signIn, net *p2p.Server, _ *protocol.Gateway, call func(method, path string) int) {
		do(ctx, who, net, newFirstKeys(ctx, who), call)
	})
}

func (r firstKeyRun) gateway(do func(ctx context.Context, who *signIn, net *p2p.Server, g *protocol.Gateway, call func(method, path string) int)) {
	r.Helper()
	inGateway(r.T, filepath.Join(r.dir, "ahto.yaml"), filepath.Join(r.dir, "lake"), func(ctx context.Context, who *signIn, net *p2p.Server, g *protocol.Gateway, call func(method, path string) int) error {
		if nodeOf(net, "home") == nil {
			if _, err := net.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "home", TakesInvites: true, Listen: []string{"/ip4/127.0.0.1/tcp/0"}}); err != nil {
				return err
			}
		}
		do(ctx, who, net, g, call)
		return nil
	})
}

// member reports that the saved settings turn sign-in on.
func (r firstKeyRun) member() bool {
	b, _ := os.ReadFile(r.saved)
	return strings.Contains(string(b), "member: true")
}

// node is the node key's signature of k, as `ahto identity first-key --finish` makes it.
func (r firstKeyRun) node(k identity.FirstKey) []byte {
	r.Helper()
	nk, _, err := p2p.LoadEd25519(filepath.Join(r.dir, "p2p", "home.key"), false)
	if err != nil {
		r.Fatal(err)
	}
	return k.SignNode(nk)
}

// signFirst is the app's part: the text of st for key, signed by it.
func signFirst(t *testing.T, st firstKeyState, k *ecdsa.PrivateKey, id []byte) (identity.FirstKey, []byte) {
	t.Helper()
	text := identity.FirstKey{Network: st.Network, Peer: st.Peer, Fingerprint: st.Fingerprint, Nonce: st.Nonce, Key: id}
	h := sha256.Sum256(text.Text())
	x, y, err := ecdsa.Sign(rand.Reader, k, h[:])
	if err != nil {
		t.Fatal(err)
	}
	return text, append(x.FillBytes(make([]byte, 32)), y.FillBytes(make([]byte, 32))...)
}

func markOf(t *testing.T, s p2p.Settings, n p2p.Network) string {
	t.Helper()
	mark, err := began(s, n)
	if err != nil {
		t.Fatal(err)
	}
	return mark
}

// An authority folder that cannot be read is no network without sign-in: nobody goes on as if it never ran.
func TestSignInWasOnNeedsToRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	s := p2p.Settings{Enabled: true, Dir: t.TempDir(), Networks: []p2p.Network{{ID: "home"}}}
	n := s.Networks[0]
	if was, err := signInWasOn(s, n); was || err != nil {
		t.Fatalf("no folder: %v, %v", was, err)
	}
	dir := s.AuthorityDir(n)
	if err := os.MkdirAll(filepath.Join(dir, "raft"), 0o700); err != nil {
		t.Fatal(err)
	}
	if was, err := signInWasOn(s, n); !was || err != nil {
		t.Fatalf("its group's files are there: %v, %v", was, err)
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // a folder
	if _, err := signInWasOn(s, n); err == nil {
		t.Error("signInWasOn answers for a folder it cannot read")
	}
	if err := freshFounding(s, n); err == nil {
		t.Error("freshFounding goes on")
	}
	if _, err := settleFirstKeys(t.Context(), Settings{P2P: s}); err == nil {
		t.Error("settleFirstKeys goes on")
	}
	n.Authority.Member = true
	if _, err := notWithSignIn(nil, s, n, ""); err == nil {
		t.Error("a revoke by the command goes on")
	}
}

// The first key of a person turns sign-in on while the gateway runs, and it stays on after a restart.
func TestFirstKeyTurnsSignInOn(t *testing.T) {
	r := newFirstKeyRun(t)
	k, id := personKey(t)
	r.run(func(ctx context.Context, who *signIn, net *p2p.Server, f *firstKeys, call func(method, path string) int) {
		refused := func(what, reason string, nonce, key, sig, nodeSig []byte) {
			t.Helper()
			if _, err := f.start(ctx, nonce, key, sig, nodeSig); p2p.ReasonOf(err) != reason {
				t.Errorf("%s: %v, want the reason %s", what, err, reason)
			}
		}
		begin := func() firstKeyState {
			t.Helper()
			st, err := f.begin("")
			if err != nil || st.State != "none" || len(st.Nonce) != 32 {
				t.Fatalf("begin: %+v, %v", st, err)
			}
			return st
		}
		if _, err := f.begin("work"); p2p.ReasonOf(err) != ReasonNoFirstKeyNetwork {
			t.Errorf("a network that is not here: %v", err)
		}
		refused("no nonce was given", ReasonFirstKeyNonce, nil, id, nil, nil)
		// Each value of the text, one at a time, and each signature in the other's place.
		for name, change := range map[string]func(*firstKeyState){
			"network":     func(s *firstKeyState) { s.Network = "work" },
			"peer":        func(s *firstKeyState) { s.Peer = newPeer(t).String() },
			"fingerprint": func(s *firstKeyState) { s.Fingerprint = "sha256:other" },
			"nonce":       func(s *firstKeyState) { s.Nonce = bytes.Repeat([]byte{7}, 32) },
		} {
			st := begin()
			other := st
			change(&other)
			text, sig := signFirst(t, other, k, id)
			refused("another "+name, ReasonFirstKeySignature, st.Nonce, id, sig, r.node(text))
			refused("the nonce again after another "+name, ReasonFirstKeyNonce, st.Nonce, id, sig, r.node(text))
		}
		st := begin()
		_, sig := signFirst(t, st, k, id)
		refused("no signature of the node", ReasonFirstKeySignature, st.Nonce, id, sig, nil)
		st = begin()
		text, _ := signFirst(t, st, k, id)
		refused("the node's signature alone", ReasonFirstKeySignature, st.Nonce, id, r.node(text), r.node(text))
		st = begin()
		text, sig = signFirst(t, st, k, id)
		begin()
		refused("a nonce with one after it", ReasonFirstKeyNonce, st.Nonce, id, sig, r.node(text))
		st = begin()
		text, sig = signFirst(t, st, k, id)
		f.now = func() time.Time { return time.Now().Add(firstKeyLife) }
		refused("a nonce after five minutes", ReasonFirstKeyNonce, st.Nonce, id, sig, r.node(text))
		f.now = time.Now
		if _, err := os.Stat(filepath.Join(r.dir, "p2p", "home.authority")); !errors.Is(err, os.ErrNotExist) || who.on() || r.member() {
			t.Fatalf("a refused try wrote something: %v", err)
		}

		// A device that came by the network and is not in the file yet is carried over.
		comes := newPeer(t)
		ca, _, err := p2p.LoadKey(filepath.Join(r.dir, "p2p", "home.ca.key"), false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := nodeOf(net, "home").Log().Add(ca, p2p.Entry{Action: p2p.ActAdmit, Peer: comes.String(), Name: "comes"}); err != nil {
			t.Fatal(err)
		}
		before := nodeOf(net, "home")
		st = begin()
		text, sig = signFirst(t, st, k, id)
		done, err := f.start(ctx, st.Nonce, id, sig, r.node(text))
		if err != nil || done.State != "on" || len(done.Keys) != 1 || !bytes.Equal(done.Keys[0], id) {
			t.Fatalf("start: %+v, %v", done, err)
		}
		if nodeOf(net, "home") != before {
			t.Error("the node was restarted")
		}
		if code := call("GET", "/v1/source/repositories"); code != http.StatusUnauthorized {
			t.Errorf("a call without a session: %d", code)
		}
		if live, _ := who.snapshot().Admits(comes); !live {
			t.Error("the device that came meanwhile is not in the identity log")
		}
		if st, err := f.begin(""); err != nil || st.State != "on" || st.Nonce != nil || len(st.Keys) != 1 {
			t.Errorf("begin with sign-in on: %+v, %v", st, err)
		}
		if !r.member() {
			t.Error("the setting is not saved")
		}
		// A removal that waited for the lock is told where to go: the identity log admits the device.
		if _, err := p2pOps(ctx, who).Revoke(ctx, "home", comes); p2p.ReasonOf(err) != p2p.ReasonIdentityMember {
			t.Errorf("a removal in the member log alone: %v", err)
		}
	})
	r.run(func(_ context.Context, who *signIn, _ *p2p.Server, _ *firstKeys, _ func(method, path string) int) {
		testwait.Eventually(t, "after a restart the key is not the owner's", func() bool {
			g, ok := who.snapshot().Credential(id)
			return who.on() && ok && g.Person == foundingPerson
		})
	})
}

// A start that fails leaves the gateway without sign-in, the setting unsaved, and the key's founding
// for the next try with the same key.
func TestFirstKeyStartFails(t *testing.T) {
	r := newFirstKeyRun(t)
	k, id := personKey(t)
	k2, id2 := personKey(t)
	r.run(func(ctx context.Context, who *signIn, net *p2p.Server, f *firstKeys, call func(method, path string) int) {
		inv, err := net.CreateInvite(ctx, &p2pv1.CreateInviteRequest{Network: "home", Bootstrap: []string{"/ip4/127.0.0.1/tcp/4001/p2p/" + newPeer(t).String()}})
		if err != nil {
			t.Fatal(err)
		}
		try := func(ctx context.Context, k *ecdsa.PrivateKey, id []byte) error {
			t.Helper()
			st, err := f.begin("home")
			if err != nil {
				t.Fatal(err)
			}
			text, sig := signFirst(t, st, k, id)
			_, err = f.start(ctx, st.Nonce, id, sig, r.node(text))
			return err
		}
		off := func(what string) {
			t.Helper()
			mark, _ := os.ReadFile(filepath.Join(r.dir, "p2p", "home.authority", "began"))
			if who.on() || r.member() || string(mark) != beganPending+"\n" || call("GET", "/v1/source/repositories") != http.StatusOK {
				t.Errorf("%s: sign-in on %v, saved %v, mark %q", what, who.on(), r.member(), mark)
			}
			if st, err := f.begin("home"); err != nil || st.State != "waiting" || len(st.Keys) != 1 || !bytes.Equal(st.Keys[0], id) {
				t.Errorf("%s: begin says %+v, %v", what, st, err)
			}
		}
		short, cancel := context.WithTimeout(ctx, time.Millisecond)
		err = try(short, k, id)
		cancel()
		if p2p.ReasonOf(err) != ReasonFirstKeyStartFailed {
			t.Errorf("a service that is not ready in time: %v", err)
		}
		off("not ready")
		if err := try(ctx, k2, id2); p2p.ReasonOf(err) != ReasonOtherFirstKey {
			t.Errorf("another key: %v", err)
		}
		off("another key")
		enter := who.enter
		who.enter = func(*member) error { return errors.New("no switch") }
		if err := try(ctx, k, id); p2p.ReasonOf(err) != ReasonFirstKeyStartFailed {
			t.Errorf("a switch that fails: %v", err)
		}
		off("no switch")
		// The settings cannot be written in between, so the setting stays.
		var kept []byte
		who.enter = func(*member) error {
			var err error
			if kept, err = os.ReadFile(r.saved); err != nil {
				return err
			}
			return errors.Join(errors.New("no switch"), os.WriteFile(r.saved, append(bytes.Clone(kept), "p2p: [\n"...), 0o600))
		}
		if err := try(ctx, k, id); p2p.ReasonOf(err) != ReasonFirstKeySavedNotOn || who.on() || !r.member() {
			t.Errorf("a setting that stays: %v, saved %v", err, r.member())
		}
		// The next try fails too, with the setting on from the one before: it is off after it.
		writeConfig(t, r.saved, string(kept))
		who.enter = func(*member) error { return errors.New("no switch") }
		if err := try(ctx, k, id); p2p.ReasonOf(err) != ReasonFirstKeyStartFailed {
			t.Errorf("a second failure: %v", err)
		}
		off("a second failure")
		// Also one that fails before it comes to the setting.
		writeConfig(t, r.saved, string(kept))
		short, cancel = context.WithTimeout(ctx, time.Millisecond)
		err = try(short, k, id)
		cancel()
		if p2p.ReasonOf(err) != ReasonFirstKeyStartFailed {
			t.Errorf("not ready after a setting that stayed: %v", err)
		}
		off("not ready after a setting that stayed")
		who.enter = enter
		if err := try(ctx, k, id); err != nil || !who.on() || !r.member() {
			t.Errorf("the next try with the same key: %v", err)
		}
		// An invite from before still lets a device in.
		given, err := openInviteInfo(inv.GetInvite(), inv.GetFingerprint(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		invited := newPeer(t)
		if _, err := net.AdmitMember(ctx, &p2pv1.AdmitMemberRequest{Network: "home", PeerId: invited.String(), Name: "invited", InviteId: given.ID, Roles: []string{"member"}}); err != nil || !nodeOf(net, "home").Allowed(invited) {
			t.Errorf("an invite from before the first key: %v, allowed %v", err, nodeOf(net, "home").Allowed(invited))
		}
	})
}

// A first key cut after each write: what the next start of the gateway makes of it.
func TestFirstKeyCut(t *testing.T) {
	r := newFirstKeyRun(t)
	k, id := personKey(t)
	var s p2p.Settings
	var n p2p.Network
	r.run(func(ctx context.Context, _ *signIn, _ *p2p.Server, f *firstKeys, _ func(method, path string) int) {
		st, err := f.begin("")
		if err != nil {
			t.Fatal(err)
		}
		text, sig := signFirst(t, st, k, id)
		short, cancel := context.WithTimeout(ctx, time.Millisecond)
		defer cancel()
		if _, err := f.start(short, st.Nonce, id, sig, r.node(text)); p2p.ReasonOf(err) != ReasonFirstKeyStartFailed {
			t.Fatal(err)
		}
		if s, n, _, err = f.network(""); err != nil {
			t.Fatal(err)
		}
	})
	// Cut between the mark and the setting: sign-in never began, so the mark goes and the founding
	// is still no other key's.
	if err := markBegan(s, n, beganStarting); err != nil {
		t.Fatal(err)
	}
	r.run(func(_ context.Context, who *signIn, _ *p2p.Server, f *firstKeys, call func(method, path string) int) {
		if st, err := f.begin(""); err != nil || st.State != "waiting" || who.on() || markOf(t, s, n) != beganPending || call("GET", "/v1/source/repositories") != http.StatusOK {
			t.Errorf("cut before the setting: %+v, %v, mark %q", st, err, markOf(t, s, n))
		}
	})
	// Cut after the setting: the next start takes it out, and the same key begins again. Cut after the mark
	// that sign-in is on: it goes on, with the person's key.
	b, err := os.ReadFile(r.saved)
	if err != nil {
		t.Fatal(err)
	}
	was := string(b)
	i := strings.Index(was, "id: home\n")
	if i < 0 {
		t.Fatalf("the saved file has no network home:\n%s", was)
	}
	col := i - strings.LastIndex(was[:i], "\n") - 1
	set := was[:i] + "authority: {member: true}\n" + strings.Repeat(" ", col) + was[i:]
	writeConfig(t, r.saved, set)
	if err := markBegan(s, n, beganStarting); err != nil {
		t.Fatal(err)
	}
	r.run(func(_ context.Context, who *signIn, _ *p2p.Server, f *firstKeys, call func(method, path string) int) {
		if st, err := f.begin(""); err != nil || st.State != "waiting" || who.on() || r.member() || markOf(t, s, n) != beganPending || call("GET", "/v1/source/repositories") != http.StatusOK {
			t.Errorf("cut after the setting: %+v, %v, saved %v, mark %q", st, err, r.member(), markOf(t, s, n))
		}
	})
	writeConfig(t, r.saved, set)
	if err := markBegan(s, n, beganOn); err != nil {
		t.Fatal(err)
	}
	r.run(func(_ context.Context, who *signIn, _ *p2p.Server, _ *firstKeys, _ func(method, path string) int) {
		testwait.Eventually(t, "cut before the switch: the key is not the owner's", func() bool {
			g, ok := who.snapshot().Credential(id)
			return who.on() && ok && g.Person == foundingPerson && markOf(t, s, n) == beganOn
		})
	})
	// The write token can turn the setting off again. The mark stays, so the founding is not discarded.
	writeConfig(t, r.saved, was)
	r.run(func(_ context.Context, _ *signIn, _ *p2p.Server, f *firstKeys, _ func(method, path string) int) {
		if st, err := f.begin(""); p2p.ReasonOf(err) != ReasonSignInOn || st.Nonce != nil {
			t.Errorf("a first key after sign-in was on: %+v, %v", st, err)
		}
		// Also when the mark is older than the version that writes it.
		if err := os.Remove(signInBegan(s, n)); err != nil {
			t.Fatal(err)
		}
		if _, err := f.begin(""); p2p.ReasonOf(err) != ReasonSignInOn {
			t.Errorf("the same without the mark: %v", err)
		}
	})
}

func (r firstKeyRun) discards(st firstKeyState) []byte {
	r.Helper()
	nk, _, err := p2p.LoadEd25519(filepath.Join(r.dir, "p2p", "home.key"), false)
	if err != nil {
		r.Fatal(err)
	}
	return identity.FirstKeyDiscard{Network: st.Network, Peer: st.Peer, Founding: st.Founding, Nonce: st.Nonce}.SignNode(nk)
}

// A start whose key is gone is set aside, and another key begins.
func TestFirstKeyDiscard(t *testing.T) {
	r := newFirstKeyRun(t)
	k, id := personKey(t)
	k2, id2 := personKey(t)
	r.run(func(ctx context.Context, who *signIn, _ *p2p.Server, f *firstKeys, _ func(method, path string) int) {
		try := func(ctx context.Context, k *ecdsa.PrivateKey, id []byte) error {
			t.Helper()
			st, err := f.begin("")
			if err != nil {
				t.Fatal(err)
			}
			text, sig := signFirst(t, st, k, id)
			_, err = f.start(ctx, st.Nonce, id, sig, r.node(text))
			return err
		}
		st, _ := f.begin("")
		if _, err := f.discard(st.Nonce, r.discards(st)); p2p.ReasonOf(err) != ReasonFirstKeySignature {
			t.Errorf("nothing to discard: %v", err)
		}
		short, cancel := context.WithTimeout(ctx, time.Millisecond)
		defer cancel()
		if err := try(short, k, id); err == nil {
			t.Fatal("the short start came up")
		}
		st, _ = f.begin("")
		if _, err := f.discard(st.Nonce, r.node(identity.FirstKey{Network: st.Network, Peer: st.Peer, Fingerprint: st.Fingerprint, Nonce: st.Nonce, Key: id})); p2p.ReasonOf(err) != ReasonFirstKeySignature {
			t.Errorf("the signature of a first key in its place: %v", err)
		}
		st, _ = f.begin("")
		aside, err := f.discard(st.Nonce, r.discards(st))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(aside, "genesis")); err != nil {
			t.Errorf("the founding is not kept: %v", err)
		}
		if st, err := f.begin(""); err != nil || st.State != "none" || len(st.Keys) != 0 {
			t.Errorf("after the discard: %+v, %v", st, err)
		}
		if err := try(ctx, k2, id2); err != nil || !who.on() {
			t.Fatalf("another key after the discard: %v", err)
		}
		if _, ok := who.snapshot().Credential(id); ok {
			t.Error("the discarded key is the owner's")
		}
	})
}

// `ahto identity first-key` against the running gateway, and who else may not call it.
func TestIdentityFirstKey(t *testing.T) {
	r := newFirstKeyRun(t)
	k, id := personKey(t)
	r.gateway(func(ctx context.Context, who *signIn, _ *p2p.Server, g *protocol.Gateway, call func(method, path string) int) {
		h := g.Router()
		srv := httptest.NewUnstartedServer(h)
		srv.Config.Protocols = new(http.Protocols)
		srv.Config.Protocols.SetHTTP1(true)
		srv.Config.Protocols.SetUnencryptedHTTP2(true)
		srv.Start()
		defer srv.Close()
		run := func(in string, args ...string) (map[string]string, error) {
			var out bytes.Buffer
			root := &ucli.Command{Name: "ahto", Reader: strings.NewReader(in), Writer: &out, ErrWriter: &bytes.Buffer{}, Commands: []*ucli.Command{IdentityCommand()}}
			err := root.Run(ctx, append([]string{"ahto", "identity", "first-key", "--listen", strings.TrimPrefix(srv.URL, "http://")}, args...))
			vals := map[string]string{}
			for line := range strings.SplitSeq(out.String(), "\n") {
				if k, v, ok := strings.Cut(line, ": "); ok {
					vals[k] = v
				}
			}
			return vals, err
		}
		begin := func() (map[string]string, firstKeyState) {
			t.Helper()
			v, err := run("", "--begin")
			if err != nil {
				t.Fatal(err)
			}
			nonce, _ := hex.DecodeString(v["nonce"])
			return v, firstKeyState{Network: v["network"], Peer: v["peer"], Fingerprint: v["fingerprint"], Nonce: nonce}
		}
		lines := func(st firstKeyState, sig []byte, code string) string {
			return fmt.Sprintf("key: %x\nsignature: %x\nnonce: %x\ncode: %s\n", id, sig, st.Nonce, code)
		}
		v, st := begin()
		if v["state"] != "none" || len(st.Nonce) != 32 || v["keys"] != "" {
			t.Errorf("--begin: %v", v)
		}
		_, sig := signFirst(t, st, k, id)
		code := identity.AddKeyCode(st.Nonce, id)
		if _, err := run(lines(st, sig, "00000-00000"), "--finish", "--from", "-"); err == nil || !strings.Contains(err.Error(), "code does not match") || strings.Contains(err.Error(), code) {
			t.Errorf("a wrong code: %v", err)
		}
		// What the app signs for add-key and for a sign-in is no first key.
		possession := sha256.Sum256(append([]byte("ahto-poc"), append(bytes.Clone(st.Nonce), id...)...))
		x, y, err := ecdsa.Sign(rand.Reader, k, possession[:])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := run(lines(st, append(x.FillBytes(make([]byte, 32)), y.FillBytes(make([]byte, 32))...), code), "--finish", "--from", "-"); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
			t.Errorf("the signature of another step: %v", err)
		}
		if _, err := run("", "--discard"); err == nil || !strings.Contains(err.Error(), "no start waits") {
			t.Errorf("--discard with nothing there: %v", err)
		}

		// Not without the write token, from a page, or from another machine, whatever they bring.
		cfg, _ := config.FromContext[Settings](ctx)
		token, _ := resolveWriteToken(cfg, false)
		if token == "" {
			t.Fatal("no write token")
		}
		for name, change := range map[string]func(*http.Request){
			"no write token":  func(q *http.Request) { q.Header.Del("Ahto-Write") },
			"a page":          func(q *http.Request) { q.Header.Set("Origin", "http://127.0.0.1:8080") },
			"another machine": func(q *http.Request) { q.RemoteAddr = "192.0.2.7:50000" },
			"a proxy":         func(q *http.Request) { q.Header.Set("X-Forwarded-For", "192.0.2.7") },
		} {
			for _, path := range []string{"begin", "finish", "discard"} {
				q := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:8080/v1/p2p/first-key:"+path, strings.NewReader("{}"))
				q.RemoteAddr = "127.0.0.1:50000"
				q.Header.Set("Content-Type", "application/json")
				q.Header.Set("Ahto-Write", token)
				change(q)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, q)
				if rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
					t.Errorf("%s: %s answered %d %s", name, path, rec.Code, rec.Body)
				}
			}
		}

		_, st = begin()
		_, sig = signFirst(t, st, k, id)
		v, err = run(lines(st, sig, identity.AddKeyCode(st.Nonce, id)), "--finish", "--from", "-")
		if err != nil || v["state"] != "on" || v["keys"] != identity.KeyFingerprint(id) || !strings.HasPrefix(v["sign_in_fingerprint"], who.member().log.Fingerprint()) || !who.on() {
			t.Fatalf("--finish: %v, %v", v, err)
		}
		if code := call("GET", "/v1/source/repositories"); code != http.StatusUnauthorized {
			t.Errorf("a call without a session: %d", code)
		}
		if v, err := run("", "--begin"); err != nil || v["state"] != "on" || v["nonce"] != "" || v["keys"] != identity.KeyFingerprint(id) {
			t.Errorf("--begin with sign-in on: %v, %v", v, err)
		}
	})
}

// A second try brings a device removed since the first one up to date, or it does not turn sign-in on:
// a group that wrote an entry of its own after the first try takes no more of the founding.
func TestFirstKeySecondTryCarriesARemoval(t *testing.T) {
	for _, own := range []bool{false, true} {
		t.Run(fmt.Sprintf("group_wrote=%v", own), func(t *testing.T) {
			r := newFirstKeyRun(t)
			k, id := personKey(t)
			r.run(func(ctx context.Context, who *signIn, net *p2p.Server, f *firstKeys, _ func(method, path string) int) {
				try := func() error {
					st, err := f.begin("")
					if err != nil {
						t.Fatal(err)
					}
					text, sig := signFirst(t, st, k, id)
					_, err = f.start(ctx, st.Nonce, id, sig, r.node(text))
					return err
				}
				ca, _, err := p2p.LoadKey(filepath.Join(r.dir, "p2p", "home.ca.key"), false)
				if err != nil {
					t.Fatal(err)
				}
				caKey, err := p2p.Ed25519(ca)
				if err != nil {
					t.Fatal(err)
				}
				leaves := newPeer(t)
				add := func(e p2p.Entry) {
					t.Helper()
					e.Peer = leaves.String()
					if _, err := nodeOf(net, "home").Log().Add(ca, e); err != nil {
						t.Fatal(err)
					}
				}
				add(p2p.Entry{Action: p2p.ActAdmit, Name: "leaves"})
				enter := who.enter
				who.enter = func(m *member) error {
					if own {
						if err := m.group.Checkpoint(caKey, authorityWait); err != nil {
							t.Error(err)
						}
					}
					return errors.New("no switch")
				}
				if err := try(); p2p.ReasonOf(err) != ReasonFirstKeyStartFailed {
					t.Fatalf("first try: %v", err)
				}
				who.enter = enter
				add(p2p.Entry{Action: p2p.ActRevoke})
				err = try()
				if own {
					if p2p.ReasonOf(err) != ReasonFirstKeyStartFailed || !strings.Contains(err.Error(), "--discard") || who.on() {
						t.Fatalf("second try: %v, sign-in on %v; want a refusal that names --discard", err, who.on())
					}
					st, err := f.begin("")
					if err != nil {
						t.Fatal(err)
					}
					if _, err := f.discard(st.Nonce, r.discards(st)); err != nil {
						t.Fatal(err)
					}
					if err := try(); err != nil {
						t.Fatalf("after the discard: %v", err)
					}
				} else if err != nil {
					t.Fatalf("second try: %v", err)
				}
				if live, _ := who.snapshot().Admits(leaves); live || !who.on() {
					t.Errorf("sign-in on %v, the removed device admitted %v", who.on(), live)
				}
			})
		})
	}
}

// A founding made before (`ahto p2p ca init`), a device removed and one admitted since: the first key turns
// sign-in on without a restart, so freshFounding never runs, and the identity log names the same devices.
func TestFirstKeyBringsAnOlderFoundingUpToDate(t *testing.T) {
	r := newFirstKeyRun(t)
	k, id := personKey(t)
	r.run(func(ctx context.Context, who *signIn, net *p2p.Server, f *firstKeys, _ func(method, path string) int) {
		s, n, ca, err := f.network("home")
		if err != nil {
			t.Fatal(err)
		}
		log, leaves, comes := nodeOf(net, "home").Log(), newPeer(t), newPeer(t)
		add := func(e p2p.Entry) {
			t.Helper()
			if _, err := log.Add(ca, e); err != nil {
				t.Fatal(err)
			}
		}
		add(p2p.Entry{Action: p2p.ActAdmit, Peer: leaves.String(), Name: "leaves"})
		if err := foundNetwork(s, n, ca, log, nil); err != nil {
			t.Fatal(err)
		}
		f2, err := p2p.LoadLogV2(s.GenesisPath(n), n.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		if live, _ := f2.Snapshot().Admits(leaves); !live {
			t.Fatal("the founding does not name the device: this proves nothing")
		}
		add(p2p.Entry{Action: p2p.ActRevoke, Peer: leaves.String()})
		add(p2p.Entry{Action: p2p.ActAdmit, Peer: comes.String(), Name: "comes"})
		st, err := f.begin("")
		if err != nil {
			t.Fatal(err)
		}
		text, sig := signFirst(t, st, k, id)
		if _, err := f.start(ctx, st.Nonce, id, sig, r.node(text)); err != nil || !who.on() {
			t.Fatalf("start: %v, sign-in on %v", err, who.on())
		}
		if live, _ := who.snapshot().Admits(leaves); live {
			t.Error("the removed device is admitted")
		}
		if live, _ := who.snapshot().Admits(comes); !live {
			t.Error("the device that came since is not admitted")
		}
	})
}

// As in a container: allow_remote, no sign-in, so the main port leaves P2PService out and the command goes
// to the admin listener. That listener ends with the switch, and the command still gets its answer.
func TestIdentityFirstKeyByTheAdminListener(t *testing.T) {
	r := newFirstKeyRun(t)
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	b, err := os.ReadFile(filepath.Join(r.dir, "ahto.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	writeConfig(t, filepath.Join(r.dir, "ahto.yaml"), fmt.Sprintf("protocol: {allow_remote: true, admin_listen: %q}\n%s", addr, b))
	k, id := personKey(t)
	r.gateway(func(ctx context.Context, who *signIn, nodes *p2p.Server, _ *protocol.Gateway, _ func(method, path string) int) {
		ctx, cancel := context.WithCancel(ctx)
		wait := serveAdmin(ctx, &ucli.Command{}, who, nodes)
		defer func() { cancel(); wait() }()
		var out bytes.Buffer
		run := func(in string, args ...string) error {
			out.Reset()
			root := &ucli.Command{Name: "ahto", Reader: strings.NewReader(in), Writer: &out, ErrWriter: &bytes.Buffer{}, Commands: []*ucli.Command{IdentityCommand()}}
			return root.Run(ctx, append([]string{"ahto", "identity", "first-key"}, args...))
		}
		testwait.Eventually(t, "the admin listener does not answer", func() bool { return run("", "--begin") == nil })
		st := firstKeyState{}
		for line := range strings.SplitSeq(out.String(), "\n") {
			switch k, v, _ := strings.Cut(line, ": "); k {
			case "network":
				st.Network = v
			case "peer":
				st.Peer = v
			case "fingerprint":
				st.Fingerprint = v
			case "nonce":
				st.Nonce, _ = hex.DecodeString(v)
			}
		}
		_, sig := signFirst(t, st, k, id)
		in := fmt.Sprintf("key: %x\nsignature: %x\nnonce: %x\ncode: %s\n", id, sig, st.Nonce, identity.AddKeyCode(st.Nonce, id))
		if err := run(in, "--finish", "--from", "-"); err != nil || !strings.Contains(out.String(), "state: on\n") || !who.on() {
			t.Fatalf("--finish: %v\n%s", err, out.String())
		}
	})
}

// Two finishes at once: the second finds sign-in on and takes nothing back.
func TestFirstKeyTwice(t *testing.T) {
	r := newFirstKeyRun(t)
	k, id := personKey(t)
	r.run(func(ctx context.Context, who *signIn, _ *p2p.Server, f *firstKeys, _ func(method, path string) int) {
		begin := func() func() error {
			st, err := f.begin("home")
			if err != nil {
				t.Fatal(err)
			}
			text, sig := signFirst(t, st, k, id)
			return func() error { _, err := f.start(ctx, st.Nonce, id, sig, r.node(text)); return err }
		}
		// The second one begins while the first one starts.
		start, reached, second := who.start, make(chan struct{}), make(chan error, 1)
		who.start = func(ctx context.Context, s p2p.Settings, n p2p.Network, first *firstStart) error {
			reached <- struct{}{}
			<-reached
			return start(ctx, s, n, first)
		}
		first, done := begin(), make(chan error, 1)
		go func() { done <- first() }()
		<-reached
		finish := begin()
		go func() { second <- finish() }()
		reached <- struct{}{}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		mark, _ := os.ReadFile(filepath.Join(r.dir, "p2p", "home.authority", "began"))
		if err := <-second; p2p.ReasonOf(err) != ReasonSignInOn || !who.on() || !r.member() || string(mark) != beganOn+"\n" {
			t.Errorf("the second finish: %v, sign-in on %v, saved %v, mark %q", err, who.on(), r.member(), mark)
		}
	})
}

// A second try finds the member log lost and begun again: it names nobody, so nobody is taken out of the
// founding, and sign-in does not go on with devices nobody can check.
func TestFirstKeyMemberLogBegunAgain(t *testing.T) {
	r := newFirstKeyRun(t)
	k, id := personKey(t)
	try := func(ctx context.Context, f *firstKeys) error {
		t.Helper()
		st, err := f.begin("home")
		if err != nil {
			t.Fatal(err)
		}
		text, sig := signFirst(t, st, k, id)
		_, err = f.start(ctx, st.Nonce, id, sig, r.node(text))
		return err
	}
	refused := func(ctx context.Context, who *signIn, f *firstKeys, hint string) {
		t.Helper()
		if err := try(ctx, f); p2p.ReasonOf(err) != ReasonFirstKeyStartFailed || !strings.Contains(err.Error(), hint) || who.on() || r.member() {
			t.Errorf("with a member log begun again: %v, sign-in on %v, saved %v; want a refusal that says %q", err, who.on(), r.member(), hint)
		}
	}
	r.run(func(ctx context.Context, who *signIn, net *p2p.Server, f *firstKeys, _ func(method, path string) int) {
		enter := who.enter
		who.enter = func(*member) error { return errors.New("no switch") }
		s, n, ca, err := f.network("home")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := nodeOf(net, "home").Log().Add(ca, p2p.Entry{Action: p2p.ActAdmit, Peer: newPeer(t).String(), Name: "phone"}); err != nil {
			t.Fatal(err)
		}
		if err := try(ctx, f); p2p.ReasonOf(err) != ReasonFirstKeyStartFailed {
			t.Fatal(err)
		}
		who.enter = enter
		if err := os.Rename(s.LogPath(n), s.LogPath(n)+".away"); err != nil {
			t.Fatal(err)
		}
		if _, err := initCA(s, n, "", ""); err != nil {
			t.Fatal(err)
		}
		founding, err := os.ReadFile(s.GenesisPath(n))
		if err != nil {
			t.Fatal(err)
		}
		refused(ctx, who, f, "put it back")
		if now, err := os.ReadFile(s.GenesisPath(n)); err != nil || !bytes.Equal(now, founding) {
			t.Errorf("the founding changed: %v", err)
		}
	})
	// Started again the gateway runs with the new log, which names no phone.
	r.run(func(ctx context.Context, who *signIn, _ *p2p.Server, f *firstKeys, _ func(method, path string) int) {
		refused(ctx, who, f, "--discard")
	})
}
