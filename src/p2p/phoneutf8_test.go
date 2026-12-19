package p2p

import (
	"testing"

	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// bad holds the bytes 0xff 0xfe, which are not UTF-8; a text field holding them must reach the
// phone as one U+FFFD in their place, not drop the frame (#1897).
const (
	bad   = "x\xff\xfey"
	fixed = "x\uFFFDy"
)

func TestPhoneOutgoingStringsAreValidUTF8(t *testing.T) {
	t.Run("items", func(t *testing.T) {
		h, c, _ := requestHub(t, true)
		it := item("b")
		it.Kind, it.Level, it.Project, it.Tab, it.Title, it.Line = bad, bad, bad, bad, bad, bad
		it.DeadlineAction, it.Machine, it.Agent = bad, bad, bad
		it.Answers = []*p2pv1.PhoneAnswerOption{{Code: bad, Label: bad}}
		publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"phone"}, Upserts: []*p2pv1.PhoneItem{it}})
		got := phoneFrameOf(t, c).GetItems().GetUpserts()[0]
		for name, s := range map[string]string{"kind": got.Kind, "level": got.Level, "project": got.Project, "tab": got.Tab,
			"title": got.Title, "line": got.Line, "deadline_action": got.DeadlineAction, "machine": got.Machine, "agent": got.Agent,
			"answer code": got.Answers[0].Code, "answer label": got.Answers[0].Label} {
			if s != fixed {
				t.Errorf("%s = %q, want %q", name, s, fixed)
			}
		}
	})
	t.Run("items id is refused", func(t *testing.T) {
		h, _, _ := requestHub(t, true)
		if _, err := h.Publish(&p2pv1.PublishItemsRequest{Upserts: []*p2pv1.PhoneItem{{Id: bad}}}); err == nil {
			t.Fatal("an item id that is not UTF-8 was taken")
		}
	})
	t.Run("detail", func(t *testing.T) {
		h, c, _ := requestHub(t, true)
		h.mu.Lock()
		h.details["r"] = pendingDetail{conn: c, phoneID: "p"}
		h.mu.Unlock()
		err := h.PublishDetail(&p2pv1.PublishDetailRequest{RequestId: "r", Result: &p2pv1.PublishDetailRequest_Detail{
			Detail: &p2pv1.PhoneDetail{ItemId: "a", Hash: bad, Canonical: []byte(`{"id":"a"}`)}}})
		if err != nil {
			t.Fatal(err)
		}
		if got := phoneFrameOf(t, c).GetDetail().GetDetail().GetHash(); got != fixed {
			t.Fatalf("hash = %q, want %q", got, fixed)
		}
	})
	t.Run("agents", func(t *testing.T) {
		h, c, _ := requestHub(t, true)
		a := &p2pv1.PhoneAgent{Id: "t1", Name: bad, Machine: bad, Harness: bad, Project: bad, Model: bad, State: p2pv1.AgentState_AGENT_STATE_WORKING}
		if err := h.PublishAgents([]*p2pv1.PhoneAgent{a}); err != nil {
			t.Fatal(err)
		}
		got := phoneFrameOf(t, c).GetAgents().GetAgents()[0]
		for name, s := range map[string]string{"name": got.Name, "machine": got.Machine, "harness": got.Harness, "project": got.Project, "model": got.Model} {
			if s != fixed {
				t.Errorf("%s = %q, want %q", name, s, fixed)
			}
		}
	})
	t.Run("status", func(t *testing.T) {
		h, c, _ := requestHub(t, true)
		if err := h.PublishStatus(&p2pv1.PhoneStatus{State: "working", Line: bad}); err != nil {
			t.Fatal(err)
		}
		if got := phoneFrameOf(t, c).GetStatus().GetStatus().GetLine(); got != fixed {
			t.Fatalf("line = %q, want %q", got, fixed)
		}
	})
	t.Run("terminal title", func(t *testing.T) {
		h, c, _ := requestHub(t, true)
		h.terminals.Store(true)
		if err := h.PublishShares([]*p2pv1.PhoneTerminal{{TerminalId: "t1", Title: bad}}); err != nil {
			t.Fatal(err)
		}
		if got := phoneFrameOf(t, c).GetTerminals().GetTerminals()[0].GetTitle(); got != fixed {
			t.Fatalf("title = %q, want %q", got, fixed)
		}
	})
	t.Run("offers", func(t *testing.T) {
		h, c, _ := requestHub(t, true)
		if err := h.PublishOffers(&p2pv1.PhoneOffers{Tools: []*p2pv1.PhoneOffer{{Id: "t", Label: bad}}}); err != nil {
			t.Fatal(err)
		}
		if got := phoneFrameOf(t, c).GetOffers().GetTools()[0].GetLabel(); got != fixed {
			t.Fatalf("label = %q, want %q", got, fixed)
		}
	})
	t.Run("results", func(t *testing.T) {
		var f p2pv1.PhoneFrame
		b := requestResultFrame("i", stDone, bad, bad)
		if b == nil || proto.Unmarshal(b, &f) != nil {
			t.Fatal("the request result frame was dropped")
		}
		if r := f.GetRequestResult(); r.GetReason() != fixed || r.GetDetail() != fixed {
			t.Fatalf("request result = %v", r)
		}
		b = resultFrame("i", p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_REFUSED, bad)
		if b == nil || proto.Unmarshal(b, &f) != nil || f.GetResult().GetReason() != fixed {
			t.Fatalf("answer result frame = %x", b)
		}
	})
}

// BenchmarkPhoneText is the clean on a valid string (the hot path: every row of every publish).
func BenchmarkPhoneText(b *testing.B) {
	s := "Run the tests in ./src/p2p, then the build"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		phoneText(&s)
	}
}
