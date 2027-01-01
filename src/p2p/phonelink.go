package p2p

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/network"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/inorbithr/ahto/sdk/go"
	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/picture"
	"github.com/inorbithr/ahto/src/protocol"
)

// PhoneLinkName is the phone link's name on the gateway.
const PhoneLinkName = "phonelink"

// PhoneAnswerDomain is the signing domain of a phone's answer (RFC 0052). No other domain in
// the tree is a prefix of it, or it of another.
const PhoneAnswerDomain = "ahto-phone-answer-v1"

// PhoneRequestDomain is the signing domain of a phone's request to start work on the Mac (RFC 0052,
// "The phone may start work on the Mac"). It is not a prefix of PhoneAnswerDomain or of any other
// domain, and none is a prefix of it (TestSigningDomainsArePrefixFree).
const PhoneRequestDomain = "ahto-phone-request-v1"

// The phone link's bounds (RFC 0052, "What the phone link is" and "Replay, a stolen phone"):
// what a gateway holds for the phone, whatever the app or a phone sends.
const (
	PhoneMaxItems       = 256      // items in the table
	PhoneMaxRow         = 1 << 10  // one encoded PhoneItem
	PhoneMaxDetail      = 64 << 10 // one detail's canonical bytes
	PhoneMaxAnswer      = 72 << 10 // one PhoneAnswer as the phone sent it
	PhoneMaxResults     = 1024     // answer results kept for a phone that retries
	PhoneMaxStreams     = 16       // phones connected at once
	PhoneMaxRequest     = 4 << 10  // one PhoneRequest as the phone sent it
	PhoneMaxRequestText = 1 << 10  // its text, in bytes
	PhoneMaxOffers      = 64       // ids in one list of PhoneOffers
	phoneMaxPending     = 64       // answers handed to the app and not resolved
	phoneMaxPendingReq  = 64       // requests handed to the app and not settled (a QUEUED one stays open)
	phoneMaxReqPerPeer  = 8        // of them, for one phone: one phone cannot hold every slot
	phoneMaxPerItem     = 4        // of them, for one item
	phoneMaxDetails     = 64       // detail requests handed to the app and not answered
	phoneMaxPeers       = 64       // phones the app may pair
	phoneMaxSeq         = 1 << 62  // the app's seq; the hub's own stays far from the end of uint64
	PhoneMaxText        = 500      // characters (runes) of the person's text in a signed answer
	phoneMaxID          = 128      // an item id, an answer id, a peer id, in bytes
	phoneOutQueue       = 32       // frames waiting for one phone's stream
	phoneWatchQueue     = 64       // events waiting for the app
	phoneResultTTL      = 11 * time.Minute
	phoneHelloVersion   = 1
	phoneReasonOff      = "off"
	phoneReasonBusy     = "busy"
	phoneReasonClosed   = "already_closed"
	phoneReasonTooLarge = "too_large"
	phoneReasonBadFrame = "bad_frame"
	// The refusals of a request (RFC 0052, "Refusals"): the gateway's own.
	phoneReasonGatewayOff  = "gateway_off"
	phoneReasonBadRequest  = "bad_request"
	phoneReasonNoApp       = "no_app"
	phoneReasonRateLimited = "rate_limited"
	phoneReasonExpired     = "expired"
	phoneReasonTimeout     = "timeout"
	// An artifact_comment the gateway refuses on its own (RFC 0052, 2026-12-19).
	phoneReasonBadArtifact = "bad_artifact" // no artifact name, or over 128 bytes
	phoneReasonBadVersion  = "bad_version"  // version 0 or absent
	phoneReasonBadElement  = "bad_element"  // no element, a kind other than node or edge, or an id empty or over 128 bytes
	phoneReasonBadReplyTo  = "bad_reply_to" // reply_to over 128 bytes or not starting cmt-
)

// PhoneConn is one phone's stream as the hub sees it: the stream handler (RFC 0052 step 3)
// writes what comes from Frames to the wire and hands the frames it reads to HandleFrame.
type PhoneConn struct {
	// Peer is the phone's peer id from the authenticated stream, never from a message.
	Peer       string
	Name       string
	DeviceKind string
	Relayed    bool

	out        chan []byte
	done       chan struct{}
	once       sync.Once
	lastSeen   time.Time    // under the hub's lock
	language   string       // the phone's hello language, validated (see phoneLanguage); under the hub's lock
	termQueued atomic.Int32 // terminal frames queued and not yet written (phoneterminals.go)
	viewQueued atomic.Int32 // and parts of views (phoneviews.go)

	challenge    [32]byte // the stream's App Attest challenge, until the phone spends it; under the hub's lock
	hasChallenge bool
}

// phoneLanguageMax is the longest BCP 47 tag kept (RFC 5646 advises 35 characters).
const phoneLanguageMax = 35

// phoneLanguage returns tag when it is at most 35 bytes of ASCII letters, digits and '-', else
// empty: a bad value is dropped without an error and never logged.
func phoneLanguage(tag string) string {
	if len(tag) > phoneLanguageMax {
		return ""
	}
	for i := 0; i < len(tag); i++ {
		c := tag[i]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if !letter && (c < '0' || c > '9') && c != '-' {
			return ""
		}
	}
	return tag
}

// SetLanguage keeps the language the phone's hello named (empty when it is not a plain tag).
// When it differs from what the hub held and the phone is attached, the app gets a
// PhonePeerChanged{CONNECTED} again with the language (the connect event went out at Attach,
// before the hello's language was read).
func (h *PhoneHub) SetLanguage(c *PhoneConn, tag string) {
	tag = phoneLanguage(tag)
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.language == tag {
		return
	}
	c.language = tag
	if _, ok := h.conns[c]; ok {
		h.event(&p2pv1.WatchLinkResponse{Event: &p2pv1.WatchLinkResponse_PeerChanged{PeerChanged: &p2pv1.PhonePeerChanged{
			PeerId: c.Peer, Name: c.Name, State: p2pv1.PhoneState_PHONE_STATE_CONNECTED, Relayed: c.Relayed, Language: tag}}})
	}
}

// Language is the phone's validated language tag, or empty.
func (h *PhoneHub) Language(c *PhoneConn) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return c.language
}

// Frames are the encoded PhoneFrames for the phone, in order. The slices are shared with
// every other phone: write them, never change them.
func (c *PhoneConn) Frames() <-chan []byte { return c.out }

// Done is closed when the hub has dropped the phone: it was unpaired, or it fell behind.
func (c *PhoneConn) Done() <-chan struct{} { return c.done }

func (c *PhoneConn) close() { c.once.Do(func() { close(c.done) }) }

// offer queues a frame for the phone without waiting; false when its queue is full.
func (c *PhoneConn) offer(frame []byte) bool {
	if frame == nil {
		return true
	}
	select {
	case c.out <- frame:
		return true
	default:
		return false
	}
}

// answerKey names an answer, or a request when req is set: an answer's op and a request's nonce
// are different strings in practice, but one id must never settle the other.
type answerKey struct {
	peer, id string
	req      bool
}

type pendingAnswer struct {
	item string
	conn *PhoneConn
	at   time.Time
}

type pendingDetail struct {
	conn    *PhoneConn
	phoneID string
	at      time.Time
}

type phoneResult struct {
	frame []byte
	at    time.Time
}

type phoneWatcher struct {
	ch    chan *p2pv1.WatchLinkResponse
	taken chan struct{}
}

// PhoneHub is one network's phone link: the item table, the phones connected, and the
// answers and detail requests in flight between them and the terminal app. It forwards
// and filters and verifies nothing: the app is the only verifier (RFC 0052 question 3).
// One mutex covers the maps; nothing under it waits (every send is a non-blocking offer)
// and it never covers a read, a write or a clock beyond one read per call.
type PhoneHub struct {
	network, gateway string
	epoch            uint64 // random per hub: a resume seq counts only under the same epoch
	now              func() time.Time

	mu          sync.Mutex
	seq         uint64
	items       map[string]*p2pv1.PhoneItem
	paired      map[string]struct{}
	own         ownPhones     // which of them are the person's own
	rowsBy      *phoneWatcher // the app that published the items last
	conns       map[*PhoneConn]struct{}
	opening     map[string][]*openSlot // streams a paired phone has opened and not yet attached, by peer
	openN       int                    // the sum of opening
	watch       *phoneWatcher
	gone        chan struct{} // closed by end: the gateway no longer runs this network's link
	install     string        // the app's install id from its last WatchLink: the phone's aud (RFC 0052)
	pending     map[answerKey]pendingAnswer
	reqOpen     map[string]int              // open requests per phone, the sum of reqPending by peer
	reqPending  map[answerKey]pendingAnswer // requests the app has not settled: the phone's stream, and when it was taken
	perItem     map[string]int
	details     map[string]pendingDetail
	detSeq      uint64
	results     map[answerKey]phoneResult
	ring        []ringSlot                    // results in the order they were stored, a circle of PhoneMaxResults slots
	rhead       int                           // the oldest slot
	agentsOff   bool                          // p2p.phone.agents is off: setAgents
	agents      published                     // the agents table as the phone gets it (RFC 0052, step 8)
	state       published                     // the status value and the relay addresses, as one StatusUpdate frame
	status      *p2pv1.PhoneStatus            // the app's status value, nil when none is held
	relayAddrs  []string                      // the relay addresses for the phones (RFC 0051), set by the node
	relayWhy    [2]int                        // relays known and relays that gave no address, last logged
	offers      published                     // what the Mac allows the phone to start (RFC 0052, "The phone may start work")
	fingerprint atomic.Pointer[func() string] // the network fingerprint, for the sealed push; nil falls back to the network id
	requests    atomic.Bool                   // p2p.phone.requests
	reqRate     *cellLimit                    // requests per phone, over every stream it has open (the RFC's flood limit)
	reqDropped  atomic.Uint64                 // results the app sent for a request that was not open
	shares      published                     // the shared terminals list (step 9)
	shared      map[string]*p2pv1.PhoneTerminal
	reqs        map[string]*termReq // open requests on terminals and views by the hub's request id
	views       phoneViews          // what the app offers, and to which phones (RFC 0074)
	viewsOn     atomic.Bool         // p2p.phone.views
	terminals   atomic.Bool         // p2p.phone.terminals
	termDropped atomic.Uint64
	push        atomic.Pointer[pushState]       // nil when p2p.phone.push is off
	attest      atomic.Pointer[attestState]     // nil when p2p.phone.attest is off
	signIn      atomic.Pointer[PhoneSignInFunc] // nil when the gateway serves no provider sign-in (RFC 0059)
}

// ringSlot remembers when a key's result was stored, so evicting it never removes a newer
// result stored under the same key.
type ringSlot struct {
	key answerKey
	at  time.Time
}

// NewPhoneHub returns an empty hub for a network on a gateway whose peer id is gateway.
func NewPhoneHub(network, gateway string) *PhoneHub {
	return &PhoneHub{
		network: network, gateway: gateway, now: time.Now, epoch: newEpoch(), gone: make(chan struct{}),
		items: map[string]*p2pv1.PhoneItem{}, paired: map[string]struct{}{},
		conns: map[*PhoneConn]struct{}{}, opening: map[string][]*openSlot{}, pending: map[answerKey]pendingAnswer{}, reqPending: map[answerKey]pendingAnswer{}, reqOpen: map[string]int{}, reqRate: newPhoneRate(phoneAnswerRate, phoneAnswerBurst, phoneRateSlots),
		perItem: map[string]int{}, details: map[string]pendingDetail{}, results: map[answerKey]phoneResult{},
		shared: map[string]*p2pv1.PhoneTerminal{}, reqs: map[string]*termReq{},
	}
}

// end takes the hub out of use: networking or the phone link went off, or the network is
// gone. Every phone's stream ends, a stream still in its hello ends, the app's WatchLink
// answers node_restarted so it asks again (and learns why), and nothing attaches after it.
func (h *PhoneHub) end() {
	h.mu.Lock()
	select {
	case <-h.gone:
		h.mu.Unlock()
		return
	default:
	}
	close(h.gone)
	h.refuseInFlight(nil, phoneReasonOff, phoneReasonNoApp)
	clear(h.items)
	clear(h.paired) // Open and Attach let nobody in from here
	for c := range h.conns {
		h.drop(c, p2pv1.PhoneState_PHONE_STATE_DISCONNECTED)
	}
	var opening []*openSlot
	for _, l := range h.opening {
		opening = append(opening, l...)
	}
	h.mu.Unlock()
	for _, sl := range opening {
		sl.evict() // outside the lock: a reset takes its own
	}
	if a := h.attest.Load(); a != nil {
		a.flush() // the counters not yet on disk
	}
}

// ended reports whether end ran. Under h.mu.
func (h *PhoneHub) ended() bool {
	select {
	case <-h.gone:
		return true
	default:
		return false
	}
}

// newEpoch is a random nonzero number: the table's identity for the life of the hub.
func newEpoch() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint64(b[:])>>2 + 1
}

var phoneFrameErrOnce sync.Once

// phoneFrame encodes one frame. A string field that is not valid UTF-8 does not encode; the
// callers echo only ids that are (echoID), so an error is a bug: it is logged once and the
// frame is dropped (offer takes nil as nothing to send).
func phoneFrame(f *p2pv1.PhoneFrame) []byte {
	b, err := proto.Marshal(f)
	if err != nil {
		phoneFrameErrOnce.Do(func() { slog.Error("p2p: encoding a phone frame", "err", err) })
		return nil
	}
	return b
}

// phoneText cleans one display string the gateway puts in an outgoing phone frame: an invalid
// byte run becomes one U+FFFD, so proto.Marshal does not fail and drop the frame (#1897). A valid
// string is left untouched, not written back.
func phoneText(s *string) {
	if !utf8.ValidString(*s) {
		*s = strings.ToValidUTF8(*s, "\uFFFD")
	}
}

// cleanItem cleans every display string of one row. The id and agent_id are keys, not display text:
// a bad id is refused, not rewritten (see Publish).
func cleanItem(it *p2pv1.PhoneItem) {
	phoneText(&it.Kind)
	phoneText(&it.Level)
	phoneText(&it.Project)
	phoneText(&it.Tab)
	phoneText(&it.Title)
	phoneText(&it.Line)
	phoneText(&it.DeadlineAction)
	phoneText(&it.Machine)
	phoneText(&it.Agent)
	for _, a := range it.Answers {
		phoneText(&a.Code)
		phoneText(&a.Label)
	}
}

// echoID is the id a refusal echoes to the phone: cut to phoneMaxID bytes on a rune boundary, and
// empty if it is not valid UTF-8 (a string field must be).
func echoID(id []byte) string {
	if len(id) > phoneMaxID {
		cut := phoneMaxID
		for cut > 0 && !utf8.RuneStart(id[cut]) {
			cut--
		}
		id = id[:cut]
	}
	if !utf8.Valid(id) {
		return ""
	}
	return string(id)
}

var errBadField = errors.New("a field is malformed or a string field is not valid UTF-8")

// scanAnswer reads, in one walk of the answer's wire, the item id and answer id (once each: a
// repeat is reported), and the signed bytes and assertion. It fails on a malformed wire or on a
// string field (item_id, answer_id) that is not valid UTF-8: a decoder rejects both.
func scanAnswer(m []byte) (item, id, signed, assertion []byte, repeated bool, err error) {
	var badUTF8 bool
	err = walkFields(m, func(num protowire.Number, typ protowire.Type, v []byte, _ uint64) bool {
		if typ != protowire.BytesType {
			return true
		}
		switch num {
		case 1:
			repeated = repeated || item != nil
			item = v
		case 2:
			repeated = repeated || id != nil
			id = v
		case 3:
			signed = v
		case 7:
			assertion = v
		default:
			return true
		}
		if num <= 2 && !utf8.Valid(v) {
			badUTF8 = true
			return false
		}
		return true
	})
	if err == nil && badUTF8 {
		err = errBadField
	}
	return
}

func resultFrame(id string, st p2pv1.PhoneAnswerStatus, reason string) []byte {
	phoneText(&reason)
	return phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Result{Result: &p2pv1.PhoneAnswerResult{AnswerId: id, Status: st, Reason: reason}}})
}

// Attach registers a phone's stream. It refuses a peer the app has not paired, a third
// stream of one phone (the redial makes before it breaks) and a seventeenth phone. Otherwise it
// queues the table first, so a phone that redials never needs the deltas it missed: resume is
// the last item seq the phone holds, and when it is the hub's own the phone missed nothing and
// no table is sent. The hub keeps no deltas, so a phone that is behind gets the whole table.
// Attach carries no epoch, so the table is always sent: see AttachResume.
func (h *PhoneHub) Attach(peer, name, deviceKind string, relayed bool, resume uint64) (*PhoneConn, error) {
	return h.AttachResume(peer, name, deviceKind, relayed, resume, 0)
}

// AttachResume is Attach for a phone that also holds the table epoch the hub's hello gave it. A
// seq is no proof of the same table (a restarted or new hub counts again from the app's own
// numbers), so the table is skipped only when the epoch is this hub's and the seq is its own.
func (h *PhoneHub) AttachResume(peer, name, deviceKind string, relayed bool, resume, epoch uint64) (*PhoneConn, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ended() {
		return nil, nodeRestarted()
	}
	if _, ok := h.paired[peer]; !ok {
		return nil, status.Error(codes.PermissionDenied, "this peer is not paired")
	}
	if len(h.conns) >= PhoneMaxStreams {
		return nil, status.Error(codes.ResourceExhausted, "too many phones connected")
	}
	own := 0
	for o := range h.conns {
		if o.Peer == peer {
			own++
		}
	}
	if own >= phoneMaxPerPeer {
		return nil, status.Error(codes.ResourceExhausted, "too many streams from this phone")
	}
	c := &PhoneConn{Peer: peer, Name: name, DeviceKind: deviceKind, Relayed: relayed, out: make(chan []byte, phoneOutQueue), done: make(chan struct{}), lastSeen: h.now()}
	h.conns[c] = struct{}{}
	c.offer(phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Hello{Hello: &p2pv1.PhoneHello{
		Version: phoneHelloVersion, InstallId: h.install, Network: h.network, NodePeerId: h.gateway, Epoch: h.epoch, NodeTime: timestamppb.New(c.lastSeen), RelayAddrs: h.relayAddrs, Own: h.own.of(peer)}}}))
	if h.own.gets(peer) {
		h.offerLists(c, resume == 0 || resume != h.seq || epoch != h.epoch)
	} else {
		h.offerNone(c)
	}
	if h.views.named(peer) { // no other phone learns that there are views
		c.offer(h.views.frame)
	}
	h.event(&p2pv1.WatchLinkResponse{Event: &p2pv1.WatchLinkResponse_PeerChanged{PeerChanged: &p2pv1.PhonePeerChanged{
		PeerId: peer, Name: name, State: p2pv1.PhoneState_PHONE_STATE_CONNECTED, Relayed: relayed, Language: c.language}}})
	return c, nil
}

// isPaired reports whether peer is on the paired list (the refusal path of Open: why it said no).
func (h *PhoneHub) isPaired(peer string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.paired[peer]
	return ok
}

// openSlot is one counted stream that has not yet attached: its place in the hub's pre-hello
// count, and the way to end that stream.
type openSlot struct {
	peer  string
	evict func()
}

// Open counts a stream that a paired phone has opened and not yet attached (the time of its
// hello). A peer that is not paired holds no place: a member that is no phone cannot fill the
// count the real phone needs (nil, the stream is reset). A phone past phoneMaxPerPeer ends its
// oldest unattached stream (evict) and takes its place: a redial at the cap is let in at once, a
// half-open stream does not hold it to the hello timeout. At most PhoneMaxStreams in all (each
// paired phone holds at most phoneMaxPerPeer, and phoneMaxPeers of them fit the total). A slot
// that Open returned is given back with Opened, once or more (a repeat does nothing).
func (h *PhoneHub) Open(peer string, evict func()) *openSlot {
	h.mu.Lock()
	if _, ok := h.paired[peer]; !ok || h.ended() {
		h.mu.Unlock()
		return nil
	}
	var old *openSlot
	if l := h.opening[peer]; len(l) >= phoneMaxPerPeer {
		old = l[0]
		h.opening[peer] = l[1:]
		h.openN--
	}
	if h.openN >= PhoneMaxStreams {
		h.mu.Unlock()
		if old != nil {
			old.evict()
		}
		return nil
	}
	sl := &openSlot{peer: peer, evict: evict}
	h.opening[peer] = append(h.opening[peer], sl)
	h.openN++
	h.mu.Unlock()
	if old != nil {
		old.evict() // outside the lock: a reset takes its own
	}
	return sl
}

// Opened ends the count Open began: the stream attached, failed, or was ended. A slot already
// given back (or evicted) is left as it is.
func (h *PhoneHub) Opened(sl *openSlot) {
	if sl == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	l := h.opening[sl.peer]
	for i, x := range l {
		if x == sl {
			l = append(l[:i:i], l[i+1:]...)
			h.openN--
			break
		}
	}
	if len(l) == 0 {
		delete(h.opening, sl.peer)
	} else {
		h.opening[sl.peer] = l
	}
}

// setGateway makes the hello name the gateway's peer id now: a node rebuilt with another key
// (a Reload) keeps the hub, and its phones must be told the id they now dial.
func (h *PhoneHub) setGateway(id string) {
	h.mu.Lock()
	h.gateway = id
	h.mu.Unlock()
}

// Detach drops a phone's stream.
func (h *PhoneHub) Detach(c *PhoneConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.drop(c, p2pv1.PhoneState_PHONE_STATE_DISCONNECTED)
}

func (h *PhoneHub) drop(c *PhoneConn, st p2pv1.PhoneState) {
	if _, ok := h.conns[c]; !ok {
		return
	}
	delete(h.conns, c)
	c.close()
	if st == p2pv1.PhoneState_PHONE_STATE_REVOKED {
		h.endConnReqs(c, p2pv1.TerminalEnd_TERMINAL_END_REVOKED)
	} else {
		h.endConnReqs(c, p2pv1.TerminalEnd_TERMINAL_END_CLOSED)
	}
	h.event(&p2pv1.WatchLinkResponse{Event: &p2pv1.WatchLinkResponse_PeerChanged{PeerChanged: &p2pv1.PhonePeerChanged{
		PeerId: c.Peer, Name: c.Name, State: st, Relayed: c.Relayed}}})
}

// event queues an event for the app; false when none watches or its queue is full.
func (h *PhoneHub) event(ev *p2pv1.WatchLinkResponse) bool {
	if h.watch == nil {
		return false
	}
	select {
	case h.watch.ch <- ev:
		return true
	default:
		return false
	}
}

func (h *PhoneHub) snapshotFrame() []byte {
	up := make([]*p2pv1.PhoneItem, 0, len(h.items))
	for _, it := range h.items {
		up = append(up, it)
	}
	slices.SortFunc(up, func(a, b *p2pv1.PhoneItem) int { return stringsCompare(a.GetId(), b.GetId()) })
	return phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Items{Items: &p2pv1.ItemsUpdate{Seq: h.seq, Snapshot: true, Upserts: up}}})
}

func stringsCompare(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// phoneClosed are the words of ResolvedItem.why.
var phoneClosed = []string{"answered", "dismissed", "withdrawn", "replaced", "agent_gone", "expired"}

// checkResolved refuses a list of reasons that does not belong to the update's resolved_ids,
// and empties a word it does not know: a newer app's word must not cost the phone the update.
func checkResolved(req *p2pv1.PublishItemsRequest) error {
	list := req.GetResolved()
	if len(list) == 0 {
		return nil
	}
	if len(list) > PhoneMaxItems {
		return status.Errorf(codes.ResourceExhausted, "at most %d items", PhoneMaxItems)
	}
	open := make(map[string]struct{}, len(req.GetResolvedIds()))
	for _, id := range req.GetResolvedIds() {
		open[id] = struct{}{}
	}
	for _, r := range list {
		id, by := r.GetId(), r.GetReplacedBy()
		if id == "" || len(id) > phoneMaxID || !utf8.ValidString(id) || len(by) > phoneMaxID || !utf8.ValidString(by) {
			return status.Errorf(codes.InvalidArgument, "resolved: an item id is 1 to %d bytes of valid UTF-8, replaced_by the same or empty", phoneMaxID)
		}
		if _, ok := open[id]; !ok {
			return status.Errorf(codes.InvalidArgument, "resolved: item %q is not in resolved_ids, or is listed twice", id)
		}
		delete(open, id)
		if !slices.Contains(phoneClosed, r.GetWhy()) {
			r.Why = ""
		}
	}
	return nil
}

// Publish applies the app's update to the table and hands it, encoded once, to every
// phone. The table, the paired list and the sequence number change together or not at all.
func (h *PhoneHub) Publish(req *p2pv1.PublishItemsRequest) (*p2pv1.PublishItemsResponse, error) {
	if len(req.GetUpserts()) > PhoneMaxItems || len(req.GetResolvedIds()) > PhoneMaxItems {
		return nil, status.Errorf(codes.ResourceExhausted, "at most %d items", PhoneMaxItems)
	}
	if len(req.GetPairedPeers()) > phoneMaxPeers {
		return nil, status.Errorf(codes.ResourceExhausted, "at most %d paired phones", phoneMaxPeers)
	}
	for _, it := range req.GetUpserts() {
		if it.GetId() == "" || len(it.GetId()) > phoneMaxID || !utf8.ValidString(it.GetId()) || !utf8.ValidString(it.GetAgentId()) {
			return nil, status.Errorf(codes.InvalidArgument, "an item id is 1 to %d bytes of valid UTF-8", phoneMaxID)
		}
		cleanItem(it)
	}
	if err := checkResolved(req); err != nil {
		return nil, err
	}
	var refused []*p2pv1.RefusedItem
	var kept []*p2pv1.PhoneItem // built only when a row is refused: the common update allocates nothing here
	for i, it := range req.GetUpserts() {
		if proto.Size(it) <= PhoneMaxRow {
			if refused != nil {
				kept = append(kept, it)
			}
			continue
		}
		if refused == nil {
			kept = append(make([]*p2pv1.PhoneItem, 0, len(req.GetUpserts())-1), req.GetUpserts()[:i]...)
		}
		refused = append(refused, &p2pv1.RefusedItem{Id: it.GetId(), Reason: phoneReasonTooLarge})
	}
	if refused != nil { // an over-long row is refused alone; its siblings still go
		resolved := req.GetResolvedIds()
		if !req.GetSnapshot() { // the row it was to replace is stale now: remove it, so no old prompt stays on the phone
			resolved = slices.Clone(resolved)
			for _, r := range refused {
				resolved = append(resolved, r.GetId())
			}
		}
		req = &p2pv1.PublishItemsRequest{Network: req.GetNetwork(), Seq: req.GetSeq(), Snapshot: req.GetSnapshot(),
			Upserts: kept, ResolvedIds: resolved, Resolved: req.GetResolved(), PairedPeers: req.GetPairedPeers(), OwnPhones: req.GetOwnPhones()}
	}
	for i, p := range req.GetPairedPeers() {
		if p == "" || len(p) > phoneMaxID {
			return nil, status.Errorf(codes.InvalidArgument, "a peer id is 1 to %d bytes", phoneMaxID)
		}
		if slices.Contains(req.GetPairedPeers()[:i], p) {
			return nil, status.Errorf(codes.InvalidArgument, "peer %q is listed twice", p)
		}
	}
	if err := checkOwn(req); err != nil {
		return nil, err
	}
	if req.GetSeq() > phoneMaxSeq {
		return nil, status.Errorf(codes.InvalidArgument, "seq is at most %d", uint64(phoneMaxSeq))
	}
	h.mu.Lock()
	resp, wake, newest, err := h.publishLocked(req, refused)
	h.mu.Unlock()
	if len(wake) > 0 { // outside the lock: the token store may write a file
		ps := h.push.Load()
		ps.tokens.wake(ps.sender, wake, pushItem{hub: h, it: newest})
	}
	return resp, err
}

// publishLocked is Publish under the hub's lock. wake lists the paired phones that are not
// connected, when an upsert is new to the table and the push is on; newest is the last new upsert.
func (h *PhoneHub) publishLocked(req *p2pv1.PublishItemsRequest, refused []*p2pv1.RefusedItem) (resp *p2pv1.PublishItemsResponse, wake []string, newest *p2pv1.PhoneItem, err error) {
	if !req.GetSnapshot() && req.GetSeq() != 0 && req.GetSeq() <= h.seq {
		return nil, nil, nil, status.Errorf(codes.FailedPrecondition, "seq %d is not newer than %d", req.GetSeq(), h.seq)
	}
	if err := h.ownForgotten(req); err != nil {
		return nil, nil, nil, err
	}
	if n := h.countAfter(req); n > PhoneMaxItems {
		return nil, nil, nil, status.Errorf(codes.ResourceExhausted, "the table would hold %d items; at most %d", n, PhoneMaxItems)
	}
	if err := h.fits(req); err != nil {
		return nil, nil, nil, err
	}
	seq := req.GetSeq()
	if seq <= h.seq { // 0 means "the next"; a snapshot's lower seq is never taken back: the table only moves forward
		seq = h.seq + 1
	}
	h.seq = seq
	// The rows of the app before were for its own phones: another app's first publish replaces them all.
	snapshot := req.GetSnapshot() || h.own.said && h.rowsBy != h.watch
	h.rowsBy = h.watch
	if snapshot {
		clear(h.items)
	}
	for _, id := range req.GetResolvedIds() {
		delete(h.items, id)
	}
	pushOn := h.push.Load() != nil
	for _, it := range req.GetUpserts() {
		if pushOn {
			if _, had := h.items[it.GetId()]; !had {
				newest = it // the push names the newest new item of this publish
			}
		}
		h.items[it.GetId()] = it
	}
	if !h.sameAsPaired(req.GetPairedPeers()) { // the list rarely moves: no map, no scan of the phones
		h.paired = make(map[string]struct{}, len(req.GetPairedPeers()))
		for _, p := range req.GetPairedPeers() {
			h.paired[p] = struct{}{}
		}
		for c := range h.conns {
			if _, ok := h.paired[c.Peer]; !ok {
				h.drop(c, p2pv1.PhoneState_PHONE_STATE_REVOKED)
			}
		}
		if ps := h.push.Load(); ps != nil {
			ps.tokens.keep(h.paired) // an unpaired phone's token goes with it
		}
		if as := h.attest.Load(); as != nil {
			as.keep(h.paired) // and its attested key
		}
		h.views.keep(h.paired) // and its place among the phones the views are for
	}
	joined := h.setOwn(req.GetOwnPhones())
	var reached uint32
	if snapshot || len(req.GetUpserts()) > 0 || len(req.GetResolvedIds()) > 0 {
		items := &p2pv1.ItemsUpdate{Seq: seq, Snapshot: snapshot, Upserts: req.GetUpserts(), ResolvedIds: req.GetResolvedIds(), Resolved: req.GetResolved()}
		body := &p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Items{Items: items}}
		frame := phoneFrame(body)
		if len(frame) > PhoneMaxFrame && len(items.GetResolved()) > 0 { // fits counted the update without the reasons: they go first
			items.Resolved = nil
			frame = phoneFrame(body)
		}
		for c := range h.conns {
			if _, ok := joined[c]; ok || !h.own.gets(c.Peer) {
				continue
			}
			if !c.offer(frame) { // a phone that cannot keep up redials and gets the table whole
				h.drop(c, p2pv1.PhoneState_PHONE_STATE_DISCONNECTED)
			}
		}
	}
	for c := range joined {
		if !h.offerLists(c, true) {
			h.drop(c, p2pv1.PhoneState_PHONE_STATE_DISCONNECTED)
		}
	}
	for c := range h.conns {
		if h.own.gets(c.Peer) {
			reached++
		}
	}
	if newest != nil {
		wake = h.awayPeers()
	}
	return &p2pv1.PublishItemsResponse{AcceptedSeq: seq, PhonesReached: reached, Refused: refused}, wake, newest, nil
}

// awayPeers lists the paired phones that are served and have no stream attached. Under the hub's lock.
func (h *PhoneHub) awayPeers() []string {
	var away []string
	for p := range h.paired {
		on := !h.own.gets(p) // not the person's own: no push either
		for c := range h.conns {
			if c.Peer == p {
				on = true
				break
			}
		}
		if !on {
			away = append(away, p)
		}
	}
	return away
}

// fits refuses an update whose delta frame, or whose whole table after it, would not fit one
// frame (PhoneMaxFrame): the writer resets a stream on a frame over it, so a phone would redial
// forever. 256 rows of 1 KiB are 256 KiB, so the row bound alone is not enough. Tables that
// cannot reach the limit by the row bound skip the count.
func (h *PhoneHub) fits(req *p2pv1.PublishItemsRequest) error {
	const per, fixed = 4, 64 // a field's tag and length, and the frame's own fields
	up := req.GetUpserts()
	delta := fixed
	for _, id := range req.GetResolvedIds() {
		delta += len(id) + per
	}
	if (len(h.items)+len(up))*(PhoneMaxRow+per)+delta <= PhoneMaxFrame {
		return nil
	}
	sizes := make(map[string]int, len(h.items)+len(up))
	if !req.GetSnapshot() {
		for id, it := range h.items {
			sizes[id] = proto.Size(it)
		}
	}
	for _, id := range req.GetResolvedIds() {
		delete(sizes, id)
	}
	for _, it := range up {
		n := proto.Size(it) + per
		delta += n
		sizes[it.GetId()] = n - per
	}
	table := fixed
	for _, n := range sizes {
		table += n + per
	}
	if req.GetSnapshot() {
		delta = table
	}
	if max(delta, table) > PhoneMaxFrame {
		return status.Errorf(codes.ResourceExhausted, "the update or the table would not fit one %d byte frame", PhoneMaxFrame)
	}
	return nil
}

// sameAsPaired reports whether peers (a list the app sends, without repeats) is the paired set.
func (h *PhoneHub) sameAsPaired(peers []string) bool {
	if len(peers) != len(h.paired) {
		return false
	}
	for _, p := range peers {
		if _, ok := h.paired[p]; !ok {
			return false
		}
	}
	return true
}

// countAfter is the table's size once req is applied: removals first, then upserts.
func (h *PhoneHub) countAfter(req *p2pv1.PublishItemsRequest) int {
	up := req.GetUpserts()
	var seen map[string]struct{}
	if len(up) > 1 {
		seen = make(map[string]struct{}, len(up))
	}
	fresh := func(id string) bool {
		if seen != nil {
			if _, dup := seen[id]; dup {
				return false
			}
			seen[id] = struct{}{}
		}
		return true
	}
	if req.GetSnapshot() {
		n := 0
		for _, it := range up {
			if fresh(it.GetId()) {
				n++
			}
		}
		return n
	}
	n := len(h.items)
	for _, id := range req.GetResolvedIds() {
		if _, ok := h.items[id]; ok && !slices.ContainsFunc(up, func(it *p2pv1.PhoneItem) bool { return it.GetId() == id }) {
			n--
		}
	}
	for _, it := range up {
		if _, ok := h.items[it.GetId()]; !ok && fresh(it.GetId()) {
			n++
		}
	}
	return n
}

// Watch is the app's stream: a hello, then every detail request and answer the phones
// send. A second watcher takes over and ends the first with ABORTED.
func (h *PhoneHub) Watch(ctx context.Context, send func(*p2pv1.WatchLinkResponse) error) error {
	return h.WatchAs(ctx, "", send)
}

// WatchAs is Watch for an app that names its install id: the hub keeps it (an empty one keeps
// the last) and puts it in the hello of every phone that connects after, so the phone can learn
// the audience its answers are signed for. When the watch ends the table is cleared and every
// phone is told (RFC 0052).
func (h *PhoneHub) WatchAs(ctx context.Context, install string, send func(*p2pv1.WatchLinkResponse) error) error {
	w := &phoneWatcher{ch: make(chan *p2pv1.WatchLinkResponse, phoneWatchQueue), taken: make(chan struct{})}
	h.mu.Lock()
	if h.ended() {
		h.mu.Unlock()
		return nodeRestarted()
	}
	old := h.watch
	h.watch = w
	if install != "" {
		h.install = install
	}
	if old != nil { // what the old app was handed or never got will not be answered by this one
		h.refuseInFlight(nil, phoneReasonOff, phoneReasonNoApp)
		h.clearPublished() // the first publisher is gone before the second publishes anything
	}
	h.mu.Unlock()
	if old != nil {
		close(old.taken)
	}
	defer func() {
		h.mu.Lock()
		if h.watch == w {
			h.watch = nil
			h.refuseInFlight(nil, phoneReasonOff, phoneReasonNoApp)
			h.clearTable()
			h.clearPublished()
		}
		h.mu.Unlock()
	}()
	if err := send(&p2pv1.WatchLinkResponse{Event: &p2pv1.WatchLinkResponse_Hello{Hello: &p2pv1.WatchLinkHello{
		GatewayPeerId: h.gateway, Network: h.network, NodeTime: timestamppb.New(h.now())}}}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-h.gone:
			return nodeRestarted()
		case <-w.taken:
			return status.Error(codes.Aborted, "another app took over the phone link")
		case ev := <-w.ch:
			if err := send(ev); err != nil {
				return err
			}
		}
	}
}

// clearTable empties the table and hands every phone an empty snapshot: with no app watching
// nobody can answer an item, so none should stay on a phone. The next app publishes its own.
func (h *PhoneHub) clearTable() {
	if len(h.items) == 0 {
		return
	}
	clear(h.items)
	h.seq++
	frame := h.snapshotFrame()
	for c := range h.conns {
		if h.own.gets(c.Peer) && !c.offer(frame) {
			h.drop(c, p2pv1.PhoneState_PHONE_STATE_DISCONNECTED)
		}
	}
}

// refuseInFlight ends every answer and detail request the app has not settled, because the
// app that was to settle them is gone: each phone is told REFUSED (or the detail is refused)
// and nothing is stored, so a retry is passed to the next app. The signature's single-use
// nonce is what stops an answer from acting twice. match picks the phones, nil all of them;
// request is the reason for a request.
func (h *PhoneHub) refuseInFlight(match func(peer string) bool, reason, request string) {
	for k, p := range h.pending {
		if match != nil && !match(k.peer) {
			continue
		}
		h.unpend(k, p)
		p.conn.offer(resultFrame(k.id, p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_REFUSED, reason))
	}
	for k, d := range h.details {
		if match != nil && !match(d.conn.Peer) {
			continue
		}
		delete(h.details, k)
		h.offerDetail(d.conn, d.phoneID, nil, reason)
	}
	for k, p := range h.reqPending { // a request the app never settled: the Mac's own state is the truth, so tell the phone nothing was done
		if match != nil && !match(k.peer) {
			continue
		}
		h.closeReq(k)
		p.conn.offer(requestResultFrame(k.id, p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_REFUSED, request, ""))
	}
}

// HandleFrame takes one frame a phone sent (without its length prefix). The hub keeps a
// slice of an answer frame until the app has it, so the caller must not reuse the buffer.
// The only decoding of an answer is a scan for its item id and answer id: the bytes the
// app gets are the bytes the phone sent.
//
// PhoneFrame's body is a oneof: a frame carries exactly one body field. The stream gate sized
// and rate-limited the frame by its first tag, so HandleFrame takes that field's number as want
// and reports false, for the caller to reset the stream, when the frame carries any other body
// field or more than one. A want of 0 takes the frame's own first body field as the gate's.
func (h *PhoneHub) HandleFrame(c *PhoneConn, frame []byte, want protowire.Number) (ok bool) {
	var body []byte
	var field protowire.Number
	for b := frame; len(b) > 0; {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return true
		}
		b = b[n:]
		if typ != protowire.BytesType {
			if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
				return true
			}
			b = b[n:]
			continue
		}
		v, n := protowire.ConsumeBytes(b)
		if n < 0 {
			return true
		}
		b = b[n:]
		if field != 0 || (want != 0 && num != want) { // a second body, or one the gate did not admit
			return false
		}
		field, body = num, v
	}
	switch field {
	case 14:
		h.pushToken(c, body)
		return true
	case 16:
		h.attestFrame(c, body)
		return true
	case 20:
		h.signInFrame(c, body)
		return true
	}
	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.conns[c]; !ok {
		return true
	}
	c.lastSeen = now
	switch field {
	case 5:
		h.answer(c, body, now)
	case 17:
		h.request(c, body, now)
	case 3:
		h.detailGet(c, body, now)
	case 9:
		h.terminalOpen(c, body, now)
	case 10:
		h.terminalClose(c, body)
	case 23:
		h.viewOpen(c, body, now)
	case 24:
		h.viewClose(c, body)
	}
	return true
}

// answer forwards one PhoneAnswer to the app, or says why not to the phone.
func (h *PhoneHub) answer(c *PhoneConn, ans []byte, now time.Time) {
	// The whole answer is scanned: protobuf takes the last value of a repeated field, so a
	// frame that names an item or an id twice is refused rather than read one way here and
	// another way by the app.
	item, id, signed, assertion, repeated, wireErr := scanAnswer(ans)
	refuse := func(reason string) { // the id is echoed, so it is capped and valid UTF-8
		c.offer(resultFrame(echoID(id), p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_REFUSED, reason))
	}
	if !h.own.gets(c.Peer) {
		refuse(phoneReasonNotOwn)
		return
	}
	if len(ans) > PhoneMaxAnswer {
		refuse(phoneReasonTooLarge)
		return
	}
	if wireErr != nil || repeated || len(item) == 0 || len(id) == 0 || len(id) > phoneMaxID { // a malformed wire or a non-UTF-8 string is refused, as a request is
		refuse(phoneReasonBadFrame)
		return
	}
	key := answerKey{c.Peer, string(id), false}
	if r, ok := h.results[key]; ok && now.Sub(r.at) < phoneResultTTL { // a retry after a cut: the same result, the app is not told again
		c.offer(r.frame)
		return
	}
	if p, ok := h.pending[key]; ok { // in flight: the result goes to the phone's newest stream, not the one that died
		p.conn = c
		h.pending[key] = p
		return
	}
	it, ok := h.items[string(item)]
	if !ok {
		refuse(phoneReasonClosed)
		return
	}
	if h.watch == nil {
		refuse(phoneReasonOff)
		return
	}
	if len(h.pending) >= phoneMaxPending {
		h.sweep(now)
	}
	if len(h.pending) >= phoneMaxPending || h.perItem[it.Id] >= phoneMaxPerItem {
		refuse(phoneReasonBusy)
		return
	}
	var as *attestState
	var counter uint32
	if as = h.attest.Load(); as != nil { // App Attest: a fresh answer only; a retry above was checked the first time
		var reason string
		if reason, counter = as.checkAnswer(c.Peer, assertion, signed); reason != "" {
			if as.mode == AttestRequire {
				if reason == "not_attested" || reason == "no_assertion" {
					refuse(phoneReasonAttestRequired)
				} else {
					refuse(phoneReasonAttestInvalid)
				}
				return
			}
			as = nil // warn: the answer goes on, no counter moves
		}
	}
	if !h.event(newAnswerEvent(c, key.id, ans, now, false)) {
		refuse(phoneReasonBusy)
		return
	}
	if as != nil {
		as.commit(c.Peer, counter)
	}
	h.pending[key] = pendingAnswer{item: it.Id, conn: c, at: now}
	h.perItem[it.Id]++
}

// answerEvent is the AnswerReceived event and everything it points to in one allocation. A
// request travels in the same message (the event's arm says which): there is one builder.
type answerEvent struct {
	resp p2pv1.WatchLinkResponse
	wrap p2pv1.WatchLinkResponse_AnswerReceived
	reqw p2pv1.WatchLinkResponse_RequestReceived
	ans  p2pv1.AnswerReceived
	ts   timestamppb.Timestamp
}

// newAnswerEvent holds ans, the answer (or, with req, the PhoneRequest) as the phone sent it,
// without copying it.
func newAnswerEvent(c *PhoneConn, id string, ans []byte, now time.Time, req bool) *p2pv1.WatchLinkResponse {
	e := new(answerEvent)
	e.ts.Seconds, e.ts.Nanos = now.Unix(), int32(now.Nanosecond())
	e.ans.FromPeer, e.ans.AnswerFrame, e.ans.Received, e.ans.Relayed, e.ans.AnswerId = c.Peer, ans, &e.ts, c.Relayed, id
	if req {
		e.reqw.RequestReceived = &e.ans
		e.resp.Event = &e.reqw
	} else {
		e.wrap.AnswerReceived = &e.ans
		e.resp.Event = &e.wrap
	}
	return &e.resp
}

// walkFields is the one reader of a protobuf message's outer wire for the phone request checks:
// it calls fn for each field in order with its number and wire type. For a varint field n is the
// value; for a bytes field v is the payload, a slice of m (no copy). Any other type is skipped
// whole, groups included, and fn sees it with no value. fn returns false to stop early. A tag or
// value that is malformed or runs past the end of m ends the walk with an error, after fn has
// seen every field before it, so a caller decides whether that fails open or closed.
func walkFields(m []byte, fn func(num protowire.Number, typ protowire.Type, v []byte, n uint64) bool) error {
	for len(m) > 0 {
		num, typ, n := protowire.ConsumeTag(m)
		if n < 0 {
			return protowire.ParseError(n)
		}
		m = m[n:]
		var v []byte
		var x uint64
		switch typ {
		case protowire.VarintType:
			x, n = protowire.ConsumeVarint(m)
		case protowire.BytesType:
			v, n = protowire.ConsumeBytes(m)
		default:
			n = protowire.ConsumeFieldValue(num, typ, m)
		}
		if n < 0 {
			return protowire.ParseError(n)
		}
		m = m[n:]
		if !fn(num, typ, v, x) {
			return nil
		}
	}
	return nil
}

// scanFields returns the last values of the bytes fields a and b of the encoded message m, and
// whether either one appears twice. It stops at the first malformed field and keeps what it read.
func scanFields(m []byte, a, b protowire.Number) (av, bv []byte, repeated bool) {
	_ = walkFields(m, func(num protowire.Number, typ protowire.Type, v []byte, _ uint64) bool {
		if typ != protowire.BytesType {
			return true
		}
		switch num {
		case a:
			repeated = repeated || av != nil
			av = v
		case b:
			repeated = repeated || bv != nil
			bv = v
		}
		return true
	})
	return av, bv, repeated
}

// sweep forgets what the app never answered or resolved within a result's life.
func (h *PhoneHub) sweep(now time.Time) {
	for k, p := range h.pending {
		if now.Sub(p.at) >= phoneResultTTL {
			h.unpend(k, p)
		}
	}
	for k, d := range h.details {
		if now.Sub(d.at) >= phoneResultTTL {
			delete(h.details, k)
		}
	}
	for k, p := range h.reqPending {
		if now.Sub(p.at) >= phoneResultTTL { // past the 11 minutes a result is kept (a line may wait 5 for its second result): the record goes, the Mac's state is the truth
			h.closeReq(k)
			p.conn.offer(requestResultFrame(k.id, p2pv1.PhoneRequestStatus_PHONE_REQUEST_STATUS_EXPIRED, phoneReasonTimeout, "")) // never silence
		}
	}
}

func (h *PhoneHub) unpend(k answerKey, p pendingAnswer) {
	delete(h.pending, k)
	if h.perItem[p.item]--; h.perItem[p.item] <= 0 {
		delete(h.perItem, p.item)
	}
}

// detailGet asks the app for an item's detail on a phone's behalf. The id the app sees is
// the hub's own, so two phones cannot collide.
func (h *PhoneHub) detailGet(c *PhoneConn, b []byte, now time.Time) {
	var req p2pv1.PhoneDetailGet
	reply := func(refused string) { h.offerDetail(c, req.RequestId, nil, refused) }
	if proto.Unmarshal(b, &req) != nil || len(req.RequestId) > phoneMaxID {
		return
	}
	if !h.own.gets(c.Peer) {
		reply(phoneReasonNotOwn)
		return
	}
	if it, ok := h.items[req.ItemId]; !ok || !it.HasDetail {
		reply("no_detail")
		return
	}
	if len(h.details) >= phoneMaxDetails {
		h.sweep(now)
	}
	if len(h.details) >= phoneMaxDetails {
		reply(phoneReasonBusy)
		return
	}
	h.detSeq++
	rid := strconv.FormatUint(h.detSeq, 10)
	if !h.event(&p2pv1.WatchLinkResponse{Event: &p2pv1.WatchLinkResponse_DetailRequested{DetailRequested: &p2pv1.DetailRequested{
		RequestId: rid, ItemId: req.ItemId, FromPeer: c.Peer}}}) {
		reply(phoneReasonOff)
		return
	}
	h.details[rid] = pendingDetail{conn: c, phoneID: req.RequestId, at: now}
}

// offerDetail sends a phone its reply to a detail request: the detail, or why there is none. A
// phone whose queue is full cannot be told, and a phone that is not told waits for its timeout,
// so it is dropped like one that misses an items update: it redials and asks again (never
// silence). h.mu is held.
func (h *PhoneHub) offerDetail(c *PhoneConn, id string, d *p2pv1.PhoneDetail, refused string) {
	if !c.offer(phoneFrame(&p2pv1.PhoneFrame{Body: &p2pv1.PhoneFrame_Detail{Detail: &p2pv1.PhoneDetailReply{RequestId: id, Detail: d, Refused: refused}}})) {
		h.drop(c, p2pv1.PhoneState_PHONE_STATE_DISCONNECTED)
	}
}

// phoneSnakeCase reports whether a reason is empty or lower case letters, digits and
// underscores, at most 64 bytes: the reason lists in the RFC are examples, any such word passes.
func phoneSnakeCase(s string) bool {
	if len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// PhoneRefusedBadPicture is the refusal a phone gets when a detail's visual section is not a
// picture of the format (RFC 0060).
const PhoneRefusedBadPicture = "bad_picture"

// PublishDetail sends the app's detail, or its refusal, to the phone that asked. A detail
// whose visual section breaks the picture format is refused whole: the phone gets
// PhoneRefusedBadPicture and the app gets InvalidArgument with the reason.
func (h *PhoneHub) PublishDetail(req *p2pv1.PublishDetailRequest) error {
	d := req.GetDetail()
	if d != nil && !utf8.ValidString(d.GetItemId()) {
		return status.Error(codes.InvalidArgument, "a detail's item_id is valid UTF-8")
	}
	if d == nil && req.GetRefused() == "" {
		return status.Error(codes.InvalidArgument, "detail or refused is required")
	}
	if d != nil {
		phoneText(&d.Hash)
	}
	if len(d.GetCanonical()) > PhoneMaxDetail {
		return status.Errorf(codes.ResourceExhausted, "a detail is at most %d bytes", PhoneMaxDetail)
	}
	if !phoneSnakeCase(req.GetRefused()) {
		return status.Error(codes.InvalidArgument, "refused is snake case, at most 64 bytes")
	}
	// A picture in a visual section is checked here, before it is forwarded, by the one
	// checker (RFC 0060), outside the lock: the check reads the bytes in place.
	var pictureErr error
	if d != nil {
		pictureErr = picture.CheckDetail(d.GetCanonical())
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.details[req.GetRequestId()]
	if !ok {
		return status.Error(codes.InvalidArgument, "no such detail request")
	}
	delete(h.details, req.GetRequestId())
	if pictureErr != nil {
		// The phone is told the detail was refused, and the app why.
		h.offerDetail(p.conn, p.phoneID, nil, PhoneRefusedBadPicture)
		return status.Errorf(codes.InvalidArgument, "a visual section is not a picture: %v", pictureErr)
	}
	h.offerDetail(p.conn, p.phoneID, d, req.GetRefused())
	return nil
}

// Resolve tells the phone what the app did with an answer and keeps the result, so the
// same answer sent again gets it back without the app hearing of it twice.
func (h *PhoneHub) Resolve(req *p2pv1.ResolveAnswerRequest) error {
	if req.GetStatus() == p2pv1.PhoneAnswerStatus_PHONE_ANSWER_STATUS_UNSPECIFIED {
		return status.Error(codes.InvalidArgument, "status is required")
	}
	if !phoneSnakeCase(req.GetReason()) {
		return status.Error(codes.InvalidArgument, "reason is snake case, at most 64 bytes")
	}
	now := h.now()
	key := answerKey{req.GetFromPeer(), req.GetAnswerId(), false}
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.pending[key]
	if !ok {
		return status.Error(codes.InvalidArgument, "no such answer is waiting")
	}
	h.unpend(key, p)
	frame := resultFrame(key.id, req.GetStatus(), req.GetReason())
	h.storeResult(key, phoneResult{frame: frame, at: now})
	p.conn.offer(frame)
	return nil
}

// storeResult keeps a result in a ring of PhoneMaxResults slots: the oldest slot is reused,
// with no copy of the ring, and its result is dropped only if it is still that slot's own.
func (h *PhoneHub) storeResult(key answerKey, r phoneResult) {
	slot := ringSlot{key, r.at}
	if len(h.ring) < PhoneMaxResults {
		h.ring = append(h.ring, slot)
	} else {
		old := h.ring[h.rhead]
		if cur, ok := h.results[old.key]; ok && cur.at.Equal(old.at) {
			delete(h.results, old.key)
		}
		h.ring[h.rhead] = slot
		h.rhead = (h.rhead + 1) % PhoneMaxResults
	}
	h.results[key] = r
}

// Phones lists the phones connected, by peer id.
func (h *PhoneHub) Phones() []*p2pv1.PhonePeer {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*p2pv1.PhonePeer, 0, len(h.conns))
	for c := range h.conns {
		out = append(out, &p2pv1.PhonePeer{PeerId: c.Peer, Name: c.Name, DeviceKind: c.DeviceKind, Connected: true,
			Relayed: c.Relayed, LastSeen: timestamppb.New(c.lastSeen)})
	}
	slices.SortFunc(out, func(a, b *p2pv1.PhonePeer) int { return stringsCompare(a.PeerId, b.PeerId) })
	return out
}

// Items is how many items the table holds.
func (h *PhoneHub) Items() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.items)
}

// VerifyPhoneAnswer reports whether sig is a valid answer signature over signed by key
// (KeyV2's form, a P-256 key): r || s, the low s, over DomainDigest(PhoneAnswerDomain,
// signed). Only the terminal app calls it; the hub does not (RFC 0052 question 3). VerifyKey
// takes either s, so the low-s rule is checked here.
func VerifyPhoneAnswer(key, signed, sig []byte) bool {
	return verifyPhoneSigned(PhoneAnswerDomain, key, signed, sig)
}

// verifyPhoneSigned is the one check behind VerifyPhoneAnswer and VerifyPhoneRequest: a P-256 key
// in KeyV2's form, r || s, the low s, over DomainDigest(domain, signed).
func verifyPhoneSigned(domain string, key, signed, sig []byte) bool {
	return len(key) > 0 && key[0] == KeyP256 && len(sig) == 64 &&
		new(big.Int).SetBytes(sig[32:]).Cmp(p256HalfN) <= 0 &&
		VerifyDomain(key, domain, signed, sig)
}

// The answer codes that carry the person's own text in the signed message's text key.
const (
	PhoneCodeDenyWithReason = "deny_with_reason"
	PhoneCodeReply          = "reply"
	// PhoneCodeMerge is the code of a merge go (RFC 0052, "A kept answer an outside verifier
	// re-checks"): it carries no text, and only it unlocks a merge.
	PhoneCodeMerge = "merge"
)

// signedFields walks the top-level object of a signed answer by hand and returns the raw bytes of
// each value: encoding/json is case-insensitive and keeps the last of two equal keys, so a repeated
// or non-canonical key is refused here, and the raw bytes of each value are in hand for the escape
// rule. The one walk behind PhoneAnswerText and VerifyAskRecord.
func signedFields(signed []byte) (map[string]json.RawMessage, error) {
	if !utf8.Valid(signed) { // encoding/json would turn a bad byte into U+FFFD
		return nil, errors.New("the signed answer is not valid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(signed))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("the signed answer is not a JSON object")
	}
	f := make(map[string]json.RawMessage, 16)
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			return nil, errors.New("the signed answer is not a JSON object")
		}
		if !phoneSignedKeys[key] {
			return nil, fmt.Errorf("the key %q is not one the answer has", key)
		}
		if _, dup := f[key]; dup {
			return nil, fmt.Errorf("the key %q is repeated", key)
		}
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return nil, errors.New("the signed answer is not JSON")
		}
		f[key] = raw
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') || d.More() {
		return nil, errors.New("the signed answer is not one JSON object")
	}
	return f, nil
}

// phoneBadRune is the one string rule of the signed answer (RFC 0052): a control or format
// character, a line or paragraph separator and a bidirectional control are refused, never stripped.
func phoneBadRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Bidi_Control, r)
}

// PhoneAnswerText reads the text of a signed answer (RFC 0052) and applies its rules; call it
// after VerifyPhoneAnswer, which checks the signature over the same bytes. The text is required
// for deny_with_reason and reply and refused for every other code. It is at most PhoneMaxText
// characters (runes, not bytes), valid UTF-8 and one paragraph: a newline, any control or format
// character (zero width, tag characters) or a bidirectional control is refused, never stripped, so the signed bytes stay the
// truth. It returns the text ("" for a code with none) or an error whose message is the plain
// reason. The hub does not call it (it never reads the signed bytes); answers are rare.
func PhoneAnswerText(signed []byte) (string, error) {
	f, err := signedFields(signed)
	if err != nil {
		return "", err
	}
	var code string
	if raw, ok := f["code"]; ok && json.Unmarshal(raw, &code) != nil {
		return "", errors.New("code is not a string")
	}
	rawText := f["text"]
	if code != PhoneCodeDenyWithReason && code != PhoneCodeReply {
		if rawText != nil {
			return "", fmt.Errorf("text is refused for the code %q", code)
		}
		return "", nil
	}
	if rawText == nil {
		return "", fmt.Errorf("text is required for the code %q", code)
	}
	// Escapes are checked on the raw bytes: only \" and \\ are read in the text.
	for i := 0; i < len(rawText); i++ {
		if rawText[i] == '\\' {
			if i+1 >= len(rawText) || (rawText[i+1] != '"' && rawText[i+1] != '\\') {
				return "", errors.New("text has an escape other than \\\" and \\\\")
			}
			i++
		}
	}
	var t string
	if json.Unmarshal(rawText, &t) != nil {
		return "", errors.New("text is not a string")
	}
	if t == "" {
		return "", fmt.Errorf("text is required for the code %q", code)
	}
	if utf8.RuneCountInString(t) > PhoneMaxText {
		return "", fmt.Errorf("text is over %d characters", PhoneMaxText)
	}
	for _, r := range t {
		if phoneBadRune(r) {
			return "", errors.New("text must be one paragraph without control, format or bidirectional characters")
		}
	}
	return t, nil
}

// phoneSignedKeys are the keys of a signed answer (RFC 0052), exactly as written.
var phoneSignedKeys = map[string]bool{"aud": true, "code": true, "edit_sha256": true, "expires_at": true, "hash": true,
	"item": true, "net": true, "node": true, "nonce": true, "op": true, "request_hash": true, "signed_at": true, "text": true, "v": true,
	// the kept answer of a go (RFC 0052, "A kept answer an outside verifier re-checks")
	"ask": true, "option": true, "repo": true, "pr": true, "head": true}

// PhoneLink is PhoneLinkService over one hub per network, the nodes the gateway runs. The hubs
// follow the node list: Follow runs at every Swap, so a network a hot Reload starts gets its hub
// and its phone stream handler, and one it retires loses them.
type PhoneLink struct {
	p2pv1.UnimplementedPhoneLinkServiceServer
	mu   sync.Mutex // Follow; the map itself is read without it
	hubs atomic.Pointer[map[string]*PhoneHub]
	off  atomic.Pointer[string] // why the link does not run, nil while it does: every method answers with it
	// agents is p2p.phone.agents: the agents table and the status value are carried.
	agents bool
	// terminals is p2p.phone.terminals: shared terminals are carried.
	terminals bool
	// views is p2p.phone.views: views are carried (RFC 0074).
	views bool
	// requests is p2p.phone.requests: a phone's request to start work is relayed to the app.
	requests bool
	// push is the sender of p2p.phone.push, nil when it is off; dir is where each hub keeps its tokens.
	push *PushSender
	dir  string
	// attestMode, attestApp and attestDir are p2p.phone.attest, its app id and where each hub keeps its records.
	attestMode, attestApp, attestDir string
	// signIns is the provider sign-in of each network, set by WithSignIn (RFC 0059).
	signIns map[string]*PhoneSignInFunc
}

// WithPush turns the push to away phones on (p2p.phone.push): tokens are kept in dir, one file per
// network, for the hubs there are and the ones Follow makes.
func (s *PhoneLink) WithPush(p *PushSender, dir string) *PhoneLink {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.push, s.dir = p, dir
	for id, h := range *s.hubs.Load() {
		h.SetPush(p, filepath.Join(dir, id+pushStoreSuffix))
	}
	return s
}

// WithAgents sets whether PublishAgents and PublishStatus are served (p2p.phone.agents) and
// returns the service. Off, both answer FAILED_PRECONDITION.
func (s *PhoneLink) WithAgents(on bool) *PhoneLink {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents = on
	for _, h := range *s.hubs.Load() {
		h.setAgents(on)
	}
	return s
}

// OffPhoneLink is the service a gateway with the phone link off serves, so a caller gets the
// reason phone_link_disabled and not the not_found of a network the node is not in.
func OffPhoneLink() *PhoneLink {
	s := newPhoneLink()
	s.off.Store(&PhoneOff)
	return s
}

// Why the link does not run, as its callers read it.
var (
	PhoneOff           = "the phone link is off on this gateway (p2p.phone.enabled)"
	PhoneNetworkingOff = "the phone link is on, but networking is off (p2p.enabled); it runs again when networking is on"
)

// PhoneSetup is the settings of the link (p2p.phone) that hold now.
type PhoneSetup struct {
	// Off is why the link does not run; empty runs it.
	Off                                string
	Agents, Terminals, Requests, Views bool
	// Push is the sender to away phones, nil when p2p.phone.push is off.
	Push *PushSender
	// AttestMode and AttestApp are p2p.phone.attest and its app id; mode empty is off.
	AttestMode, AttestApp string
	// Dir is where the hubs keep the push tokens and the attest records.
	Dir string
}

// Setup puts c into effect over nodes, the running ones: it starts the link on each, or ends
// it on each with every phone's stream and the app's.
func (s *PhoneLink) Setup(c PhoneSetup, nodes []*Node) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Off != "" {
		s.off.Store(&c.Off)
	} else {
		s.off.Store(nil)
	}
	s.agents, s.terminals, s.requests, s.views = c.Agents, c.Terminals, c.Requests, c.Views
	s.push, s.dir = c.Push, c.Dir
	s.attestMode, s.attestApp, s.attestDir = c.AttestMode, c.AttestApp, c.Dir
	s.follow(nodes)
}

// NewPhoneLink returns the service over the nodes' networks, each with its own hub.
func NewPhoneLink(nodes []*Node) *PhoneLink {
	s := newPhoneLink()
	s.Follow(nodes)
	return s
}

func newPhoneLink(hubs ...*PhoneHub) *PhoneLink {
	s := &PhoneLink{}
	m := make(map[string]*PhoneHub, len(hubs))
	for _, h := range hubs {
		h.setAgents(false) // off until WithAgents
		m[h.network] = h
	}
	s.hubs.Store(&m)
	return s
}

// Follow makes the hubs match nodes (Server.Swap calls it): a network that has a hub keeps it
// (its items and phones live on across a restart of the network; the old node's streams end with
// its host and the phones redial), a new one gets a hub, a gone one loses its hub. Each node
// serves /ahto/<network-id>/phone/1.0.0 into the hub of its network.
func (s *PhoneLink) Follow(nodes []*Node) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.follow(nodes)
}

// follow is Follow under s.mu. With the link off no node keeps a hub or serves the protocol.
func (s *PhoneLink) follow(nodes []*Node) {
	old := *s.hubs.Load()
	if s.off.Load() != nil {
		for _, nd := range nodes {
			if nd.phoneHub.Swap(nil) != nil {
				nd.h.RemoveStreamHandler(Proto(nd.n.ID, PhoneProtoName))
			}
		}
		nodes = nil
	}
	next := make(map[string]*PhoneHub, len(nodes))
	for _, nd := range nodes {
		h := old[nd.n.ID]
		if h == nil {
			h = NewPhoneHub(nd.n.ID, nd.Self().ID.String())
			if s.push != nil {
				h.SetPush(s.push, filepath.Join(s.dir, nd.n.ID+pushStoreSuffix))
			}
			if s.attestMode != "" {
				h.SetAttest(s.attestMode, s.attestApp, filepath.Join(s.attestDir, nd.n.ID+attestStoreSuffix), nil)
			}
		} else {
			h.setGateway(nd.Self().ID.String()) // a node rebuilt with another key
		}
		nd.phoneHub.Store(h)
		a, r, k := nd.relayAddrsWhy()
		h.setRelayAddrsCounted(a, r, k)
		h.setFingerprint(nd.networkFingerprint)
		h.setAgents(s.agents)
		h.setTerminals(s.terminals)
		h.setViews(s.views)
		h.setRequests(s.requests)
		h.signIn.Store(s.signIns[nd.n.ID])
		next[nd.n.ID] = h
		ServeStream(nd.h, nd.n.ID, PhoneProtoName, func(st network.Stream) { nd.servePhone(h, st) })
	}
	s.hubs.Store(&next)
	for id, h := range old {
		if next[id] != h {
			h.end()
		}
	}
}

// Hub is the hub of a network, nil when the gateway does not run it.
func (s *PhoneLink) Hub(id string) *PhoneHub { return (*s.hubs.Load())[id] }

// Local is the service as the gateway serves it in this process.
func (s *PhoneLink) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: PhoneLinkName, Desc: &p2pv1.PhoneLinkService_ServiceDesc, Impl: s, Files: files}, nil
}

func (s *PhoneLink) hub(network string) (*PhoneHub, error) {
	if network == "" {
		return nil, status.Error(codes.InvalidArgument, "network is required")
	}
	if h := s.Hub(network); h != nil {
		return h, nil
	}
	if why := s.off.Load(); why != nil {
		reason := protocol.ReasonPhoneLinkDisabled
		if *why == PhoneNetworkingOff {
			reason = protocol.ReasonNetworkingOff
		}
		return nil, protocol.ReasonStatus(codes.NotFound, reason, *why, nil)
	}
	return nil, status.Errorf(codes.NotFound, "this node is not in network %q", network)
}

// PublishItems updates the item table and the phones.
func (s *PhoneLink) PublishItems(_ context.Context, req *p2pv1.PublishItemsRequest) (*p2pv1.PublishItemsResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	return h.Publish(req)
}

// WatchLink streams the phones' details requests and answers to the app.
func (s *PhoneLink) WatchLink(req *p2pv1.WatchLinkRequest, stream grpc.ServerStreamingServer[p2pv1.WatchLinkResponse]) error {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return err
	}
	return h.WatchAs(stream.Context(), req.GetInstallId(), stream.Send)
}

// PublishDetail hands a detail to the phone that asked.
func (s *PhoneLink) PublishDetail(_ context.Context, req *p2pv1.PublishDetailRequest) (*p2pv1.PublishDetailResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	if err := h.PublishDetail(req); err != nil {
		return nil, err
	}
	return &p2pv1.PublishDetailResponse{}, nil
}

// ResolveAnswer tells the phone what the app did with its answer.
func (s *PhoneLink) ResolveAnswer(_ context.Context, req *p2pv1.ResolveAnswerRequest) (*p2pv1.ResolveAnswerResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	if err := h.Resolve(req); err != nil {
		return nil, err
	}
	return &p2pv1.ResolveAnswerResponse{}, nil
}

// ListPhones lists the phones connected to the link.
func (s *PhoneLink) ListPhones(_ context.Context, req *p2pv1.ListPhonesRequest) (*p2pv1.ListPhonesResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	return &p2pv1.ListPhonesResponse{Phones: h.Phones()}, nil
}

// PublishAgents keeps the agents table and sends it to the paired phones.
func (s *PhoneLink) PublishAgents(_ context.Context, req *p2pv1.PublishAgentsRequest) (*p2pv1.PublishAgentsResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	if err := h.PublishAgents(req.GetAgents()); err != nil {
		return nil, err
	}
	return &p2pv1.PublishAgentsResponse{}, nil
}

// PublishStatus keeps the status value and sends it to the paired phones.
func (s *PhoneLink) PublishStatus(_ context.Context, req *p2pv1.PublishStatusRequest) (*p2pv1.PublishStatusResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	if err := h.PublishStatus(req.GetStatus()); err != nil {
		return nil, err
	}
	return &p2pv1.PublishStatusResponse{}, nil
}

// PublishOffers keeps what the Mac allows the phone to start as the last value and sends it to the
// paired phones only. With p2p.phone.requests off the value is empty whatever was given.
func (s *PhoneLink) PublishOffers(_ context.Context, req *p2pv1.PublishOffersRequest) (*p2pv1.PublishOffersResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	if err := h.PublishOffers(req.GetOffers()); err != nil {
		return nil, err
	}
	return &p2pv1.PublishOffersResponse{RequestsOn: h.requests.Load()}, nil
}

// ResolvePhoneRequest tells the phone what the app did with a request.
func (s *PhoneLink) ResolvePhoneRequest(_ context.Context, req *p2pv1.ResolvePhoneRequestRequest) (*p2pv1.ResolvePhoneRequestResponse, error) {
	h, err := s.hub(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	if err := h.ResolveRequest(req); err != nil {
		return nil, err
	}
	return &p2pv1.ResolvePhoneRequestResponse{}, nil
}

// WithRequests sets whether a phone's request to start work is relayed to the app
// (p2p.phone.requests) and returns the service. Off, a request is answered gateway_off and never
// forwarded, and PublishOffers sends the phones an empty PhoneOffers.
func (s *PhoneLink) WithRequests(on bool) *PhoneLink {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = on
	for _, h := range *s.hubs.Load() {
		h.setRequests(on)
	}
	return s
}
