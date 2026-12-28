package p2p

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// endWatch waits for a cancelled watch to end.
func endWatch(t *testing.T, a *fakeApp) {
	t.Helper()
	if err := <-a.done; err != nil && status.Code(err) != codes.Canceled {
		t.Fatalf("the watch ended with %v", err)
	}
}

func agent(id string) *p2pv1.PhoneAgent {
	return &p2pv1.PhoneAgent{Id: id, Name: "builder " + id, Machine: "mac", Project: "ahto", State: p2pv1.AgentState_AGENT_STATE_WORKING,
		SinceMs: 1700000000000, Harness: "claude", Model: "sonnet"}
}

func agentsOf(t *testing.T, c *PhoneConn) *p2pv1.AgentsUpdate {
	t.Helper()
	a := phoneFrameOf(t, c).GetAgents()
	if a == nil {
		t.Fatal("the frame is not an agents update")
	}
	return a
}

func mustAgents(t *testing.T, h *PhoneHub, ids ...string) {
	t.Helper()
	var as []*p2pv1.PhoneAgent
	for _, id := range ids {
		as = append(as, agent(id))
	}
	if err := h.PublishAgents(as); err != nil {
		t.Fatal(err)
	}
}

// RFC 0052 step 8: a publish reaches a paired phone; a phone the app did not pin is never
// attached, so a second person's phone and an unpinned client get nothing; a phone that
// connects later gets the last table after its hello; the publisher is the gateway's peer id.
func TestPhoneAgentsReachPairedPhonesOnly(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"mine"}})
	watchApp(t, h)
	mine := mustAttach(t, h, "mine")
	phoneFrameOf(t, mine) // hello
	phoneFrameOf(t, mine) // the item table
	if _, err := h.Attach("theirs", "x", "ios", false, 0); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a phone that is not pinned attached: %v", err)
	}
	mustAgents(t, h, "a", "b")
	if u := agentsOf(t, mine); len(u.Agents) != 2 || u.PublisherPeerId != "gw" || u.Agents[0].Id != "a" {
		t.Fatalf("update = %v", u)
	}
	if h.Agents() != 2 {
		t.Fatalf("held = %d", h.Agents())
	}
	// The same table again is not sent twice.
	mustAgents(t, h, "a", "b")
	noFrame(t, mine)
	// A later phone (a second stream of the pinned one) gets the table after the hello.
	late := mustAttach(t, h, "mine")
	if phoneFrameOf(t, late).GetHello() == nil || phoneFrameOf(t, late).GetItems() == nil {
		t.Fatal("hello and items come first")
	}
	if u := agentsOf(t, late); len(u.Agents) != 2 {
		t.Fatalf("late update = %v", u)
	}
	// Unpinning the phone drops it: it gets nothing more.
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"other"}})
	mustAgents(t, h, "a")
	select {
	case <-mine.Done():
	default:
		t.Fatal("the unpinned phone stays")
	}
}

// Ending the publisher's WatchLink empties the table, tells the phones, and refuses later
// publishes; a takeover sends the empty table before the new publisher's.
func TestPhoneAgentsDieWithTheStream(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"p1"}})
	if err := h.PublishAgents([]*p2pv1.PhoneAgent{agent("a")}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a publish with no stream: %v", err)
	}
	if err := h.PublishStatus(&p2pv1.PhoneStatus{State: "ok"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a status with no stream: %v", err)
	}
	app := watchApp(t, h)
	c := mustAttach(t, h, "p1")
	phoneFrameOf(t, c)
	phoneFrameOf(t, c)
	mustAgents(t, h, "a")
	if err := h.PublishStatus(&p2pv1.PhoneStatus{State: "all_clear", Line: "3 working"}); err != nil {
		t.Fatal(err)
	}
	agentsOf(t, c)
	if st := phoneFrameOf(t, c).GetStatus(); st.GetStatus().GetState() != "all_clear" || st.PublisherPeerId != "gw" {
		t.Fatalf("status = %v", st)
	}
	// Takeover: the first publisher's table and status are gone before the second publishes.
	app2 := watchApp(t, h)
	if <-app.done == nil {
		t.Fatal("the first watch did not end")
	}
	if u := agentsOf(t, c); len(u.Agents) != 0 {
		t.Fatalf("takeover left %v", u)
	}
	if st := phoneFrameOf(t, c).GetStatus(); st.GetStatus() != nil {
		t.Fatalf("takeover left status %v", st)
	}
	if h.Agents() != 0 {
		t.Fatal("the table survived a takeover")
	}
	mustAgents(t, h, "b")
	agentsOf(t, c)
	app2.cancel()
	endWatch(t, app2)
	if u := agentsOf(t, c); len(u.Agents) != 0 {
		t.Fatalf("the end left %v", u)
	}
	noFrame(t, c) // no status was held: nothing to take back
	if err := h.PublishAgents([]*p2pv1.PhoneAgent{agent("c")}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a publish after the end: %v", err)
	}
	late := mustAttach(t, h, "p1")
	phoneFrameOf(t, late)
	phoneFrameOf(t, late)
	noFrame(t, late) // a phone that connects now gets no table
}

func TestPhoneAgentsCaps(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	watchApp(t, h)
	var many []*p2pv1.PhoneAgent
	for i := range PhoneMaxAgents {
		many = append(many, agent(fmt.Sprint("a", i)))
	}
	if err := h.PublishAgents(many); err != nil {
		t.Fatalf("256 rows: %v", err)
	}
	if err := h.PublishAgents(append(many, agent("x"))); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("257 rows: %v", err)
	}
	long := agent("l")
	long.Name = strings.Repeat("é", 41) // characters, not bytes: 41 over, 40 in
	bad := map[string]*p2pv1.PhoneAgent{
		"unspecified": {Id: "u"}, "no id": {State: 1}, "long id": {Id: strings.Repeat("i", 129), State: 1},
		"long name": long, "negative since": {Id: "n", State: 1, SinceMs: -1},
		"long terminal": {Id: "t", State: 1, TerminalId: strings.Repeat("t", 129)},
		"long project":  {Id: "p", State: 1, Project: strings.Repeat("p", 61)},
	}
	for name, a := range bad {
		if err := h.PublishAgents([]*p2pv1.PhoneAgent{a}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := h.PublishAgents([]*p2pv1.PhoneAgent{agent("d"), agent("d")}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a repeated id: %v", err)
	}
	ok := agent("k")
	ok.Name = strings.Repeat("é", 40)
	if err := h.PublishAgents([]*p2pv1.PhoneAgent{ok}); err != nil {
		t.Errorf("40 characters of 2 bytes: %v", err)
	}
	// 256 rows of the longest fields do not fit one frame: refused, and the old table stays.
	var fat []*p2pv1.PhoneAgent
	for i := range PhoneMaxAgents {
		fat = append(fat, &p2pv1.PhoneAgent{Id: fmt.Sprintf("%0128d", i), State: 1, TerminalId: strings.Repeat("t", 128),
			Name: strings.Repeat("😀", 40), Machine: strings.Repeat("😀", 40), Project: strings.Repeat("😀", 60), Harness: strings.Repeat("😀", 40), Model: strings.Repeat("😀", 60)})
	}
	if err := h.PublishAgents(fat); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("a table over one frame: %v", err)
	}
	if h.Agents() != 1 {
		t.Errorf("a refused table replaced the held one: %d", h.Agents())
	}
	// Status bounds, and an empty state clears.
	for name, st := range map[string]*p2pv1.PhoneStatus{
		"state caps": {State: "Bad"}, "long state": {State: strings.Repeat("a", 33)},
		"long line": {State: "ok", Line: strings.Repeat("l", 161)}, "negative": {State: "ok", SinceMs: -1},
	} {
		if err := h.PublishStatus(st); status.Code(err) != codes.InvalidArgument {
			t.Errorf("status %s: %v", name, err)
		}
	}
}

func TestPhoneStatusIsTheLastValue(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"p1"}})
	watchApp(t, h)
	c := mustAttach(t, h, "p1")
	phoneFrameOf(t, c)
	phoneFrameOf(t, c)
	noFrame(t, c) // nothing held, nothing sent on connect
	if err := h.PublishStatus(&p2pv1.PhoneStatus{State: "busy", Line: "two agents asking"}); err != nil {
		t.Fatal(err)
	}
	if s := phoneFrameOf(t, c).GetStatus().GetStatus(); s.GetLine() != "two agents asking" {
		t.Fatalf("status = %v", s)
	}
	late := mustAttach(t, h, "p1")
	phoneFrameOf(t, late)
	phoneFrameOf(t, late)
	if s := phoneFrameOf(t, late).GetStatus().GetStatus(); s.GetState() != "busy" {
		t.Fatalf("a later phone gets %v", s)
	}
	if err := h.PublishStatus(nil); err != nil { // clears
		t.Fatal(err)
	}
	if f := phoneFrameOf(t, c).GetStatus(); f == nil || f.Status != nil {
		t.Fatalf("clear = %v", f)
	}
	if err := h.PublishStatus(&p2pv1.PhoneStatus{}); err != nil {
		t.Fatal(err)
	}
	noFrame(t, c) // clearing nothing sends nothing
}

// The setting is off by default: the service refuses both calls; on, they work.
func TestPhoneAgentsSettingGate(t *testing.T) {
	s := newPhoneLink(NewPhoneHub("acme", "gw"))
	ctx := t.Context()
	if _, err := s.PublishAgents(ctx, &p2pv1.PublishAgentsRequest{Network: "acme"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("agents off: %v", err)
	}
	if _, err := s.PublishStatus(ctx, &p2pv1.PublishStatusRequest{Network: "acme"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("status off: %v", err)
	}
	if _, err := s.PublishAgents(ctx, &p2pv1.PublishAgentsRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("no network: %v", err)
	}
	s.WithAgents(true)
	if _, err := s.PublishAgents(ctx, &p2pv1.PublishAgentsRequest{Network: "acme"}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "watching") {
		t.Fatalf("agents on, no stream: %v", err)
	}
	cfg := Settings{Phone: Phone{Agents: true}}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil { // it stays on while the link is off, and does nothing
		t.Errorf("phone.agents without phone.enabled: %v", err)
	}
}

// No agent name, project or status line reaches a log line or an error text.
func TestPhoneAgentsNeverLogged(t *testing.T) {
	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = old })
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"p1"}})
	app := watchApp(t, h)
	mustAttach(t, h, "p1")
	secret := &p2pv1.PhoneAgent{Id: "id1", Name: "SECRETNAME", Project: "SECRETPROJECT", State: 1, Machine: "SECRETMAC", Model: "SECRETMODEL", Harness: "SECRETHARNESS"}
	var errs []string
	if err := h.PublishAgents([]*p2pv1.PhoneAgent{secret}); err != nil {
		t.Fatal(err)
	}
	bad := &p2pv1.PhoneAgent{Id: "id2", Name: strings.Repeat("SECRETNAME", 10), Project: "SECRETPROJECT"}
	for _, as := range [][]*p2pv1.PhoneAgent{{bad}, {secret, secret}} {
		errs = append(errs, h.PublishAgents(as).Error())
	}
	if err := h.PublishStatus(&p2pv1.PhoneStatus{State: "ok", Line: "SECRETLINE"}); err != nil {
		t.Fatal(err)
	}
	errs = append(errs, h.PublishStatus(&p2pv1.PhoneStatus{State: "ok", Line: strings.Repeat("SECRETLINE", 20)}).Error())
	app.cancel()
	endWatch(t, app)
	for _, s := range append(errs, buf.String()) {
		if strings.Contains(s, "SECRET") {
			t.Errorf("the person's data is in %q", s)
		}
	}
}
