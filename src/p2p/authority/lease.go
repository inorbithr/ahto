package authority

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/safego"
)

// The lease protocol, one round per stream, each message one p2p frame, big-endian:
//
//	renew   u8 version | [16] nonce
//	answer  [8] "ahto-lse" | u8 version | u64 epoch | u64 seq | [32] head | [16] nonce |
//	        network | [64] Ed25519 signature over every byte before it
//
// The signature is checked over the bytes as received; nothing is re-encoded.
const (
	leaseVersion = 1
	leaseTag     = "ahto-lse"
	nonceLen     = 16
	renewLen     = 1 + nonceLen
	answerHdr    = 8 + 1 + 8 + 8 + 32 + nonceLen // tag, version, epoch, seq, head, nonce
	maxAnswer    = answerHdr + 255 + ed25519.SignatureSize

	// LeaseTerm is how long a lease lasts from the moment its nonce was sent.
	LeaseTerm = 10 * time.Second
)

// ErrRefused is a lease answer this node does not take.
var ErrRefused = errors.New("authority: lease answer refused")

// Lease is this node's lease. It renews from the leader every L/2, and holds while the
// clock is less than L past the moment the nonce of the last taken answer was sent, the
// current certificate is the one it was taken under or the next, names both its leader and
// this node, and the wall clock plus WallSkew is before its not_after. It starts empty, so
// no lease survives a restart. Under a serve_last_verified policy the node goes on serving
// its last verified log for the policy's minutes past the term. As leader it answers
// voters' renewals.
// Each round also cuts the authority streams of peers the certificate no longer names.
type Lease struct {
	g      *Group
	ly     *Layer
	key    crypto.PrivKey
	l      time.Duration
	clock  func() time.Duration
	self   peer.ID
	seq    uint64 // the highest seq taken; only the renew loop touches it
	grant  atomic.Pointer[grant]
	stop   chan struct{}
	done   chan struct{}
	closed sync.Once
}

// grant is one taken answer: the term's end on the lease clock, the certificate epoch it
// was taken under, the leader that signed it and the wall time it was taken.
type grant struct {
	until  time.Duration
	epoch  uint64
	leader peer.ID
	at     time.Time
}

// StartLease answers renewals on ly's host and starts renewing. l is the lease term,
// LeaseTerm when 0; clock is Boottime when nil.
func StartLease(g *Group, ly *Layer, l time.Duration, clock func() time.Duration) *Lease {
	if l == 0 {
		l = LeaseTerm
	}
	if clock == nil {
		clock = Boottime
	}
	le := &Lease{g: g, ly: ly, key: ly.h.Peerstore().PrivKey(ly.h.ID()), l: l, clock: clock, self: ly.h.ID(),
		stop: make(chan struct{}), done: make(chan struct{})}
	ly.h.SetStreamHandler(p2p.Proto(ly.network, "lease"), le.handle)
	safego.Go("p2p lease", le.run)
	return le
}

// Leased reports whether this node holds a lease now. The term runs on the monotonic
// clock; not_after is a wall time, so it is compared with the wall clock moved ε ahead: a
// node whose clock is up to ε behind still stops by the true not_after. Before the first
// certificate nothing clips the term. It takes no lock and allocates nothing.
func (le *Lease) Leased() bool { return le.holds(le.grant.Load(), le.g.log.Snapshot(), 0) }

// Voter reports whether this node is in the voter set. Only voters sign and answer lease
// renewals, so a node that is not one never holds a lease. It takes no lock and allocates
// nothing.
func (le *Lease) Voter() bool { return le.ly.voter(le.self) }

// Serving reports whether this node may serve its last verified log: while it is leased,
// and under a serve_last_verified policy for the policy's minutes past the end of its last
// lease. Every other check of Leased holds, so nothing is served past not_after less ε.
// Under fail_closed it is Leased. It takes no lock and allocates nothing.
func (le *Lease) Serving() bool {
	s := le.g.log.Snapshot()
	return le.holds(le.grant.Load(), s, s.Outage())
}

// holds reports whether the grant g holds under the snapshot s for extra past its term.
func (le *Lease) holds(g *grant, s *p2p.Snapshot, extra time.Duration) bool {
	return leaseHolds(g, s.Cert(), le.ly.boot, le.self, le.clock(), time.Now(), extra)
}

// leaseHolds is the lease rule on its own, so the model test checks the rule the node runs:
// g holds for self under c, or the boot voters before the first certificate, at lease clock
// now and wall time wall, for extra past its term. It allocates nothing.
func leaseHolds(g *grant, c p2p.Cert, boot []peer.ID, self peer.ID, now time.Duration, wall time.Time, extra time.Duration) bool {
	return g != nil && now < g.until+extra && c.Epoch-g.epoch <= 1 && named(c, boot, g.leader) && named(c, boot, self) &&
		(c.Epoch == 0 || wall.Add(p2p.WallSkew).Unix() < c.NotAfter)
}

// LeaseState is what a node does with a call that needs the log, in the order of the
// proto's LeaseState.
type LeaseState uint8

const (
	StateLeased              LeaseState = iota + 1 // serves
	StateReconnecting                              // no lease: calls wait for one
	StateServingLastVerified                       // no lease, serves its last verified log
	StateOff                                       // the network has no v2 log
)

// Status is a lease as a client reads it. Times are wall times; a zero time is none.
// LeaseEnd and ServeUntil are cut at not_after less ε.
type Status struct {
	State        LeaseState
	LeaseEnd     time.Time // the end of the last lease taken
	LastVerified time.Time // when that lease was taken
	ServeUntil   time.Time // the end of serving the last verified log; LeaseEnd under fail_closed
	Epoch        uint64
	NotAfter     time.Time // the certificate's, zero before the first
	Seq          uint64    // the head of this node's log
	Head         [32]byte
	Outage       time.Duration // the outage policy: 0 is fail_closed, else serve_last_verified
}

// Status is this node's lease now.
func (le *Lease) Status() Status {
	g, s := le.grant.Load(), le.g.log.Snapshot()
	c := s.Cert()
	st := Status{State: StateReconnecting, Epoch: c.Epoch, Seq: le.g.log.Len(), Outage: s.Outage()}
	st.Head, _ = le.g.log.HeadAt(st.Seq)
	switch {
	case s == nil:
		st.State = StateOff
	case le.holds(g, s, 0):
		st.State = StateLeased
	case le.holds(g, s, st.Outage):
		st.State = StateServingLastVerified
	}
	if g == nil {
		return st
	}
	st.LastVerified = g.at
	st.LeaseEnd = time.Now().Add(g.until - le.clock())
	st.ServeUntil = st.LeaseEnd.Add(st.Outage)
	if c.Epoch > 0 {
		st.NotAfter = time.Unix(c.NotAfter, 0)
		end := st.NotAfter.Add(-p2p.WallSkew)
		st.LeaseEnd, st.ServeUntil = earlier(st.LeaseEnd, end), earlier(st.ServeUntil, end)
	}
	return st
}

// earlier is the earlier of a and b.
func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// Close stops renewing and answering; the lease runs out on its own. A second call does
// nothing.
func (le *Lease) Close() {
	le.closed.Do(func() {
		le.ly.h.RemoveStreamHandler(p2p.Proto(le.ly.network, "lease"))
		close(le.stop)
		<-le.done
	})
}

func (le *Lease) run() {
	defer close(le.done)
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-le.stop:
			return
		case <-t.C:
		}
		le.ly.cut()
		if le.renew() == nil {
			t.Reset(le.l / 2)
		} else {
			t.Reset(le.l / 16) // a failover: retry well inside the half term left
		}
	}
}

// renew asks the leader, itself included, to sign a fresh nonce and takes the answer. A
// leader that is not a voter is not asked.
func (le *Lease) renew() error {
	addr, _ := le.g.LeaderWithID()
	id, err := peer.Decode(string(addr))
	if err != nil {
		return fmt.Errorf("authority: leader %q: %w", addr, err)
	}
	if !le.ly.voter(id) {
		return fmt.Errorf("%w: leader %s is not a voter", ErrRefused, id)
	}
	key, ok := p2p.IDKey(id)
	if !ok {
		return fmt.Errorf("authority: leader %s has no Ed25519 key", id)
	}
	var nonce [nonceLen]byte
	_, _ = rand.Read(nonce[:])
	sent := le.clock()
	var ans []byte
	if id == le.ly.h.ID() {
		ans, err = le.answer(nonce[:])
	} else {
		ans, err = le.ask(id, nonce[:])
	}
	if err != nil {
		return err
	}
	return le.take(ans, id, ed25519.PublicKey(key), nonce[:], sent)
}

// take checks ans, signed by the leader id with key, against this node's certificate, log
// and nonce, and holds the lease for L past sent under that certificate.
func (le *Lease) take(ans []byte, id peer.ID, key ed25519.PublicKey, nonce []byte, sent time.Duration) error {
	c := le.g.log.Snapshot().Cert()
	seq, head, err := verifyAnswer(ans, key, le.ly.network, c.Epoch, nonce)
	if err != nil {
		return err
	}
	if err := le.applied(seq, head); err != nil {
		return err
	}
	le.seq = seq
	le.grant.Store(&grant{until: sent + le.l, epoch: c.Epoch, leader: id, at: time.Now()})
	return nil
}

// applied waits, up to a quarter term, for this node to apply seq, then checks that head is
// its own head there and does not go back on a seq it took before.
func (le *Lease) applied(seq uint64, head []byte) error {
	if seq < le.seq {
		return fmt.Errorf("%w: seq %d is behind %d", ErrRefused, seq, le.seq)
	}
	for end := le.clock() + le.l/4; ; time.Sleep(time.Millisecond) {
		if h, ok := le.g.log.HeadAt(seq); ok {
			if !bytes.Equal(h[:], head) {
				return fmt.Errorf("%w: head at %d is not ours", ErrRefused, seq)
			}
			return nil
		}
		if le.clock() > end {
			return fmt.Errorf("%w: seq %d not applied", ErrRefused, seq)
		}
	}
}

// ask runs one lease round with the leader id.
func (le *Lease) ask(id peer.ID, nonce []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), le.l/4)
	defer cancel()
	le.ly.redial(id)
	s, err := le.ly.h.NewStream(ctx, id, p2p.Proto(le.ly.network, "lease"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = s.Close() }()
	_ = s.SetDeadline(time.Now().Add(le.l / 4))
	req := p2p.AppendFrame(make([]byte, 0, 4+renewLen), append([]byte{leaseVersion}, nonce...))
	if _, err := s.Write(req); err != nil {
		return nil, err
	}
	return p2p.ReadFrame(s, maxAnswer)
}

// handle answers one voter's renewal.
func (le *Lease) handle(s network.Stream) {
	if !le.ly.voter(s.Conn().RemotePeer()) {
		_ = s.Reset()
		return
	}
	_ = s.SetDeadline(time.Now().Add(le.l / 4))
	req, err := p2p.ReadFrame(s, renewLen)
	if err == nil && (len(req) != renewLen || req[0] != leaseVersion) {
		err = ErrRefused
	}
	var ans []byte
	if err == nil {
		ans, err = le.answer(req[1:])
	}
	if err == nil {
		_, err = s.Write(p2p.AppendFrame(nil, ans))
	}
	if err != nil {
		_ = s.Reset()
		return
	}
	_ = s.Close()
}

// answer is the leader's signed answer to nonce, after a Barrier, so its head covers every
// entry committed before the renewal arrived.
func (le *Lease) answer(nonce []byte) ([]byte, error) {
	if err := le.g.Barrier(le.l / 4).Error(); err != nil {
		return nil, err
	}
	epoch := le.g.log.Snapshot().Cert().Epoch
	seq := le.g.log.Len()
	head, _ := le.g.log.HeadAt(seq)
	b := make([]byte, 0, answerHdr+len(le.ly.network)+ed25519.SignatureSize)
	b = append(append(b, leaseTag...), leaseVersion)
	b = binary.BigEndian.AppendUint64(b, epoch)
	b = binary.BigEndian.AppendUint64(b, seq)
	b = append(append(append(b, head[:]...), nonce...), le.ly.network...)
	sig, err := le.key.Sign(b)
	return append(b, sig...), err
}

// verifyAnswer checks ans, as received, against the leader's key, this node's network and
// epoch and the nonce it sent, and returns the seq and head it signs, aliasing ans.
func verifyAnswer(ans []byte, leader ed25519.PublicKey, network string, epoch uint64, nonce []byte) (uint64, []byte, error) {
	if len(ans) < answerHdr+ed25519.SignatureSize {
		return 0, nil, fmt.Errorf("%w: short", ErrRefused)
	}
	body, sig := ans[:len(ans)-ed25519.SignatureSize], ans[len(ans)-ed25519.SignatureSize:]
	const at = len(leaseTag)
	switch {
	case string(body[:at]) != leaseTag || body[at] != leaseVersion:
		return 0, nil, fmt.Errorf("%w: not a lease answer", ErrRefused)
	case binary.BigEndian.Uint64(body[at+1:]) != epoch:
		return 0, nil, fmt.Errorf("%w: epoch", ErrRefused)
	case !bytes.Equal(body[answerHdr-nonceLen:answerHdr], nonce):
		return 0, nil, fmt.Errorf("%w: not our nonce", ErrRefused)
	case string(body[answerHdr:]) != network:
		return 0, nil, fmt.Errorf("%w: network", ErrRefused)
	case !ed25519.Verify(leader, body, sig):
		return 0, nil, fmt.Errorf("%w: signature", ErrRefused)
	}
	return binary.BigEndian.Uint64(body[at+9:]), body[at+17 : at+49], nil
}
