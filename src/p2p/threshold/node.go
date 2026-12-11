//go:build threshold_spike

package threshold

import (
	"bytes"
	"crypto"
	"errors"
	"fmt"

	"go.dedis.ch/kyber/v4"

	"github.com/inorbithr/ahto/src/p2p"
)

// Node is one holder: its credential key (the one the log maps to its person), its KEM key and
// its share. Every method makes a log draft; the caller seals it with a node key of the log.
type Node struct {
	Network string
	Slot    uint16
	Person  string
	Cred    crypto.Signer
	CredKey []byte
	Share   kyber.Scalar // the share of the epoch in force, nil before a ceremony finished
	kem     kyber.Scalar
}

// NewNode makes a holder with a fresh KEM key.
func NewNode(network, person string, cred crypto.Signer, slot uint16) (*Node, error) {
	key, err := p2p.KeyV2(cred)
	if err != nil {
		return nil, err
	}
	return &Node{Network: network, Slot: slot, Person: person, Cred: cred, CredKey: key, kem: randScalar()}, nil
}

// Holder is the entry a ceremony lists for n.
func (n *Node) Holder() Holder {
	return Holder{Slot: n.Slot, Person: n.Person, Cred: n.CredKey, KEM: encodePoint(grpSig.Point().Mul(n.kem, nil))}
}

func draft(kind byte, hdr, body []byte, at int64) (p2p.Draft, error) {
	f, err := fields(hdr, body)
	if err != nil {
		return p2p.Draft{}, err
	}
	return p2p.Draft{Kind: kind, Flags: p2p.FlagNonCritical, Time: uint64(at), F: f}, nil //nolint:gosec // unix seconds
}

// OpenDraft opens a ceremony. A reshare carries its approval: the request id and the group
// signature of the request's payload.
func OpenDraft(spec *Spec, approval []byte, at int64) (p2p.Draft, error) {
	if spec.Reshare && len(approval) != 32+g1Len {
		return p2p.Draft{}, errors.New("a reshare needs an approval")
	}
	if !spec.Reshare {
		approval = make([]byte, 32+g1Len)
	}
	return draft(KindCeremonyOpen, new(w).u8(b2u(spec.Reshare)).raw(approval).out(), spec.encode(), at)
}

func (n *Node) hdr(kind byte, id [32]byte, body []byte) ([]byte, error) {
	sig, err := p2p.SignDomain(n.Cred, ceremonyDomain, ceremonyMsg(n.Network, kind, id, n.Slot, body))
	if err != nil {
		return nil, err
	}
	return new(w).raw(id[:]).u16(n.Slot).bytes(sig).out(), nil
}

func (n *Node) msg(kind byte, c *Ceremony, body []byte, at int64) (p2p.Draft, error) {
	h, err := n.hdr(kind, c.ID, body)
	if err != nil {
		return p2p.Draft{}, err
	}
	return draft(kind, h, body, at)
}

// checkOwnKEM refuses to act in a ceremony whose opening lists another KEM key than this
// holder's own for its slot: a key the opener chose would let it read this holder's shares.
func (n *Node) checkOwnKEM(c *Ceremony) error {
	for _, h := range c.Spec.Holders {
		if h.Slot == n.Slot && !bytes.Equal(h.KEM, n.Holder().KEM) {
			return errors.New("threshold: the opening lists another KEM key for this holder")
		}
	}
	return nil
}

// DealDraft makes this holder's deal. A reshare deal's constant term is the holder's old share.
func (n *Node) DealDraft(c *Ceremony, at int64) (p2p.Draft, *Deal, error) {
	if err := n.checkOwnKEM(c); err != nil {
		return p2p.Draft{}, nil, err
	}
	var secret kyber.Scalar
	if c.Spec.Reshare {
		secret = n.Share
	}
	d, err := NewDeal(c.ID, c.Spec, n.Slot, secret)
	if err != nil {
		return p2p.Draft{}, nil, err
	}
	dr, err := n.msg(KindDeal, c, d.encode(), at)
	return dr, d, err
}

// ResponseDraft checks every accepted deal and complains, with a decryption proof, about each
// whose share does not match its commitments.
func (n *Node) ResponseDraft(c *Ceremony, at int64) (p2p.Draft, error) {
	if err := n.checkOwnKEM(c); err != nil {
		return p2p.Draft{}, err
	}
	var cs []Complaint
	for s, d := range c.Deals {
		sh, err := d.Open(c.ID, n.Slot, n.kem)
		if err != nil || !checkShare(d.Commits, n.Slot, sh) {
			cp, err := NewComplaint(c.ID, n.Slot, d, n.kem)
			if err != nil {
				return p2p.Draft{}, err
			}
			cp.Dealer = s
			cs = append(cs, cp)
		}
	}
	return n.msg(KindResponse, c, encodeResponse(cs), at)
}

// BareResponseDraft is a response with complaints that carry no decryption proof, for tests.
func (n *Node) BareResponseDraft(c *Ceremony, against []uint16, at int64) (p2p.Draft, error) {
	var cs []Complaint
	for _, s := range against {
		cs = append(cs, Complaint{Dealer: s})
	}
	return n.msg(KindResponse, c, encodeResponse(cs), at)
}

// JustifyDraft reveals the share of every holder that complained about this dealer's deal d.
func (n *Node) JustifyDraft(c *Ceremony, d *Deal, at int64) (p2p.Draft, error) {
	m := map[uint16][]byte{}
	for j, cs := range c.Resp {
		for _, cp := range cs {
			if cp.Dealer == n.Slot {
				m[j] = encodeScalar(d.plain[j])
			}
		}
	}
	return n.msg(KindJustify, c, encodeJustify(m), at)
}

// FinishDraft is the entry that ends a ceremony with result res.
func FinishDraft(id [32]byte, res *Result, at int64) (p2p.Draft, error) {
	return draft(KindCeremonyFinish, id[:], res.encode(), at)
}

// DeriveShare computes this holder's share of the epoch the ledger's last ceremony made, and
// checks it against the public share the log holds.
func (n *Node) DeriveShare(l *Ledger) error {
	c := l.Last
	if c == nil || c.Result == nil {
		return errors.New("no finished ceremony")
	}
	total := newScalar().Zero()
	for _, s := range c.Result.Dealers {
		d := c.Deals[s]
		sh, err := d.Open(c.ID, n.Slot, n.kem)
		if err != nil || !checkShare(d.Commits, n.Slot, sh) {
			js, ok := c.Justs[[2]uint16{s, n.Slot}]
			if !ok {
				return fmt.Errorf("threshold: no usable share from dealer %d", s)
			}
			if sh, err = decodeScalar(js); err != nil || !checkShare(d.Commits, n.Slot, sh) {
				return fmt.Errorf("threshold: the justified share of dealer %d does not match its commitments", s)
			}
		}
		if c.Spec.Reshare {
			sh = newScalar().Mul(lagrange0(c.Result.Dealers, s), sh)
		}
		total = newScalar().Add(total, sh)
	}
	if !grpKey.Point().Mul(total, nil).Equal(l.cur.PubShares[n.Slot]) {
		return errors.New("threshold: the derived share does not match the public share")
	}
	n.Share = total
	return nil
}

// RequestDraft opens an approval request for an action. The ledger sets its id, the hash of
// the sealed entry.
func (n *Node) RequestDraft(a Action, at int64) (p2p.Draft, error) {
	return draft(KindRequest, []byte(n.Person), a.encode(), at)
}

// PartialDraft signs the request's payload digest with this holder's share and carries the
// holder's credential-key signature over the domain-tagged bytes.
func (n *Node) PartialDraft(l *Ledger, id [32]byte, at int64) (p2p.Draft, error) {
	if n.Share == nil || l.cur == nil {
		return p2p.Draft{}, errors.New("no share")
	}
	pl, ok := l.Payload(id)
	if !ok {
		return p2p.Draft{}, errors.New("no such request")
	}
	msg := payloadDigest(pl)
	partial := PartialSign(n.Share, msg[:], DST)
	sig, err := p2p.SignDomain(n.Cred, PartialDomain, PartialCredMsg(n.Network, id, l.cur.Epoch, l.cur.GroupKeyID, partial))
	if err != nil {
		return p2p.Draft{}, err
	}
	hdr := new(w).raw(id[:]).u64(l.cur.Epoch).u16(n.Slot).out()
	return draft(KindPartial, hdr, new(w).raw(partial).bytes(sig).out(), at)
}

// UsedDraft is the executor's record of the approval's use: the group signature it aggregated.
func UsedDraft(l *Ledger, id [32]byte, at int64) (p2p.Draft, error) {
	rq := l.reqs[id]
	if rq == nil {
		return p2p.Draft{}, errors.New("no such request")
	}
	sig, err := Aggregate(l.Counted(id), l.cur.T)
	if err != nil {
		return p2p.Draft{}, err
	}
	return draft(KindApprovalUsed, id[:], sig, at)
}
