package p2p

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := strings.TrimSpace(l.b.String())
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// scriptStream is a phone stream whose bytes are fixed: servePhone reads them, then sees EOF.
type scriptStream struct {
	network.Stream
	conn network.Conn
	r    *bytes.Reader
}

type statConn struct {
	network.Conn
	id peer.ID
}

func (c statConn) RemotePeer() peer.ID                   { return c.id }
func (c statConn) Stat() network.ConnStats               { return network.ConnStats{} }
func (s *scriptStream) Conn() network.Conn               { return s.conn }
func (s *scriptStream) Read(b []byte) (int, error)       { return s.r.Read(b) }
func (s *scriptStream) Write(b []byte) (int, error)      { return len(b), nil }
func (s *scriptStream) SetReadDeadline(time.Time) error  { return nil }
func (s *scriptStream) SetWriteDeadline(time.Time) error { return nil }
func (s *scriptStream) Close() error                     { return nil }
func (s *scriptStream) Reset() error                     { return nil }

func helloBytes(t *testing.T, netw string) []byte {
	t.Helper()
	b, err := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Hello{Hello: &p2pv1.PhoneHello{Version: 1, Network: netw}}})
	if err != nil {
		t.Fatal(err)
	}
	return AppendFrame(nil, b)
}

// Every refusal of servePhone logs one line with the step and the reason and no address; a
// redial inside the window logs nothing; after the window the next line counts the ones left out.
func TestPhoneStreamRefusalsAreLogged(t *testing.T) {
	key, ca, l := testMeshCA(t)
	self, phone, stranger, unpaired, revoked := randomID(t), randomID(t), randomID(t), randomID(t), randomID(t)
	var more []peer.ID // one paired phone per hello and frame case: a (peer, step) logs once per window
	for range 6 {
		more = append(more, randomID(t))
	}
	paired := []string{phone.String(), revoked.String()}
	for _, id := range more {
		paired = append(paired, id.String())
	}
	for _, id := range append([]peer.ID{phone, unpaired, revoked}, more...) {
		if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: id.String(), Name: "p", Roles: []string{RoleMember, RoleClient}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: revoked.String()}); err != nil {
		t.Fatal(err)
	}
	var buf lockedBuf
	nd := &Node{g: &gater{}, n: Network{ID: "acme", CA: ca}, lg: zerolog.New(&buf)}
	nd.g.policy.Store(NewPolicy(self, nd.n, l))
	hub := NewPhoneHub("acme", "gw")
	if _, err := hub.Publish(&p2pv1.PublishItemsRequest{PairedPeers: paired, Snapshot: true}); err != nil {
		t.Fatal(err)
	}
	over := binary.BigEndian.AppendUint32(nil, PhoneMaxFrame+1)
	serve := func(id peer.ID, in []byte) {
		nd.servePhone(hub, &scriptStream{conn: statConn{id: id}, r: bytes.NewReader(in)})
	}
	cases := []struct {
		name, step, reason string
		id                 peer.ID
		in                 []byte
	}{
		{"stranger", "admit", "not a member", stranger, nil},
		{"revoked", "admit", "revoked or expired", revoked, nil},
		{"unpaired", "open", "not on the paired list", unpaired, nil},
		{"no hello", "hello", "no hello frame", more[0], nil},
		{"garbage", "hello", "does not decode", more[1], AppendFrame(nil, []byte{0xff, 0xff, 0xff})},
		{"not a hello", "hello", "not a hello", more[2], AppendFrame(nil, []byte{tagPing, 0})},
		{"other network", "hello", "another network", more[3], helloBytes(t, "other")},
		{"frame size", "frame", "over the size limit", more[4], append(helloBytes(t, "acme"), over...)},
		{"two bodies", "frame", "second body field", more[5], append(helloBytes(t, "acme"), AppendFrame(nil, []byte{tagDetail, 0, tagDetail, 0})...)},
	}
	for _, c := range cases {
		before := len(buf.lines())
		serve(c.id, c.in)
		got := buf.lines()
		if len(got) != before+1 {
			t.Fatalf("%s: %d new lines, want 1: %v", c.name, len(got)-before, got)
		}
		line := got[len(got)-1]
		for _, w := range []string{`"level":"warn"`, `"network":"acme"`, `"peer":"` + c.id.ShortString() + `"`, `"step":"` + c.step + `"`, c.reason} {
			if !strings.Contains(line, w) {
				t.Fatalf("%s: %q lacks %q", c.name, line, w)
			}
		}
		if strings.Contains(line, c.id.String()) || strings.Contains(line, "/ip4/") {
			t.Fatalf("%s: the line names a full id or an address: %q", c.name, line)
		}
	}
	// attach: the phone already holds its streams.
	for range phoneMaxPerPeer {
		if _, err := hub.AttachResume(phone.String(), "p", "phone", false, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	before := len(buf.lines())
	serve(phone, helloBytes(t, "acme"))
	got := buf.lines()
	if len(got) != before+1 || !strings.Contains(got[len(got)-1], `"step":"attach"`) || !strings.Contains(got[len(got)-1], "too many streams") {
		t.Fatalf("attach: %v", got[before:])
	}
	// A redial inside the window logs nothing, for every step seen.
	n := len(buf.lines())
	for _, c := range cases {
		serve(c.id, c.in)
	}
	serve(phone, helloBytes(t, "acme"))
	if got := buf.lines(); len(got) != n {
		t.Fatalf("a redial inside the window logged: %v", got[n:])
	}
	// Past the window the next refusal logs again and counts the one left out.
	old := phoneRefuseWindow
	phoneRefuseWindow = 0
	defer func() { phoneRefuseWindow = old }()
	serve(stranger, nil)
	got = buf.lines()
	if last := got[len(got)-1]; len(got) != n+1 || !strings.Contains(last, `"suppressed":1`) {
		t.Fatalf("after the window: %v", got[n:])
	}
}

// The limiter keeps at most phoneRefuseEntries pairs, whatever peer ids come.
func TestPhoneRefusalsAreBounded(t *testing.T) {
	old := phoneRefuseEntries
	phoneRefuseEntries = 8
	defer func() { phoneRefuseEntries = old }()
	var r phoneRefusals
	now := time.Now()
	for i := range 100 {
		r.note(peer.ID(string(rune('a'+i%26))+string(rune('A'+i/26))), "admit", now)
	}
	if n := r.seen.Stats().Entries; n > 8 {
		t.Fatalf("%d entries kept", n)
	}
}

// A dial to a peer that does not speak the phone protocol says why, and not where.
func TestPhoneDialErrorNamesTheCauseNotTheAddress(t *testing.T) {
	r := newPhoneRig(t)
	ctx, cancel := ctxTimeout(t, 5*time.Second)
	defer cancel()
	_, err := DialPhone(ctx, r.kid.h, "nope", r.mac, "i", 0, DialPhoneOpts{})
	if err == nil {
		t.Fatal("dialed a peer that does not serve the phone stream")
	}
	if !errors.Is(err, errPhoneDial) {
		t.Fatalf("not errPhoneDial: %v", err)
	}
	if err.Error() == errPhoneDial.Error() {
		t.Fatalf("no cause: %v", err)
	}
	for _, a := range r.mac.Addrs {
		if strings.Contains(err.Error(), a.String()) {
			t.Fatalf("the error carries an address: %v", err)
		}
	}
	t.Log(err)
	got := sanitizeDial("failed to dial: [/ip4/10.1.2.3/tcp/4001/p2p/12D3KooWabc] 10.1.2.3:4001 [::1]:80 ok")
	if strings.Contains(got, "10.1") || strings.Contains(got, "/ip4/") || strings.Contains(got, "::1") || !strings.HasSuffix(got, "ok") {
		t.Fatalf("sanitizer: %q", got)
	}
}

// Peer ids are free to make: many distinct ids refused at one step in one window log at most the
// step cap, other steps keep their own budget, and once the window moves one line carries the count.
func TestPhoneRefusalsAreCappedPerStep(t *testing.T) {
	var buf lockedBuf
	nd := &Node{n: Network{ID: "acme"}, lg: zerolog.New(&buf)}
	now := time.Now()
	const total = 100
	logged := 0
	for i := range total {
		id := peer.ID(fmt.Sprintf("peer-%03d", i))
		if ok, _ := nd.phoneRefused.note(id, "admit", now); ok {
			logged++
		}
	}
	if logged != phoneRefuseStepCap {
		t.Fatalf("%d lines for %d distinct peers, want the cap %d", logged, total, phoneRefuseStepCap)
	}
	if ok, _ := nd.phoneRefused.note("peer-000", "open", now); !ok {
		t.Fatal("another step shares the budget of admit")
	}
	// The window moves: the next line, from yet another peer, counts what the cap left out.
	later := now.Add(phoneRefuseWindow)
	ok, suppressed := nd.phoneRefused.note("peer-new", "admit", later)
	if !ok || suppressed != total-phoneRefuseStepCap {
		t.Fatalf("after the window: log=%v suppressed=%d, want true and %d", ok, suppressed, total-phoneRefuseStepCap)
	}
	if ok, s := nd.phoneRefused.note("peer-new2", "admit", later); !ok || s != 0 {
		t.Fatalf("the count was not reset: log=%v suppressed=%d", ok, s)
	}
	// Through the real log path: the lines written match.
	for i := range total {
		nd.phoneRefuse(peer.ID(fmt.Sprintf("wire-%03d", i)), "frame", "x")
	}
	if n := len(buf.lines()); n != phoneRefuseStepCap {
		t.Fatalf("%d lines written, want %d", n, phoneRefuseStepCap)
	}
}
