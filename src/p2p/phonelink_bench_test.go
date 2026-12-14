package p2p

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"google.golang.org/protobuf/proto"
)

// BenchmarkPhoneAnswerForward is a phone's answer frame in and the app's AnswerReceived
// queued out (RFC 0052): a scan for the item and answer ids, the table lookups, one event.
// Every 64 frames (the hub's cap on answers waiting) the timer stops and the app's side is
// cleared, so the loop measures the hub and not the app.
func BenchmarkPhoneAnswerForward(b *testing.B) {
	h := NewPhoneHub("acme", "gw")
	var items []*p2pv1.PhoneItem
	for i := 0; i < 16; i++ {
		items = append(items, item(fmt.Sprint("item-", i)))
	}
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, Upserts: items, PairedPeers: []string{"phone"}}); err != nil {
		b.Fatal(err)
	}
	w := &phoneWatcher{ch: make(chan *p2pv1.WatchLinkResponse, phoneWatchQueue), taken: make(chan struct{})}
	h.watch = w
	c, err := h.Attach("phone", "phone", "ios", false, 0)
	if err != nil {
		b.Fatal(err)
	}
	for len(c.out) > 0 {
		<-c.out
	}
	for len(w.ch) > 0 {
		<-w.ch
	}
	frames := make([][]byte, phoneMaxPending)
	for i := range frames {
		frames[i], _ = proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Answer{Answer: &p2pv1.PhoneAnswer{
			ItemId: fmt.Sprint("item-", i%16), AnswerId: fmt.Sprintf("%064x", i),
			Signed: make([]byte, 400), Signature: make([]byte, 64), Signer: p2pv1.PhoneSigner_PHONE_SIGNER_P256_RAW}}})
	}
	b.SetBytes(int64(len(frames[0])))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%len(frames) == 0 && i > 0 {
			b.StopTimer()
			clear(h.pending)
			clear(h.perItem)
			for len(w.ch) > 0 {
				<-w.ch
			}
			b.StartTimer()
		}
		h.HandleFrame(c, frames[i%len(frames)])
	}
}

// BenchmarkPhoneItemsFanout is one item update to 1, 4 and 16 phones: one encode, the same
// slice queued to every phone, so the allocations do not grow with the phones.
func BenchmarkPhoneItemsFanout(b *testing.B) {
	for _, n := range []int{1, 4, 16} {
		for _, push := range []bool{false, true} { // push: p2p.phone.push on, every phone connected
			b.Run(fmt.Sprint(n, map[bool]string{false: "", true: "/push"}[push]), func(b *testing.B) {
				benchFanout(b, n, push)
			})
		}
	}
}

// BenchmarkPhonePublishAway is a new item published while the paired phone is away and holds a
// token: the cost of the wake (queue and rate gate), with the sender's worker stuck so no request is made.
func BenchmarkPhonePublishAway(b *testing.B) {
	s := newPushSender(nil, "k", "t", "topic", &http.Client{})
	s.hosts = map[string]string{} // no host: the worker drops the one job it gets, no request leaves
	b.Cleanup(s.Close)
	h := NewPhoneHub("acme", "gw")
	h.SetPush(s, "")
	h.push.Load().tokens.set("p1", []byte{1}, pushEnvProd)
	reqs := make([]*p2pv1.PublishItemsRequest, 2)
	for i := range reqs {
		reqs[i] = &p2pv1.PublishItemsRequest{Upserts: []*p2pv1.PhoneItem{item(fmt.Sprint("i", i))}, PairedPeers: []string{"p1"}}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reqs[i&1].ResolvedIds = []string{fmt.Sprint("i", (i+1)&1)}
		if _, err := h.Publish(reqs[i&1]); err != nil {
			b.Fatal(err)
		}
	}
}

func benchFanout(b *testing.B, n int, push bool) {
	h := NewPhoneHub("acme", "gw")
	if push {
		s := newPushSender(nil, "k", "t", "topic", nil)
		b.Cleanup(s.Close)
		h.SetPush(s, "")
	}
	var peers []string
	for i := 0; i < n; i++ {
		peers = append(peers, fmt.Sprint("phone-", i))
	}
	req := &p2pv1.PublishItemsRequest{Upserts: []*p2pv1.PhoneItem{item("item-1")}, PairedPeers: peers}
	if _, err := h.Publish(req); err != nil {
		b.Fatal(err)
	}
	var conns []*PhoneConn
	for _, p := range peers {
		c, err := h.Attach(p, p, "ios", false, 0)
		if err != nil {
			b.Fatal(err)
		}
		for len(c.out) > 0 {
			<-c.out
		}
		conns = append(conns, c)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := h.Publish(req); err != nil {
			b.Fatal(err)
		}
		for _, c := range conns { // the phone stream's side: take the frame
			<-c.out
		}
	}
}

// BenchmarkVerifyPhoneAnswer is the terminal app's check of one answer: P-256 over the
// domain digest, low s. The gateway never runs it.
func BenchmarkVerifyPhoneAnswer(b *testing.B) {
	key, pub := phoneKey(b)
	signed := make([]byte, 400)
	sig, err := SignDomain(key, PhoneAnswerDomain, signed)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !VerifyPhoneAnswer(pub, signed, sig) {
			b.Fatal("does not verify")
		}
	}
}

// BenchmarkPhoneAnswerText is the terminal app's text rule on one answer with a 500 character
// text (RFC 0052), run after BenchmarkVerifyPhoneAnswer's check. The gateway never runs it.
func BenchmarkPhoneAnswerText(b *testing.B) {
	signed := []byte(`{"code":"reply","item":"a","text":"` + strings.Repeat("x", PhoneMaxText) + `","v":1}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := PhoneAnswerText(signed); err != nil {
			b.Fatal(err)
		}
	}
}

// The stream loop's per-frame limiter (a one-slot cellLimit): no lock, no allocation.
func BenchmarkPhoneRate(b *testing.B) {
	r := newPhoneRate(phoneAnswerRate, phoneAnswerBurst)
	b.ReportAllocs()
	var now int64
	for b.Loop() {
		now += int64(time.Second) / phoneAnswerRate
		r.allowOne(now)
	}
}

// A phone's stream open before hello: the count and its release (two lock takes).
func BenchmarkPhoneOpenCount(b *testing.B) {
	h := NewPhoneHub("acme", "gw")
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{PairedPeers: []string{"phone"}, Snapshot: true}); err != nil {
		b.Fatal(err)
	}
	noEvict := func() {}
	b.ReportAllocs()
	for b.Loop() {
		h.Opened(h.Open("phone", noEvict))
	}
}

// BenchmarkPhoneAgentsFanout is a 256-row agents snapshot to 1, 4 and 16 phones (RFC 0052,
// step 8): one encode, the same slice queued to every phone. The table changes each round (the
// same table is not sent twice), by one row's since_ms.
func BenchmarkPhoneAgentsFanout(b *testing.B) {
	for _, n := range []int{1, 4, 16} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			h := NewPhoneHub("acme", "gw")
			var peers []string
			for i := 0; i < n; i++ {
				peers = append(peers, fmt.Sprint("phone-", i))
			}
			if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: peers}); err != nil {
				b.Fatal(err)
			}
			h.watch = &phoneWatcher{ch: make(chan *p2pv1.WatchLinkResponse, phoneWatchQueue), taken: make(chan struct{})}
			var conns []*PhoneConn
			for _, p := range peers {
				c, err := h.Attach(p, p, "ios", false, 0)
				if err != nil {
					b.Fatal(err)
				}
				for len(c.out) > 0 {
					<-c.out
				}
				conns = append(conns, c)
			}
			agents := make([]*p2pv1.PhoneAgent, 256)
			for i := range agents {
				agents[i] = &p2pv1.PhoneAgent{Id: fmt.Sprintf("tab-%03d", i), Name: "builder", Machine: "mac", Project: "ahto",
					State: p2pv1.AgentState_AGENT_STATE_WORKING, SinceMs: 1700000000000, Harness: "claude", Model: "sonnet"}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				agents[0].SinceMs = int64(i)
				if err := h.PublishAgents(agents); err != nil {
					b.Fatal(err)
				}
				for _, c := range conns {
					<-c.out
				}
			}
		})
	}
}

// BenchmarkPhoneAttachWithAgents is a phone's connect when a table and a status are held: the
// two extra frames are the held slices, queued without a copy.
func BenchmarkPhoneAttachWithAgents(b *testing.B) {
	h := NewPhoneHub("acme", "gw")
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"phone"}}); err != nil {
		b.Fatal(err)
	}
	h.watch = &phoneWatcher{ch: make(chan *p2pv1.WatchLinkResponse, phoneWatchQueue), taken: make(chan struct{})}
	if err := h.PublishAgents([]*p2pv1.PhoneAgent{{Id: "a", State: 1}}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		c, err := h.Attach("phone", "phone", "ios", false, 0)
		if err != nil {
			b.Fatal(err)
		}
		h.Detach(c)
	}
}
