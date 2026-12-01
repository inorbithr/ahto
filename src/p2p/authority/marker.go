package authority

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/p2p"
)

// markerFile names the verified marker in a group's dir: the verifier version, how many of
// the log's entries this node itself checked, the head at that point, and a MAC under a
// secret only this node holds. A restart trusts that prefix and skips its signature checks
// (RFC 0014). secretFile holds the MAC's key: random, local, 0600 and never sent anywhere,
// so it works the same for a software node key and a hardware one.
const (
	markerFile = "verified"
	secretFile = "verified.key"
	markerSize = 4 + 8 + 32 + sha256.Size
	secretSize = 32
)

// marker reads and writes a group's verified marker. A nil marker reads nothing and writes
// nothing: the log is then checked in full on every start.
type marker struct {
	root    *os.Root
	key     []byte
	version uint32
	network string
	node    string
	log     *slog.Logger
}

// newMarker loads the group's secret, or makes one when it is missing or not a secret. A
// marker from another node, another node id or another verifier version fails its MAC.
// When no secret can be kept, there is no marker and every start checks in full.
func newMarker(root *os.Root, network, node string, log *slog.Logger) *marker {
	key, err := atomicfile.Secret(root, secretFile, secretSize)
	if errors.Is(err, atomicfile.ErrSecretSize) {
		_ = root.Remove(secretFile) // not a secret: make a new one
		key, err = atomicfile.Secret(root, secretFile, secretSize)
	}
	if err != nil {
		log.Warn("authority: verified marker off, every start checks every signature", "reason", err)
		return nil
	}
	return &marker{root: root, key: key, version: p2p.VerifyVersion, network: network, node: node, log: log}
}

func (m *marker) sum(version uint32, t p2p.Trust) []byte {
	h := hmac.New(sha256.New, m.key)
	b := binary.BigEndian.AppendUint32(nil, version)
	b = binary.BigEndian.AppendUint64(b, t.N)
	b = append(b, t.Head[:]...)
	for _, s := range []string{m.network, m.node} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
		b = append(b, s...)
	}
	h.Write(b)
	return h.Sum(nil)
}

// read is the stored trust, or nil and why it does not hold.
func (m *marker) read() (*p2p.Trust, error) {
	b, err := m.root.ReadFile(markerFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, errors.New("none stored")
	case err != nil:
		return nil, err
	case len(b) != markerSize:
		return nil, fmt.Errorf("%d bytes, want %d", len(b), markerSize)
	}
	v := binary.BigEndian.Uint32(b)
	t := p2p.Trust{N: binary.BigEndian.Uint64(b[4:])}
	copy(t.Head[:], b[12:44])
	if !hmac.Equal(b[44:], m.sum(v, t)) {
		return nil, errors.New("its MAC fails: written by another node, under another secret or changed")
	}
	if v != m.version {
		return nil, fmt.Errorf("written by verifier version %d, this node runs %d", v, m.version)
	}
	return &t, nil
}

// trust is the marker's trust for this start, and logs when it is ignored.
func (m *marker) trust() *p2p.Trust {
	if m == nil {
		return nil
	}
	t, err := m.read()
	if err != nil {
		m.log.Info("authority: verified marker ignored, checking every signature", "reason", err)
	}
	return t
}

// started logs what the start did with a marker that held: skipped is how many entries the
// restore took on it.
func (m *marker) started(t *p2p.Trust, skipped int) {
	switch {
	case m == nil || t == nil:
	case skipped == 0:
		m.log.Info("authority: verified marker ignored, checking every signature", "reason", "the newest snapshot does not hold the marked log", "entries", t.N)
	default:
		m.log.Info("authority: verified marker used", "skipped", skipped, "entries", t.N)
	}
}

// write stores t. A failed write keeps the old marker or none, which costs only a full
// check on the next start, so its error is dropped.
func (m *marker) write(t p2p.Trust) {
	if m == nil || t.N == 0 {
		return
	}
	b := binary.BigEndian.AppendUint32(make([]byte, 0, markerSize), m.version)
	b = binary.BigEndian.AppendUint64(b, t.N)
	b = append(b, t.Head[:]...)
	_ = atomicfile.WriteIn(m.root, markerFile, append(b, m.sum(m.version, t)...))
}
