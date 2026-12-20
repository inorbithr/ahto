package p2p

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

func signInFrame(t *testing.T, state, code string, key []byte) []byte {
	t.Helper()
	b, err := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_SignIn{SignIn: &p2pv1.PhoneSignIn{State: state, Code: code, CompletionKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A phone's relayed sign-in reaches the function of its network with the state, the code and the
// key, and the phone is told whether it went on. A hub with none, and a frame that does not
// parse, tell the phone it is off or say nothing; the function is never given a frame of
// another network's hub.
func TestPhoneHubSignIn(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a")}, PairedPeers: []string{"p1"}})
	c := mustAttach(t, h, "p1")
	phoneFrameOf(t, c)
	phoneFrameOf(t, c)

	h.HandleFrame(c, signInFrame(t, "s", "c", []byte("k")), 0)
	if r := phoneFrameOf(t, c).GetSignInResult(); r.GetOk() || r.GetReason() != "provider_not_enabled" {
		t.Fatalf("no sign-in on this hub: %v", r)
	}

	var gotState, gotCode string
	var gotKey []byte
	link := newPhoneLink(h)
	link.WithSignIn("acme", func(state, code string, key []byte) string {
		gotState, gotCode, gotKey = state, code, bytes.Clone(key)
		if state == "bad" {
			return "state_unknown"
		}
		return ""
	})
	h.HandleFrame(c, signInFrame(t, "good", "the-code", []byte("the-key")), 0)
	if r := phoneFrameOf(t, c).GetSignInResult(); !r.GetOk() || r.GetReason() != "" {
		t.Fatalf("result = %v", r)
	}
	if gotState != "good" || gotCode != "the-code" || string(gotKey) != "the-key" {
		t.Fatalf("function got %q %q %q", gotState, gotCode, gotKey)
	}
	h.HandleFrame(c, signInFrame(t, "bad", "x", nil), 0)
	if r := phoneFrameOf(t, c).GetSignInResult(); r.GetOk() || r.GetReason() != "state_unknown" {
		t.Fatalf("result = %v", r)
	}

	// A hub the link makes later gets the function of its network; another network gets none.
	link.WithSignIn("acme", nil)
	h.HandleFrame(c, signInFrame(t, "good", "x", nil), 0)
	if r := phoneFrameOf(t, c).GetSignInResult(); r.GetOk() {
		t.Fatalf("a removed function still answered: %v", r)
	}
}
