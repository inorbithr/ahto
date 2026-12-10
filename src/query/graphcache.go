package query

import (
	"context"
	"encoding/hex"
	"slices"
	"sync"
	"time"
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

// graphKind is the kept file of a graph; keptfile.go holds the header, checksum and atomic
// write it shares with the Rust rows.
var graphKind = keptKind{prefix: "graph", magic: [4]byte{'A', 'H', 'G', 'C'}, version: graphFileVersion}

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
	e.keptTmpOnce.Do(e.removeKeptTmp)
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

// writeGraphFile keeps g for r's repository and snapshot (writeKept); it reports whether it
// wrote.
func (e *Engine) writeGraphFile(r *Repo, g *graph) bool {
	if len(g.oids) == 0 {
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
	return e.writeKept(graphKind, r, func(w *keptWriter) {
		w.u8(uint8(width))
		w.u32(uint32(len(g.oids)))
		w.buf.Write(raw)
		w.put(g.first)
		ids := make([]int32, 0, len(g.more))
		for id := range g.more {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		w.u32(uint32(len(ids)))
		for _, id := range ids {
			w.put(id)
			w.u32(uint32(len(g.more[id])))
			w.put(g.more[id])
		}
	})
}

// readGraphFile returns the kept graph of r's repository when the file is whole and was
// written for this format, lake schema, repository and snapshot; nil otherwise.
func (e *Engine) readGraphFile(r *Repo) *graph {
	d := e.readKept(graphKind, r)
	if d == nil {
		return nil
	}
	width, n := int(d.u8()), int(d.u32())
	raw := d.take(width * n)
	if d.err != nil || width == 0 || n > len(d.b)+len(raw) {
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
