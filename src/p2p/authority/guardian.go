package authority

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/0x19/ahto/src/adapters"
	"github.com/0x19/ahto/src/p2p"
)

// A guardian's refusals. ErrNetwork and ErrWindow are kinds of p2p.ErrCert.
var (
	ErrConflict = errors.New("authority: a second certificate for a signed epoch")
	ErrNetwork  = fmt.Errorf("%w: another network", p2p.ErrCert)
	ErrWindow   = fmt.Errorf("%w: not_after outside the signing window", p2p.ErrCert)
)

// Guardian co-signs a network's epoch certificates (RFC 0014). It signs at most one body per
// epoch: the first is locked in the file epoch-<n>, created exclusively and durably before
// the signature leaves, so of two guardian processes on one directory only one locks an
// epoch. A different body for that epoch is refused and kept beside it, as proof, in
// epoch-<n>.conflict-<hash prefix of the body>, one file per body. Asking again for the
// locked body signs it again.
type Guardian struct {
	root    *os.Root // which it does not own
	network string
	key     ed25519.PrivateKey
}

// NewGuardian is the guardian of network holding key, whose locks live in root.
func NewGuardian(root *os.Root, network string, key ed25519.PrivateKey) *Guardian {
	return &Guardian{root: root, network: network, key: key}
}

// Sign is the guardian's signature of the certificate body b, as NewCert writes it. The
// guardian reads the fields from b and signs the body it encodes from them, never bytes it
// cannot read, so it never signs a digest it is handed. It refuses another network, epoch 0,
// a not_after already past or later than MaxEpochLifetime plus WallSkew from now, and a body
// other than the one it signed for that epoch.
func (g *Guardian) Sign(b []byte, now time.Time) ([]byte, error) {
	c, rest, err := p2p.ParseCert(b)
	switch {
	case err != nil:
		return nil, err
	case len(rest) != 0:
		return nil, fmt.Errorf("%w: bytes after the body", p2p.ErrCert)
	case string(c.Network) != g.network:
		return nil, fmt.Errorf("%w: %q", ErrNetwork, c.Network)
	case c.Epoch == 0:
		return nil, fmt.Errorf("%w: epoch 0", p2p.ErrCert)
	case !c.Fresh(now.Unix()):
		return nil, fmt.Errorf("%w: %d", ErrWindow, c.NotAfter)
	}
	body, err := p2p.NewCert(g.network, c.Epoch, c.NotAfter, c.Keys)
	if err != nil {
		return nil, err
	}

	lock := fmt.Sprintf("epoch-%d", c.Epoch)
	if err := adapters.WriteOnce(g.root, lock, body); errors.Is(err, fs.ErrExist) {
		held, err := g.root.ReadFile(lock)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(held, body) {
			sum := sha256.Sum256(body)
			if err := adapters.WriteAtomic(g.root, fmt.Sprintf("%s.conflict-%x", lock, sum[:8]), body); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("%w: epoch %d", ErrConflict, c.Epoch)
		}
	} else if err != nil {
		return nil, err
	}
	return ed25519.Sign(g.key, body), nil
}
