package authority

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"fmt"
	"slices"
	"time"

	"github.com/inorbithr/ahto/src/p2p"
)

// Founding is what a network's membership log starts with (RFC 0014), the one writer of a
// genesis: `ahto p2p ca init` founds a network with it, and the tests found theirs with it.
// A zero field writes nothing for its part.
type Founding struct {
	CA        crypto.Signer // signs the genesis and the delegation
	Guardians []byte        // the guardians' Ed25519 keys, 32 bytes each
	K         uint64        // how many guardians sign a certificate

	Admin     crypto.Signer // delegated by the CA; signs every entry after the delegation
	Workloads []p2p.Member  // a v1 log's members, admitted as workloads while live at Time

	Person     string      // the first person's id, also its name
	Credential []byte      // that person's tagged device key
	Roles      p2p.RoleSet // that person's roles over the whole network

	Profile string // the session profile of the policy entry, written when set
	Outage  byte   // that entry's outage minutes

	Guardian *Guardian // signs the first certificate, for Voters, when set
	Voters   []byte    // the first group's Ed25519 keys, 32 bytes each; Admin must be one, as a group proposes its own certificate

	Time time.Time // every entry's time; zero is now
}

// Found appends f to l, an empty log, in the order the log checks them: genesis,
// delegation, workloads, person, credential, grant, policy, first certificate.
func Found(l *p2p.LogV2, f Founding) error {
	if f.Time.IsZero() {
		f.Time = time.Now()
	}
	at := uint64(f.Time.Unix())
	add := func(key crypto.Signer, d p2p.Draft) error {
		d.Time = at
		if _, err := l.Add(key, d); err != nil {
			return fmt.Errorf("authority: founding entry kind %d: %w", d.Kind, err)
		}
		return nil
	}
	ca, err := p2p.KeyV2(f.CA)
	if err != nil {
		return err
	}
	if err := add(f.CA, p2p.Draft{Kind: p2p.KindGenesis, Arg: f.K, F: [][]byte{ca, f.Guardians}}); err != nil {
		return err
	}
	if f.Admin == nil {
		return nil
	}
	admin, err := p2p.KeyV2(f.Admin)
	if err != nil {
		return err
	}
	ds := []p2p.Draft{}
	for _, m := range f.Workloads {
		if m.Live(f.Time) {
			ds = append(ds, admit(m))
		}
	}
	if f.Person != "" {
		id := []byte(f.Person)
		ds = append(ds,
			p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{id, id}},
			p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{id, f.Credential, nil, nil}},
			p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(f.Roles), F: [][]byte{id, nil}})
	}
	if f.Profile != "" {
		ds = append(ds, p2p.Draft{Kind: p2p.KindPolicy, F: [][]byte{[]byte(f.Profile), {f.Outage}}})
	}
	if f.Guardian != nil {
		signed, err := f.Guardian.first(f.Guardians, f.Voters, f.Time)
		if err != nil {
			return err
		}
		ds = append(ds, p2p.Draft{Kind: p2p.KindEpoch, F: [][]byte{signed}})
	}
	if err := add(f.CA, p2p.Draft{Kind: p2p.KindDelegate, F: [][]byte{admin}}); err != nil {
		return err
	}
	for _, d := range ds {
		if err := add(f.Admin, d); err != nil {
			return err
		}
	}
	return nil
}

// admit is the v2 admission of a v1 member: a workload, its own principal, with its v1
// transport roles as bits in the order of p2p.Roles.
func admit(m p2p.Member) p2p.Draft {
	var roles uint64
	for _, r := range m.Roles {
		if i := slices.Index(p2p.Roles, r); i >= 0 {
			roles |= 1 << i
		}
	}
	d := p2p.Draft{Kind: p2p.KindAdmit, Arg: roles, F: [][]byte{[]byte(m.ID), []byte(m.Name), nil}}
	if !m.Expires.IsZero() {
		d.Expires = uint64(m.Expires.Unix())
	}
	return d
}

// first is the network's first certificate, epoch 1 for voters until p2p.EpochLifetime past
// at, signed by g alone at its place among guardians.
func (g *Guardian) first(guardians, voters []byte, at time.Time) ([]byte, error) {
	body, err := p2p.NewCert(g.network, 1, at.Add(p2p.EpochLifetime).Unix(), voters)
	if err != nil {
		return nil, err
	}
	sig, err := g.Sign(body, at)
	if err != nil {
		return nil, err
	}
	pub := g.key[ed25519.SeedSize:]
	sigs := make([][]byte, len(guardians)/ed25519.PublicKeySize)
	for i := range sigs {
		if bytes.Equal(guardians[i*ed25519.PublicKeySize:(i+1)*ed25519.PublicKeySize], pub) {
			sigs[i] = sig
			return p2p.SignedCert(body, sigs), nil
		}
	}
	return nil, fmt.Errorf("%w: the guardian is not among the genesis's", p2p.ErrCert)
}
