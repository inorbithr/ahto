package p2p

import (
	"bytes"
	"context"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// Views on the paired phone (RFC 0074): discussions and tasks. The app says what may be opened and
// by which phones (PublishViews); a named phone opens one (PhoneViewOpen), the app is told
// (ViewRequested) and pushes parts (PushViewPart), which the hub forwards to that one phone. An
// open request is a termReq as a shared terminal's is: the same table, rate, queue and ends. To a
// phone that is not named a view does not exist: it gets no list, and the same answer as for an id
// nobody published. The hub keeps no part, and nothing here logs: all of it is the person's data.
const (
	PhoneMaxViews         = 128      // views in the list
	PhoneMaxViewPhones    = 32       // phones the list is for
	PhoneMaxViewData      = 16 << 10 // bytes of data in one part
	phoneMaxViewsPerPhone = 3        // open requests for one phone
	phoneMaxViewsPerNet   = 16       // open requests on the network
	phoneMaxLine          = 160      // characters of a view's last line
	phoneMaxWord          = 32       // bytes of a view's kind and of why_not

	tagViewOpen  = 0xba // PhoneFrame.view_open, field 23, phone to gateway: the first byte of its tag
	tagViewClose = 0xc2 // PhoneFrame.view_close, field 24, phone to gateway
	tagViewPart  = 0xca // PhoneFrame.view_part, field 25, gateway to phone
	tagView2     = 0x01 // the second byte of the three
)

// emptyViewsFrame takes a phone's list back.
var emptyViewsFrame = phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Views{Views: &p2pv1.PhoneViews{}}})

// phoneViews is what the app offers, one value: the encoded list, the ids in it and the phones it
// is for. The zero value offers nothing to nobody.
type phoneViews struct {
	frame  []byte
	ids    map[string]struct{}
	phones map[string]struct{}
}

func (v *phoneViews) named(peer string) bool {
	_, ok := v.phones[peer]
	return ok
}

func (v *phoneViews) offers(id, peer string) bool {
	_, ok := v.ids[id]
	return ok && v.named(peer)
}

// keep drops the phones that are not paired any more, so that one that is paired again under the
// same id is on no list until the app names it.
func (v *phoneViews) keep(paired map[string]struct{}) {
	for p := range v.phones {
		if _, ok := paired[p]; !ok {
			delete(v.phones, p)
		}
	}
}

// setViewList puts next in place of the held list. Requests it does not cover end with end, at the
// phone and, with toApp, at the app. A named phone is sent the list when it is new to it, and one
// that is not named any more an empty one. Under h.mu.
func (h *PhoneHub) setViewList(next phoneViews, end p2pv1.TerminalEnd, toApp bool) {
	old := h.views
	h.views = next
	h.endTerminalReqs(func(r *termReq) bool { return r.view && !next.offers(r.terminal, r.conn.Peer) }, end, true, toApp)
	same := bytes.Equal(old.frame, next.frame)
	for c := range h.conns {
		var frame []byte
		switch was, is := old.named(c.Peer), next.named(c.Peer); {
		case is && (!was || !same):
			frame = next.frame
		case was && !is:
			frame = emptyViewsFrame
		}
		if !c.offer(frame) { // offer skips nil; a phone that cannot keep up redials and gets the last value
			h.drop(c, p2pv1.PhoneState_PHONE_STATE_DISCONNECTED)
		}
	}
}

// clearViews takes the list back and ends every request on a view. Under h.mu.
func (h *PhoneHub) clearViews(end p2pv1.TerminalEnd, toApp bool) {
	h.setViewList(phoneViews{}, end, toApp)
}

// setViews switches p2p.phone.views. Going off takes the list back and ends every open view with
// DISABLED, at the phone and the app.
func (h *PhoneHub) setViews(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.viewsOn.Swap(on) && !on {
		h.clearViews(p2pv1.TerminalEnd_TERMINAL_END_DISABLED, true)
	}
}

// PublishViews replaces the views and the phones they are for, in one step.
func (h *PhoneHub) PublishViews(views []*p2pv1.PhoneView, phones []string) error {
	next, err := h.viewList(views, phones)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.viewsRun(); err != nil {
		return err
	}
	h.setViewList(next, p2pv1.TerminalEnd_TERMINAL_END_UNSHARED, true)
	return nil
}

// viewsRun is why no view can be served now. Under h.mu.
func (h *PhoneHub) viewsRun() error {
	if !h.viewsOn.Load() {
		return status.Error(codes.FailedPrecondition, "views are off on this gateway (p2p.phone.views)")
	}
	if h.watch == nil {
		return status.Error(codes.FailedPrecondition, "no app is watching the phone link")
	}
	return nil
}

// viewList checks what the app offers and encodes it, once for all phones. An error names the row
// and never what is in it.
func (h *PhoneHub) viewList(views []*p2pv1.PhoneView, phones []string) (v phoneViews, err error) {
	if len(views) > PhoneMaxViews || len(phones) > PhoneMaxViewPhones {
		return v, status.Errorf(codes.ResourceExhausted, "at most %d views for %d phones", PhoneMaxViews, PhoneMaxViewPhones)
	}
	id := func(s string) bool { return s != "" && len(s) <= phoneMaxID && utf8.ValidString(s) }
	ids, named := make(map[string]struct{}, len(views)), make(map[string]struct{}, len(phones))
	for i, w := range views {
		if w == nil {
			return v, status.Errorf(codes.InvalidArgument, "view %d is empty", i)
		}
		phoneText(&w.Title) // before the caps: a run of bad bytes is one character
		phoneText(&w.Project)
		phoneText(&w.Line)
		_, twice := ids[w.Id]
		switch {
		case !id(w.Id):
			return v, status.Errorf(codes.InvalidArgument, "view %d: an id is 1 to %d bytes of UTF-8", i, phoneMaxID)
		case twice:
			return v, status.Errorf(codes.InvalidArgument, "view %d: its id is listed twice", i)
		case w.AgentId != "" && !id(w.AgentId):
			return v, status.Errorf(codes.InvalidArgument, "view %d: agent_id is at most %d bytes of UTF-8", i, phoneMaxID)
		case w.Kind == "" || len(w.Kind) > phoneMaxWord || !utf8.ValidString(w.Kind):
			return v, status.Errorf(codes.InvalidArgument, "view %d: kind is 1 to %d bytes of UTF-8", i, phoneMaxWord)
		case len(w.WhyNot) > phoneMaxWord || !utf8.ValidString(w.WhyNot):
			return v, status.Errorf(codes.InvalidArgument, "view %d: why_not is at most %d bytes of UTF-8", i, phoneMaxWord)
		case tooLong(w.Title, phoneMaxTitle) || tooLong(w.Project, phoneMaxTitle):
			return v, status.Errorf(codes.InvalidArgument, "view %d: title and project are at most %d characters", i, phoneMaxTitle)
		case tooLong(w.Line, phoneMaxLine):
			return v, status.Errorf(codes.InvalidArgument, "view %d: line is at most %d characters", i, phoneMaxLine)
		case w.LineMs < 0:
			return v, status.Errorf(codes.InvalidArgument, "view %d: line_ms is not negative", i)
		}
		ids[w.Id] = struct{}{}
	}
	for i, p := range phones {
		if _, twice := named[p]; twice || !id(p) {
			return v, status.Errorf(codes.InvalidArgument, "phone %d: a peer id, listed once", i)
		}
		named[p] = struct{}{}
	}
	if len(ids) == 0 || len(named) == 0 { // nobody, never everybody
		return v, nil
	}
	v = phoneViews{ids: ids, phones: named, frame: phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Views{Views: &p2pv1.PhoneViews{Network: h.network, Views: views}}})}
	if len(v.frame) > PhoneMaxFrame {
		return phoneViews{}, status.Errorf(codes.ResourceExhausted, "the list would not fit one %d byte frame", PhoneMaxFrame)
	}
	return v, nil
}

// viewOpen takes a phone's PhoneViewOpen. A refusal is an end part under the phone's own request
// id and nothing for the app.
func (h *PhoneHub) viewOpen(c *PhoneConn, b []byte, now time.Time) {
	var o p2pv1.PhoneViewOpen
	if proto.Unmarshal(b, &o) != nil || o.RequestId == "" || len(o.RequestId) > phoneMaxID || len(o.ViewId) > phoneMaxID {
		return // nothing to answer to
	}
	if end := h.refuseView(c, &o); end != p2pv1.TerminalEnd_TERMINAL_END_UNSPECIFIED {
		c.endView(o.ViewId, o.RequestId, 0, end)
		return
	}
	r := &termReq{id: newRequestID(), terminal: o.ViewId, view: true, phoneID: o.RequestId, conn: c, rate: phoneTermRate, at: now}
	if c.Relayed {
		r.rate = phoneTermRateRelayed
	}
	r.tokens = r.rate
	if !h.event(&p2pv1.WatchLinkResponse{Event: &p2pv1.WatchLinkResponse_ViewRequested{ViewRequested: &p2pv1.ViewRequested{
		RequestId: r.id, ViewId: o.ViewId, Live: o.Live, Before: o.Before, After: o.After, Item: o.Item, FromPeer: c.Peer, Relayed: c.Relayed}}}) {
		c.endView(o.ViewId, o.RequestId, 0, p2pv1.TerminalEnd_TERMINAL_END_STOPPED)
		return
	}
	h.reqs[r.id] = r
}

// refuseView is the reason a phone may not open a view now, or UNSPECIFIED when it may. A view that
// is not for this phone and one nobody published are the same answer. Under h.mu.
func (h *PhoneHub) refuseView(c *PhoneConn, o *p2pv1.PhoneViewOpen) p2pv1.TerminalEnd {
	for _, r := range h.reqs {
		if r.view && r.conn == c && r.phoneID == o.RequestId { // one id, one answer: the open one ends too, whatever is asked now
			h.endReq(r, p2pv1.TerminalEnd_TERMINAL_END_ALREADY_OPEN, false, true)
			return p2pv1.TerminalEnd_TERMINAL_END_ALREADY_OPEN
		}
	}
	switch {
	case !h.viewsOn.Load():
		return p2pv1.TerminalEnd_TERMINAL_END_DISABLED
	case h.watch == nil:
		return p2pv1.TerminalEnd_TERMINAL_END_STOPPED
	case !h.views.offers(o.ViewId, c.Peer), max(len(o.Before), len(o.After), len(o.Item)) > phoneMaxID:
		return p2pv1.TerminalEnd_TERMINAL_END_UNSHARED
	}
	own, all := 0, 0
	for _, r := range h.reqs {
		if !r.view {
			continue
		}
		all++
		if r.conn.Peer == c.Peer { // per phone, not per connection: a redial holds two
			own++
		}
	}
	switch {
	case own >= phoneMaxViewsPerPhone:
		return p2pv1.TerminalEnd_TERMINAL_END_PHONE_LIMIT
	case all >= phoneMaxViewsPerNet:
		return p2pv1.TerminalEnd_TERMINAL_END_NETWORK_LIMIT
	}
	return p2pv1.TerminalEnd_TERMINAL_END_UNSPECIFIED
}

// viewClose ends a request the phone opened on this stream, by the phone's own id.
func (h *PhoneHub) viewClose(c *PhoneConn, b []byte) {
	var req p2pv1.PhoneViewClose
	if proto.Unmarshal(b, &req) != nil {
		return
	}
	h.endTerminalReqs(func(r *termReq) bool { return r.view && r.conn == c && r.phoneID == req.RequestId }, p2pv1.TerminalEnd_TERMINAL_END_CLOSED, false, true)
}

// endView sends the phone the last part of a request, or the only one of a refused open.
func (c *PhoneConn) endView(view, phoneID string, seq uint64, end p2pv1.TerminalEnd) {
	c.offerTerm(encodeViewPart(&p2pv1.PhoneViewPart{ViewId: view, RequestId: phoneID, Seq: seq, End: end}))
}

// encodeViewPart is the PhoneFrame holding p, built in one allocation as encodeTermFrame is.
func encodeViewPart(p *p2pv1.PhoneViewPart) []byte {
	n := proto.Size(p)
	b := make([]byte, 0, 2+protowire.SizeVarint(uint64(n))+n)
	b = append(b, tagViewPart, tagView2)
	b = protowire.AppendVarint(b, uint64(n))
	b, _ = proto.MarshalOptions{UseCachedSize: true}.MarshalAppend(b, p)
	return b
}

// PushViewPart forwards one part of a view to the phone its request belongs to, under the phone's
// own request id. accepted is false, with the reason, when the request is gone or ended by this
// call (too slow). The part is the app's: it is read, never changed or kept.
func (h *PhoneHub) PushViewPart(view string, p *p2pv1.PhoneViewPart) (bool, p2pv1.TerminalEnd, error) {
	switch {
	case p == nil || p.RequestId == "" || len(p.RequestId) > phoneMaxID:
		return false, 0, status.Error(codes.InvalidArgument, "request_id is required")
	case p.ViewId != view:
		return false, 0, status.Error(codes.InvalidArgument, "view_id differs from the part's")
	case len(p.Data) > PhoneMaxViewData:
		return false, 0, status.Errorf(codes.InvalidArgument, "data is at most %d bytes", PhoneMaxViewData)
	case p.End != p2pv1.TerminalEnd_TERMINAL_END_UNSPECIFIED && len(p.Data) > 0:
		return false, 0, status.Error(codes.InvalidArgument, "the last part carries no data")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.viewsRun(); err != nil {
		return false, 0, err
	}
	r := h.reqs[p.RequestId]
	if r == nil || !r.view || r.terminal != view {
		h.termDropped.Add(1)
		return false, p2pv1.TerminalEnd_TERMINAL_END_CLOSED, nil
	}
	frame := encodeViewPart(&p2pv1.PhoneViewPart{ViewId: view, RequestId: r.phoneID, Seq: p.Seq, Data: p.Data, End: p.End})
	ok, end := h.forward(r, h.now(), p.Seq, len(p.Data), p.End, frame)
	return ok, end, nil
}

// PublishViews keeps the views and sends them to the phones they are for.
func (s *PhoneLink) PublishViews(_ context.Context, req *p2pv1.PublishViewsRequest) (*p2pv1.PublishViewsResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	if err := h.PublishViews(req.GetViews(), req.GetPhones()); err != nil {
		return nil, err
	}
	return &p2pv1.PublishViewsResponse{}, nil
}

// PushViewPart forwards one part to the phone that opened the request.
func (s *PhoneLink) PushViewPart(_ context.Context, req *p2pv1.PushViewPartRequest) (*p2pv1.PushViewPartResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	ok, end, err := h.PushViewPart(req.GetViewId(), req.GetPart())
	if err != nil {
		return nil, err
	}
	return &p2pv1.PushViewPartResponse{Accepted: ok, Ended: end}, nil
}
