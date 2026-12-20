package p2p

import (
	"errors"
	"io"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"

	"github.com/inorbithr/ahto/src/testwait"
)

func shortProbe(t *testing.T) {
	t.Helper()
	oldEvery, oldTimeout := phonePingEvery, phoneProbeTimeout
	phonePingEvery, phoneProbeTimeout = 50*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { phonePingEvery, phoneProbeTimeout = oldEvery, oldTimeout })
}

// A Mac whose connection stops answering libp2p pings ends the session with ErrPhoneStreamDead
// within the bound, and the connection to it is closed so the next dial is a fresh one.
func TestPhoneSessionUnansweredPingsAreDead(t *testing.T) {
	shortProbe(t)
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	mustRecv(t, s) // the table
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	r.relay.h.SetStreamHandler(protocol.ID(ping.ID), func(st network.Stream) { <-hold }) // takes the ping, never echoes it
	start := time.Now()
	_, err := recv(s, 5*time.Second)
	if !errors.Is(err, ErrPhoneStreamDead) {
		t.Fatalf("Recv error = %v, want ErrPhoneStreamDead", err)
	}
	if d := time.Since(start); d > 2*time.Second { // two misses of 100ms each plus the tick
		t.Fatalf("took %v to notice", d)
	}
	testwait.Eventually(t, "the connection to the Mac is closed", func() bool { return r.kid.h.Network().Connectedness(r.mac.ID) != network.Connected })
}

// The ping rides the phone stream's own connection, not any connection to the Mac: every ping reaches
// the gateway on the address the stream was dialled from, so a half-open stream connection is
// never hidden by a healthy second one.
func TestPhoneSessionProbeUsesTheStreamsConnection(t *testing.T) {
	shortProbe(t)
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	mustRecv(t, s)
	want := s.st.Conn().LocalMultiaddr().String()
	got := make(chan string, 64)
	r.relay.h.SetStreamHandler(protocol.ID(ping.ID), func(st network.Stream) {
		got <- st.Conn().RemoteMultiaddr().String()
		_ = st.Reset()
	})
	select {
	case from := <-got:
		if from != want {
			t.Fatalf("ping came from %s, the stream from %s", from, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no ping reached the gateway")
	}
}

// Away from home the phone's stream runs on a relay circuit, a limited connection: the probe must
// get through it, or every relayed session would be killed within a minute.
func TestPhoneSessionHealthyPeerIsNeverDeadOverRelay(t *testing.T) {
	shortProbe(t)
	m := newRelayMesh(t, nil)
	r := &phoneRig{relayMesh: m, mac: m.circuit(t)}
	r.link = NewPhoneLink([]*Node{m.nat})
	r.hub = r.link.Hub("acme")
	r.app = watchApp(t, r.hub)
	r.publish(t, item("a"))
	testwait.Eventually(t, "nat holds a reservation", m.reserved)
	s := r.mustDial(t, 0)
	if !s.st.Conn().Stat().Limited || !s.Relayed() {
		t.Fatal("the session is not on the relay circuit")
	}
	var err error
	for end := time.Now().Add(800 * time.Millisecond); err == nil && time.Now().Before(end); { // the table's frames, then about 16 probes over the circuit
		_, err = recv(s, 800*time.Millisecond)
	}
	if err != nil && !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("Recv error = %v, want it still blocked", err)
	}
	if s.dead.Load() {
		t.Fatal("a healthy relayed peer was declared dead")
	}
}

// A Mac that does not serve the ping protocol at all (a refusal, not a silence) is dead the same way.
func TestPhoneSessionPingRefusedIsDead(t *testing.T) {
	shortProbe(t)
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	mustRecv(t, s)
	r.relay.h.RemoveStreamHandler(protocol.ID(ping.ID))
	if _, err := recv(s, 5*time.Second); !errors.Is(err, ErrPhoneStreamDead) {
		t.Fatalf("Recv error = %v, want ErrPhoneStreamDead", err)
	}
}

// A healthy Mac, pinged many times over, never ends the session.
func TestPhoneSessionHealthyPeerIsNeverDead(t *testing.T) {
	shortProbe(t)
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	mustRecv(t, s)
	if _, err := recv(s, 800*time.Millisecond); !errors.Is(err, io.ErrNoProgress) { // still waiting, ~16 probes later
		t.Fatalf("Recv error = %v, want it still blocked", err)
	}
	if s.dead.Load() {
		t.Fatal("a healthy peer was declared dead")
	}
}
