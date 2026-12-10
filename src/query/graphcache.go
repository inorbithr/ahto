package query

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/lake"
)

// The commit graph of a repository, kept on disk beside the lake (atlas/adr/0060, Kept across
// a restart). Building it reads every commit and parent of the repository from the lake's
// files, the longest step of the head load after a restart; a snapshot id names the
// repository's refs and commits, so the graph of the same snapshot is the same graph, and
// the next start reads it back in a fraction of that time. One file per repository, named by
// a hash of its id, replaced when the snapshot moves. The file is a cache: a file that is
// missing, short, damaged, of another format version, lake schema, repository or snapshot is
// ignored and the graph is built from the lake again (and the file written anew), never an
// error.

// graphFileVersion is the format of the file; raise it when the layout changes.
const graphFileVersion = 1

var graphFileMagic = [4]byte{'A', 'H', 'G', 'C'}

// graphSlot holds one graph, built once: mu is held while it loads, so two Repo values of the
// same repository and snapshot never build it twice and different repositories load at once.
type graphSlot struct {
	mu sync.Mutex
	g  *graph
}

// graphOf returns the commit graph of r's repository at r's snapshot: the engine's copy, else
// the kept file, else the lake (and then the file is written).
func (e *Engine) graphOf(ctx context.Context, r *Repo) (*graph, error) {
	key := r.Row.RepoID + "\x00" + r.Snapshot
	e.graphMu.Lock()
	if e.graphs == nil {
		e.graphs = map[string]*graphSlot{}
	}
	slot := e.graphs[key]
	if slot == nil {
		slot = &graphSlot{}
		e.graphs[key] = slot
	}
	e.graphMu.Unlock()
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.g != nil {
		return slot.g, nil
	}
	e.graphTmpOnce.Do(e.removeGraphTmp)
	start := time.Now()
	if g := e.readGraphFile(r); g != nil {
		e.graphFiles.Add(1)
		e.observe("graph_kept", r.Row.DisplayName, start)
		slot.g = g
		return g, nil
	}
	// Reading a graph from the lake is the heavy path (a Go-heap graph of tens of bytes a
	// commit and a DuckDB read, outside the heavy slot this package cannot see): one at a time,
	// as the load was before it ran in parallel (#1174). A kept file is read beside others.
	e.graphBuild.Lock()
	g, err := r.loadGraph(ctx)
	e.graphBuild.Unlock()
	if err != nil {
		return nil, err
	}
	e.graphLoads.Add(1)
	e.observe("graph", r.Row.DisplayName, start)
	slot.g = g
	start = time.Now()
	if e.writeGraphFile(r, g) {
		e.observe("graph_save", r.Row.DisplayName, start)
	}
	return g, nil
}

// removeGraphTmp deletes the temporary graph files a crash between create and rename left in
// the warm folder; one an hour old cannot be a write in progress.
func (e *Engine) removeGraphTmp() {
	p := e.graphPath("")
	if p == "" {
		return
	}
	old, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "graph-*.tmp"))
	for _, f := range old {
		if st, err := os.Stat(f); err == nil && time.Since(st.ModTime()) > time.Hour {
			_ = os.Remove(f)
		}
	}
}

// graphPath is the kept file of a repository; "" when the engine has no lake directory.
func (e *Engine) graphPath(repoID string) string {
	if e.dir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(repoID))
	return filepath.Join(e.dir, "warm", "graph-"+hex.EncodeToString(sum[:8])+".bin")
}

// writeGraphFile keeps g for r's repository and snapshot, through a temporary file and a
// rename so a reader never sees half of it; it reports whether it wrote. A failure (a lake
// opened read-only, a full disk) leaves no file and costs only the next start's rebuild.
func (e *Engine) writeGraphFile(r *Repo, g *graph) bool {
	p := e.graphPath(r.Row.RepoID)
	if p == "" || len(g.oids) == 0 {
		return false
	}
	width := len(g.oids[0]) / 2
	raw := make([]byte, 0, len(g.oids)*width)
	for _, o := range g.oids {
		b, err := hex.DecodeString(o)
		if err != nil || len(b) != width || hex.EncodeToString(b) != o {
			return false // not a plain object id: nothing to keep
		}
		raw = append(raw, b...)
	}
	var buf bytes.Buffer
	buf.Grow(len(raw) + 4*len(g.first) + 64)
	buf.Write(graphFileMagic[:])
	w := func(v any) { _ = binary.Write(&buf, binary.LittleEndian, v) }
	str := func(s string) { w(uint32(len(s))); buf.WriteString(s) }
	w(uint32(graphFileVersion))
	w(int32(lake.SchemaVersion))
	str(r.Row.RepoID)
	str(r.Snapshot)
	w(uint8(width))
	w(uint32(len(g.oids)))
	buf.Write(raw)
	w(g.first)
	ids := make([]int32, 0, len(g.more))
	for id := range g.more {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	w(uint32(len(ids)))
	for _, id := range ids {
		w(id)
		w(uint32(len(g.more[id])))
		w(g.more[id])
	}
	w(crc32.ChecksumIEEE(buf.Bytes()))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return false
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "graph-*.tmp")
	if err != nil {
		return false
	}
	_, werr := tmp.Write(buf.Bytes())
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

// readGraphFile returns the kept graph of r's repository when the file is whole and was
// written for this format, lake schema, repository and snapshot; nil otherwise.
func (e *Engine) readGraphFile(r *Repo) *graph {
	p := e.graphPath(r.Row.RepoID)
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) < len(graphFileMagic)+4 {
		return nil
	}
	body, sum := b[:len(b)-4], binary.LittleEndian.Uint32(b[len(b)-4:])
	if crc32.ChecksumIEEE(body) != sum || !bytes.HasPrefix(body, graphFileMagic[:]) {
		return nil
	}
	d := &graphReader{b: body[len(graphFileMagic):]}
	if d.u32() != graphFileVersion || int32(d.u32()) != int32(lake.SchemaVersion) ||
		d.str() != r.Row.RepoID || d.str() != r.Snapshot {
		return nil
	}
	width, n := int(d.u8()), int(d.u32())
	raw := d.take(width * n)
	if d.err != nil || width == 0 || n > len(body) {
		return nil
	}
	g := &graph{ids: make(map[string]int32, n), oids: make([]string, n), first: make([]int32, n), more: map[int32][]int32{}}
	for i := range n {
		o := hex.EncodeToString(raw[i*width : (i+1)*width])
		g.oids[i] = o
		g.ids[o] = int32(i)
	}
	valid := func(id int32) bool { return id >= -1 && int(id) < n }
	for i := range g.first {
		g.first[i] = int32(d.u32())
		if !valid(g.first[i]) {
			return nil
		}
	}
	for m := d.u32(); m > 0 && d.err == nil; m-- {
		id := int32(d.u32())
		k := int(d.u32())
		if !valid(id) || id < 0 || k > n {
			return nil
		}
		for ; k > 0 && d.err == nil; k-- {
			p := int32(d.u32())
			if !valid(p) {
				return nil
			}
			g.more[id] = append(g.more[id], p)
		}
	}
	if d.err != nil || len(d.b) != 0 {
		return nil
	}
	return g
}

// graphReader reads the fields of a graph file in order; the first read past the end sets err
// and every later read returns zero.
type graphReader struct {
	b   []byte
	err error
}

func (d *graphReader) take(n int) []byte {
	if d.err != nil || n < 0 || n > len(d.b) {
		d.err = errors.New("short")
		return nil
	}
	out := d.b[:n]
	d.b = d.b[n:]
	return out
}

func (d *graphReader) u8() uint8 {
	if b := d.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (d *graphReader) u32() uint32 {
	if b := d.take(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

func (d *graphReader) str() string {
	return string(d.take(int(d.u32())))
}
