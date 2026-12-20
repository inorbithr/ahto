package p2p

import (
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/internal/peerconn"
)

// PhoneProtoName is the phone stream's name for Proto: /ahto/<network-id>/phone/1.0.0 (RFC 0052).
const PhoneProtoName = "phone"

// The phone stream's bounds (RFC 0052, "Who may sign" and "The relay requirement").
const (
	PhoneMaxFrame    = 128 << 10 // a frame either way; over it the stream is reset
	phoneMaxSmall    = 1 << 10   // a hello, detail_get or ping from the phone
	phoneMaxSignIn   = 4 << 10   // a sign-in: the state, the code and the completion key
	phoneAnswerRate  = 10        // answers per second per stream
	phoneAnswerBurst = 20
	phoneDetailRate  = 4 // detail requests per second per stream
	phoneDetailBurst = 4
	phoneMaxPerPeer  = 2  // streams per phone: the redial makes before it breaks
	phoneFrameRate   = 20 // frames of any kind per second per stream (a ping is one per 30 s)
	phoneFrameBurst  = 40

	tagHello  = 1<<3 | 2 // the first byte of a PhoneFrame body by field
	tagDetail = 3<<3 | 2
	tagAnswer = 5<<3 | 2
	tagPing   = 7<<3 | 2
	tagPush   = 14<<3 | 2 // the phone's APNs token (RFC 0052, step 10)
	// A request is field 17: its tag is the varint 0x8a 0x01 (a field over 15 takes two bytes).
	tagRequest  = 0x8a
	tagRequest2 = 0x01
	// A sign-in is field 20: the varint 0xa2 0x01.
	tagSignIn  = 0xa2
	tagSignIn2 = 0x01
)

// Variables so a test can shorten them.
var (
	phoneHelloTimeout = 10 * time.Second // the phone's hello after it opens the stream
	phoneIdleTimeout  = 90 * time.Second // the longest the phone may send nothing (it pings every 30s)
	phoneWriteTimeout = 10 * time.Second // one frame's write: a half-open peer never takes it
)

// newPhoneRate is one stream's limiter: the node's cellLimit (connrate.go) over a single slot,
// perSecond charges a second with burst of them at once. One goroutine owns it, so the slot is
// never contended.
func newPhoneRate(perSecond, burst int, slots ...int) *cellLimit {
	i := time.Second / time.Duration(perSecond)
	n := 1
	if len(slots) > 0 {
		n = slots[0]
	}
	return newCellLimit(i, i*time.Duration(burst), n)
}

// phoneRateSlots sizes the hub's per-phone limiter: keys share slots by a seeded hash, so it is
// fixed whatever peers there are (at most phoneMaxPeers paired).
const phoneRateSlots = 256

// requestAllowed charges one request to the phone's budget, shared by all its streams.
func (h *PhoneHub) requestAllowed(peer string) bool {
	return h.reqRate.allow(h.reqRate.str(peer), int64(time.Since(h.reqRate.start)))
}

// phoneAdmit is one stream's admission: a live member of any role the log gives (client or
// higher; the roles only narrow what a peer may reserve). Wrap asks it three or four times per frame (BenchmarkPhoneFrameRead). A yes holds
// while the node's policy is the same one and for phoneAdmitTTL at most, so a revoke through a
// new policy ends the stream at once and a member's expiry within a second. Both goroutines of
// a stream ask, so the verdict is one immutable value behind an atomic pointer. A no is not kept.
type phoneAdmit struct {
	nd    *Node
	start time.Time // the monotonic base of until
	last  atomic.Pointer[phoneVerdict]
}

type phoneVerdict struct {
	p     *Policy
	until int64 // ns since start
}

const phoneAdmitTTL = time.Second

func (a *phoneAdmit) allowed(id peer.ID) bool {
	p, now := a.nd.g.policy.Load(), int64(time.Since(a.start))
	if v := a.last.Load(); v != nil && v.p == p && now < v.until {
		return true
	}
	if !p.Allowed(id) || !p.liveMember(id, time.Now()) {
		return false
	}
	a.last.Store(&phoneVerdict{p: p, until: now + int64(phoneAdmitTTL)})
	return true
}

// servePhone runs one phone's stream for hub: admit, hello, then the frame loop until the
// phone or the gateway ends it. Every refusal is a reset, before any item line is sent.
func (nd *Node) servePhone(hub *PhoneHub, st network.Stream) {
	if !nd.hold() {
		_ = st.Reset()
		return
	}
	defer nd.wg.Done()
	from := st.Conn().RemotePeer()
	// Admission: see phoneAllowed, asked again on every read and write, so a revoke ends the
	// stream. The hub's paired list is the second gate (Attach).
	admit := &phoneAdmit{nd: nd, start: time.Now()}
	if !admit.allowed(from) {
		_ = st.Reset()
		return
	}
	checked := peerconn.Wrap(st, admit.allowed)

	slot := hub.Open(from.String(), func() { _ = st.Reset() })
	if slot == nil { // not a paired phone, or no place for it
		_ = st.Reset()
		return
	}
	endOpen := func() { hub.Opened(slot) } // idempotent: given back at the first failure, not at the handler's return
	defer endOpen()

	_ = st.SetReadDeadline(time.Now().Add(phoneHelloTimeout))
	first, err := readPhoneFrame(checked, phoneMaxSmall)
	if err != nil {
		endOpen() // dead: its place is free before the reset, not after the handler unwinds
		_ = st.Reset()
		return
	}
	var hello p2pv1.PhoneFrame
	if proto.Unmarshal(first, &hello) != nil || hello.GetHello() == nil || hello.GetHello().GetNetwork() != nd.n.ID {
		endOpen()
		_ = st.Reset()
		return
	}
	limited := st.Conn().Stat().Limited // a relayed path: the same bounds hold (the circuit's own caps are the outer ones)
	c, err := hub.AttachResume(from.String(), nd.g.policy.Load().Name(from), "phone", limited, hello.GetHello().GetResumeSeq(), hello.GetHello().GetEpoch())
	endOpen() // attached or refused: from here Attach's own count bounds it
	if err != nil {
		_ = st.Reset()
		return
	}
	hub.SetLanguage(c, hello.GetHello().GetLanguage())
	defer hub.Detach(c)
	hub.sendChallenge(c) // App Attest, when p2p.phone.attest is not off

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() { // the one writer: frames out, in order, each with a deadline
		var buf []byte // reused: the length and the frame in one write
		for {
			select { // a dropped phone is seen first: a full queue never keeps the writer going
			case <-c.Done():
				_ = st.Reset()
				return
			default:
			}
			select {
			case f := <-c.Frames():
				if len(f) > PhoneMaxFrame {
					_ = st.Reset() // a table that does not fit one frame: the phone redials, the app sees it
					return
				}
				buf = AppendFrame(buf[:0], f)
				_ = st.SetWriteDeadline(time.Now().Add(phoneWriteTimeout))
				_, err := checked.Write(buf)
				c.termTaken(f)
				if err != nil {
					_ = st.Reset()
					return
				}
			case <-c.Done(): // unpaired, or too slow
				_ = st.Reset()
				return
			case <-stop:
				return
			}
		}
	})
	defer func() { close(stop); wg.Wait(); _ = st.Close() }()

	answers, details, frames := newPhoneRate(phoneAnswerRate, phoneAnswerBurst), newPhoneRate(phoneDetailRate, phoneDetailBurst), newPhoneRate(phoneFrameRate, phoneFrameBurst)
	start := time.Now()
	var hdr [4]byte // one for the stream: declared in the loop it escapes through io.ReadFull, an allocation a frame
	for {
		_ = st.SetReadDeadline(time.Now().Add(phoneIdleTimeout))
		if _, err := io.ReadFull(checked, hdr[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(hdr[:])
		if n > PhoneMaxFrame {
			_ = st.Reset() // the length alone says it: nothing of the frame is read
			return
		}
		frame := make([]byte, n) // the hub keeps an answer until the app has it, so each frame is its own slice
		if _, err := io.ReadFull(checked, frame); err != nil {
			return
		}
		now := int64(time.Since(start))
		if !frames.allowOne(now) { // every frame, a ping, a hello or an empty one too, counts
			_ = st.Reset()
			return
		}
		if n == 0 {
			continue
		}
		var want protowire.Number // the one body field the gate admits; HandleFrame refuses any other
		switch frame[0] {
		case tagAnswer:
			want = 5
			if !answers.allowOne(now) {
				_ = st.Reset() // a flood
				return
			}
		case tagRequest:
			want = 17
			if n < 2 || frame[1] != tagRequest2 { // the frame starts with field 17's tag
				_ = st.Reset()
				return
			}
			if !hub.requestAllowed(c.Peer) { // over the phone's flood limit, all its streams together: told, and no queue slot is used
				hub.RefuseRequest(c, frame, phoneReasonRateLimited)
				continue
			}
		case tagSignIn:
			want = 20
			if n > phoneMaxSignIn || n < 2 || frame[1] != tagSignIn2 || !details.allowOne(now) {
				_ = st.Reset()
				return
			}
		case tagPush:
			want = 14
			if n > phoneMaxSmall || !details.allowOne(now) {
				_ = st.Reset()
				return
			}
		case tagAttest:
			want = 16
			if n > phoneMaxAttest || n < 2 || frame[1] != 0x01 || !details.allowOne(now) {
				_ = st.Reset()
				return
			}
		case tagDetail, tagTermOpen, tagTermClose: // the phone's only terminal messages; any other tag, a frame or input, resets
			want = protowire.Number(frame[0] >> 3)
			if n > phoneMaxSmall || !details.allowOne(now) {
				_ = st.Reset()
				return
			}
		case tagPing, tagHello:
			if n > phoneMaxSmall {
				_ = st.Reset()
				return
			}
			continue // a ping keeps the stream awake (the read deadline moved); a second hello says nothing new
		default:
			_ = st.Reset()
			return
		}
		if !hub.HandleFrame(c, frame, want) { // a second body field, or one other than the gate admitted
			_ = st.Reset()
			return
		}
	}
}

// readPhoneFrame reads one length-prefixed frame of at most limit bytes: the framing of
// frame.go, the same as the log files.
func readPhoneFrame(r io.Reader, limit uint32) ([]byte, error) {
	b, err := ReadFrame(r, limit)
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return b, err
}
