package p2p

import (
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// Why an item closed reaches the phone as the app said it, also beside a row refused for its
// length; a word the gateway does not know arrives empty and costs the update nothing.
func TestPhoneResolvedWhy(t *testing.T) {
	h, c, _ := requestHub(t, true)
	up := func(ids ...string) (l []*p2pv1.PhoneItem) {
		for _, id := range ids {
			l = append(l, item(id))
		}
		return l
	}
	why := func(id, why, by string) *p2pv1.ResolvedItem {
		return &p2pv1.ResolvedItem{Id: id, Why: why, ReplacedBy: by}
	}
	pub := func(req *p2pv1.PublishItemsRequest) *p2pv1.ItemsUpdate {
		t.Helper()
		req.PairedPeers = []string{"phone"}
		publish(t, h, req)
		return phoneFrameOf(t, c).GetItems()
	}
	pub(&p2pv1.PublishItemsRequest{Upserts: up("a", "b", "c", "d", "e", "f", "g", "h")})
	var ids []string
	var list []*p2pv1.ResolvedItem
	for i, w := range []string{"answered", "dismissed", "withdrawn", "replaced", "agent_gone", "expired"} {
		id := string(rune('a' + i))
		ids, list = append(ids, id), append(list, why(id, w, map[string]string{"replaced": "new"}[w]))
	}
	want := proto.CloneOf(&p2pv1.ItemsUpdate{Resolved: list}).GetResolved()
	got := pub(&p2pv1.PublishItemsRequest{ResolvedIds: ids, Resolved: list, Upserts: []*p2pv1.PhoneItem{item("new"), {Id: "long", Line: strings.Repeat("x", PhoneMaxRow)}}})
	if !proto.Equal(&p2pv1.ItemsUpdate{Resolved: got.GetResolved()}, &p2pv1.ItemsUpdate{Resolved: want}) {
		t.Errorf("the phone got %v, want %v", got.GetResolved(), want)
	}
	if n := len(got.GetResolvedIds()); n != len(ids)+1 || got.GetResolvedIds()[n-1] != "long" {
		t.Errorf("resolved_ids = %v", got.GetResolvedIds())
	}
	got = pub(&p2pv1.PublishItemsRequest{ResolvedIds: []string{"g"}, Resolved: []*p2pv1.ResolvedItem{why("g", "a_newer_word", "")}, Upserts: up("i")})
	if r := got.GetResolved(); len(r) != 1 || r[0].GetId() != "g" || r[0].GetWhy() != "" || len(got.GetUpserts()) != 1 {
		t.Errorf("an unknown word: %v", got)
	}
	// Without the list the phone's frame is the one it was.
	got = pub(&p2pv1.PublishItemsRequest{ResolvedIds: []string{"h"}})
	if !proto.Equal(got, &p2pv1.ItemsUpdate{Seq: h.seq, ResolvedIds: []string{"h"}}) {
		t.Errorf("without reasons: %v", got)
	}
}

func TestPhoneResolvedRefusals(t *testing.T) {
	long := strings.Repeat("x", phoneMaxID+1)
	many := &p2pv1.PublishItemsRequest{}
	for i := range PhoneMaxItems + 1 {
		many.Resolved = append(many.Resolved, &p2pv1.ResolvedItem{Id: fmt.Sprint(i)})
	}
	one := func(ids []string, l ...*p2pv1.ResolvedItem) *p2pv1.PublishItemsRequest {
		return &p2pv1.PublishItemsRequest{ResolvedIds: ids, Resolved: l, Upserts: []*p2pv1.PhoneItem{item("new")}}
	}
	for name, tc := range map[string]struct {
		req  *p2pv1.PublishItemsRequest
		code codes.Code
	}{
		"too many":                  {many, codes.ResourceExhausted},
		"not in resolved_ids":       {one([]string{"b"}, &p2pv1.ResolvedItem{Id: "a"}), codes.InvalidArgument},
		"twice":                     {one([]string{"a"}, &p2pv1.ResolvedItem{Id: "a"}, &p2pv1.ResolvedItem{Id: "a"}), codes.InvalidArgument},
		"no id":                     {one([]string{""}, &p2pv1.ResolvedItem{}), codes.InvalidArgument},
		"a long id":                 {one([]string{long}, &p2pv1.ResolvedItem{Id: long}), codes.InvalidArgument},
		"an id not UTF-8":           {one([]string{bad}, &p2pv1.ResolvedItem{Id: bad}), codes.InvalidArgument},
		"a long replaced_by":        {one([]string{"a"}, &p2pv1.ResolvedItem{Id: "a", ReplacedBy: long}), codes.InvalidArgument},
		"a replaced_by not UTF-8":   {one([]string{"a"}, &p2pv1.ResolvedItem{Id: "a", ReplacedBy: bad}), codes.InvalidArgument},
		"the longest ids are taken": {one([]string{long[1:]}, &p2pv1.ResolvedItem{Id: long[1:], ReplacedBy: long[1:]}), codes.OK},
	} {
		h := NewPhoneHub("acme", "gw")
		if _, err := h.Publish(tc.req); status.Code(err) != tc.code {
			t.Errorf("%s: %v, want %v", name, err, tc.code)
		}
		if want := map[bool]int{true: 1}[tc.code == codes.OK]; h.Items() != want {
			t.Errorf("%s: the table holds %d items, want %d", name, h.Items(), want)
		}
	}
}

// An update that fits one frame only without its reasons goes without them: the phone must
// learn what closed, not why.
func TestPhoneResolvedLeavesAFullFrame(t *testing.T) {
	h, c, _ := requestHub(t, true)
	req := &p2pv1.PublishItemsRequest{PairedPeers: []string{"phone"}}
	id := func(i int) string { return fmt.Sprintf("%0*d", phoneMaxID, i) }
	for i := range 80 {
		it := item(fmt.Sprint("up", i))
		it.Line = strings.Repeat("x", PhoneMaxRow-200)
		req.Upserts = append(req.Upserts, it)
	}
	for i := range PhoneMaxItems {
		req.ResolvedIds = append(req.ResolvedIds, id(i))
		req.Resolved = append(req.Resolved, &p2pv1.ResolvedItem{Id: id(i), Why: "replaced", ReplacedBy: id(i + 1000)})
	}
	publish(t, h, req)
	b := <-c.Frames()
	var f p2pv1.PhoneFrame
	if err := proto.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	got := f.GetItems()
	if len(b) > PhoneMaxFrame || len(got.GetResolved()) != 0 || len(got.GetResolvedIds()) != PhoneMaxItems || len(got.GetUpserts()) != 80 {
		t.Fatalf("a frame of %d bytes with %d reasons, %d closed, %d rows", len(b), len(got.GetResolved()), len(got.GetResolvedIds()), len(got.GetUpserts()))
	}
}

// A locked Mac is told apart from one that allows nothing; the app's end and the gateway's own
// switch both take it back.
func TestPhoneOffersMacLocked(t *testing.T) {
	h, c, _ := requestHub(t, true)
	if err := h.PublishOffers(&p2pv1.PhoneOffers{MacLocked: true}); err != nil {
		t.Fatal(err)
	}
	if got := phoneFrameOf(t, c).GetOffers(); !proto.Equal(got, &p2pv1.PhoneOffers{MacLocked: true, RequestsOn: true}) {
		t.Fatalf("locked: %v", got)
	}
	h.mu.Lock()
	h.clearPublished()
	h.mu.Unlock()
	if got := phoneFrameOf(t, c).GetOffers(); got == nil || got.GetMacLocked() {
		t.Fatalf("after the app left: %v", got)
	}
	off, c2, _ := requestHub(t, false)
	if err := off.PublishOffers(&p2pv1.PhoneOffers{MacLocked: true}); err != nil {
		t.Fatal(err)
	}
	if got := phoneFrameOf(t, c2).GetOffers(); got == nil || got.GetMacLocked() {
		t.Fatalf("with requests off: %v", got)
	}
}
