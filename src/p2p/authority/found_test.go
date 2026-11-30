package authority

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/p2p"
)

// A network founded two days ago and down since: its first certificate lapsed a day ago.
// Its one guardian signs the renewal Cert.Renewal gives for now, the next whole lifetime
// still ahead, and no other body; the renewal commits, so the group renews with its own
// keys and no person sets anything up again.
func TestFoundLapsedRenews(t *testing.T) {
	_, ca, _ := ed25519.GenerateKey(rand.Reader)
	_, admin, _ := ed25519.GenerateKey(rand.Reader)
	g := NewGuardian(openRoot(t, t.TempDir()), "acme", guardians[0])
	voters := admin.Public().(ed25519.PublicKey)
	l := p2p.NewLogV2("acme", nil, methods)
	err := Found(l, Founding{
		CA: ca, Guardians: guardianKeys[:ed25519.PublicKeySize], K: 1, Admin: admin,
		Guardian: g, Voters: voters, Time: time.Now().Add(-2 * p2p.EpochLifetime),
	})
	if err != nil {
		t.Fatal(err)
	}
	old := l.Snapshot().Cert()
	now := time.Now()
	if old.Epoch != 1 || old.Fresh(now.Unix()) {
		t.Fatalf("the founding certificate: epoch %d, fresh at now", old.Epoch)
	}

	ly := &Layer{log: l}
	stale, _ := old.Next(0)
	if _, err := g.renew(ly, stale); !errors.Is(err, ErrRenewal) {
		t.Fatalf("a renewal that lapsed already: %v, want %v", err, ErrRenewal)
	}
	body, err := old.Renewal(now.Unix())
	if err != nil {
		t.Fatal(err)
	}
	sig, err := g.renew(ly, body)
	if err != nil {
		t.Fatalf("the renewal of a lapsed certificate: %v", err)
	}
	if _, err := l.Add(admin, p2p.Draft{Kind: p2p.KindEpoch, F: [][]byte{p2p.SignedCert(body, [][]byte{sig})}}); err != nil {
		t.Fatal(err)
	}
	if c := l.Snapshot().Cert(); c.Epoch != 2 || !c.Fresh(now.Unix()) {
		t.Fatalf("after the renewal: epoch %d, not_after %d, now %d", c.Epoch, c.NotAfter, now.Unix())
	}
}
