package p2p

import (
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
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
)

// Variables so a test can shorten them.
var (
	phoneHelloTimeout = 10 * time.Second // the phone's hello after it opens the stream
	phoneIdleTimeout  = 90 * time.Second // the longest the phone may send nothing (it pings every 30s)
	phoneWriteTimeout = 10 * time.Second // one frame's write: a half-open peer never takes it
)

// phoneRate is a generic cell rate limiter for one stream: tat is when the budget is spent.
// One goroutine owns it, so it takes no lock and no atomic. connRate (connrate.go) is the same
// algorithm over shared atomic slots keyed by IP; its slots are not a per-stream limiter.
type phoneRate struct{ tat, interval, burst int64 }

func newPhoneRate(perSecond, burst int) phoneRate {
	i := int64(time.Second) / int64(perSecond)
	return phoneRate{interval: i, burst: i * int64(burst)}
}

func (r *phoneRate) allow(now int64) bool {
	next := max(r.tat, now) + r.interval
	if next-now > r.burst {
		return false
	}
	r.tat = next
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
	// Admission: a live member of any role the log gives (client or higher; the roles only
	// narrow what a peer may reserve), asked again on every read and write, so a revoke ends
	// the stream. The hub's paired list is the second gate (Attach).
	allowed := func(id peer.ID) bool {
		p := nd.g.policy.Load()
		return p.Allowed(id) && p.liveMember(id, time.Now())
	}
	if !allowed(from) {
		_ = st.Reset()
		return
	}
	checked := peerconn.Wrap(st, allowed)

	_ = st.SetReadDeadline(time.Now().Add(phoneHelloTimeout))
	first, err := readPhoneFrame(checked, phoneMaxSmall)
	if err != nil {
		_ = st.Reset()
		return
	}
	var hello p2pv1.PhoneFrame
	if proto.Unmarshal(first, &hello) != nil || hello.GetHello() == nil || hello.GetHello().GetNetwork() != nd.n.ID {
		_ = st.Reset()
		return
	}
	limited := st.Conn().Stat().Limited // a relayed path: the same bounds hold (the circuit's own caps are the outer ones)
	c, err := hub.AttachResume(from.String(), nd.g.policy.Load().Name(from), "phone", limited, hello.GetHello().GetResumeSeq(), hello.GetHello().GetEpoch())
	if err != nil {
		_ = st.Reset()
		return
	}
	defer hub.Detach(c)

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
				if _, err := checked.Write(buf); err != nil {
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
	for {
		_ = st.SetReadDeadline(time.Now().Add(phoneIdleTimeout))
		var hdr [4]byte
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
		if !frames.allow(now) { // every frame, a ping, a hello or an empty one too, counts
			_ = st.Reset()
			return
		}
		if n == 0 {
			continue
		}
		switch frame[0] {
		case tagAnswer:
			if !answers.allow(now) {
				_ = st.Reset() // a flood
				return
			}
		case tagDetail:
			if n > phoneMaxSmall || !details.allow(now) {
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
		hub.HandleFrame(c, frame)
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
