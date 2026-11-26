package authority

import (
	"context"
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/0x19/ahto/src/p2p"
)

// The leader of a 5-voter group renews its certificate with the signatures of 3 of the 4
// guardians, one of them offline, over the co-sign protocol; a retry of the same renewal is
// signed again, a second body for the epoch is refused as a conflict, and a peer outside the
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
	other, err := old.Next(time.Hour) // a second body for epoch 2, ending an hour later
	if err != nil {
		t.Fatal(err)
	}
	var c []byte
	for range 2 { // the retry is the same body, and the guardians that locked it sign again
		if c, err = l.ly.Cosign(body, ids, 5*time.Second); err != nil {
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

	if _, err := l.ly.Cosign(other, ids, 5*time.Second); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second body for epoch 2: %v, want %v", err, ErrConflict)
	}

	// The same client code on a node outside the voter set: the guardian resets the stream.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out := &Layer{h: outsider.nd.Host(), network: net.ID}
	if sig, err := out.cosign(ctx, ids[0], body); err == nil || errors.Is(err, p2p.ErrCert) || errors.Is(err, ErrConflict) {
		t.Fatalf("a non-voter's request: signature %x, %v, want the stream reset", sig, err)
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
