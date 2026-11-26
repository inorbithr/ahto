package authority

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/0x19/ahto/src/p2p"
)

// The leader of a 5-voter group renews its certificate with the signatures of 3 of the 4
// guardians, one of them offline, over the co-sign protocol; a retry of the same renewal is
// signed again, a body other than the renewal is refused and locks nothing, and a peer outside the
// voter set gets no answer at all.
func TestCosign(t *testing.T) {
	fr, _ := frames(t)
	net, ms := cluster(t, 6, 5)
	voters, outsider := ms[:5], ms[5]
	l := leader(t, voters...)
	apply(t, l, fr...)
	install(t, l, 1, time.Now().Add(time.Hour).Unix(), voters, voters...)
	ids := make([]peer.ID, len(guardians))
	for i, m := range others(l, voters) { // guardian i on another voter's node
		NewGuardian(openRoot(t, t.TempDir()), "acme", guardians[i]).Serve(m.ly)
		ids[i] = m.nd.ID()
	}
	others(l, voters)[3].kill()

	old := l.log.Snapshot().Cert()
	body, err := old.Next(0)
	if err != nil {
		t.Fatal(err)
	}
	// Not the renewal: one voter asks for epoch 2 naming a group of its own key alone, and
	// for the right group ending an hour later. Neither is signed, and neither locks epoch 2.
	takeover, err := p2p.NewCert("acme", 2, old.NotAfter+3600, old.Keys[:ed25519.PublicKeySize])
	if err != nil {
		t.Fatal(err)
	}
	later, err := old.Next(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range [][]byte{takeover, later} {
		if _, err := l.ly.Cosign(b, ids, nil, 5*time.Second); !errors.Is(err, ErrRenewal) {
			t.Fatalf("a body that is not the renewal: %v, want %v", err, ErrRenewal)
		}
	}
	var c []byte
	for range 2 { // the retry is the same body, and the guardians that locked it sign again
		if c, err = l.ly.Cosign(body, ids, nil, 5*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p2p.VerifyCert(c, "acme", guardianKeys, 3); err != nil {
		t.Fatal(err)
	}
	propose(t, l, nodeKey(t, l), c)
	if e := l.log.Snapshot().Cert().Epoch; e != 2 {
		t.Fatalf("epoch %d after the renewal, want 2", e)
	}

	// The same client code on a node outside the voter set: the guardian resets the stream.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out := &Layer{h: outsider.nd.Host(), network: net.ID}
	if sig, err := out.cosign(ctx, ids[0], body); err == nil || errors.Is(err, p2p.ErrCert) || errors.Is(err, ErrConflict) {
		t.Fatalf("a non-voter's request: signature %x, %v, want the stream reset", sig, err)
	}
}

// The leader of a 3-voter group renews its certificate on its own once half its lifetime is
// left, with no call from the test. The guardians are two voters' node keys and a node
// outside the group, 2 of them to sign; each voter's guardian signs only in its own process,
// and the third voter never stands for election, so the leader is always a guardian. While
// the outside guardian serves no one, only the leader's guardian signs, nothing commits and
// the leader keeps trying; once it serves, its signature and the leader's renew the
// certificate, and the leader stops.
func TestLeaderRenews(t *testing.T) {
	net, ms := cluster(t, 4, 3)
	voters, out := ms[:3], ms[3]
	l := leader(t, voters...)
	a, b := others(l, voters)[0], others(l, voters)[1]
	rc := b.g.ReloadableConfig()
	rc.HeartbeatTimeout, rc.ElectionTimeout = time.Hour, time.Hour
	if err := b.g.ReloadConfig(rc); err != nil {
		t.Fatal(err)
	}
	gs := []*member{l, a, out}
	var keys []byte
	roots := make([]*os.Root, len(gs))
	for i, m := range gs {
		keys = append(keys, nodeKey(t, m).Public().(ed25519.PublicKey)...)
		roots[i] = openRoot(t, t.TempDir())
	}
	locked := func(epoch int) bool { // whether a guardian signed epoch
		for _, r := range roots {
			if _, err := r.Stat(fmt.Sprintf("epoch-%d", epoch)); err == nil {
				return true
			}
		}
		return false
	}
	for i, m := range gs[:2] {
		if err := m.g.Renew(m.ly, NewGuardian(roots[i], "acme", nodeKey(t, m))); err != nil {
			t.Fatal(err)
		}
	}
	fr, _ := framesOf(t, keys, 2)
	apply(t, l, fr...)
	notAfter := time.Now().Add(time.Hour).Unix()
	signers := []ed25519.PrivateKey{nodeKey(t, l), nodeKey(t, a)}
	propose(t, l, nodeKey(t, l), certBy(t, signers, 1, notAfter, voters...))
	installed(t, 1, 5*time.Second, voters...)

	for end := time.Now().Add(5 * time.Second); !locked(2); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the leader did not try to renew")
		}
	}
	time.Sleep(time.Second)
	for _, m := range voters {
		if e := m.log.Snapshot().Cert().Epoch; e != 1 {
			t.Fatalf("epoch %d with one guardian of 2 reachable, want 1", e)
		}
	}

	// The outside guardian listens with a copy of the log, since no log reaches a non-voter.
	out.log = p2p.NewLogV2("acme", nil, methods)
	if err := out.log.Restore(a.log.Encode()); err != nil {
		t.Fatal(err)
	}
	ly, err := Listen(out.nd.Host(), net.ID, out.log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ly.Close() })
	defer NewGuardian(roots[2], "acme", nodeKey(t, out)).Serve(ly)()
	installed(t, 2, 10*time.Second, voters...)
	want := notAfter + int64(p2p.EpochLifetime/time.Second)
	for _, m := range voters {
		if c := m.log.Snapshot().Cert(); c.NotAfter != want {
			t.Fatalf("not_after %d after the renewal, want %d", c.NotAfter, want)
		}
	}
	if _, err := roots[2].Stat("epoch-2"); err != nil {
		t.Fatalf("the outside guardian did not sign: %v", err)
	}
	time.Sleep(time.Second)
	if locked(3) {
		t.Fatal("the leader renewed a certificate that was not due")
	}
}

// BenchmarkCosignParse reads a co-sign request and a guardian's answer in place.
func BenchmarkCosignParse(b *testing.B) {
	body := certBody(b, "acme", 2, time.Now().Unix(), guardians...)
	req := append([]byte{cosignVersion}, body...)
	ans := append([]byte{0}, ed25519.Sign(guardians[0], body)...)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := cosignBody(req); err != nil {
			b.Fatal(err)
		}
		if _, err := cosignAnswer(ans); err != nil {
			b.Fatal(err)
		}
	}
}
