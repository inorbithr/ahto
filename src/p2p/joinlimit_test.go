package p2p

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/p2p/paircode"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/testwait"
)

func TestCellLimit(t *testing.T) {
	c := newCellLimit(time.Second, 2*time.Second, 1024) // two at once, then one a second
	var tat = c.str("k")
	now := int64(0)
	for range 2 {
		if !c.allow(tat, now) {
			t.Fatal("the burst was refused")
		}
	}
	if !c.spent(tat, now) || c.allow(tat, now) {
		t.Fatal("a third at once was taken")
	}
	if c.allow(tat, now+int64(500*time.Millisecond)) {
		t.Error("a charge half an interval later was taken")
	}
	if !c.allow(tat, now+int64(time.Second)) {
		t.Error("a charge one interval later was refused")
	}
	if c.spent(c.str("other"), now) {
		t.Error("another key is spent")
	}
}

// One announce per peer id per 10 seconds, through the real handler; then it is let through.
func TestJoinPeerRate(t *testing.T) {
	r := newPairRig(t)
	r.hold = true
	id := iid(1)
	text := r.live(t, id, time.Minute)
	if _, err := r.announce(t, text, id); err != nil {
		t.Fatal(err)
	}
	r.name = "Another name" // the same name again is answered from the waiting request (TestReannounceSameRequest)
	_, err := r.announce(t, text, id)
	if err == nil || !strings.Contains(err.Error(), ReasonJoinRateLimited) {
		t.Fatalf("a second announce within 10 s: %v, want %s", err, ReasonJoinRateLimited)
	}
	r.skew.Add(int64(JoinPeerInterval))
	if _, err := r.announce(t, text, id); err != nil {
		t.Errorf("an announce 10 s later: %v", err)
	}
}

// At most 3 pending requests per invite: the oldest are kept, the rest are refused, a peer
// that announces again replaces its own, and another invite has its own 3.
func TestJoinPendingPerInvite(t *testing.T) {
	p := newPairing("acme")
	far := time.Now().Add(time.Hour)
	var first peer.ID
	for i := range MaxJoinPerInvite {
		id := randomID(t)
		if i == 0 {
			first = id
		}
		if !p.add(JoinRequest{Peer: id, InviteID: iid(1), Expires: far}) {
			t.Fatalf("request %d refused", i)
		}
	}
	if p.add(JoinRequest{Peer: randomID(t), InviteID: iid(1), Expires: far}) {
		t.Fatal("a fourth request of one invite was taken")
	}
	if !p.add(JoinRequest{Peer: first, InviteID: iid(1), Expires: far}) {
		t.Error("a pending peer announcing again was refused")
	}
	if !p.add(JoinRequest{Peer: randomID(t), InviteID: iid(2), Expires: far}) {
		t.Error("another invite was refused")
	}
	rs, _, _ := p.list(nil)
	if len(rs) != MaxJoinPerInvite+1 || rs[0].InviteID != iid(1) {
		t.Errorf("%d listed", len(rs))
	}
	p.revokeInvite(iid(1))
	if !p.add(JoinRequest{Peer: randomID(t), InviteID: iid(1), Expires: far}) {
		t.Error("a revoke did not free the invite's slots")
	}
}

// Over the wire, a 4th peer under one invite gets join_requests_full.
func TestJoinPendingPerInviteWire(t *testing.T) {
	r := newPairRig(t)
	id := iid(1)
	text := r.live(t, id, time.Minute)
	far := time.Now().Add(time.Hour)
	for range MaxJoinPerInvite {
		r.admin.pair.add(JoinRequest{Peer: randomID(t), InviteID: id, Expires: far})
	}
	_, err := r.announce(t, text, id)
	if err == nil || !strings.Contains(err.Error(), ReasonJoinRequestsFull) {
		t.Fatalf("a request past the 3 pending: %v, want %s", err, ReasonJoinRequestsFull)
	}
}

func TestJoinFailedBuckets(t *testing.T) {
	j := newJoinLimits()
	t0 := j.start
	ipA, ipB := []byte{10, 0, 0, 1}, []byte{10, 0, 0, 2}
	if !j.checksOpen(ipA, t0) {
		t.Fatal("a fresh node refuses checks")
	}
	for range 100 { // only a check that is asked about draws nothing
		j.checksOpen(ipA, t0)
	}
	for range JoinFailedPerIPPerSecond {
		j.checkFailed(ipA, t0)
	}
	if j.checksOpen(ipA, t0) {
		t.Error("two failures from one IP did not close it")
	}
	if !j.checksOpen(ipB, t0) {
		t.Error("another IP was closed by the first")
	}
	if !j.checksOpen(ipA, t0.Add(time.Second)) {
		t.Error("the IP stayed closed after a second")
	}
	// The per-node bucket: 5 failures a second from 5 addresses close every address.
	j = newJoinLimits()
	for i := range JoinFailedPerSecond {
		j.checkFailed([]byte{10, 1, 0, byte(i)}, t0)
	}
	if j.checksOpen(ipB, t0) {
		t.Error("5 failures did not close the node")
	}
	if !j.checksOpen(ipB, t0.Add(time.Second)) {
		t.Error("the node stayed closed after a second")
	}
	if !j.checksOpen(nil, t0.Add(time.Second)) { // a relayed peer has no IP: only the node bucket
		t.Error("a nil ip is refused")
	}
}

// A failed check draws on the bucket, a good one does not: with a bucket of one failure an hour,
// a valid announce passes, a bad signature is refused as before, and the next announce from
// that IP is rate limited without being opened.
func TestJoinFailedCheckClosesIP(t *testing.T) {
	r := newPairRig(t)
	r.admin.pair.lim.perIP = newCellLimit(time.Hour, time.Hour, joinSlots)
	a, b := iid(1), iid(2)
	ta, tb := r.live(t, a, time.Minute), r.live(t, b, time.Minute)
	if _, err := r.announce(t, ta, a); err != nil {
		t.Fatalf("a valid announce: %v", err)
	}
	_, err := r.announce(t, inviteText(b, time.Now().Add(time.Minute), "bad"), b)
	if err == nil || !strings.Contains(err.Error(), ReasonInviteUnknown) {
		t.Fatalf("a bad signature: %v", err)
	}
	_, err = r.announce(t, tb, b)
	if err == nil || !strings.Contains(err.Error(), ReasonJoinRateLimited) {
		t.Fatalf("a valid announce from a failing IP: %v, want %s", err, ReasonJoinRateLimited)
	}
}

func TestIPKey(t *testing.T) {
	m := func(s string) ma.Multiaddr { return ma.StringCast(s) }
	if k := ipKey(m("/ip4/10.0.0.1/tcp/1"), new([16]byte)); len(k) != 4 {
		t.Errorf("ip4 key %v", k)
	}
	var ba, bb [16]byte
	a, b := ipKey(m("/ip6/2001:db8::1/tcp/1"), &ba), ipKey(m("/ip6/2001:db8::2/tcp/1"), &bb)
	if len(a) != 8 || string(a) != string(b) {
		t.Errorf("ip6 keys %v %v: the /64 is one budget", a, b)
	}
	if ipKey(m("/dns4/x.example/tcp/1"), new([16]byte)) != nil || ipKey(nil, new([16]byte)) != nil {
		t.Error("a non-IP address has a key")
	}
}

// ---- the answer key (RFC 0052 step 4) ----

func newAnswerKey(t testing.TB) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func pairWithKey(t *testing.T, r *pairRig, k *ecdsa.PrivateKey, id string) (JoinResult, error) {
	t.Helper()
	r.key = nil
	if k != nil {
		r.key = k
	}
	return r.announce(t, r.live(t, id, time.Minute), id)
}

// The key travels, is proven, shows in the list with its id, and both screens show one code
// that covers it.
func TestJoinSigningKeyListedAndInCode(t *testing.T) {
	r := newPairRig(t)
	k := newAnswerKey(t)
	res, err := pairWithKey(t, r, k, iid(1))
	if err != nil {
		t.Fatal(err)
	}
	rs, _, _ := r.admin.JoinRequests()
	if len(rs) != 1 {
		t.Fatalf("%d requests", len(rs))
	}
	pub, _ := KeyV2(k)
	if string(rs[0].SigningKey) != string(pub[1:]) || res.Code != rs[0].Code {
		t.Fatalf("key listed %x, codes %s %s", rs[0].SigningKey, res.Code, rs[0].Code)
	}
	l := joinRequestList(rs)[0]
	if l.GetSigningKey() != EncodeSigningKey(pub[1:]) || len(l.GetKeyId()) != 32 || l.GetKeyId() != AnswerKeyID(pub[1:]) {
		t.Errorf("listed key %q id %q", l.GetSigningKey(), l.GetKeyId())
	}
	// A device that sends no key lists none.
	if _, err := pairWithKey(t, r, nil, iid(2)); err != nil {
		t.Fatal(err)
	}
	rs, _, _ = r.admin.JoinRequests()
	if last := rs[len(rs)-1]; len(last.SigningKey) != 0 || joinRequestList(rs)[len(rs)-1].GetKeyId() != "" {
		t.Error("a device with no key lists one")
	}
}

// rawAnnounce sends a hand-made first message and returns the admin's first answer.
func rawAnnounce(t *testing.T, r *pairRig, text string, skey, proof []byte) error {
	t.Helper()
	r.skew.Add(int64(JoinPeerInterval + time.Second))
	testwait.Eventually(t, "the last pairing connection is gone", func() bool {
		return r.admin.pair.conns.Load() == 0 && !connected(r.admin, r.joiner.ID()) &&
			r.joiner.h.Network().Connectedness(r.admin.ID()) != network.Connected
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := r.joiner.h.Connect(ctx, peer.AddrInfo{ID: r.admin.ID(), Addrs: r.admin.h.Addrs()}); err != nil {
		t.Fatal(err)
	}
	st, err := r.joiner.h.NewStream(ctx, r.admin.ID(), r.joiner.pair.join)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	nj, _ := paircode.NewNonce()
	commit, _ := paircode.Commit(nj)
	first := AppendFrame(nil, []byte(text))
	first = AppendFrame(first, []byte("Ada"))
	first = AppendFrame(first, []byte{1})
	first = AppendFrame(first, commit[:])
	first = AppendFrame(first, skey)
	first = AppendFrame(first, proof)
	if err := writeAll(st, AppendFrame(nil, first)); err != nil {
		t.Fatal(err)
	}
	_, err = readAnswer(st, paircode.NonceLen)
	return err
}

func TestJoinSigningKeyRefusals(t *testing.T) {
	r := newPairRig(t)
	id := iid(1)
	text := r.live(t, id, time.Minute)
	k, other := newAnswerKey(t), newAnswerKey(t)
	pub, proof, err := signingProof(k, "acme", []byte(r.joiner.h.ID()), id)
	if err != nil {
		t.Fatal(err)
	}
	_, otherProof, _ := signingProof(other, "acme", []byte(r.joiner.h.ID()), id)
	_, wrongInvite, _ := signingProof(k, "acme", []byte(r.joiner.h.ID()), iid(9))
	_, wrongNet, _ := signingProof(k, "other", []byte(r.joiner.h.ID()), id)
	_, wrongPeer, _ := signingProof(k, "acme", []byte("someone else"), id)
	highS := append([]byte(nil), proof...)
	s := new(big.Int).SetBytes(highS[32:])
	s.Sub(elliptic.P256().Params().N, s).FillBytes(highS[32:]) // (r, n-s) verifies, but is not the low form
	offCurve := append([]byte{4}, make([]byte, 64)...)
	offCurve[64] = 1
	for _, tc := range []struct {
		name       string
		key, proof []byte
		reason     string
	}{
		{"64 byte key", pub[:64], proof, ReasonSigningKeyInvalid},
		{"compressed form", append([]byte{2}, pub[1:33]...), proof, ReasonSigningKeyInvalid},
		{"wrong tag", append([]byte{5}, pub[1:]...), proof, ReasonSigningKeyInvalid},
		{"off the curve", offCurve, proof, ReasonSigningKeyInvalid},
		{"key without proof", pub, nil, ReasonSigningProofInvalid},
		{"proof without key", nil, proof, ReasonSigningProofInvalid},
		{"short proof", pub, proof[:63], ReasonSigningProofInvalid},
		{"another key's proof", pub, otherProof, ReasonSigningProofInvalid},
		{"proof for another invite", pub, wrongInvite, ReasonSigningProofInvalid},
		{"proof for another network", pub, wrongNet, ReasonSigningProofInvalid},
		{"proof for another peer", pub, wrongPeer, ReasonSigningProofInvalid},
		{"high s", pub, highS, ReasonSigningProofInvalid},
	} {
		err := rawAnnounce(t, r, text, tc.key, tc.proof)
		if err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s: %v, want %s", tc.name, err, tc.reason)
		}
	}
	if rs, _, _ := r.admin.JoinRequests(); len(rs) != 0 {
		t.Errorf("%d requests listed after refusals", len(rs))
	}
	if err := rawAnnounce(t, r, text, pub, proof); err != nil {
		t.Errorf("a valid key and proof: %v", err)
	}
}

// A re-announce with another key replaces the pending request, and AdmitMember refuses the key
// the admin saw first (signing_key_changed), and a key that no request holds.
func TestAdmitSigningKeyChanged(t *testing.T) {
	r := newPairRig(t)
	called := 0
	srv := NewServer([]*Node{r.admin}, nil).WithOps(Ops{
		OpenInvite: fakeOpen,
		Admit: func(context.Context, *p2pv1.AdmitMemberRequest) (*p2pv1.AdmitMemberResponse, error) {
			called++
			return &p2pv1.AdmitMemberResponse{}, nil
		},
	})
	a, b := newAnswerKey(t), newAnswerKey(t)
	id := iid(1)
	if _, err := pairWithKey(t, r, a, id); err != nil {
		t.Fatal(err)
	}
	pa, _ := KeyV2(a)
	pb, _ := KeyV2(b)
	if _, err := pairWithKey(t, r, b, id); err != nil { // the same peer, another key, the same invite
		t.Fatal(err)
	}
	rs, _, _ := r.admin.JoinRequests()
	if len(rs) != 1 || string(rs[0].SigningKey) != string(pb[1:]) {
		t.Fatalf("%d requests, key %x", len(rs), rs[0].SigningKey)
	}
	req := &p2pv1.AdmitMemberRequest{Network: "acme", PeerId: r.joiner.ID().String(), InviteId: id}
	req.SigningKey = EncodeSigningKey(pa[1:])
	_, err := srv.AdmitMember(t.Context(), req)
	if protocol.Reason(err) != ReasonSigningKeyChanged || status.Code(err).String() != "FailedPrecondition" || called != 0 {
		t.Fatalf("the first key after a re-announce: %v (admit called %d)", err, called)
	}
	req.SigningKey = EncodeSigningKey(pb[1:])
	if _, err := srv.AdmitMember(t.Context(), req); err != nil || called != 1 {
		t.Errorf("the current key: %v (admit called %d)", err, called)
	}
	req.SigningKey = ""
	if _, err := srv.AdmitMember(t.Context(), req); err != nil || called != 2 {
		t.Errorf("no key echoed: %v", err)
	}
}

// The proof message: pinned bytes, written from the RFC text.
func TestProofMessageVector(t *testing.T) {
	got := paircode.ProofMessage("net", []byte{1, 2, 3}, "inv")
	want := "00000003" + "6e6574" + "00000003" + "010203" + "00000003" + "696e76"
	if x := hexOf(got); x != want {
		t.Errorf("proof message %s", x)
	}
}

func hexOf(b []byte) string {
	const d = "0123456789abcdef"
	var s strings.Builder
	for _, c := range b {
		s.WriteByte(d[c>>4])
		s.WriteByte(d[c&15])
	}
	return s.String()
}

// The limit checks allocate nothing: the per-peer announce, the open check, a charge.
func BenchmarkJoinLimits(b *testing.B) {
	j := newJoinLimits()
	id := randomID(b)
	ip := []byte{10, 0, 0, 1}
	now := j.start.Add(time.Hour)
	b.Run("announce", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			now = now.Add(JoinPeerInterval)
			j.announceAllowed(id, now)
		}
	})
	b.Run("checksOpen", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			j.checksOpen(ip, now)
		}
	})
	b.Run("checkFailed", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			j.checkFailed(ip, now)
		}
	})
	rm := ma.StringCast("/ip4/10.0.0.1/tcp/4001")
	b.Run("ipKey", func(b *testing.B) {
		var buf [16]byte
		b.ReportAllocs()
		for b.Loop() {
			ipKey(rm, &buf)
		}
	})
}
