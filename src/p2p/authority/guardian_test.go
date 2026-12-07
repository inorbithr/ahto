package authority

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/testwait"
)

func certBody(t testing.TB, network string, epoch uint64, notAfter int64, keys ...ed25519.PrivateKey) []byte {
	t.Helper()
	var raw []byte
	for _, k := range keys {
		raw = append(raw, k.Public().(ed25519.PublicKey)...)
	}
	b, err := p2p.NewCert(network, epoch, notAfter, raw)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A guardian signs one body per epoch; a second is refused, kept as proof, and still refused
// after a restart, while the first signs again.
func TestGuardianLock(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	na := now.Add(time.Hour).Unix()
	first := certBody(t, "acme", 2, na, guardians[0], guardians[1])
	second := certBody(t, "acme", 2, na, guardians[0], guardians[2])

	g := NewGuardian(openRoot(t, dir), "acme", guardians[0])
	sig, err := g.Sign(first, now)
	if err != nil || !ed25519.Verify(guardians[0].Public().(ed25519.PublicKey), first, sig) {
		t.Fatalf("first: %v", err)
	}
	if _, err := g.Sign(second, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("second: %v", err)
	}

	g = NewGuardian(openRoot(t, dir), "acme", guardians[0])
	if _, err := g.Sign(second, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("second after a restart: %v", err)
	}
	if again, err := g.Sign(first, now); err != nil || !bytes.Equal(again, sig) {
		t.Fatalf("first again: %v", err)
	}
	third := certBody(t, "acme", 2, na, guardians[1], guardians[2])
	if _, err := g.Sign(third, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("third: %v", err)
	}
	// Each refused body is kept as its own proof.
	names, err := fs.Glob(g.root.FS(), "epoch-2.conflict*")
	if err != nil || len(names) != 2 {
		t.Fatalf("proofs %v: %v", names, err)
	}
	for _, n := range names {
		if proof, err := g.root.ReadFile(n); err != nil || !bytes.Equal(proof, second) && !bytes.Equal(proof, third) {
			t.Fatalf("proof %s: %v", n, err)
		}
	}
	if _, err := g.Sign(certBody(t, "acme", 3, na, guardians[0]), now); err != nil {
		t.Fatalf("the next epoch: %v", err)
	}

	digest := sha256.Sum256(first)
	for name, b := range map[string][]byte{
		"a digest":         digest[:],
		"another network":  certBody(t, "evil", 4, na, guardians[0]),
		"epoch 0":          certBody(t, "acme", 0, na, guardians[0]),
		"not_after past":   certBody(t, "acme", 4, now.Unix(), guardians[0]),
		"past T max":       certBody(t, "acme", 4, now.Add(p2p.MaxEpochLifetime+p2p.WallSkew).Unix()+1, guardians[0]),
		"a signed cert":    p2p.SignedCert(first, [][]byte{sig}),
		"a truncated body": first[:len(first)-1],
	} {
		if _, err := g.Sign(b, now); !errors.Is(err, p2p.ErrCert) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Two guardian processes on one lock directory, asked at once for two bodies of an epoch,
// sign exactly one of them.
func TestGuardianLockExclusive(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	na := now.Add(time.Hour).Unix()
	gs := [2]*Guardian{NewGuardian(openRoot(t, dir), "acme", guardians[0]), NewGuardian(openRoot(t, dir), "acme", guardians[0])}
	for epoch := uint64(1); epoch <= 50; epoch++ {
		bodies := [2][]byte{certBody(t, "acme", epoch, na, guardians[0]), certBody(t, "acme", epoch, na, guardians[1])}
		var errs [2]error
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range gs {
			wg.Go(func() {
				<-start
				_, errs[i] = gs[i].Sign(bodies[i], now)
			})
		}
		close(start)
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("epoch %d: %v, %v", epoch, errs[0], errs[1])
		}
	}
}

// TestGuardianRefusesLaterRenewal pins the renewal-lock window GuardianQuorum.tla finds
// (RFC 0036): Renewal is the same body only while it is asked before NotAfter plus a day.
// A guardian that signed the renewal then refuses the one asked a day later, so an epoch
// whose renewal stalled past that point needs a set change, not a retry.
func TestGuardianRefusesLaterRenewal(t *testing.T) {
	now := time.Now()
	c, _, err := p2p.ParseCert(certBody(t, "acme", 1, now.Add(time.Hour).Unix(), guardians[0], guardians[1]))
	if err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Hour + p2p.EpochLifetime + time.Second)
	early, err := c.Renewal(now.Unix())
	if err != nil {
		t.Fatal(err)
	}
	if again, err := c.Renewal(now.Add(time.Hour).Unix() - 1); err != nil || !bytes.Equal(again, early) {
		t.Fatalf("renewal before NotAfter is not one body: %v", err)
	}
	late, err := c.Renewal(later.Unix())
	if err != nil || bytes.Equal(late, early) {
		t.Fatalf("renewal a day past NotAfter is the same body: %v", err)
	}

	g := NewGuardian(openRoot(t, t.TempDir()), "acme", guardians[0])
	if _, err := g.Sign(early, now); err != nil {
		t.Fatalf("early: %v", err)
	}
	if _, err := g.Sign(late, later); !errors.Is(err, ErrConflict) {
		t.Fatalf("late renewal after the early one: %v", err)
	}
}

// Renewing to the next epoch, signed by guardians from the current certificate's body, keeps
// every lease of a 3-node group held throughout.
func TestRenewalKeepsLeases(t *testing.T) {
	fr, _ := frames(t)
	_, ms := clusterOf(t, 3, 3, true)
	l := leader(t, ms...)
	apply(t, l, fr...)
	install(t, l, 1, time.Now().Add(time.Hour).Unix(), ms, ms...)
	for _, m := range ms {
		testwait.Eventually(t, "a lease under epoch 1", func() bool { return m.le.Leased() && grantEpoch(m) == 1 })
	}

	now := time.Now()
	old := l.log.Snapshot().Cert()
	body, err := old.Next(0)
	if err != nil {
		t.Fatal(err)
	}
	sigs := make([][]byte, len(guardians))
	gs := make([]*Guardian, 3)
	for i := range gs {
		gs[i] = NewGuardian(openRoot(t, t.TempDir()), "acme", guardians[i])
		if sigs[i], err = gs[i].Sign(body, now); err != nil {
			t.Fatal(err)
		}
	}
	// A proposer that lost its answers and retries later builds the same body, and the
	// guardian that locked epoch 2 signs it again rather than refusing a conflict.
	retry, err := old.Next(0)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(retry, body) {
		t.Fatal("a retried renewal is not the same body")
	}
	for _, g := range gs {
		if _, err := g.Sign(retry, time.Now()); err != nil {
			t.Fatalf("a retried renewal: %v", err)
		}
	}
	term := raftTerm(ms)
	lost := make(chan *member, len(ms))
	end := now.Add(LeaseTerm * 3 / 2)
	var stall atomic.Int64           // the longest gap between two looks of the watcher, in ns
	var churn atomic.Pointer[string] // why the leader was not steady, once it was not
	steady := func() {
		if why := unsteady(ms, l, term); why != "" {
			churn.CompareAndSwap(nil, &why)
		}
	}
	go func() {
		for last := time.Now(); time.Now().Before(end); time.Sleep(time.Millisecond) {
			stall.Store(max(stall.Load(), int64(time.Since(last))))
			last = time.Now()
			steady()
			for _, m := range ms {
				if !m.le.Leased() {
					lost <- m
					return
				}
			}
		}
		close(lost)
	}()
	propose(t, l, nodeKey(t, l), p2p.SignedCert(body, sigs))
	if m, ok := <-lost; ok {
		// A lease lapses by design when no leader answers for over half a term. A member that
		// lost sight of the leader, or an election, in the window is a starved scheduler
		// (#1086), not a renewal fault: only a lapse under a steady leader fails the test.
		steady()
		if why := churn.Load(); why != nil {
			t.Skipf("no steady leader in the window (%s): %s lost its lease, which proves nothing about renewal", *why, m.nd.ID())
		}
		t.Fatalf("%s lost its lease during the renewal, %v into the window, longest stall of the process %v", m.nd.ID(), time.Since(now).Round(time.Millisecond), time.Duration(stall.Load()).Round(time.Millisecond))
	}
	want := old.NotAfter + int64(p2p.EpochLifetime/time.Second)
	for _, m := range ms {
		if c := m.log.Snapshot().Cert(); c.Epoch != 2 || c.NotAfter != want {
			t.Fatalf("after the renewal: epoch %d, not_after %d, want 2 and %d", c.Epoch, c.NotAfter, want)
		}
		testwait.Eventually(t, m.nd.ID().String()+" a lease under epoch 2", func() bool { return m.le.Leased() && grantEpoch(m) == 2 })
	}
}

// unsteady says why the lead of lead was not steady since Raft term term, or "" when it was:
// an election moved the term, or a member of ms does not see lead as its leader.
func unsteady(ms []*member, lead *member, term uint64) string {
	if now := raftTerm(ms); now != term {
		return fmt.Sprintf("Raft term %d to %d", term, now)
	}
	for _, m := range ms {
		if addr, _ := m.g.LeaderWithID(); string(addr) != lead.nd.ID().String() {
			return fmt.Sprintf("%s saw leader %q", m.nd.ID(), addr)
		}
	}
	return ""
}

// raftTerm is the highest Raft term of ms; it moves only when an election starts.
func raftTerm(ms []*member) (top uint64) {
	for _, m := range ms {
		n, _ := strconv.ParseUint(m.g.Stats()["term"], 10, 64)
		top = max(top, n)
	}
	return top
}

// A guardian signs a quorum request it can read, for its network, still open and within
// MaxQuorumAge plus WallSkew of now, naming a set the log would take and recovery can use (#442); it signs the payload it
// encodes, never bytes it is handed.
func TestGuardianSignQuorum(t *testing.T) {
	now := time.Now()
	exp := now.Add(time.Hour).Unix()
	g := NewGuardian(openRoot(t, t.TempDir()), "acme", guardians[0])
	q := p2p.Quorum{Kind: p2p.KindGuardians, ID: [32]byte{1}, Keys: guardianKeys[:4*32], K: 3, Labels: []string{"a", "b", "c", "d"}, Expires: exp}
	ok := q.Payload("acme")
	sig, err := g.SignQuorum(ok, now)
	if err != nil || !ed25519.Verify(guardians[0].Public().(ed25519.PublicKey), ok, sig) {
		t.Fatalf("a valid request: %v", err)
	}
	r := p2p.Quorum{Kind: p2p.KindRehearsal, ID: [32]byte{2}, Keys: guardianKeys[3*32:], K: 1, Expires: exp}
	if _, err := g.SignQuorum(r.Payload("acme"), now); err != nil {
		t.Errorf("a rehearsal: %v", err)
	}
	with := func(f func(*p2p.Quorum)) []byte { c := q; f(&c); return c.Payload("acme") }
	for name, b := range map[string][]byte{
		"another network": q.Payload("other"),
		"expired":         with(func(c *p2p.Quorum) { c.Expires = now.Unix() }),
		"past the window": with(func(c *p2p.Quorum) { c.Expires = now.Add(p2p.MaxQuorumAge + p2p.WallSkew + time.Second).Unix() }),
		"k at half":       with(func(c *p2p.Quorum) { c.Keys, c.K, c.Labels = guardianKeys, 2, nil }),
		"a duplicate key": with(func(c *p2p.Quorum) { c.Keys = append(append([]byte{}, guardianKeys[:2*32]...), guardianKeys[:32]...) }),
		"2 of 3 (weak)":   with(func(c *p2p.Quorum) { c.Keys, c.K, c.Labels = guardianKeys[:3*32], 2, nil }),
		"3 of 3 (weak)":   with(func(c *p2p.Quorum) { c.Keys, c.K, c.Labels = guardianKeys[:3*32], 3, nil }),
		"a control char":  with(func(c *p2p.Quorum) { c.Labels = []string{"a", "b\x07", "c", "d"} }),
		"trailing bytes":  append(append([]byte{}, ok...), 0),
		"a digest":        sha256.New().Sum(ok),
		"a certificate":   certBody(t, "acme", 2, exp, guardians[0]),
	} {
		var qe p2p.QuorumError
		if _, err := g.SignQuorum(b, now); !errors.As(err, &qe) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
