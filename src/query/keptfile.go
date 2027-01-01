package query

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unsafe"

	"github.com/inorbithr/ahto/src/lake"
)

// The files the gateway keeps in <lake>/warm/ across a restart (atlas/adr/0060): the Rust
// rows (rustmod.go) and the answers the pages open with (keptanswer.go). They share one layout,
// written and read here: a magic naming the kind, a format version, the lake schema version, the
// repository id and the snapshot id, the kind's body, and a CRC32 of all of it. One file per
// kind and repository, named by a hash of the repository id, written through a temporary file
// and a rename so a reader never sees half of it. A file is a cache: one that is missing,
// short, damaged, of another format, schema, repository or snapshot is ignored and rebuilt,
// never an error.

// keptKind is one kind of kept file.
type keptKind struct {
	prefix  string // the file name starts with it: <prefix>-<hash>.bin
	magic   [4]byte
	version uint32 // raise it when the kind's layout changes
}

// keptWriter writes the fields of a kept file in order.
type keptWriter struct{ buf bytes.Buffer }

func (w *keptWriter) put(v any)    { _ = binary.Write(&w.buf, binary.LittleEndian, v) }
func (w *keptWriter) u32(v uint32) { w.put(v) }
func (w *keptWriter) str(s string) { w.u32(uint32(len(s))); w.buf.WriteString(s) }

// keptHash is the hash of a repository id the file names carry.
func keptHash(repoID string) string {
	sum := sha256.Sum256([]byte(repoID))
	return hex.EncodeToString(sum[:8])
}

// keptPath is the kept file of kind k for a repository; "" when the engine has no lake
// directory.
func (e *Engine) keptPath(k keptKind, repoID string) string {
	if e.dir == "" {
		return ""
	}
	return filepath.Join(e.dir, "warm", k.prefix+"-"+keptHash(repoID)+".bin")
}

// writeKept keeps what body writes for r's repository and snapshot; it reports whether it
// wrote. A failure (a lake opened read-only, a full disk) leaves no file and costs only the
// next start's rebuild.
func (e *Engine) writeKept(k keptKind, r *Repo, body func(*keptWriter)) bool {
	p := e.keptPath(k, r.Row.RepoID)
	if p == "" {
		return false
	}
	e.keptTmpOnce.Do(e.removeKeptTmp)
	w := &keptWriter{}
	w.buf.Write(k.magic[:])
	w.u32(k.version)
	w.put(int32(lake.SchemaVersion))
	w.str(r.Row.RepoID)
	w.str(r.Snapshot)
	body(w)
	w.put(crc32.ChecksumIEEE(w.buf.Bytes()))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return false
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), k.prefix+"-*.tmp")
	if err != nil {
		return false
	}
	_, werr := tmp.Write(w.buf.Bytes())
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), p)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return false
	}
	return true
}

// readKept returns a reader at the body of the kept file of kind k for r's repository when the
// file is whole and was written for this format, lake schema, repository and snapshot; nil
// otherwise.
func (e *Engine) readKept(k keptKind, r *Repo) *keptReader {
	p := e.keptPath(k, r.Row.RepoID)
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) < len(k.magic)+4 {
		return nil
	}
	body, sum := b[:len(b)-4], binary.LittleEndian.Uint32(b[len(b)-4:])
	if crc32.ChecksumIEEE(body) != sum || !bytes.HasPrefix(body, k.magic[:]) {
		return nil
	}
	body = body[len(k.magic):]
	d := &keptReader{s: unsafe.String(unsafe.SliceData(body), len(body))} //nolint:gosec // no copy: nothing writes to b after this
	if d.u32() != k.version || int32(d.u32()) != int32(lake.SchemaVersion) ||
		d.str() != r.Row.RepoID || d.str() != r.Snapshot || d.err != nil {
		return nil
	}
	return d
}

// removeKeptTmp deletes the temporary files a crash between create and rename left in the warm
// folder; one an hour old cannot be a write in progress.
func (e *Engine) removeKeptTmp() {
	p := e.keptPath(rustKind, "")
	if p == "" {
		return
	}
	old, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*.tmp"))
	for _, f := range old {
		if st, err := os.Lstat(f); err == nil && st.Mode().IsRegular() && time.Since(st.ModTime()) > time.Hour {
			_ = os.Remove(f)
		}
	}
}

// PruneKept deletes the kept files of repositories the lake no longer holds (#1430): a file
// of a kind this package writes whose name carries the hash of no repository that is in the
// manifest and not removed, nor in keep (the ids the caller still serves). Only regular files
// of the warm folder named <kind>-<16 hex>.bin are touched; a symbolic link, a folder or any
// other name stays. It returns how many files it removed. Call it after the warm-up, when
// every kept file of a present repository has been written.
func (e *Engine) PruneKept(keep []string) int {
	p := e.keptPath(rustKind, "")
	if p == "" {
		return 0
	}
	present := map[string]bool{}
	mark := func(m lake.Manifest) {
		for id, r := range m.Repos {
			if !r.Removed {
				present[keptHash(id)] = true
			}
		}
	}
	mark(e.m)
	for _, o := range e.others {
		mark(o.m)
	}
	for _, id := range keep {
		present[keptHash(id)] = true
	}
	dir := filepath.Dir(p)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, ent := range ents {
		name := ent.Name()
		if !ent.Type().IsRegular() { // a link, a folder: not ours
			continue
		}
		for _, k := range keptKinds {
			h, ok := strings.CutPrefix(name, k.prefix+"-")
			if !ok {
				continue
			}
			if h, ok = strings.CutSuffix(h, ".bin"); ok && isKeptHash(h) && !present[h] {
				if os.Remove(filepath.Join(dir, name)) == nil {
					n++
				}
			}
			break
		}
	}
	return n
}

// keptKinds are the kinds of kept file this package writes.
var keptKinds = append([]keptKind{rustKind}, slices.Collect(maps.Values(answerKinds))...)

func isKeptHash(h string) bool {
	if len(h) != 16 {
		return false
	}
	_, err := hex.DecodeString(h)
	return err == nil
}

// keptReader reads the fields of a kept file in order; the first read past the end sets err
// and every later read returns zero. The body is one string, so a field is a slice of it, not
// a copy: the rows a file holds cost one allocation for all their text.
type keptReader struct {
	s   string
	err error
}

func (d *keptReader) take(n int) (string, bool) {
	if d.err != nil || n < 0 || n > len(d.s) {
		d.err = errors.New("short")
		return "", false
	}
	out := d.s[:n]
	d.s = d.s[n:]
	return out, true
}

func (d *keptReader) u32() uint32 {
	b, ok := d.take(4)
	if !ok {
		return 0
	}
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func (d *keptReader) str() string {
	s, _ := d.take(int(d.u32()))
	return s
}
