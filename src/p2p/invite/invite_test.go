package invite

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"

	"github.com/inorbithr/ahto/src/p2p"
)

const bootAddr = "/ip4/203.0.113.7/tcp/4001/p2p/12D3KooWGoldenGoldenGoldenGoldenGoldenGoldenGoldenGold"

// goldenKey is the CA key of the golden invite: a fixed seed, so ed25519 signs the same bytes
// every time.
func goldenKey(t *testing.T) crypto.PrivKey {
	t.Helper()
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	k, err := crypto.UnmarshalEd25519PrivateKey(ed25519.NewKeyFromSeed(seed))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func readGolden(t *testing.T) (line, fingerprint string) {
	t.Helper()
	a, err := os.ReadFile("testdata/golden.invite")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("testdata/golden.fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	return string(a), string(b)
}

// newInvite makes a signed invite for a fresh network, the way `ahto p2p invite` does.
func newInvite(t *testing.T, key crypto.PrivKey, network string, expires time.Time) (Invite, *p2p.Log, string) {
	t.Helper()
	ca, err := p2p.PublicCA(key)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := p2p.ParseCA(ca)
	if err != nil {
		t.Fatal(err)
	}
	l := p2p.NewLog(network, pub)
	if _, err := l.Add(key, p2p.Entry{Action: p2p.ActGenesis, Key: ca}); err != nil {
		t.Fatal(err)
	}
	inv := Invite{V: Version, ID: "round-trip", Network: network, Genesis: l.Since(0)[0], Bootstrap: []string{bootAddr}, Expires: expires}
	msg, err := inv.Signed()
	if err != nil {
		t.Fatal(err)
	}
	if inv.Sig, err = key.Sign(msg); err != nil {
		t.Fatal(err)
	}
	text, err := inv.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return inv, l, text
}

// A line made by the code before the move (cli/p2p_invite.go at 6c19ee91, a fixed CA seed)
// opens here, and the line this package makes from it is the same bytes (ed25519 is
// deterministic), so an old node opens what a new one made and the other way round.
func TestGoldenInviteFromBeforeTheMove(t *testing.T) {
	line, fp := readGolden(t)
	inv, l, err := Open(line, fp, time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC))
	if err != nil || inv.Network != "golden" || inv.ID != "goldeninviteid" || l.Len() != 1 || len(inv.Bootstrap) != 1 || inv.Bootstrap[0] != bootAddr {
		t.Fatalf("open: %+v %v", inv, err)
	}
	if got, err := inv.Encode(); err != nil || got != line {
		t.Fatalf("re-encoded line differs from the golden one (err %v)", err)
	}
	msg, err := inv.Signed()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(msg), "ahto/p2p-invite/v1\n{") {
		t.Fatalf("signed text starts %q", msg[:30])
	}
	sig, err := goldenKey(t).Sign(msg)
	if err != nil || string(sig) != string(inv.Sig) {
		t.Fatalf("the golden key signs other bytes than the golden invite carries: %v", err)
	}
}

// Open takes only an invite the CA signed, before it expires, for the fingerprint given.
func TestOpen(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	inv, l, text := newInvite(t, goldenKey(t), "acme", now.Add(time.Hour))
	fp := l.Fingerprint()
	if got, _, err := Open(" "+text+"\n", strings.ToUpper(fp), now); err != nil || got.Network != "acme" {
		t.Fatalf("open: %+v %v", got, err)
	}
	// edit decodes the invite, changes it and encodes it again, keeping the signature.
	edit := func(change func(*Invite)) string {
		b, err := base64.RawURLEncoding.DecodeString(text)
		if err != nil {
			t.Fatal(err)
		}
		var v Invite
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		change(&v)
		out, err := v.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	old := edit(func(v *Invite) { v.LegacyPSK = json.RawMessage(`{"sealed":"AAAA"}`) })
	for name, c := range map[string]struct {
		text, fingerprint string
		at                time.Time
		want              string
	}{
		"wrong fingerprint": {text, "sha256:0000", now, "fingerprint"},
		"expired":           {text, fp, inv.Expires, "expired"},
		"other bootstrap": {edit(func(v *Invite) {
			v.Bootstrap = []string{"/ip4/203.0.113.9/tcp/4001/p2p/12D3KooWGoldenGoldenGoldenGoldenGoldenGoldenGoldenGold"}
		}), fp, now, "signature"},
		"later expiry":  {edit(func(v *Invite) { v.Expires = v.Expires.Add(time.Hour) }), fp, now, "signature"},
		"other network": {edit(func(v *Invite) { v.Network = "beta" }), fp, now, "signature"},
		"no signature":  {edit(func(v *Invite) { v.Sig = nil }), fp, now, "signature"},
		"version":       {edit(func(v *Invite) { v.V = 2 }), fp, now, "version"},
		"not base64":    {"%%%", fp, now, "does not read"},
		"not json":      {base64.RawURLEncoding.EncodeToString([]byte("x")), fp, now, "does not read"},
		"old psk":       {old, fp, now, "admit --grant"},
	} {
		if _, _, err := Open(c.text, c.fingerprint, c.at); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	if _, _, err := Open(old, fp, now); err == nil || !strings.Contains(err.Error(), "join --grant") {
		t.Errorf("an old psk invite: %v", err)
	}
}

// Create, open and join on a temp dir: the genesis is written once and kept, the node key
// is made once and its peer ID is stable.
func TestRoundTripCreateOpenJoin(t *testing.T) {
	dir := t.TempDir()
	_, l0, text := newInvite(t, goldenKey(t), "acme", time.Now().Add(time.Hour))
	inv, l, err := Open(text, l0.Fingerprint(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "net", "acme.log")
	if err := WriteGenesis(logPath, l); err != nil {
		t.Fatal(err)
	}
	held, err := p2p.ReadEntries(logPath)
	if err != nil || len(held) != 1 || held[0].Key != inv.Genesis.Key {
		t.Fatalf("log: %v %v", held, err)
	}
	// A second join keeps the file as it is.
	if err := WriteGenesis(logPath, p2p.NewLog("acme", mustCA(t, inv.Genesis.Key))); err != nil {
		t.Fatal(err)
	}
	if held, _ = p2p.ReadEntries(logPath); len(held) != 1 {
		t.Fatalf("a held log was overwritten: %v", held)
	}
	keyPath := filepath.Join(dir, "net", "acme.key")
	id1, err := NodeKey(keyPath)
	if err != nil || id1 == "" {
		t.Fatalf("key: %v", err)
	}
	if id2, err := NodeKey(keyPath); err != nil || id2 != id1 {
		t.Fatalf("a second load gave %v %v, want %v", id2, err, id1)
	}
}

func mustCA(t *testing.T, s string) ed25519.PublicKey {
	t.Helper()
	k, err := p2p.ParseCA(s)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// BenchmarkOpen is decode, signature check, genesis merge and fingerprint of one invite.
func BenchmarkOpen(b *testing.B) {
	line, fp := readGoldenB(b)
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := Open(line, fp, now); err != nil {
			b.Fatal(err)
		}
	}
}

func readGoldenB(b *testing.B) (string, string) {
	b.Helper()
	x, err := os.ReadFile("testdata/golden.invite")
	if err != nil {
		b.Fatal(err)
	}
	y, err := os.ReadFile("testdata/golden.fingerprint")
	if err != nil {
		b.Fatal(err)
	}
	return string(x), string(y)
}
