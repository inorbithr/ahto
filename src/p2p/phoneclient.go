package p2p

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	msmux "github.com/multiformats/go-multistream"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// The phone's side of the phone stream (RFC 0052 step 3). It is plain Go over a libp2p host the
// phone app already runs with its member key: nothing here holds a key, an item or an answer
// past the call that carries it, and it uses the hub's own messages and the framing of frame.go.
// A gomobile wrapper binds PhoneSession's methods; the host is the app's.

var (
	phoneRedialAfter = 9 * time.Minute // a circuit ends at 10
	phonePingEvery   = 30 * time.Second
	// phoneProbeTimeout bounds one libp2p ping to the Mac; phoneProbeMisses in a row end the session (#1915).
	phoneProbeTimeout = 10 * time.Second
)

// phoneProbeMisses is how many libp2p pings in a row may go unanswered before the stream is dead.
const phoneProbeMisses = 2

// ErrPhoneStreamDead ends a PhoneSession whose connection to the Mac stopped answering libp2p
// pings: it may be half open, taking writes and returning nothing. Recv returns it (wrapped), and the
// connection to the Mac is already closed, so the caller's next dial is a fresh one, not a redial on
// the same connection.
var ErrPhoneStreamDead = errors.New("p2p: the phone stream is dead")

// PhoneSession is one open phone stream to a Mac. Recv is for one goroutine; the senders may
// be called from others.
type PhoneSession struct {
	h       host.Host
	network string
	node    peer.AddrInfo
	install string
	opts    DialPhoneOpts // sent again by Redial

	st      network.Stream
	hello   *p2pv1.PhoneHello // the Mac's
	relayed bool
	opened  time.Time

	wmu   sync.Mutex // one writer at a time; buf is its reused frame buffer
	buf   []byte
	mu    sync.Mutex
	seq   uint64 // the last item seq received
	epoch uint64 // the Mac's table epoch from its hello
	chal  []byte // the last App Attest challenge received
	stop  chan struct{}
	once  sync.Once
	ctx   context.Context // ends with Close: the probe's pings stop with the session
	end   context.CancelFunc
	dead  atomic.Bool // the probe gave up on the connection
}

// DialPhone opens the phone stream from h to the Mac node of network and sends the hello.
// resumeSeq is the last item seq the phone holds (0 on a first connect): when it is the Mac's
// current one no table is resent. node's addresses may be direct or a relay circuit
// (<relay>/p2p-circuit/p2p/<mac>): the stream is opened with the limited connection allowance,
// which a direct connection never consults. The Mac's hello is read before it returns.
// DialPhone sends no table epoch, so the Mac always sends the table; DialPhoneResume resumes.
func DialPhone(ctx context.Context, h host.Host, network string, node peer.AddrInfo, installID string, resumeSeq uint64, opts DialPhoneOpts) (*PhoneSession, error) {
	return DialPhoneResume(ctx, h, network, node, installID, resumeSeq, 0, opts)
}

// DialPhoneOpts are the optional fields of the phone's hello: a new one is added here, so the
// dial functions keep their signature.
type DialPhoneOpts struct {
	// Language is the phone's language as a BCP 47 tag ("en", "pt-BR"); empty when the app does not
	// say. The Mac keeps it only when it is a plain tag (see phoneLanguage).
	Language string
}

// errPhoneDial is what leaves a failed dial: libp2p's own errors can carry the Mac's addresses,
// and a phone's log or screen is not the place for them.
var errPhoneDial = errors.New("p2p: the phone stream could not be opened")

// dialErr is errPhoneDial with the cause (a refused protocol, a timeout, an unreachable peer), so
// a phone's log says why; the cause's text goes through sanitizeDial, and errors.Is still finds both.
func dialErr(ctx context.Context, cause error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", errPhoneDial, err)
	}
	if cause == nil {
		return errPhoneDial
	}
	return fmt.Errorf("%w: %w", errPhoneDial, cleanErr{cause})
}

// cleanErr is an error whose text has no address, and which still unwraps to the original.
type cleanErr struct{ err error }

func (e cleanErr) Error() string { return sanitizeDial(e.err.Error()) }
func (e cleanErr) Unwrap() error { return e.err }

// dialAddr matches what libp2p puts in a dial error: a multiaddr, an IPv4 or an IPv6 address
// with or without a port.
var dialAddr = regexp.MustCompile(`/(?:ip4|ip6|ip6zone|dns|dns4|dns6|dnsaddr|tcp|udp|quic|quic-v1|ws|wss|webtransport|p2p-circuit|p2p)/[^\s\]\),;"']*|\[[0-9a-fA-F:.]*:[0-9a-fA-F:.]+\](?::\d+)?|\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b|\b(?:[0-9a-fA-F]{1,4}:){3,}[0-9a-fA-F:]*`)

func sanitizeDial(s string) string { return dialAddr.ReplaceAllString(s, "<addr>") }

// DialPhoneResume is DialPhone for a phone that also holds the Mac's table epoch (Epoch of the
// session it had): with the same epoch and the Mac's own seq no table is resent.
func DialPhoneResume(ctx context.Context, h host.Host, network string, node peer.AddrInfo, installID string, resumeSeq, epoch uint64, opts DialPhoneOpts) (*PhoneSession, error) {
	if len(node.Addrs) > 0 {
		if err := h.Connect(ctx, node); err != nil {
			return nil, dialErr(ctx, err)
		}
	}
	st, err := h.NewStream(phoneStreamCtx(ctx), node.ID, Proto(network, PhoneProtoName))
	if err != nil {
		return nil, dialErr(ctx, err)
	}
	stopReset := context.AfterFunc(ctx, func() { _ = st.Reset() }) // a ctx without a deadline still ends the hello read
	defer stopReset()
	s := &PhoneSession{h: h, network: network, node: node, install: installID, opts: opts, st: st, opened: time.Now(), seq: resumeSeq,
		relayed: st.Conn().Stat().Limited, stop: make(chan struct{})}
	s.ctx, s.end = context.WithCancel(phoneStreamCtx(context.Background()))
	if err := s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Hello{Hello: &p2pv1.PhoneHello{
		Version: phoneHelloVersion, InstallId: installID, Network: network, ResumeSeq: resumeSeq, Epoch: epoch, Language: opts.Language}}}); err != nil {
		_ = st.Reset()
		s.end()
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = st.SetReadDeadline(dl)
	}
	f, err := s.Recv()
	_ = st.SetReadDeadline(time.Time{})
	if err != nil || f.GetHello() == nil {
		_ = st.Reset()
		if err == nil {
			err = errors.New("p2p: the phone stream did not start with a hello")
		}
		return nil, err
	}
	s.hello = f.GetHello()
	s.epoch = s.hello.GetEpoch()
	go s.pinger(phonePingEvery)
	return s, nil
}

// phoneStreamCtx lets the stream cross a relayed connection (network.ErrLimitedConn otherwise).
func phoneStreamCtx(ctx context.Context) context.Context {
	return network.WithAllowLimitedConn(ctx, "ahto phone link")
}

// Hello is the Mac's hello: its peer id (the phone takes the node from the stream, never from
// this) and its clock, for the offset the phone applies to the time it signs.
func (s *PhoneSession) Hello() *p2pv1.PhoneHello { return s.hello }

// Relayed reports whether the stream runs over a relay circuit.
func (s *PhoneSession) Relayed() bool { return s.relayed }

// Seq is the last item seq received: what to pass as resumeSeq to a redial.
func (s *PhoneSession) Seq() uint64 { s.mu.Lock(); defer s.mu.Unlock(); return s.seq }

// Recv reads the next frame from the Mac: items, a detail reply or an answer result. A frame
// over PhoneMaxFrame is an error and the stream is reset.
func (s *PhoneSession) Recv() (*p2pv1.PhoneFrame, error) {
	b, err := ReadFrame(s.st, PhoneMaxFrame)
	if err != nil {
		if s.dead.Load() {
			return nil, fmt.Errorf("%w: %d pings to the Mac in a row got no answer", ErrPhoneStreamDead, phoneProbeMisses)
		}
		if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			_ = s.st.Reset()
		}
		return nil, err
	}
	var f p2pv1.PhoneFrame
	if err := proto.Unmarshal(b, &f); err != nil {
		_ = s.st.Reset()
		return nil, err
	}
	if it := f.GetItems(); it != nil {
		s.mu.Lock()
		s.seq = max(s.seq, it.GetSeq())
		s.mu.Unlock()
	}
	if ch := f.GetAttestChallenge(); ch != nil {
		s.mu.Lock()
		s.chal = ch.GetChallenge()
		s.mu.Unlock()
	}
	return &f, nil
}

// AttestChallenge is the App Attest challenge the Mac sent on this stream (from Recv), nil before
// it arrives or when p2p.phone.attest is off. It is single use: attest once with it.
func (s *PhoneSession) AttestChallenge() []byte { s.mu.Lock(); defer s.mu.Unlock(); return s.chal }

// SendAttest sends the phone's App Attest attestation, made over the challenge and the phone's signing
// key. A key id that is not 32 bytes or an empty or over-long object is an error that sends nothing.
func (s *PhoneSession) SendAttest(a *p2pv1.PhoneAttest) error {
	if len(a.GetKeyId()) != 32 || len(a.GetAttestation()) == 0 || len(a.GetAttestation()) > phoneMaxAttest {
		return errors.New("p2p: an attestation has a 32 byte key id and an object of at most 16 KiB")
	}
	return s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Attest{Attest: a}})
}

// SendAnswer sends one signed answer. A retry after a cut sends the same answer again on the new
// session: the Mac answers a repeat with the stored result and does not tell the app twice.
func (s *PhoneSession) SendAnswer(a *p2pv1.PhoneAnswer) error {
	return s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Answer{Answer: a}})
}

// SendRequest sends one signed request to start work on the Mac (RFC 0052). The result, or the two
// of a queued line, comes from Recv as a PhoneRequestResult with the request's id; a retry after a cut
// sends the same request again on the new session and gets the stored result. The Mac's own state is
// the truth: the result is information for the phone.
func (s *PhoneSession) SendRequest(r *p2pv1.PhoneRequest) error {
	return s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Request{Request: r}})
}

// GetDetail asks for the detail of an item; the reply comes from Recv with the same request id.
func (s *PhoneSession) GetDetail(requestID, itemID string) error {
	return s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_DetailGet{DetailGet: &p2pv1.PhoneDetailGet{RequestId: requestID, ItemId: itemID}}})
}

// SendPushToken sends the phone's APNs device token (RFC 0052, step 10), after the hello. It is
// checked as the Mac checks it (1 to 100 bytes; environment production or development), and a bad
// one is an error that sends nothing. Send it again whenever the token changes: the Mac keeps the last.
func (s *PhoneSession) SendPushToken(t *p2pv1.PhonePushToken) error {
	if !validPushToken(t.GetToken(), t.GetEnvironment()) {
		return errors.New("p2p: a push token is 1 to 100 bytes and its environment production or development")
	}
	return s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_PushToken{PushToken: t}})
}

// OpenTerminal asks to watch a terminal the Mac shared. The answer is a TerminalFrame with the
// snapshot, or one with end UNSHARED, from Recv. A phone has no way to type into one.
func (s *PhoneSession) OpenTerminal(terminalID string) error {
	return s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_TerminalOpen{TerminalOpen: &p2pv1.TerminalOpen{TerminalId: terminalID}}})
}

// CloseTerminal ends a view opened with OpenTerminal, by the request id of its frames.
func (s *PhoneSession) CloseTerminal(requestID string) error {
	return s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_TerminalClose{TerminalClose: &p2pv1.TerminalClose{RequestId: requestID}}})
}

// OpenView asks for a view the Mac offers this phone (RFC 0074). The answer is PhoneViewParts with
// o's request id from Recv, the last with an end. Ask only after a PhoneViews came on this session:
// a gateway from before the views resets the stream.
func (s *PhoneSession) OpenView(o *p2pv1.PhoneViewOpen) error {
	return s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_ViewOpen{ViewOpen: o}})
}

// CloseView ends a request opened with OpenView, by the phone's own request id.
func (s *PhoneSession) CloseView(requestID string) error {
	return s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_ViewClose{ViewClose: &p2pv1.PhoneViewClose{RequestId: requestID}}})
}

func (s *PhoneSession) send(f *p2pv1.PhoneFrame) error {
	b, err := proto.Marshal(f)
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if len(b) > PhoneMaxFrame {
		return fmt.Errorf("p2p: a phone frame of %d bytes is over %d", len(b), PhoneMaxFrame)
	}
	s.buf = binary.BigEndian.AppendUint32(s.buf[:0], uint32(len(b)))
	s.buf = append(s.buf, b...)
	_ = s.st.SetWriteDeadline(time.Now().Add(phoneWriteTimeout))
	_, err = s.st.Write(s.buf)
	return err
}

// pinger keeps the stream awake (the Mac resets one that is silent for the idle timeout) and
// checks the Mac is still there: after the PhonePing it pings the Mac with libp2p's ping protocol,
// which every gateway serves. phoneProbeMisses failures in a row mean the connection is half open
// (#1915): the stream is reset, the connection closed, and Recv returns ErrPhoneStreamDead.
func (s *PhoneSession) pinger(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	misses := 0
	for {
		select {
		case <-t.C:
			// a write that fails (its deadline passed) counts as a miss, like an unanswered ping
			if s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Ping{Ping: &p2pv1.PhonePing{}}}) == nil && s.probe() {
				misses = 0
			} else if misses++; misses >= phoneProbeMisses && s.ctx.Err() == nil {
				s.dead.Store(true)
				_ = s.st.Conn().Close() // the connection the stream ran on, not a healthy second one
				_ = s.st.Reset()
				return
			}
		case <-s.stop:
			return
		}
	}
}

// probe is one libp2p ping round (32 random bytes sent, the same echoed: the wire format of
// go-libp2p's ping protocol, which every gateway serves) within phoneProbeTimeout, on the
// connection the phone stream itself runs on. h.NewStream would pick any connection to the Mac, and a
// fresh one would answer while the stream's own half-open one carried nothing (#1915).
func (s *PhoneSession) probe() bool {
	ctx, cancel := context.WithTimeout(s.ctx, phoneProbeTimeout)
	defer cancel()
	ps, err := s.st.Conn().NewStream(ctx)
	if err != nil {
		return false
	}
	defer func() { _ = ps.Reset() }()
	_ = ps.SetDeadline(time.Now().Add(phoneProbeTimeout))
	if err := msmux.SelectProtoOrFail(ping.ID, ps); err != nil {
		return false
	}
	var out, in [ping.PingSize]byte
	if _, err := rand.Read(out[:]); err != nil {
		return false
	}
	if _, err := ps.Write(out[:]); err != nil {
		return false
	}
	_, err = io.ReadFull(ps, in[:])
	return err == nil && in == out
}

// Epoch is the Mac's table epoch from its hello: what to pass as epoch to a redial with Seq.
func (s *PhoneSession) Epoch() uint64 { return s.epoch }

// DueIn is how long until the phone redials (0 when it is due): the number Due waits for.
func (s *PhoneSession) DueIn() time.Duration { return max(0, phoneRedialAfter-time.Since(s.opened)) }

// Due is a timer that fires 9 minutes after the stream opened: a circuit ends at 10, so the
// phone redials now.
func (s *PhoneSession) Due() <-chan time.Time {
	return time.After(s.DueIn())
}

// Redial opens the next stream to the same Mac with this one's last item seq, before this one
// is closed: make before break. The caller reads the new session's frames, then Closes this one.
func (s *PhoneSession) Redial(ctx context.Context) (*PhoneSession, error) {
	return DialPhoneResume(ctx, s.h, s.network, s.node, s.install, s.Seq(), s.epoch, s.opts)
}

// Close ends the stream.
func (s *PhoneSession) Close() error {
	s.once.Do(func() { close(s.stop); s.end() })
	return s.st.Close()
}
