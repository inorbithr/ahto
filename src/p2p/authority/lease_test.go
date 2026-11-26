package authority

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/0x19/ahto/src/p2p"
)

// leased waits for every one of ms to hold a lease.
func leased(t *testing.T, ms ...*member) {
	t.Helper()
	for _, m := range ms {
		for end := time.Now().Add(5 * time.Second); !m.le.Leased(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("no lease")
			}
		}
	}
}

// others are ms without m.
func others(m *member, ms []*member) []*member {
	return slices.DeleteFunc(slices.Clone(ms), func(o *member) bool { return o == m })
}

// partition cuts a off from bs both ways, through each node's peer list.
func partition(n p2p.Network, a *member, bs ...*member) {
	off := false
	cut := func(m *member, ids ...peer.ID) {
		c := n
		c.Peers = slices.Clone(n.Peers)
		for i := range c.Peers {
			if slices.ContainsFunc(ids, func(id peer.ID) bool { return id.String() == c.Peers[i].ID }) {
				c.Peers[i].Enabled = &off
			}
		}
		m.nd.SetPeers(c)
	}
	var ids []peer.ID
	for _, b := range bs {
		ids = append(ids, b.nd.ID())
		cut(b, a.nd.ID())
	}
	cut(a, ids...)
}

// Killing the leader keeps every survivor's lease, and a new leader is up within L/2.
func TestLeaseFailover(t *testing.T) {
	_, ms := cluster(t, 3, 3)
	old := leader(t, ms...)
	leased(t, ms...)
	rest := others(old, ms)
	killed := time.Now()
	old.kill()
	var elected time.Duration
	for end := killed.Add(testL * 3 / 2); time.Now().Before(end); time.Sleep(time.Millisecond) {
		for _, m := range rest {
			if !m.le.Leased() {
				t.Fatalf("a survivor lost its lease %v after the leader died", time.Since(killed))
			}
			if elected == 0 && m.g.State() == raft.Leader {
				elected = time.Since(killed)
			}
		}
	}
	if elected == 0 || elected > testL/2 {
		t.Fatalf("a new leader after %v, want within %v", elected, testL/2)
	}
	t.Logf("a new leader after %v", elected)
}

// A leader cut off with no quorum cannot commit and loses its lease L after the cut at
// the latest; the majority elects, commits and stays leased.
func TestLeasePartition(t *testing.T) {
	fr, _ := frames(t)
	n, ms := cluster(t, 3, 3)
	old := leader(t, ms...)
	leased(t, ms...)
	rest := others(old, ms)
	cut := time.Now()
	partition(n, old, rest...)
	if err := old.g.Apply(fr[0], testL/4).Error(); err == nil {
		t.Fatal("the minority committed")
	}
	apply(t, leader(t, rest...), fr...)
	time.Sleep(time.Until(cut.Add(testL + 20*time.Millisecond)))
	if old.le.Leased() {
		t.Fatalf("the minority holds a lease %v after the cut", time.Since(cut))
	}
	for _, m := range rest {
		if !m.le.Leased() {
			t.Fatal("the majority lost its lease")
		}
	}
}

// A laptop that wakes with its clock more than L past its last renewal holds no lease until
// it renews again.
func TestLeaseWokenLaptop(t *testing.T) {
	_, ms := cluster(t, 3, 3)
	leased(t, ms...)
	m := others(leader(t, ms...), ms)[0]
	m.off.Add(int64(testL + time.Second))
	if m.le.Leased() {
		t.Fatal("a lease outlived the sleep")
	}
	leased(t, m)
}

// A group of one leases itself. A lease answer is taken only as signed, for this node's
// network, epoch and current nonce, with a head this node applied at that seq and not
// behind one it took: a flipped byte, another signer, a replay and a forked head are refused.
func TestLeaseAnswer(t *testing.T) {
	fr, _ := frames(t)
	_, ms := cluster(t, 1, 1)
	m := ms[0]
	leased(t, m)
	apply(t, m, fr...)
	le := m.le
	le.Close() // the renew loop owns le.seq; stop it to drive le by hand
	m.le = nil

	nonce := bytes.Repeat([]byte{7}, nonceLen)
	ans, err := le.answer(nonce)
	if err != nil {
		t.Fatal(err)
	}
	pub := rawKey(t, m.nd.Host().Peerstore().PrivKey(m.nd.ID()).GetPublic())
	seq, head, err := verifyAnswer(ans, pub, "acme", 0, nonce)
	if err != nil || seq != m.log.Len() || [32]byte(head) != m.log.Head() {
		t.Fatalf("a true answer: seq %d, %v", seq, err)
	}
	if err := le.applied(seq, head); err != nil {
		t.Fatal(err)
	}

	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	key, _ := crypto.UnmarshalEd25519PrivateKey(stranger)
	body := slices.Clone(ans[:len(ans)-ed25519.SignatureSize])
	resign := func(k crypto.PrivKey, b []byte) []byte {
		sig, err := k.Sign(b)
		if err != nil {
			t.Fatal(err)
		}
		return append(slices.Clone(b), sig...)
	}
	flipped := slices.Clone(ans)
	flipped[answerHdr-nonceLen-1] ^= 1
	fresh := bytes.Repeat([]byte{8}, nonceLen)
	for name, err := range map[string]error{
		"flipped":       ret(verifyAnswer(flipped, pub, "acme", 0, nonce)),
		"another key":   ret(verifyAnswer(resign(key, body), pub, "acme", 0, nonce)),
		"replayed":      ret(verifyAnswer(ans, pub, "acme", 0, fresh)),
		"other network": ret(verifyAnswer(ans, pub, "other", 0, nonce)),
		"other epoch":   ret(verifyAnswer(ans, pub, "acme", 1, nonce)),
		"short":         ret(verifyAnswer(ans[:answerHdr], pub, "acme", 0, nonce)),
	} {
		if !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}

	// The leader's own key over a head that is not this node's at that seq: a fork.
	forked := slices.Clone(body)
	binary.BigEndian.PutUint64(forked[len(leaseTag)+9:], seq-1)
	s, h, err := verifyAnswer(resign(m.nd.Host().Peerstore().PrivKey(m.nd.ID()), forked), pub, "acme", 0, nonce)
	if err != nil {
		t.Fatal(err)
	}
	if err := le.applied(s, h); !errors.Is(err, ErrRefused) {
		t.Errorf("a forked head: %v, want refused", err)
	}
	le.seq = seq + 1
	if err := le.applied(seq, head); !errors.Is(err, ErrRefused) {
		t.Errorf("a seq behind: %v, want refused", err)
	}
}

func ret(_ uint64, _ []byte, err error) error { return err }

func rawKey(tb testing.TB, k crypto.PubKey) ed25519.PublicKey {
	tb.Helper()
	b, err := k.Raw()
	if err != nil {
		tb.Fatal(err)
	}
	return b
}

// BenchmarkVerifyAnswer is one lease answer checked as received.
func BenchmarkVerifyAnswer(b *testing.B) {
	_, ms := cluster(b, 1, 1)
	m := leader(b, ms...)
	nonce := bytes.Repeat([]byte{7}, nonceLen)
	ans, err := m.le.answer(nonce)
	if err != nil {
		b.Fatal(err)
	}
	pub := rawKey(b, m.nd.Host().Peerstore().PubKey(m.nd.ID()))
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := verifyAnswer(ans, pub, "acme", 0, nonce); err != nil {
			b.Fatal(err)
		}
	}
}
