package p2p

import (
	"bytes"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/testwait"
)

const (
	endUnshared = p2pv1.TerminalEnd_TERMINAL_END_UNSHARED
	endExpired  = p2pv1.TerminalEnd_TERMINAL_END_EXPIRED
	endDisabled = p2pv1.TerminalEnd_TERMINAL_END_DISABLED
	endPhoneCap = p2pv1.TerminalEnd_TERMINAL_END_PHONE_LIMIT
	endNetCap   = p2pv1.TerminalEnd_TERMINAL_END_NETWORK_LIMIT
	endAlready  = p2pv1.TerminalEnd_TERMINAL_END_ALREADY_OPEN
	endClosed   = p2pv1.TerminalEnd_TERMINAL_END_CLOSED
	endStopped  = p2pv1.TerminalEnd_TERMINAL_END_STOPPED
	endSlow     = p2pv1.TerminalEnd_TERMINAL_END_SLOW
	endRevoked  = p2pv1.TerminalEnd_TERMINAL_END_REVOKED
)

// termRig is a hub with terminals on, one paired phone attached (its hello and table drained)
// and an app watching.
type termRig struct {
	h     *PhoneHub
	app   *fakeApp
	phone *PhoneConn
}

func newTermRig(t *testing.T, peers ...string) *termRig {
	t.Helper()
	if len(peers) == 0 {
		peers = []string{"phone"}
	}
	h := NewPhoneHub("acme", "gw")
	h.terminals.Store(true)
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: peers})
	r := &termRig{h: h, app: watchApp(t, h)}
	r.phone = r.attach(t, peers[0])
	return r
}

func (r *termRig) attach(t *testing.T, peer string) *PhoneConn {
	t.Helper()
	c := mustAttach(t, r.h, peer)
	phoneFrameOf(t, c) // hello
	phoneFrameOf(t, c) // the table
	r.app.next(t)      // peer connected
	return c
}

// termOf reads the next frame for the phone as its writer would, so the in-flight count falls.
func termOf(t *testing.T, c *PhoneConn) *p2pv1.PhoneFrame {
	t.Helper()
	select {
	case b := <-c.Frames():
		c.termTaken(b)
		var f p2pv1.PhoneFrame
		if err := proto.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		return &f
	case <-time.After(5 * time.Second):
		t.Fatal("the phone got no frame")
		return nil
	}
}

func (r *termRig) share(t *testing.T, ids ...string) {
	t.Helper()
	var ts []*p2pv1.PhoneTerminal
	for _, id := range ids {
		ts = append(ts, &p2pv1.PhoneTerminal{TerminalId: id, Title: "tab " + id, AgentId: "agent-" + id})
	}
	if err := r.h.PublishShares(ts); err != nil {
		t.Fatal(err)
	}
}

func (r *termRig) open(c *PhoneConn, id string) {
	b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_TerminalOpen{TerminalOpen: &p2pv1.TerminalOpen{TerminalId: id}}})
	r.h.HandleFrame(c, b, 0)
}

func (r *termRig) closeReq(c *PhoneConn, req string) {
	b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_TerminalClose{TerminalClose: &p2pv1.TerminalClose{RequestId: req}}})
	r.h.HandleFrame(c, b, 0)
}

// opened has the phone open id and returns the request id the app was told.
func (r *termRig) opened(t *testing.T, c *PhoneConn, id string) string {
	t.Helper()
	r.open(c, id)
	ev := r.app.next(t).GetTerminalRequested()
	if ev == nil || ev.TerminalId != id || ev.FromPeer != c.Peer || ev.RequestId == "" {
		t.Fatalf("event = %v", ev)
	}
	return ev.RequestId
}

func termPush(h *PhoneHub, req, term string, seq uint64, data string) (bool, p2pv1.TerminalEnd, error) {
	return h.PushTerminalFrame(term, &p2pv1.TerminalFrame{TerminalId: term, RequestId: req, Seq: seq, Data: []byte(data), Snapshot: seq == 0, Cols: 80, Rows: 24})
}

func mustTermPush(t *testing.T, h *PhoneHub, req, term string, seq uint64, data string) {
	t.Helper()
	ok, end, err := termPush(h, req, term, seq, data)
	if err != nil || !ok {
		t.Fatalf("push %d: accepted %v, end %v, err %v", seq, ok, end, err)
	}
}

func wantEnd(t *testing.T, f *p2pv1.PhoneFrame, end p2pv1.TerminalEnd) *p2pv1.TerminalFrame {
	t.Helper()
	tf := f.GetTerminalFrame()
	if tf == nil || tf.End != end {
		t.Fatalf("frame = %v, want an end %v", f, end)
	}
	return tf
}

func noEvent(t *testing.T, a *fakeApp) {
	t.Helper()
	select {
	case ev := <-a.events:
		t.Fatalf("the app heard %v", ev)
	case <-time.After(20 * time.Millisecond):
	}
}

// The app's word on typing reaches the phone as it was said: yes, no, or nothing at all, which
// is not a no (an app from before the field).
func TestPhoneTerminalsSayWhetherThePhoneMayType(t *testing.T) {
	r := newTermRig(t)
	if err := r.h.PublishShares([]*p2pv1.PhoneTerminal{{TerminalId: "yes", MayType: new(true)}, {TerminalId: "no", MayType: new(false)}, {TerminalId: "unsaid"}}); err != nil {
		t.Fatal(err)
	}
	l := termOf(t, r.phone).GetTerminals().GetTerminals()
	if len(l) != 3 || l[0].MayType == nil || !*l[0].MayType || l[1].MayType == nil || *l[1].MayType || l[2].MayType != nil {
		t.Errorf("the phone got %v", l)
	}
}

// RFC 0052 step 9: the whole path. Off by default; a shared tab opens, streams in order and
// closes; the app is told who watches and when it ends.
func TestPhoneTerminalsOpenStreamClose(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1")
	if l := termOf(t, r.phone).GetTerminals(); len(l.Terminals) != 1 || l.Terminals[0].TerminalId != "t1" || l.PublisherPeerId != "gw" {
		t.Fatalf("list = %v", l)
	}
	req := r.opened(t, r.phone, "t1")
	if len(req) != 32 {
		t.Fatalf("request id %q is not 128 bits of hex", req)
	}
	mustTermPush(t, r.h, req, "t1", 0, "screen")
	mustTermPush(t, r.h, req, "t1", 1, "more")
	a, b := termOf(t, r.phone).GetTerminalFrame(), termOf(t, r.phone).GetTerminalFrame()
	if !a.Snapshot || a.Seq != 0 || string(a.Data) != "screen" || a.Cols != 80 || a.RequestId != req || b.Seq != 1 || b.Snapshot || string(b.Data) != "more" {
		t.Fatalf("frames = %v %v", a, b)
	}
	r.closeReq(r.phone, req)
	if rel := r.app.next(t).GetTerminalReleased(); rel.GetRequestId() != req || rel.End != endClosed {
		t.Fatalf("released = %v", rel)
	}
	if ok, _, _ := termPush(r.h, req, "t1", 2, "late"); ok {
		t.Fatal("a closed request took a frame")
	}
	if sh, open := r.h.Terminals(); sh != 1 || open != 0 {
		t.Fatalf("shared %d open %d", sh, open)
	}
}

func TestPhoneTerminalsOffByDefault(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"phone"}})
	app := watchApp(t, h)
	c := mustAttach(t, h, "phone")
	phoneFrameOf(t, c)
	phoneFrameOf(t, c)
	app.next(t)
	if err := h.PublishShares([]*p2pv1.PhoneTerminal{{TerminalId: "t"}}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("PublishShares: %v", err)
	}
	if _, _, err := termPush(h, "r", "t", 0, "x"); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("PushTerminalFrame: %v", err)
	}
	b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_TerminalOpen{TerminalOpen: &p2pv1.TerminalOpen{TerminalId: "t"}}})
	h.HandleFrame(c, b, 0)
	wantEnd(t, termOf(t, c), endDisabled)
	noEvent(t, app)
	// The service turns it on for the hubs it has, and for one Follow makes later.
	s := newPhoneLink(h).WithTerminals(true)
	if !h.terminals.Load() || !s.terminals {
		t.Fatal("WithTerminals did not reach the hub")
	}
}

// An unshared terminal's frames never reach the phone, and its open is refused with nothing for the app.
func TestPhoneTerminalsUnsharedNeverReach(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1")
	termOf(t, r.phone) // the list
	r.open(r.phone, "secret")
	wantEnd(t, termOf(t, r.phone), endUnshared)
	noEvent(t, r.app)
	// A frame for a request nobody opened, or for an unshared id, is dropped and counted.
	for _, req := range []string{"guess", newRequestID()} {
		if ok, _, err := termPush(r.h, req, "secret", 0, "x"); ok || err != nil {
			t.Fatalf("a forged request: %v %v", ok, err)
		}
	}
	noFrame(t, r.phone)
	if r.h.TerminalDropped() != 2 {
		t.Fatalf("dropped = %d", r.h.TerminalDropped())
	}
	// A request id bound to one terminal does not carry another's output.
	r.share(t, "t1", "t2", "t3")
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	if ok, _, _ := termPush(r.h, req, "t2", 0, "x"); ok {
		t.Fatal("a request id carried another terminal")
	}
	noFrame(t, r.phone)
}

// Unsharing ends a running stream within one frame, at the phone and the app's side; an old
// request id replayed after a re-share matches nothing.
func TestPhoneTerminalsUnshareEndsAndReplayFails(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1")
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	mustTermPush(t, r.h, req, "t1", 0, "s")
	termOf(t, r.phone)
	r.share(t)
	if l := termOf(t, r.phone); l.GetTerminalFrame().GetEnd() != endUnshared || l.GetTerminalFrame().RequestId != req {
		t.Fatalf("the phone was not told: %v", l)
	}
	if rel := r.app.next(t).GetTerminalReleased(); rel.GetRequestId() != req || rel.End != endUnshared {
		t.Fatalf("released = %v", rel)
	}
	if l := termOf(t, r.phone).GetTerminals(); l == nil || len(l.Terminals) != 0 {
		t.Fatalf("the empty list was not sent")
	}
	r.share(t, "t1")
	termOf(t, r.phone)
	if ok, end, _ := termPush(r.h, req, "t1", 1, "x"); ok || end != endClosed {
		t.Fatalf("a replayed request id was accepted: %v %v", ok, end)
	}
	noFrame(t, r.phone)
	if sh, open := r.h.Terminals(); sh != 1 || open != 0 {
		t.Fatalf("shared %d open %d", sh, open)
	}
}

// The app refusing a listed id reaches the phone as the end frame and frees the request.
func TestPhoneTerminalsAppRefuses(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1")
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	if ok, _, err := r.h.PushTerminalFrame("t1", &p2pv1.TerminalFrame{TerminalId: "t1", RequestId: req, End: endUnshared}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	wantEnd(t, termOf(t, r.phone), endUnshared)
	if _, open := r.h.Terminals(); open != 0 {
		t.Fatal("the request stayed")
	}
}

// The phone has no way to type: a TerminalFrame, a TerminalOpen with junk or any other frame
// it sends reaches nobody. (The stream resets any tag but open and close; see
// TestPhoneStreamResetsBadFrames.)
func TestPhoneTerminalsPhoneCannotWrite(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1")
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	for _, f := range []*p2pv1.PhoneFrame{
		{Body: &p2pv1.PhoneFrame_TerminalFrame{TerminalFrame: &p2pv1.TerminalFrame{TerminalId: "t1", RequestId: req, Seq: 7, Data: []byte("rm -rf /\n")}}},
		{Body: &p2pv1.PhoneFrame_Terminals{Terminals: &p2pv1.PhoneTerminals{Terminals: []*p2pv1.PhoneTerminal{{TerminalId: "evil"}}}}},
	} {
		b, _ := proto.Marshal(f)
		r.h.HandleFrame(r.phone, b, 0)
	}
	noEvent(t, r.app)
	noFrame(t, r.phone)
	if sh, _ := r.h.Terminals(); sh != 1 {
		t.Fatalf("the phone changed the shared list: %d", sh)
	}
	// Close of another phone's request does nothing.
	other := r.attach(t, "phone")
	r.closeReq(other, req)
	noEvent(t, r.app)
	if _, open := r.h.Terminals(); open != 1 {
		t.Fatal("a phone closed another's request")
	}
}

// A slow phone ends its request with SLOW; memory stays flat (at most phoneTermInFlight
// frames queued, then the end frame) and the publisher is never blocked.
func TestPhoneTerminalsSlowPhoneEndsSlow(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1")
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	mustTermPush(t, r.h, req, "t1", 0, "a")
	mustTermPush(t, r.h, req, "t1", 1, "b")
	ok, end, err := termPush(r.h, req, "t1", 2, "c")
	if ok || end != endSlow || err != nil {
		t.Fatalf("the third frame: %v %v %v", ok, end, err)
	}
	if rel := r.app.next(t).GetTerminalReleased(); rel.GetRequestId() != req || rel.End != endSlow {
		t.Fatalf("released = %v", rel)
	}
	if n := len(r.phone.out); n != phoneTermInFlight+1 {
		t.Fatalf("queued %d frames, want the %d in flight and the end", n, phoneTermInFlight)
	}
	if ok, _, _ := termPush(r.h, req, "t1", 3, "d"); ok {
		t.Fatal("an ended request took a frame")
	}
	if len(r.phone.out) != phoneTermInFlight+1 {
		t.Fatal("the queue grew")
	}
	// The phone drains, opens again and starts from a snapshot.
	for range phoneTermInFlight {
		termOf(t, r.phone)
	}
	wantEnd(t, termOf(t, r.phone), endSlow)
	req2 := r.opened(t, r.phone, "t1")
	mustTermPush(t, r.h, req2, "t1", 0, "snap")
}

// A phone that asks for terminals it may not have keeps the one it has: the refusals wait in the
// phone's queue and are not counted as its output.
func TestPhoneTerminalsRefusalsDoNotEndAnother(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1")
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	const refused = phoneTermInFlight + 2
	open, err := proto.Marshal(&p2pv1.TerminalOpen{TerminalId: "gone"})
	if err != nil {
		t.Fatal(err)
	}
	r.h.mu.Lock()
	for range refused {
		r.h.terminalOpen(r.phone, open, r.h.now())
	}
	r.h.mu.Unlock()
	mustTermPush(t, r.h, req, "t1", 0, "a")
	mustTermPush(t, r.h, req, "t1", 1, "b")
	for range refused {
		wantEnd(t, termOf(t, r.phone), p2pv1.TerminalEnd_TERMINAL_END_UNSHARED)
	}
	if n := r.phone.termQueued.Load(); n != phoneTermInFlight {
		t.Fatalf("%d frames counted, want the %d of output", n, phoneTermInFlight)
	}
	termOf(t, r.phone)
	termOf(t, r.phone)
	if n := r.phone.termQueued.Load(); n != 0 {
		t.Fatalf("%d frames counted on an empty queue", n)
	}
}

// The per request rate: 64 KiB/s direct, 16 KiB/s over a relay; a bucket refills with time.
func TestPhoneTerminalsRate(t *testing.T) {
	for _, relayed := range []bool{false, true} {
		t.Run(fmt.Sprint("relayed=", relayed), func(t *testing.T) {
			r := newTermRig(t)
			r.phone.Relayed = relayed
			now := time.Unix(1_700_000_000, 0)
			r.h.now = func() time.Time { return now }
			r.share(t, "t1")
			termOf(t, r.phone)
			req := r.opened(t, r.phone, "t1")
			chunk := string(bytes.Repeat([]byte{'x'}, PhoneMaxTermData))
			sent := 0
			for ; ; sent++ {
				ok, end, _ := termPush(r.h, req, "t1", uint64(sent), chunk)
				if !ok {
					if end != endSlow {
						t.Fatalf("end = %v", end)
					}
					break
				}
				termOf(t, r.phone)
			}
			want := 4
			if relayed {
				want = 1
			}
			if sent != want {
				t.Fatalf("%d frames of 16 KiB in a burst, want %d", sent, want)
			}
		})
	}
	// A refill over time lets a steady stream go on.
	r := newTermRig(t)
	now := time.Unix(1_700_000_000, 0)
	r.h.now = func() time.Time { return now }
	r.share(t, "t1")
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	for i := range 40 {
		now = now.Add(250 * time.Millisecond) // 16 KiB per 250 ms is the direct rate
		mustTermPush(t, r.h, req, "t1", uint64(i), string(make([]byte, PhoneMaxTermData)))
		termOf(t, r.phone)
	}
}

// A second open of the same terminal by the same phone is refused with its own reason and
// the app is not told; another phone, or the same phone after a close, may open it.
func TestPhoneTerminalsAlreadyOpen(t *testing.T) {
	r := newTermRig(t, "p1", "p2")
	other := r.attach(t, "p2")
	r.share(t, "t1")
	termOf(t, r.phone)
	termOf(t, other)
	req := r.opened(t, r.phone, "t1")
	r.open(r.phone, "t1")
	f := termOf(t, r.phone).GetTerminalFrame()
	if f.GetEnd() != endAlready || f.GetTerminalId() != "t1" {
		t.Fatalf("second open: %v", f)
	}
	noEvent(t, r.app)
	r.opened(t, other, "t1") // another phone is not refused
	r.closeReq(r.phone, req)
	r.app.next(t) // released
	r.opened(t, r.phone, "t1")
}

// A phone mid redial holds two connections: its limits count per peer, not per connection.
func TestPhoneTerminalsLimitsPerPeer(t *testing.T) {
	r := newTermRig(t, "p1")
	second := r.attach(t, "p1")
	r.share(t, "t1", "t2", "t3")
	termOf(t, r.phone)
	termOf(t, second)
	r.opened(t, r.phone, "t1")
	r.open(second, "t1") // the same terminal on the other connection
	wantEnd(t, termOf(t, second), endAlready)
	r.opened(t, second, "t2")
	r.open(r.phone, "t3") // a third view for the phone
	wantEnd(t, termOf(t, r.phone), endPhoneCap)
	r.open(second, "t3")
	wantEnd(t, termOf(t, second), endPhoneCap)
	noEvent(t, r.app)
	if _, open := r.h.Terminals(); open != phoneMaxTermsPerPhone {
		t.Fatalf("open = %d", open)
	}
}

// A long idle gap must not overflow the byte bucket (39 h at 64 KiB/s did).
func TestPhoneTerminalsTakeHugeGap(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := &termReq{rate: phoneTermRate, tokens: 0, at: now}
	for _, gap := range []time.Duration{40 * time.Hour, 1000 * time.Hour, 1<<63 - 1} {
		r.tokens, r.at = 0, now
		if !r.take(now.Add(gap), PhoneMaxTermData) || r.tokens != phoneTermRate-PhoneMaxTermData {
			t.Fatalf("gap %v: tokens = %d", gap, r.tokens)
		}
	}
}

// Caps: two views per phone, eight per network; the next ends with its own reason, nothing for the app.
func TestPhoneTerminalsCaps(t *testing.T) {
	peers := []string{"p0", "p1", "p2", "p3", "p4"}
	r := newTermRig(t, peers...)
	phones := []*PhoneConn{r.phone}
	for _, p := range peers[1:] {
		phones = append(phones, r.attach(t, p))
	}
	r.share(t, "t1", "t2", "t3")
	for _, c := range phones {
		termOf(t, c)
	}
	for i := range phoneMaxTermsPerNet {
		r.opened(t, phones[i/phoneMaxTermsPerPhone], []string{"t1", "t2"}[i%phoneMaxTermsPerPhone])
	}
	r.open(phones[4], "t1") // the ninth
	wantEnd(t, termOf(t, phones[4]), endNetCap)
	r.open(phones[0], "t3") // a third for one phone
	wantEnd(t, termOf(t, phones[0]), endPhoneCap)
	noEvent(t, r.app)
	if _, open := r.h.Terminals(); open != phoneMaxTermsPerNet {
		t.Fatalf("open = %d", open)
	}
}

// A second person's phone: it is not on paired_peers, so it cannot attach, gets no list and
// no frame. A phone that is revoked mid stream gets nothing more and the app is told REVOKED.
func TestPhoneTerminalsRevokedPhoneAndSecondPerson(t *testing.T) {
	r := newTermRig(t, "mine", "also")
	mine := r.phone
	also := r.attach(t, "also")
	if _, err := r.h.Attach("theirs", "x", "ios", false, 0); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("an unpinned phone attached: %v", err)
	}
	r.share(t, "t1")
	termOf(t, mine)
	termOf(t, also)
	req := r.opened(t, mine, "t1")
	mustTermPush(t, r.h, req, "t1", 0, "s")
	termOf(t, mine)
	// The app leaves "mine" off paired_peers.
	publish(t, r.h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"also"}})
	if rel := r.app.next(t).GetTerminalReleased(); rel.GetRequestId() != req || rel.End != endRevoked {
		t.Fatalf("released = %v", rel)
	}
	if ok, _, _ := termPush(r.h, req, "t1", 1, "x"); ok {
		t.Fatal("a revoked phone's request took a frame")
	}
	noFrame(t, also)
	if _, open := r.h.Terminals(); open != 0 {
		t.Fatal("the revoked phone's request stayed")
	}
}

// A phone that disconnects frees its requests and the app is told.
func TestPhoneTerminalsDisconnectFrees(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1")
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	r.h.Detach(r.phone)
	if rel := r.app.next(t).GetTerminalReleased(); rel.GetRequestId() != req || rel.End != endClosed {
		t.Fatalf("released = %v", rel)
	}
	if _, open := r.h.Terminals(); open != 0 {
		t.Fatal("the request stayed")
	}
}

// The publisher's stream ending (or a takeover) ends every view with STOPPED, empties the
// list, and later opens and pushes are refused; a phone that connects later gets no list.
func TestPhoneTerminalsPublisherGone(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1", "t2", "t3")
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	r.app.cancel()
	endWatch(t, r.app)
	var stopped, emptied bool // the table is emptied too; the order of frames is the hub's
	for range 2 {
		f := termOf(t, r.phone)
		stopped = stopped || f.GetTerminalFrame().GetEnd() == endStopped
		emptied = emptied || (f.GetTerminals() != nil && len(f.GetTerminals().Terminals) == 0)
	}
	if !stopped || !emptied {
		t.Fatalf("stopped %v, list emptied %v", stopped, emptied)
	}
	if sh, open := r.h.Terminals(); sh != 0 || open != 0 {
		t.Fatalf("shared %d open %d", sh, open)
	}
	if err := r.h.PublishShares(nil); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a publish without a stream: %v", err)
	}
	if _, _, err := termPush(r.h, req, "t1", 1, "x"); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a push without a stream: %v", err)
	}
	r.open(r.phone, "t1")
	wantEnd(t, termOf(t, r.phone), endStopped)
}

func TestPhoneTerminalsTakeoverStopsViews(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1")
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	_ = req
	second := watchApp(t, r.h)
	_ = second
	wantEnd(t, termOf(t, r.phone), endStopped)
	if sh, open := r.h.Terminals(); sh != 0 || open != 0 {
		t.Fatalf("shared %d open %d", sh, open)
	}
}

// A phone that connects later gets the shared list after its hello.
func TestPhoneTerminalsLateGetsList(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1")
	late := mustAttach(t, r.h, "phone")
	if phoneFrameOf(t, late).GetHello() == nil || phoneFrameOf(t, late).GetItems() == nil {
		t.Fatal("hello and items come first")
	}
	if l := phoneFrameOf(t, late).GetTerminals(); len(l.GetTerminals()) != 1 {
		t.Fatalf("list = %v", l)
	}
}

func TestPhoneTerminalsValidation(t *testing.T) {
	r := newTermRig(t)
	many := make([]*p2pv1.PhoneTerminal, PhoneMaxShares+1)
	for i := range many {
		many[i] = &p2pv1.PhoneTerminal{TerminalId: fmt.Sprint("t", i)}
	}
	for name, c := range map[string]struct {
		ts   []*p2pv1.PhoneTerminal
		code codes.Code
	}{
		"33 terminals":    {many, codes.ResourceExhausted},
		"empty id":        {[]*p2pv1.PhoneTerminal{{}}, codes.InvalidArgument},
		"repeated id":     {[]*p2pv1.PhoneTerminal{{TerminalId: "a"}, {TerminalId: "a"}}, codes.InvalidArgument},
		"long title":      {[]*p2pv1.PhoneTerminal{{TerminalId: "a", Title: string(bytes.Repeat([]byte("é"), phoneMaxTitle+1))}}, codes.InvalidArgument},
		"negative expiry": {[]*p2pv1.PhoneTerminal{{TerminalId: "a", ExpiresMs: -1}}, codes.InvalidArgument},
	} {
		if err := r.h.PublishShares(c.ts); status.Code(err) != c.code {
			t.Errorf("%s: %v, want %v", name, err, c.code)
		}
	}
	if err := r.h.PublishShares(many[:PhoneMaxShares]); err != nil {
		t.Fatalf("32 terminals: %v", err)
	}
	r.share(t, "t1")
	termOf(t, r.phone)
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	for name, f := range map[string]*p2pv1.TerminalFrame{
		"no request":    {TerminalId: "t1"},
		"other id":      {TerminalId: "t2", RequestId: req},
		"too much data": {TerminalId: "t1", RequestId: req, Data: make([]byte, PhoneMaxTermData+1)},
	} {
		if _, _, err := r.h.PushTerminalFrame("t1", f); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	mustTermPush(t, r.h, req, "t1", 0, string(make([]byte, PhoneMaxTermData))) // exactly the bound
}

// A share past expires_ms counts as not shared: no new view, and a running one ends.
func TestPhoneTerminalsExpiry(t *testing.T) {
	r := newTermRig(t)
	now := time.UnixMilli(1_700_000_000_000)
	r.h.now = func() time.Time { return now }
	if err := r.h.PublishShares([]*p2pv1.PhoneTerminal{{TerminalId: "t1", ExpiresMs: now.UnixMilli() + 1000}}); err != nil {
		t.Fatal(err)
	}
	termOf(t, r.phone)
	req := r.opened(t, r.phone, "t1")
	mustTermPush(t, r.h, req, "t1", 0, "s")
	termOf(t, r.phone)
	now = now.Add(2 * time.Second)
	if ok, end, _ := termPush(r.h, req, "t1", 1, "x"); ok || end != endUnshared {
		t.Fatalf("expired: %v %v", ok, end)
	}
	wantEnd(t, termOf(t, r.phone), endUnshared)
	r.open(r.phone, "t1")
	wantEnd(t, termOf(t, r.phone), endExpired)
}

// Open and close many times, racing pushes and shares: nothing is left behind and no
// goroutine is started (run with -race).
func TestPhoneTerminalsChurnLeavesNothing(t *testing.T) {
	r := newTermRig(t)
	r.share(t, "t1")
	termOf(t, r.phone)
	go func() { // the phone's writer
		for {
			select {
			case b := <-r.phone.Frames():
				r.phone.termTaken(b)
			case <-r.phone.Done():
				return
			}
		}
	}()
	go func() { // the app drains events
		for {
			select {
			case <-r.app.events:
			case <-t.Context().Done():
				return
			}
		}
	}()
	before := runtime.NumGoroutine()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 300 {
			r.open(r.phone, "t1")
		}
	}()
	go func() {
		defer wg.Done()
		for range 300 {
			r.h.mu.Lock()
			ids := make([]string, 0, len(r.h.reqs))
			for id := range r.h.reqs {
				ids = append(ids, id)
			}
			r.h.mu.Unlock()
			for _, id := range ids {
				_, _, _ = termPush(r.h, id, "t1", 0, "x")
				r.closeReq(r.phone, id)
			}
		}
	}()
	wg.Wait()
	for range 3 {
		r.h.mu.Lock()
		ids := make([]string, 0, 8)
		for id := range r.h.reqs {
			ids = append(ids, id)
		}
		r.h.mu.Unlock()
		for _, id := range ids {
			r.closeReq(r.phone, id)
		}
	}
	if _, open := r.h.Terminals(); open != 0 {
		t.Fatalf("%d requests left", open)
	}
	r.share(t)
	if sh, open := r.h.Terminals(); sh != 0 || open != 0 {
		t.Fatalf("shared %d open %d", sh, open)
	}
	testwait.Eventually(t, "no goroutine was left", func() bool { return runtime.NumGoroutine() <= before })
}

// No output, title or id in an error text or a log line: the errors name a bound, never a value.
func TestPhoneTerminalsErrorsHoldNoContent(t *testing.T) {
	r := newTermRig(t)
	secret := "ssh-prod-db-secret"
	errs := []error{
		r.h.PublishShares([]*p2pv1.PhoneTerminal{{TerminalId: secret, Title: secret, ExpiresMs: -1}}),
		r.h.PublishShares([]*p2pv1.PhoneTerminal{{TerminalId: secret}, {TerminalId: secret}}),
	}
	_, _, e := r.h.PushTerminalFrame(secret, &p2pv1.TerminalFrame{TerminalId: "other", RequestId: secret})
	errs = append(errs, e)
	for _, err := range errs {
		if err == nil || bytes.Contains([]byte(err.Error()), []byte(secret)) {
			t.Fatalf("error %v", err)
		}
	}
}

// Over the real phone stream: the list after the hello, an open, the snapshot and a frame in
// order, a refusal for an unshared id, and a close that the app hears. The phone side has no
// call that sends output or input.
func TestPhoneStreamTerminals(t *testing.T) {
	r := newPhoneRig(t)
	r.link.WithTerminals(true)
	s := r.mustDial(t, 0)
	mustRecv(t, s) // the table
	r.app.next(t)  // peer connected
	if err := r.hub.PublishShares([]*p2pv1.PhoneTerminal{{TerminalId: "t1", Title: "build"}}); err != nil {
		t.Fatal(err)
	}
	if l := mustRecv(t, s).GetTerminals(); len(l.GetTerminals()) != 1 {
		t.Fatalf("list = %v", l)
	}
	if err := s.OpenTerminal("nope"); err != nil {
		t.Fatal(err)
	}
	wantEnd(t, mustRecv(t, s), endUnshared)
	if err := s.OpenTerminal("t1"); err != nil {
		t.Fatal(err)
	}
	ev := r.app.next(t).GetTerminalRequested()
	if ev == nil || ev.TerminalId != "t1" || ev.FromPeer != r.kid.ID().String() {
		t.Fatalf("event = %v", ev)
	}
	// The writer counts a frame out after the phone has it. The refusal above can still count, so
	// the second push waits for the first frame: two in flight are the limit (phoneTermInFlight).
	mustTermPush(t, r.hub, ev.RequestId, "t1", 0, "screen")
	a := mustRecv(t, s).GetTerminalFrame()
	mustTermPush(t, r.hub, ev.RequestId, "t1", 1, "more")
	b := mustRecv(t, s).GetTerminalFrame()
	if !a.Snapshot || string(a.Data) != "screen" || b.Seq != 1 || string(b.Data) != "more" {
		t.Fatalf("frames = %v %v", a, b)
	}
	if err := s.CloseTerminal(ev.RequestId); err != nil {
		t.Fatal(err)
	}
	if rel := r.app.next(t).GetTerminalReleased(); rel.GetRequestId() != ev.RequestId || rel.End != endClosed {
		t.Fatalf("released = %v", rel)
	}
}
