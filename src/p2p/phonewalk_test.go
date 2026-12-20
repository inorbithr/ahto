package p2p

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// malformedTails are broken ends of a message, by what is wrong with them.
func malformedTails() map[string][]byte {
	over10 := bytes.Repeat([]byte{0xff}, 11)
	return map[string][]byte{
		"truncated tag":        {0x80},
		"truncated length":     {0x0a, 0x80},
		"length past the end":  {0x0a, 0x7f, 'x'},
		"varint over 10 bytes": append([]byte{0x10}, over10...),
		"start group":          {0x0b, 0x08},                    // field 1 group never closed
		"end group alone":      {0x0c},                          // field 1 end group
		"field number 0":       {0x00, 0x01},                    // tag 0 is not a field
		"fixed32 cut":          {0x0d, 1, 2},                    // field 1 fixed32 with 2 bytes
		"fixed64 cut":          {0x09, 1, 2, 3},                 // field 1 fixed64 with 3 bytes
		"text past the end":    {0x32, 0x05, 'a'},               // field 6 (text) claims 5 bytes
		"id varint over 10":    append([]byte{0x08}, over10...), // field 1 as a varint
	}
}

// The two scans over a phone request (scanFields for the id and text, artifactCommentRefusal for
// the comment fields) read the outer wire through one walker. Each case feeds the same bytes to
// both entry points and pins what they did before the walker: scanFields keeps what it read before
// the break; artifactCommentRefusal refuses a broken wire only after kind 4, and a broken element
// as bad_element.
func TestPhoneRequestScansMalformedWire(t *testing.T) {
	str := func(num protowire.Number, s string) []byte {
		return protowire.AppendString(protowire.AppendTag(nil, num, protowire.BytesType), s)
	}
	vint := func(num protowire.Number, v uint64) []byte {
		return protowire.AppendVarint(protowire.AppendTag(nil, num, protowire.VarintType), v)
	}
	cat := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	comment := func(kind uint64) []byte { // a good comment's fields, with the kind chosen
		return cat(str(1, "r1"), vint(2, kind), str(12, "art"), vint(13, 1), str(14, string(cat(str(1, "node"), str(2, "n")))))
	}
	tail := malformedTails()
	for name, bad := range tail {
		// scanFields keeps the id read before the break and sees no repeat.
		id, text, rep := scanFields(cat(str(1, "r1"), bad), 1, 6)
		if string(id) != "r1" || text != nil || rep {
			t.Errorf("%s: scanFields = %q %q %v, want r1 nil false", name, id, text, rep)
		}
		// artifactCommentRefusal: kind 4 first, then the broken tail, is bad_request.
		if got := artifactCommentRefusal(cat(comment(4), bad)); got != phoneReasonBadRequest {
			t.Errorf("%s: kind 4 refusal = %q, want bad_request", name, got)
		}
		// The wide kind 4|1<<32 is read as 4.
		if got := artifactCommentRefusal(cat(comment(4|1<<32), bad)); got != phoneReasonBadRequest {
			t.Errorf("%s: wide kind refusal = %q, want bad_request", name, got)
		}
		// Any other kind keeps "" whatever follows: the check only guards kind 4.
		for _, k := range []uint64{0, 1, 2, 3, 5, 1 << 32} {
			if got := artifactCommentRefusal(cat(comment(k), bad)); got != "" {
				t.Errorf("%s: kind %d refusal = %q, want empty", name, k, got)
			}
		}
		// A broken tail before the kind hides the kind from the scan: no kind 4 was read.
		if got := artifactCommentRefusal(cat(bad, comment(4))); got != "" {
			t.Errorf("%s: tail before kind = %q, want empty", name, got)
		}
	}
	// An element that breaks is bad_element, for each break.
	for name, bad := range tail {
		el := cat(str(1, "node"), str(2, "n"), bad)
		req := cat(str(1, "r1"), vint(2, 4), str(12, "art"), vint(13, 1), str(14, string(el)))
		if got := artifactCommentRefusal(req); got != phoneReasonBadElement {
			t.Errorf("element %s: refusal = %q, want bad_element", name, got)
		}
	}
	// Wrong wire types for the checked fields are skipped, so the field reads as absent.
	for name, tc := range map[string]struct {
		req  []byte
		want string
	}{
		"kind as bytes":       {cat(str(1, "r"), str(2, "\x04"), str(12, "a"), vint(13, 1)), ""},
		"artifact as varint":  {cat(vint(2, 4), vint(12, 7), vint(13, 1), str(14, string(cat(str(1, "node"), str(2, "n"))))), phoneReasonBadArtifact},
		"version as bytes":    {cat(vint(2, 4), str(12, "a"), str(13, "\x01"), str(14, string(cat(str(1, "node"), str(2, "n"))))), phoneReasonBadVersion},
		"element as varint":   {cat(vint(2, 4), str(12, "a"), vint(13, 1), vint(14, 1)), phoneReasonBadElement},
		"element kind varint": {cat(vint(2, 4), str(12, "a"), vint(13, 1), str(14, string(cat(vint(1, 1), str(2, "n"))))), phoneReasonBadElement},
		"reply_to as varint":  {cat(comment(4), vint(15, 1)), ""},
		"good":                {comment(4), ""},
	} {
		if got := artifactCommentRefusal(tc.req); got != tc.want {
			t.Errorf("%s: refusal = %q, want %q", name, got, tc.want)
		}
	}
	// A group around the fields is skipped whole and the fields after it are still read.
	group := cat(protowire.AppendTag(nil, 9, protowire.StartGroupType), vint(1, 1), protowire.AppendTag(nil, 9, protowire.EndGroupType))
	if got := artifactCommentRefusal(cat(group, comment(4))); got != "" {
		t.Errorf("group then good comment = %q, want empty", got)
	}
	if id, _, _ := scanFields(cat(group, str(1, "r1")), 1, 6); string(id) != "r1" {
		t.Errorf("group then id: scanFields id = %q", id)
	}
	// A repeated id or text is reported; the last value wins.
	if id, text, rep := scanFields(cat(str(1, "a"), str(6, "t"), str(1, "b")), 1, 6); string(id) != "b" || string(text) != "t" || !rep {
		t.Errorf("repeat: %q %q %v", id, text, rep)
	}
}

// walkFields stops when fn says so and hands out slices of the message, not copies.
func TestWalkFieldsStopsAndSlices(t *testing.T) {
	m := protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 9)
	m = protowire.AppendString(protowire.AppendTag(m, 2, protowire.BytesType), "hello")
	seen := 0
	err := walkFields(m, func(num protowire.Number, typ protowire.Type, v []byte, n uint64) bool {
		seen++
		return false
	})
	if err != nil || seen != 1 {
		t.Fatalf("early stop: err %v seen %d", err, seen)
	}
	var got []byte
	if err := walkFields(m, func(num protowire.Number, typ protowire.Type, v []byte, n uint64) bool {
		if typ == protowire.BytesType {
			got = v
		}
		return true
	}); err != nil || string(got) != "hello" || &got[0] != &m[len(m)-5] {
		t.Fatalf("slice: err %v got %q", err, got)
	}
}

// A phone request whose wire is malformed is refused bad_request for every kind (known or not),
// and nothing reaches the app; the same request without the broken end is relayed.
func TestPhoneRequestMalformedWireRefusedForEveryKind(t *testing.T) {
	body := func(kind uint64, tail []byte) []byte {
		req := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "k"+strconv.FormatUint(kind, 10))
		req = protowire.AppendVarint(protowire.AppendTag(req, 2, protowire.VarintType), kind)
		req = protowire.AppendString(protowire.AppendTag(req, 6, protowire.BytesType), "ls")
		req = protowire.AppendString(protowire.AppendTag(req, 8, protowire.BytesType), string(signedExpiring(time.Now().Add(30*time.Second).UnixMilli(), 300)))
		req = append(req, tail...)
		return protowire.AppendBytes(protowire.AppendTag(nil, 17, protowire.BytesType), req)
	}
	for _, kind := range []uint64{0, 1, 2, 3, 9, 1 << 40} {
		h, c, app := requestHub(t, true)
		h.HandleFrame(c, body(kind, nil), 0)
		if app.next(t).GetRequestReceived() == nil {
			t.Fatalf("kind %d: the good request was not relayed", kind)
		}
		for _, bad := range malformedTails() {
			h, c, app := requestHub(t, true) // a fresh phone each time: the flood limit is per phone
			h.HandleFrame(c, body(kind, bad), 0)
			wantResult(t, c, "k"+strconv.FormatUint(kind, 10), stRefused, "bad_request")
			noEvent(t, app)
		}
	}
}

// A phone answer whose wire is malformed is refused, as a request is: it takes no pending slot, no
// per-item count and no attest counter step, and nothing reaches the app. The answer carries a
// valid assertion, so it would have moved the counter had it been taken.
func TestPhoneAnswerMalformedWireTakesNothing(t *testing.T) {
	for name, bad := range malformedTails() {
		a := newAttestHub(t, AttestRequire, "")
		a.attested(t)
		signed := []byte(`{"code":"allow_once","item":"a","op":"bad","v":1}`)
		field := func(num protowire.Number, v []byte) []byte {
			return protowire.AppendBytes(protowire.AppendTag(nil, num, protowire.BytesType), v)
		}
		ans := bytes.Join([][]byte{field(1, []byte("a")), field(2, []byte("bad")), field(3, signed),
			field(7, a.d.assert(t, signed, 1, testAppID)), bad}, nil)
		a.h.HandleFrame(a.c, field(5, ans), 0)
		select {
		case fr := <-a.c.out:
			var f p2pv1.PhoneFrame
			_ = proto.Unmarshal(fr, &f)
			if f.GetResult().GetReason() != phoneReasonBadFrame {
				t.Errorf("%s: refusal = %v, want bad_frame", name, &f)
			}
		default:
			t.Errorf("%s: the phone got no refusal", name)
		}
		if len(a.w.ch) != 0 {
			t.Errorf("%s: the app was told", name)
		}
		a.h.mu.Lock()
		slots, per := len(a.h.pending), a.h.perItem["a"]
		a.h.mu.Unlock()
		if slots != 0 || per != 0 {
			t.Errorf("%s: pending %d perItem %d, want 0 0", name, slots, per)
		}
		if e := a.h.attest.Load().m["phone"]; e == nil || e.Counter != 0 {
			t.Errorf("%s: attest counter moved: %+v", name, e)
		}
	}
}

// A request or answer whose string fields are not valid UTF-8 is refused: the wire is well formed,
// but a decoder rejects the frame, so the gateway must not relay it or open a slot for it.
func TestPhoneStringFieldsMustBeUTF8(t *testing.T) {
	badText := []byte{0xff, 0xfe}
	field := func(num protowire.Number, v []byte) []byte {
		return protowire.AppendBytes(protowire.AppendTag(nil, num, protowire.BytesType), v)
	}
	reqExpiry := field(8, signedExpiring(time.Now().Add(30*time.Second).UnixMilli(), 300))
	for _, num := range []protowire.Number{1, 3, 4, 5, 6, 11, 12, 15} {
		h, c, app := requestHub(t, true)
		req := bytes.Join([][]byte{field(1, []byte("u1")), field(num, badText), reqExpiry}, nil)
		h.HandleFrame(c, field(17, req), 0)
		r := phoneFrameOf(t, c).GetRequestResult()
		if r.GetStatus() != stRefused || r.GetReason() != "bad_request" || (num != 1 && r.GetId() != "u1") || (num == 1 && r.GetId() != "") {
			t.Errorf("request field %d: result %v", num, r)
		}
		noEvent(t, app)
		if n := h.reqOpen["phone"]; n != 0 || len(h.reqPending) != 0 {
			t.Errorf("request field %d took a slot: open %d pending %d", num, n, len(h.reqPending))
		}
	}
	for _, num := range []protowire.Number{1, 2} { // the element's strings
		h, c, app := requestHub(t, true)
		el := field(num, badText)
		req := bytes.Join([][]byte{field(1, []byte("u1")), field(14, el), reqExpiry}, nil)
		h.HandleFrame(c, field(17, req), 0)
		wantResult(t, c, "u1", stRefused, "bad_request")
		noEvent(t, app)
	}
	for _, num := range []protowire.Number{1, 2} { // an answer's item_id and answer_id
		a := newAttestHub(t, AttestRequire, "")
		a.attested(t)
		signed := []byte(`{"code":"allow_once","item":"a","op":"u2","v":1}`)
		ans := map[protowire.Number][]byte{1: []byte("a"), 2: []byte("u2"), 3: signed, 7: a.d.assert(t, signed, 1, testAppID)}
		ans[num] = []byte{0xff, 'i', 'd'}
		body := bytes.Join([][]byte{field(1, ans[1]), field(2, ans[2]), field(3, ans[3]), field(7, ans[7])}, nil)
		a.h.HandleFrame(a.c, field(5, body), 0)
		var f p2pv1.PhoneFrame
		if err := proto.Unmarshal(<-a.c.out, &f); err != nil || f.GetResult().GetReason() != phoneReasonBadFrame {
			t.Errorf("answer field %d: frame %v err %v, want bad_frame", num, &f, err)
		}
		a.h.mu.Lock()
		slots, per := len(a.h.pending), a.h.perItem["a"]
		a.h.mu.Unlock()
		if len(a.w.ch) != 0 || slots != 0 || per != 0 || a.h.attest.Load().m["phone"].Counter != 0 {
			t.Errorf("answer field %d took a slot or reached the app", num)
		}
	}
}

// An id over the cap is echoed cut on a rune boundary, so the refusal always encodes.
func TestPhoneRefusalEchoesIDOnRuneBoundary(t *testing.T) {
	long := strings.Repeat("a", phoneMaxID-1) + "é" // the 2-byte rune straddles the cut
	field := func(num protowire.Number, v []byte) []byte {
		return protowire.AppendBytes(protowire.AppendTag(nil, num, protowire.BytesType), v)
	}
	h, c, _ := requestHub(t, true)
	h.HandleFrame(c, field(17, field(1, []byte(long))), 0)
	wantResult(t, c, long[:phoneMaxID-1], stRefused, "bad_request")
	h.HandleFrame(c, field(5, bytes.Join([][]byte{field(1, []byte("a")), field(2, []byte(long))}, nil)), 0)
	var f p2pv1.PhoneFrame
	if err := proto.Unmarshal(<-c.out, &f); err != nil || f.GetResult().GetAnswerId() != long[:phoneMaxID-1] {
		t.Fatalf("answer refusal: %v, %v", &f, err)
	}
}

// An element that is malformed inside is refused bad_request whatever the kind: a decoder parses
// the nested message for every kind, so it is not relayed.
func TestPhoneMalformedElementRefusedForEveryKind(t *testing.T) {
	field := func(num protowire.Number, v []byte) []byte {
		return protowire.AppendBytes(protowire.AppendTag(nil, num, protowire.BytesType), v)
	}
	expiry := field(8, signedExpiring(time.Now().Add(30*time.Second).UnixMilli(), 300))
	for _, kind := range []uint64{0, 1, 3, 4, 9} { // 1 is start_workflow
		for _, bad := range malformedTails() {
			h, c, app := requestHub(t, true)
			req := bytes.Join([][]byte{field(1, []byte("e1")), protowire.AppendVarint(protowire.AppendTag(nil, 2, protowire.VarintType), kind),
				field(12, []byte("art")), field(14, bad), expiry}, nil)
			h.HandleFrame(c, field(17, req), 0)
			wantResult(t, c, "e1", stRefused, "bad_request")
			noEvent(t, app)
		}
	}
	// The case from the review: element bytes 0x0a 0x05 'n' (a length past the end).
	h, c, app := requestHub(t, true)
	req := bytes.Join([][]byte{field(1, []byte("e2")), field(14, []byte{0x0a, 0x05, 'n'}), expiry}, nil)
	h.HandleFrame(c, field(17, req), 0)
	wantResult(t, c, "e2", stRefused, "bad_request")
	noEvent(t, app)
}
