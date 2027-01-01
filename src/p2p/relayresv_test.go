package p2p

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/testwait"
)

// captureLog sends the node log lines of the test to the returned buffer.
func captureLog(t *testing.T) *syncBuf {
	t.Helper()
	var buf syncBuf
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = old })
	return &buf
}

// A node that holds a reservation says so once, and GetSelf lists its circuit address; the log
// says when a relay ended it and, when the relay's ACL no longer allows the node, that the next
// request was refused, once, not once per retry.
func TestRelayReservationLoggedAndInGetSelf(t *testing.T) {
	buf := captureLog(t)
	// The node asks again after 10 s at the earliest, which is as long as Eventually waits for
	// the refusal; here it asks sooner.
	var src atomic.Pointer[Node]
	m := newRelayMeshNAT(t, nil, 0, func(*Settings) {}, libp2p.ForceReachabilityPrivate(), relaySource(&src, 200*time.Millisecond))
	src.Store(m.nat)
	testwait.Eventually(t, "nat holds a reservation", m.reserved)
	testwait.Eventually(t, "the held line is written", func() bool { return strings.Contains(buf.String(), "relay reservation held") })

	srv := NewServer([]*Node{m.nat}, nil)
	self, err := srv.GetSelf(t.Context(), &p2pv1.GetSelfRequest{Network: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	if !self.GetRelayClient() || len(self.GetRelayAddresses()) != 1 ||
		!strings.Contains(self.GetRelayAddresses()[0], m.relay.ID().String()+"/p2p-circuit") {
		t.Fatalf("GetSelf relay_client %v, relay_addresses %v, want the relay's circuit address", self.GetRelayClient(), self.GetRelayAddresses())
	}
	if got := strings.Count(buf.String(), "relay reservation held"); got != 1 {
		t.Fatalf("%d held lines, want one: %s", got, buf.String())
	}
	// The bootstrap peers come with the addresses the settings name, each ending in /p2p/<id>.
	if b := self.GetBootstrap(); len(b) != 1 || len(b[0].GetAddrs()) != 1 || b[0].GetAddrs()[0] != addr(t, m.relay, "tcp") {
		t.Fatalf("GetSelf bootstrap %v, want the relay with its configured address %s", b, addr(t, m.relay, "tcp"))
	}
	if !strings.Contains(buf.String(), m.relay.ID().String()) {
		t.Fatalf("the held line does not name the relay: %s", buf.String())
	}
	// A node that is not a relay client says nothing about relays.
	if st := m.mem.Self(); st.RelayClient || len(st.RelayAddrs) != 0 {
		t.Fatalf("a client-mode node reports relay state: %+v", st)
	}

	// The relay stops allowing nat to reserve (its role becomes client) and cuts it.
	id := m.nat.ID()
	if _, err := m.log.Add(m.key, Entry{Action: ActAdmit, Peer: id.String(), Name: id.String()[:8], Roles: []string{RoleMember, RoleClient}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.relay.log.Merge(m.log.Since(0)); err != nil {
		t.Fatal(err)
	}
	m.relay.enforce()
	testwait.Eventually(t, "the lost line is written", func() bool { return strings.Contains(buf.String(), "relay reservation lost") })
	testwait.Eventually(t, "the refused line is written", func() bool { return strings.Contains(buf.String(), `"status":"PERMISSION_DENIED"`) })
	if got := strings.Count(buf.String(), `"status":"PERMISSION_DENIED"`); got != 1 { // the relay's own line has a peer, not a status
		t.Fatalf("%d refused lines, want one: %s", got, buf.String())
	}
	if !strings.Contains(buf.String(), "PERMISSION_DENIED") {
		t.Fatalf("the refused line does not carry the relay's status: %s", buf.String())
	}
	self, err = srv.GetSelf(t.Context(), &p2pv1.GetSelfRequest{Network: "acme"})
	if err != nil || len(self.GetRelayAddresses()) != 0 || !self.GetRelayClient() {
		t.Fatalf("after the loss GetSelf says %v (err %v), want relay_client with no addresses", self, err)
	}
}

// A relay-role member that appears in the log while the node runs gets a reservation with no
// restart, though AutoNAT never says private (reachability stays unknown with few peers): the
// node reserves under the default reachability, and says so once.
func TestRelayClientReservesWhenRelayAppearsInLog(t *testing.T) {
	buf := captureLog(t)
	m := newRelayMeshRoles(t, nil, 0, func(*Settings) {}, []string{RoleMember, RoleBootstrap})
	time.Sleep(2 * time.Second)
	if m.reserved() || strings.Contains(buf.String(), "relay reservation held") {
		t.Fatal("nat reserved on a member that has no relay role")
	}
	id := m.relay.ID()
	if _, err := m.log.Add(m.key, Entry{Action: ActAdmit, Peer: id.String(), Name: id.String()[:8], Roles: []string{RoleMember, RoleBootstrap, RoleRelay}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.nat.log.Merge(m.log.Since(0)); err != nil {
		t.Fatal(err)
	}
	m.nat.enforce() // what the sync's kick does: the policy follows the log
	testwait.Eventually(t, "nat reserves on the new relay", m.reserved)
	testwait.Eventually(t, "the held line is written", func() bool { return strings.Contains(buf.String(), "relay reservation held") })
	if got := strings.Count(buf.String(), "relay reservation held"); got != 1 {
		t.Fatalf("%d held lines, want one", got)
	}
	if !strings.Contains(buf.String(), `"reachability":"Unknown"`) {
		t.Fatalf("the reachability line is missing: %s", buf.String())
	}
}
