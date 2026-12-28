package p2p

import (
	"io"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// The phone link goes off and on while its network runs on. Off ends the phone's stream, a
// stream still in its hello and the app's WatchLink, and the node no longer speaks the phone
// protocol. On, the app publishes again and the phone is let in, and only then.
func TestPhoneLinkOffAndOnWhileTheNetworkRuns(t *testing.T) {
	r := newPhoneRig(t)
	nodes := []*Node{r.relay}
	speaks := func() bool {
		for _, p := range r.relay.h.Mux().Protocols() {
			if p == Proto("acme", PhoneProtoName) {
				return true
			}
		}
		return false
	}
	for range 3 {
		phone := r.mustDial(t, 0)
		half := r.openBare(t, r.kid, peer.AddrInfo{ID: r.relay.ID(), Addrs: r.relay.h.Addrs()})
		old := r.hub

		r.link.Setup(PhoneSetup{Off: PhoneNetworkingOff}, nodes)
		wantReset(t, phone, "off")
		_ = half.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadAll(half); err != nil && isTimeout(err) {
			t.Fatal("a stream in its hello stayed open")
		}
		select {
		case err := <-r.app.done:
			if protocol.Reason(err) != ReasonNodeRestarted {
				t.Fatalf("the app's stream ended with %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the app's stream stayed open")
		}
		if _, err := r.link.hub("acme"); protocol.Reason(err) != protocol.ReasonNetworkingOff {
			t.Fatalf("off answers %v", err)
		}
		if speaks() || r.relay.phoneHub.Load() != nil || len(r.link.signIns) != 0 {
			t.Fatal("the node still serves phones")
		}
		if s, err := r.dial(t, r.kid, 0); err == nil {
			_ = s.Close()
			t.Fatal("a phone was let in while the link is off")
		}
		// What still holds the old hub gets nowhere with it.
		if old.Open(r.kid.ID().String(), func() {}) != nil {
			t.Fatal("the ended hub opened a stream")
		}
		if err := old.Watch(t.Context(), func(*p2pv1.WatchLinkResponse) error { return nil }); protocol.Reason(err) != ReasonNodeRestarted {
			t.Fatalf("the ended hub took an app: %v", err)
		}

		r.link.Setup(PhoneSetup{Agents: true}, nodes)
		if r.hub = r.link.Hub("acme"); r.hub == nil || r.hub == old || !speaks() {
			t.Fatal("on made no new hub")
		}
		if s, err := r.dial(t, r.kid, 0); err == nil { // the app names the paired phones; it has not yet
			_ = s.Close()
			t.Fatal("a phone was let in before the app paired it")
		}
		r.app = watchApp(t, r.hub)
		r.publish(t, item("a"))
	}
}

// Agents and terminals go off live: the phone's list and status are taken back, an open
// terminal ends with DISABLED at both ends, and a publish after it is refused.
func TestPhoneSwitchesGoOffLive(t *testing.T) {
	r := newTermRig(t)
	s := newPhoneLink(r.h).WithAgents(true).WithTerminals(true)
	if err := r.h.PublishAgents([]*p2pv1.PhoneAgent{{Id: "a", State: p2pv1.AgentState_AGENT_STATE_WORKING}}); err != nil {
		t.Fatal(err)
	}
	if n := len(phoneFrameOf(t, r.phone).GetAgents().GetAgents()); n != 1 {
		t.Fatalf("%d agents", n)
	}
	r.share(t, "t1")
	termOf(t, r.phone)
	r.opened(t, r.phone, "t1")

	s.WithAgents(false)
	if f := phoneFrameOf(t, r.phone); f.GetAgents() == nil || len(f.GetAgents().GetAgents()) != 0 || r.h.Agents() != 0 {
		t.Fatalf("agents off = %v", f)
	}
	if err := r.h.PublishAgents(nil); err == nil {
		t.Fatal("a publish with agents off")
	}
	s.WithTerminals(false)
	wantEnd(t, termOf(t, r.phone), endDisabled)
	if ev := r.app.next(t); ev.GetTerminalReleased().GetEnd() != endDisabled {
		t.Fatalf("the app got %v", ev)
	}
	if shared, open := r.h.Terminals(); shared != 0 || open != 0 {
		t.Fatalf("%d shared, %d open", shared, open)
	}
}
