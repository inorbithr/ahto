package p2p

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// Shared read-only terminals on the paired phone (RFC 0052, step 9). The app shares tabs
// (PublishShares); a paired phone opens one (TerminalOpen), the app is told (TerminalRequested)
// and pushes frames (PushTerminalFrame), which the hub forwards to that one phone. Nothing
// flows the other way: the phone's only terminal messages are open and close. The hub keeps
// no output: a frame is the slice handed to the phone's writer, one batch queued at a time per
// request, so a slow phone ends its request (SLOW) instead of growing a buffer. Nothing here
// logs: a title or output is the person's data.
const (
	PhoneMaxShares        = 32       // shared terminals in the list
	PhoneMaxTermData      = 16 << 10 // output bytes in one frame
	phoneMaxTermsPerPhone = 2        // open requests for one phone
	phoneMaxTermsPerNet   = 8        // open requests on the network
	phoneTermRate         = 64 << 10 // bytes per second per request, direct
	phoneTermRateRelayed  = 16 << 10 // and over a relay
	phoneTermInFlight     = 2        // terminal frames queued for one phone's writer
	phoneMaxTitle         = 60       // characters of a shared terminal's title

	tagTermOpen  = 9<<3 | 2  // PhoneFrame.terminal_open, phone to gateway
	tagTermClose = 10<<3 | 2 // PhoneFrame.terminal_close, phone to gateway
	tagTermFrame = 12<<3 | 2 // PhoneFrame.terminal_frame, gateway to phone
)

// emptyTerminalsFrame is sent when nothing is shared or the publisher is gone.
var emptyTerminalsFrame = phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Terminals{Terminals: &p2pv1.PhoneTerminals{}}})

// termReq is one phone's open request on one shared terminal, or on one view (phoneviews.go).
type termReq struct {
	id, terminal string // the hub's own request id, and the terminal's or the view's
	view         bool
	phoneID      string // the request id the phone gave a view: its parts carry it
	conn         *PhoneConn
	next         uint64    // the seq after the last frame forwarded
	tokens       int64     // bytes the rate allows now
	rate         int64     // bytes per second, also the bucket size
	at           time.Time // when tokens was last topped up
}

// take spends n bytes of the request's allowance, topped up for the time since the last frame.
func (r *termReq) take(now time.Time, n int) bool {
	if d := now.Sub(r.at); d > 0 {
		d = min(d, time.Second) // the bucket holds one second; a longer gap would overflow d*rate
		r.tokens = min(r.rate, r.tokens+int64(d)*r.rate/int64(time.Second))
		r.at = now
	}
	if int64(n) > r.tokens {
		return false
	}
	r.tokens -= int64(n)
	return true
}

// offerTerm queues a terminal frame or a view's part. Output is counted until the phone's writer has taken it. A
// frame that ends a request is not: a refusal must not take the place of another terminal's output.
func (c *PhoneConn) offerTerm(frame []byte) bool {
	q, n := c.queued(frame)
	q.Add(n)
	if c.offer(frame) {
		return true
	}
	q.Add(-n)
	return false
}

// termTaken is called by the writer after it wrote f: its output is no longer queued.
func (c *PhoneConn) termTaken(f []byte) {
	if len(f) > 1 && (f[0] == tagTermFrame || f[0] == tagViewPart && f[1] == tagView2) {
		q, n := c.queued(f)
		q.Add(-n)
	}
}

// queued is the count an encoded terminal frame or view part belongs to, and what it adds to it.
func (c *PhoneConn) queued(frame []byte) (*atomic.Int32, int32) {
	if frame[0] == tagTermFrame {
		return &c.termQueued, termOutput(frame, 8) // TerminalFrame.end
	}
	return &c.viewQueued, termOutput(frame, 5) // PhoneViewPart.end
}

// termOutput is 1 for an encoded frame that goes on, 0 for one that ends its request: it has the
// field end. It steps over the fields and decodes none.
func termOutput(frame []byte, end protowire.Number) int32 {
	_, _, n := protowire.ConsumeTag(frame)
	b, _ := protowire.ConsumeBytes(frame[max(n, 0):])
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if num == end { // a value it does not have is not on the wire
			return 0
		}
		if n < 0 {
			break
		}
		m := protowire.ConsumeFieldValue(num, typ, b[n:])
		if m < 0 {
			break
		}
		b = b[n+m:]
	}
	return 1
}

// encodeTermFrame is the PhoneFrame holding f, built in one allocation: the field's tag and
// length, then f marshalled in place. The data bytes are copied once, into this buffer.
func encodeTermFrame(f *p2pv1.TerminalFrame) []byte {
	n := proto.Size(f)
	b := make([]byte, 0, 1+protowire.SizeVarint(uint64(n))+n)
	b = protowire.AppendTag(b, 12, protowire.BytesType)
	b = protowire.AppendVarint(b, uint64(n))
	b, _ = proto.MarshalOptions{UseCachedSize: true}.MarshalAppend(b, f)
	return b
}

func newRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (h *PhoneHub) expired(t *p2pv1.PhoneTerminal, now time.Time) bool {
	return t.GetExpiresMs() != 0 && now.UnixMilli() >= t.GetExpiresMs()
}

// endReq removes a request and says so to the phone (an end frame) and to the app
// (TerminalReleased or ViewReleased) as asked. Under h.mu.
func (h *PhoneHub) endReq(r *termReq, end p2pv1.TerminalEnd, toPhone, toApp bool) {
	delete(h.reqs, r.id)
	if toPhone {
		if r.view {
			r.conn.endView(r.terminal, r.phoneID, r.next, end)
		} else {
			r.conn.offerTerm(encodeTermFrame(&p2pv1.TerminalFrame{TerminalId: r.terminal, RequestId: r.id, Seq: r.next, End: end}))
		}
	}
	switch {
	case !toApp:
	case r.view:
		h.event(&p2pv1.WatchLinkResponse{Event: &p2pv1.WatchLinkResponse_ViewReleased{ViewReleased: &p2pv1.ViewReleased{RequestId: r.id, End: end}}})
	default:
		h.event(&p2pv1.WatchLinkResponse{Event: &p2pv1.WatchLinkResponse_TerminalReleased{TerminalReleased: &p2pv1.TerminalReleased{RequestId: r.id, End: end}}})
	}
}

// endTerminalReqs ends every request that matches. Under h.mu.
func (h *PhoneHub) endTerminalReqs(match func(*termReq) bool, end p2pv1.TerminalEnd, toPhone, toApp bool) {
	for _, r := range h.reqs { // at most phoneMaxTermsPerNet and phoneMaxViewsPerNet; deleting while ranging is allowed
		if match(r) {
			h.endReq(r, end, toPhone, toApp)
		}
	}
}

// endConnReqs ends a dropped phone's requests: it is gone, so only the app is told.
func (h *PhoneHub) endConnReqs(c *PhoneConn, end p2pv1.TerminalEnd) {
	if len(h.reqs) > 0 {
		h.endTerminalReqs(func(r *termReq) bool { return r.conn == c }, end, false, true)
	}
}

// isTerminal matches the requests on shared terminals.
func isTerminal(r *termReq) bool { return !r.view }

// clearShares ends the shared list and every request on it with STOPPED: the publisher is gone, so
// each phone is sent an empty list and an end frame and nobody is told in the app. Under h.mu.
func (h *PhoneHub) clearShares() {
	h.endTerminalReqs(isTerminal, p2pv1.TerminalEnd_TERMINAL_END_STOPPED, true, false)
	clear(h.shared)
	h.set(&h.shares, emptyTerminalsFrame, false)
}

// setTerminals switches p2p.phone.terminals. Going off takes the list back and ends every open
// terminal with DISABLED, at the phone and the app.
func (h *PhoneHub) setTerminals(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.terminals.Swap(on) || on {
		return
	}
	h.endTerminalReqs(isTerminal, p2pv1.TerminalEnd_TERMINAL_END_DISABLED, true, true)
	h.clearShares()
}

// PublishShares replaces the shared list with terminals and sends it to every phone. A
// request for a terminal that is no longer shared ends with UNSHARED, at the phone and the app.
func (h *PhoneHub) PublishShares(terminals []*p2pv1.PhoneTerminal) error {
	if len(terminals) > PhoneMaxShares {
		return status.Errorf(codes.ResourceExhausted, "at most %d shared terminals", PhoneMaxShares)
	}
	for i, t := range terminals {
		phoneText(&t.Title) // before the cap: a run of bad bytes is one character
		switch {
		case !utf8.ValidString(t.GetTerminalId()) || !utf8.ValidString(t.GetAgentId()):
			return status.Errorf(codes.InvalidArgument, "terminal %d: an id is valid UTF-8", i)
		case t.GetTerminalId() == "" || len(t.GetTerminalId()) > phoneMaxID:
			return status.Errorf(codes.InvalidArgument, "terminal %d: an id is 1 to %d bytes", i, phoneMaxID)
		case len(t.GetAgentId()) > phoneMaxID:
			return status.Errorf(codes.InvalidArgument, "terminal %d: agent_id is at most %d bytes", i, phoneMaxID)
		case t.GetExpiresMs() < 0:
			return status.Errorf(codes.InvalidArgument, "terminal %d: expires_ms is not negative", i)
		case tooLong(t.GetTitle(), phoneMaxTitle):
			return status.Errorf(codes.InvalidArgument, "terminal %d: title is at most %d characters", i, phoneMaxTitle)
		}
		for j := range i { // at most 32 rows
			if terminals[j].GetTerminalId() == t.GetTerminalId() {
				return status.Errorf(codes.InvalidArgument, "terminal %d: its id is listed twice", i)
			}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.terminals.Load() {
		return status.Error(codes.FailedPrecondition, "terminals are off on this gateway (p2p.phone.terminals)")
	}
	if h.watch == nil {
		return status.Error(codes.FailedPrecondition, "no app is watching the phone link")
	}
	frame := emptyTerminalsFrame
	if len(terminals) > 0 {
		frame = phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Terminals{Terminals: &p2pv1.PhoneTerminals{Terminals: terminals, PublisherPeerId: h.gateway}}})
		if len(frame) > PhoneMaxFrame {
			return status.Errorf(codes.ResourceExhausted, "the list would not fit one %d byte frame", PhoneMaxFrame)
		}
	}
	clear(h.shared)
	for _, t := range terminals {
		h.shared[t.GetTerminalId()] = t
	}
	h.endTerminalReqs(func(r *termReq) bool { return !r.view && h.shared[r.terminal] == nil }, p2pv1.TerminalEnd_TERMINAL_END_UNSHARED, true, true)
	h.set(&h.shares, frame, len(terminals) > 0)
	return nil
}

// terminalOpen takes a phone's TerminalOpen. Every refusal is an end frame with its own reason
// (the terminal id is the phone's own, there is no request yet) and nothing for the app: the
// phone learns only why it may not watch.
func (h *PhoneHub) terminalOpen(c *PhoneConn, b []byte, now time.Time) {
	var req p2pv1.TerminalOpen
	if proto.Unmarshal(b, &req) != nil || len(req.TerminalId) > phoneMaxID {
		return
	}
	if end := h.refuseOpen(c, req.TerminalId, now); end != p2pv1.TerminalEnd_TERMINAL_END_UNSPECIFIED {
		c.offerTerm(encodeTermFrame(&p2pv1.TerminalFrame{TerminalId: req.TerminalId, End: end}))
		return
	}
	r := &termReq{id: newRequestID(), terminal: req.TerminalId, conn: c, rate: phoneTermRate, at: now}
	if c.Relayed {
		r.rate = phoneTermRateRelayed
	}
	r.tokens = r.rate
	if !h.event(&p2pv1.WatchLinkResponse{Event: &p2pv1.WatchLinkResponse_TerminalRequested{TerminalRequested: &p2pv1.TerminalRequested{
		RequestId: r.id, TerminalId: r.terminal, FromPeer: c.Peer, Name: c.Name}}}) {
		c.offerTerm(encodeTermFrame(&p2pv1.TerminalFrame{TerminalId: req.TerminalId, End: p2pv1.TerminalEnd_TERMINAL_END_STOPPED}))
		return
	}
	h.reqs[r.id] = r
}

// refuseOpen is the reason a phone may not open terminal now, or UNSPECIFIED when it may.
func (h *PhoneHub) refuseOpen(c *PhoneConn, terminal string, now time.Time) p2pv1.TerminalEnd {
	if !h.own.gets(c.Peer) {
		return p2pv1.TerminalEnd_TERMINAL_END_NOT_OWN_PHONE
	}
	t := h.shared[terminal]
	own, all := 0, 0
	for _, r := range h.reqs {
		if r.view {
			continue
		}
		all++
		if r.conn.Peer != c.Peer { // per phone, not per connection: a redial holds two
			continue
		}
		if r.terminal == terminal {
			return p2pv1.TerminalEnd_TERMINAL_END_ALREADY_OPEN
		}
		own++
	}
	switch {
	case !h.terminals.Load():
		return p2pv1.TerminalEnd_TERMINAL_END_DISABLED
	case h.watch == nil: // no app is publishing
		return p2pv1.TerminalEnd_TERMINAL_END_STOPPED
	case t == nil:
		return p2pv1.TerminalEnd_TERMINAL_END_UNSHARED
	case h.expired(t, now):
		return p2pv1.TerminalEnd_TERMINAL_END_EXPIRED
	case own >= phoneMaxTermsPerPhone:
		return p2pv1.TerminalEnd_TERMINAL_END_PHONE_LIMIT
	case all >= phoneMaxTermsPerNet:
		return p2pv1.TerminalEnd_TERMINAL_END_NETWORK_LIMIT
	}
	return p2pv1.TerminalEnd_TERMINAL_END_UNSPECIFIED
}

// terminalClose ends a request the phone opened. A request of another phone is not touched.
func (h *PhoneHub) terminalClose(c *PhoneConn, b []byte) {
	var req p2pv1.TerminalClose
	if proto.Unmarshal(b, &req) != nil {
		return
	}
	if r := h.reqs[req.RequestId]; r != nil && r.conn == c && !r.view {
		h.endReq(r, p2pv1.TerminalEnd_TERMINAL_END_CLOSED, false, true)
	}
}

// PushTerminalFrame forwards one frame of a shared terminal to the phone its request belongs
// to. accepted is false, with the reason, when the request is gone or ended by this call
// (unshared, too slow); a frame that matches no live request of that terminal is dropped and
// counted. The frame is the app's: it is read, never changed or kept.
func (h *PhoneHub) PushTerminalFrame(terminal string, f *p2pv1.TerminalFrame) (bool, p2pv1.TerminalEnd, error) {
	switch {
	case f == nil || f.RequestId == "" || len(f.RequestId) > phoneMaxID:
		return false, 0, status.Error(codes.InvalidArgument, "request_id is required")
	case f.TerminalId != terminal:
		return false, 0, status.Error(codes.InvalidArgument, "terminal_id differs from the frame's")
	case len(f.Data) > PhoneMaxTermData:
		return false, 0, status.Errorf(codes.InvalidArgument, "data is at most %d bytes", PhoneMaxTermData)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.terminals.Load() {
		return false, 0, status.Error(codes.FailedPrecondition, "terminals are off on this gateway (p2p.phone.terminals)")
	}
	if h.watch == nil {
		return false, 0, status.Error(codes.FailedPrecondition, "no app is watching the phone link")
	}
	r := h.reqs[f.RequestId]
	if r == nil || r.view || r.terminal != terminal {
		h.termDropped.Add(1)
		return false, p2pv1.TerminalEnd_TERMINAL_END_CLOSED, nil
	}
	now := h.now()
	if t := h.shared[terminal]; t == nil || h.expired(t, now) {
		h.endReq(r, p2pv1.TerminalEnd_TERMINAL_END_UNSHARED, true, false)
		return false, p2pv1.TerminalEnd_TERMINAL_END_UNSHARED, nil
	}
	ok, end := h.forward(r, now, f.Seq, len(f.Data), f.End, encodeTermFrame(f))
	return ok, end, nil
}

// forward hands one encoded frame of the app, with n bytes of data, to the phone of r, or ends the
// request and says why: the phone is gone, or too slow. end is the app's own, on its last frame.
// Under h.mu.
func (h *PhoneHub) forward(r *termReq, now time.Time, seq uint64, n int, end p2pv1.TerminalEnd, frame []byte) (bool, p2pv1.TerminalEnd) {
	if _, ok := h.conns[r.conn]; !ok { // dropped phones end their requests; this is the guard
		h.endReq(r, p2pv1.TerminalEnd_TERMINAL_END_REVOKED, false, false)
		return false, p2pv1.TerminalEnd_TERMINAL_END_REVOKED
	}
	if end != p2pv1.TerminalEnd_TERMINAL_END_UNSPECIFIED { // the app's last frame
		delete(h.reqs, r.id)
		r.conn.offerTerm(frame)
		return true, 0
	}
	q, _ := r.conn.queued(frame)
	if q.Load() >= phoneTermInFlight || !r.take(now, n) || !r.conn.offerTerm(frame) {
		h.endReq(r, p2pv1.TerminalEnd_TERMINAL_END_SLOW, true, true)
		return false, p2pv1.TerminalEnd_TERMINAL_END_SLOW
	}
	r.next = seq + 1
	return true, 0
}

// TerminalDropped is how many frames matched no live request. It is a count, never content.
func (h *PhoneHub) TerminalDropped() uint64 { return h.termDropped.Load() }

// Terminals is how many terminals are shared and how many requests are open: for tests and probes.
func (h *PhoneHub) Terminals() (shared, open int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.reqs {
		if !r.view {
			open++
		}
	}
	return len(h.shared), open
}

// PublishShares keeps the shared list and sends it to the paired phones.
func (s *PhoneLink) PublishShares(_ context.Context, req *p2pv1.PublishSharesRequest) (*p2pv1.PublishSharesResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	if err := h.PublishShares(req.GetTerminals()); err != nil {
		return nil, err
	}
	return &p2pv1.PublishSharesResponse{}, nil
}

// PushTerminalFrame forwards one frame to the phone that opened the request.
func (s *PhoneLink) PushTerminalFrame(_ context.Context, req *p2pv1.PushTerminalFrameRequest) (*p2pv1.PushTerminalFrameResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	ok, end, err := h.PushTerminalFrame(req.GetTerminalId(), req.GetFrame())
	if err != nil {
		return nil, err
	}
	return &p2pv1.PushTerminalFrameResponse{Accepted: ok, Ended: end}, nil
}

// WithTerminals sets whether shared terminals are served (p2p.phone.terminals) and returns the
// service. Off, PublishShares and PushTerminalFrame answer FAILED_PRECONDITION and a phone's
// TerminalOpen is answered UNSHARED.
func (s *PhoneLink) WithTerminals(on bool) *PhoneLink {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.terminals = on
	for _, h := range *s.hubs.Load() {
		h.setTerminals(on)
	}
	return s
}
