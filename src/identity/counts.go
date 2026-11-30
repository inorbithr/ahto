package identity

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"os"
	"sync"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

const (
	// countsFile holds the passkeys' signature counters, on this node only: one record
	// appended per move, so a sign-in writes 40 bytes however many passkeys there are.
	countsFile = "signcounts.log"
	// legacyCounts is the JSON map the counters were once rewritten into whole.
	legacyCounts = "signcounts.json"
	countRec     = 4 + sha256.Size + 4 // CRC-32C of the rest, SHA-256 of the key, counter
)

var countsCRC = crc32.MakeTable(crc32.Castagnoli)

// counters is a node's passkey signature counters, by SHA-256 of the key, in an append-only
// file of fixed records; the last record of a key wins. A torn tail is cut on open, and the
// file is rewritten whole once it holds more than twice the live records.
type counters struct {
	mu   sync.Mutex
	root *os.Root
	f    *os.File // countsFile, open for appending
	m    map[[sha256.Size]byte]uint32
	recs int // records in the file
}

// openCounters reads the counters in root, moving a legacy JSON file into the log.
func openCounters(root *os.Root) (*counters, error) {
	c := &counters{root: root, m: map[[sha256.Size]byte]uint32{}}
	b, err := root.ReadFile(countsFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for len(b) >= countRec && binary.BigEndian.Uint32(b) == crc32.Checksum(b[4:countRec], countsCRC) {
		c.m[[sha256.Size]byte(b[4:])] = binary.BigEndian.Uint32(b[4+sha256.Size:])
		b, c.recs = b[countRec:], c.recs+1
	}
	torn := len(b) > 0
	legacy, err := loadLegacyCounts(root)
	if err != nil {
		return nil, err
	}
	for k, n := range legacy {
		if n > c.m[k] {
			c.m[k] = n
		}
	}
	if torn || legacy != nil {
		err = c.compact()
	} else {
		err = c.open()
	}
	if err == nil && legacy != nil {
		err = root.Remove(legacyCounts)
	}
	if err != nil {
		return nil, fmt.Errorf("identity: %s: %w", countsFile, err)
	}
	return c, nil
}

// loadLegacyCounts reads the JSON counters by hex of the key; nil for no file.
func loadLegacyCounts(root *os.Root) (map[[sha256.Size]byte]uint32, error) {
	b, err := root.ReadFile(legacyCounts)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	}
	var hexed map[string]uint32
	if err := json.Unmarshal(b, &hexed); err != nil {
		return nil, fmt.Errorf("identity: %s: %w", legacyCounts, err)
	}
	m := make(map[[sha256.Size]byte]uint32, len(hexed))
	for k, n := range hexed {
		key, err := hex.DecodeString(k)
		if err != nil {
			return nil, fmt.Errorf("identity: %s: %w", legacyCounts, err)
		}
		m[sha256.Sum256(key)] = n
	}
	return m, nil
}

func (c *counters) open() (err error) {
	c.f, err = c.root.OpenFile(countsFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	return err
}

// move sets key's counter to n when check, given the counter it holds, allows it, and
// stores it before answering. It is one record and one sync.
func (c *counters) move(key []byte, n uint32, check func(old uint32) error) error {
	k := sha256.Sum256(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.m[k]
	if err := check(old); err != nil || n == old {
		return err
	}
	var rec [countRec]byte
	copy(rec[4:], k[:])
	binary.BigEndian.PutUint32(rec[4+sha256.Size:], n)
	binary.BigEndian.PutUint32(rec[:], crc32.Checksum(rec[4:], countsCRC))
	if _, err := c.f.Write(rec[:]); err != nil {
		return err
	}
	if err := c.f.Sync(); err != nil {
		return err
	}
	c.m[k], c.recs = n, c.recs+1
	if c.recs > 2*len(c.m)+64 {
		return c.compact()
	}
	return nil
}

// compact rewrites the file to one record per key, atomically, and reopens it.
func (c *counters) compact() error {
	b := make([]byte, 0, countRec*len(c.m))
	for k, n := range c.m {
		at := len(b)
		b = append(append(b, 0, 0, 0, 0), k[:]...)
		b = binary.BigEndian.AppendUint32(b, n)
		binary.BigEndian.PutUint32(b[at:], crc32.Checksum(b[at+4:], countsCRC))
	}
	if err := atomicfile.WriteIn(c.root, countsFile, b); err != nil {
		return err
	}
	if c.f != nil {
		_ = c.f.Close()
	}
	c.recs = len(c.m)
	return c.open()
}

// close lets go of the file.
func (c *counters) close() error {
	if c == nil || c.f == nil {
		return nil
	}
	return c.f.Close()
}
