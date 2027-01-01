package query

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/perf"
)

// headUses is, for one root tree, the files of each Use of each name, as indexes into
// blobs, and the lake files that hold the tree's rows. It never changes once built.
type headUses struct {
	tree  string
	blobs []string // the tree's blobs with rows; "" is one a later tree dropped
	by    [nUses]map[string][]int32
	// in is, for each of headTables, the blobs of the tree that each lake file holds rows of.
	// A table with no entry is read whole: an engine over several lakes, or a lake without a
	// file of it.
	in map[string]map[string][]int32
	// of and read are what the index was built from: the tree's files, and every lake file of
	// each of headTables. The next index reads what differs from them only. lake is the lake's
	// id and schema version.
	of   *headFiles
	read map[string][]string
	lake lakeVersion
}

// mostName is the longest name, in bytes, that the index holds as it is. All longer ones stand in it as longName, which is
// itself longer than any name it holds: for them it says which files use some long name, not which one.
const mostName = 1024

var longName = strings.Repeat(" ", mostName+1)

type lakeVersion struct {
	id     string
	schema int
}

// useColumns are the column that names something in the tables of a Use.
var useColumns = map[string]struct {
	use Use
	col string
}{
	lake.TableCalls:      {UseCalls, "callee"},
	lake.TableSymbolRefs: {UseRefs, "name"},
	lake.TableSymbols:    {UseSymbols, "name"},
}

// quickUses bounds the difference CarryHeadUses reads: the rows of the lake files that are new,
// and the blobs whose rows are read again from all files.
const (
	quickUsesRows  = 2 << 20
	quickUsesBlobs = 4096
)

// KeepUses takes old's head uses index, for the repository at a new state of the lake. With
// same, nothing the lake holds of it changed (Engine.SameSince), so the index holds as it is:
// it names blobs and lake files, and both are still there. Else it is what the next index
// starts from, and so is one an earlier state left when old never finished its own.
func (r *Repo) KeepUses(old *Repo, same bool) {
	if old == nil || old == r || old.Row.RepoID != r.Row.RepoID {
		return
	}
	hu := old.hu.Load()
	if hu == nil {
		r.was.Store(old.was.Load())
		return
	}
	if same && old.Version() == r.Version() {
		h := *hu
		h.read = r.e.usesFiles()
		r.hu.Store(&h)
		r.keepNear(old)
		return
	}
	r.was.Store(hu)
}

// usesFiles are the lake files of each of headTables, nil for an engine over several lakes.
func (e *Engine) usesFiles() map[string][]string {
	if len(e.others) > 0 {
		return nil
	}
	out := map[string][]string{}
	for _, t := range headTables {
		if fs := e.m.Files(t); len(fs) > 0 {
			out[t] = absPaths(e.dir, fs)
		}
	}
	return out
}

// usesDiff is how a repository's index differs from the one it starts from.
type usesDiff struct {
	h      *headUses // the index being made
	hf     *headFiles
	repos  []*Repo
	at     map[string]int32
	fresh  []string            // the blobs new to the tree: read from every file
	again  map[string][]string // by table, the blobs that had rows in a file that is gone
	held   map[string][]string // by table, the lake files still there that hold rows of again
	added  map[string][]string // by table, the lake files the index before did not know
	nAgain int                 // the blobs of again that have to be looked up in held
	nRows  int64
	owned  map[string]bool            // the tables whose map of names is not shared with the index before
	named  [nUses]map[string]struct{} // the names whose list grew
	grown  map[[2]string]struct{}     // the table and lake file whose list grew
}

// newUses starts an index of hf from nothing: every file is new to it.
func newUses(hf *headFiles, read map[string][]string, v lakeVersion) *usesDiff {
	h := &headUses{tree: hf.tree, of: hf, read: read, lake: v, in: map[string]map[string][]int32{}}
	for u := range h.by {
		h.by[u] = map[string][]int32{}
	}
	for t := range read {
		h.in[t] = map[string][]int32{}
	}
	return &usesDiff{h: h, hf: hf, at: map[string]int32{}, grown: map[[2]string]struct{}{}, added: read,
		owned: map[string]bool{lake.TableCalls: true, lake.TableSymbolRefs: true, lake.TableSymbols: true}}
}

// diffUses starts the index of hf from was: what the lake files that are gone held, and what
// the tree no longer has, is taken out, and what has to be read is listed. It is nil when was
// says nothing about this lake or most of the tree would be read again.
func (e *Engine) diffUses(was *headUses, hf *headFiles, read map[string][]string, v lakeVersion) *usesDiff {
	if was == nil || was.lake != v || read == nil || was.read == nil {
		return nil
	}
	h := &headUses{tree: hf.tree, blobs: was.blobs, by: was.by, of: hf, read: read, lake: v, in: map[string]map[string][]int32{}}
	d := &usesDiff{h: h, hf: hf, again: map[string][]string{}, held: map[string][]string{}, added: map[string][]string{}, owned: map[string]bool{},
		grown: map[[2]string]struct{}{}}
	var left []int32 // the blobs this tree does not have
	if hf.tree != was.tree {
		had := make(map[string]struct{}, len(was.of.files))
		for _, f := range was.of.files {
			had[f.OID] = struct{}{}
		}
		has := make(map[string]struct{}, len(hf.files))
		for _, f := range hf.files {
			if _, ok := has[f.OID]; ok {
				continue
			}
			has[f.OID] = struct{}{}
			if _, ok := had[f.OID]; !ok {
				d.fresh = append(d.fresh, f.OID)
			}
		}
		for i, b := range was.blobs {
			if _, ok := has[b]; b != "" && !ok {
				left = append(left, int32(i))
			}
		}
	}
	for _, t := range headTables {
		cur, ok := read[t]
		if !ok && len(was.read[t]) == 0 {
			continue
		}
		known := make(map[string]struct{}, len(was.read[t]))
		for _, f := range was.read[t] {
			known[f] = struct{}{}
		}
		for i, f := range cur {
			if _, ok := known[f]; ok {
				delete(known, f)
				continue
			}
			d.added[t] = append(d.added[t], f)
			d.nRows += e.m.Tables[t][i].Rows
		}
		// known now holds the lake files that are gone.
		drop := map[int32]struct{}{}
		for f := range known {
			for _, i := range was.in[t][f] {
				drop[i] = struct{}{}
			}
		}
		// Files put together (query.Compact) are gone, and all they held is in the new file.
		reread := maps.Clone(drop)
		for _, i := range left {
			drop[i] = struct{}{}
			delete(reread, i)
		}
		h.in[t] = make(map[string][]int32, len(was.in[t]))
		for f, is := range was.in[t] {
			if _, gone := known[f]; gone {
				continue
			}
			if slices.ContainsFunc(is, func(i int32) bool { _, ok := reread[i]; return ok }) {
				d.held[t] = append(d.held[t], f)
			}
			if len(left) > 0 {
				is = without(is, drop)
			}
			if len(is) > 0 {
				h.in[t][f] = is
			}
		}
		if !ok { // the table has no file any more: it is read whole, as a first index says it
			delete(h.in, t)
		}
		if len(d.held[t]) > 0 {
			for i := range reread {
				d.again[t] = append(d.again[t], was.blobs[i])
			}
			d.nAgain += len(reread)
		}
		if u, ok := useColumns[t]; ok && len(drop) > 0 {
			by := make(map[string][]int32, len(was.by[u.use]))
			for name, is := range was.by[u.use] {
				if is = without(is, drop); len(is) > 0 {
					by[name] = is
				}
			}
			h.by[u.use], d.owned[t] = by, true
		}
	}
	if len(d.fresh) > 256 && len(d.fresh) > len(hf.files)/2 {
		return nil
	}
	if len(left) > 0 {
		h.blobs = slices.Clone(h.blobs)
		for _, i := range left {
			h.blobs[i] = ""
		}
	}
	return d
}

// without is is less what drop holds: is itself when that is nothing.
func without(is []int32, drop map[int32]struct{}) []int32 {
	in := func(i int32) bool { _, ok := drop[i]; return ok }
	if !slices.ContainsFunc(is, in) {
		return is
	}
	out := make([]int32, 0, len(is)-1)
	for _, i := range is {
		if !in(i) {
			out = append(out, i)
		}
	}
	return out
}

// add is one row: blob has rows of table t in the lake file, one of them with name. A list or
// map shared with the index before is copied when it is first added to. A row may come twice;
// done puts that right.
func (d *usesDiff) add(t, blob, file string, name *string) {
	h := d.h
	if d.at == nil {
		d.at = make(map[string]int32, len(h.blobs))
		for i, b := range h.blobs {
			d.at[b] = int32(i)
		}
		h.blobs = slices.Clip(h.blobs)
	}
	i, ok := d.at[blob]
	if !ok {
		i = int32(len(h.blobs))
		d.at[blob] = i
		h.blobs = append(h.blobs, blob)
	}
	if in, ok := h.in[t]; ok {
		k := [2]string{t, file}
		if _, ok := d.grown[k]; !ok {
			d.grown[k] = struct{}{}
			in[file] = slices.Clip(in[file])
		}
		if is := in[file]; len(is) == 0 || is[len(is)-1] != i {
			in[file] = append(is, i)
		}
	}
	u, ok := useColumns[t]
	if !ok || name == nil {
		return
	}
	if !d.owned[t] {
		h.by[u.use], d.owned[t] = maps.Clone(h.by[u.use]), true
	}
	by := h.by[u.use]
	if _, ok := d.named[u.use][*name]; !ok {
		if d.named[u.use] == nil {
			d.named[u.use] = map[string]struct{}{}
		}
		d.named[u.use][*name] = struct{}{}
		by[*name] = slices.Clip(by[*name])
	}
	by[*name] = append(by[*name], i)
}

// done sorts the lists that grew, takes out what came twice, and gives the repositories the index.
func (d *usesDiff) done() {
	tidy := func(is []int32) []int32 { slices.Sort(is); return slices.Compact(is) }
	for k := range d.grown {
		d.h.in[k[0]][k[1]] = tidy(d.h.in[k[0]][k[1]])
	}
	for u, names := range d.named {
		for n := range names {
			d.h.by[u][n] = tidy(d.h.by[u][n])
		}
	}
	for _, r := range d.repos {
		r.hu.Store(d.h)
		r.was.Store(nil)
	}
}

// IndexHeadUses reads, for the head tree of each of repos that IndexHeads indexed, which
// of its files call each name, name it and declare it, so an answer about one symbol at the
// head reads the calls, symbol_refs and symbols of those files only. A full scan of calls for one name in
// golang/go took 338 to 375 ms and of symbol_refs 252 to 310 ms; the same scans limited to
// the head's files that use the name took 65 to 80 ms (2026-12-06). Building it for
// golang/go and tokio read 175,582 call pairs and 154,287 ref pairs in about 4.5 s. The
// symbols of one name in golang/go took 119 to 144 ms, since the table is sorted by blob
// and not by name; read from a list of 16 to 1,024 blobs they took 31 to 83 ms.
//
// A repository that has an index of an earlier state (KeepUses) starts from it.
func (e *Engine) IndexHeadUses(ctx context.Context, repos []*Repo) error {
	defer perf.Span(ctx, "heads.uses")()
	_, err := e.indexUses(ctx, repos, false)
	return err
}

// CarryHeadUses is IndexHeadUses for the repositories that have an index of an earlier state
// which differs little from this one: it reads the difference only, so it is quick enough to
// run before readers see the new state. left says how many repositories it left to IndexHeadUses.
func (e *Engine) CarryHeadUses(ctx context.Context, repos []*Repo) (left int, err error) {
	defer perf.Span(ctx, "heads.uses.carry")()
	var heads []*Repo // the ones to start from an earlier index; a first start has none and reads nothing here
	for _, r := range repos {
		if r.was.Load() == nil || r.hu.Load() != nil {
			continue
		}
		if _, err := r.Head(ctx, "commit"); err == nil { // ResolveHeads leaves a single one to it
			heads = append(heads, r)
		}
	}
	if err := e.IndexHeads(ctx, heads); err != nil {
		return len(repos), err
	}
	return e.indexUses(ctx, repos, true)
}

func (e *Engine) indexUses(ctx context.Context, repos []*Repo, quick bool) (left int, err error) {
	read, v := e.usesFiles(), lakeVersion{e.m.LakeID, e.m.SchemaVersion}
	var trees []string // in the order of repos
	byTree := map[string]*usesDiff{}
	group := map[string][]*Repo{}
	for _, r := range repos {
		hf := r.hf.Load()
		if r.hu.Load() != nil {
			continue
		}
		if hf == nil {
			left++
			continue
		}
		if group[hf.tree] = append(group[hf.tree], r); len(group[hf.tree]) == 1 {
			trees = append(trees, hf.tree)
		}
		if byTree[hf.tree] == nil {
			byTree[hf.tree] = e.diffUses(r.was.Load(), hf, read, v)
		}
	}
	var whole, more, again, fresh []string
	files, held, blobs := map[string][]string{}, map[string][]string{}, map[string][]string{}
	for _, t := range trees {
		d := byTree[t]
		if quick && (d == nil || d.nRows > quickUsesRows || len(d.fresh)+d.nAgain > quickUsesBlobs) {
			delete(byTree, t)
			left += len(group[t])
			continue
		}
		if d == nil {
			d = newUses(group[t][0].hf.Load(), read, v)
			byTree[t] = d
			whole = append(whole, t)
		} else {
			more = append(more, t)
			for table, fs := range d.added {
				files[table] = append(files[table], fs...)
			}
			fresh = append(fresh, d.fresh...)
			if d.nAgain > 0 {
				again = append(again, t)
				for table, bs := range d.again {
					blobs[table] = append(blobs[table], bs...)
					held[table] = append(held[table], d.held[table]...)
				}
			}
		}
		d.repos = group[t]
	}
	fresh = unique(fresh)
	add := func(table string) func(tree, blob, file string, name *string) {
		return func(tree, blob, file string, name *string) { byTree[tree].add(table, blob, file, name) }
	}
	for _, t := range headTables {
		if _, ok := useColumns[t]; !ok && len(read[t]) == 0 {
			continue
		}
		if err := e.scanUses(ctx, t, read[t], whole, nil, add(t)); err != nil {
			return left, err
		}
		// The lake's new files for every tree, then the files new to a tree from the whole lake,
		// then what else is known of files whose rows were partly in a lake file that is gone.
		if fs := unique(files[t]); len(fs) > 0 {
			if err := e.scanUses(ctx, t, fs, more, nil, add(t)); err != nil {
				return left, err
			}
		}
		if len(fresh) > 0 {
			if err := e.scanUses(ctx, t, read[t], more, fresh, add(t)); err != nil {
				return left, err
			}
		}
		if bs := unique(blobs[t]); len(bs) > 0 {
			if err := e.scanUses(ctx, t, unique(held[t]), again, bs, add(t)); err != nil {
				return left, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return left, err
	}
	for _, d := range byTree {
		d.done()
	}
	return left, nil
}

func unique(s []string) []string {
	slices.Sort(s)
	return slices.Compact(s)
}

// scanUses gives fn, for each of trees, the blobs with rows of table in files, the lake file of
// the rows and, for a table of a Use, each name in them (a use by its DefinedName, longName for a long one); only those of blobs when it is not nil.
// The files of a tree come from tree_files. With one tree, blobs are files of it, and tree_files is
// not read: it does not have the tree of every commit (IndexNear).
// With no files the table is read whole, as over several lakes, and the file is "".
func (e *Engine) scanUses(ctx context.Context, table string, files, trees, blobs []string, fn func(tree, blob, file string, name *string)) error {
	if len(trees) == 0 {
		return nil
	}
	from, file := table, "''"
	if len(files) > 0 {
		rel, err := relationOf(table, files, true)
		if err != nil {
			return err
		}
		from, file = rel, "x.filename"
	}
	name := "NULL::VARCHAR"
	if u, ok := useColumns[table]; ok {
		name = "x." + u.col
		if u.use != UseSymbols {
			name = DefinedName("x", u.col)
		}
		name = "CASE WHEN strlen(" + name + ") > " + strconv.Itoa(mostName) + " THEN " + duckdb.QuoteText(longName) + " ELSE " + name + " END"
	}
	args, only := []any{trees}, ""
	tf := "SELECT DISTINCT tree_oid, oid FROM tree_files WHERE tree_oid IN (SELECT unnest($1::VARCHAR[])) AND path IS NOT NULL"
	if blobs != nil {
		args = append(args, blobs)
		only = " WHERE x.blob_oid IN (SELECT unnest($2::VARCHAR[]))"
		tf += " AND oid IN (SELECT unnest($2::VARCHAR[]))"
		if len(trees) == 1 {
			tf = "SELECT list_extract($1::VARCHAR[], 1) AS tree_oid, unnest($2::VARCHAR[]) AS oid"
		}
	}
	return e.Each(ctx, `SELECT DISTINCT tf.tree_oid, x.blob_oid, `+file+`, `+name+`
FROM (`+tf+`) tf
JOIN `+from+` x ON x.blob_oid = tf.oid`+only, args, func(row []any) error {
		var n *string
		if s, ok := row[3].(string); ok {
			n = &s
		}
		f, _ := row[2].(string)
		fn(row[0].(string), row[1].(string), f, n)
		return nil
	})
}
