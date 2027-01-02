package p2p

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// fakeApp is the terminal app: it watches the link and collects what the hub hands it.
type fakeApp struct {
	events chan *p2pv1.WatchLinkResponse
	done   chan error
	cancel context.CancelFunc
}

func watchApp(t *testing.T, h *PhoneHub) *fakeApp {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	a := &fakeApp{events: make(chan *p2pv1.WatchLinkResponse, 128), done: make(chan error, 1), cancel: cancel}
	go func() { a.done <- h.Watch(ctx, func(r *p2pv1.WatchLinkResponse) error { a.events <- r; return nil }) }()
	t.Cleanup(cancel)
	if ev := a.next(t); ev.GetHello().GetGatewayPeerId() != h.gateway {
		t.Fatalf("hello = %v", ev)
	}
	return a
}

func (a *fakeApp) next(t *testing.T) *p2pv1.WatchLinkResponse {
	t.Helper()
	select {
	case ev := <-a.events:
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("the app got no event")
		return nil
	}
}

// phoneFrameOf reads the next frame the hub queued for the phone.
func phoneFrameOf(t *testing.T, c *PhoneConn) *p2pv1.PhoneFrame {
	t.Helper()
	select {
	case b := <-c.Frames():
		var f p2pv1.PhoneFrame
		if err := proto.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		return &f
	case <-time.After(5 * time.Second):
		t.Fatal("the phone got no frame")
		return nil
	}
}

func noFrame(t *testing.T, c *PhoneConn) {
	t.Helper()
	select {
	case b := <-c.Frames():
		t.Fatalf("an unexpected frame: %x", b)
	case <-time.After(20 * time.Millisecond):
	}
}

func item(id string) *p2pv1.PhoneItem {
	return &p2pv1.PhoneItem{Id: id, Kind: "permission_prompt", Title: "Run tests", Line: "go test ./...", HasDetail: true, Agent: "builder", AgentId: "agent-" + id,
		Answers: []*p2pv1.PhoneAnswerOption{{Code: "allow_once", Label: "Allow"}, {Code: "deny", Label: "Deny"}}}
}

func publish(t *testing.T, h *PhoneHub, req *p2pv1.PublishItemsRequest) *p2pv1.PublishItemsResponse {
	t.Helper()
	res, err := h.Publish(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func answerBytes(t *testing.T, a *p2pv1.PhoneAnswer) (answer, frame []byte) {
	t.Helper()
	answer, _ = proto.Marshal(a)
	frame, _ = proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Answer{Answer: a}})
	return answer, frame
}

func phoneKey(t testing.TB) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := KeyV2(k)
	if err != nil {
		t.Fatal(err)
	}
	return k, pub
}

func TestPhoneHubItemsAndSnapshot(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	if _, err := h.Attach("phone1", "iPhone", "ios", false, 0); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("an unpaired phone attached: %v", err)
	}
	res := publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a"), item("b")}, PairedPeers: []string{"phone1"}})
	if res.AcceptedSeq != 1 || res.PhonesReached != 0 {
		t.Fatalf("res = %v", res)
	}
	app := watchApp(t, h)
	c, err := h.Attach("phone1", "iPhone", "ios", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if f := phoneFrameOf(t, c); f.GetHello().GetNodePeerId() != "gw" || f.GetHello().GetNetwork() != "acme" {
		t.Fatalf("hello = %v", f)
	}
	if f := phoneFrameOf(t, c).GetItems(); !f.Snapshot || len(f.Upserts) != 2 || f.Upserts[0].Id != "a" || f.Upserts[0].AgentId != "agent-a" || f.Seq != 1 { // agent_id reaches the phone unchanged
		t.Fatalf("snapshot = %v", f)
	}
	if ev := app.next(t).GetPeerChanged(); ev.PeerId != "phone1" || ev.State != p2pv1.PhoneState_PHONE_STATE_CONNECTED || !ev.Relayed {
		t.Fatalf("peer event = %v", ev)
	}
	// A delta reaches the phone, encoded once and shared by every phone.
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"phone1", "phone2"}})
	c2 := mustAttach(t, h, "phone2")
	res = publish(t, h, &p2pv1.PublishItemsRequest{Upserts: []*p2pv1.PhoneItem{item("c")}, ResolvedIds: []string{"a"}, PairedPeers: []string{"phone1", "phone2"}})
	if res.PhonesReached != 2 || res.AcceptedSeq != 3 {
		t.Fatalf("res = %v", res)
	}
	phoneFrameOf(t, c2)
	phoneFrameOf(t, c2)
	b1, b2 := <-c.Frames(), <-c2.Frames()
	if &b1[0] != &b2[0] {
		t.Error("two phones got two encodings of one update")
	}
	var f p2pv1.PhoneFrame
	if err := proto.Unmarshal(b1, &f); err != nil || f.GetItems().Snapshot || f.GetItems().ResolvedIds[0] != "a" || f.GetItems().Upserts[0].Id != "c" {
		t.Fatalf("delta = %v %v", &f, err)
	}
	if h.Items() != 2 {
		t.Fatalf("items = %d", h.Items())
	}
	// A stale seq is refused; a snapshot replaces the table; an unpaired phone is cut off.
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Seq: 2, PairedPeers: []string{"phone1"}}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("stale seq: %v", err)
	}
	res = publish(t, h, &p2pv1.PublishItemsRequest{Seq: 10, Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("z")}, PairedPeers: []string{"phone1"}})
	if res.AcceptedSeq != 10 || h.Items() != 1 || res.PhonesReached != 1 {
		t.Fatalf("snapshot: %v, %d items", res, h.Items())
	}
	select {
	case <-c2.Done():
	default:
		t.Fatal("a phone that is no longer paired is still connected")
	}
	if got := h.Phones(); len(got) != 1 || got[0].PeerId != "phone1" || !got[0].Relayed {
		t.Fatalf("phones = %v", got)
	}
}

func mustAttach(t *testing.T, h *PhoneHub, peer string) *PhoneConn {
	t.Helper()
	c, err := h.Attach(peer, peer, "ios", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPhoneHubDetailRoundTrip(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a"), {Id: "nodetail"}}, PairedPeers: []string{"p1", "p2"}})
	app := watchApp(t, h)
	c1, c2 := mustAttach(t, h, "p1"), mustAttach(t, h, "p2")
	app.next(t)
	app.next(t)
	phoneFrameOf(t, c1)
	phoneFrameOf(t, c1)
	phoneFrameOf(t, c2)
	phoneFrameOf(t, c2)
	ask := func(c *PhoneConn, id, itemID string) {
		b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_DetailGet{DetailGet: &p2pv1.PhoneDetailGet{RequestId: id, ItemId: itemID}}})
		h.HandleFrame(c, b, 0)
	}
	ask(c1, "same", "a")
	ask(c2, "same", "a") // the phones pick their own ids: no collision
	r1, r2 := app.next(t).GetDetailRequested(), app.next(t).GetDetailRequested()
	if r1.FromPeer != "p1" || r2.FromPeer != "p2" || r1.RequestId == r2.RequestId || r1.ItemId != "a" {
		t.Fatalf("requests = %v %v", r1, r2)
	}
	d := &p2pv1.PhoneDetail{ItemId: "a", Hash: "h", Canonical: []byte("go test ./...")}
	if err := h.PublishDetail(&p2pv1.PublishDetailRequest{RequestId: r2.RequestId, ItemId: "a", Result: &p2pv1.PublishDetailRequest_Detail{Detail: d}}); err != nil {
		t.Fatal(err)
	}
	if got := phoneFrameOf(t, c2).GetDetail(); got.RequestId != "same" || !proto.Equal(got.Detail, d) {
		t.Fatalf("detail = %v", got)
	}
	noFrame(t, c1)
	if err := h.PublishDetail(&p2pv1.PublishDetailRequest{RequestId: r1.RequestId, Result: &p2pv1.PublishDetailRequest_Refused{Refused: "gone"}}); err != nil {
		t.Fatal(err)
	}
	if got := phoneFrameOf(t, c1).GetDetail(); got.Refused != "gone" || got.Detail != nil {
		t.Fatalf("refusal = %v", got)
	}
	if err := h.PublishDetail(&p2pv1.PublishDetailRequest{RequestId: r1.RequestId, Result: &p2pv1.PublishDetailRequest_Refused{Refused: "x"}}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a request answered twice: %v", err)
	}
	if err := h.PublishDetail(&p2pv1.PublishDetailRequest{RequestId: "1", Result: &p2pv1.PublishDetailRequest_Detail{Detail: &p2pv1.PhoneDetail{Canonical: make([]byte, PhoneMaxDetail+1)}}}); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("a detail over 64 KiB: %v", err)
	}
	ask(c1, "x", "nodetail")
	if got := phoneFrameOf(t, c1).GetDetail(); got.Refused != "no_detail" {
		t.Fatalf("an item without detail: %v", got)
	}
}

// A detail whose visual section is not a picture is refused whole, and the phone is told; a
// good picture, and a detail without one, go through (RFC 0060).
func TestPhoneHubRefusesABadPictureInADetail(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a")}, PairedPeers: []string{"p1"}})
	app := watchApp(t, h)
	c := mustAttach(t, h, "p1")
	app.next(t)
	phoneFrameOf(t, c)
	phoneFrameOf(t, c)
	ask := func(id string) *p2pv1.DetailRequested {
		b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_DetailGet{DetailGet: &p2pv1.PhoneDetailGet{RequestId: id, ItemId: "a"}}})
		h.HandleFrame(c, b, 0)
		return app.next(t).GetDetailRequested()
	}
	section := func(body string) []byte {
		b, _ := json.Marshal(body)
		return []byte(`{"id":"a","sections":[{"body":` + string(b) + `,"kind":"visual","title":"Flow"}]}`)
	}
	publishDetail := func(r *p2pv1.DetailRequested, canonical []byte) error {
		return h.PublishDetail(&p2pv1.PublishDetailRequest{RequestId: r.RequestId, ItemId: "a", Result: &p2pv1.PublishDetailRequest_Detail{Detail: &p2pv1.PhoneDetail{ItemId: "a", Canonical: canonical}}})
	}
	good := `{"kind":"sequence","participants":[{"id":"a","label":"A"},{"id":"b","label":"B"}],"steps":[{"from":"a","to":"b","text":"hi"}]}`
	if err := publishDetail(ask("1"), section(good)); err != nil {
		t.Fatalf("a good picture: %v", err)
	}
	if got := phoneFrameOf(t, c).GetDetail(); got.Detail == nil || got.Refused != "" {
		t.Fatalf("good picture frame = %v", got)
	}
	bad := `{"kind":"sequence","script":"alert(1)","participants":[{"id":"a","label":"A"}],"steps":[]}`
	err := publishDetail(ask("2"), section(bad))
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "script") {
		t.Fatalf("a bad picture: %v", err)
	}
	if got := phoneFrameOf(t, c).GetDetail(); got.RequestId != "2" || got.Refused != PhoneRefusedBadPicture || got.Detail != nil {
		t.Fatalf("bad picture frame = %v", got)
	}
	// The request is settled: it cannot be answered again.
	r3 := ask("3")
	_ = publishDetail(r3, section(bad))
	phoneFrameOf(t, c)
	if err := publishDetail(r3, section(good)); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a refused request answered twice: %v", err)
	}
	// A detail with plain text sections, and one that is not JSON at all, are not pictures.
	if err := publishDetail(ask("4"), []byte(`{"sections":[{"body":"go test \"./...\"","kind":"call","title":"Command"}]}`)); err != nil {
		t.Fatalf("a text section: %v", err)
	}
	phoneFrameOf(t, c)
}

// The signed answer reaches the app as the bytes the phone sent, the app verifies it, and a
// wrong signature is refused by the verifier and the phone is told.
func TestPhoneHubAnswerForwardedAndVerified(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	key, pub := phoneKey(t)
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a")}, PairedPeers: []string{"p1"}})
	app := watchApp(t, h)
	c := mustAttach(t, h, "p1")
	app.next(t)
	phoneFrameOf(t, c)
	phoneFrameOf(t, c)

	signed := []byte(`{"code":"allow_once","item":"a","v":1}`)
	sig, err := SignDomain(key, PhoneAnswerDomain, signed)
	if err != nil {
		t.Fatal(err)
	}
	good := &p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "op1", Signed: signed, Signature: sig, Signer: p2pv1.PhoneSigner_PHONE_SIGNER_P256_RAW}
	raw, frame := answerBytes(t, good)
	h.HandleFrame(c, frame, 0)
	got := app.next(t).GetAnswerReceived()
	if got.FromPeer != "p1" || !bytes.Equal(got.AnswerFrame, raw) || got.Received == nil || got.AnswerId != "op1" {
		t.Fatalf("answer = %v", got)
	}
	var seen p2pv1.PhoneAnswer
	if err := proto.Unmarshal(got.AnswerFrame, &seen); err != nil || !VerifyPhoneAnswer(pub, seen.Signed, seen.Signature) {
		t.Fatalf("the app cannot verify what the hub forwarded: %v", err)
	}
	if err := h.Resolve(&p2pv1.ResolveAnswerRequest{AnswerId: "op1", FromPeer: "p1", Status: p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_ACCEPTED}); err != nil {
		t.Fatal(err)
	}
	if r := phoneFrameOf(t, c).GetResult(); r.AnswerId != "op1" || r.Status != p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_ACCEPTED {
		t.Fatalf("result = %v", r)
	}
	// A retry (the phone resent after a cut) gets the stored result and the app is not told.
	h.HandleFrame(c, frame, 0)
	if r := phoneFrameOf(t, c).GetResult(); r.AnswerId != "op1" || r.Status != p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_ACCEPTED {
		t.Fatalf("retry result = %v", r)
	}
	select {
	case ev := <-app.events:
		t.Fatalf("the app heard of a retry: %v", ev)
	case <-time.After(20 * time.Millisecond):
	}
	if err := h.Resolve(&p2pv1.ResolveAnswerRequest{AnswerId: "op1", FromPeer: "p1", Status: p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_ACCEPTED}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("an answer resolved twice: %v", err)
	}

	// A wrong signature (made under another domain, as a log signature would be, and by
	// another key) is forwarded as received and refused by the one verifier.
	other, _ := phoneKey(t)
	for name, sg := range map[string][]byte{
		"another key":    mustSign(t, other, PhoneAnswerDomain, signed),
		"another domain": mustSign(t, key, "ahto-partial-cred", signed),
		"flipped byte":   append([]byte{sig[0] ^ 1}, sig[1:]...),
		"short":          sig[:63],
	} {
		if VerifyPhoneAnswer(pub, signed, sg) {
			t.Errorf("%s verified", name)
		}
	}
	if VerifyPhoneAnswer(pub, append([]byte("x"), signed...), sig) {
		t.Error("a changed message verified")
	}
	bad := &p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "op2", Signed: signed, Signature: mustSign(t, other, PhoneAnswerDomain, signed)}
	_, frame = answerBytes(t, bad)
	h.HandleFrame(c, frame, 0)
	got = app.next(t).GetAnswerReceived()
	_ = proto.Unmarshal(got.AnswerFrame, &seen)
	if VerifyPhoneAnswer(pub, seen.Signed, seen.Signature) {
		t.Fatal("the pinned key accepted another key's signature")
	}
	if err := h.Resolve(&p2pv1.ResolveAnswerRequest{AnswerId: "op2", FromPeer: "p1", Status: p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_REFUSED, Reason: "bad_signature"}); err != nil {
		t.Fatal(err)
	}
	if r := phoneFrameOf(t, c).GetResult(); r.Status != p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_REFUSED || r.Reason != "bad_signature" {
		t.Fatalf("result = %v", r)
	}
	// A high s is refused by the verifier though VerifyKey takes it.
	hi := append([]byte(nil), sig...)
	flipToHighS(hi)
	if VerifyPhoneAnswer(pub, signed, hi) {
		t.Error("a high s verified")
	}
}

func mustSign(t *testing.T, k *ecdsa.PrivateKey, domain string, msg []byte) []byte {
	t.Helper()
	s, err := SignDomain(k, domain, msg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// flipToHighS turns a low-s signature into its equal high-s twin (s -> n - s).
func flipToHighS(sig []byte) {
	n := elliptic.P256().Params().N
	s := new(big.Int).SetBytes(sig[32:])
	s.Sub(n, s).FillBytes(sig[32:])
}

func TestPhoneHubAnswerRefusals(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a"), item("b")}, PairedPeers: []string{"p1"}})
	c := mustAttach(t, h, "p1")
	phoneFrameOf(t, c)
	phoneFrameOf(t, c)
	send := func(item, id string) {
		_, f := answerBytes(t, &p2pv1.PhoneAnswer{ItemId: item, AnswerId: id, Signed: []byte("x"), Signature: make([]byte, 64)})
		h.HandleFrame(c, f, 0)
	}
	reason := func() string { return phoneFrameOf(t, c).GetResult().Reason }
	send("a", "1")
	if r := reason(); r != "off" { // no app watches
		t.Fatalf("reason = %s", r)
	}
	app := watchApp(t, h)
	send("gone", "2")
	if r := reason(); r != "already_closed" {
		t.Fatalf("reason = %s", r)
	}
	h.HandleFrame(c, []byte{0x2a, 0x03, 0x0a, 0x01}, 0) // an answer field that is cut short
	h.HandleFrame(c, []byte{0xff}, 0)
	_, f := answerBytes(t, &p2pv1.PhoneAnswer{Signed: []byte("x")})
	h.HandleFrame(c, f, 0)
	if r := reason(); r != "bad_frame" {
		t.Fatalf("reason = %s", r)
	}
	_, f = answerBytes(t, &p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "big", Edit: make([]byte, PhoneMaxAnswer)})
	h.HandleFrame(c, f, 0)
	if r := reason(); r != "too_large" {
		t.Fatalf("reason = %s", r)
	}
	// At most 4 answers wait for one item; the fifth is told busy, and the table's 64 cap
	// holds across items.
	for i := 0; i < 5; i++ {
		send("a", fmt.Sprint("w", i))
	}
	if r := reason(); r != "busy" {
		t.Fatalf("reason = %s", r)
	}
	noFrame(t, c)
	for i := 0; i < 4; i++ {
		if ev := app.next(t).GetAnswerReceived(); ev == nil {
			t.Fatal("no answer")
		}
	}
	// A phone that is gone cannot send.
	h.Detach(c)
	send("b", "late")
	noFrame(t, c)
}

func TestPhoneHubPendingAndResultBounds(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	var items []*p2pv1.PhoneItem
	for i := 0; i < 40; i++ {
		items = append(items, item(fmt.Sprint("i", i)))
	}
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: items, PairedPeers: []string{"p1"}})
	app := watchApp(t, h)
	c := mustAttach(t, h, "p1")
	go func() { // drain what the phone would read
		for {
			select {
			case <-c.Frames():
			case <-c.Done():
				return
			}
		}
	}()
	// 64 answers wait across items; the 65th is busy. Items i0..i15 take 4 each.
	n := 0
	for i := 0; i < 16; i++ {
		for j := 0; j < 4; j++ {
			_, f := answerBytes(t, &p2pv1.PhoneAnswer{ItemId: fmt.Sprint("i", i), AnswerId: fmt.Sprint("a", n)})
			h.HandleFrame(c, f, 0)
			for app.next(t).GetAnswerReceived() == nil { // the hub keeps 64 events for the app, and the phone's arrival is one too
			}
			n++
		}
	}
	h.mu.Lock()
	if len(h.pending) != phoneMaxPending {
		t.Fatalf("pending = %d", len(h.pending))
	}
	h.mu.Unlock()
	_, f := answerBytes(t, &p2pv1.PhoneAnswer{ItemId: "i20", AnswerId: "over"})
	h.HandleFrame(c, f, 0)
	h.mu.Lock()
	if _, ok := h.pending[answerKey{"p1", "over", false}]; ok {
		t.Fatal("the 65th answer was queued")
	}
	h.mu.Unlock()
	for i := 0; i < n; i++ {
		if err := h.Resolve(&p2pv1.ResolveAnswerRequest{AnswerId: fmt.Sprint("a", i), FromPeer: "p1", Status: p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_REFUSED}); err != nil {
			t.Fatal(err)
		}
	}
	// Resolve 1100 answers: the result table never passes 1024 and keeps the newest.
	for i := 0; i < PhoneMaxResults+76-n; i++ {
		id := fmt.Sprint("r", i)
		_, f := answerBytes(t, &p2pv1.PhoneAnswer{ItemId: "i30", AnswerId: id})
		h.HandleFrame(c, f, 0)
		app.next(t) // this answer's event has left the hub's watch queue
		if err := h.Resolve(&p2pv1.ResolveAnswerRequest{AnswerId: id, FromPeer: "p1", Status: p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_ACCEPTED}); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.results) != PhoneMaxResults || len(h.ring) != PhoneMaxResults {
		t.Fatalf("results = %d, ring = %d", len(h.results), len(h.ring))
	}
	if _, ok := h.results[answerKey{"p1", "r0", false}]; ok {
		t.Error("the oldest result is kept")
	}
	if _, ok := h.results[answerKey{"p1", fmt.Sprint("r", PhoneMaxResults+75-n), false}]; !ok {
		t.Error("the newest result is gone")
	}
}

func TestPhoneHubTableBounds(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	many := func(n int) []*p2pv1.PhoneItem {
		out := make([]*p2pv1.PhoneItem, n)
		for i := range out {
			out[i] = item(fmt.Sprint("i", i))
		}
		return out
	}
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: many(PhoneMaxItems)})
	for name, req := range map[string]*p2pv1.PublishItemsRequest{
		"a 257th item":     {Upserts: []*p2pv1.PhoneItem{item("extra")}},
		"a 257 item batch": {Snapshot: true, Upserts: many(PhoneMaxItems + 1)},
		"257 distinct":     {Snapshot: true, Upserts: append(many(PhoneMaxItems), item("extra"))},
		"a long id":        {Upserts: []*p2pv1.PhoneItem{{Id: strings.Repeat("x", phoneMaxID+1)}}},
		"no id":            {Upserts: []*p2pv1.PhoneItem{{}}},
		"a long peer id":   {PairedPeers: []string{strings.Repeat("x", phoneMaxID+1)}},
		"too many peers":   {PairedPeers: make([]string, phoneMaxPeers+1)},
	} {
		if _, err := h.Publish(req); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if h.Items() != PhoneMaxItems {
		t.Fatalf("a refused update changed the table: %d", h.Items())
	}
	// A replace at the cap, a remove with an add, and a duplicate in one batch fit.
	publish(t, h, &p2pv1.PublishItemsRequest{Upserts: []*p2pv1.PhoneItem{item("i1")}})
	publish(t, h, &p2pv1.PublishItemsRequest{Upserts: []*p2pv1.PhoneItem{item("extra")}, ResolvedIds: []string{"i0"}})
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("d"), item("d")}})
	if h.Items() != 1 {
		t.Fatalf("items = %d", h.Items())
	}
	// 16 phones at most.
	var peers []string
	for i := 0; i < PhoneMaxStreams+1; i++ {
		peers = append(peers, fmt.Sprint("p", i))
	}
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: peers})
	for i, p := range peers {
		_, err := h.Attach(p, p, "", false, 0)
		if (i < PhoneMaxStreams) != (err == nil) {
			t.Fatalf("phone %d: %v", i, err)
		}
	}
}

func TestPhoneHubSlowPhoneAndTakeover(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}})
	c := mustAttach(t, h, "p1") // two frames queued; it never reads
	for i := 0; i < phoneOutQueue; i++ {
		publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}, Upserts: []*p2pv1.PhoneItem{item("a")}})
	}
	select {
	case <-c.Done():
	default:
		t.Fatal("a phone that fell behind was kept")
	}
	first := watchApp(t, h)
	second := watchApp(t, h)
	if err := <-first.done; status.Code(err) != codes.Aborted {
		t.Fatalf("the first watcher ended with %v", err)
	}
	second.cancel()
	if err := <-second.done; err != nil {
		t.Fatal(err)
	}
}

func TestPhoneLinkService(t *testing.T) {
	s := newPhoneLink(NewPhoneHub("acme", "gw"))
	ctx := t.Context()
	if _, err := s.PublishItems(ctx, &p2pv1.PublishItemsRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("no network: %v", err)
	}
	if _, err := s.ListPhones(ctx, &p2pv1.ListPhonesRequest{Network: "other"}); status.Code(err) != codes.NotFound {
		t.Fatalf("another network: %v", err)
	}
	res, err := s.PublishItems(ctx, &p2pv1.PublishItemsRequest{Network: "acme", Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a")}, PairedPeers: []string{"p1"}})
	if err != nil || res.AcceptedSeq != 1 {
		t.Fatalf("%v %v", res, err)
	}
	mustAttach(t, s.Hub("acme"), "p1")
	if l, err := s.ListPhones(ctx, &p2pv1.ListPhonesRequest{Network: "acme"}); err != nil || len(l.Phones) != 1 {
		t.Fatalf("%v %v", l, err)
	}
	if _, err := s.ResolveAnswer(ctx, &p2pv1.ResolveAnswerRequest{Network: "acme", AnswerId: "x"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("an unset status: %v", err)
	}
	if _, err := s.PublishDetail(ctx, &p2pv1.PublishDetailRequest{Network: "acme"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("an empty detail: %v", err)
	}
}

// Every method needs the grant phone.link (or an admin), and so is a write (a loopback caller with the write token
// while identity is off) unless it is marked free of side effects: the rule of P2PService.
func TestPhoneLinkIdentityRules(t *testing.T) {
	sd := p2pv1.File_ahto_p2p_v1_phonelink_proto.Services().ByName("PhoneLinkService")
	reads := map[string]bool{"ListPhones": true}
	for i := 0; i < sd.Methods().Len(); i++ {
		m := sd.Methods().Get(i)
		o := m.Options().(*descriptorpb.MethodOptions)
		if proto.GetExtension(o, optionsv1.E_Needs).(optionsv1.Need) != optionsv1.Need_NEED_PHONE_LINK {
			t.Errorf("%s does not need phone.link", m.Name())
		}
		if free := o.GetIdempotencyLevel() == descriptorpb.MethodOptions_NO_SIDE_EFFECTS; free != reads[string(m.Name())] {
			t.Errorf("%s: no side effects = %v", m.Name(), free)
		}
	}

	// On a gateway with no sign-in: a write without the write token is refused, a read is
	// served, and a deny policy (what a public or remote-open gateway sets) removes it all.
	local, err := newPhoneLink(NewPhoneHub("acme", "gw")).Local()
	if err != nil {
		t.Fatal(err)
	}
	call := func(deny []string, method, url, body, token string) int {
		g, err := protocol.New(t.Context(), protocol.Settings{WriteToken: "s3cret-write-token", Rpcs: protocol.Policy{Deny: deny}},
			protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		go func() { _ = protocol.ServeListener(ctx, g, lis) }()
		req, _ := http.NewRequestWithContext(ctx, method, "http://"+lis.Addr().String()+url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Ahto-Write", token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(url, "/watch") { // a stream that never ends is not read
			_, _ = io.Copy(io.Discard, res.Body)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	pub := `{"snapshot":true}`
	if got := call(nil, "POST", "/v1/phone/networks/acme/items", pub, ""); got != http.StatusForbidden && got != http.StatusUnauthorized {
		t.Errorf("a write without the write token: %d", got)
	}
	if got := call(nil, "POST", "/v1/phone/networks/acme/items", pub, "s3cret-write-token"); got != http.StatusOK {
		t.Errorf("a write with the write token: %d", got)
	}
	if got := call(nil, "GET", "/v1/phone/networks/acme/phones", "", ""); got != http.StatusOK {
		t.Errorf("a read: %d", got)
	}
	// WatchLink takes the link from the real app and hands the caller the phones' answers:
	// with identity off it is a write, so a local process without the token is refused.
	if got := call(nil, "GET", "/v1/phone/networks/acme/link/watch", "", ""); got != http.StatusForbidden && got != http.StatusUnauthorized {
		t.Errorf("a takeover without the write token: %d", got)
	}
	if got := call(nil, "GET", "/v1/phone/networks/acme/link/watch", "", "s3cret-write-token"); got != http.StatusOK {
		t.Errorf("a takeover with the write token: %d", got)
	}
	if got := call([]string{PhoneLinkName + ".*"}, "GET", "/v1/phone/networks/acme/phones", "", ""); got == http.StatusOK {
		t.Errorf("a denied read: %d", got)
	}
}

// TestPhoneHubSoak is 16 phones that connect, answer, ask for details and drop for a few
// seconds while the app publishes, watches and resolves: under -race, the goroutines come
// back to where they were, the heap is flat after a collection and no row or result leaks.
func TestPhoneHubSoak(t *testing.T) {
	if testing.Short() {
		t.Skip("soak")
	}
	h := NewPhoneHub("acme", "gw")
	peers := make([]string, PhoneMaxStreams)
	for i := range peers {
		peers[i] = fmt.Sprint("phone-", i)
	}
	var items []*p2pv1.PhoneItem
	for i := 0; i < 32; i++ {
		items = append(items, item(fmt.Sprint("item-", i)))
	}
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: items, PairedPeers: peers})

	round := func(d time.Duration) {
		ctx, cancel := context.WithTimeout(t.Context(), d)
		defer cancel()
		var wg sync.WaitGroup
		appDone := make(chan struct{})
		go func() { // the app: watch, resolve every answer, serve every detail
			defer close(appDone)
			_ = h.Watch(ctx, func(r *p2pv1.WatchLinkResponse) error {
				switch ev := r.Event.(type) {
				case *p2pv1.WatchLinkResponse_AnswerReceived:
					var a p2pv1.PhoneAnswer
					_ = proto.Unmarshal(ev.AnswerReceived.AnswerFrame, &a)
					_ = h.Resolve(&p2pv1.ResolveAnswerRequest{AnswerId: a.AnswerId, FromPeer: ev.AnswerReceived.FromPeer, Status: p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_ACCEPTED})
				case *p2pv1.WatchLinkResponse_DetailRequested:
					_ = h.PublishDetail(&p2pv1.PublishDetailRequest{RequestId: ev.DetailRequested.RequestId, Result: &p2pv1.PublishDetailRequest_Detail{Detail: &p2pv1.PhoneDetail{ItemId: ev.DetailRequested.ItemId, Canonical: []byte("x")}}})
				}
				return nil
			})
		}()
		wg.Add(1)
		go func() { // the app: publish
			defer wg.Done()
			for i := 0; ctx.Err() == nil; i++ {
				_, _ = h.Publish(&p2pv1.PublishItemsRequest{PairedPeers: peers, Upserts: []*p2pv1.PhoneItem{item(fmt.Sprint("item-", i%32))}, ResolvedIds: []string{fmt.Sprint("item-", (i+7)%32)}})
				time.Sleep(time.Millisecond)
			}
		}()
		for p := range peers {
			wg.Add(1)
			go func() { // a phone that redials
				defer wg.Done()
				for n := 0; ctx.Err() == nil; n++ {
					c, err := h.Attach(peers[p], peers[p], "ios", n%2 == 0, 0)
					if err != nil {
						continue
					}
					for i := 0; i < 20 && ctx.Err() == nil; i++ {
						_, f := answerBytes(t, &p2pv1.PhoneAnswer{ItemId: fmt.Sprint("item-", i), AnswerId: fmt.Sprint(peers[p], "-", n, "-", i)})
						h.HandleFrame(c, f, 0)
						g, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_DetailGet{DetailGet: &p2pv1.PhoneDetailGet{RequestId: "r", ItemId: fmt.Sprint("item-", i)}}})
						h.HandleFrame(c, g, 0)
						for len(c.out) > 0 {
							<-c.out
						}
						time.Sleep(time.Millisecond)
					}
					h.Detach(c)
				}
			}()
		}
		wg.Wait()
		<-appDone
	}
	heap := func() uint64 {
		var m runtime.MemStats
		for i := 0; i < 3; i++ {
			runtime.GC()
		}
		runtime.ReadMemStats(&m)
		return m.HeapInuse
	}
	round(time.Second) // warm
	time.Sleep(50 * time.Millisecond)
	g0, h0 := runtime.NumGoroutine(), heap()
	round(3 * time.Second)
	time.Sleep(50 * time.Millisecond)
	g1, h1 := runtime.NumGoroutine(), heap()
	t.Logf("goroutines %d -> %d, heap in use %d -> %d KiB, items %d", g0, g1, h0>>10, h1>>10, h.Items())
	if g1 > g0 {
		t.Errorf("goroutines grew from %d to %d", g0, g1)
	}
	if h1 > h0+2<<20 {
		t.Errorf("the heap grew from %d to %d bytes", h0, h1)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.conns) != 0 || len(h.pending) > phoneMaxPending || len(h.results) > PhoneMaxResults || len(h.details) > phoneMaxDetails || len(h.items) > PhoneMaxItems {
		t.Errorf("conns %d pending %d results %d details %d items %d", len(h.conns), len(h.pending), len(h.results), len(h.details), len(h.items))
	}
}

// A phone that names the item or the answer id twice is refused whole: protobuf reads the
// last value, so the first one must not be the one the hub pends.
func TestPhoneHubRepeatedAnswerFieldsRefused(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}, Upserts: []*p2pv1.PhoneItem{item("a")}})
	app := watchApp(t, h)
	c := mustAttach(t, h, "p1")
	phoneFrameOf(t, c)
	phoneFrameOf(t, c)
	app.next(t) // peer_changed
	field := func(num protowire.Number, v string) []byte {
		return protowire.AppendString(protowire.AppendTag(nil, num, protowire.BytesType), v)
	}
	for name, ans := range map[string][]byte{
		"two ids":   append(append(field(1, "a"), field(2, "X")...), field(2, "Y")...),
		"two items": append(append(field(1, "a"), field(1, "b")...), field(2, "X")...),
	} {
		h.HandleFrame(c, protowire.AppendBytes(protowire.AppendTag(nil, 5, protowire.BytesType), ans), 0)
		f := phoneFrameOf(t, c)
		if r := f.GetResult(); r.GetStatus() != p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_REFUSED || r.GetReason() != phoneReasonBadFrame {
			t.Errorf("%s: %v", name, f)
		}
	}
	if n := len(h.pending); n != 0 {
		t.Errorf("%d answers pending", n)
	}
	select {
	case ev := <-app.events:
		t.Errorf("the app was told: %v", ev)
	case <-time.After(20 * time.Millisecond):
	}
	// An id longer than the cap is refused with the echo cut to the cap.
	long := strings.Repeat("z", phoneMaxID*4)
	h.HandleFrame(c, protowire.AppendBytes(protowire.AppendTag(nil, 5, protowire.BytesType), append(field(1, "a"), field(2, long)...)), 0)
	if id := phoneFrameOf(t, c).GetResult().GetAnswerId(); len(id) != phoneMaxID {
		t.Errorf("the echoed id is %d bytes", len(id))
	}
}

// When the app that was to settle an answer or a detail goes (it ends, or another takes
// over), each phone is told REFUSED at once, not left to wait out the result's life, and a
// retry reaches the next app.
func TestPhoneHubAppGoneRefusesInFlight(t *testing.T) {
	for _, how := range []string{"ends", "taken over"} {
		t.Run(how, func(t *testing.T) {
			h := NewPhoneHub("acme", "gw")
			publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}, Upserts: []*p2pv1.PhoneItem{item("a")}})
			app := watchApp(t, h)
			c := mustAttach(t, h, "p1")
			phoneFrameOf(t, c)
			phoneFrameOf(t, c)
			_, frame := answerBytes(t, &p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "x1", Signed: []byte("s")})
			h.HandleFrame(c, frame, 0)
			app.next(t)
			det, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_DetailGet{DetailGet: &p2pv1.PhoneDetailGet{RequestId: "r1", ItemId: "a"}}})
			h.HandleFrame(c, det, 0)
			app.next(t)
			var next *fakeApp
			if how == "ends" {
				app.cancel()
				if err := <-app.done; err != nil && status.Code(err) != codes.Canceled {
					t.Fatalf("watch after cancel: %v", err)
				}
			} else {
				next = watchApp(t, h)
				if err := <-app.done; status.Code(err) != codes.Aborted {
					t.Fatalf("ended with %v", err)
				}
			}
			var gotAnswer, gotDetail bool
			for i := 0; i < 2; i++ {
				f := phoneFrameOf(t, c)
				switch {
				case f.GetResult() != nil:
					gotAnswer = f.GetResult().GetAnswerId() == "x1" && f.GetResult().GetStatus() == p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_REFUSED
				case f.GetDetail() != nil:
					gotDetail = f.GetDetail().GetRequestId() == "r1" && f.GetDetail().GetRefused() != ""
				}
			}
			if !gotAnswer || !gotDetail {
				t.Fatalf("answer refused %v, detail refused %v", gotAnswer, gotDetail)
			}
			if len(h.pending) != 0 || len(h.details) != 0 || len(h.perItem) != 0 {
				t.Errorf("left: %d pending, %d details", len(h.pending), len(h.details))
			}
			if next != nil { // the retry is not stuck "in flight": the new app hears it
				h.HandleFrame(c, frame, 0)
				if ev := next.next(t); ev.GetAnswerReceived() == nil {
					t.Errorf("the retry: %v", ev)
				}
			}
		})
	}
}

// A result stored again under the same key (after its life ended) is not evicted by the
// slot of the older one, and the ring never grows past its bound.
func TestPhoneHubResultRingKeepsNewer(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	now := time.Unix(1000, 0)
	h.now = func() time.Time { return now }
	k := answerKey{"p1", "same", false}
	h.storeResult(k, phoneResult{frame: []byte("old"), at: now})
	now = now.Add(time.Hour)
	h.storeResult(k, phoneResult{frame: []byte("new"), at: now})
	for i := 0; i < PhoneMaxResults-2; i++ { // the next store evicts the older slot of k
		now = now.Add(time.Second)
		h.storeResult(answerKey{"p1", strconv.Itoa(i), false}, phoneResult{at: now})
	}
	now = now.Add(time.Second)
	h.storeResult(answerKey{"p1", "last", false}, phoneResult{at: now})
	if r, ok := h.results[k]; !ok || string(r.frame) != "new" {
		t.Fatalf("the newer result was evicted: %v %v", ok, r)
	}
	if len(h.ring) != PhoneMaxResults || len(h.results) > PhoneMaxResults {
		t.Errorf("ring %d, results %d", len(h.ring), len(h.results))
	}
}

// The hub's seq only moves forward, and a seq near the end of uint64 is refused.
func TestPhoneHubSeqMovesForward(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	if r := publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Seq: 10}); r.AcceptedSeq != 10 {
		t.Fatal(r.AcceptedSeq)
	}
	if r := publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Seq: 3}); r.AcceptedSeq != 11 {
		t.Errorf("a lower snapshot seq gave %d", r.AcceptedSeq)
	}
	if r := publish(t, h, &p2pv1.PublishItemsRequest{}); r.AcceptedSeq != 12 {
		t.Errorf("seq 0 gave %d", r.AcceptedSeq)
	}
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Seq: math.MaxUint64 - 1}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a seq near the end: %v", err)
	}
}

// The setting is off by default: no phone link on the server, and the setting needs p2p.
func TestPhoneLinkOffByDefault(t *testing.T) {
	if NewServer(nil, nil).Phone() != nil {
		t.Error("a server has a phone link without the setting")
	}
	s := Settings{Phone: Phone{Enabled: true}}
	s.SetDefaults()
	if err := s.Validate(); err != nil { // the phone link's own setting stays while networking is off
		t.Errorf("phone.enabled without p2p.enabled: %v", err)
	}
}

// With sign-in on, a caller who is not an admin reaches no method: the gateway asks the
// Authorize hook with each rpc, and every phone link rpc is NEED_ADMIN.
func TestPhoneLinkNonAdminRefused(t *testing.T) {
	hub := NewPhoneHub("acme", "gw")
	local, err := newPhoneLink(hub).Local()
	if err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	auth := func(_ *protocol.Caller, rpc *transcode.Rpc, _ proto.Message) (string, error) {
		asked.Add(1)
		if n := protocol.Needs(rpc); n == optionsv1.Need_NEED_ADMIN || n == optionsv1.Need_NEED_PHONE_LINK {
			return "", status.Error(codes.PermissionDenied, "not an admin")
		}
		return "member", nil
	}
	g, err := protocol.New(t.Context(), protocol.Settings{AllowRemote: true, Listen: "127.0.0.1:8080"},
		protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local}, Identity: protocol.Identity{Authorize: auth}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = protocol.ServeListener(t.Context(), g, lis) }()
	for _, c := range []struct{ method, url, body string }{
		{"POST", "/v1/phone/networks/acme/items", `{"snapshot":true,"upserts":[{"id":"a"}]}`},
		{"GET", "/v1/phone/networks/acme/link/watch", ""},
		{"GET", "/v1/phone/networks/acme/phones", ""},
	} {
		req, _ := http.NewRequestWithContext(t.Context(), c.method, "http://"+lis.Addr().String()+c.url, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s: %d", c.method, c.url, res.StatusCode)
		}
	}
	if hub.Items() != 0 || asked.Load() == 0 {
		t.Errorf("items %d, asked %d", hub.Items(), asked.Load())
	}
}

// A seq is not an epoch: after a restart or on a new hub a phone holding seq N must not skip a
// different table whose seq is also N.
func TestPhoneHubResumeNeedsTheEpoch(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}, Upserts: []*p2pv1.PhoneItem{item("a")}})
	hello := func(c *PhoneConn) uint64 { return phoneFrameOf(t, c).GetHello().GetEpoch() }
	c0 := mustAttach(t, h, "p1")
	epoch := hello(c0)
	if epoch == 0 || epoch != h.epoch {
		t.Fatalf("the hello carries epoch %d, the hub holds %d", epoch, h.epoch)
	}
	h.Detach(c0)

	same, err := h.AttachResume("p1", "p1", "ios", false, h.seq, epoch)
	if err != nil {
		t.Fatal(err)
	}
	hello(same)
	noFrame(t, same) // the same table: nothing resent
	h.Detach(same)

	// Another hub (a restart) at the same seq: the phone's epoch is not its own, the table is sent.
	h2 := NewPhoneHub("acme", "gw")
	publish(t, h2, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}, Upserts: []*p2pv1.PhoneItem{item("b")}})
	if h2.seq != h.seq || h2.epoch == epoch {
		t.Fatalf("setup: seq %d/%d epoch %d/%d", h.seq, h2.seq, epoch, h2.epoch)
	}
	c2, err := h2.AttachResume("p1", "p1", "ios", false, h.seq, epoch)
	if err != nil {
		t.Fatal(err)
	}
	hello(c2)
	if f := phoneFrameOf(t, c2).GetItems(); f == nil || !f.Snapshot || f.Upserts[0].Id != "b" {
		t.Fatalf("a phone of another table got %v", f)
	}
	// A phone that sends no epoch (a client that predates it) gets the table too.
	c3, _ := h.AttachResume("p1", "p1", "ios", false, h.seq, 0)
	hello(c3)
	if phoneFrameOf(t, c3).GetItems() == nil {
		t.Fatal("no epoch, no table")
	}
	// A snapshot with a lower seq never lowers the hub's own.
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}, Seq: 50, Upserts: []*p2pv1.PhoneItem{item("c")}})
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}, Seq: 5, Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("d")}})
	if h.seq <= 50 {
		t.Fatalf("seq went back to %d", h.seq)
	}
}

// 256 rows of 1 KiB are 256 KiB: more than one frame. The update is refused so the writer never
// meets a frame it must reset on.
func TestPhoneHubTableMustFitOneFrame(t *testing.T) {
	fat := func(id string) *p2pv1.PhoneItem {
		it := item(id)
		it.Line = strings.Repeat("x", PhoneMaxRow-200)
		if proto.Size(it) > PhoneMaxRow {
			t.Fatalf("setup: %d", proto.Size(it))
		}
		return it
	}
	var all, some []*p2pv1.PhoneItem
	for i := range PhoneMaxItems {
		all = append(all, fat(strconv.Itoa(i)))
	}
	some = all[:100]
	h := NewPhoneHub("acme", "gw")
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Snapshot: true, Upserts: all, PairedPeers: []string{"p1"}}); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("256 rows of 1 KiB: %v", err)
	}
	if h.Items() != 0 || h.seq != 0 {
		t.Fatal("a refused update changed the table")
	}
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: some, PairedPeers: []string{"p1"}})
	// Grown past the frame in deltas: refused at the delta that crosses it, the table stays.
	if _, err := h.Publish(&p2pv1.PublishItemsRequest{Upserts: all[100:]}); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("a delta over the frame: %v", err)
	}
	c := mustAttach(t, h, "p1")
	phoneFrameOf(t, c)
	if b := <-c.Frames(); len(b) > PhoneMaxFrame {
		t.Fatalf("the table frame is %d bytes", len(b))
	}
	// Replacing rows in place does not double-count them.
	publish(t, h, &p2pv1.PublishItemsRequest{Upserts: some})
}

// A repeat of an answer still in flight, on a new stream after a redial, gets its result there.
func TestPhoneHubRepeatAnswerAcrossRedial(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"p1"}, Upserts: []*p2pv1.PhoneItem{item("a")}})
	app := watchApp(t, h)
	c1 := mustAttach(t, h, "p1")
	app.next(t)
	phoneFrameOf(t, c1)
	phoneFrameOf(t, c1)
	_, frame := answerBytes(t, &p2pv1.PhoneAnswer{ItemId: "a", AnswerId: "x1", Signed: []byte("s")})
	h.HandleFrame(c1, frame, 0)
	if app.next(t).GetAnswerReceived() == nil {
		t.Fatal("the app was not told")
	}
	h.Detach(c1)
	app.next(t)
	c2 := mustAttach(t, h, "p1")
	app.next(t)
	phoneFrameOf(t, c2)
	phoneFrameOf(t, c2)
	h.HandleFrame(c2, frame, 0) // the repeat: in flight, the app is not told twice
	if err := h.Resolve(&p2pv1.ResolveAnswerRequest{FromPeer: "p1", AnswerId: "x1", Status: p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_ACCEPTED}); err != nil {
		t.Fatal(err)
	}
	if r := phoneFrameOf(t, c2).GetResult(); r.GetAnswerId() != "x1" || r.GetStatus() != p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_ACCEPTED {
		t.Fatalf("the new stream got %v", r)
	}
	noFrame(t, c1)
}

// One row over 1 KiB is refused alone (RFC 0052, Term review): the others are applied, the
// answer names the row, and an older row with its id goes, so no stale prompt stays.
func TestPhoneHubRefusesOnlyTheLongRow(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a"), item("b")}})
	long := &p2pv1.PhoneItem{Id: "a", Line: strings.Repeat("x", PhoneMaxRow)}
	res := publish(t, h, &p2pv1.PublishItemsRequest{Upserts: []*p2pv1.PhoneItem{item("c"), long, item("d")}})
	if len(res.Refused) != 1 || res.Refused[0].Id != "a" || res.Refused[0].Reason != "too_large" {
		t.Fatalf("refused = %v", res.Refused)
	}
	if h.Items() != 3 { // b, c, d; the old a is gone
		t.Fatalf("items = %d", h.Items())
	}
	res = publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{long, item("e")}})
	if len(res.Refused) != 1 || h.Items() != 1 {
		t.Fatalf("snapshot: refused %v, items %d", res.Refused, h.Items())
	}
	if res = publish(t, h, &p2pv1.PublishItemsRequest{Upserts: []*p2pv1.PhoneItem{item("f")}}); len(res.Refused) != 0 {
		t.Fatalf("refused = %v", res.Refused)
	}
}

// A reason is any snake case word, or empty; anything else is refused (RFC 0052, Term review).
func TestPhoneSnakeCase(t *testing.T) {
	for s, want := range map[string]bool{"": true, "wrong_audience": true, "unknown_item": true, "a1_b2": true,
		"Wrong": false, "a-b": false, "a b": false, "é": false, strings.Repeat("a", 64): true, strings.Repeat("a", 65): false} {
		if phoneSnakeCase(s) != want {
			t.Errorf("phoneSnakeCase(%q) != %v", s, want)
		}
	}
}

// The terminal app's fixed answer vector (2026-12-12, an invented key: the private scalar is 32
// bytes of 0x11, never a real key): the frame as the gateway forwards it, the digest the app
// computed and the signature it made. VerifyPhoneAnswer and DomainDigest must agree with the
// app's own verifier on it, so the two sides cannot drift.
func TestPhoneAnswerTermVector(t *testing.T) {
	const (
		frameB64  = "CiRpdG1fOWYyYzRlN2ExYjNkNWY2MDcxODI5M2E0YjVjNmQ3ZTgSQDQ5OGQxYTAwZTY1Njk1MzM5ZDFkYjU4MjcxZGE4NDU3MDNiMWM4MjZlZDYyOGRkZjdjNmUxNzk0MTVkODIzMjAavgN7ImF1ZCI6Imluc3RfdGVzdF9tYWMiLCJjb2RlIjoiZGVueSIsImV4cGlyZXNfYXQiOjE3OTcwNDAwNjAwMDAsImhhc2giOiJlMzI1NTk5NjI2ZWI2ZDhjZWZkNzA3MjQ4NWViZjYwMWU4ZjJmMzBkNWVkMTY1ZDYyMzA1YmU0ODk1MDc3M2ViIiwiaXRlbSI6Iml0bV85ZjJjNGU3YTFiM2Q1ZjYwNzE4MjkzYTRiNWM2ZDdlOCIsIm5ldCI6Im5ldF90ZXN0Iiwibm9kZSI6IjEyRDNLb29XVGVzdE5vZGUiLCJub25jZSI6IkFBRUNBd1FGQmdjSUNRb0xEQTBPRHciLCJvcCI6IjQ5OGQxYTAwZTY1Njk1MzM5ZDFkYjU4MjcxZGE4NDU3MDNiMWM4MjZlZDYyOGRkZjdjNmUxNzk0MTVkODIzMjAiLCJyZXF1ZXN0X2hhc2giOiI0MzRkNDNmNTZjNmRiODgzMTA4MTQ1MjkxMmY1YWFiOTM0ZTEzNGFkNTUxY2Y4MTI5MWRjODNjYjY1MjdjZDc2Iiwic2lnbmVkX2F0IjoxNzk3MDQwMDAwMDAwLCJ2IjoxfSJA5WjgbsbzoPwQll0waJQreRGUjb88X5MKtv2HTzd9g2cCj2bh8ZEjgo7vAadLdutj6GuSPe1tPGjNBELI+wGZuigB"
		keyHex    = "040217e617f0b6443928278f96999e69a23a4f2c152bdf6d6cdf66e5b80282d4ed194a7debcb97712d2dda3ca85aa8765a56f45fc758599652f2897c65306e5794" // gitleaks:allow (public half of an invented test key)
		digestHex = "1af2c533fd076baefab6b328057000c2076aeb31d382e476826740be372c6c65"
		sigHex    = "e568e06ec6f3a0fc10965d3068942b7911948dbf3c5f930ab6fd874f377d8367028f66e1f19123828eef01a74b76eb63e86b923ded6d3c68cd0442c8fb0199ba"
	)
	raw, err := base64.StdEncoding.DecodeString(frameB64)
	if err != nil {
		t.Fatal(err)
	}
	var a p2pv1.PhoneAnswer
	if err := proto.Unmarshal(raw, &a); err != nil {
		t.Fatal(err)
	}
	pub, _ := hex.DecodeString(keyHex)
	key := append([]byte{KeyP256}, pub...)
	sig, _ := hex.DecodeString(sigHex)
	if !bytes.Equal(a.GetSignature(), sig) {
		t.Fatal("the frame carries another signature than the vector")
	}
	d := DomainDigest(PhoneAnswerDomain, a.GetSigned())
	if hex.EncodeToString(d[:]) != digestHex {
		t.Fatalf("digest = %x", d)
	}
	if !VerifyPhoneAnswer(key, a.GetSigned(), a.GetSignature()) {
		t.Fatal("the vector does not verify")
	}
	bad := append([]byte(nil), a.GetSigned()...)
	bad[len(bad)-3] ^= 1
	if VerifyPhoneAnswer(key, bad, a.GetSignature()) {
		t.Fatal("a changed message verifies")
	}
	if a.GetItemId() == "" || a.GetAnswerId() == "" || a.GetSigner() != p2pv1.PhoneSigner_PHONE_SIGNER_P256_RAW {
		t.Fatalf("envelope = %v", &a)
	}
}

// watchAs is watchApp for an app that names its install id.
func watchAs(t *testing.T, h *PhoneHub, install string) *fakeApp {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	a := &fakeApp{events: make(chan *p2pv1.WatchLinkResponse, 128), done: make(chan error, 1), cancel: cancel}
	go func() {
		a.done <- h.WatchAs(ctx, install, func(r *p2pv1.WatchLinkResponse) error { a.events <- r; return nil })
	}()
	t.Cleanup(cancel)
	a.next(t)
	return a
}

// A watch with an install id yields a phone hello that carries it (the phone's aud); the app's
// check of an answer's aud against that id is the wrong_audience refusal (RFC 0052).
func TestPhoneHubHelloCarriesInstallID(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	key, pub := phoneKey(t)
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a")}, PairedPeers: []string{"p1", "p2", "p3"}})
	if got := phoneFrameOf(t, mustAttach(t, h, "p2")).GetHello().GetInstallId(); got != "" {
		t.Fatalf("a hello before any watch carries %q", got)
	}
	app := watchAs(t, h, "inst_X")
	c := mustAttach(t, h, "p1")
	aud := phoneFrameOf(t, c).GetHello().GetInstallId()
	if aud != "inst_X" {
		t.Fatalf("hello install_id = %q", aud)
	}
	phoneFrameOf(t, c)
	app.next(t)
	signed := []byte(`{"aud":"` + aud + `","code":"deny","item":"a","v":1}`)
	sig := mustSign(t, key, PhoneAnswerDomain, signed)
	if !VerifyPhoneAnswer(pub, signed, sig) {
		t.Fatal("an answer built with the hello's aud does not verify")
	}
	var claim struct{ Aud string }
	if err := json.Unmarshal(signed, &claim); err != nil || claim.Aud != aud {
		t.Fatalf("aud %q is not the hello's %q", claim.Aud, aud)
	}
	other := []byte(`{"aud":"inst_Y","code":"deny","item":"a","v":1}`)
	if err := json.Unmarshal(other, &claim); err != nil || claim.Aud == aud {
		t.Fatal("a foreign aud matches the hello: the app would not refuse wrong_audience")
	}
	// An app that names no id keeps the last.
	app.cancel()
	watchAs(t, h, "")
	if got := phoneFrameOf(t, mustAttach(t, h, "p3")).GetHello().GetInstallId(); got != "inst_X" {
		t.Fatalf("hello after an unnamed watch = %q", got)
	}
}

// With the phone link off every method answers not_found with the reason phone_link_disabled;
// a network the node is not in stays a plain not_found.
func TestPhoneLinkOffReason(t *testing.T) {
	ctx := t.Context()
	off := OffPhoneLink()
	_, err := off.ListPhones(ctx, &p2pv1.ListPhonesRequest{Network: "acme"})
	if status.Code(err) != codes.NotFound || protocol.Reason(err) != protocol.ReasonPhoneLinkDisabled {
		t.Fatalf("off: %v (%q)", err, protocol.Reason(err))
	}
	if _, err := off.PublishItems(ctx, &p2pv1.PublishItemsRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("no network: %v", err)
	}
	on := newPhoneLink(NewPhoneHub("acme", "gw"))
	_, err = on.ListPhones(ctx, &p2pv1.ListPhonesRequest{Network: "other"})
	if status.Code(err) != codes.NotFound || protocol.Reason(err) != "" {
		t.Fatalf("not in network: %v (%q)", err, protocol.Reason(err))
	}
}

// When the watch ends the table is cleared and every phone gets an empty snapshot; a takeover
// by another app clears nothing.
func TestPhoneHubWatchEndClearsTable(t *testing.T) {
	h := NewPhoneHub("acme", "gw")
	publish(t, h, &p2pv1.PublishItemsRequest{Snapshot: true, Upserts: []*p2pv1.PhoneItem{item("a"), item("b")}, PairedPeers: []string{"p1"}})
	app := watchApp(t, h)
	c := mustAttach(t, h, "p1")
	phoneFrameOf(t, c)
	phoneFrameOf(t, c)
	app2 := watchApp(t, h) // takes over: the table stays
	if err := <-app.done; status.Code(err) != codes.Aborted {
		t.Fatalf("taken-over watch ended with %v, want Aborted", err)
	}
	noFrame(t, c)
	if h.Items() != 2 {
		t.Fatalf("a takeover cleared the table: %d", h.Items())
	}
	app2.cancel()
	if err := <-app2.done; err != nil && status.Code(err) != codes.Canceled {
		t.Fatalf("cancelled watch ended with %v", err)
	}
	it := phoneFrameOf(t, c).GetItems()
	if !it.GetSnapshot() || len(it.GetUpserts()) != 0 || it.GetSeq() != 2 {
		t.Fatalf("end frame = %v", it)
	}
	if h.Items() != 0 {
		t.Fatalf("table = %d", h.Items())
	}
	// Nothing to clear, nothing sent.
	watchApp(t, h).cancel()
	noFrame(t, c)
}

// TestPhoneAnswerText is RFC 0052's text rule: the text sits inside the signed bytes, so the
// device key covers it; the two codes take it, every other code refuses it.
func TestPhoneAnswerText(t *testing.T) {
	key, pub := phoneKey(t)
	const none = "\x00none"
	signedWith := func(code, text string) []byte {
		if text == none {
			return []byte(`{"code":"` + code + `","item":"a","v":1}`)
		}
		b, _ := json.Marshal(text)
		return []byte(`{"code":"` + code + `","item":"a","text":` + string(b) + `,"v":1}`)
	}
	signed := signedWith("reply", "use the staging db, not prod")
	sig := mustSign(t, key, PhoneAnswerDomain, signed)
	if !VerifyPhoneAnswer(pub, signed, sig) {
		t.Fatal("a signed answer with text does not verify")
	}
	if got, err := PhoneAnswerText(signed); err != nil || got != "use the staging db, not prod" {
		t.Fatalf("text = %q, %v", got, err)
	}
	if VerifyPhoneAnswer(pub, signedWith("reply", "use the production db, not prod"), sig) {
		t.Error("tampered text verified")
	}
	if got, err := PhoneAnswerText(signedWith("deny_with_reason", "Z\u00fcrich \u65e5\u672c\u8a9e \"quoted\" \\")); err != nil || got == "" {
		t.Errorf("a deny_with_reason with unicode and escapes: %q, %v", got, err)
	}
	if _, err := PhoneAnswerText(signedWith("reply", strings.Repeat("\u00e9", PhoneMaxText))); err != nil {
		t.Errorf("500 characters (1000 bytes) refused: %v", err)
	}
	for name, s := range map[string][]byte{
		"501 characters":     signedWith("reply", strings.Repeat("\u00e9", PhoneMaxText+1)),
		"a newline":          signedWith("deny_with_reason", "a\nb"),
		"a tab":              signedWith("reply", "a\tb"),
		"a bidi override":    signedWith("reply", "a\u202eb"),
		"a line separator":   signedWith("reply", "a\u2028b"),
		"text on deny":       signedWith("deny", "why"),
		"text on allow_once": signedWith("allow_once", "x"),
		"reply without text": signedWith("reply", none),
		"empty reason text":  signedWith("deny_with_reason", ""),
		"not JSON":           []byte("nope"),
		"invalid UTF-8":      []byte("{\"code\":\"reply\",\"text\":\"a\xffb\"}"),
	} {
		if _, err := PhoneAnswerText(s); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// The strict rules on the raw bytes: what encoding/json would read, the answer refuses.
	raw := func(body string) []byte { return []byte(`{"code":"reply","item":"a",` + body + `,"v":1}`) }
	for name, s := range map[string][]byte{
		"a repeated text key": raw(`"text":"a","text":"b"`),
		"a Text key":          raw(`"Text":"a"`),
		"a CODE key":          []byte(`{"CODE":"reply","text":"a","v":1}`),
		"a repeated code key": []byte(`{"code":"deny","code":"reply","text":"a","v":1}`),
		"an unknown key":      raw(`"text":"a","extra":1`),
		"a \\u000a escape":    raw(`"text":"a\u000ab"`),
		"a \\/ escape":        raw(`"text":"a\/b"`),
		"a \\u0041 escape":    raw(`"text":"\u0041"`),
		"a lone surrogate":    raw(`"text":"\ud800"`),
		"a zero width space":  raw("\"text\":\"a\u200bb\""),
		"a byte order mark":   raw("\"text\":\"a\ufeffb\""),
		"a tag character":     raw("\"text\":\"a\U000e0041b\""),
		"a soft hyphen":       raw("\"text\":\"a\u00adb\""),
		"trailing bytes":      append(raw(`"text":"a"`), '{'),
	} {
		if _, err := PhoneAnswerText(s); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if got, err := PhoneAnswerText(raw(`"text":"say \"hi\" \\ ok"`)); err != nil || got != `say "hi" \ ok` {
		t.Errorf("the two escapes: %q, %v", got, err)
	}
	if got, err := PhoneAnswerText(signedWith("deny", none)); err != nil || got != "" {
		t.Errorf("a plain deny: %q, %v", got, err)
	}
}

func TestPhoneLanguage(t *testing.T) {
	for in, want := range map[string]string{
		"en": "en", "pt-BR": "pt-BR", "": "", "en_US": "", "h r": "", "hr\n": "", "é": "",
		strings.Repeat("a", 35): strings.Repeat("a", 35), strings.Repeat("a", 36): "",
	} {
		if got := phoneLanguage(in); got != want {
			t.Errorf("phoneLanguage(%q) = %q, want %q", in, got, want)
		}
	}
	h := NewPhoneHub("n", "g")
	c := &PhoneConn{}
	h.SetLanguage(c, "hr")
	if h.Language(c) != "hr" {
		t.Fatal("a valid tag is kept")
	}
	h.SetLanguage(c, "bad tag")
	if h.Language(c) != "" {
		t.Fatal("an invalid tag becomes empty")
	}
}
