package p2p

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// newViewRig is a termRig with views on too.
func newViewRig(t *testing.T, peers ...string) *termRig {
	t.Helper()
	r := newTermRig(t, peers...)
	r.h.setViews(true)
	return r
}

func viewsOf(ids ...string) []*p2pv1.PhoneView {
	var vs []*p2pv1.PhoneView
	for _, id := range ids {
		vs = append(vs, &p2pv1.PhoneView{Id: id, Kind: "thread", Title: "talk " + id, Line: "last line"})
	}
	return vs
}

func (r *termRig) offer(t *testing.T, phones []string, ids ...string) {
	t.Helper()
	if err := r.h.PublishViews(viewsOf(ids...), phones); err != nil {
		t.Fatal(err)
	}
}

func (r *termRig) openView(c *PhoneConn, o *p2pv1.PhoneViewOpen) {
	b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_ViewOpen{ViewOpen: o}})
	r.h.HandleFrame(c, b, 23)
}

// openedView has the phone open view under its own id and returns the hub's id the app was told.
func (r *termRig) openedView(t *testing.T, c *PhoneConn, id, view string) string {
	t.Helper()
	r.openView(c, &p2pv1.PhoneViewOpen{RequestId: id, ViewId: view})
	ev := r.app.next(t).GetViewRequested()
	if ev == nil || ev.ViewId != view || ev.FromPeer != c.Peer || ev.RequestId == "" || ev.RequestId == id {
		t.Fatalf("event = %v", ev)
	}
	return ev.RequestId
}

func (r *termRig) released(t *testing.T, req string, end p2pv1.TerminalEnd) {
	t.Helper()
	if e := r.app.next(t).GetViewReleased(); e.GetRequestId() != req || e.GetEnd() != end {
		t.Fatalf("released = %v, want %v", e, end)
	}
}

func (r *termRig) openViews() (n int) {
	r.h.mu.Lock()
	defer r.h.mu.Unlock()
	for _, q := range r.h.reqs {
		if q.view {
			n++
		}
	}
	return n
}

func viewPush(h *PhoneHub, req, view string, seq uint64, data string) (bool, p2pv1.TerminalEnd, error) {
	return h.PushViewPart(view, &p2pv1.PhoneViewPart{ViewId: view, RequestId: req, Seq: seq, Data: []byte(data)})
}

func mustViewPush(t *testing.T, h *PhoneHub, req, view string, seq uint64, data string) {
	t.Helper()
	if ok, end, err := viewPush(h, req, view, seq, data); err != nil || !ok {
		t.Fatalf("push %d: accepted %v, end %v, err %v", seq, ok, end, err)
	}
}

func wantList(t *testing.T, f *p2pv1.PhoneFrame, ids ...string) {
	t.Helper()
	l := f.GetViews()
	if l == nil || len(l.Views) != len(ids) {
		t.Fatalf("frame = %v, want the views %v", f, ids)
	}
	for i, id := range ids {
		if l.Views[i].Id != id {
			t.Fatalf("view %d = %q, want %q", i, l.Views[i].Id, id)
		}
	}
}

func wantViewEnd(t *testing.T, f *p2pv1.PhoneFrame, id string, end p2pv1.TerminalEnd) *p2pv1.PhoneViewPart {
	t.Helper()
	p := f.GetViewPart()
	if p == nil || p.RequestId != id || p.End != end || len(p.Data) != 0 {
		t.Fatalf("frame = %v, want %q to end with %v", f, id, end)
	}
	return p
}

func TestPhoneViewsOpenStreamClose(t *testing.T) {
	r := newViewRig(t)
	r.offer(t, []string{"phone"}, "v1")
	wantList(t, termOf(t, r.phone), "v1")
	r.openView(r.phone, &p2pv1.PhoneViewOpen{RequestId: "mine", ViewId: "v1", Live: true, Before: "b", After: "a", Item: "i"})
	ev := r.app.next(t).GetViewRequested()
	want := &p2pv1.ViewRequested{RequestId: ev.GetRequestId(), ViewId: "v1", Live: true, Before: "b", After: "a", Item: "i", FromPeer: "phone"}
	if ev.GetRequestId() == "" || !proto.Equal(ev, want) {
		t.Fatalf("event = %v, want %v", ev, want)
	}
	for seq, data := range []string{"one", "two"} {
		mustViewPush(t, r.h, ev.RequestId, "v1", uint64(seq), data)
		p := termOf(t, r.phone).GetViewPart()
		if !proto.Equal(p, &p2pv1.PhoneViewPart{ViewId: "v1", RequestId: "mine", Seq: uint64(seq), Data: []byte(data)}) {
			t.Fatalf("part = %v", p)
		}
	}
	b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_ViewClose{ViewClose: &p2pv1.PhoneViewClose{RequestId: "mine"}}})
	r.h.HandleFrame(r.phone, b, 24)
	r.released(t, ev.RequestId, endClosed)
	if ok, end, err := viewPush(r.h, ev.RequestId, "v1", 2, "late"); ok || end != endClosed || err != nil {
		t.Fatalf("a push after the close: %v %v %v", ok, end, err)
	}
	// The app's own end is the last part.
	req := r.openedView(t, r.phone, "next", "v1")
	if ok, _, err := r.h.PushViewPart("v1", &p2pv1.PhoneViewPart{ViewId: "v1", RequestId: req, End: endClosed}); !ok || err != nil {
		t.Fatalf("end: %v %v", ok, err)
	}
	wantViewEnd(t, termOf(t, r.phone), "next", endClosed)
	noFrame(t, r.phone)
	if n := r.openViews(); n != 0 {
		t.Fatalf("%d requests left", n)
	}
}

// A phone the app did not name gets no list, now or when it connects, and the same answer for a
// view that exists as for one that does not. The app hears nothing of it.
func TestPhoneViewsOnlyForNamedPhones(t *testing.T) {
	r := newViewRig(t, "mine", "other")
	other := r.attach(t, "other")
	r.offer(t, []string{"mine"}, "v1")
	wantList(t, termOf(t, r.phone), "v1")
	noFrame(t, other)
	var answers []*p2pv1.PhoneViewPart
	for _, view := range []string{"v1", "nobody published this"} {
		r.openView(other, &p2pv1.PhoneViewOpen{RequestId: "q", ViewId: view})
		p := wantViewEnd(t, termOf(t, other), "q", endUnshared)
		p.ViewId = ""
		answers = append(answers, p)
	}
	if !proto.Equal(answers[0], answers[1]) {
		t.Errorf("not for this phone %v, not there %v", answers[0], answers[1])
	}
	noEvent(t, r.app)
	late := r.attach(t, "other")
	noFrame(t, late)
	again := mustAttach(t, r.h, "mine")
	termOf(t, again)
	termOf(t, again)
	wantList(t, termOf(t, again), "v1")
}

// No phones is nobody, never everybody, and it takes back what a phone has.
func TestPhoneViewsNoPhonesIsNobody(t *testing.T) {
	r := newViewRig(t)
	r.offer(t, nil, "v1")
	noFrame(t, r.phone)
	r.openView(r.phone, &p2pv1.PhoneViewOpen{RequestId: "q", ViewId: "v1"})
	wantViewEnd(t, termOf(t, r.phone), "q", endUnshared)
	for name, take := range map[string]func(){
		"no phones": func() { r.offer(t, nil, "v1") },
		"no views":  func() { r.offer(t, []string{"phone"}) },
	} {
		r.offer(t, []string{"phone"}, "v1")
		wantList(t, termOf(t, r.phone), "v1")
		req := r.openedView(t, r.phone, name, "v1")
		take()
		wantViewEnd(t, termOf(t, r.phone), name, endUnshared)
		wantList(t, termOf(t, r.phone))
		r.released(t, req, endUnshared)
		noFrame(t, r.phone)
	}
}

// Both lists change in one step: the phone taken off loses its list and its open view at once, and
// the one that stays hears nothing and goes on.
func TestPhoneViewsPhoneTakenOff(t *testing.T) {
	r := newViewRig(t, "a", "b")
	b := r.attach(t, "b")
	r.offer(t, []string{"a", "b"}, "v1", "v2")
	wantList(t, termOf(t, r.phone), "v1", "v2")
	wantList(t, termOf(t, b), "v1", "v2")
	stays, goes := r.openedView(t, r.phone, "qa", "v1"), r.openedView(t, b, "qb", "v1")
	r.offer(t, []string{"a"}, "v1", "v2")
	wantViewEnd(t, termOf(t, b), "qb", endUnshared)
	wantList(t, termOf(t, b))
	r.released(t, goes, endUnshared)
	noFrame(t, r.phone)
	mustViewPush(t, r.h, stays, "v1", 0, "x")
	termOf(t, r.phone)
	r.offer(t, []string{"a"}, "v2") // a view taken away ends the requests on it, and the list follows
	wantViewEnd(t, termOf(t, r.phone), "qa", endUnshared)
	wantList(t, termOf(t, r.phone), "v2")
	r.released(t, stays, endUnshared)
}

// A phone that was removed is on no list when it is paired again, also under the same id.
func TestPhoneViewsPairedAgain(t *testing.T) {
	r := newViewRig(t)
	r.offer(t, []string{"phone"}, "v1")
	wantList(t, termOf(t, r.phone), "v1")
	req := r.openedView(t, r.phone, "q", "v1")
	pair := func(seq uint64, peers ...string) {
		publish(t, r.h, &p2pv1.PublishItemsRequest{Snapshot: true, Seq: seq, PairedPeers: peers})
	}
	pair(2)
	r.released(t, req, endRevoked)
	r.app.next(t) // the phone is gone
	pair(3, "phone", "new")
	for _, peer := range []string{"phone", "new"} {
		c := r.attach(t, peer)
		noFrame(t, c)
		r.openView(c, &p2pv1.PhoneViewOpen{RequestId: "q", ViewId: "v1"})
		wantViewEnd(t, termOf(t, c), "q", endUnshared)
	}
	noEvent(t, r.app)
}

// What one network offers a phone is not offered to it by another.
func TestPhoneViewsTwoNetworks(t *testing.T) {
	home, work := newViewRig(t), newViewRig(t)
	home.offer(t, []string{"phone"}, "v1")
	wantList(t, termOf(t, home.phone), "v1")
	noFrame(t, work.phone)
	work.openView(work.phone, &p2pv1.PhoneViewOpen{RequestId: "q", ViewId: "v1"})
	wantViewEnd(t, termOf(t, work.phone), "q", endUnshared)
	req := home.openedView(t, home.phone, "q", "v1")
	work.offer(t, []string{"phone"}, "v1")
	wantList(t, termOf(t, work.phone), "v1")
	if ok, end, err := viewPush(work.h, req, "v1", 0, "x"); ok || end != endClosed || err != nil {
		t.Fatalf("a request of the other network: %v %v %v", ok, end, err)
	}
	noFrame(t, work.phone)
}

// When the app is gone or the switch goes off, the views, the phones and the open requests are too.
func TestPhoneViewsGone(t *testing.T) {
	for name, tc := range map[string]struct {
		stop func(*testing.T, *termRig)
		end  p2pv1.TerminalEnd
	}{
		"the app is gone":  {func(t *testing.T, r *termRig) { r.app.cancel(); endWatch(t, r.app) }, endStopped},
		"another app came": {func(t *testing.T, r *termRig) { watchApp(t, r.h) }, endStopped},
		"switched off":     {func(_ *testing.T, r *termRig) { r.h.setViews(false) }, endDisabled},
	} {
		t.Run(name, func(t *testing.T) {
			r := newViewRig(t)
			r.offer(t, []string{"phone"}, "v1")
			wantList(t, termOf(t, r.phone), "v1")
			r.openedView(t, r.phone, "q", "v1")
			tc.stop(t, r)
			wantViewEnd(t, termOf(t, r.phone), "q", tc.end)
			wantList(t, termOf(t, r.phone))
			if n := r.openViews(); n != 0 || r.h.views.frame != nil || len(r.h.views.phones) != 0 {
				t.Fatalf("left: %d requests, %+v", n, r.h.views)
			}
			r.h.setViews(true) // coming back on offers nothing by itself
			noFrame(t, r.phone)
		})
	}
	r := newTermRig(t) // off, as it starts
	if err := r.h.PublishViews(viewsOf("v1"), []string{"phone"}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "p2p.phone.views") {
		t.Errorf("a publish with views off: %v", err)
	}
	if _, _, err := viewPush(r.h, "x", "v1", 0, "x"); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("a push with views off: %v", err)
	}
	r.openView(r.phone, &p2pv1.PhoneViewOpen{RequestId: "q", ViewId: "v1"})
	wantViewEnd(t, termOf(t, r.phone), "q", endDisabled)
}

// A refused open takes no place, and terminals and views do not take each other's.
func TestPhoneViewsLimits(t *testing.T) {
	peers := []string{"p0", "p1", "p2", "p3", "p4", "p5"}
	r := newViewRig(t, peers...)
	r.share(t, "t1", "t2")
	r.offer(t, peers, "v1")
	conns := []*PhoneConn{r.phone}
	for _, p := range peers[1:] {
		conns = append(conns, mustAttach(t, r.h, p))
		r.app.next(t)
	}
	drain := func(c *PhoneConn) (last *p2pv1.PhoneFrame) {
		for len(c.Frames()) > 0 {
			last = termOf(t, c)
		}
		return last
	}
	c := conns[0]
	r.opened(t, c, "t1")
	r.opened(t, c, "t2")
	drain(c)
	for i := range 5 {
		r.openView(c, &p2pv1.PhoneViewOpen{RequestId: fmt.Sprint("bad", i), ViewId: "nope"})
		wantViewEnd(t, termOf(t, c), fmt.Sprint("bad", i), endUnshared)
	}
	for i := range phoneMaxViewsPerPhone {
		r.openedView(t, c, fmt.Sprint("q", i), "v1")
	}
	r.openView(c, &p2pv1.PhoneViewOpen{RequestId: "over", ViewId: "v1"})
	wantViewEnd(t, termOf(t, c), "over", endPhoneCap)
	n := phoneMaxViewsPerPhone
	for _, c := range conns[1:] {
		drain(c)
		for i := range phoneMaxViewsPerPhone {
			if n == phoneMaxViewsPerNet {
				r.openView(c, &p2pv1.PhoneViewOpen{RequestId: "over", ViewId: "v1"})
				wantViewEnd(t, termOf(t, c), "over", endNetCap)
				noEvent(t, r.app)
				r.opened(t, c, "t1") // sixteen views leave the terminals their eight
				return
			}
			r.openedView(t, c, fmt.Sprint("q", i), "v1")
			n++
		}
	}
	t.Fatal("the network's limit was not reached")
}

// One request id has one answer: used twice, the open request ends with the refusal.
func TestPhoneViewsIDTwice(t *testing.T) {
	r := newViewRig(t)
	r.offer(t, []string{"phone"}, "v1")
	termOf(t, r.phone)
	for _, view := range []string{"v1", "not offered"} {
		req := r.openedView(t, r.phone, "q", "v1")
		r.openView(r.phone, &p2pv1.PhoneViewOpen{RequestId: "q", ViewId: view})
		wantViewEnd(t, termOf(t, r.phone), "q", endAlready)
		r.released(t, req, endAlready)
		noFrame(t, r.phone)
		if n := r.openViews(); n != 0 {
			t.Fatalf("%s: %d requests left", view, n)
		}
	}
}

// Two parts wait for a phone at most, counted apart from terminal output; the third ends the view.
// A part counts by its data, and more than a second's allowance ends it as well.
func TestPhoneViewsSlow(t *testing.T) {
	r := newViewRig(t)
	r.share(t, "t1")
	r.offer(t, []string{"phone"}, "v1")
	termOf(t, r.phone)
	termOf(t, r.phone)
	tr := r.opened(t, r.phone, "t1")
	mustTermPush(t, r.h, tr, "t1", 0, "screen")
	mustTermPush(t, r.h, tr, "t1", 1, "more")
	req := r.openedView(t, r.phone, "q", "v1")
	mustViewPush(t, r.h, req, "v1", 0, "a")
	mustViewPush(t, r.h, req, "v1", 1, "b")
	if ok, end, err := viewPush(r.h, req, "v1", 2, "c"); ok || end != endSlow || err != nil {
		t.Fatalf("the third part: %v %v %v", ok, end, err)
	}
	r.released(t, req, endSlow)
	for range 4 {
		termOf(t, r.phone)
	}
	if p := wantViewEnd(t, termOf(t, r.phone), "q", endSlow); p.Seq != 2 {
		t.Errorf("the end's seq = %d, want 2", p.Seq)
	}
	if a, b := r.phone.termQueued.Load(), r.phone.viewQueued.Load(); a != 0 || b != 0 {
		t.Errorf("still counted: %d terminal frames, %d parts", a, b)
	}

	now := time.Now()
	r.h.now = func() time.Time { return now }
	req = r.openedView(t, r.phone, "full", "v1")
	part := strings.Repeat("x", PhoneMaxViewData)
	for seq := range uint64(phoneTermRate / PhoneMaxViewData) {
		mustViewPush(t, r.h, req, "v1", seq, part)
		termOf(t, r.phone)
	}
	if ok, end, _ := viewPush(r.h, req, "v1", 4, "x"); ok || end != endSlow {
		t.Fatalf("over the rate: %v %v", ok, end)
	}
}

func TestPhoneViewsRelayed(t *testing.T) {
	r := newViewRig(t)
	c, err := r.h.Attach("phone", "p", "ios", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	r.app.next(t)
	r.offer(t, []string{"phone"}, "v1")
	for range 3 {
		termOf(t, c)
	}
	r.openView(c, &p2pv1.PhoneViewOpen{RequestId: "q", ViewId: "v1"})
	ev := r.app.next(t).GetViewRequested()
	if !ev.GetRelayed() || r.h.reqs[ev.RequestId].rate != phoneTermRateRelayed {
		t.Fatalf("event = %v, rate %d", ev, r.h.reqs[ev.RequestId].rate)
	}
}

// Every length is checked, the held list stays when a call is refused, and no error repeats what it
// was given.
func TestPhoneViewsCaps(t *testing.T) {
	r := newViewRig(t)
	r.offer(t, []string{"phone"}, "v1")
	termOf(t, r.phone)
	long := func(n int) string { return strings.Repeat("s", n) }
	view := func(f func(*p2pv1.PhoneView)) []*p2pv1.PhoneView {
		v := &p2pv1.PhoneView{Id: "secret", Kind: "thread"}
		f(v)
		return []*p2pv1.PhoneView{v}
	}
	many := func(n int) (ids []string) {
		for i := range n {
			ids = append(ids, fmt.Sprint("id", i))
		}
		return ids
	}
	mine := []string{"phone"}
	for name, tc := range map[string]struct {
		views  []*p2pv1.PhoneView
		phones []string
		code   codes.Code
	}{
		"no id":           {view(func(v *p2pv1.PhoneView) { v.Id = "" }), mine, codes.InvalidArgument},
		"long id":         {view(func(v *p2pv1.PhoneView) { v.Id = long(129) }), mine, codes.InvalidArgument},
		"bad id":          {view(func(v *p2pv1.PhoneView) { v.Id = "\xff" }), mine, codes.InvalidArgument},
		"twice":           {viewsOf("secret", "secret"), mine, codes.InvalidArgument},
		"empty":           {[]*p2pv1.PhoneView{nil}, mine, codes.InvalidArgument},
		"no kind":         {view(func(v *p2pv1.PhoneView) { v.Kind = "" }), mine, codes.InvalidArgument},
		"long kind":       {view(func(v *p2pv1.PhoneView) { v.Kind = long(33) }), mine, codes.InvalidArgument},
		"long agent":      {view(func(v *p2pv1.PhoneView) { v.AgentId = long(129) }), mine, codes.InvalidArgument},
		"long title":      {view(func(v *p2pv1.PhoneView) { v.Title = long(61) }), mine, codes.InvalidArgument},
		"long project":    {view(func(v *p2pv1.PhoneView) { v.Project = long(61) }), mine, codes.InvalidArgument},
		"long line":       {view(func(v *p2pv1.PhoneView) { v.Line = long(161) }), mine, codes.InvalidArgument},
		"long why_not":    {view(func(v *p2pv1.PhoneView) { v.WhyNot = long(33) }), mine, codes.InvalidArgument},
		"before 1970":     {view(func(v *p2pv1.PhoneView) { v.LineMs = -1 }), mine, codes.InvalidArgument},
		"too many views":  {viewsOf(many(129)...), mine, codes.ResourceExhausted},
		"too many phones": {viewsOf("v"), many(33), codes.ResourceExhausted},
		"a phone twice":   {viewsOf("v"), []string{"secret", "secret"}, codes.InvalidArgument},
		"an empty phone":  {viewsOf("v"), []string{""}, codes.InvalidArgument},
		"a long phone":    {viewsOf("v"), []string{long(129)}, codes.InvalidArgument},
	} {
		if err := r.h.PublishViews(tc.views, tc.phones); status.Code(err) != tc.code || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "sss") {
			t.Errorf("%s: %v, want %v and no content", name, err, tc.code)
		}
	}
	noFrame(t, r.phone)
	req := r.openedView(t, r.phone, "q", "v1") // the held list still stands
	for name, p := range map[string]*p2pv1.PhoneViewPart{
		"none":         nil,
		"no request":   {ViewId: "v1"},
		"other view":   {ViewId: "v2", RequestId: req},
		"too large":    {ViewId: "v1", RequestId: req, Data: make([]byte, PhoneMaxViewData+1)},
		"end and data": {ViewId: "v1", RequestId: req, Data: []byte("x"), End: endClosed},
	} {
		if _, _, err := r.h.PushViewPart("v1", p); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, o := range map[string]*p2pv1.PhoneViewOpen{
		"before": {Before: long(129)}, "after": {After: long(129)}, "item": {Item: long(129)},
	} {
		o.RequestId, o.ViewId = name, "v1"
		r.openView(r.phone, o)
		wantViewEnd(t, termOf(t, r.phone), name, endUnshared)
	}
	for _, o := range []*p2pv1.PhoneViewOpen{{ViewId: "v1"}, {RequestId: long(129), ViewId: "v1"}, {RequestId: "q2", ViewId: long(129)}} {
		r.openView(r.phone, o) // nothing that could be answered
	}
	noFrame(t, r.phone)
	noEvent(t, r.app)
	full := viewsOf(many(128)...) // the longest list fits one frame
	for _, v := range full {
		v.Id, v.AgentId, v.Kind, v.WhyNot = v.Id+long(100), long(128), long(32), long(32)
		v.Title, v.Project, v.Line = long(60), long(60), long(160)
	}
	if err := r.h.PublishViews(full, mine); err != nil {
		t.Errorf("a full list: %v", err)
	}
}

// Over a real stream: the list, a view with its parts, a close, and a frame over its size or of the
// gateway's own kind, which resets the stream.
func TestPhoneStreamViews(t *testing.T) {
	r := newPhoneRig(t)
	r.hub.setViews(true)
	s := r.mustDial(t, 0)
	mustRecv(t, s) // the table
	r.app.next(t)  // peer connected
	if err := r.hub.PublishViews(viewsOf("v1"), []string{r.kid.ID().String()}); err != nil {
		t.Fatal(err)
	}
	wantList(t, mustRecv(t, s), "v1")
	if err := s.OpenView(&p2pv1.PhoneViewOpen{RequestId: "q", ViewId: "v1", Live: true}); err != nil {
		t.Fatal(err)
	}
	ev := r.app.next(t).GetViewRequested()
	if ev == nil || ev.FromPeer != r.kid.ID().String() || !ev.Live {
		t.Fatalf("event = %v", ev)
	}
	mustViewPush(t, r.hub, ev.RequestId, "v1", 0, "part")
	if p := mustRecv(t, s).GetViewPart(); p.GetRequestId() != "q" || string(p.GetData()) != "part" {
		t.Fatalf("part = %v", p)
	}
	if err := s.CloseView("q"); err != nil {
		t.Fatal(err)
	}
	if e := r.app.next(t).GetViewReleased(); e.GetRequestId() != ev.RequestId || e.GetEnd() != endClosed {
		t.Fatalf("released = %v", e)
	}
	for name, f := range map[string]*p2pv1.PhoneFrame{
		"over 1 KiB":         {Body: &p2pv1.PhoneFrame_ViewOpen{ViewOpen: &p2pv1.PhoneViewOpen{RequestId: "q", ViewId: strings.Repeat("v", 1025)}}},
		"the gateway's part": {Body: &p2pv1.PhoneFrame_ViewPart{ViewPart: &p2pv1.PhoneViewPart{RequestId: "q", ViewId: "v1"}}},
		"the gateway's list": {Body: &p2pv1.PhoneFrame_Views{Views: &p2pv1.PhoneViews{Network: "acme"}}},
	} {
		s := r.mustDial(t, 0)
		if err := s.send(f); err != nil {
			t.Fatal(err)
		}
		for {
			got, err := s.Recv()
			if err != nil {
				break // reset
			}
			if got.GetViewPart() != nil {
				t.Errorf("%s: answered with %v", name, got)
			}
		}
		// The phone sees the reset before the gateway gives the place back, and a phone holds two.
		held := func() int {
			r.hub.mu.Lock()
			defer r.hub.mu.Unlock()
			return len(r.hub.conns)
		}
		for deadline := time.Now().Add(5 * time.Second); held() > 1; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: the gateway still holds %d streams", name, held())
			}
		}
	}
}

// BenchmarkPhoneViewPart is PushViewPart to the phone's write, as BenchmarkPhoneTerminalFrame is for
// a terminal: a part of 1 KiB, the rate made large so the loop measures the path.
func BenchmarkPhoneViewPart(b *testing.B) {
	h := NewPhoneHub("acme", "gw")
	h.viewsOn.Store(true)
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"phone"}}); err != nil {
		b.Fatal(err)
	}
	h.watch = &phoneWatcher{ch: make(chan *p2pv1.WatchLinkResponse, phoneWatchQueue), taken: make(chan struct{})}
	c, err := h.Attach("phone", "phone", "ios", false, 0)
	if err != nil {
		b.Fatal(err)
	}
	if err := h.PublishViews(viewsOf("v1"), []string{"phone"}); err != nil {
		b.Fatal(err)
	}
	for len(c.out) > 0 {
		<-c.out
	}
	p := &p2pv1.PhoneViewPart{ViewId: "v1", RequestId: "hub", Data: make([]byte, 1<<10)}
	h.reqs["hub"] = &termReq{id: "hub", terminal: "v1", view: true, phoneID: "mine", conn: c, rate: 1 << 40, tokens: 1 << 40}
	var buf []byte
	b.SetBytes(int64(len(p.Data)))
	b.ReportAllocs()
	for b.Loop() {
		if ok, _, err := h.PushViewPart("v1", p); !ok || err != nil {
			b.Fatal(ok, err)
		}
		p.Seq++
		out := <-c.out
		c.termTaken(out)
		buf = AppendFrame(buf[:0], out)
	}
}
