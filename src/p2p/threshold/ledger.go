//go:build threshold_spike

package threshold

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"go.dedis.ch/kyber/v4"
	"go.dedis.ch/kyber/v4/share"

	"github.com/inorbithr/ahto/src/p2p"
)

// The spike's record kinds. They ride the real membership log as entries of an unknown kind
// with FlagNonCritical, so every reader skips them and the log's own rules (field size,
// signer, chain) apply to them unchanged; the rules below are the ones RFC 0050 puts in
// apply, run here by a Ledger that replays the log.
const (
	KindCeremonyOpen   byte = 0xF0
	KindDeal           byte = 0xF1
	KindResponse       byte = 0xF2
	KindJustify        byte = 0xF3
	KindCeremonyFinish byte = 0xF4
	KindRequest        byte = 0xF5
	KindPartial        byte = 0xF6
	KindApprovalUsed   byte = 0xF7
)

// Domains and versions of the signed bytes.
const (
	// PartialDomain is the tag of the credential-key signature on a partial (RFC 0050,
	// Signing and verification, step 1).
	PartialDomain  = "ahto-partial-cred"
	ceremonyDomain = "ahto-ceremony-cred"
	version        = 1
	maxExpiry      = 24 * 3600
	maxSkew        = 3600 // the most one entry advances the ledger's clock
	// ReshareMethod is the method an approval must name to open a reshare.
	ReshareMethod = "reshare"
)

// Directory is what the ledger asks the membership log: who holds a credential key.
type Directory interface {
	Credential(key []byte) (p2p.Grant, bool)
}

// Refusal is a record the ledger did not accept, and why.
type Refusal struct {
	Index  uint64
	Kind   byte
	Reason string
}

// EpochState is the holder set in force: a group key, its epoch and the public shares.
type EpochState struct {
	Epoch      uint64
	T          int
	GroupKey   kyber.Point
	Commits    []kyber.Point
	Holders    []Holder
	PubShares  map[uint16]kyber.Point
	GroupKeyID [32]byte
}

func (s *EpochState) holder(slot uint16) (Holder, bool) {
	for _, h := range s.Holders {
		if h.Slot == slot {
			return h, true
		}
	}
	return Holder{}, false
}

func newEpochState(epoch uint64, t int, hs []Holder, commits []kyber.Point) *EpochState {
	s := &EpochState{Epoch: epoch, T: t, Holders: hs, Commits: commits, GroupKey: commits[0], PubShares: map[uint16]kyber.Point{}}
	pp := share.NewPubPoly(grpKey, baseG2(), commits)
	for _, h := range hs {
		s.PubShares[h.Slot] = pp.Eval(uint32(h.Slot)).V
	}
	s.GroupKeyID = sha256.Sum256(encodePoint(commits[0]))
	return s
}

// Ceremony is the one open (or last) ceremony as the ledger holds it.
type Ceremony struct {
	ID      [32]byte
	Spec    *Spec
	Deals   map[uint16]*Deal
	Resp    map[uint16][]Complaint
	Justs   map[[2]uint16][]byte // (dealer, complainer) to the share the dealer revealed
	Done    bool
	Failed  string
	Result  *Result
	old     *EpochState
	dealers map[uint16]Holder
}

type request struct {
	id        [32]byte
	requester string
	executor  string
	expiry    int64
	payload   []byte
	epoch     uint64
	counted   map[string]Partial // by person
	used      bool
	target    [32]byte
	method    string
}

// Ledger replays the spike's records from a membership log and decides, deterministically
// from the entries and their times, what each one does.
type Ledger struct {
	network string
	ca      []byte
	dir     func() Directory
	n       uint64
	now     int64
	cur     *EpochState
	cer     *Ceremony
	Last    *Ceremony // the last finished ceremony
	reqs    map[[32]byte]*request
	Refused []Refusal
}

// NewLedger makes an empty ledger for network. ca is the tagged CA key that may open the
// first DKG; dir answers the log's current credentials.
func NewLedger(network string, ca []byte, dir func() Directory) *Ledger {
	return &Ledger{network: network, ca: ca, dir: dir, reqs: map[[32]byte]*request{}}
}

// Sync applies the entries of log the ledger has not seen.
func (l *Ledger) Sync(log *p2p.LogV2) error {
	for _, raw := range log.Since(l.n) {
		if err := l.Apply(raw); err != nil {
			return err
		}
	}
	return nil
}

// Epoch is the holder set in force, nil before the first DKG finished.
func (l *Ledger) Epoch() *EpochState { return l.cur }

// Ceremony is the open or last ceremony, nil if none.
func (l *Ledger) Ceremony() *Ceremony { return l.cer }

// Counted is the partials of request id that count, by slot.
func (l *Ledger) Counted(id [32]byte) []Partial {
	rq := l.reqs[id]
	if rq == nil {
		return nil
	}
	var out []Partial
	for _, p := range rq.counted {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b Partial) int { return int(a.Slot) - int(b.Slot) })
	return out
}

// Used reports whether the approval of request id was used.
func (l *Ledger) Used(id [32]byte) bool { rq := l.reqs[id]; return rq != nil && rq.used }

// Apply consumes the next log entry. A spike record that breaks a rule is refused (recorded in
// Refused, changing nothing); a malformed entry of the log itself is an error.
func (l *Ledger) Apply(raw []byte) error {
	e, err := p2p.ParseV2(raw)
	if err != nil {
		return err
	}
	l.n++
	// The ledger's clock is the head's time, never an entry's own. The first entry (the
	// genesis, trusted) sets it uncapped. After that only an accepted record that a holder
	// signed (open, deal, response, justification, partial) advances it, by at most maxSkew
	// per record; entries of any other kind, refused records and node-written records
	// (request, finish, used-approval) never move it, so no number of cheap entries
	// accumulates. A node-written record is judged at min(its time, clock + maxSkew) without
	// moving the clock. Residual: a writer can still skew a deadline or an expiry by up to
	// maxSkew, and a holder's record by the same per record. Phase 2: the log itself enforces
	// a monotone, bounded entry time.
	et := int64(e.Time) //nolint:gosec // unix seconds
	if l.now == 0 {
		l.now = et
	}
	if e.Kind < KindCeremonyOpen || e.Kind > KindApprovalUsed {
		return nil
	}
	t := max(l.now, min(et, l.now+maxSkew))
	if err := l.apply(e, raw, t); err != nil {
		l.Refused = append(l.Refused, Refusal{Index: e.Index, Kind: e.Kind, Reason: err.Error()})
		return nil //nolint:nilerr // a refused record is recorded, not an error of the log
	}
	switch e.Kind {
	case KindCeremonyOpen, KindDeal, KindResponse, KindJustify, KindPartial:
		l.now = t
	}
	return nil
}

func (l *Ledger) apply(e p2p.EntryV2, raw []byte, t int64) error {
	hdr, body, err := joinFields(e.F[:e.N])
	if err != nil {
		return err
	}
	switch e.Kind {
	case KindCeremonyOpen:
		return l.applyOpen(e, raw, hdr, body, t)
	case KindDeal, KindResponse, KindJustify:
		return l.applyHolderMsg(e.Kind, hdr, body, t)
	case KindCeremonyFinish:
		return l.applyFinish(hdr, body, t)
	case KindRequest:
		return l.applyRequest(hdr, body, raw, t)
	case KindPartial:
		return l.applyPartial(hdr, body, t)
	}
	return l.applyUsed(e, hdr, body, t)
}

func (l *Ledger) person(key []byte) (string, error) {
	g, ok := l.dir().Credential(key)
	if !ok || !g.Live {
		return "", errors.New("the credential key is not live in the log")
	}
	return g.Person, nil
}

// ---- ceremonies ----

func (l *Ledger) busy() bool {
	return l.cer != nil && !l.cer.Done && l.cer.Failed == "" && !l.pastFailed()
}

// pastFailed settles a ceremony that cannot finish: once the log's own time is past the
// justify deadline, a ceremony whose recomputed result breaks the bounds is failed and
// changes no state.
func (l *Ledger) pastFailed() bool {
	c := l.cer
	if c == nil || c.Done || l.now <= c.Spec.JustifyBy {
		return false
	}
	if _, err := l.compute(c); err != nil {
		c.Failed = err.Error()
		return true
	}
	return false
}

func (l *Ledger) applyOpen(e p2p.EntryV2, raw, hdr, body []byte, now int64) error {
	if l.busy() {
		return errors.New("a ceremony is open")
	}
	spec, err := decodeSpec(body)
	if err != nil {
		return err
	}
	x := &r{b: hdr}
	reshare := x.u8() == 1
	appr := x.raw(32 + g1Len)
	if err := x.done(); err != nil || reshare != spec.Reshare {
		return errors.New("bad opening header")
	}
	if err := checkBounds(spec.T, spec.Holders); err != nil {
		return err
	}
	if now >= spec.DealBy || spec.DealBy >= spec.RespondBy || spec.RespondBy >= spec.JustifyBy {
		return errors.New("the phase deadlines are not in order after the opening")
	}
	for _, h := range spec.Holders {
		if _, err := decodeG1(h.KEM); err != nil {
			return fmt.Errorf("KEM key of slot %d: %w", h.Slot, err)
		}
		if p, err := l.person(h.Cred); err != nil || p != h.Person {
			return fmt.Errorf("slot %d: the log does not map its credential key to person %q", h.Slot, h.Person)
		}
	}
	c := &Ceremony{ID: sha256.Sum256(raw), Spec: spec, Deals: map[uint16]*Deal{}, Resp: map[uint16][]Complaint{}, Justs: map[[2]uint16][]byte{}}
	if !spec.Reshare {
		if !bytes.Equal(e.Signer, l.ca) {
			return errors.New("the first DKG is opened by the CA key")
		}
		if l.cur != nil || spec.Epoch != 1 || spec.OldEpoch != 0 || len(spec.OldGroupKey) != 0 {
			return errors.New("a DKG is for the first holder set only")
		}
		c.dealers = holderMap(spec.Holders)
	} else {
		old := l.cur
		if old == nil || spec.OldEpoch != old.Epoch || spec.Epoch != old.Epoch+1 || !bytes.Equal(spec.OldGroupKey, encodePoint(old.GroupKey)) {
			return errors.New("the reshare does not name the epoch and group key in force")
		}
		if err := l.checkApproval(appr, OpenHash(l.network, spec), old, now); err != nil {
			return err
		}
		c.old, c.dealers = old, holderMap(old.Holders)
	}
	l.cer = c
	return nil
}

func holderMap(hs []Holder) map[uint16]Holder {
	m := map[uint16]Holder{}
	for _, h := range hs {
		m[h.Slot] = h
	}
	return m
}

// checkApproval requires a complete approval of exactly this target: the request exists, its
// target is the opening's hash, it holds t counted partials, appr is a group signature of
// its payload that verifies under the key in force, and it was not used. It marks it used.
func (l *Ledger) checkApproval(appr []byte, target [32]byte, st *EpochState, now int64) error {
	var id [32]byte
	copy(id[:], appr[:32])
	rq := l.reqs[id]
	switch {
	case rq == nil:
		return errors.New("no such approval request")
	case rq.method != ReshareMethod:
		return errors.New("the approval is not for a reshare")
	case rq.target != target:
		return errors.New("the approval names another ceremony opening")
	case rq.used:
		return errors.New("the approval was used")
	case now > rq.expiry:
		return errors.New("the approval expired")
	case rq.epoch != st.Epoch:
		return errors.New("the approval is of another epoch")
	case len(rq.counted) < st.T:
		return errors.New("the approval has fewer than t partials")
	}
	msg := payloadDigest(rq.payload)
	if err := VerifyBLS(st.GroupKey, msg[:], appr[32:], DST); err != nil {
		return fmt.Errorf("the group signature: %w", err)
	}
	rq.used = true
	return nil
}

func (l *Ledger) window(c *Ceremony, kind byte, now int64) error {
	s := c.Spec
	ok := false
	switch kind {
	case KindDeal:
		ok = now <= s.DealBy
	case KindResponse:
		ok = now > s.DealBy && now <= s.RespondBy
	case KindJustify:
		ok = now > s.RespondBy && now <= s.JustifyBy
	}
	if !ok {
		return errors.New("outside the window of its phase")
	}
	return nil
}

func ceremonyMsg(network string, kind byte, id [32]byte, slot uint16, body []byte) []byte {
	return new(w).u8(version).str(network).u8(kind).raw(id[:]).u16(slot).raw(body).out()
}

func (l *Ceremony) holderFor(kind byte, slot uint16) (Holder, bool) {
	if kind == KindResponse {
		for _, h := range l.Spec.Holders {
			if h.Slot == slot {
				return h, true
			}
		}
		return Holder{}, false
	}
	h, ok := l.dealers[slot]
	return h, ok
}

func (l *Ledger) applyHolderMsg(kind byte, hdr, body []byte, now int64) error {
	c := l.cer
	if c == nil || c.Done || c.Failed != "" {
		return errors.New("no open ceremony")
	}
	x := &r{b: hdr}
	var id [32]byte
	copy(id[:], x.raw(32))
	slot := x.u16()
	sig := x.bytes()
	if err := x.done(); err != nil || id != c.ID {
		return errors.New("not for the open ceremony")
	}
	if err := l.window(c, kind, now); err != nil {
		return err
	}
	h, ok := c.holderFor(kind, slot)
	if !ok {
		return errors.New("the sender is not in the set")
	}
	if !p2p.VerifyDomain(h.Cred, ceremonyDomain, ceremonyMsg(l.network, kind, id, slot, body), sig) {
		return errors.New("the sender's credential signature does not verify")
	}
	if p, err := l.person(h.Cred); err != nil || p != h.Person {
		return errors.New("the sender's credential is not live")
	}
	switch kind {
	case KindDeal:
		return l.acceptDeal(c, slot, body)
	case KindResponse:
		return acceptResponse(c, slot, body)
	}
	return acceptJustify(c, slot, body)
}

func (l *Ledger) acceptDeal(c *Ceremony, slot uint16, body []byte) error {
	if c.Deals[slot] != nil {
		return errors.New("a second deal from one dealer")
	}
	d, err := decodeDeal(slot, body)
	if err != nil {
		return err
	}
	if len(d.Commits) != c.Spec.T {
		return errors.New("the polynomial has the wrong degree")
	}
	if !popVerify(c.ID, c.Spec.Epoch, slot, d.Commits[0], d.Pop) {
		return errors.New("the proof of possession of the constant term does not verify")
	}
	if c.old != nil && !d.Commits[0].Equal(c.old.PubShares[slot]) {
		return errors.New("a reshare deal's constant term is not the dealer's old share")
	}
	if len(d.Cts) != len(c.Spec.Holders) {
		return errors.New("the deal does not hold one share per holder")
	}
	for _, h := range c.Spec.Holders {
		if _, ok := d.Cts[h.Slot]; !ok {
			return errors.New("the deal misses a holder")
		}
	}
	c.Deals[slot] = d
	return nil
}

func encodeResponse(cs []Complaint) []byte {
	x := new(w).u8(uint8(len(cs))) //nolint:gosec // at most 32
	for _, c := range cs {
		x.u16(c.Dealer).bytes(c.K).bytes(c.Proof)
	}
	return x.out()
}

func acceptResponse(c *Ceremony, slot uint16, body []byte) error {
	if _, dup := c.Resp[slot]; dup {
		return errors.New("a second response from one holder")
	}
	x := &r{b: body}
	n := int(x.u8())
	cs := []Complaint{}
	if n > len(c.dealers) {
		return errors.New("more complaints than dealers")
	}
	seen := map[uint16]bool{}
	for range n {
		cp := Complaint{Dealer: x.u16(), K: x.bytes(), Proof: x.bytes()}
		if _, ok := c.dealers[cp.Dealer]; !ok || seen[cp.Dealer] {
			return errors.New("a complaint names no dealer, or names one twice")
		}
		seen[cp.Dealer] = true
		cs = append(cs, cp)
	}
	if err := x.done(); err != nil {
		return err
	}
	c.Resp[slot] = cs
	return nil
}

func encodeJustify(m map[uint16][]byte) []byte {
	x := new(w).u8(uint8(len(m))) //nolint:gosec // at most 32
	for _, s := range slices.Sorted(mapKeys(m)) {
		x.u16(s).raw(m[s])
	}
	return x.out()
}

func acceptJustify(c *Ceremony, dealer uint16, body []byte) error {
	x := &r{b: body}
	n := int(x.u8())
	got := map[[2]uint16][]byte{}
	for range n {
		k := [2]uint16{dealer, x.u16()}
		if _, dup := got[k]; dup {
			return errors.New("a slot twice in one justification")
		}
		got[k] = x.raw(scalarLen)
	}
	if err := x.done(); err != nil {
		return err
	}
	for k := range got {
		asked := false
		for _, cp := range c.Resp[k[1]] {
			asked = asked || cp.Dealer == dealer
		}
		if !asked {
			return errors.New("a justification nobody asked for")
		}
		if _, dup := c.Justs[k]; dup {
			return errors.New("a second justification")
		}
	}
	for k, v := range got {
		c.Justs[k] = v
	}
	return nil
}

// Result is what a finished ceremony makes: the qualified holders, the dealers whose deals
// formed the key, the commitments, the group key and every public share.
type Result struct {
	Epoch     uint64
	T         int
	Qualified []uint16 // the new holders, by slot
	Dealers   []uint16 // the dealers used, by slot
	Commits   []kyber.Point
	Disqual   map[uint16]string // slot to reason, for the record
}

func (r *Result) encode() []byte {
	x := new(w).u64(r.Epoch).u8(uint8(r.T)).u8(uint8(len(r.Qualified))) //nolint:gosec // bounded
	for _, s := range r.Qualified {
		x.u16(s)
	}
	x.u8(uint8(len(r.Dealers))) //nolint:gosec // bounded
	for _, s := range r.Dealers {
		x.u16(s)
	}
	for _, c := range r.Commits {
		x.raw(encodePoint(c))
	}
	return x.out()
}

// compute is the deterministic outcome of ceremony c from the entries applied so far.
func (l *Ledger) compute(c *Ceremony) (*Result, error) {
	sp := c.Spec
	dq := map[uint16]string{}
	badDealer, badHolder := map[uint16]bool{}, map[uint16]bool{}
	for _, j := range slices.Sorted(mapKeys(c.Resp)) {
		hj, _ := c.holderFor(KindResponse, j)
		for _, cp := range c.Resp[j] {
			d := c.Deals[cp.Dealer]
			if d == nil {
				continue
			}
			var ok bool
			if s, proven := cp.provenShare(c.ID, d, j, hj.KEM); proven {
				ok = checkShare(d.Commits, j, s)
			} else if js, has := c.Justs[[2]uint16{cp.Dealer, j}]; has {
				if sc, err := decodeScalar(js); err == nil {
					ok = checkShare(d.Commits, j, sc)
				}
			}
			if ok {
				badHolder[j] = true
				dq[j] = "a complaint the dealer's share shows false"
			} else {
				badDealer[cp.Dealer] = true
				if _, seen := dq[cp.Dealer]; !seen {
					dq[cp.Dealer] = "a justified complaint, or none answered"
				}
			}
		}
	}
	res := &Result{Epoch: sp.Epoch, T: sp.T, Disqual: dq}
	for _, h := range sp.Holders {
		switch {
		case c.Resp[h.Slot] == nil:
			dq[h.Slot] = "no response in the window"
		case badHolder[h.Slot]:
		case !sp.Reshare && (c.Deals[h.Slot] == nil || badDealer[h.Slot]):
			if _, seen := dq[h.Slot]; !seen {
				dq[h.Slot] = "no valid deal in the window"
			}
		default:
			res.Qualified = append(res.Qualified, h.Slot)
		}
	}
	slices.Sort(res.Qualified)
	for _, s := range slices.Sorted(mapKeys(c.dealers)) {
		d := c.Deals[s]
		if d == nil || badDealer[s] || (!sp.Reshare && !slices.Contains(res.Qualified, s)) {
			continue
		}
		res.Dealers = append(res.Dealers, s)
	}
	var hs []Holder
	for _, h := range sp.Holders {
		if slices.Contains(res.Qualified, h.Slot) {
			hs = append(hs, h)
		}
	}
	if err := checkBounds(sp.T, hs); err != nil {
		return nil, fmt.Errorf("after disqualification: %w", err)
	}
	if sp.Reshare {
		if len(res.Dealers) < c.old.T {
			return nil, errors.New("fewer than t old holders dealt")
		}
		res.Dealers = res.Dealers[:c.old.T]
	} else if len(res.Dealers) != len(res.Qualified) {
		return nil, errors.New("internal: qualified dealers differ from qualified holders")
	}
	res.Commits = combine(c, res.Dealers)
	if sp.Reshare && !res.Commits[0].Equal(c.old.GroupKey) {
		return nil, errors.New("the reshared group key changed")
	}
	return res, nil
}

// combine adds the dealers' commitments, each weighted by its Lagrange coefficient in a
// reshare, one weight of one in a DKG.
func combine(c *Ceremony, dealers []uint16) []kyber.Point {
	out := make([]kyber.Point, c.Spec.T)
	for k := range out {
		out[k] = grpKey.Point().Null()
		for _, s := range dealers {
			p := c.Deals[s].Commits[k]
			if c.Spec.Reshare {
				p = grpKey.Point().Mul(lagrange0(dealers, s), p)
			}
			out[k] = grpKey.Point().Add(out[k], p)
		}
	}
	return out
}

func (l *Ledger) applyFinish(hdr, body []byte, now int64) error {
	c := l.cer
	if c == nil || c.Done || c.Failed != "" {
		return errors.New("no open ceremony")
	}
	if len(hdr) != 32 || !bytes.Equal(hdr, c.ID[:]) {
		return errors.New("not for the open ceremony")
	}
	if now <= c.Spec.JustifyBy {
		return errors.New("the log's time has not passed the last deadline")
	}
	res, err := l.compute(c)
	if err != nil {
		c.Failed = err.Error()
		return err
	}
	if !bytes.Equal(res.encode(), body) {
		return errors.New("the finish differs from what apply recomputes")
	}
	var hs []Holder
	for _, h := range c.Spec.Holders {
		if slices.Contains(res.Qualified, h.Slot) {
			hs = append(hs, h)
		}
	}
	c.Done, c.Result = true, res
	l.cur = newEpochState(c.Spec.Epoch, c.Spec.T, hs, res.Commits)
	l.Last = c
	return nil
}

// ---- requests, partials, use ----

// Payload is what holders sign for an action: RFC 0050, "The binding".
type Payload struct {
	Network    string
	RequestID  [32]byte
	Executor   string
	Expiry     int64
	GroupKeyID [32]byte
	Epoch      uint64
	Requester  string
	Method     string
	Operation  [32]byte
	Target     [32]byte
	Summary    [32]byte
}

// Bytes is the payload encoding with the tag ahto-act.
func (p Payload) Bytes() []byte {
	return new(w).raw([]byte("ahto-act")).u8(version).str(p.Network).raw(p.RequestID[:]).str(p.Executor).
		i64(p.Expiry).raw(p.GroupKeyID[:]).u64(p.Epoch).str(p.Requester).str(p.Method).
		raw(p.Operation[:]).raw(p.Target[:]).raw(p.Summary[:]).out()
}

func payloadDigest(b []byte) [32]byte { return sha256.Sum256(b) }

// Action is the part of a payload the request entry carries.
type Action struct {
	Method    string
	Executor  string // hex of the tagged node key that will act; "" for a log-applied action
	Expiry    int64
	Operation [32]byte
	Target    [32]byte
	Summary   [32]byte
}

func (a Action) encode() []byte {
	return new(w).str(a.Method).str(a.Executor).i64(a.Expiry).raw(a.Operation[:]).raw(a.Target[:]).raw(a.Summary[:]).out()
}

func (l *Ledger) applyRequest(hdr, body, raw []byte, now int64) error {
	if l.cur == nil {
		return errors.New("no holder set yet")
	}
	x := &r{b: body}
	a := Action{Method: x.str(), Executor: x.str(), Expiry: x.i64()}
	copy(a.Operation[:], x.raw(32))
	copy(a.Target[:], x.raw(32))
	copy(a.Summary[:], x.raw(32))
	if err := x.done(); err != nil {
		return err
	}
	if a.Expiry <= now || a.Expiry > now+maxExpiry {
		return errors.New("the expiry is not within 24 h")
	}
	id := sha256.Sum256(raw)
	if l.reqs[id] != nil {
		return errors.New("a known request")
	}
	p := Payload{Network: l.network, RequestID: id, Executor: a.Executor, Expiry: a.Expiry, GroupKeyID: l.cur.GroupKeyID,
		Epoch: l.cur.Epoch, Requester: string(hdr), Method: a.Method, Operation: a.Operation, Target: a.Target, Summary: a.Summary}
	l.reqs[id] = &request{id: id, requester: string(hdr), executor: a.Executor, expiry: a.Expiry, payload: p.Bytes(), epoch: l.cur.Epoch,
		counted: map[string]Partial{}, target: a.Target, method: a.Method}
	return nil
}

// PartialCredMsg is the message under PartialDomain: a version byte, the network, the request
// id, the epoch, the group key id and the partial.
func PartialCredMsg(network string, id [32]byte, epoch uint64, gkid [32]byte, partial []byte) []byte {
	return new(w).u8(version).str(network).raw(id[:]).u64(epoch).raw(gkid[:]).raw(partial).out()
}

func (l *Ledger) applyPartial(hdr, body []byte, now int64) error {
	if l.cur == nil {
		return errors.New("no holder set yet")
	}
	x := &r{b: hdr}
	var id [32]byte
	copy(id[:], x.raw(32))
	epoch, slot := x.u64(), x.u16()
	if err := x.done(); err != nil {
		return err
	}
	y := &r{b: body}
	partial, sig := y.raw(g1Len), y.bytes()
	if err := y.done(); err != nil {
		return err
	}
	rq := l.reqs[id]
	switch {
	case rq == nil:
		return errors.New("no such request")
	case rq.used:
		return errors.New("the approval was used")
	case now > rq.expiry:
		return errors.New("the request expired")
	case epoch != l.cur.Epoch || rq.epoch != l.cur.Epoch:
		return errors.New("a partial of an old epoch")
	}
	h, ok := l.cur.holder(slot)
	if !ok {
		return errors.New("not a holder of this epoch")
	}
	person, err := l.person(h.Cred)
	if err != nil {
		return err
	}
	switch {
	case person != h.Person:
		return errors.New("the log maps the credential key to another person")
	case person == rq.requester:
		return errors.New("the requester's person never counts")
	}
	if _, dup := rq.counted[person]; dup {
		return errors.New("a second partial of one person")
	}
	if _, err := decodeG1(partial); err != nil {
		return err
	}
	if !p2p.VerifyDomain(h.Cred, PartialDomain, PartialCredMsg(l.network, id, epoch, l.cur.GroupKeyID, partial), sig) {
		return errors.New("the credential-key signature does not verify")
	}
	msg := payloadDigest(rq.payload)
	if err := VerifyBLS(l.cur.PubShares[slot], msg[:], partial, DST); err != nil {
		return fmt.Errorf("the partial: %w", err)
	}
	rq.counted[person] = Partial{Slot: slot, Sig: bytes.Clone(partial)}
	return nil
}

func (l *Ledger) applyUsed(e p2p.EntryV2, hdr, body []byte, now int64) error {
	if l.cur == nil || len(hdr) != 32 {
		return errors.New("no holder set, or a bad header")
	}
	var id [32]byte
	copy(id[:], hdr)
	rq := l.reqs[id]
	switch {
	case rq == nil:
		return errors.New("no such request")
	case rq.used:
		return errors.New("the approval was used")
	case now > rq.expiry:
		return errors.New("the request expired")
	case rq.epoch != l.cur.Epoch:
		return errors.New("the approval is of an old epoch")
	case rq.executor == "" || hex.EncodeToString(e.Signer) != rq.executor:
		return errors.New("the entry is not signed by the executor's node key")
	case len(rq.counted) < l.cur.T:
		return errors.New("fewer than t partials in the log")
	}
	msg := payloadDigest(rq.payload)
	if err := VerifyBLS(l.cur.GroupKey, msg[:], body, DST); err != nil {
		return fmt.Errorf("the group signature: %w", err)
	}
	rq.used = true
	return nil
}

// Payload is the payload bytes of request id, which a holder rebuilds and signs.
func (l *Ledger) Payload(id [32]byte) ([]byte, bool) {
	rq := l.reqs[id]
	if rq == nil {
		return nil, false
	}
	return rq.payload, true
}

// Compute is the result the open ceremony would finish with now.
func (l *Ledger) Compute() (*Result, error) {
	if l.cer == nil {
		return nil, errors.New("no ceremony")
	}
	return l.compute(l.cer)
}
