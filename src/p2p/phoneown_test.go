package p2p

import (
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

const (
	ownYes       = p2pv1.PhoneOwn_PHONE_OWN_YES
	ownNo        = p2pv1.PhoneOwn_PHONE_OWN_NO
	ownUndecided = p2pv1.PhoneOwn_PHONE_OWN_UNDECIDED
	endNotOwn    = p2pv1.TerminalEnd_TERMINAL_END_NOT_OWN_PHONE
)

// screen is what a phone holds after the frames it got: the app's rules in short.
type screen struct {
	hello, own                     p2pv1.PhoneOwn
	items, agents, shares, offers  []string
	status                         string
	relays                         []string
	views                          int
	results, requests, detail, end []string
}

func (s *screen) take(t *testing.T, c *PhoneConn) *screen {
	t.Helper()
	for {
		var b []byte
		select {
		case b = <-c.Frames():
			c.termTaken(b)
		default:
			return s
		}
		var f p2pv1.PhoneFrame
		if err := proto.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		switch x := f.Body.(type) {
		case *p2pv1.PhoneFrame_Hello:
			s.hello, s.own = x.Hello.Own, x.Hello.Own
		case *p2pv1.PhoneFrame_Own:
			s.own = x.Own.Own
		case *p2pv1.PhoneFrame_Items:
			if x.Items.Snapshot {
				s.items = nil
			}
			for _, it := range x.Items.Upserts {
				s.items = append(s.items, it.Id)
			}
			s.items = slices.DeleteFunc(s.items, func(id string) bool { return slices.Contains(x.Items.ResolvedIds, id) })
		case *p2pv1.PhoneFrame_Agents:
			s.agents = nil
			for _, a := range x.Agents.Agents {
				s.agents = append(s.agents, a.Id)
			}
		case *p2pv1.PhoneFrame_Terminals:
			s.shares = nil
			for _, a := range x.Terminals.Terminals {
				s.shares = append(s.shares, a.TerminalId)
			}
		case *p2pv1.PhoneFrame_Offers:
			s.offers = nil
			for _, p := range x.Offers.Projects {
				s.offers = append(s.offers, p.Id)
			}
		case *p2pv1.PhoneFrame_Status:
			s.status, s.relays = x.Status.GetStatus().GetState(), x.Status.RelayAddrs
		case *p2pv1.PhoneFrame_Views:
			s.views = len(x.Views.Views)
		case *p2pv1.PhoneFrame_Result:
			s.results = append(s.results, x.Result.AnswerId+" "+x.Result.Reason)
		case *p2pv1.PhoneFrame_RequestResult:
			s.requests = append(s.requests, x.RequestResult.Id+" "+x.RequestResult.Reason)
		case *p2pv1.PhoneFrame_Detail:
			s.detail = append(s.detail, x.Detail.GetRefused())
		case *p2pv1.PhoneFrame_TerminalFrame:
			s.end = append(s.end, strings.TrimPrefix(x.TerminalFrame.End.String(), "TERMINAL_END_"))
		default:
			t.Fatalf("frame %T", x)
		}
	}
}

// full and none say whether the phone holds every list of ownRig, or not one of them.
func (s *screen) full() bool {
	return len(s.items) > 0 && len(s.agents) == 1 && len(s.shares) == 1 && len(s.offers) == 1 && s.status == "working"
}

func (s *screen) none() bool {
	return len(s.items)+len(s.agents)+len(s.shares)+len(s.offers) == 0 && s.status == ""
}

func own(peers ...string) *p2pv1.OwnPhones { return &p2pv1.OwnPhones{Peers: peers} }

// ownRig is a hub that holds one of every list, with mine and theirs paired and mine the own phone.
func ownRig(t *testing.T) (*PhoneHub, *fakeApp, func(g *p2pv1.OwnPhones, ids ...string)) {
	t.Helper()
	h := NewPhoneHub("acme", "gw")
	h.terminals.Store(true)
	h.requests.Store(true)
	h.setViews(true)
	app := watchApp(t, h)
	pub := func(g *p2pv1.OwnPhones, ids ...string) {
		t.Helper()
		var up []*p2pv1.PhoneItem
		for _, id := range ids {
			up = append(up, item(id))
		}
		publish(t, h, &p2pv1.PublishItemsRequest{Upserts: up, PairedPeers: []string{"mine", "theirs"}, OwnPhones: g})
	}
	pub(own("mine"), "a")
	mustAgents(t, h, "x")
	for _, err := range []error{
		h.PublishStatus(&p2pv1.PhoneStatus{State: "working"}),
		h.PublishShares([]*p2pv1.PhoneTerminal{{TerminalId: "t1", Title: "shell"}}),
		h.PublishOffers(&p2pv1.PhoneOffers{Projects: []*p2pv1.PhoneOffer{{Id: "p"}}}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	h.SetRelayAddrs([]string{"/ip4/192.0.2.1/tcp/1/p2p/r"})
	return h, app, pub
}

func TestOwnPhonesGetTheListsAndNobodyElse(t *testing.T) {
	h, _, pub := ownRig(t)
	a, b := mustAttach(t, h, "mine"), mustAttach(t, h, "theirs")
	mine, theirs := new(screen).take(t, a), new(screen).take(t, b)
	if mine.hello != ownYes || !mine.full() {
		t.Errorf("own phone: %+v", mine)
	}
	if theirs.hello != ownNo || !theirs.none() || len(theirs.relays) != 1 {
		t.Errorf("other phone: %+v, want no list and the relay addresses", theirs)
	}
	// Every later change goes to the own phone alone.
	pub(own("mine"), "b")
	mustAgents(t, h, "y")
	if err := h.PublishStatus(&p2pv1.PhoneStatus{State: "waiting"}); err != nil {
		t.Fatal(err)
	}
	noFrame(t, b)
	if mine.take(t, a); len(mine.items) != 2 || mine.agents[0] != "y" || mine.status != "waiting" {
		t.Errorf("own phone after a change: %+v", mine)
	}
	h.SetRelayAddrs([]string{"/ip4/192.0.2.2/tcp/1/p2p/r"})
	if theirs.take(t, b); !theirs.none() || theirs.relays[0] != "/ip4/192.0.2.2/tcp/1/p2p/r" {
		t.Errorf("other phone after new relays: %+v", theirs)
	}
	// The views name their phones themselves.
	if err := h.PublishViews(viewsOf("v"), []string{"theirs"}); err != nil {
		t.Fatal(err)
	}
	if theirs.take(t, b); theirs.views != 1 || !theirs.none() {
		t.Errorf("other phone with a view: %+v", theirs)
	}
}

// asked reports whether ev brings the app something a phone asked for.
func asked(ev *p2pv1.WatchLinkResponse) bool {
	return ev.GetAnswerReceived() != nil || ev.GetRequestReceived() != nil || ev.GetDetailRequested() != nil || ev.GetTerminalRequested() != nil
}

func TestOwnPhonesChange(t *testing.T) {
	h, app, pub := ownRig(t)
	a, b := mustAttach(t, h, "mine"), mustAttach(t, h, "theirs")
	mine, theirs := new(screen).take(t, a), new(screen).take(t, b)
	app.next(t) // two connects
	app.next(t)
	// What mine asked for and the app has not settled.
	ask := func(answer, request, detail string) {
		_, ans := answerBytes(t, &p2pv1.PhoneAnswer{ItemId: "a", AnswerId: answer, Signed: []byte("s"), Signature: []byte("g")})
		h.HandleFrame(a, ans, 5)
		h.HandleFrame(a, mustFrame(requestFrame(request, "hello", 10)), 17)
		get, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_DetailGet{DetailGet: &p2pv1.PhoneDetailGet{RequestId: detail, ItemId: "a"}}})
		h.HandleFrame(a, get, 3)
		open, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_TerminalOpen{TerminalOpen: &p2pv1.TerminalOpen{TerminalId: "t1"}}})
		h.HandleFrame(a, open, 9)
	}
	ask("ans", "req", "d")
	for range 4 { // all four are at the app before the change, so none of them arrives after it
		if ev := app.next(t); !asked(ev) {
			t.Fatalf("the app heard %v, want one of the four", ev)
		}
	}
	mine.take(t, a)
	if len(mine.results)+len(mine.requests)+len(mine.detail)+len(mine.end) != 0 {
		t.Fatalf("refused before the change: %+v", mine)
	}

	pub(&p2pv1.OwnPhones{Peers: []string{"theirs"}, Undecided: []string{"mine"}}, "b")
	mine.take(t, a)
	if mine.own != ownUndecided || !mine.none() || len(mine.relays) != 1 {
		t.Errorf("moved out: %+v", mine)
	}
	if !slices.Equal(mine.results, []string{"ans not_own_phone"}) || !slices.Equal(mine.requests, []string{"req not_own_phone"}) ||
		!slices.Equal(mine.detail, []string{phoneReasonNotOwn}) || !slices.Equal(mine.end, []string{"NOT_OWN_PHONE"}) {
		t.Errorf("what was open: %v %v %v %v", mine.results, mine.requests, mine.detail, mine.end)
	}
	theirs.take(t, b)
	if theirs.own != ownYes || !theirs.full() || !slices.Equal(theirs.items, []string{"a", "b"}) {
		t.Errorf("moved in: %+v, want every list on the same stream", theirs)
	}

	// Asked again after the change: refused as it arrives, and nothing reaches the app.
	ask("ans2", "req2", "d2")
	for quiet := false; !quiet; {
		select {
		case ev := <-app.events: // the terminal that ended with the change may still be released
			if asked(ev) {
				t.Fatalf("after the change the app heard %v", ev)
			}
		case <-time.After(20 * time.Millisecond):
			quiet = true
		}
	}
	if mine.take(t, a); len(mine.results) != 2 || len(mine.requests) != 2 || len(mine.detail) != 2 || len(mine.end) != 2 {
		t.Errorf("asked after the change: %+v", mine)
	}
	// And it is the same after a reconnect that says it holds the table.
	h.Detach(a)
	a, err := h.AttachResume("mine", "mine", "ios", false, h.seq, h.epoch)
	if err != nil {
		t.Fatal(err)
	}
	if s := new(screen).take(t, a); s.hello != ownUndecided || !s.none() {
		t.Errorf("after a reconnect: %+v", s)
	}
	pub(own(), "c")
	if theirs.take(t, b); theirs.own != ownNo || !theirs.none() {
		t.Errorf("nobody's phone: %+v", theirs)
	}
}

func TestOwnPhonesNeverWider(t *testing.T) {
	h, _, _ := ownRig(t)
	paired := []string{"mine", "theirs"}
	for name, c := range map[string]struct {
		req  *p2pv1.PublishItemsRequest
		code codes.Code
		says string
	}{
		"not said again":      {&p2pv1.PublishItemsRequest{PairedPeers: paired}, codes.FailedPrecondition, "own_phones"},
		"not paired":          {&p2pv1.PublishItemsRequest{PairedPeers: paired, OwnPhones: own("mine", "stranger")}, codes.InvalidArgument, `"stranger"`},
		"undecided, unpaired": {&p2pv1.PublishItemsRequest{PairedPeers: paired, OwnPhones: &p2pv1.OwnPhones{Undecided: []string{"stranger"}}}, codes.InvalidArgument, `"stranger"`},
		"in both":             {&p2pv1.PublishItemsRequest{PairedPeers: paired, OwnPhones: &p2pv1.OwnPhones{Peers: []string{"theirs"}, Undecided: []string{"theirs"}}}, codes.InvalidArgument, `"theirs"`},
		"twice":               {&p2pv1.PublishItemsRequest{PairedPeers: paired, OwnPhones: own("theirs", "theirs")}, codes.InvalidArgument, `"theirs"`},
	} {
		if _, err := h.Publish(c.req); status.Code(err) != c.code || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want %v with %s", name, err, c.code, c.says)
		}
		if !h.own.gets("mine") || h.own.gets("theirs") {
			t.Fatalf("%s: a refused call moved the phones", name)
		}
	}
	// A row that is refused alone does not lose the group on the way.
	big := item("big")
	big.Line = strings.Repeat("x", 2*PhoneMaxRow)
	if res := publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: paired, OwnPhones: own("mine"), Upserts: []*p2pv1.PhoneItem{big}}); len(res.Refused) != 1 || h.own.gets("theirs") {
		t.Errorf("refused %v, theirs served %v", res.Refused, h.own.gets("theirs"))
	}
	// An older app that takes over does not say it: it is refused with the reason, and the lists stay shut.
	watchApp(t, h)
	_, err := h.Publish(&p2pv1.PublishItemsRequest{PairedPeers: paired})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "after the gateway restarts") || h.own.gets("theirs") {
		t.Errorf("an older app after a newer one: %v, theirs served %v", err, h.own.gets("theirs"))
	}
	// After a restart nobody said it, and every paired phone is served as before.
	h = NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: paired, Upserts: []*p2pv1.PhoneItem{item("a")}})
	if s := new(screen).take(t, mustAttach(t, h, "theirs")); s.hello != p2pv1.PhoneOwn_PHONE_OWN_UNSPECIFIED || len(s.items) != 1 {
		t.Errorf("with an older app: %+v, want every paired phone served as before", s)
	}
}

// Another app that names other phones does not hand them the rows of the app before, and its own
// phones lose them too.
func TestOwnPhonesTakenOver(t *testing.T) {
	h, _, pub := ownRig(t)
	a, b := mustAttach(t, h, "mine"), mustAttach(t, h, "theirs")
	mine, theirs := new(screen).take(t, a), new(screen).take(t, b)
	watchApp(t, h)
	pub(own("mine", "theirs"), "new")
	if mine.take(t, a); !slices.Equal(mine.items, []string{"new"}) {
		t.Errorf("own phone holds %v, want the new app's row alone", mine.items)
	}
	if theirs.take(t, b); !slices.Equal(theirs.items, []string{"new"}) {
		t.Errorf("the phone that joined holds %v, want the new app's row alone", theirs.items)
	}
	pub(own("mine", "theirs"), "more") // from then on an update is an update
	if theirs.take(t, b); !slices.Equal(theirs.items, []string{"new", "more"}) {
		t.Errorf("after a second publish: %v", theirs.items)
	}
}

func TestOwnPhonesPush(t *testing.T) {
	a := newAPNS(t)
	p, _ := testPushSender(t, a)
	h := pushHub(t, p, "")
	paired := []string{"mine", "theirs"}
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: paired, OwnPhones: own("mine")})
	sendToken(t, h, "mine", []byte{0xab, 0xcd, 0x01}, pushEnvProd)
	sendToken(t, h, "theirs", []byte{0xab, 0xcd, 0x02}, pushEnvProd)
	h.mu.Lock()
	away := h.awayPeers()
	h.mu.Unlock()
	if !slices.Equal(away, []string{"mine"}) {
		t.Fatalf("woken: %v, want mine alone", away)
	}
	// A push that waited while its phone was moved out is not sent.
	if !h.getsPush("mine") || h.getsPush("theirs") || h.getsPush("stranger") {
		t.Error("getsPush does not follow the group")
	}
	p.send(pushJob{tokens: h.push.Load().tokens, peer: "theirs", tok: h.push.Load().tokens.m["theirs"], item: pushItem{hub: h, it: item("a")}})
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.got) != 0 { // send is not asynchronous: what it does is done
		t.Errorf("%d pushes went out to a phone that is not one's own", len(a.got))
	}
}
