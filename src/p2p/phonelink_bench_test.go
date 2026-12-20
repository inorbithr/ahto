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
		h.HandleFrame(c, frames[i%len(frames)], 0)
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
	h.push.Load().tokens.set("p1", []byte{1}, pushEnvProd, nil)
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

// BenchmarkPhonePushBuild is the send path's payload build for one phone: the generic body (what
// main sends), and the sealed one with a short and a very long title.
func BenchmarkPhonePushBuild(b *testing.B) {
	priv, err := pushKEM.GenerateKey()
	if err != nil {
		b.Fatal(err)
	}
	seal := priv.PublicKey().Bytes()
	h := NewPhoneHub("acme", "gw")
	h.setFingerprint(func() string { return "9f2c4e7a1b3d5c6e8a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f708192a3b4c5" })
	short := pushItem{hub: h, it: &p2pv1.PhoneItem{Id: "item-7f3a", Project: "ahto", Title: "Allow go test ./...?", Kind: "permission_prompt"}}
	long := pushItem{hub: h, it: &p2pv1.PhoneItem{Id: "item-7f3a", Project: "ahto", Title: strings.Repeat("a", 20000), Kind: "permission_prompt"}}
	for name, c := range map[string]struct {
		it  pushItem
		tok pushToken
	}{
		"generic":     {short, pushToken{}},
		"sealed":      {short, pushToken{Seal: seal}},
		"sealed-long": {long, pushToken{Seal: seal}},
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if body, _ := c.it.build(c.tok); len(body) == 0 {
					b.Fatal("empty")
				}
			}
		})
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

// BenchmarkPhoneTerminalFrame is PushTerminalFrame to the phone's write (RFC 0052, step 9): the
// lookup of the request, the checks, one encode of the frame into the one buffer the phone's
// queue holds, the queue, and the writer's own framing copy (AppendFrame, as servePhone does).
// The rate bucket is made large so the loop measures the path and not the limit; the data is
// 1 KiB, a Term batch of 100 ms at a busy prompt.
func BenchmarkPhoneTerminalFrame(b *testing.B) {
	h := NewPhoneHub("acme", "gw")
	h.terminals.Store(true)
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"phone"}}); err != nil {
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
	if err := h.PublishShares([]*p2pv1.PhoneTerminal{{TerminalId: "t1"}}); err != nil {
		b.Fatal(err)
	}
	<-c.out
	open, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_TerminalOpen{TerminalOpen: &p2pv1.TerminalOpen{TerminalId: "t1"}}})
	for len(w.ch) > 0 {
		<-w.ch
	}
	h.HandleFrame(c, open, 0)
	req := (<-w.ch).GetTerminalRequested().GetRequestId()
	h.reqs[req].rate, h.reqs[req].tokens = 1<<40, 1<<40
	f := &p2pv1.TerminalFrame{TerminalId: "t1", RequestId: req, Data: make([]byte, 1<<10)}
	var buf []byte
	b.SetBytes(int64(len(f.Data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.Seq = uint64(i)
		if ok, _, err := h.PushTerminalFrame("t1", f); !ok || err != nil {
			b.Fatal(ok, err)
		}
		out := <-c.out
		c.termTaken(out)
		buf = AppendFrame(buf[:0], out)
	}
}

// BenchmarkPhonePublishDetail is the app's detail handed to the phone that asked (RFC 0052),
// with the picture check of RFC 0060 on its visual sections: a detail of text sections, one
// with a backslash in it (a quoted command), and one with a picture.
func BenchmarkPhonePublishDetail(b *testing.B) {
	picBody := `{\"kind\":\"sequence\",\"participants\":[{\"id\":\"a\",\"label\":\"A\"},{\"id\":\"b\",\"label\":\"B\"}],\"steps\":[{\"from\":\"a\",\"to\":\"b\",\"text\":\"hi\"}]}`
	for _, c := range []struct{ name, canonical string }{
		{"text", `{"id":"a","kind":"agent_ask","sections":[{"body":"Should the gateway refresh the token before it expires?","title":"Ask"}]}`},
		{"quoted", `{"id":"a","kind":"permission_prompt","sections":[{"body":"go test \"./...\"","kind":"call","title":"Command"}]}`},
		{"picture", `{"id":"a","kind":"agent_ask","sections":[{"body":"words","title":"Ask"},{"body":"` + picBody + `","kind":"visual","title":"Flow"}]}`},
	} {
		b.Run(c.name, func(b *testing.B) {
			h := NewPhoneHub("acme", "gw")
			if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"phone"}}); err != nil {
				b.Fatal(err)
			}
			conn, err := h.Attach("phone", "phone", "ios", false, 0)
			if err != nil {
				b.Fatal(err)
			}
			req := &p2pv1.PublishDetailRequest{RequestId: "r", Result: &p2pv1.PublishDetailRequest_Detail{Detail: &p2pv1.PhoneDetail{ItemId: "a", Hash: "h", Canonical: []byte(c.canonical)}}}
			b.SetBytes(int64(len(c.canonical)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				h.mu.Lock()
				h.details["r"] = pendingDetail{conn: conn, phoneID: "p"}
				h.mu.Unlock()
				if err := h.PublishDetail(req); err != nil {
					b.Fatal(err)
				}
				for len(conn.out) > 0 {
					<-conn.out
				}
			}
		})
	}
}

// BenchmarkPhoneRequestForward is a phone's request frame in and the app's RequestReceived queued
// out (RFC 0052): the same path as BenchmarkPhoneAnswerForward, so the two are comparable. Every 8
// frames (the hub's cap on one phone's open requests) the timer stops and the app's side is cleared.
func BenchmarkPhoneRequestForward(b *testing.B) {
	h := NewPhoneHub("acme", "gw")
	h.requests.Store(true)
	at := time.Now()
	h.now = func() time.Time { return at } // the frames expire 30 s after this
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a")}, PairedPeers: []string{"phone"}}); err != nil {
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
	frames := make([][]byte, phoneMaxReqPerPeer) // one phone may have 8 open
	for i := range frames {
		frames[i], _ = proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Request{Request: &p2pv1.PhoneRequest{
			Id: fmt.Sprintf("%022x", i), Kind: p2pv1.PhoneRequestKind_PHONE_REQUEST_KIND_SEND_TEXT, Target: "t-7f3a91c2", TargetKind: "terminal",
			Text: "go test ./src/p2p -run TestPhone", Submit: true, Signed: signedExpiring(at.Add(30*time.Second).UnixMilli(), 372), Signature: make([]byte, 64), Signer: p2pv1.PhoneSigner_PHONE_SIGNER_P256_RAW}}})
	}
	b.SetBytes(int64(len(frames[0])))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%len(frames) == 0 && i > 0 {
			b.StopTimer()
			clear(h.reqPending)
			clear(h.reqOpen)
			for len(w.ch) > 0 {
				<-w.ch
			}
			b.StartTimer()
		}
		h.HandleFrame(c, frames[i%len(frames)], 0)
	}
}

// BenchmarkPhoneStatusFrame is the status the phones get: PublishStatus builds the StatusUpdate frame
// and hands it to one connected phone (the writer's queue is drained each round). The two lines
// alternate, so the frame always changes and is sent. It runs the same on a branch without relay
// addresses.
func BenchmarkPhoneStatusFrame(b *testing.B) {
	h := NewPhoneHub("acme", "gw")
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"phone"}}); err != nil {
		b.Fatal(err)
	}
	h.watch = &phoneWatcher{ch: make(chan *p2pv1.WatchLinkResponse, phoneWatchQueue), taken: make(chan struct{})}
	c, err := h.Attach("phone", "phone", "ios", false, 0)
	if err != nil {
		b.Fatal(err)
	}
	for len(c.out) > 0 {
		<-c.out
	}
	st := [2]*p2pv1.PhoneStatus{{State: "busy", Line: "two agents asking"}, {State: "busy", Line: "three agents asking"}}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if err := h.PublishStatus(st[i&1]); err != nil {
			b.Fatal(err)
		}
		<-c.out
	}
}

// BenchmarkPhoneHello is a phone's attach: the hello frame is built and queued, then the phone
// goes (RFC 0052). The same code runs on a branch without relay addresses.
func BenchmarkPhoneHello(b *testing.B) {
	h := NewPhoneHub("acme", "gw")
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, PairedPeers: []string{"phone"}}); err != nil {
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
