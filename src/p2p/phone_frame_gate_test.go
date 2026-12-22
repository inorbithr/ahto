package p2p

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// PhoneFrame's body is a oneof. The stream gates a frame by its first tag (size and rate), so a
// frame that carries a second body field is refused: the stream is reset before any dispatch.

// sendRawFrame writes b as one length-prefixed frame, bytes the session's helpers would not build.
func sendRawFrame(t *testing.T, s *PhoneSession, b []byte) {
	t.Helper()
	if err := writeRawFrame(s, b); err != nil {
		t.Fatal(err)
	}
}

// writeRawFrame is sendRawFrame for a write the node may already have closed the stream on.
func writeRawFrame(s *PhoneSession, b []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.buf = binary.BigEndian.AppendUint32(s.buf[:0], uint32(len(b)))
	s.buf = append(s.buf, b...)
	_ = s.st.SetWriteDeadline(time.Now().Add(phoneWriteTimeout))
	_, err := s.st.Write(s.buf)
	return err
}

func marshalFrame(t *testing.T, f *p2pv1.PhoneFrame) []byte {
	t.Helper()
	b, err := proto.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// drainFrames reads what the stream still delivers until it is quiet or ends.
func drainFrames(s *PhoneSession) []*p2pv1.PhoneFrame {
	var out []*p2pv1.PhoneFrame
	for {
		f, err := recv(s, 700*time.Millisecond)
		if err != nil {
			return out
		}
		out = append(out, f)
	}
}

func detailGetFrame(t *testing.T) []byte {
	return marshalFrame(t, &p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_DetailGet{DetailGet: &p2pv1.PhoneDetailGet{RequestId: "d", ItemId: "a"}}})
}

// A request behind a detail tag is gated as a detail (small, its own rate), so it would skip the
// request budget; the frame is refused and nothing of it reaches the app.
func TestPhoneFrameRequestAfterDetailIsRefused(t *testing.T) {
	r := newPhoneRig(t)
	r.link.WithRequests(true)
	s := r.mustDial(t, 0)
	mustRecv(t, s)
	big := strings.Repeat("x", PhoneMaxRequestText+1) // refused too_large after the gate: charges the budget, takes no slot
	for i := 0; i < 28; i++ {
		f, _ := requestFrame("fl-"+string(rune('A'+i)), big, 0)
		sendRawFrame(t, s, f)
	}
	for limited := false; !limited; { // the budget is spent once the Mac says so
		f, err := recv(s, 5*time.Second)
		if err != nil {
			t.Fatalf("the flood never hit the request budget: %v", err)
		}
		limited = f.GetRequestResult().GetReason() == "rate_limited"
	}
	detail := detailGetFrame(t)
	for i := 0; i < 3; i++ {
		f, _ := requestFrame("sm-"+string(rune('a'+i)), "ls", 0)
		if err := writeRawFrame(s, append(append([]byte{}, detail...), f...)); err != nil {
			if i == 0 {
				t.Fatal(err)
			}
			break // the first such frame already closed the stream, which is checked below
		}
	}
	drainFrames(s)
	for {
		select {
		case ev := <-r.app.events:
			if rq := ev.GetRequestReceived(); rq != nil && strings.HasPrefix(rq.GetAnswerId(), "sm-") {
				t.Errorf("request %s behind a detail tag reached the app", rq.GetAnswerId())
			}
			continue
		default:
		}
		break
	}
	wantReset(t, s, "after a frame with two bodies") // a quiet stream that stays open fails here
}

// An answer behind a request tag is gated as a request; it is refused, not handled as an answer.
func TestPhoneFrameAnswerAfterRequestIsRefused(t *testing.T) {
	r := newPhoneRig(t)
	r.link.WithRequests(true)
	s := r.mustDial(t, 0)
	mustRecv(t, s)
	req, _ := requestFrame("rq-1", "ls", 0)
	ans := marshalFrame(t, &p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Answer{Answer: &p2pv1.PhoneAnswer{ItemId: "no-such-item", AnswerId: "an-1"}}})
	sendRawFrame(t, s, append(append([]byte{}, req...), ans...))
	for _, f := range drainFrames(s) {
		if ar := f.GetResult(); ar != nil {
			t.Errorf("a frame gated as a request was handled as an answer: %v", ar)
		}
		if rr := f.GetRequestResult(); rr != nil {
			t.Errorf("a frame with two bodies got a request result: %v", rr)
		}
	}
}

// A frame whose only body is a sign-in is admitted by its own gate and answered.
func TestPhoneFrameSignInAlone(t *testing.T) {
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	mustRecv(t, s)
	sendRawFrame(t, s, marshalFrame(t, &p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_SignIn{SignIn: &p2pv1.PhoneSignIn{State: "st", Code: "cd", CompletionKey: []byte("k")}}}))
	for {
		f, err := recv(s, 5*time.Second)
		if err != nil {
			t.Fatalf("no sign-in result: %v", err)
		}
		if res := f.GetSignInResult(); res != nil {
			if res.GetOk() || res.GetReason() != "provider_not_enabled" {
				t.Fatalf("sign-in result = %v, want provider_not_enabled", res)
			}
			return
		}
	}
}

// A sign-in over its cap, or one with a second body behind it, is refused like any other frame.
func TestPhoneFrameSignInTwoBodiesIsRefused(t *testing.T) {
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	mustRecv(t, s)
	signIn := marshalFrame(t, &p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_SignIn{SignIn: &p2pv1.PhoneSignIn{State: "st"}}})
	sendRawFrame(t, s, append(append([]byte{}, signIn...), detailGetFrame(t)...))
	for _, f := range drainFrames(s) {
		if f.GetSignInResult() != nil || f.GetDetail() != nil {
			t.Errorf("a frame with two bodies was dispatched: %v", f)
		}
	}
}

// Every single-body frame a session helper sends is still admitted and dispatched.
func TestPhoneFrameSingleBodyHelpersStillWork(t *testing.T) {
	r := newPhoneRig(t)
	r.link.WithRequests(true)
	s := r.mustDial(t, 0)
	mustRecv(t, s)
	want := func(name string, pick func(*p2pv1.PhoneFrame) bool) {
		t.Helper()
		for {
			f, err := recv(s, 5*time.Second)
			if err != nil {
				t.Fatalf("%s: no reply: %v", name, err)
			}
			if pick(f) {
				return
			}
		}
	}
	if err := s.SendAttest(&p2pv1.PhoneAttest{KeyId: make([]byte, 32), Attestation: []byte("obj")}); err != nil { // no reply when attest is off
		t.Fatal(err)
	}
	if err := s.SendPushToken(&p2pv1.PhonePushToken{Token: []byte("tok"), Environment: "development"}); err != nil { // no reply
		t.Fatal(err)
	}
	if err := s.SendAnswer(&p2pv1.PhoneAnswer{ItemId: "no-such-item", AnswerId: "an-1"}); err != nil {
		t.Fatal(err)
	}
	want("answer", func(f *p2pv1.PhoneFrame) bool { return f.GetResult().GetAnswerId() == "an-1" })
	_, req := requestFrame("rq-1", "ls", 0)
	if err := s.SendRequest(req); err != nil {
		t.Fatal(err)
	}
	for got := false; !got; { // the app settles a request, so what is seen here is the app's event
		select {
		case ev := <-r.app.events:
			got = ev.GetRequestReceived().GetAnswerId() == "rq-1"
		case <-time.After(5 * time.Second):
			t.Fatal("request: the app was not told")
		}
	}
	if err := s.GetDetail("d-1", "a"); err != nil {
		t.Fatal(err)
	}
	for dg := (*p2pv1.DetailRequested)(nil); dg == nil; { // the detail goes through the app
		select {
		case ev := <-r.app.events:
			dg = ev.GetDetailRequested()
			if dg != nil {
				if err := r.hub.PublishDetail(&p2pv1.PublishDetailRequest{RequestId: dg.RequestId, ItemId: "a", Result: &p2pv1.PublishDetailRequest_Detail{Detail: &p2pv1.PhoneDetail{ItemId: "a", Canonical: []byte("x")}}}); err != nil {
					t.Fatal(err)
				}
			}
		case <-time.After(5 * time.Second):
			t.Fatal("detail: the app was not told")
		}
	}
	want("detail", func(f *p2pv1.PhoneFrame) bool { return f.GetDetail().GetRequestId() == "d-1" })
}

// BenchmarkPhoneHandleFrame is HandleFrame's own pass over a one-body frame, per body kind it
// admits without touching the app: a detail_get for an unknown item (a refusal queued) and a
// push token (a store).
func BenchmarkPhoneHandleFrame(b *testing.B) {
	h := NewPhoneHub("acme", "gw")
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{PairedPeers: []string{"phone"}, Upserts: []*p2pv1.PhoneItem{item("a")}}); err != nil {
		b.Fatal(err)
	}
	c, err := h.Attach("phone", "phone", "ios", false, 0)
	if err != nil {
		b.Fatal(err)
	}
	frame, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_DetailGet{DetailGet: &p2pv1.PhoneDetailGet{RequestId: "d", ItemId: "nope"}}})
	b.SetBytes(int64(len(frame)))
	b.ReportAllocs()
	for b.Loop() {
		h.HandleFrame(c, frame, 3)
		for len(c.out) > 0 {
			<-c.out
		}
	}
}
