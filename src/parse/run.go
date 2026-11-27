package parse

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// RunOptions says what one parse run does.
type RunOptions struct {
	// Repos limits the run to the blobs of these repositories; empty means every
	// repository of the lake.
	Repos []string
	// NoSyntaxNodes leaves syntax_nodes out for this run, whatever lake.parse.syntax_nodes
	// says. The blobs still count as parsed: a later run does not add their nodes.
	NoSyntaxNodes bool
	// Workers is how many blobs are parsed at once. Default GOMAXPROCS.
	Workers int
	// Rebuild parses every Go blob again, whatever version parsed it (ahto parse
	// --rebuild): after a crash, on a lake that looks wrong, or to write the tables anew.
	Rebuild bool
	// Progress, when set, is told how many of the run's Go blobs went to the parsers so far,
	// at most every 100 ms and once at the end. It is called from one goroutine.
	Progress func(done, total int64)
}

// Stats is what a parse run did.
type Stats struct {
	Blobs        int64            `json:"blobs"`         // blobs looked at
	Parsed       int64            `json:"parsed"`        // parsed, ok or with syntax errors
	SyntaxErrors int64            `json:"syntax_errors"` // parsed with syntax errors
	Skipped      int64            `json:"skipped"`       // too big or generated
	Reparsed     int64            `json:"reparsed"`      // parsed before; the old rows were dropped
	Bytes        int64            `json:"bytes"`         // bytes parsed
	Rows         map[string]int64 `json:"rows"`          // rows written, by table
	Duration     time.Duration    `json:"duration_ns"`
	SyntaxNodes  bool             `json:"syntax_nodes"` // whether syntax_nodes was written
}

// candidatesQuery is the blobs of the lake in a language this build parses: a blob any
// file version names as one of Languages() (by its extension when go-enry gave it no
// language, as for FunC), with mode a regular file, and a blob a
// tree_files row names with a path of one of Extensions() that no file
// version has: a shallow crawl (--depth) writes no file_versions, so its snapshot is
// read from the trees of the crawled refs. A blob is generated when any path that holds
// it is (a tree_files blob has no scan, so never). version is the highest extraction
// version parse_status holds for the blob (the " v<n>" that ends parse_status.parser, 0
// when it has none), NULL when it has no row.
func candidatesQuery() string {
	var langs, exts []string
	for _, l := range Languages() {
		langs = append(langs, duckdb.QuoteText(l))
	}
	byExt := "CASE"
	for _, x := range Extensions() {
		exts = append(exts, duckdb.QuoteText(x))
		byExt += " WHEN e = " + duckdb.QuoteText(x) + " THEN " + duckdb.QuoteText(extensions[x])
	}
	byExt += " END"
	return `WITH p AS (
  SELECT blob_oid, max(coalesce(TRY_CAST(regexp_extract(parser, ' v([0-9]+)$', 1) AS BIGINT), 0)) AS version
  FROM parse_status GROUP BY blob_oid),
g AS (
  SELECT blob_oid, is_generated, language FROM (
    SELECT blob_oid, is_generated, coalesce(language, ` + byExt + `) AS language
    FROM (SELECT blob_oid, is_generated, language, lower(regexp_extract(path, '\.[^./]+$')) AS e FROM file_versions
      WHERE mode IN ('100644', '100755')))
  WHERE language IN (` + strings.Join(langs, ", ") + `)
  UNION ALL
  SELECT oid, false, ` + byExt + ` FROM (SELECT oid, lower(regexp_extract(path, '\.[^./]+$')) AS e FROM tree_files
    WHERE mode IN ('100644', '100755') AND oid NOT IN (SELECT blob_oid FROM file_versions))
  WHERE e IN (` + strings.Join(exts, ", ") + `))
SELECT v.blob_oid, any_value(b.size) AS size, bool_or(v.is_generated) AS generated, any_value(p.version) AS version,
  min(v.language) AS language
FROM g v JOIN blobs b ON b.blob_oid = v.blob_oid LEFT JOIN p ON p.blob_oid = v.blob_oid
GROUP BY v.blob_oid ORDER BY v.blob_oid`
}

type candidate struct {
	oid       git.OID
	size      int64
	generated bool
	stale     bool   // parsed by an older Version
	lang      string // the go-enry language it is parsed as
}

// job is one blob for a worker: its contents, or the status it is skipped with.
type job struct {
	oid    git.OID
	lang   string
	size   int64
	src    []byte
	status string // "" to parse
}

// Run parses the Go blobs of the lake that the seen index "parsed" does not hold, and
// those an older Version parsed (every Go blob with o.Rebuild), in a run of its own: it
// publishes the parsing tables and the seen index together, so a crash leaves the lake as
// it was. A blob parsed again loses its old rows in the same run (query.Supersede), so
// each blob keeps its latest parse alone. The lake must be open for writing. A crawl runs
// it after the derive stage; ahto parse runs it alone.
func Run(ctx context.Context, l *lake.Lake, o RunOptions) (Stats, error) {
	t0 := time.Now()
	set := l.Settings().Parse
	st := Stats{Rows: map[string]int64{}, SyntaxNodes: set.SyntaxNodes && !o.NoSyntaxNodes}
	m := l.Current()

	repos, err := repoList(m, o.Repos)
	if err != nil || len(repos) == 0 {
		return st, err
	}
	cands, err := candidates(ctx, l)
	if err != nil || len(cands) == 0 {
		st.Duration = time.Since(t0)
		return st, err
	}
	old := map[string]*lake.Seen{} // by hash format
	defer func() {
		for _, s := range old {
			_ = s.Close()
		}
	}()
	todo := cands[:0]
	for _, c := range cands {
		format := formatOf(c.oid)
		s, ok := old[format]
		if !ok {
			if name, ok := m.Seen[lake.SeenKey("parsed", format)]; ok {
				if s, err = lake.OpenSeen(l.Store().Root(), name); err != nil {
					return st, fmt.Errorf("parse: seen index %s: %w", name, err)
				}
			}
			old[format] = s
		}
		if o.Rebuild || c.stale || s == nil || !s.Has(c.oid.Bytes()) {
			todo = append(todo, c)
		}
	}
	if len(todo) == 0 {
		st.Duration = time.Since(t0)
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
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	workers := o.Workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	workers = max(1, min(workers, len(todo)/64)) // a small run writes few files
	jobs := make(chan job, 4*workers)
	ws := make([]*worker, workers)
	var wg sync.WaitGroup
	for i := range ws {
		ws[i] = newWorker(l, r, st.SyntaxNodes)
		wg.Go(func() { ws[i].run(ctx, jobs, cancel) })
	}

	readErr := feed(ctx, l, runner, repos, todo, set, jobs, o.Progress)
	close(jobs)
	wg.Wait()

	errs := []error{readErr}
	for _, w := range ws {
		errs = append(errs, w.err, w.close())
	}
	if err := errors.Join(errs...); err != nil {
		_ = r.Abort()
		return st, err
	}
	added := map[string][][]byte{}
	var reparsed []string // written now, parsed before: their old rows go
	for _, w := range ws {
		st.add(w.stats)
		for f, ids := range w.seen {
			added[f] = append(added[f], ids...)
			for _, id := range ids {
				if old[f] != nil && old[f].Has(id) {
					reparsed = append(reparsed, hex.EncodeToString(id))
				}
			}
		}
	}
	st.Reparsed = int64(len(reparsed))
	change := lake.ManifestChange{Seen: map[string]string{}}
	if change.Replace, err = query.Supersede(ctx, l, r, reparsed); err != nil {
		_ = r.Abort()
		return st, fmt.Errorf("parse: drop the old rows: %w", err)
	}
	for f, ids := range added {
		slices.SortFunc(ids, bytes.Compare)
		key := lake.SeenKey("parsed", f)
		out, err := r.Seen(key)
		if err == nil {
			err = lake.MergeSeen(l.Store().Root(), old[f], lake.SeenParsed, len(ids[0]), ids, out)
		}
		if err != nil {
			_ = r.Abort()
			return st, fmt.Errorf("parse: seen index %s: %w", key, err)
		}
		change.Seen[key] = out
	}
	if err := r.Publish(ctx, change); err != nil {
		return st, err
	}
	st.Duration = time.Since(t0)
	return st, nil
}

// repoList is the repositories to read, sorted: every live one, or those named.
func repoList(m lake.Manifest, want []string) ([]string, error) {
	var out []string
	for id, s := range m.Repos {
		if !s.Removed {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	if len(want) == 0 {
		return out, nil
	}
	for _, id := range want {
		if !slices.Contains(out, id) {
			return nil, fmt.Errorf("parse: repository %s is not in the lake", id)
		}
	}
	return want, nil
}

func candidates(ctx context.Context, l *lake.Lake) ([]candidate, error) {
	e, err := query.Open(ctx, l)
	if err != nil {
		return nil, err
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(ctx, candidatesQuery())
	if err != nil {
		return nil, fmt.Errorf("parse: list the blobs to parse: %w", err)
	}
	out := make([]candidate, 0, len(res.Rows))
	for _, row := range res.Rows {
		c := candidate{oid: git.OID(row[0].(string))}
		if v, ok := row[1].(int64); ok {
			c.size = v
		}
		c.generated, _ = row[2].(bool)
		if v, ok := row[3].(int64); ok {
			c.stale = v < Version
		}
		c.lang, _ = row[4].(string)
		out = append(out, c)
	}
	return out, nil
}

func formatOf(o git.OID) string {
	if len(o) == git.SHA256.HexLen() {
		return git.SHA256.String()
	}
	return git.SHA1.String()
}

// feed reads the blobs of todo from the mirrors, one repository after another, and sends
// them to the workers. A blob is read from the first repository that has it.
func feed(ctx context.Context, l *lake.Lake, runner *git.Runner, repos []string, todo []candidate, set lake.Parse, jobs chan<- job, progress func(done, total int64)) error {
	left := make(map[git.OID]candidate, len(todo))
	langs := make(map[git.OID]string)
	for _, c := range todo {
		left[c.oid] = c
	}
	var sent int64
	var last time.Time
	total := int64(len(todo))
	if progress != nil {
		defer func() { progress(sent, total) }()
	}
	send := func(j job) error {
		select {
		case jobs <- j:
			sent++
			if progress != nil && time.Since(last) >= 100*time.Millisecond {
				last = time.Now()
				progress(sent, total)
			}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for _, repo := range repos {
		if len(left) == 0 {
			break
		}
		dir, err := l.MirrorDir(repo)
		if err != nil {
			return err
		}
		var here []git.OID
		err = runner.AllObjects(ctx, dir, func(oi git.ObjectInfo) error {
			if oi.Type == "blob" {
				if _, ok := left[oi.OID]; ok {
					here = append(here, oi.OID)
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("parse: list the objects of %s: %w", repo, err)
		}
		sort.Slice(here, func(i, j int) bool { return here[i] < here[j] })
		var read []git.OID
		for _, id := range here {
			c := left[id]
			delete(left, id)
			switch {
			case c.size > set.MaxBytes:
				err = send(job{oid: id, lang: c.lang, size: c.size, status: lake.ParseSkippedSize})
			case c.generated && set.SkipGenerated:
				err = send(job{oid: id, lang: c.lang, size: c.size, status: lake.ParseSkippedGenerated})
			default:
				read = append(read, id)
				langs[id] = c.lang
			}
			if err != nil {
				return err
			}
		}
		if len(read) == 0 {
			continue
		}
		s, err := runner.OpenStream(ctx, dir)
		if err != nil {
			return err
		}
		err = s.Each(ctx, slices.Values(read), func(git.ObjectInfo) bool { return true }, func(oi git.ObjectInfo, b []byte) error {
			return send(job{oid: oi.OID, lang: langs[oi.OID], size: oi.Size, src: bytes.Clone(b)})
		})
		if cerr := s.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("parse: read the blobs of %s: %w", repo, err)
		}
	}
	// A blob no mirror has (a repository was removed) stays unparsed and is listed again
	// by the next run.
	return nil
}

func (st *Stats) add(o Stats) {
	st.Blobs += o.Blobs
	st.Parsed += o.Parsed
	st.SyntaxErrors += o.SyntaxErrors
	st.Skipped += o.Skipped
	st.Bytes += o.Bytes
	for t, n := range o.Rows {
		st.Rows[t] += n
	}
}

// worker parses blobs and writes their rows to files of its own.
type worker struct {
	nodes    bool
	status   *lake.TableWriter[lake.ParseStatusRow]
	symbols  *lake.TableWriter[lake.SymbolRow]
	imports  *lake.TableWriter[lake.ImportRow]
	refs     *lake.TableWriter[lake.SymbolRefRow]
	calls    *lake.TableWriter[lake.CallRow]
	comments *lake.TableWriter[lake.CommentRow]
	syntax   *lake.TableWriter[lake.SyntaxNodeRow]
	runID    string
	stats    Stats
	seen     map[string][][]byte
	err      error
}

func newWorker(l *lake.Lake, r *lake.Run, nodes bool) *worker {
	return &worker{
		nodes:    nodes,
		status:   lake.NewTableWriter[lake.ParseStatusRow](l, r, lake.TableParseStatus),
		symbols:  lake.NewTableWriter[lake.SymbolRow](l, r, lake.TableSymbols),
		imports:  lake.NewTableWriter[lake.ImportRow](l, r, lake.TableImports),
		refs:     lake.NewTableWriter[lake.SymbolRefRow](l, r, lake.TableSymbolRefs),
		calls:    lake.NewTableWriter[lake.CallRow](l, r, lake.TableCalls),
		comments: lake.NewTableWriter[lake.CommentRow](l, r, lake.TableComments),
		syntax:   lake.NewTableWriter[lake.SyntaxNodeRow](l, r, lake.TableSyntaxNodes),
		runID:    r.ID(),
		stats:    Stats{Rows: map[string]int64{}},
		seen:     map[string][][]byte{},
	}
}

func (w *worker) run(ctx context.Context, jobs <-chan job, cancel context.CancelFunc) {
	for j := range jobs {
		if w.err != nil || ctx.Err() != nil {
			continue // drain, so the feeder does not block
		}
		if w.err = w.one(j); w.err != nil {
			cancel()
		}
	}
}

func (w *worker) one(j job) error {
	blob := string(j.oid)
	row := lake.ParseStatusRow{BlobOID: blob, Language: j.lang, Parser: ParserOf(j.lang), Status: j.status, Bytes: j.size, RunID: w.runID}
	w.stats.Blobs++
	if j.status == "" {
		res := Parse(j.lang, j.src, Options{Nodes: true, Tables: true})
		row.Status, row.Errors, row.Nodes = res.Status, i32(res.Errors), int64(len(res.Nodes))
		row.DurationUS = res.Duration.Microseconds()
		if res.Error != "" {
			row.Error = lake.Ptr(res.Error)
		}
		w.stats.Parsed++
		w.stats.Bytes += int64(len(j.src))
		if res.Status == lake.ParseSyntaxError {
			w.stats.SyntaxErrors++
		}
		if err := w.write(blob, res); err != nil {
			return err
		}
	} else {
		w.stats.Skipped++
	}
	if _, err := w.status.Write(row); err != nil {
		return err
	}
	w.stats.Rows[lake.TableParseStatus]++
	f := formatOf(j.oid)
	w.seen[f] = append(w.seen[f], j.oid.Bytes())
	return nil
}

func (w *worker) write(blob string, res *Result) error {
	for i := range res.Symbols {
		res.Symbols[i].BlobOID = blob
	}
	for i := range res.Imports {
		res.Imports[i].BlobOID = blob
	}
	for i := range res.Refs {
		res.Refs[i].BlobOID = blob
	}
	for i := range res.Calls {
		res.Calls[i].BlobOID = blob
	}
	for i := range res.Comments {
		res.Comments[i].BlobOID = blob
	}
	for _, t := range []struct {
		table string
		write func() (int, error)
	}{
		{lake.TableSymbols, func() (int, error) { return w.symbols.Write(res.Symbols...) }},
		{lake.TableImports, func() (int, error) { return w.imports.Write(res.Imports...) }},
		{lake.TableSymbolRefs, func() (int, error) { return w.refs.Write(res.Refs...) }},
		{lake.TableCalls, func() (int, error) { return w.calls.Write(res.Calls...) }},
		{lake.TableComments, func() (int, error) { return w.comments.Write(res.Comments...) }},
	} {
		n, err := t.write()
		w.stats.Rows[t.table] += int64(n)
		if err != nil {
			return err
		}
	}
	if w.nodes && len(res.Nodes) > 0 {
		if err := w.syntax.WriteGroup(NodeRows(blob, res.Nodes)...); err != nil {
			return err
		}
		w.stats.Rows[lake.TableSyntaxNodes] += int64(len(res.Nodes))
	}
	return nil
}

func (w *worker) close() error {
	var errs []error
	for _, c := range []interface{ Close() error }{w.status, w.symbols, w.imports, w.refs, w.calls, w.comments, w.syntax} {
		errs = append(errs, c.Close())
	}
	return errors.Join(errs...)
}
