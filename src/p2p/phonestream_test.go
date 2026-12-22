package p2p

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/internal/peerconn"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/testwait"
)

// phoneRig is the relay mesh used with no relay in the path: m.relay is the Mac (a listening
// member), m.kid the phone (a member with the client role, a client that never listens), m.mem
// another member and m.outsd a stranger pinned in the Mac's bootstrap list. Same network, direct
// connections: nothing here needs the relayed-protocol allowance (step 1).
type phoneRig struct {
	*relayMesh
	link *PhoneLink
	hub  *PhoneHub
	mac  peer.AddrInfo
	app  *fakeApp
}

func ctxTimeout(t *testing.T, d time.Duration) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(t.Context(), d)
}

func newPhoneRig(t *testing.T) *phoneRig {
	t.Helper()
	m := newRelayMesh(t, nil)
	r := &phoneRig{relayMesh: m, mac: peer.AddrInfo{ID: m.relay.ID(), Addrs: m.relay.h.Addrs()}}
	r.link = NewPhoneLink([]*Node{m.relay})
	r.hub = r.link.Hub("acme")
	r.app = watchApp(t, r.hub)
	r.publish(t, item("a"))
	return r
}

func (r *phoneRig) publish(t *testing.T, its ...*p2pv1.PhoneItem) {
	t.Helper()
	publish(t, r.hub, &p2pv1.PublishItemsRequest{PairedPeers: []string{r.kid.ID().String()}, Upserts: its})
}

func (r *phoneRig) dial(t *testing.T, n *Node, resume uint64) (*PhoneSession, error) {
	t.Helper()
	ctx, cancel := ctxTimeout(t, 5*time.Second)
	defer cancel()
	return DialPhone(ctx, n.h, "acme", r.mac, "install-1", resume, DialPhoneOpts{})
}

func (r *phoneRig) mustDial(t *testing.T, resume uint64) *PhoneSession {
	t.Helper()
	s, err := r.dial(t, r.kid, resume)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// recv reads the next frame or fails; err is what a closed or reset stream gives.
func recv(s *PhoneSession, d time.Duration) (*p2pv1.PhoneFrame, error) {
	type res struct {
		f   *p2pv1.PhoneFrame
		err error
	}
	ch := make(chan res, 1)
	go func() { f, err := s.Recv(); ch <- res{f, err} }()
	select {
	case r := <-ch:
		return r.f, r.err
	case <-time.After(d):
		return nil, io.ErrNoProgress
	}
}

func mustRecv(t *testing.T, s *PhoneSession) *p2pv1.PhoneFrame {
	t.Helper()
	f, err := recv(s, 5*time.Second)
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	return f
}

// wantReset waits for the stream to end with an error that is not a timeout of ours.
func wantReset(t *testing.T, s *PhoneSession, why string) {
	t.Helper()
	for range 50 {
		f, err := recv(s, 3*time.Second)
		if errors.Is(err, io.ErrNoProgress) {
			t.Fatalf("%s: the stream stayed open", why)
		}
		if err != nil {
			return
		}
		_ = f
	}
	t.Fatalf("%s: the stream stayed open", why)
}

func TestPhoneStreamEndToEnd(t *testing.T) {
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	if s.Relayed() {
		t.Fatal("a direct connection reports relayed")
	}
	if h := s.Hello(); h.NodePeerId != r.mac.ID.String() || h.Network != "acme" || h.NodeTime == nil {
		t.Fatalf("hello = %v", h)
	}
	if it := mustRecv(t, s).GetItems(); it == nil || !it.Snapshot || len(it.Upserts) != 1 || it.Upserts[0].Id != "a" {
		t.Fatalf("first frame is not the table: %v", it)
	}
	if ev := r.app.next(t).GetPeerChanged(); ev.GetState() != p2pv1.PhoneState_PHONE_STATE_CONNECTED || ev.Relayed {
		t.Fatalf("peer event = %v", ev)
	}

	// An item the hub publishes reaches the phone as the one encoded buffer.
	r.publish(t, item("b"))
	if it := mustRecv(t, s).GetItems(); len(it.Upserts) != 1 || it.Upserts[0].Id != "b" || it.Snapshot {
		t.Fatalf("delta = %v", it)
	}

	// A detail round trip through the app.
	if err := s.GetDetail("r1", "a"); err != nil {
		t.Fatal(err)
	}
	dg := r.app.next(t).GetDetailRequested()
	if dg == nil {
		t.Fatal("the app got no detail request")
	}
	if err := r.hub.PublishDetail(&p2pv1.PublishDetailRequest{RequestId: dg.RequestId, ItemId: "a", Result: &p2pv1.PublishDetailRequest_Detail{Detail: &p2pv1.PhoneDetail{ItemId: "a", Canonical: []byte("x")}}}); err != nil {
		t.Fatal(err)
	}
	if d := mustRecv(t, s).GetDetail(); d == nil || string(d.GetDetail().GetCanonical()) != "x" {
		t.Fatalf("detail = %v", d)
	}

	// A signed answer goes up, the app verifies the bytes it got, and the result comes back.
	key, pub := phoneKey(t)
	signed := []byte(`{"code":"allow_once","item":"a","v":1}`)
	ans := &p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "op1", Signed: signed, Signature: mustSign(t, key, PhoneAnswerDomain, signed), Signer: p2pv1.PhoneSigner_PHONE_SIGNER_P256_RAW}
	if err := s.SendAnswer(ans); err != nil {
		t.Fatal(err)
	}
	got := r.app.next(t).GetAnswerReceived()
	var seen p2pv1.PhoneAnswer
	if got.FromPeer != r.kid.ID().String() || proto.Unmarshal(got.AnswerFrame, &seen) != nil || !VerifyPhoneAnswer(pub, seen.Signed, seen.Signature) {
		t.Fatalf("answer = %v", got)
	}
	if err := r.hub.Resolve(&p2pv1.ResolveAnswerRequest{AnswerId: "op1", FromPeer: got.FromPeer, Status: p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_ACCEPTED}); err != nil {
		t.Fatal(err)
	}
	if res := mustRecv(t, s).GetResult(); res.GetAnswerId() != "op1" || res.GetStatus() != p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_ACCEPTED {
		t.Fatalf("result = %v", res)
	}

	// The same answer again (a retry after a cut): the stored result, the app is not told twice.
	if err := s.SendAnswer(ans); err != nil {
		t.Fatal(err)
	}
	if res := mustRecv(t, s).GetResult(); res.GetAnswerId() != "op1" {
		t.Fatalf("retry result = %v", res)
	}
	select {
	case ev := <-r.app.events:
		t.Fatalf("the app heard the retry: %v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestPhoneStreamRefusesStrangersAndUnpaired(t *testing.T) {
	r := newPhoneRig(t)
	// A peer no log names: connected by the bootstrap pin, refused before any item line.
	if _, err := r.dial(t, r.outsd, 0); err == nil {
		t.Fatal("a stranger opened the phone stream")
	}
	// A live member that is not on the paired list.
	if _, err := r.dial(t, r.mem, 0); err == nil {
		t.Fatal("an unpaired member opened the phone stream")
	}
	if n := len(r.hub.Phones()); n != 0 {
		t.Fatalf("%d phones attached", n)
	}
}

func TestPhoneStreamRevokedMemberStops(t *testing.T) {
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	mustRecv(t, s) // the table
	if _, err := r.relay.Log().Add(r.key, Entry{Action: ActRevoke, Peer: r.kid.ID().String()}); err != nil {
		t.Fatal(err)
	}
	r.relay.changed("")
	wantReset(t, s, "a revoked member")
	testwait.Eventually(t, "the hub dropped the phone", func() bool { return len(r.hub.Phones()) == 0 })
	if _, err := r.dial(t, r.kid, 0); err == nil {
		t.Fatal("a revoked member opened the phone stream again")
	}
}

// rawPhone opens the stream by hand, after a valid hello, to send what the helper never would.
func (r *phoneRig) rawPhone(t *testing.T) (st interface {
	io.ReadWriter
	Reset() error
}) {
	t.Helper()
	ctx, cancel := ctxTimeout(t, 5*time.Second)
	defer cancel()
	s, err := r.kid.h.NewStream(ctx, r.mac.ID, Proto("acme", PhoneProtoName))
	if err != nil {
		t.Fatal(err)
	}
	hello, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Hello{Hello: &p2pv1.PhoneHello{Version: 1, Network: "acme"}}})
	if _, err := s.Write(AppendFrame(nil, hello)); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFrame(s, PhoneMaxFrame); err != nil { // the Mac's hello
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Reset() })
	return s
}

func streamEnded(t *testing.T, st io.Reader) {
	t.Helper()
	done := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, st); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the stream ended with a clean close, not a reset")
		}
	case <-time.After(30 * time.Second): // an event is awaited: the bound only ends a hang, a loaded race run is slow
		t.Fatal("the stream stayed open")
	}
}

func TestPhoneStreamResetsBadFrames(t *testing.T) {
	r := newPhoneRig(t)
	big := binary.BigEndian.AppendUint32(nil, PhoneMaxFrame+1)
	for name, b := range map[string][]byte{
		"over 128 KiB":     big,
		"a ping of 2 KiB":  append(binary.BigEndian.AppendUint32(nil, 2<<10), bytes.Repeat([]byte{tagPing, 0}, 1<<10)...),
		"an unknown field": AppendFrame(nil, []byte{0x42, 0x00}),
		"a terminal frame (input) from the phone": AppendFrame(nil, []byte{tagTermFrame, 0x00}),
		"a flood of answers":                      bytes.Repeat(AppendFrame(nil, mustMarshalAnswer(t)), 60),
	} {
		st := r.rawPhone(t)
		_, _ = st.Write(b)
		streamEnded(t, st)
		testwait.Eventually(t, name+": the hub dropped the phone", func() bool { return len(r.hub.Phones()) == 0 })
	}
	// A frame of exactly 128 KiB is within the cap: read, not reset (an answer over 72 KiB is refused by the hub).
	st := r.rawPhone(t)
	body := append([]byte{tagAnswer, 0xff, 0xff, 0x07}, bytes.Repeat([]byte{0}, PhoneMaxFrame-4)...) // a bytes field that fits the frame
	if _, err := st.Write(append(binary.BigEndian.AppendUint32(nil, PhoneMaxFrame), body...)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if len(r.hub.Phones()) != 1 {
		t.Fatal("a frame of exactly the cap reset the stream")
	}
}

func mustMarshalAnswer(t *testing.T) []byte {
	t.Helper()
	_, f := answerBytes(t, &p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "x", Signed: []byte("s")})
	return f
}

func TestPhoneStreamHalfOpenTimesOut(t *testing.T) {
	oh, oi := phoneHelloTimeout, phoneIdleTimeout
	phoneHelloTimeout, phoneIdleTimeout = 300*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { phoneHelloTimeout, phoneIdleTimeout = oh, oi })
	r := newPhoneRig(t)

	// Opened and never spoken on: no hello in time.
	ctx, cancel := ctxTimeout(t, 5*time.Second)
	defer cancel()
	st, err := r.kid.h.NewStream(ctx, r.mac.ID, Proto("acme", PhoneProtoName))
	if err != nil {
		t.Fatal(err)
	}
	streamEnded(t, st)

	// A session that says nothing (no pings) after its hello is reset at the idle timeout.
	op := phonePingEvery
	phonePingEvery = time.Hour
	t.Cleanup(func() { phonePingEvery = op })
	s := r.mustDial(t, 0)
	mustRecv(t, s)
	wantReset(t, s, "a silent phone")
	testwait.Eventually(t, "the hub dropped it", func() bool { return len(r.hub.Phones()) == 0 })
}

func TestPhoneStreamResumeAndRedial(t *testing.T) {
	r := newPhoneRig(t) // seq 1
	r.publish(t, item("b"))
	seq := r.hub.seq
	s := r.mustDial(t, 0)
	if it := mustRecv(t, s).GetItems(); !it.Snapshot || it.Seq != seq || len(it.Upserts) != 2 {
		t.Fatalf("first connect = %v", it)
	}
	if s.Seq() != seq {
		t.Fatalf("seq = %d", s.Seq())
	}

	// A redial with the seq it has: nothing was missed, no table.
	n := mustRedial(t, s)
	// Two streams of one phone are allowed (make before break), a third is refused.
	if _, err := r.dial(t, r.kid, seq); err == nil {
		t.Fatal("a third stream of one phone was accepted")
	}
	_ = s.Close()
	testwait.Eventually(t, "the old stream drained", func() bool { return len(r.hub.Phones()) == 1 })

	// The first frame the caught-up phone gets is the next delta: the hub queued no table.
	r.publish(t, item("c"))
	if it := mustRecv(t, n).GetItems(); it.Snapshot || it.Upserts[0].Id != "c" {
		t.Fatalf("a caught-up phone got %v", it)
	}
	_ = n.Close()
	testwait.Eventually(t, "detached", func() bool { return len(r.hub.Phones()) == 0 })
	r.publish(t, item("d"))
	m := r.mustDial(t, seq) // behind: the hub holds no deltas, so the table
	if it := mustRecv(t, m).GetItems(); !it.Snapshot || len(it.Upserts) != 4 {
		t.Fatalf("behind = %v", it)
	}

	// Due fires at the redial time.
	old := phoneRedialAfter
	phoneRedialAfter = 50 * time.Millisecond
	t.Cleanup(func() { phoneRedialAfter = old })
	d := r.mustDial(t, r.hub.seq)
	select {
	case <-d.Due():
	case <-time.After(2 * time.Second):
		t.Fatal("Due never fired")
	}
}

func mustRedial(t *testing.T, s *PhoneSession) *PhoneSession {
	t.Helper()
	ctx, cancel := ctxTimeout(t, 5*time.Second)
	defer cancel()
	n, err := s.Redial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

// A network a hot Reload starts gets its hub and its stream handler: Swap follows the list.
func TestPhoneLinkFollowsSwap(t *testing.T) {
	m := newRelayMesh(t, nil)
	link := NewPhoneLink(nil)
	srv := NewServer(nil, NewShares(nil)).WithPhone(link)
	if link.Hub("acme") != nil {
		t.Fatal("a hub for a network that is not running")
	}
	srv.Swap([]*Node{m.relay})
	hub := link.Hub("acme")
	if hub == nil {
		t.Fatal("Swap gave the new network no hub")
	}
	publish(t, hub, &p2pv1.PublishItemsRequest{PairedPeers: []string{m.kid.ID().String()}, Upserts: []*p2pv1.PhoneItem{item("a")}})
	ctx, cancel := ctxTimeout(t, 5*time.Second)
	defer cancel()
	s, err := DialPhone(ctx, m.kid.h, "acme", peer.AddrInfo{ID: m.relay.ID(), Addrs: m.relay.h.Addrs()}, "i", 0, DialPhoneOpts{})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	srv.Swap([]*Node{m.relay}) // the same network again keeps its hub (items and pairing survive)
	if link.Hub("acme") != hub || hub.Items() != 1 {
		t.Fatal("a Swap that keeps the network replaced its hub")
	}
	srv.Swap(nil)
	if link.Hub("acme") != nil {
		t.Fatal("a retired network kept its hub")
	}
}

// The helper and the handler leave no goroutine behind.
func TestPhoneStreamNoLeak(t *testing.T) {
	r := newPhoneRig(t)
	base := settledGoroutines()
	for range 20 {
		s := r.mustDial(t, 0)
		mustRecv(t, s)
		_ = s.Close()
		// The hub drops the closed stream on its own goroutine: the next dial waits for it, or it races the per-peer stream cap.
		testwait.Eventually(t, "stream detached", func() bool { return len(r.hub.Phones()) == 0 })
	}
	testwait.Eventually(t, "phones detached", func() bool { return len(r.hub.Phones()) == 0 })
	testwait.Eventually(t, "goroutines back to baseline", func() bool { return settledGoroutines() <= base+2 })
}

func settledGoroutines() int {
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	return runtime.NumGoroutine()
}

// A soak: one phone redials over and over (make before break, two streams at the overlap) while
// the app publishes items and the phone answers and asks for details, for a few seconds. When it
// is over the goroutines are back to the baseline and the heap is flat after a GC.
func TestPhoneStreamSoak(t *testing.T) {
	if testing.Short() {
		t.Skip("soak")
	}
	r := newPhoneRig(t)
	heap := func() uint64 {
		var ms runtime.MemStats
		runtime.GC()
		runtime.GC()
		runtime.ReadMemStats(&ms)
		return ms.HeapAlloc
	}
	cur := r.mustDial(t, 0)
	mustRecv(t, cur)
	_ = cur.Close()
	testwait.Eventually(t, "idle", func() bool { return len(r.hub.Phones()) == 0 })
	baseG, baseH := settledGoroutines(), heap()

	deadline := time.Now().Add(6 * time.Second)
	frames, cycles := 0, 0
	for i := 0; time.Now().Before(deadline); i++ {
		r.publish(t, item("a"), item("b"))
		cur, err := r.dial(t, r.kid, 0)
		if err != nil {
			t.Fatal(err)
		}
		next, err := cur.Redial(t.Context()) // two streams at once
		if err != nil {
			t.Fatal(err)
		}
		_ = cur.Close()
		for range 3 {
			if err := next.SendAnswer(&p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "op", Signed: []byte("s"), Signature: make([]byte, 64)}); err != nil {
				t.Fatal(err)
			}
			if err := next.GetDetail("r", "a"); err != nil {
				t.Fatal(err)
			}
		}
		for range 3 { // the table or deltas, and the results
			if _, err := recv(next, 150*time.Millisecond); err != nil {
				break
			}
			frames++
		}
		_ = next.Close()
		testwait.Eventually(t, "the cycle's streams drained", func() bool { return len(r.hub.Phones()) == 0 }) // a third stream is refused
		for len(r.app.events) > 0 {
			<-r.app.events
		}
		cycles++
	}
	testwait.Eventually(t, "phones detached", func() bool { return len(r.hub.Phones()) == 0 })
	testwait.Eventually(t, "goroutines back to baseline", func() bool { return settledGoroutines() <= baseG+3 })
	if h := heap(); h > baseH+4<<20 {
		t.Fatalf("heap grew from %d to %d bytes", baseH, h)
	}
	t.Logf("%d connect/redial cycles, %d frames; goroutines %d -> %d, heap %d -> %d KiB", cycles, frames, baseG, settledGoroutines(), baseH>>10, heap()>>10)
}

// Every frame counts against one limit: a flood of pings, hellos or empty frames is cut like a
// flood of answers, and none of them is a way to keep a stream awake without bound.
func TestPhoneStreamFrameFloodReset(t *testing.T) {
	r := newPhoneRig(t)
	ping, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Ping{Ping: &p2pv1.PhonePing{}}})
	for name, f := range map[string][]byte{"ping": ping, "empty": {}} {
		st := r.rawPhone(t)
		_, _ = st.Write(bytes.Repeat(AppendFrame(nil, f), phoneFrameBurst+200))
		streamEnded(t, st)
		testwait.Eventually(t, name+" flood: the hub dropped the phone", func() bool { return len(r.hub.Phones()) == 0 })
	}
	s := r.mustDial(t, 0) // a phone that pings at its own pace is fine
	mustRecv(t, s)
	if err := s.send(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Ping{Ping: &p2pv1.PhonePing{}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(r.hub.Phones()) != 1 {
		t.Fatal("one ping reset the stream")
	}
}

// A redial resumes only under the epoch of the table it holds.
func TestPhoneStreamResumeEpoch(t *testing.T) {
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	mustRecv(t, s) // the table (DialPhone read the hello)
	if s.Epoch() == 0 || s.Epoch() != r.hub.epoch {
		t.Fatalf("session epoch %d, hub %d", s.Epoch(), r.hub.epoch)
	}
	ctx, cancel := ctxTimeout(t, 5*time.Second)
	defer cancel()
	for name, epoch := range map[string]uint64{"same": s.Epoch(), "other": s.Epoch() + 1} {
		n, err := DialPhoneResume(ctx, r.kid.h, "acme", r.mac, "install-1", r.hub.seq, epoch, DialPhoneOpts{})
		if err != nil {
			t.Fatal(err)
		}
		f, err := recv(n, 300*time.Millisecond)
		if gotTable := err == nil && f.GetItems().GetSnapshot(); gotTable != (name == "other") {
			t.Fatalf("%s epoch: table sent = %v", name, gotTable)
		}
		_ = n.Close()
		testwait.Eventually(t, "detached", func() bool { return len(r.hub.Phones()) == 1 })
	}
	if d := s.DueIn(); d <= 0 || d > phoneRedialAfter {
		t.Fatalf("DueIn = %v", d)
	}
}

// A dial whose context ends before the Mac's hello returns, with no address in the error.
func TestPhoneDialCtxEndsHelloAndHidesAddrs(t *testing.T) {
	r := newPhoneRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	dead := peer.AddrInfo{ID: r.mem.ID(), Addrs: r.mac.Addrs} // an id that is not at that address
	_, err := DialPhone(ctx, r.kid.h, "acme", dead, "i", 0, DialPhoneOpts{})
	if err == nil {
		t.Fatal("dialed a wrong peer")
	}
	for _, a := range r.mac.Addrs {
		if strings.Contains(err.Error(), a.String()) {
			t.Fatalf("the error carries an address: %v", err)
		}
	}
}

// The phone's stream crosses a circuit (RFC 0052 step 1): the Mac (nat) is reachable only through
// the relay, the phone dials the circuit address, the hello and the table arrive, and the app is
// told the connection is relayed.
func TestPhoneStreamOverCircuit(t *testing.T) {
	m := newRelayMesh(t, nil)
	r := &phoneRig{relayMesh: m, mac: m.circuit(t)}
	r.link = NewPhoneLink([]*Node{m.nat})
	r.hub = r.link.Hub("acme")
	r.app = watchApp(t, r.hub)
	r.publish(t, item("a"))
	testwait.Eventually(t, "nat holds a reservation", m.reserved)

	s := r.mustDial(t, 0)
	if !s.Relayed() {
		t.Fatal("a circuit connection does not report relayed")
	}
	if it := mustRecv(t, s).GetItems(); it == nil || !it.Snapshot || len(it.Upserts) != 1 {
		t.Fatalf("first frame is not the table: %v", it)
	}
	if ev := r.app.next(t).GetPeerChanged(); ev.GetState() != p2pv1.PhoneState_PHONE_STATE_CONNECTED || !ev.Relayed {
		t.Fatalf("peer event = %v", ev)
	}
	signed := []byte(`{"code":"allow_once","item":"a","v":1}`)
	key, _ := phoneKey(t)
	if err := s.SendAnswer(&p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "op1", Signed: signed, Signature: mustSign(t, key, PhoneAnswerDomain, signed), Signer: p2pv1.PhoneSigner_PHONE_SIGNER_P256_RAW}); err != nil {
		t.Fatal(err)
	}
	if got := r.app.next(t).GetAnswerReceived(); !got.GetRelayed() {
		t.Fatalf("answer over a circuit is not marked relayed: %v", got)
	}
}

// loopStream serves the same bytes forever: the stream under a frame bench. Wrap asks its
// Conn for the remote peer on every read, so Conn is cheap here.
type loopStream struct {
	network.Stream
	conn network.Conn // held as the interface, so Conn() boxes nothing
	buf  []byte
	off  int
}

type idConn struct {
	network.Conn
	id peer.ID
}

func (c idConn) RemotePeer() peer.ID { return c.id }

func (s *loopStream) Conn() network.Conn              { return s.conn }
func (s *loopStream) SetReadDeadline(time.Time) error { return nil }
func (s *loopStream) Read(b []byte) (int, error) {
	n := copy(b, s.buf[s.off:])
	s.off = (s.off + n) % len(s.buf)
	return n, nil
}

// BenchmarkPhoneFrameRead is the gateway's read of one phone frame as servePhone's loop does it,
// short of the hub: the read deadline, the 4-byte length, then a body of its own (the hub keeps an
// answer, so each frame is a new slice), each read asking the admission (phoneAllowed). HandleFrame
// is BenchmarkPhoneAnswerForward; the rate cells are BenchmarkPhoneRate.
func BenchmarkPhoneFrameRead(b *testing.B) {
	key, ca, l := testMeshCA(b)
	self, phone := randomID(b), randomID(b)
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: phone.String(), Name: "phone", Roles: []string{RoleMember, RoleClient}}); err != nil {
		b.Fatal(err)
	}
	nd := &Node{g: &gater{}}
	nd.g.policy.Store(NewPolicy(self, Network{ID: "acme", CA: ca}, l))
	frame := bytes.Repeat([]byte{tagAnswer}, 512)
	st := &loopStream{conn: idConn{id: phone}, buf: AppendFrame(nil, frame)}
	checked := peerconn.Wrap(st, (&phoneAdmit{nd: nd, start: time.Now()}).allowed)
	b.SetBytes(int64(len(frame)))
	b.ReportAllocs()
	b.ResetTimer()
	var hdr [4]byte
	for b.Loop() {
		_ = st.SetReadDeadline(time.Now().Add(phoneIdleTimeout))
		if _, err := io.ReadFull(checked, hdr[:]); err != nil {
			b.Fatal(err)
		}
		body := make([]byte, binary.BigEndian.Uint32(hdr[:]))
		if _, err := io.ReadFull(checked, body); err != nil {
			b.Fatal(err)
		}
	}
}

// openBare opens the phone stream and sends one byte of a hello and no more: the stream sits
// in the hello wait. (libp2p negotiates the protocol lazily, so the handler runs at the first byte.)
func (r *phoneRig) openBare(t *testing.T, n *Node, mac peer.AddrInfo) network.Stream {
	t.Helper()
	st := r.openStream(t, n, mac)
	if _, err := st.Write([]byte{0}); err != nil {
		t.Fatal(err)
	}
	return st
}

func (r *phoneRig) openStream(t *testing.T, n *Node, mac peer.AddrInfo) network.Stream {
	t.Helper()
	ctx, cancel := ctxTimeout(t, 5*time.Second)
	defer cancel()
	if err := n.h.Connect(ctx, mac); err != nil {
		t.Fatal(err)
	}
	st, err := n.h.NewStream(phoneStreamCtx(ctx), mac.ID, Proto("acme", PhoneProtoName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Reset() })
	return st
}

// A paired phone that opens streams and never says hello holds at most phoneMaxPerPeer of them,
// and a redial at the cap is let in at once: the oldest silent stream is ended and its place
// taken, not held to the hello timeout (a half-open stream would hold it that long).
func TestPhoneStreamOpenCapBeforeHello(t *testing.T) {
	r := newPhoneRig(t)
	count := func() int {
		r.hub.mu.Lock()
		defer r.hub.mu.Unlock()
		return len(r.hub.opening[r.kid.ID().String()])
	}
	// One at a time: each handler runs on its own goroutine, so two opened back to back may reach
	// the hub in either order, and "the oldest" would then be the second one opened.
	held := make([]network.Stream, phoneMaxPerPeer)
	for i := range held {
		held[i] = r.openBare(t, r.kid, r.mac)
		testwait.Eventually(t, "the hub counts the stream", func() bool { return count() == i+1 })
	}
	start := time.Now()
	extra := r.openBare(t, r.kid, r.mac) // the redial at the cap
	streamEnded(t, held[0])              // the oldest silent one goes
	if d := time.Since(start); d > phoneHelloTimeout/2 {
		t.Fatalf("the redial waited %v: the old stream held its place to the hello timeout", d)
	}
	testwait.Eventually(t, "the new stream has the place", func() bool { return count() == phoneMaxPerPeer })
	if s, err := r.dial(t, r.kid, 0); err != nil { // and the phone's real dial is let in (it takes the next place)
		t.Fatal(err)
	} else {
		_ = s.Close()
	}
	_ = extra.Reset()
	_ = held[1].Reset()
	testwait.Eventually(t, "every count is released", func() bool {
		r.hub.mu.Lock()
		defer r.hub.mu.Unlock()
		return len(r.hub.opening) == 0 && r.hub.openN == 0
	})
}

// A member that is not a paired phone takes no place before hello: 8 identities worth of silent
// streams (here every unpaired member the mesh has, several streams each) leave the count at
// zero, and the paired phone still attaches.
func TestPhoneStreamNonPairedMemberTakesNoSlot(t *testing.T) {
	r := newPhoneRig(t)
	for range 2 * phoneMaxPerPeer {
		// Reset at once, never held: libp2p may say so while negotiating or at the first read.
		ctx, cancel := ctxTimeout(t, 5*time.Second)
		if err := r.mem.h.Connect(ctx, r.mac); err != nil {
			t.Fatal(err)
		}
		st, err := r.mem.h.NewStream(phoneStreamCtx(ctx), r.mac.ID, Proto("acme", PhoneProtoName))
		cancel()
		if err != nil {
			continue
		}
		_, _ = st.Write([]byte{0})
		streamEnded(t, st)
	}
	r.hub.mu.Lock()
	n := r.hub.openN
	r.hub.mu.Unlock()
	if n != 0 {
		t.Fatalf("an unpaired member holds %d places", n)
	}
	s := r.mustDial(t, 0)
	mustRecv(t, s)
}

// The same at the hub, with 8 unpaired identities hammering Open: none gets a place, and the
// paired phone gets its two.
func TestPhoneHubOpenRefusesUnpaired(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"phone"}, Snapshot: true})
	var wg sync.WaitGroup
	var got atomic.Int32
	for i := range 8 {
		wg.Go(func() {
			for range 64 {
				if h.Open(fmt.Sprint("other-", i), func() {}) != nil {
					got.Add(1)
				}
			}
		})
	}
	wg.Wait()
	if got.Load() != 0 || h.openN != 0 {
		t.Fatalf("unpaired peers took %d places, openN %d", got.Load(), h.openN)
	}
	a, b := h.Open("phone", func() {}), h.Open("phone", func() {})
	if a == nil || b == nil {
		t.Fatal("the paired phone was refused after the hammering")
	}
	var ended atomic.Bool
	c := h.Open("phone", func() { ended.Store(true) }) // at the cap: the oldest (a) is ended, c takes its place
	if c == nil || h.openN != phoneMaxPerPeer || len(h.opening["phone"]) != phoneMaxPerPeer {
		t.Fatalf("redial at the cap: c=%v openN=%d", c, h.openN)
	}
	if ended.Load() {
		t.Fatal("the new stream's own end was called")
	}
	h.Opened(a) // already given up: a no-op
	if h.openN != phoneMaxPerPeer {
		t.Fatalf("a repeat Opened changed the count: %d", h.openN)
	}
	h.Opened(b)
	h.Opened(c)
	if h.openN != 0 || len(h.opening) != 0 {
		t.Fatalf("counts not back to zero: %d, %v", h.openN, h.opening)
	}
}

// The admission's 1 s cache (RFC 0052): a revoke written to the log under the same policy value
// is seen within phoneAdmitTTL, and a revoke that makes a new policy at once.
func TestPhoneAdmitRevokeWithinTTL(t *testing.T) {
	key, ca, l := testMeshCA(t)
	self, phone := randomID(t), randomID(t)
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: phone.String(), Name: "phone", Roles: []string{RoleMember, RoleClient}}); err != nil {
		t.Fatal(err)
	}
	nd := &Node{g: &gater{}}
	nd.g.policy.Store(NewPolicy(self, Network{ID: "acme", CA: ca}, l))
	a := &phoneAdmit{nd: nd, start: time.Now()}
	if !a.allowed(phone) {
		t.Fatal("a live member was refused")
	}
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: phone.String()}); err != nil {
		t.Fatal(err)
	}
	// The same policy value: the cached yes holds, for at most the TTL.
	if !a.allowed(phone) {
		t.Skip("the policy reads the log live: no window to pin")
	}
	a.start = a.start.Add(-2 * phoneAdmitTTL) // the TTL has passed
	if a.allowed(phone) {
		t.Fatal("a revoked member is still admitted after the TTL")
	}
	// A new policy (what the node makes on a log change) ends it with no wait.
	b := &phoneAdmit{nd: nd, start: time.Now()}
	nd.g.policy.Store(NewPolicy(self, Network{ID: "acme", CA: ca}, l))
	if b.allowed(phone) {
		t.Fatal("a revoked member is admitted under a new policy")
	}
}

// The same bound over a circuit: a relayed phone counts like a direct one.
func TestPhoneStreamOpenCapOverCircuit(t *testing.T) {
	m := newRelayMesh(t, nil)
	r := &phoneRig{relayMesh: m, mac: m.circuit(t)}
	r.link = NewPhoneLink([]*Node{m.nat})
	r.hub = r.link.Hub("acme")
	r.app = watchApp(t, r.hub)
	r.publish(t, item("a"))
	testwait.Eventually(t, "nat holds a reservation", m.reserved)
	var held []network.Stream
	for range phoneMaxPerPeer {
		held = append(held, r.openBare(t, r.kid, r.mac))
	}
	testwait.Eventually(t, "the hub counts the relayed streams", func() bool {
		r.hub.mu.Lock()
		defer r.hub.mu.Unlock()
		return len(r.hub.opening[r.kid.ID().String()]) == phoneMaxPerPeer
	})
	r.openBare(t, r.kid, r.mac) // a redial at the cap ends the oldest silent stream (which one is the handlers' order)
	ended := make(chan struct{}, len(held))
	for _, st := range held {
		go func() { _, _ = io.Copy(io.Discard, st); ended <- struct{}{} }()
	}
	select {
	case <-ended:
	case <-time.After(30 * time.Second):
		t.Fatal("no silent stream was ended by the redial at the cap")
	}
}

// The race on the caps: many goroutines at once, and exactly the cap gets in, per phone and in
// all, whether they are counted before hello (Open) or at Attach.
func TestPhoneHubCapsUnderRace(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	const phones = PhoneMaxStreams * 2
	peers := make([]string, phones)
	for i := range peers {
		peers[i] = fmt.Sprint("phone-", i)
	}
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: peers, Snapshot: true})

	race := func(try func(peer string) bool, n int) (got map[string]int) {
		got = map[string]int{}
		var mu sync.Mutex
		var start, wg sync.WaitGroup
		start.Add(1)
		for _, p := range peers {
			for range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					start.Wait()
					if try(p) {
						mu.Lock()
						got[p]++
						mu.Unlock()
					}
				}()
			}
		}
		start.Done()
		wg.Wait()
		return got
	}
	sum := func(m map[string]int) (n int) {
		for _, v := range m {
			n += v
		}
		return n
	}

	// One phone, many opens: the per-peer cap.
	var slots []*openSlot
	var smu sync.Mutex
	race(func(p string) bool {
		sl := h.Open(p, func() {})
		smu.Lock()
		slots = append(slots, sl)
		smu.Unlock()
		return sl != nil
	}, 8)
	h.mu.Lock()
	for p, l := range h.opening {
		if len(l) > phoneMaxPerPeer {
			t.Fatalf("%s holds %d open streams, the cap is %d", p, len(l), phoneMaxPerPeer)
		}
	}
	if h.openN != PhoneMaxStreams {
		t.Fatalf("Open holds %d streams, the total cap is %d", h.openN, PhoneMaxStreams)
	}
	h.mu.Unlock()
	for _, sl := range slots {
		h.Opened(sl)
	}
	if h.openN != 0 || len(h.opening) != 0 {
		t.Fatalf("the counts did not return to zero: %d, %v", h.openN, h.opening)
	}

	// Attach: the same two caps.
	var conns sync.Map
	got := race(func(p string) bool {
		c, err := h.Attach(p, p, "phone", false, 0)
		if err == nil {
			conns.Store(c, struct{}{})
		}
		return err == nil
	}, 8)
	if n := sum(got); n != PhoneMaxStreams {
		t.Fatalf("Attach let %d streams in, the total cap is %d", n, PhoneMaxStreams)
	}
	for p, n := range got {
		if n > phoneMaxPerPeer {
			t.Fatalf("%s attached %d streams, the cap is %d", p, n, phoneMaxPerPeer)
		}
	}
	if len(h.conns) != PhoneMaxStreams {
		t.Fatalf("the hub holds %d streams", len(h.conns))
	}
}

// A phone that opens the stream and never reads is let go: the writer's deadline (or the full
// queue) ends the stream and the hub drops it, and the Mac keeps no goroutine for it.
func TestPhoneStreamWriteToNonReader(t *testing.T) {
	ow := phoneWriteTimeout
	phoneWriteTimeout = 300 * time.Millisecond
	t.Cleanup(func() { phoneWriteTimeout = ow })
	r := newPhoneRig(t)
	base := settledGoroutines()
	st := r.rawPhoneNoRead(t)
	testwait.Eventually(t, "the phone is connected", func() bool { return len(r.hub.Phones()) == 1 })

	row := strings.Repeat("x", 800)
	var its []*p2pv1.PhoneItem
	for i := range 100 {
		it := item(fmt.Sprint("big-", i))
		it.Line = row
		its = append(its, it)
	}
	deadline := time.Now().Add(15 * time.Second)
	for len(r.hub.Phones()) == 1 && time.Now().Before(deadline) {
		r.publish(t, its...) // about 90 KB a frame: the stream's window fills, the queue fills
		time.Sleep(5 * time.Millisecond)
	}
	if len(r.hub.Phones()) != 0 {
		t.Fatal("a phone that never reads was kept")
	}
	_ = st.Reset()
	testwait.Eventually(t, "no goroutine is left for it", func() bool { return settledGoroutines() <= base+2 })
}

// rawPhoneNoRead opens the stream, says hello and reads nothing back.
func (r *phoneRig) rawPhoneNoRead(t *testing.T) network.Stream {
	t.Helper()
	st := r.openStream(t, r.kid, r.mac)
	hello, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Hello{Hello: &p2pv1.PhoneHello{Version: 1, Network: "acme"}}})
	if _, err := st.Write(AppendFrame(nil, hello)); err != nil {
		t.Fatal(err)
	}
	return st
}

// A hub kept across a Swap names the node's current peer id: a node rebuilt with another key
// gives the phone the id it now dials.
func TestPhoneLinkSwapRefreshesGatewayID(t *testing.T) {
	m := newRelayMesh(t, nil)
	link := NewPhoneLink([]*Node{m.relay})
	hub := link.Hub("acme")
	hub.setGateway("stale")
	NewServer(nil, NewShares(nil)).WithPhone(link).Swap([]*Node{m.relay})
	if link.Hub("acme") != hub || hub.gateway != m.relay.ID().String() {
		t.Fatalf("hub kept for the network = %v, gateway id %q", link.Hub("acme") == hub, hub.gateway)
	}
}

// Follow wires the node's real fingerprint (the genesis hash) into the hub, for the sealed push.
func TestPhoneLinkFollowWiresFingerprint(t *testing.T) {
	m := newRelayMesh(t, nil)
	link := NewPhoneLink([]*Node{m.relay})
	hub := link.Hub("acme")
	want := m.relay.networkFingerprint()
	if want == "" || want == "acme" {
		t.Fatalf("the node's fingerprint is %q", want)
	}
	if got := hub.networkFingerprint(); got != want {
		t.Fatalf("hub fingerprint %q, want the node's %q", got, want)
	}
}

// Server.Close swaps in an empty list and Swap hands it to the phone link: the link keeps no
// hub, Follow with nil or an empty list is harmless however often it runs, a Reload after Close
// still says reload_failed, and nothing is left running. A watcher open at Close is not ended by
// it (the app's stream lives as long as its context, which the gateway's stop cancels); it ends
// at once when that context is cancelled.
func TestServerCloseFollowsPhoneLink(t *testing.T) {
	m := newRelayMesh(t, nil)
	base := settledGoroutines()
	link := NewPhoneLink(nil)
	srv := NewServer(nil, NewShares(nil)).WithPhone(link)
	srv.Swap([]*Node{m.relay})
	hub := link.Hub("acme")
	if hub == nil {
		t.Fatal("no hub for the running network")
	}
	ctx, cancel := ctxTimeout(t, 10*time.Second)
	defer cancel()
	wctx, wcancel := context.WithCancel(ctx)
	defer wcancel()
	watchDone := make(chan error, 1)
	hello := make(chan struct{}, 1)
	go func() {
		watchDone <- hub.Watch(wctx, func(*p2pv1.WatchLinkResponse) error {
			select {
			case hello <- struct{}{}:
			default:
			}
			return nil
		})
	}()
	select {
	case <-hello:
	case <-ctx.Done():
		t.Fatal("no hello on the watcher")
	}

	nodes := srv.Close(2 * time.Second)
	if len(nodes) != 1 || nodes[0] != m.relay {
		t.Fatalf("Close returned %d nodes", len(nodes))
	}
	if link.Hub("acme") != nil || len(*link.hubs.Load()) != 0 {
		t.Fatal("the link kept a hub after Close")
	}
	if len(srv.Nodes()) != 0 {
		t.Fatal("Close left nodes running")
	}
	if srv.Close(time.Second) != nil {
		t.Fatal("a second Close returned nodes")
	}
	for range 2 {
		link.Follow(nil)
		link.Follow([]*Node{})
		srv.Swap(nil)
	}
	if len(*link.hubs.Load()) != 0 {
		t.Fatal("Follow with an empty list left a hub")
	}
	if err := srv.Reload(ctx); protocol.Reason(err) != ReasonReloadFailed {
		t.Fatalf("Reload after Close = %v, want reload_failed", err)
	}
	if len(srv.Nodes()) != 0 || len(*link.hubs.Load()) != 0 {
		t.Fatal("a Reload after Close started something")
	}
	if _, err := link.hub("acme"); err == nil {
		t.Fatal("the link still serves the closed network")
	}

	select {
	case err := <-watchDone:
		t.Fatalf("the watcher ended at Close on its own: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	wcancel() // the gateway's stop cancels the stream contexts
	select {
	case err := <-watchDone:
		if err != nil {
			t.Fatalf("the watcher ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher hung after its context ended")
	}
	for _, nd := range nodes {
		_ = nd.Close()
	}
	testwait.Eventually(t, "goroutines back to baseline", func() bool { return settledGoroutines() <= base+2 })
}

// The language the phone puts in its hello reaches the hub; a value that is not a plain tag arrives empty.
func TestPhoneStreamLanguage(t *testing.T) {
	for _, tc := range []struct{ name, sent, want string }{
		{"tag", "pt-BR", "pt-BR"},
		{"none", "", ""},
		{"invalid", "en US!", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newPhoneRig(t)
			ctx, cancel := ctxTimeout(t, 5*time.Second)
			defer cancel()
			s, err := DialPhoneResume(ctx, r.kid.h, "acme", r.mac, "install-1", 0, 0, DialPhoneOpts{Language: tc.sent})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			var got string
			for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				r.hub.mu.Lock()
				for c := range r.hub.conns {
					if c.Peer == r.kid.ID().String() {
						got = c.language
					}
				}
				r.hub.mu.Unlock()
				if tc.want != "" && got == tc.want {
					break
				}
			}
			if got != tc.want {
				t.Fatalf("hub language = %q, want %q", got, tc.want)
			}
		})
	}
}

// The terminal app's WatchLink sees the phone's language on its CONNECTED event.
func TestPhoneStreamLanguageEvent(t *testing.T) {
	r := newPhoneRig(t)
	ctx, cancel := ctxTimeout(t, 5*time.Second)
	defer cancel()
	s, err := DialPhoneResume(ctx, r.kid.h, "acme", r.mac, "install-1", 0, 0, DialPhoneOpts{Language: "hr"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for range 4 {
		ev := r.app.next(t).GetPeerChanged()
		if ev.GetState() == p2pv1.PhoneState_PHONE_STATE_CONNECTED && ev.GetLanguage() == "hr" {
			return
		}
	}
	t.Fatal("no PhonePeerChanged{CONNECTED, hr}")
}
