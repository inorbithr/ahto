package p2p

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// commentRequest is a good artifact_comment; a case changes one thing in it.
func commentRequest(id string, mod func(*p2pv1.PhoneRequest)) []byte {
	req := &p2pv1.PhoneRequest{Id: id, Kind: p2pv1.PhoneRequestKind_PHONE_REQUEST_KIND_ARTIFACT_COMMENT,
		Artifact: "release-flow", Version: 3, Element: &p2pv1.ArtifactElement{Kind: "edge", Id: "api->db"},
		ReplyTo: "cmt-7f3a", Text: "why not a queue here?",
		Signed: signedExpiring(time.Now().Add(30*time.Second).UnixMilli(), 300), Signature: make([]byte, 64), Signer: p2pv1.PhoneSigner_PHONE_SIGNER_P256_RAW}
	if mod != nil {
		mod(req)
	}
	b, _ := proto.Marshal(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Request{Request: req}})
	return b
}

// The gateway's checks for the new kind: it relays a good comment (with and without reply_to, a
// node or an edge, at every limit) and refuses each broken one with its own stable reason.
func TestPhoneArtifactCommentChecks(t *testing.T) {
	h, c, app := requestHub(t, true)
	long := strings.Repeat("a", phoneMaxArtifact+1)
	for i, ok := range []func(*p2pv1.PhoneRequest){
		nil,
		func(r *p2pv1.PhoneRequest) { r.ReplyTo = "" },
		func(r *p2pv1.PhoneRequest) { r.Element = &p2pv1.ArtifactElement{Kind: "node", Id: "api"} },
		func(r *p2pv1.PhoneRequest) { r.Artifact = long[1:]; r.Element.Id = long[1:]; r.Version = 1<<32 - 1 },
		func(r *p2pv1.PhoneRequest) { r.Text = strings.Repeat("x", PhoneMaxRequestText) },
	} {
		h.HandleFrame(c, commentRequest("ok"+string(rune('a'+i)), ok))
		if app.next(t).GetRequestReceived() == nil {
			t.Fatalf("good comment %d was not relayed", i)
		}
	}
	for _, tc := range map[string]struct {
		mod    func(*p2pv1.PhoneRequest)
		reason string
	}{
		"text over 1 KiB":    {func(r *p2pv1.PhoneRequest) { r.Text = strings.Repeat("x", PhoneMaxRequestText+1) }, "too_large"},
		"no artifact":        {func(r *p2pv1.PhoneRequest) { r.Artifact = "" }, "bad_artifact"},
		"long artifact":      {func(r *p2pv1.PhoneRequest) { r.Artifact = long }, "bad_artifact"},
		"version 0":          {func(r *p2pv1.PhoneRequest) { r.Version = 0 }, "bad_version"},
		"no element":         {func(r *p2pv1.PhoneRequest) { r.Element = nil }, "bad_element"},
		"element kind step":  {func(r *p2pv1.PhoneRequest) { r.Element.Kind = "step" }, "bad_element"},
		"element kind upper": {func(r *p2pv1.PhoneRequest) { r.Element.Kind = "Node" }, "bad_element"},
		"element no id":      {func(r *p2pv1.PhoneRequest) { r.Element.Id = "" }, "bad_element"},
		"element long id":    {func(r *p2pv1.PhoneRequest) { r.Element.Id = long }, "bad_element"},
		"reply_to not cmt-":  {func(r *p2pv1.PhoneRequest) { r.ReplyTo = "note-1" }, "bad_reply_to"},
		"reply_to too long":  {func(r *p2pv1.PhoneRequest) { r.ReplyTo = "cmt-" + long }, "bad_reply_to"},
	} {
		h.HandleFrame(c, commentRequest("bad", tc.mod))
		wantResult(t, c, "bad", stRefused, tc.reason)
		noEvent(t, app)
	}
	// Other kinds are not read for these fields: a send_text with no artifact still passes.
	f, _ := requestFrame("st", "ls", 300)
	h.HandleFrame(c, f)
	if app.next(t).GetRequestReceived() == nil {
		t.Fatal("a send_text was not relayed")
	}
	// With p2p.phone.requests off the comment is refused gateway_off, before any of these checks.
	h2, c2, _ := requestHub(t, false)
	h2.HandleFrame(c2, commentRequest("off", func(r *p2pv1.PhoneRequest) { r.Version = 0 }))
	wantResult(t, c2, "off", stRefused, "gateway_off")
}

// The offers: artifact_comment is carried while requests are on and is gone with them.
func TestPhoneOffersArtifactComment(t *testing.T) {
	h, c, _ := requestHub(t, true)
	s := newPhoneLink(h)
	offers := func() *p2pv1.PublishOffersRequest {
		return &p2pv1.PublishOffersRequest{Network: "acme", Offers: &p2pv1.PhoneOffers{ArtifactComment: true}}
	}
	s.WithRequests(true)
	if _, err := s.PublishOffers(t.Context(), offers()); err != nil {
		t.Fatal(err)
	}
	if got := phoneFrameOf(t, c).GetOffers(); !got.GetArtifactComment() || !got.GetRequestsOn() {
		t.Fatalf("offers = %v, want artifact_comment and requests_on", got)
	}
	s.WithRequests(false)
	if _, err := s.PublishOffers(t.Context(), offers()); err != nil {
		t.Fatal(err)
	}
	if got := phoneFrameOf(t, c).GetOffers(); got.GetArtifactComment() {
		t.Fatalf("offers while off = %v, want artifact_comment false", got)
	}
}

// What the phone reads and writes is protojson with the proto names; they are the contract.
func TestPhoneArtifactCommentProtoJSON(t *testing.T) {
	in := &p2pv1.PhoneRequest{Id: "x", Kind: p2pv1.PhoneRequestKind_PHONE_REQUEST_KIND_ARTIFACT_COMMENT, Text: "hi",
		Artifact: "a", Version: 2, Element: &p2pv1.ArtifactElement{Kind: "edge", Id: "1->2"}, ReplyTo: "cmt-1"}
	b, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"kind":`, `"artifact":"a"`, `"version":2`, `"element":`, `"id":"1->2"`, `"reply_to":"cmt-1"`} {
		if !strings.Contains(strings.ReplaceAll(string(b), `": `, `":`), want) {
			t.Errorf("protojson %s lacks %s", b, want)
		}
	}
	var out p2pv1.PhoneRequest
	if err := protojson.Unmarshal([]byte(`{"id":"x","kind":"PHONE_REQUEST_KIND_ARTIFACT_COMMENT","artifact":"a","version":2,"element":{"kind":"edge","id":"1->2"},"reply_to":"cmt-1","text":"hi"}`), &out); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(in, &out) {
		t.Fatalf("round trip: %v != %v", &out, in)
	}
	off := &p2pv1.PhoneOffers{ArtifactComment: true}
	if b, _ := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(off); !strings.Contains(strings.ReplaceAll(string(b), `": `, `":`), `"artifact_comment":true`) {
		t.Errorf("offers protojson = %s", b)
	}
	// The signed string of the kind is artifact_comment, the lower case of the enum's name.
	if want := strings.ToLower(strings.TrimPrefix(p2pv1.PhoneRequestKind_PHONE_REQUEST_KIND_ARTIFACT_COMMENT.String(), "PHONE_REQUEST_KIND_")); want != PhoneKindArtifactComment {
		t.Fatalf("signed kind %q, enum says %q", PhoneKindArtifactComment, want)
	}
}

// The new typed fields are inside the signed bytes, sorted, and each one changes them.
func TestPhoneArtifactCommentSigned(t *testing.T) {
	base := PhoneRequestSigned{Kind: PhoneKindArtifactComment, Artifact: "release-flow", Version: 3, ElementKind: "edge", ElementID: "api->db", ReplyTo: "cmt-7f3a", Text: "why?",
		DeviceID: fxDevice, Aud: "4f8c1a7e9b2d4c63a5e0b1d2c3f40516", Net: "net-example", Node: "12D3KooWExampleGatewayPeer", Nonce: "AAECAwQFBgcICQoLDA0ODw", ExpiresAt: 1797422460000}
	got, err := base.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	sum := "text_sha256"
	want := `{"artifact":"release-flow","aud":"4f8c1a7e9b2d4c63a5e0b1d2c3f40516","device_id":"` + fxDevice + `","element_id":"api->db","element_kind":"edge","expires_at":1797422460000,"kind":"artifact_comment","net":"net-example","node":"12D3KooWExampleGatewayPeer","nonce":"AAECAwQFBgcICQoLDA0ODw","reply_to":"cmt-7f3a","` + sum + `":"`
	if !strings.HasPrefix(string(got), want) || !strings.HasSuffix(string(got), `","v":1,"version":3}`) {
		t.Fatalf("signed bytes\n%s", got)
	}
	for name, mod := range map[string]func(*PhoneRequestSigned){
		"artifact": func(r *PhoneRequestSigned) { r.Artifact = "other" },
		"version":  func(r *PhoneRequestSigned) { r.Version = 4 },
		"kind":     func(r *PhoneRequestSigned) { r.ElementKind = "node" },
		"id":       func(r *PhoneRequestSigned) { r.ElementID = "api->cache" },
		"reply_to": func(r *PhoneRequestSigned) { r.ReplyTo = "" },
		"text":     func(r *PhoneRequestSigned) { r.Text = "else" },
	} {
		r := base
		mod(&r)
		if b, err := r.Bytes(); err != nil || string(b) == string(got) {
			t.Errorf("%s does not change the signed bytes (%v)", name, err)
		}
	}
	for name, mod := range map[string]func(*PhoneRequestSigned){
		"no artifact":   func(r *PhoneRequestSigned) { r.Artifact = "" },
		"version 0":     func(r *PhoneRequestSigned) { r.Version = 0 },
		"element step":  func(r *PhoneRequestSigned) { r.ElementKind = "step" },
		"no element id": func(r *PhoneRequestSigned) { r.ElementID = "" },
		"reply_to":      func(r *PhoneRequestSigned) { r.ReplyTo = "x-1" },
		"with a target": func(r *PhoneRequestSigned) { r.Target = "t" },
	} {
		r := base
		mod(&r)
		if _, err := r.Bytes(); err == nil {
			t.Errorf("%s: signed", name)
		}
	}
	// The other kinds carry none of the new keys.
	wf := requestFixtures[1].req
	wf.Artifact = "a"
	wf.Version = 1
	if b, err := wf.Bytes(); err == nil && strings.Contains(string(b), "version") {
		t.Error("a start_workflow signed an artifact")
	}
}
