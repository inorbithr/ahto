// Package invite is the one implementation of the node invite (atlas/rfc/0034, "Join"; RFC
// 0051 step 2): the line an admin prints, how a joiner opens and checks it, and the genesis
// log and node key a join writes. The CLI (`ahto p2p invite`, `ahto p2p join`), the
// P2PService and the phone app all call it, so there is one copy of the format and of the
// signature domain.
//
// An invite carries what a new node needs to find and trust the network: its id, the
// genesis entry with the CA key and the bootstrap addresses, signed by the CA and valid for
// a while. The fingerprint goes over another channel. An invite grants nothing by itself:
// until the admin admits the node's peer ID, the network's peers refuse it.
//
// Its dependencies are the standard library, src/p2p and the libp2p peer and crypto types
// that src/p2p already uses: no CLI, no DuckDB, no cgo.
package invite

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/p2p"
)

const (
	// Version is the invite format this package reads and writes.
	Version = 1
	// Domain separates the CA's signature over an invite from its signatures over log
	// entries.
	Domain = "ahto/p2p-invite/v1\n"
	// TTL is an invite's life when the maker names none; MaxTTL caps it (it caps a grant's
	// life too).
	TTL    = 24 * time.Hour
	MaxTTL = 7 * 24 * time.Hour
)

// Invite is what `ahto p2p invite` prints, base64url JSON.
type Invite struct {
	V         int       `json:"v"`
	ID        string    `json:"id,omitempty"` // random; `admit --invite` spends it in the log
	Network   string    `json:"network"`
	Genesis   p2p.Entry `json:"genesis"`
	Bootstrap []string  `json:"bootstrap"`
	Expires   time.Time `json:"expires"`
	// NeedsPSK says the network has a pre-shared key. The invite never carries it: the admin
	// wraps it to this node after admit (a grant, cli/p2p_grant.go).
	NeedsPSK bool `json:"needs_psk,omitempty"`
	// LegacyPSK is only read, to refuse an invite of the earlier format that carried the key
	// sealed under a one-time code.
	LegacyPSK json.RawMessage `json:"psk,omitempty"`
	Sig       []byte          `json:"sig,omitempty"`
}

// Signed is the text the CA signs: the domain, then the invite without its signature.
func (inv Invite) Signed() ([]byte, error) {
	inv.Sig = nil
	b, err := json.Marshal(inv)
	if err != nil {
		return nil, err
	}
	return append([]byte(Domain), b...), nil
}

// Encode is the line the admin prints: the invite as base64url JSON. Sig must be set.
func (inv Invite) Encode() (string, error) {
	b, err := json.Marshal(inv)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Open decodes an invite and checks it: its version, the CA's signature, its expiry at now,
// and the fingerprint of the genesis it carries. It returns the one-entry log.
func Open(text, fingerprint string, now time.Time) (Invite, *p2p.Log, error) {
	var inv Invite
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return inv, nil, fmt.Errorf("p2p: the invite does not read: %w", err)
	}
	if err := json.Unmarshal(b, &inv); err != nil {
		return inv, nil, fmt.Errorf("p2p: the invite does not read: %w", err)
	}
	if len(inv.LegacyPSK) > 0 {
		return inv, nil, errors.New("p2p: this invite carries a pre-shared key sealed under a code, a format ahto no longer reads; " +
			"ask the admin for a new invite: the node joins with it, prints a grant key, and the admin's `admit --grant <key>` prints a grant for `ahto p2p join --grant <grant>`")
	}
	if inv.V != Version {
		return inv, nil, fmt.Errorf("p2p: invite version %d; this ahto reads %d", inv.V, Version)
	}
	ca, err := p2p.ParseCA(inv.Genesis.Key)
	if err != nil {
		return inv, nil, fmt.Errorf("p2p: the invite's CA: %w", err)
	}
	msg, err := inv.Signed()
	if err != nil {
		return inv, nil, err
	}
	if !ed25519.Verify(ca, msg, inv.Sig) {
		return inv, nil, errors.New("p2p: the invite's signature does not verify; ask the admin for a new one")
	}
	if !now.Before(inv.Expires) {
		return inv, nil, fmt.Errorf("p2p: the invite expired at %s; ask the admin for a new one", inv.Expires.Format(time.RFC3339))
	}
	l := p2p.NewLog(inv.Network, ca)
	if _, err := l.Merge([]p2p.Entry{inv.Genesis}); err != nil {
		return inv, nil, fmt.Errorf("p2p: the invite's genesis: %w", err)
	}
	if got, want := l.Fingerprint(), FingerprintKey(fingerprint); got != want {
		// Something longer than any fingerprint may be an invite in the wrong place: not quoted.
		if len(want) > 2*len(got) {
			want = "the one given"
		}
		return inv, nil, fmt.Errorf("p2p: the network's fingerprint is %s, not %s; do not join, and check with the admin", got, want)
	}
	return inv, l, nil
}

// WriteGenesis saves the one-entry log l at path. A log file that already holds entries is
// kept: only a missing or empty one gets the genesis.
func WriteGenesis(path string, l *p2p.Log) error {
	return p2p.WithLogLock(path, func() error {
		held, err := p2p.ReadEntries(path)
		if err != nil || len(held) > 0 {
			return err
		}
		return l.Save(path)
	})
}

// NodeKey loads this node's key for the network from path, making it when missing, and
// returns the peer ID the admin admits.
func NodeKey(path string) (peer.ID, error) {
	_, id, err := p2p.LoadKey(path, true)
	return id, err
}
