package p2p

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// The phone's requests to start work on the Mac (RFC 0052, "The phone may start work on the Mac").
// A request is one more frame on the phone stream and follows the answer's path: the hub relays
// the bytes the phone sent to the app that watches the link (a RequestReceived event) and the app
// answers through ResolvePhoneRequest. The gateway never reads the signed bytes: only the app holds
// the pinned key, so only the app verifies (VerifyPhoneRequest) and decides.

// VerifyPhoneRequest reports whether sig is a valid request signature over signed by key (KeyV2's
// form, a P-256 key): r || s, the low s, over DomainDigest(PhoneRequestDomain, signed). Only the
// terminal app calls it; the hub does not.
func VerifyPhoneRequest(key, signed, sig []byte) bool {
	return verifyPhoneSigned(PhoneRequestDomain, key, signed, sig)
}

// The kinds a request names in its signed bytes.
const (
	PhoneKindStartWorkflow = "start_workflow"
	PhoneKindNewAgent      = "new_agent"
	PhoneKindSendText      = "send_text"
	// PhoneKindArtifactComment is a comment on one element of an artifact's picture. It is the
	// proto value PHONE_REQUEST_KIND_ARTIFACT_COMMENT, lower case.
	PhoneKindArtifactComment = "artifact_comment"
)

// The element kinds an artifact comment names, and the longest artifact name, element id and reply_to
// the gateway lets through (bytes); phoneMaxID's number, said once for the three.
const (
	PhoneElementNode = "node"
	PhoneElementEdge = "edge"
	phoneMaxArtifact = phoneMaxID
	phoneReplyPrefix = "cmt-"
	phoneCommentKind = 4 // PHONE_REQUEST_KIND_ARTIFACT_COMMENT, read off the wire
)

// PhoneRequestSigned is what a phone signs for one request, field by field (RFC 0052, "What is
// signed, byte for byte"). The free text is not here, only its hash.
type PhoneRequestSigned struct {
	Kind        string // PhoneKind...
	Target      string // send_text: a terminal id or an agent id
	TargetKind  string // send_text: "agent" or "terminal"
	Name        string // start_workflow and new_agent: an offered id
	Project     string // start_workflow and new_agent: an offered id
	Text        string // send_text: hashed, never carried
	Submit      bool   // send_text to a terminal: press Enter
	Artifact    string // artifact_comment: the artifact's name
	Version     uint32 // artifact_comment: 1-based
	ElementKind string // artifact_comment: "node" or "edge"
	ElementID   string // artifact_comment: an element id; an edge is "from->to"
	ReplyTo     string // artifact_comment, optional: a "cmt-" id
	DeviceID    string // AnswerKeyID of the phone's key
	Aud         string // the app's install id
	Net         string // the network id
	Node        string // the Mac gateway's peer id
	Nonce       string // 16 random bytes, base64url, 22 characters; also the request id
	ExpiresAt   int64  // Unix milliseconds, below 2^53
}

// hasArtifact is true when a key only an artifact_comment carries is set.
func (r PhoneRequestSigned) hasArtifact() bool {
	return r.Artifact != "" || r.Version != 0 || r.ElementKind != "" || r.ElementID != "" || r.ReplyTo != ""
}

// phoneMaxDetail is the most characters (runes) of a result's detail; the gateway refuses the app's call over it
// rather than cut the words.
const phoneMaxDetail = 200

// phoneMaxExpiry is the bound the signed expires_at keeps: a JSON number a phone and the app both
// read exactly (2^53).
const phoneMaxExpiry = 1 << 53

// Bytes is the canonical JSON the phone signs: keys sorted bytewise, no space or newline outside
// strings, plain base-10 integers, ASCII only and no escape. It refuses a value the app would
// refuse, so a bad request is not signed.
func (r PhoneRequestSigned) Bytes() ([]byte, error) {
	switch r.Kind {
	case PhoneKindStartWorkflow, PhoneKindNewAgent:
		if r.Name == "" || r.Project == "" || r.Target != "" || r.TargetKind != "" || r.Submit || r.hasArtifact() {
			return nil, fmt.Errorf("p2p: a %s request names a name and a project and nothing else", r.Kind)
		}
	case PhoneKindSendText:
		if r.Target == "" || r.Name != "" || r.Project != "" || (r.TargetKind != "agent" && r.TargetKind != "terminal") ||
			(r.Submit && r.TargetKind != "terminal") || r.hasArtifact() {
			return nil, errors.New("p2p: a send_text request names a target and its kind, submit only for a terminal")
		}
	case PhoneKindArtifactComment:
		if r.Artifact == "" || len(r.Artifact) > phoneMaxArtifact || r.Version < 1 || r.ElementID == "" || len(r.ElementID) > phoneMaxArtifact ||
			(r.ElementKind != PhoneElementNode && r.ElementKind != PhoneElementEdge) || len(r.ReplyTo) > phoneMaxArtifact ||
			(r.ReplyTo != "" && !strings.HasPrefix(r.ReplyTo, phoneReplyPrefix)) ||
			r.Name != "" || r.Project != "" || r.Target != "" || r.TargetKind != "" || r.Submit {
			return nil, errors.New("p2p: an artifact_comment request names an artifact, its version from 1 and an element (node or edge), a reply_to only as cmt- and an id")
		}
	default:
		return nil, errors.New("p2p: a request kind is start_workflow, new_agent, send_text or artifact_comment")
	}
	if raw, err := base64.RawURLEncoding.Strict().DecodeString(r.Nonce); err != nil || len(raw) != 16 {
		return nil, errors.New("p2p: a nonce is 16 bytes in 22 base64url characters")
	}
	if r.ExpiresAt <= 0 || r.ExpiresAt >= phoneMaxExpiry {
		return nil, errors.New("p2p: expires_at is Unix milliseconds below 2^53")
	}
	sum := sha256.Sum256([]byte(r.Text))
	b := append(make([]byte, 0, 400), '{')
	var bad bool
	str := func(key, v string) {
		for i := 0; i < len(v); i++ {
			if c := v[i]; c < 0x20 || c > 0x7e || c == '"' || c == '\\' {
				bad = true
			}
		}
		b = append(b, '"')
		b = append(b, key...)
		b = append(b, '"', ':', '"')
		b = append(b, v...)
		b = append(b, '"', ',')
	}
	opt := func(key, v string) {
		if v != "" {
			str(key, v)
		}
	}
	// The keys in bytewise order.
	opt("artifact", r.Artifact)
	str("aud", r.Aud)
	str("device_id", r.DeviceID)
	opt("element_id", r.ElementID)
	opt("element_kind", r.ElementKind)
	b = append(b, `"expires_at":`...)
	b = strconv.AppendInt(b, r.ExpiresAt, 10)
	b = append(b, ',')
	str("kind", r.Kind)
	opt("name", r.Name)
	str("net", r.Net)
	str("node", r.Node)
	str("nonce", r.Nonce)
	opt("project", r.Project)
	opt("reply_to", r.ReplyTo)
	if r.Submit {
		b = append(b, `"submit":true,`...)
	}
	opt("target", r.Target)
	opt("target_kind", r.TargetKind)
	str("text_sha256", hex.EncodeToString(sum[:]))
	b = append(b, `"v":1`...)
	if r.Version > 0 {
		b = append(b, `,"version":`...)
		b = strconv.AppendUint(b, uint64(r.Version), 10)
	}
	b = append(b, '}')
	if bad || r.Aud == "" || r.DeviceID == "" || r.Net == "" || r.Node == "" {
		return nil, errors.New("p2p: a signed request holds printable ASCII without quote or backslash, and aud, device_id, net and node")
	}
	return b, nil
}

// requestResultFrame is a result; detail is the app's words and is "" for every result the gateway makes.
func requestResultFrame(id string, st p2pv1.PhoneRequestStatus, reason, detail string) []byte {
	phoneText(&reason)
	phoneText(&detail)
	return phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_RequestResult{RequestResult: &p2pv1.PhoneRequestResult{Id: id, Status: st, Reason: reason, Detail: detail}}})
}

// request relays one PhoneRequest to the app, or says why not to the phone. The checks are the
// gateway's column of RFC 0052's table: its switch, the size, a request that names its id twice,
// a repeat of one it has a result for, and the queue. The signature, the expiry and the text are
// the app's. Under h.mu.
func (h *PhoneHub) request(c *PhoneConn, req []byte, now time.Time) {
	id, text, repeated, wireErr := scanRequest(req) // the id and the text, once each
	refuse := func(reason string) {                 // the id is echoed, so it is capped and valid UTF-8
		c.offer(requestResultFrame(echoID(id), p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_REFUSED, reason, ""))
	}
	switch {
	case !h.own.gets(c.Peer):
		refuse(phoneReasonNotOwn)
		return
	case !h.requests.Load():
		refuse(phoneReasonGatewayOff)
		return
	case len(req) > PhoneMaxRequest || len(text) > PhoneMaxRequestText:
		refuse(phoneReasonTooLarge)
		return
	case wireErr != nil || repeated || len(id) == 0 || len(id) > phoneMaxID: // a malformed wire or a non-UTF-8 string is refused for every kind
		refuse(phoneReasonBadRequest)
		return
	}
	if reason := artifactCommentRefusal(req); reason != "" {
		refuse(reason)
		return
	}
	key := answerKey{c.Peer, string(id), true}
	if p, ok := h.reqPending[key]; ok { // open: the next result goes to the phone's newest stream, and a QUEUED one is said again
		p.conn = c
		h.reqPending[key] = p
		if r, ok := h.results[key]; ok {
			c.offer(r.frame)
		}
		return
	}
	if r, ok := h.results[key]; ok && now.Sub(r.at) < phoneResultTTL { // a retry after a cut: the same result, the app is not told again
		c.offer(r.frame)
		return
	}
	// A pre-filter on the expires_at the phone signed, read from the signed bytes without parsing
	// them: the app verifies and checks it again against the Mac's clock. Both bounds allow the
	// same 2 minutes of clock skew the app accepts, so a phone with a slightly wrong clock is
	// never refused here for what the app would take.
	nowMs := now.UnixMilli()
	switch exp := signedExpiry(req); {
	case exp <= 0 || exp > nowMs+(phoneMaxAhead+phoneClockSkew).Milliseconds():
		refuse(phoneReasonBadRequest)
		return
	case exp < nowMs-phoneClockSkew.Milliseconds():
		c.offer(requestResultFrame(string(id), p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_EXPIRED, phoneReasonExpired, ""))
		return
	}
	if h.watch == nil {
		refuse(phoneReasonNoApp)
		return
	}
	if len(h.reqPending) >= phoneMaxPendingReq {
		h.sweep(now)
	}
	if h.reqOpen[c.Peer] >= phoneMaxReqPerPeer || len(h.reqPending) >= phoneMaxPendingReq || !h.event(newAnswerEvent(c, key.id, req, now, true)) {
		refuse(phoneReasonBusy)
		return
	}
	h.reqPending[key] = pendingAnswer{conn: c, at: now}
	h.reqOpen[c.Peer]++
}

// artifactCommentRefusal is the gateway's column for an artifact_comment request, read off the wire
// without a decode and without a copy: the artifact, the version, the element and reply_to are
// bounded and shaped, and nothing else (the text's size is checked before). It returns "" for any
// other kind, so the common request costs one pass over its bytes. Whether the artifact, the
// version or the element exists is the terminal app's to decide.
func artifactCommentRefusal(req []byte) string {
	var kind, version uint64
	var artifact, element, replyTo []byte
	// A malformed outer wire is a refusal if the kind read before it is artifact_comment.
	malformed := walkFields(req, func(num protowire.Number, typ protowire.Type, v []byte, n uint64) bool {
		switch {
		case typ == protowire.VarintType && num == 2:
			kind = n
		case typ == protowire.VarintType && num == 13:
			version = n
		case typ == protowire.BytesType && num == 12:
			artifact = v
		case typ == protowire.BytesType && num == 14:
			element = v
		case typ == protowire.BytesType && num == 15:
			replyTo = v
		}
		return true
	}) != nil
	// An enum is read as an int32 by every decoder: the bits above 32 are dropped, so 4|1<<32 is
	// ARTIFACT_COMMENT to the app and must be one here.
	if int32(kind) != phoneCommentKind {
		return ""
	}
	if malformed { // fail closed: the app's decoder may read more of it than this scan
		return phoneReasonBadRequest
	}
	if len(artifact) == 0 || len(artifact) > phoneMaxArtifact {
		return phoneReasonBadArtifact
	}
	if version < 1 || version > math.MaxUint32 {
		return phoneReasonBadVersion
	}
	var ek, id []byte
	if walkFields(element, func(num protowire.Number, typ protowire.Type, v []byte, _ uint64) bool {
		if typ == protowire.BytesType {
			switch num {
			case 1:
				ek = v
			case 2:
				id = v
			}
		}
		return true
	}) != nil {
		return phoneReasonBadElement
	}
	if (string(ek) != PhoneElementNode && string(ek) != PhoneElementEdge) || len(id) == 0 || len(id) > phoneMaxArtifact {
		return phoneReasonBadElement
	}
	if len(replyTo) > 0 && (len(replyTo) > phoneMaxArtifact || !bytes.HasPrefix(replyTo, []byte(phoneReplyPrefix))) {
		return phoneReasonBadReplyTo
	}
	return ""
}

// closeReq forgets an open request and gives its place back to its phone. Under h.mu.
func (h *PhoneHub) closeReq(k answerKey) {
	delete(h.reqPending, k)
	if h.reqOpen[k.peer]--; h.reqOpen[k.peer] <= 0 {
		delete(h.reqOpen, k.peer)
	}
}

// phoneMaxAhead is how far past the gateway's clock a request's expires_at may be (RFC 0052).
const phoneMaxAhead = 60 * time.Second

// phoneClockSkew is the clock difference between a phone and the Mac that RFC 0052 accepts (2
// minutes), here on both bounds of expires_at. The app applies the same number to its own clock.
const phoneClockSkew = 2 * time.Minute

var expiresKey = []byte(`"expires_at":`)

// signedExpiry reads expires_at (Unix milliseconds) from the signed bytes of the PhoneRequest in
// req, 0 when there is none or it is not plain digits. It finds the key and reads digits: the
// signed form is canonical, and the app, which verifies, parses it properly.
func signedExpiry(req []byte) int64 {
	signed, _, _ := scanFields(req, 8, 8)
	i := bytes.Index(signed, expiresKey)
	if i < 0 {
		return 0
	}
	var n int64
	d := 0
	for _, c := range signed[i+len(expiresKey):] {
		if c < '0' || c > '9' {
			break
		}
		if d++; d > 16 {
			return 0
		}
		n = n*10 + int64(c-'0')
	}
	return n
}

// RefuseRequest answers the PhoneRequest in frame (a whole PhoneFrame) with reason and relays
// nothing: the stream loop's flood limit uses it, so a flood costs a scan and no queue slot.
func (h *PhoneHub) RefuseRequest(c *PhoneConn, frame []byte, reason string) {
	req, _, _ := scanFields(frame, 17, 17)
	id, _, _ := scanFields(req, 1, 1)
	if len(id) > phoneMaxID {
		id = id[:phoneMaxID]
	}
	c.offer(requestResultFrame(string(id), p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_REFUSED, reason, ""))
}

// ResolveRequest tells the phone what the app did with a request and keeps the last result, so the
// same request sent again gets it without the app hearing of it twice. QUEUED leaves the request
// open for its second result, DONE, REFUSED or EXPIRED closes it. A result for a request that is
// not open is dropped and counted: the gateway never invents one.
func (h *PhoneHub) ResolveRequest(req *p2pv1.ResolvePhoneRequestRequest) error {
	st := req.GetStatus()
	if st == p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_UNSPECIFIED {
		return status.Error(codes.InvalidArgument, "status is required")
	}
	if !phoneSnakeCase(req.GetReason()) {
		return status.Error(codes.InvalidArgument, "reason is snake case, at most 64 bytes")
	}
	if d := req.GetDetail(); utf8.RuneCountInString(d) > phoneMaxDetail || !utf8.ValidString(d) || strings.ContainsFunc(d, phoneBadRune) {
		return status.Errorf(codes.InvalidArgument, "detail is at most %d characters of valid text with no control character", phoneMaxDetail)
	}
	now := h.now()
	key := answerKey{req.GetFromPeer(), req.GetRequestId(), true}
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.reqPending[key]
	if !ok {
		h.reqDropped.Add(1)
		return status.Error(codes.InvalidArgument, "no such request is open")
	}
	if st != p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_QUEUED {
		h.closeReq(key)
	}
	frame := requestResultFrame(key.id, st, req.GetReason(), req.GetDetail())
	h.storeResult(key, phoneResult{frame: frame, at: now})
	p.conn.offer(frame)
	return nil
}

// RequestsDropped is how many results the app sent for a request that was not open.
func (h *PhoneHub) RequestsDropped() uint64 { return h.reqDropped.Load() }

// setRequests switches p2p.phone.requests. Going off takes back what was offered: if offers are
// held, the phones are sent the empty PhoneOffers (requests_on false) now, not at the next publish.
func (h *PhoneHub) setRequests(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.requests.Swap(on) && !on && h.offers.frame != nil {
		h.set(&h.offers, emptyOffersFrame, true)
	}
}

// emptyOffersFrame is the PhoneOffers of nothing: what the phones are told while a switch is off
// and when the publisher is gone. Built once.
var emptyOffersFrame = phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Offers{Offers: &p2pv1.PhoneOffers{}}})

// PublishOffers keeps offers as the last value and hands it, once, to every phone. With
// p2p.phone.requests off the value is empty whatever was given. It needs an open WatchLink stream.
func (h *PhoneHub) PublishOffers(offers *p2pv1.PhoneOffers) error {
	for _, l := range [][]*p2pv1.PhoneOffer{offers.GetWorkflows(), offers.GetTools(), offers.GetProjects()} {
		if len(l) > PhoneMaxOffers {
			return status.Errorf(codes.ResourceExhausted, "at most %d offers in a list", PhoneMaxOffers)
		}
		for i, o := range l {
			if o.GetId() == "" || len(o.GetId()) > phoneMaxID || !utf8.ValidString(o.GetId()) {
				return status.Errorf(codes.InvalidArgument, "offer %d: an id is 1 to %d bytes of valid UTF-8", i, phoneMaxID)
			}
			phoneText(&o.Label) // before the cap: a run of bad bytes is one character
			if tooLong(o.GetLabel(), phoneMaxProject) {
				return status.Errorf(codes.InvalidArgument, "offer %d: a label is at most %d characters", i, phoneMaxProject)
			}
			for j := range i { // at most 64 rows
				if l[j].GetId() == o.GetId() {
					return status.Errorf(codes.InvalidArgument, "offer %d: its id is listed twice", i)
				}
			}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.watch == nil {
		return status.Error(codes.FailedPrecondition, "no app is watching the phone link")
	}
	frame := emptyOffersFrame
	if h.requests.Load() {
		offers.RequestsOn = true // the gateway's own switch, whatever the app sent
		frame = phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Offers{Offers: offers}})
		if len(frame) > PhoneMaxFrame {
			return status.Errorf(codes.ResourceExhausted, "the offers would not fit one %d byte frame", PhoneMaxFrame)
		}
	}
	h.set(&h.offers, frame, true)
	return nil
}

// requestStrings are the fields PhoneRequest declares as string: id, target, name, project, text,
// target_kind, artifact, reply_to. A decoder rejects any of them that is not valid UTF-8.
const requestStrings = 1<<1 | 1<<3 | 1<<4 | 1<<5 | 1<<6 | 1<<11 | 1<<12 | 1<<15

// scanRequest reads, in one walk, the id and the text (once each: a repeat is reported) and fails
// on a malformed wire, or on a string field of the request or of its element that is not valid UTF-8.
func scanRequest(req []byte) (id, text []byte, repeated bool, err error) {
	var badField bool
	err = walkFields(req, func(num protowire.Number, typ protowire.Type, v []byte, _ uint64) bool {
		if typ != protowire.BytesType {
			return true
		}
		switch {
		case num == 14: // ArtifactElement: decoded whatever the kind; its kind and id are strings
			badField = !elementStringsValid(v)
		case num < 64 && requestStrings>>num&1 != 0:
			badField = !utf8.Valid(v)
		}
		switch num {
		case 1:
			repeated = repeated || id != nil
			id = v
		case 6:
			repeated = repeated || text != nil
			text = v
		}
		return !badField
	})
	if err == nil && badField {
		err = errBadField
	}
	return id, text, repeated, err
}

// elementStringsValid is false if an ArtifactElement is malformed or its kind or id is not valid UTF-8.
func elementStringsValid(m []byte) bool {
	ok := true
	if walkFields(m, func(num protowire.Number, typ protowire.Type, v []byte, _ uint64) bool {
		ok = ok && (typ != protowire.BytesType || num > 2 || utf8.Valid(v))
		return ok
	}) != nil {
		return false
	}
	return ok
}
