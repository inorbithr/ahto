// Package derive is the derive stage of a crawl (atlas/rfc/0007, F-b): it runs the on_blob
// functions of the lake's functions folder over the blobs they have not run over, and
// writes what they return to their derived tables, fn_<name>, which query shows as views
// next to the lake's own tables.
package derive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-enry/go-enry/v2"
	pq "github.com/parquet-go/parquet-go"
	"github.com/rs/zerolog"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	"github.com/inorbithr/ahto/src/adapters/parquet"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/function/guest"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// Stats is what a Run did, by derived table.
type Stats struct {
	// Functions is how many on_blob functions the run loaded.
	Functions int
	// Ran is the blobs each function ran over; Failed the blobs of the batches it failed.
	Ran, Failed map[string]int64
	// Rows is the rows each function wrote.
	Rows map[string]int64
	// Restarted is the tables started over because their function has a new version.
	Restarted []string
	Duration  time.Duration
}

// The input columns a derive run can give an on_blob function, and their types.
var inputs = map[string]guest.ColumnType{
	"blob_oid": guest.Varchar, "path": guest.Varchar, "language": guest.Varchar, "size": guest.Int64,
}

// flushBytes and flushBlobs bound the blobs held in memory between batches.
const (
	flushBytes = 64 << 20
	flushBlobs = 4096
)

// Run runs the on_blob functions of the functions folder over the lake's blobs that
// match them and that they have not run over, in a run of its own: the derived tables and
// their seen indexes ("fn_<name>-sha1") publish together. A function with a new version
// starts its table over, as does a new input or output in its manifest. A function that fails on a batch has its error logged and its
// blobs left for the next run; the others go on.
func Run(ctx context.Context, l *lake.Lake, logger zerolog.Logger, progress func(done, total int64)) (st Stats, _ error) {
	t0 := time.Now()
	st = Stats{Ran: map[string]int64{}, Failed: map[string]int64{}, Rows: map[string]int64{}}
	defer func() { st.Duration = time.Since(t0) }()

	reader := &blobs{}
	rt, err := function.New(function.Options{Blobs: reader})
	if err != nil {
		return st, err
	}
	defer func() { _ = rt.Close(context.WithoutCancel(ctx)) }()
	fns, err := load(ctx, rt, function.Dir(l.Dir()), logger)
	defer func() {
		for _, f := range fns {
			_ = f.fn.Close(context.WithoutCancel(ctx))
		}
	}()
	if err != nil || len(fns) == 0 {
		return st, err
	}
	st.Functions = len(fns)
	m := l.Current()
	repos := m.LiveRepos()
	if len(repos) == 0 {
		return st, nil
	}
	cands, err := candidates(ctx, l, slices.ContainsFunc(fns, func(f *fn) bool { return len(f.fn.Manifest.Input.Match.Paths) > 0 }))
	if err != nil {
		return st, err
	}

	// What each function has to do: the matching blobs its seen index does not hold.
	want := map[git.OID]*candidate{}
	for _, f := range fns {
		if err := f.plan(l, m, cands, want); err != nil {
			return st, err
		}
		if f.restart {
			st.Restarted = append(st.Restarted, f.table)
		}
	}
	if len(want) == 0 && len(st.Restarted) == 0 {
		return st, nil
	}

	runner, err := git.NewRunner(l.Settings().Git, git.Target{})
	if err != nil {
		return st, err
	}
	r, err := l.Begin(ctx)
	if err != nil {
		return st, err
	}
	fail := func(err error) (Stats, error) {
		for _, f := range fns {
			if f.w != nil {
				f.w.Abort()
			}
		}
		_ = r.Abort()
		return st, err
	}
	for _, f := range fns {
		f.w = lake.NewTableWriter[map[string]any](l, r, f.table, parquet.Schema(f.schema))
	}

	var (
		buf      []held
		heldSize int
		done     int64
		total    = int64(len(want))
	)
	flush := func() error {
		if len(buf) == 0 {
			return nil
		}
		reader.set(buf)
		for _, f := range fns {
			if err := f.run(ctx, rt, reader, buf, &st, logger); err != nil {
				return err
			}
		}
		done += int64(len(buf))
		if progress != nil {
			progress(done, total)
		}
		buf, heldSize = buf[:0], 0
		return nil
	}
	err = l.EachBlob(ctx, runner, repos, slices.Sorted(maps.Keys(want)), nil, func(oi git.ObjectInfo, b []byte) error {
		buf = append(buf, held{want[oi.OID], bytes.Clone(b)})
		if heldSize += len(b); heldSize >= flushBytes || len(buf) >= flushBlobs {
			return flush()
		}
		return nil
	})
	if err == nil {
		err = flush()
	}
	reader.set(nil)
	if err != nil {
		return fail(fmt.Errorf("derive: %w", err))
	}

	change := lake.ManifestChange{Seen: map[string]string{}, Functions: map[string]string{}}
	for _, f := range fns {
		if err := f.w.Close(); err != nil {
			return fail(fmt.Errorf("derive: write %s: %w", f.table, err))
		}
		if err := f.publish(l, r, m, &change); err != nil {
			return fail(fmt.Errorf("derive: seen index of %s: %w", f.table, err))
		}
	}
	if err := r.Publish(ctx, change); err != nil {
		return st, err
	}
	return st, nil
}

// held is one blob read for the next batch, with its bytes.
type held = struct {
	c   *candidate
	src []byte
}

// candidate is one blob a function may run over.
type candidate struct {
	oid   git.OID
	size  int64
	paths []string // sorted; only the first when no function matches by path
	lang  string   // the go-enry language, from file_versions or the first path's extension
}

// candidatesQuery lists the regular file blobs of one range of blob ids with their size,
// paths and language, in blob order: query.FileBlobsSQL has the files, file_versions the
// language and tree_files the files of the commits file_versions does not cover.
func candidatesQuery(bucket query.BlobRange, allPaths bool) string {
	paths := "[min(f.path)]"
	if allPaths {
		paths = "list(DISTINCT f.path ORDER BY f.path)"
	}
	return `WITH f AS (` + query.FileBlobsSQL(bucket, "", "") + `)
SELECT f.blob_oid, any_value(b.size), ` + paths + `, min(f.language)
FROM f JOIN blobs b ON b.blob_oid = f.blob_oid AND ` + bucket.SQL("b.blob_oid") + `
GROUP BY f.blob_oid ORDER BY f.blob_oid`
}

// candidates lists the blobs a function may run over, in blob order. It reads the lake in
// ranges of blob ids (query.Engine.BlobRanges), so the query's tables hold a part of it
// and a large lake does not run lake.limits.query_memory out.
func candidates(ctx context.Context, l *lake.Lake, allPaths bool) ([]*candidate, error) {
	e, err := query.OpenStage(ctx, l)
	if err != nil {
		return nil, err
	}
	defer func() { _ = e.Close() }()
	ranges, err := e.BlobRanges(ctx)
	if err != nil {
		return nil, fmt.Errorf("derive: list the blobs: %w", err)
	}
	return listCandidates(ctx, e, ranges, allPaths)
}

// listCandidates reads the candidates of each of the ranges, in order.
func listCandidates(ctx context.Context, e *query.Engine, ranges []query.BlobRange, allPaths bool) ([]*candidate, error) {
	var out []*candidate
	each := func(row []any) error {
		c := &candidate{oid: git.OID(row[0].(string))}
		c.size, _ = row[1].(int64)
		if ps, ok := row[2].([]any); ok {
			for _, p := range ps {
				if s, ok := p.(string); ok {
					c.paths = append(c.paths, s)
				}
			}
		}
		c.lang, _ = row[3].(string)
		if c.lang == "" && len(c.paths) > 0 {
			c.lang, _ = enry.GetLanguageByExtension(c.paths[0])
		}
		out = append(out, c)
		return nil
	}
	if err := e.EachInRanges(ctx, ranges, func(b query.BlobRange) string { return candidatesQuery(b, allPaths) }, each); err != nil {
		return nil, fmt.Errorf("derive: list the blobs: %w", err)
	}
	return out, nil
}

// fn is one loaded on_blob function and its share of a run.
type fn struct {
	fn      *function.Function
	table   string
	version string // the module's version and a hash of its input and output: either new starts the table over
	schema  *pq.Schema
	restart bool                  // a new version: the table starts over
	old     map[string]*lake.Seen // by hash format, when not restarting
	todo    map[git.OID]string    // the blobs to run over, with the path they match by
	seen    map[string][][]byte   // by hash format, the blobs that ran
	w       *lake.TableWriter[map[string]any]
}

// load loads the on_blob functions of dir that a derive run can feed; it logs and skips
// the others.
func load(ctx context.Context, rt *function.Runtime, dir string, logger zerolog.Logger) ([]*fn, error) {
	var out []*fn
	tables := map[string]bool{}
	err := rt.LoadDir(ctx, dir, func(name string, f *function.Function, err error) {
		if err != nil {
			logger.Warn().Err(err).Str("function", name).Msg("derive: function not loaded")
			return
		}
		m := f.Manifest
		why := ""
		switch {
		case m.Trigger != "on_blob":
		case !strings.HasPrefix(m.Output.Table, lake.DerivedPrefix):
			why = "its output table does not start with " + lake.DerivedPrefix
		case tables[m.Output.Table]:
			why = "another function writes " + m.Output.Table
		}
		for _, c := range m.Input.Columns {
			if t, ok := inputs[c.Name]; why == "" && (!ok || t != c.Type) {
				why = fmt.Sprintf("the derive stage has no input column %s %s (it has blob_oid, path, language varchar and size int64)", c.Name, c.Type)
			}
		}
		if m.Trigger != "on_blob" || why != "" {
			if why != "" {
				logger.Warn().Str("function", name).Msg("derive: function skipped: " + why)
			}
			_ = f.Close(ctx)
			return
		}
		io, err := json.Marshal([]any{m.Input, m.Output})
		if err != nil {
			logger.Warn().Err(err).Str("function", name).Msg("derive: function skipped")
			_ = f.Close(ctx)
			return
		}
		sum := sha256.Sum256(io)
		tables[m.Output.Table] = true
		out = append(out, &fn{fn: f, table: m.Output.Table, schema: schemaOf(m.Output.Columns),
			version: f.Version + " io:" + hex.EncodeToString(sum[:8])})
	})
	return out, err
}

// schemaOf is the Parquet schema of a derived table: every column optional.
func schemaOf(cs function.Columns) *pq.Schema {
	g := pq.Group{}
	for _, c := range cs {
		var n pq.Node
		switch c.Type {
		case guest.Int32:
			n = pq.Int(32)
		case guest.Int64:
			n = pq.Int(64)
		case guest.Uint64:
			n = pq.Uint(64)
		case guest.Float64:
			n = pq.Leaf(pq.DoubleType)
		case guest.Boolean:
			n = pq.Leaf(pq.BooleanType)
		case guest.Blob:
			n = pq.Leaf(pq.ByteArrayType)
		default:
			n = pq.String()
		}
		g[c.Name] = pq.Optional(n)
	}
	return pq.NewSchema("fn", g)
}

// plan picks the candidates f runs over and adds them to want.
func (f *fn) plan(l *lake.Lake, m lake.Manifest, cands []*candidate, want map[git.OID]*candidate) error {
	f.restart = m.Functions[f.table] != f.version
	f.old, f.todo, f.seen = map[string]*lake.Seen{}, map[git.OID]string{}, map[string][][]byte{}
	match := f.fn.Manifest.Input.Match
	for _, c := range cands {
		format := c.oid.Format().String()
		if !f.restart {
			s, ok := f.old[format]
			if !ok {
				if name, ok := m.Seen[lake.SeenKey(f.table, format)]; ok {
					var err error
					if s, err = lake.OpenSeen(l.Store().Root(), name); err != nil {
						return fmt.Errorf("derive: seen index %s: %w", name, err)
					}
				}
				f.old[format] = s
			}
			if s != nil && s.Has(c.oid.Bytes()) {
				continue
			}
		}
		for _, p := range c.paths {
			if match.Matches(p, c.lang, c.size) {
				f.todo[c.oid] = p
				want[c.oid] = c
				break
			}
		}
	}
	return nil
}

// run runs f over the blobs of batch it has to do, in batches of its batch_rows, and
// writes its rows.
func (f *fn) run(ctx context.Context, rt *function.Runtime, reader *blobs, batch []held, st *Stats, logger zerolog.Logger) error {
	var mine []held
	for _, h := range batch {
		if _, ok := f.todo[h.c.oid]; ok {
			mine = append(mine, h)
		}
	}
	m := f.fn.Manifest
	step := max(1, m.Limits.BatchRows)
	for start := 0; start < len(mine); start += step {
		chunk := mine[start:min(start+step, len(mine))]
		in, err := function.BatchToIPC(f.input(chunk))
		if err != nil {
			return err
		}
		reader.missed()
		resp, err := rt.Run(ctx, f.fn, &functionv1.RunRequest{Input: in})
		if err != nil {
			return fmt.Errorf("run %s: %w", m.Name, err)
		}
		if e := resp.GetError(); e != nil {
			logger.Warn().Str("function", m.Name).Str("code", e.GetCode()).Msg("derive: function failed: " + e.GetMessage())
			st.Failed[f.table] += int64(len(chunk))
			continue
		}
		out, err := function.IPCToBatch(resp.GetOutput())
		if err != nil {
			return fmt.Errorf("the output of %s: %w", m.Name, err)
		}
		rows := mapRows(out)
		if _, err := f.w.Write(rows...); err != nil {
			return fmt.Errorf("write %s: %w", f.table, err)
		}
		st.Ran[f.table] += int64(len(chunk))
		st.Rows[f.table] += int64(len(rows))
		// A blob the function could not read may answer otherwise next time.
		if !reader.missed() {
			for _, h := range chunk {
				format := h.c.oid.Format().String()
				f.seen[format] = append(f.seen[format], h.c.oid.Bytes())
			}
		}
	}
	return nil
}

// input is the input batch of the blobs of chunk, with the columns f asks for.
func (f *fn) input(chunk []held) *functionv1.Batch {
	b := &functionv1.Batch{Rows: int64(len(chunk))}
	for _, c := range f.fn.Manifest.Input.Columns {
		col := &functionv1.Column{Name: c.Name, Type: functionv1.ColumnType(c.Type)}
		for _, h := range chunk {
			switch c.Name {
			case "blob_oid":
				col.Strings = append(col.Strings, h.c.oid.String())
			case "path":
				col.Strings = append(col.Strings, f.todo[h.c.oid])
			case "language":
				col.Strings = append(col.Strings, h.c.lang)
			case "size":
				col.Ints = append(col.Ints, h.c.size)
			}
		}
		b.Columns = append(b.Columns, col)
	}
	return b
}

// mapRows is the rows of a batch as maps by column name, a null as nil and every other
// value as a pointer: parquet-go writes the zero value of an optional column as a null.
func mapRows(b *functionv1.Batch) []map[string]any {
	rows := make([]map[string]any, b.GetRows())
	for i := range rows {
		rows[i] = make(map[string]any, len(b.GetColumns()))
	}
	for _, c := range b.GetColumns() {
		for i := range rows {
			var v any
			switch {
			case i < len(c.GetNulls()) && c.GetNulls()[i]:
			case c.GetType() == functionv1.ColumnType(guest.Int32):
				v = new(int32(c.GetInts()[i]))
			case c.GetType() == functionv1.ColumnType(guest.Int64):
				v = new(c.GetInts()[i])
			case c.GetType() == functionv1.ColumnType(guest.Uint64):
				v = new(c.GetUints()[i])
			case c.GetType() == functionv1.ColumnType(guest.Float64):
				v = new(c.GetFloats()[i])
			case c.GetType() == functionv1.ColumnType(guest.Boolean):
				v = new(c.GetBools()[i])
			case c.GetType() == functionv1.ColumnType(guest.Blob):
				v = new(c.GetBlobs()[i])
			default:
				v = new(c.GetStrings()[i])
			}
			rows[i][c.GetName()] = v
		}
	}
	return rows
}

// publish adds f's seen indexes and version to change. A restarted table drops its old
// files and every old seen index of it.
func (f *fn) publish(l *lake.Lake, r *lake.Run, m lake.Manifest, change *lake.ManifestChange) error {
	defer func() {
		for _, s := range f.old {
			if s != nil {
				_ = s.Close()
			}
		}
	}()
	change.Functions[f.table] = f.version
	if f.restart {
		change.Replace = append(change.Replace, f.table)
	}
	formats := slices.Collect(maps.Keys(f.seen))
	if f.restart {
		for _, g := range []git.Format{git.SHA1, git.SHA256} {
			if _, ok := m.Seen[lake.SeenKey(f.table, g.String())]; ok && !slices.Contains(formats, g.String()) {
				formats = append(formats, g.String())
			}
		}
	}
	for _, format := range formats {
		ids := f.seen[format]
		slices.SortFunc(ids, bytes.Compare)
		key := lake.SeenKey(f.table, format)
		out, err := r.Seen(key)
		if err != nil {
			return err
		}
		g, _ := git.ParseFormat(format)
		var old *lake.Seen
		if !f.restart {
			old = f.old[format]
		}
		if err := lake.MergeSeen(l.Store().Root(), old, lake.SeenFunction, g.HexLen()/2, ids, out); err != nil {
			return err
		}
		change.Seen[key] = out
	}
	return nil
}

// blobs serves read_blob from the blobs held for the batch, and notes a read of a blob it
// does not hold.
type blobs struct {
	mu   sync.Mutex
	src  map[string][]byte
	miss bool
}

func (b *blobs) set(hs []held) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.src = make(map[string][]byte, len(hs))
	for _, h := range hs {
		b.src[h.c.oid.String()] = h.src
	}
}

// missed says whether a read missed since the last call.
func (b *blobs) missed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := b.miss
	b.miss = false
	return m
}

func (b *blobs) ReadBlob(_ context.Context, oid string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if src, ok := b.src[oid]; ok {
		return src, nil
	}
	b.miss = true
	return nil, fmt.Errorf("derive: blob %s: %w", oid, function.ErrNotFound)
}
