package authority

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"time"

	"github.com/0x19/ahto/src/adapters"
	"github.com/0x19/ahto/src/p2p"
)

// ErrConflict is a guardian asked to sign a second certificate for an epoch it has signed.
var ErrConflict = errors.New("authority: a second certificate for a signed epoch")

// Guardian co-signs a network's epoch certificates (RFC 0014). It signs at most one body per
// epoch: the first is locked in the file epoch-<n>, written durably before the signature
// leaves, and a different body for that epoch is kept beside it in epoch-<n>.conflict, as
// proof, and refused. Asking again for the locked body signs it again.
type Guardian struct {
	mu      sync.Mutex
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
	case string(c.Network) != g.network || c.Epoch == 0:
		return nil, fmt.Errorf("%w: network or epoch", p2p.ErrCert)
	case c.NotAfter <= now.Unix() || c.NotAfter > now.Add(p2p.MaxEpochLifetime+p2p.WallSkew).Unix():
		return nil, fmt.Errorf("%w: not_after %d", p2p.ErrCert, c.NotAfter)
	}
	body, err := p2p.NewCert(g.network, c.Epoch, c.NotAfter, c.Keys)
	if err != nil {
		return nil, err
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	lock := fmt.Sprintf("epoch-%d", c.Epoch)
	switch held, err := g.root.ReadFile(lock); {
	case errors.Is(err, fs.ErrNotExist):
		if err := adapters.WriteAtomic(g.root, lock, body); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	case !bytes.Equal(held, body):
		if err := adapters.WriteAtomic(g.root, lock+".conflict", body); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: epoch %d", ErrConflict, c.Epoch)
	}
	return ed25519.Sign(g.key, body), nil
}
