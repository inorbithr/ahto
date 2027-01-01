package p2p

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/hex"
	"math/big"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// The two fixtures of RFC 0052 ("The phone may start work on the Mac"), byte for byte. The key is
// a test key, never a real one. ECDSA signatures differ on every run, so a fixture checks by
// verifying; the digest is fixed.
const (
	fxPrivate = "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"
	fxPublic  = "04515c3d6eb9e396b904d3feca7f54fdcd0cc1e997bf375dca515ad0a6c3b4035f4536be3a50f318fbf9a5475902a221502bef0d57e08c53b2cc0a56f17d9f9354"
	fxDevice  = "4269889431e3131966fcaf6a45714194"
)

type requestFixture struct {
	name       string
	req        PhoneRequestSigned
	signed     string
	textSHA    string
	digest     string
	sampleSig  string
	signedSize int
}

var requestFixtures = []requestFixture{
	{
		name: "send_text",
		req: PhoneRequestSigned{Kind: PhoneKindSendText, Target: "t-7f3a91c2", TargetKind: "terminal", Text: "go test ./src/p2p -run TestPhone", Submit: true,
			DeviceID: fxDevice, Aud: "4f8c1a7e9b2d4c63a5e0b1d2c3f40516", Net: "net-example", Node: "12D3KooWExampleGatewayPeer", Nonce: "AAECAwQFBgcICQoLDA0ODw", ExpiresAt: 1797422460000},
		signed:     `{"aud":"4f8c1a7e9b2d4c63a5e0b1d2c3f40516","device_id":"4269889431e3131966fcaf6a45714194","expires_at":1797422460000,"kind":"send_text","net":"net-example","node":"12D3KooWExampleGatewayPeer","nonce":"AAECAwQFBgcICQoLDA0ODw","submit":true,"target":"t-7f3a91c2","target_kind":"terminal","text_sha256":"6774e97fa8c2c3eee932c3344d291b9e48a2c131cf911619aa3bf658f0961751","v":1}`,
		textSHA:    "6774e97fa8c2c3eee932c3344d291b9e48a2c131cf911619aa3bf658f0961751",
		digest:     "a56ded60dc8fd6bf79c80538bec60c445199eb80bc5b80b5a05789b9276d2640",
		sampleSig:  "32ee1546d4127d3aa0e4d72f63fafeb07eebe6b92c999186b8a515ce3fc74887703b112885711813b0172f4537047404758e96c2e8699f0598d156f54d7f81b1",
		signedSize: 372,
	},
	{
		name: "start_workflow",
		req: PhoneRequestSigned{Kind: PhoneKindStartWorkflow, Name: "wf-release-check", Project: "p-ahto",
			DeviceID: fxDevice, Aud: "4f8c1a7e9b2d4c63a5e0b1d2c3f40516", Net: "net-example", Node: "12D3KooWExampleGatewayPeer", Nonce: "EBESExQVFhcYGRobHB0eHw", ExpiresAt: 1797422460000},
		signed:     `{"aud":"4f8c1a7e9b2d4c63a5e0b1d2c3f40516","device_id":"4269889431e3131966fcaf6a45714194","expires_at":1797422460000,"kind":"start_workflow","name":"wf-release-check","net":"net-example","node":"12D3KooWExampleGatewayPeer","nonce":"EBESExQVFhcYGRobHB0eHw","project":"p-ahto","text_sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","v":1}`,
		textSHA:    "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		digest:     "e405da3303fca79d0c1ef2612c66e73aaa10624b1b7c3986c64bd71b89fa2959",
		sampleSig:  "314534c57d9f5dd06309ad0ca5fd111a4e877d0bb686a76b0050a14e236659f03adfff32a36e5e50dac7c886c39039103ea5c6b5222698f197d1a256527510a0",
		signedSize: 361,
	},
}

func fixtureKey(t testing.TB) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	d, _ := hex.DecodeString(fxPrivate)
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), d)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := KeyV2(k)
	if err != nil {
		t.Fatal(err)
	}
	if want := fxPublic; hex.EncodeToString(pub[1:]) != want {
		t.Fatalf("the fixture's public key is %x, want %s", pub[1:], want)
	}
	return k, pub
}

func TestPhoneRequestFixtures(t *testing.T) {
	key, pub := fixtureKey(t)
	if got := AnswerKeyID(pub[1:]); got != fxDevice {
		t.Fatalf("device_id = %s, want %s", got, fxDevice)
	}
	for _, f := range requestFixtures {
		t.Run(f.name, func(t *testing.T) {
			got, err := f.req.Bytes()
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != f.signed || len(got) != f.signedSize {
				t.Fatalf("signed bytes\n got %s (%d)\nwant %s (%d)", got, len(got), f.signed, f.signedSize)
			}
			if sum := sha256.Sum256([]byte(f.req.Text)); hex.EncodeToString(sum[:]) != f.textSHA {
				t.Fatalf("text_sha256 = %x, want %s", sum, f.textSHA)
			}
			if dg := DomainDigest(PhoneRequestDomain, got); hex.EncodeToString(dg[:]) != f.digest {
				t.Fatalf("digest = %x, want %s", dg, f.digest)
			}
			sample, _ := hex.DecodeString(f.sampleSig)
			if !VerifyPhoneRequest(pub, got, sample) {
				t.Fatal("the fixture's sample signature does not verify")
			}
			// A fresh signature (they differ on every run) verifies too, and nothing else does.
			sig, err := SignDomain(key, PhoneRequestDomain, got)
			if err != nil || !VerifyPhoneRequest(pub, got, sig) {
				t.Fatalf("a fresh signature does not verify: %v", err)
			}
			flipped := bytes.Clone(got)
			flipped[len(flipped)/2] ^= 1
			if VerifyPhoneRequest(pub, flipped, sample) {
				t.Fatal("a changed byte still verifies")
			}
			if VerifyPhoneAnswer(pub, got, sample) {
				t.Fatal("a request signature verifies as an answer")
			}
			ans, _ := SignDomain(key, PhoneAnswerDomain, got)
			if VerifyPhoneRequest(pub, got, ans) {
				t.Fatal("an answer signature verifies as a request")
			}
			// The high s is refused, though the curve takes it.
			high := bytes.Clone(sample)
			s := new(big.Int).Sub(elliptic.P256().Params().N, new(big.Int).SetBytes(sample[32:]))
			s.FillBytes(high[32:])
			if VerifyPhoneRequest(pub, got, high) {
				t.Fatal("a high s verifies")
			}
		})
	}
}

func TestPhoneRequestSignedRefusals(t *testing.T) {
	ok := requestFixtures[0].req
	for name, mod := range map[string]func(r *PhoneRequestSigned){
		"unknown kind":          func(r *PhoneRequestSigned) { r.Kind = "run" },
		"no target":             func(r *PhoneRequestSigned) { r.Target = "" },
		"no target kind":        func(r *PhoneRequestSigned) { r.TargetKind = "" },
		"other target kind":     func(r *PhoneRequestSigned) { r.TargetKind = "pane" },
		"submit for an agent":   func(r *PhoneRequestSigned) { r.TargetKind = "agent" },
		"a workflow's name":     func(r *PhoneRequestSigned) { r.Name = "wf" },
		"short nonce":           func(r *PhoneRequestSigned) { r.Nonce = "AAEC" },
		"not base64url":         func(r *PhoneRequestSigned) { r.Nonce = strings.Repeat("+", 22) },
		"expiry zero":           func(r *PhoneRequestSigned) { r.ExpiresAt = 0 },
		"expiry over 2^53":      func(r *PhoneRequestSigned) { r.ExpiresAt = 1 << 53 },
		"a quote in the target": func(r *PhoneRequestSigned) { r.Target = `t"1` },
		"a non-ASCII net":       func(r *PhoneRequestSigned) { r.Net = "nét" },
		"no audience":           func(r *PhoneRequestSigned) { r.Aud = "" },
	} {
		r := ok
		mod(&r)
		if b, err := r.Bytes(); err == nil {
			t.Errorf("%s: built %s", name, b)
		}
	}
	wf := requestFixtures[1].req
	wf.Target, wf.TargetKind = "t", "terminal"
	if _, err := wf.Bytes(); err == nil {
		t.Error("a workflow with a target was built")
	}
}

// signedExpiring is stand-in signed bytes of size bytes (at least the key) whose expires_at is ms.
func signedExpiring(ms int64, size int) []byte {
	b := []byte(`{"expires_at":` + strconv.FormatInt(ms, 10) + `}`)
	for len(b) < size {
		b = append(b, ' ')
	}
	return b
}

// requestFrame is a whole PhoneFrame holding a request that expires in 30 s, and the request itself.
func requestFrame(id, text string, signed int) (frame []byte, req *p2pv1.PhoneRequest) {
	return requestFrameAt(id, text, signed, time.Now().Add(30*time.Second).UnixMilli())
}

func requestFrameAt(id, text string, signed int, expires int64) (frame []byte, req *p2pv1.PhoneRequest) {
	req = &p2pv1.PhoneRequest{Id: id, Kind: p2pv1.PhoneRequestKind_PHONE_REQUEST_KIND_SEND_TEXT, Target: "t-1", TargetKind: "terminal",
		Text: text, Signed: signedExpiring(expires, signed), Signature: make([]byte, 64), Signer: p2pv1.PhoneSigner_PHONE_SIGNER_P256_RAW}
	frame, _ = proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Request{Request: req}})
	return frame, req
}

// requestHub is a hub with one paired phone and an app watching, requests on or off.
func requestHub(t *testing.T, on bool) (*PhoneHub, *PhoneConn, *fakeApp) {
	t.Helper()
	h := NewPhoneHub("acme", "gw")
	h.requests.Store(on)
	publish(t, h, &p2pv1.PublishItemsRequest{PairedPeers: []string{"phone"}, Upserts: []*p2pv1.PhoneItem{item("a")}})
	app := watchApp(t, h)
	c, err := h.Attach("phone", "Phone", "ios", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	for len(c.out) > 0 {
		<-c.out
	}
	if app.next(t).GetPeerChanged() == nil { // the phone's connect, from the app's side
		t.Fatal("the app's first event after the hello is not the phone's connect")
	}
	return h, c, app
}

func wantResult(t *testing.T, c *PhoneConn, id string, st p2pv1.PhoneRequestStatus, reason string) {
	t.Helper()
	r := phoneFrameOf(t, c).GetRequestResult()
	if r.GetId() != id || r.GetStatus() != st || r.GetReason() != reason {
		t.Fatalf("result = %v, want %s %v %q", r, id, st, reason)
	}
}

const (
	stQueued  = p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_QUEUED
	stDone    = p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_DONE
	stRefused = p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_REFUSED
	stExpired = p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_EXPIRED
)

// With p2p.phone.requests off a request is answered gateway_off and never forwarded.
func TestPhoneRequestGatewayOff(t *testing.T) {
	h, c, app := requestHub(t, false)
	f, _ := requestFrame("r1", "ls", 300)
	h.HandleFrame(c, f, 0)
	wantResult(t, c, "r1", stRefused, "gateway_off")
	noEvent(t, app)
	// Nothing is stored: the same request is refused again, not remembered.
	h.HandleFrame(c, f, 0)
	wantResult(t, c, "r1", stRefused, "gateway_off")
	if len(h.results) != 0 || len(h.reqPending) != 0 {
		t.Fatal("a refused request left state behind")
	}
}

func TestPhoneRequestTooLargeAndBad(t *testing.T) {
	h, c, app := requestHub(t, true)
	for name, tc := range map[string]struct {
		frame  []byte
		id     string
		reason string
	}{
		"text over 1 KiB":    {mustFrame(requestFrame("r1", strings.Repeat("x", PhoneMaxRequestText+1), 300)), "r1", "too_large"},
		"request over 4 KiB": {mustFrame(requestFrame("r2", "ls", PhoneMaxRequest)), "r2", "too_large"},
		"no id":              {mustFrame(requestFrame("", "ls", 300)), "", "bad_request"},
		"long id":            {mustFrame(requestFrame(strings.Repeat("i", phoneMaxID+1), "ls", 300)), strings.Repeat("i", phoneMaxID), "bad_request"},
	} {
		h.HandleFrame(c, tc.frame, 0)
		r := phoneFrameOf(t, c).GetRequestResult()
		if r.GetId() != tc.id || r.GetStatus() != stRefused || r.GetReason() != tc.reason {
			t.Errorf("%s: result = %v, want %q %s", name, r, tc.id, tc.reason)
		}
	}
	// The limits themselves pass: 1024 bytes of text, a whole request just under 4 KiB.
	ok, _ := requestFrame("r3", strings.Repeat("x", PhoneMaxRequestText), 2800)
	h.HandleFrame(c, ok, 0)
	if app.next(t).GetRequestReceived() == nil {
		t.Fatal("a request at the limits was not relayed")
	}
	// The id twice is refused rather than read two ways.
	req := []byte{0x0a, 1, 'a', 0x0a, 1, 'b'}
	f := append([]byte{0x8a, 0x01, byte(len(req))}, req...)
	h.HandleFrame(c, f, 0)
	wantResult(t, c, "b", stRefused, "bad_request")
	noEvent(t, app)
}

func mustFrame(f []byte, _ *p2pv1.PhoneRequest) []byte { return f }

// The round trip: the app gets the bytes the phone sent, QUEUED then DONE come back, a repeat gets
// the stored result and the app is not told twice, and a late second result is relayed once.
func TestPhoneRequestRelayRoundTrip(t *testing.T) {
	h, c, app := requestHub(t, true)
	f, sent := requestFrame("r1", "go test ./...", 300)
	h.HandleFrame(c, f, 0)
	got := app.next(t).GetRequestReceived()
	var seen p2pv1.PhoneRequest
	if got.GetFromPeer() != "phone" || got.GetAnswerId() != "r1" || proto.Unmarshal(got.GetAnswerFrame(), &seen) != nil || !proto.Equal(&seen, sent) {
		t.Fatalf("request = %v", got)
	}
	if !bytes.Contains(f, got.GetAnswerFrame()) { // the bytes the phone sent, not a re-encoding
		t.Fatal("the app did not get the phone's own bytes")
	}
	noFrame(t, c)

	// The same request while it is open and has no result: nothing is sent, the app is not told.
	h.HandleFrame(c, f, 0)
	noEvent(t, app)
	noFrame(t, c)

	resolve := func(st p2pv1.PhoneRequestStatus, reason string) error {
		return h.ResolveRequest(&p2pv1.ResolvePhoneRequestRequest{RequestId: "r1", FromPeer: "phone", Status: st, Reason: reason})
	}
	if err := resolve(stQueued, ""); err != nil {
		t.Fatal(err)
	}
	wantResult(t, c, "r1", stQueued, "")
	h.HandleFrame(c, f, 0) // a retry while queued: the stored QUEUED, not the app
	wantResult(t, c, "r1", stQueued, "")
	noEvent(t, app)

	if err := resolve(stDone, ""); err != nil { // the second result, late
		t.Fatal(err)
	}
	wantResult(t, c, "r1", stDone, "")
	h.HandleFrame(c, f, 0) // a retry after the end: the stored last result
	wantResult(t, c, "r1", stDone, "")
	noEvent(t, app)

	// A result for a request that is not open is dropped and counted, never relayed.
	err := resolve(stDone, "")
	if status.Code(err) != codes.InvalidArgument || h.RequestsDropped() != 1 {
		t.Fatalf("a result with no record: %v, dropped %d", err, h.RequestsDropped())
	}
	noFrame(t, c)
	for _, bad := range []*p2pv1.ResolvePhoneRequestRequest{{RequestId: "r1", FromPeer: "phone"}, {RequestId: "r1", FromPeer: "phone", Status: stDone, Reason: "Bad Reason"}} {
		if status.Code(h.ResolveRequest(bad)) != codes.InvalidArgument {
			t.Fatalf("%v was accepted", bad)
		}
	}

	// A request id never settles an answer's key, nor the reverse.
	if len(h.pending) != 0 || len(h.perItem) != 0 {
		t.Fatal("a request touched the answer tables")
	}
	// REFUSED and EXPIRED close it too, with the app's reason.
	for i, st := range []p2pv1.PhoneRequestStatus{stRefused, stExpired} {
		id := string(rune('a'+i)) + "x"
		fr, _ := requestFrame(id, "ls", 300)
		h.HandleFrame(c, fr, 0)
		app.next(t)
		if err := h.ResolveRequest(&p2pv1.ResolvePhoneRequestRequest{RequestId: id, FromPeer: "phone", Status: st, Reason: "replay"}); err != nil {
			t.Fatal(err)
		}
		wantResult(t, c, id, st, "replay")
	}
}

// The app that was to settle a request is gone: the phone is told no_app and nothing is stored.
func TestPhoneRequestNoApp(t *testing.T) {
	h, c, app := requestHub(t, true)
	f, _ := requestFrame("r1", "ls", 300)
	h.HandleFrame(c, f, 0)
	app.next(t)
	app.cancel()
	if err := <-app.done; err != nil {
		t.Fatal(err)
	}
	wantResult(t, c, "r1", stRefused, "no_app")
	if phoneFrameOf(t, c).GetItems() == nil { // the table, emptied with the app
		t.Fatal("expected the emptied table")
	}
	h.HandleFrame(c, f, 0) // no app now
	wantResult(t, c, "r1", stRefused, "no_app")
	if len(h.reqPending) != 0 || len(h.results) != 0 {
		t.Fatal("state left after the app went")
	}
}

// The app-bound queue is bounded: a full queue answers busy.
func TestPhoneRequestBusy(t *testing.T) {
	h, c, app := requestHub(t, true)
	h.mu.Lock()
	ch := h.watch.ch
	h.mu.Unlock()
	// The fake app moves events to its own buffer. Exactly as many as that buffer, the one event the
	// app then holds and the hub's queue take: after the last send nothing moves, and the queue is full.
	for range cap(app.events) + 1 + cap(ch) {
		ch <- &p2pv1.WatchLinkResponse{}
	}
	f, _ := requestFrame("over", "ls", 300)
	h.HandleFrame(c, f, 0)
	wantResult(t, c, "over", stRefused, "busy")
}

func TestPhoneOffersRelay(t *testing.T) {
	offers := &p2pv1.PhoneOffers{
		Workflows: []*p2pv1.PhoneOffer{{Id: "wf-release-check", Label: "Release check"}}, Tools: []*p2pv1.PhoneOffer{{Id: "claude", Label: "Claude"}},
		Projects: []*p2pv1.PhoneOffer{{Id: "p-ahto", Label: "ahto"}}, StartWorkflow: true, NewAgent: true, SendTextAgent: true}
	h, c, _ := requestHub(t, true)
	if err := h.PublishOffers(offers); err != nil {
		t.Fatal(err)
	}
	if got := phoneFrameOf(t, c).GetOffers(); !proto.Equal(got, offers) || !got.GetRequestsOn() {
		t.Fatalf("offers = %v", got)
	}
	if err := h.PublishOffers(offers); err != nil { // the same value again is not sent again
		t.Fatal(err)
	}
	noFrame(t, c)
	// A phone that connects later gets the last value, after the hello.
	h.mu.Lock()
	h.paired["late"] = struct{}{}
	h.mu.Unlock()
	late, err := h.Attach("late", "Late", "ios", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got *p2pv1.PhoneOffers
	for len(late.out) > 0 {
		if o := phoneFrameOf(t, late).GetOffers(); o != nil {
			got = o
		}
	}
	if !proto.Equal(got, offers) {
		t.Fatalf("the late phone got %v", got)
	}
	// An empty value turns every offer off.
	if err := h.PublishOffers(&p2pv1.PhoneOffers{}); err != nil {
		t.Fatal(err)
	}
	if got := phoneFrameOf(t, c).GetOffers(); got == nil || len(got.GetWorkflows()) != 0 || got.GetStartWorkflow() || !got.GetRequestsOn() {
		t.Fatalf("empty offers = %v", got)
	}
	// The publisher going away empties them again.
	if err := h.PublishOffers(offers); err != nil {
		t.Fatal(err)
	}
	phoneFrameOf(t, c)
	h.mu.Lock()
	h.clearPublished()
	h.mu.Unlock()
	if got := phoneFrameOf(t, c).GetOffers(); got == nil || got.GetStartWorkflow() || len(got.GetWorkflows()) != 0 {
		t.Fatalf("offers after the publisher left = %v", got)
	}
}

// With the gateway's switch off the phones are told an empty PhoneOffers whatever the app gives.
func TestPhoneOffersEmptyWhenOff(t *testing.T) {
	h, c, _ := requestHub(t, false)
	if err := h.PublishOffers(&p2pv1.PhoneOffers{Workflows: []*p2pv1.PhoneOffer{{Id: "wf"}}, StartWorkflow: true}); err != nil {
		t.Fatal(err)
	}
	got := phoneFrameOf(t, c).GetOffers()
	if got == nil || len(got.GetWorkflows()) != 0 || got.GetStartWorkflow() || got.GetRequestsOn() {
		t.Fatalf("offers with requests off = %v", got)
	}
}

// PublishOffersResponse.requests_on and the phone's requests_on follow p2p.phone.requests, also
// when it changes at runtime: the next offers sent carry the new value.
func TestPhoneOffersRequestsOn(t *testing.T) {
	h, c, _ := requestHub(t, false)
	s := newPhoneLink(h)
	ctx := t.Context()
	offers := &p2pv1.PhoneOffers{Workflows: []*p2pv1.PhoneOffer{{Id: "wf"}}, StartWorkflow: true}
	for _, on := range []bool{false, true, false} {
		s.WithRequests(on)
		res, err := s.PublishOffers(ctx, &p2pv1.PublishOffersRequest{Network: "acme", Offers: proto.Clone(offers).(*p2pv1.PhoneOffers)})
		if err != nil {
			t.Fatal(err)
		}
		if res.GetRequestsOn() != on {
			t.Fatalf("response requests_on = %v, want %v", res.GetRequestsOn(), on)
		}
		if got := phoneFrameOf(t, c).GetOffers(); got.GetRequestsOn() != on {
			t.Fatalf("phone frame requests_on = %v, want %v", got.GetRequestsOn(), on)
		}
	}
}

func TestPhoneOffersRefusals(t *testing.T) {
	h, _, _ := requestHub(t, true)
	many := make([]*p2pv1.PhoneOffer, PhoneMaxOffers+1)
	for i := range many {
		many[i] = &p2pv1.PhoneOffer{Id: string(rune('a'+i%26)) + strings.Repeat("x", i/26)}
	}
	for name, tc := range map[string]struct {
		o    *p2pv1.PhoneOffers
		code codes.Code
	}{
		"empty id":   {&p2pv1.PhoneOffers{Tools: []*p2pv1.PhoneOffer{{}}}, codes.InvalidArgument},
		"long id":    {&p2pv1.PhoneOffers{Tools: []*p2pv1.PhoneOffer{{Id: strings.Repeat("i", phoneMaxID+1)}}}, codes.InvalidArgument},
		"long label": {&p2pv1.PhoneOffers{Projects: []*p2pv1.PhoneOffer{{Id: "p", Label: strings.Repeat("l", phoneMaxProject+1)}}}, codes.InvalidArgument},
		"repeated":   {&p2pv1.PhoneOffers{Workflows: []*p2pv1.PhoneOffer{{Id: "w"}, {Id: "w"}}}, codes.InvalidArgument},
		"too many":   {&p2pv1.PhoneOffers{Workflows: many}, codes.ResourceExhausted},
	} {
		if err := h.PublishOffers(tc.o); status.Code(err) != tc.code {
			t.Errorf("%s: %v, want %v", name, err, tc.code)
		}
	}
	bare := NewPhoneHub("acme", "gw") // no app is watching
	if err := bare.PublishOffers(&p2pv1.PhoneOffers{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("with no app: %v", err)
	}
}

// Every setting of the link may stay on while the link is off.
func TestPhoneSettingsStayWhileTheLinkIsOff(t *testing.T) {
	s := Settings{Enabled: true, Dir: t.TempDir(), Networks: []Network{{ID: "acme"}},
		Phone: Phone{Agents: true, Terminals: true, Requests: true, Push: PushSettings{Enabled: true}, Attest: AttestRequire}}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Fatalf("with phone.enabled false: %v", err)
	}
}

// Over a real stream: a phone's SendRequest reaches the app as the phone's own bytes, the results
// come back through Recv, a flood is told rate_limited, and the stream stays open.
func TestPhoneStreamRequests(t *testing.T) {
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	mustRecv(t, s) // the table
	r.app.next(t)  // peer changed

	req := &p2pv1.PhoneRequest{Id: "AAECAwQFBgcICQoLDA0ODw", Kind: p2pv1.PhoneRequestKind_PHONE_REQUEST_KIND_START_WORKFLOW, Name: "wf", Project: "p",
		Signed: signedExpiring(time.Now().Add(30*time.Second).UnixMilli(), 0), Signature: make([]byte, 64), Signer: p2pv1.PhoneSigner_PHONE_SIGNER_P256_RAW}
	if err := s.SendRequest(req); err != nil { // the gateway's switch is off by default
		t.Fatal(err)
	}
	if res := mustRecv(t, s).GetRequestResult(); res.GetId() != req.Id || res.GetStatus() != stRefused || res.GetReason() != "gateway_off" {
		t.Fatalf("off: %v", res)
	}
	noEvent(t, r.app)

	r.link.WithRequests(true)
	if err := s.SendRequest(req); err != nil {
		t.Fatal(err)
	}
	got := r.app.next(t).GetRequestReceived()
	var seen p2pv1.PhoneRequest
	if got.GetAnswerId() != req.Id || proto.Unmarshal(got.GetAnswerFrame(), &seen) != nil || !proto.Equal(&seen, req) {
		t.Fatalf("app got %v", got)
	}
	if err := r.hub.ResolveRequest(&p2pv1.ResolvePhoneRequestRequest{RequestId: req.Id, FromPeer: got.GetFromPeer(), Status: stDone}); err != nil {
		t.Fatal(err)
	}
	if res := mustRecv(t, s).GetRequestResult(); res.GetStatus() != stDone || res.GetId() != req.Id {
		t.Fatalf("done: %v", res)
	}

	// A flood of distinct requests: the first burst is relayed or answered, the rest are told
	// rate_limited, and the stream is not reset (a request is not a frame flood).
	limited := 0
	for i := 0; i < 25; i++ {
		q := proto.Clone(req).(*p2pv1.PhoneRequest)
		q.Id = "flood-" + string(rune('a'+i))
		if err := s.SendRequest(q); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	for i := 0; i < 25 && limited == 0; i++ {
		f, err := recv(s, 2*time.Second)
		if err != nil {
			break
		}
		if res := f.GetRequestResult(); res.GetReason() == "rate_limited" {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("no request was told rate_limited")
	}
}

// The gateway's pre-filter on the signed expires_at: more than the 2 minute clock skew past is
// EXPIRED, more than 60 s plus the skew ahead or no number is bad_request, and a refused request is
// not relayed or kept.
func TestPhoneRequestExpiryPrefilter(t *testing.T) {
	h, c, app := requestHub(t, true)
	now := time.Now()
	for name, tc := range map[string]struct {
		expires int64
		st      p2pv1.PhoneRequestStatus
		reason  string
	}{
		"3 min behind":  {now.Add(-3 * time.Minute).UnixMilli(), p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_EXPIRED, "expired"},
		"3 min ahead":   {now.Add(phoneMaxAhead + 3*time.Minute).UnixMilli(), stRefused, "bad_request"},
		"far ahead":     {now.Add(time.Hour).UnixMilli(), stRefused, "bad_request"},
		"zero":          {0, stRefused, "bad_request"},
		"over 16 digit": {12345678901234567, stRefused, "bad_request"},
	} {
		f, _ := requestFrameAt("r-"+strings.ReplaceAll(name, " ", "-"), "ls", 300, tc.expires)
		h.HandleFrame(c, f, 0)
		r := phoneFrameOf(t, c).GetRequestResult()
		if r.GetStatus() != tc.st || r.GetReason() != tc.reason {
			t.Errorf("%s: result = %v, want %v %q", name, r, tc.st, tc.reason)
		}
	}
	// No expires_at at all.
	_, req := requestFrame("none", "ls", 0)
	req.Signed = []byte(`{"v":1}`)
	f, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Request{Request: req}})
	h.HandleFrame(c, f, 0)
	wantResult(t, c, "none", stRefused, "bad_request")
	noEvent(t, app)
	if len(h.reqPending) != 0 || len(h.results) != 0 {
		t.Fatal("a refused request left state behind")
	}
	// 59 s ahead is relayed.
	f, _ = requestFrameAt("ok", "ls", 300, time.Now().Add(59*time.Second).UnixMilli())
	h.HandleFrame(c, f, 0)
	if app.next(t).GetRequestReceived() == nil {
		t.Fatal("a request inside the window was not relayed")
	}
}

// A phone whose clock is 90 s ahead or behind is taken (the app accepts 2 minutes of skew); 3
// minutes either way is refused with the right code.
func TestPhoneRequestExpirySkew(t *testing.T) {
	h, c, app := requestHub(t, true)
	for name, tc := range map[string]struct {
		off    time.Duration // the signed expires_at, from the gateway's clock
		status p2pv1.PhoneRequestStatus
		reason string
	}{
		"90 s ahead":   {phoneMaxAhead + 90*time.Second, 0, ""},
		"90 s behind":  {-90 * time.Second, 0, ""},
		"3 min ahead":  {phoneMaxAhead + 3*time.Minute, stRefused, "bad_request"},
		"3 min behind": {-3 * time.Minute, p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_EXPIRED, "expired"},
	} {
		id := "r-" + strings.ReplaceAll(name, " ", "-")
		f, _ := requestFrameAt(id, "ls", 300, time.Now().Add(tc.off).UnixMilli())
		h.HandleFrame(c, f, 0)
		if tc.reason == "" {
			if app.next(t).GetRequestReceived().GetAnswerId() != id {
				t.Errorf("%s: not relayed to the app", name)
			}
			noFrame(t, c)
			continue
		}
		wantResult(t, c, id, tc.status, tc.reason)
		noEvent(t, app)
	}
}

// A request the app never settled is dropped by the sweep, and the phone is told it timed out
// (EXPIRED, "timeout") instead of hearing nothing.
func TestPhoneRequestSweepTellsPhone(t *testing.T) {
	h, c, app := requestHub(t, true)
	f, _ := requestFrame("stale", "ls", 300)
	h.HandleFrame(c, f, 0)
	app.next(t)
	h.mu.Lock()
	h.sweep(time.Now().Add(phoneResultTTL / 2)) // too early: still open
	open := len(h.reqPending)
	h.mu.Unlock()
	if open != 1 {
		t.Fatalf("open = %d before the result's life is up", open)
	}
	noFrame(t, c)
	h.mu.Lock()
	h.sweep(time.Now().Add(phoneResultTTL + time.Second))
	left, count := len(h.reqPending), len(h.reqOpen)
	h.mu.Unlock()
	if left != 0 || count != 0 {
		t.Fatalf("after the sweep: %d open, %d counted", left, count)
	}
	wantResult(t, c, "stale", p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_EXPIRED, "timeout")
}

// The flood limit is per phone, not per stream: a phone's streams share one budget.
func TestPhoneStreamRequestFloodIsPerPeer(t *testing.T) {
	r := newPhoneRig(t)
	r.link.WithRequests(true)
	a := r.mustDial(t, 0)
	b := r.mustDial(t, 0)
	mustRecv(t, a)
	mustRecv(t, b)
	exp := time.Now().Add(30 * time.Second).UnixMilli()
	// 15 each: under the burst of 20 on either stream alone, over it together.
	for i := 0; i < 15; i++ {
		for n, s := range []*PhoneSession{a, b} {
			q := &p2pv1.PhoneRequest{Id: "flood-" + string(rune('a'+n)) + string(rune('a'+i)), Kind: p2pv1.PhoneRequestKind_PHONE_REQUEST_KIND_START_WORKFLOW,
				Name: "wf", Project: "p", Signed: signedExpiring(exp, 0), Signature: make([]byte, 64)}
			if err := s.SendRequest(q); err != nil {
				t.Fatal(err)
			}
		}
	}
	limited := 0
	for _, s := range []*PhoneSession{a, b} {
		for {
			f, err := recv(s, 500*time.Millisecond)
			if err != nil {
				break
			}
			if f.GetRequestResult().GetReason() == "rate_limited" {
				limited++
			}
		}
	}
	if limited == 0 {
		t.Fatal("two streams of one phone got a budget each")
	}
	// A third stream of the same phone is refused outright: the cap is two streams per phone.
	if c, err := r.dial(t, r.kid, 0); err == nil {
		_, rerr := recv(c, time.Second)
		if rerr == nil {
			t.Fatal("a third stream stayed open")
		}
		_ = c.Close()
	}
}

// One phone cannot hold every pending slot: past its own cap it is told busy, and another phone
// still gets through.
func TestPhoneRequestPerPeerCap(t *testing.T) {
	h, c, app := requestHub(t, true)
	h.mu.Lock()
	h.paired["other"] = struct{}{}
	h.mu.Unlock()
	o, err := h.Attach("other", "Other", "ios", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	app.next(t) // the other phone's connect
	for i := 0; i < phoneMaxReqPerPeer; i++ {
		f, _ := requestFrame("p"+strconv.Itoa(i), "ls", 300)
		h.HandleFrame(c, f, 0)
		if app.next(t).GetRequestReceived() == nil {
			t.Fatalf("request %d was not relayed", i)
		}
	}
	f, _ := requestFrame("over", "ls", 300)
	h.HandleFrame(c, f, 0)
	wantResult(t, c, "over", stRefused, "busy")
	for len(o.out) > 0 {
		<-o.out
	}
	f, _ = requestFrame("theirs", "ls", 300)
	h.HandleFrame(o, f, 0)
	if app.next(t).GetRequestReceived() == nil {
		t.Fatal("another phone was shut out")
	}
	// A slot frees when the app settles one.
	if err := h.ResolveRequest(&p2pv1.ResolvePhoneRequestRequest{RequestId: "p0", FromPeer: "phone", Status: stDone}); err != nil {
		t.Fatal(err)
	}
	phoneFrameOf(t, c)
	f, _ = requestFrame("again", "ls", 300)
	h.HandleFrame(c, f, 0)
	if app.next(t).GetRequestReceived() == nil {
		t.Fatal("a freed slot was not usable")
	}
}

// Switching p2p.phone.requests off at runtime tells the phones at once, without a new publish.
func TestPhoneOffersSwitchOffTellsPhones(t *testing.T) {
	h, c, _ := requestHub(t, true)
	s := newPhoneLink(h)
	if err := h.PublishOffers(&p2pv1.PhoneOffers{Workflows: []*p2pv1.PhoneOffer{{Id: "wf"}}, StartWorkflow: true}); err != nil {
		t.Fatal(err)
	}
	if got := phoneFrameOf(t, c).GetOffers(); !got.GetRequestsOn() {
		t.Fatalf("on: %v", got)
	}
	s.WithRequests(false)
	if got := phoneFrameOf(t, c).GetOffers(); got == nil || got.GetRequestsOn() || got.GetStartWorkflow() || len(got.GetWorkflows()) != 0 {
		t.Fatalf("after switching off = %v", got)
	}
	s.WithRequests(false) // no change, no frame
	noFrame(t, c)
}
