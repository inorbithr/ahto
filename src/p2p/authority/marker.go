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
	// checkpointFile holds the state checkpoint of the same snapshot: a MAC, then the
	// checkpoint (RFC 0014, "A state checkpoint"). It is used only with a marker that covers it.
	checkpointFile = "checkpoint"
	// signedFile holds the state a CA-signed KindCheckpoint entry committed to, as it
	// is. It needs no MAC: the entry's signature, not this node, is what binds it to the log.
	signedFile = "signed-checkpoint"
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
func (m *marker) started(t *p2p.Trust, skipped, started int) {
	switch {
	case m == nil || t == nil:
	case skipped == 0:
		m.log.Info("authority: verified marker ignored, checking every signature", "reason", "the newest snapshot does not hold the marked log", "entries", t.N)
	default:
		m.log.Info("authority: verified marker used", "skipped", skipped, "entries", t.N, "from_checkpoint", started)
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

// sumCheckpoint is the MAC of a checkpoint, under the marker's secret, the verifier version
// and this node's network and id.
func (m *marker) sumCheckpoint(version uint32, raw []byte) []byte {
	h := hmac.New(sha256.New, m.key)
	b := binary.BigEndian.AppendUint32(nil, version)
	for _, s := range []string{m.network, m.node} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
		b = append(b, s...)
	}
	h.Write(b)
	h.Write(raw)
	return h.Sum(nil)
}

// writeCheckpoint stores c beside the marker. A failed write keeps the old checkpoint or
// none, which costs only applying the entries on the next start, so its error is dropped.
func (m *marker) writeCheckpoint(c p2p.Checkpoint) {
	if m == nil || c.N == 0 {
		return
	}
	b := binary.BigEndian.AppendUint32(make([]byte, 0, 4+sha256.Size+len(c.Raw)), m.version)
	b = append(b, m.sumCheckpoint(m.version, c.Raw)...)
	_ = atomicfile.WriteIn(m.root, checkpointFile, append(b, c.Raw...))
}

// checkpoint is the stored state checkpoint for a start that trusts t, and logs when it is
// ignored. It reads nothing without a trust that covers it; the log still decides, entry
// by entry, whether the checkpoint fits (LogV2.CheckpointNext).
func (m *marker) checkpoint(t *p2p.Trust) *p2p.Checkpoint {
	if m == nil || t == nil {
		return nil
	}
	b, err := m.root.ReadFile(checkpointFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
	case len(b) < 4+sha256.Size:
		err = fmt.Errorf("%d bytes", len(b))
	case !hmac.Equal(b[4:4+sha256.Size], m.sumCheckpoint(binary.BigEndian.Uint32(b), b[4+sha256.Size:])):
		err = errors.New("its MAC fails: written by another node, under another secret or changed")
	case binary.BigEndian.Uint32(b) != m.version:
		err = fmt.Errorf("written by verifier version %d, this node runs %d", binary.BigEndian.Uint32(b), m.version)
	}
	if err != nil {
		m.log.Info("authority: state checkpoint ignored, applying every entry", "reason", err)
		return nil
	}
	c, _, err := p2p.ParseCheckpoint(b[4+sha256.Size:])
	if err != nil || c.N > t.N {
		m.log.Info("authority: state checkpoint ignored, applying every entry", "reason", "it is not a checkpoint of a trusted prefix", "error", err)
		return nil
	}
	return &c
}

// writeSigned stores c, the state a CA-signed checkpoint entry committed to. A failed write
// keeps the old file or none, which costs only applying the entries on the next start.
func writeSigned(root *os.Root, c p2p.Checkpoint) {
	_ = atomicfile.WriteIn(root, signedFile, c.Raw)
}

// readSigned is the stored signed checkpoint, or nil. The log decides, by the entry that
// signed it, whether it fits (LogV2.SignedNext).
func readSigned(root *os.Root, log *slog.Logger) *p2p.Checkpoint {
	b, err := root.ReadFile(signedFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		var c p2p.Checkpoint
		if c, _, err = p2p.ParseCheckpoint(b); err == nil {
			return &c
		}
	}
	log.Info("authority: signed checkpoint ignored, applying every entry", "error", err)
	return nil
}

// signedTrailer ends a snapshot that carries a signed checkpoint: the checkpoint's bytes, their
// length as a u32, then this tag. The entries come first and are the same framed entries a
// snapshot always held, so a snapshot without a trailer, or a reader that does not know it,
// still reads as before. The trailer holds no trust: the log checks the body against the CA's
// entry (LogV2.SignedNext) and a body that does not fit is ignored.
const signedTrailer = "ahSignedCP1"

// withSigned is b, a snapshot's entries, with c carried after them; b itself when c is nil.
func withSigned(b []byte, c *p2p.Checkpoint) []byte {
	if c == nil {
		return b
	}
	b = append(b[:len(b):len(b)], c.Raw...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(c.Raw))) //nolint:gosec // a checkpoint fits a u32
	return append(b, signedTrailer...)
}

// splitSigned is the entries of snapshot b and the signed checkpoint it carries, nil for a
// snapshot with none or a trailer that does not parse.
func splitSigned(b []byte) ([]byte, *p2p.Checkpoint) {
	n := len(b) - len(signedTrailer)
	if n < 4 || string(b[n:]) != signedTrailer {
		return b, nil
	}
	size := int(binary.BigEndian.Uint32(b[n-4 : n]))
	if size > n-4 {
		return b, nil
	}
	raw := b[n-4-size : n-4]
	c, _, err := p2p.ParseCheckpoint(raw)
	if err != nil {
		return b, nil
	}
	return b[:n-4-size], &c
}
