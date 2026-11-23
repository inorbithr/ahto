package crawl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/0x19/ahto/src/adapters/parquet"
	"github.com/0x19/ahto/src/git"
	"github.com/0x19/ahto/src/lake"
)

// binaryProbe is how many leading bytes of a blob are searched for a NUL, as Git does.
const binaryProbe = 8000

// counts are the new objects and rows of a run.
type counts struct{ commits, trees, blobs, tags, changes, fileVersions int64 }

// tableWriter writes one table of a run. A file is created on the first row, so a run
// that writes no rows of a table stages no file for it, and the writer rolls to a new
// file once one has lake.parquet.max_file_rows rows.
type tableWriter[T any] struct {
	lake  *lake.Lake
	run   *lake.Run
	table string
	w     *parquet.Writer[T]
	done  bool
}

func (t *tableWriter[T]) Write(rows ...T) (int, error) {
	limit := t.lake.Settings().Parquet.MaxFileRows
	n := 0
	for len(rows) > 0 {
		if t.w != nil && limit > 0 && t.w.Rows() >= limit {
			if err := t.w.Close(); err != nil {
				return n, fmt.Errorf("crawl: %s: %w", t.table, err)
			}
			t.w = nil
		}
		if t.w == nil {
			name, err := t.run.Table(t.table)
			if err != nil {
				return n, err
			}
			t.w, err = parquet.Create[T](t.lake.Store(), name,
				parquet.KeyValue("ahto.table", t.table),
				parquet.KeyValue("ahto.schema_version", strconv.Itoa(lake.SchemaVersion)),
				parquet.KeyValue("ahto.run_id", t.run.ID()))
			if err != nil {
				return n, fmt.Errorf("crawl: %s: %w", t.table, err)
			}
		}
		k := len(rows)
		if limit > 0 {
			k = int(min(int64(k), limit-t.w.Rows()))
		}
		m, err := t.w.Write(rows[:k]...)
		n += m
		if err != nil {
			return n, err
		}
		rows = rows[k:]
	}
	return n, nil
}

func (t *tableWriter[T]) close() error {
	if t.w == nil || t.done {
		return nil
	}
	t.done = true
	return t.w.Close()
}

func (t *tableWriter[T]) abort() {
	if t.w != nil {
		_ = t.w.Abort()
	}
}

// writers are the table writers of one run.
type writers struct {
	repositories *tableWriter[lake.RepositoryRow]
	remotes      *tableWriter[lake.RemoteRow]
	crawlRuns    *tableWriter[lake.CrawlRunRow]
	snapshots    *tableWriter[lake.SnapshotRow]
	refs         *tableWriter[lake.RefRow]
	refUpdates   *tableWriter[lake.RefUpdateRow]
	commits      *tableWriter[lake.CommitRow]
	parents      *tableWriter[lake.CommitParentRow]
	repoCommits  *tableWriter[lake.RepoCommitRow]
	tags         *tableWriter[lake.TagRow]
	trees        *tableWriter[lake.TreeRow]
	entries      *tableWriter[lake.TreeEntryRow]
	blobs        *tableWriter[lake.BlobRow]
	changes      *tableWriter[lake.ChangeRow]
	fileVersions *tableWriter[lake.FileVersionRow]
	submodules   *tableWriter[lake.SubmoduleRow]
	languages    *tableWriter[lake.LanguageRow]
	blobContents *tableWriter[lake.BlobContentRow]
	treeFiles    *tableWriter[lake.TreeFileRow]
	all          []interface {
		close() error
		abort()
	}
}

func newTable[T any](w *writers, l *lake.Lake, r *lake.Run, table string) *tableWriter[T] {
	t := &tableWriter[T]{lake: l, run: r, table: table}
	w.all = append(w.all, t)
	return t
}

func newWriters(l *lake.Lake, r *lake.Run) *writers {
	w := &writers{}
	w.repositories = newTable[lake.RepositoryRow](w, l, r, lake.TableRepositories)
	w.remotes = newTable[lake.RemoteRow](w, l, r, lake.TableRemotes)
	w.crawlRuns = newTable[lake.CrawlRunRow](w, l, r, lake.TableCrawlRuns)
	w.snapshots = newTable[lake.SnapshotRow](w, l, r, lake.TableSnapshots)
	w.refs = newTable[lake.RefRow](w, l, r, lake.TableRefs)
	w.refUpdates = newTable[lake.RefUpdateRow](w, l, r, lake.TableRefUpdates)
	w.commits = newTable[lake.CommitRow](w, l, r, lake.TableCommits)
	w.parents = newTable[lake.CommitParentRow](w, l, r, lake.TableCommitParents)
	w.repoCommits = newTable[lake.RepoCommitRow](w, l, r, lake.TableRepoCommits)
	w.tags = newTable[lake.TagRow](w, l, r, lake.TableTags)
	w.trees = newTable[lake.TreeRow](w, l, r, lake.TableTrees)
	w.entries = newTable[lake.TreeEntryRow](w, l, r, lake.TableTreeEntries)
	w.blobs = newTable[lake.BlobRow](w, l, r, lake.TableBlobs)
	w.changes = newTable[lake.ChangeRow](w, l, r, lake.TableChanges)
	w.fileVersions = newTable[lake.FileVersionRow](w, l, r, lake.TableFileVersions)
	w.submodules = newTable[lake.SubmoduleRow](w, l, r, lake.TableSubmodules)
	w.languages = newTable[lake.LanguageRow](w, l, r, lake.TableLanguages)
	w.blobContents = newTable[lake.BlobContentRow](w, l, r, lake.TableBlobContents)
	w.treeFiles = newTable[lake.TreeFileRow](w, l, r, lake.TableTreeFiles)
	return w
}

func (w *writers) close() error {
	var errs []error
	for _, t := range w.all {
		errs = append(errs, t.close())
	}
	return errors.Join(errs...)
}

func (w *writers) abort() {
	for _, t := range w.all {
		t.abort()
	}
}

// seenSet is the lake's seen indexes of one object format and the ids a run adds.
type seenSet struct {
	root    *lake.Lake
	format  git.Format
	old     map[string]*lake.Seen
	added   map[string][][]byte
	hashLen int
}

func seenKey(typ string, f git.Format) string { return lake.SeenKey(typ, f.String()) }

func openSeen(l *lake.Lake, f git.Format) (*seenSet, error) {
	s := &seenSet{root: l, format: f, old: map[string]*lake.Seen{}, added: map[string][][]byte{}, hashLen: f.HexLen() / 2}
	m := l.Current()
	for _, k := range lake.SeenKinds {
		name, ok := m.Seen[seenKey(k.Name, f)]
		if !ok {
			continue
		}
		idx, err := lake.OpenSeen(l.Store().Root(), name)
		if err != nil {
			s.close()
			return nil, fmt.Errorf("crawl: seen index %s: %w", name, err)
		}
		s.old[k.Name] = idx
	}
	return s, nil
}

// has returns the object type of the seen index that holds id, or "".
func (s *seenSet) has(id []byte) string {
	for _, k := range lake.SeenKinds[:lake.SeenObjectKinds] {
		if idx := s.old[k.Name]; idx != nil && idx.Has(id) {
			return k.Name
		}
	}
	return ""
}

// in reports whether the seen index typ held id before this run.
func (s *seenSet) in(typ string, id []byte) bool {
	idx := s.old[typ]
	return idx != nil && idx.Has(id)
}

func (s *seenSet) add(typ string, o git.OID) { s.addID(typ, o.Bytes()) }

func (s *seenSet) addID(typ string, id []byte) { s.added[typ] = append(s.added[typ], id) }

// fileVersionID is lake.FileVersionID at the set's hash length.
func (s *seenSet) fileVersionID(path []byte, blob git.OID, mode string) []byte {
	return lake.FileVersionID(path, blob.String(), mode, s.hashLen)
}

// merge stages the union of the old and added ids of every kind that grew, and records
// the staged files in seen.
func (s *seenSet) merge(r *lake.Run, seen map[string]string) error {
	for _, k := range lake.SeenKinds {
		added := s.added[k.Name]
		if len(added) == 0 {
			continue
		}
		slices.SortFunc(added, bytes.Compare)
		added = slices.CompactFunc(added, bytes.Equal)
		key := seenKey(k.Name, s.format)
		out, err := r.Seen(key)
		if err != nil {
			return err
		}
		if err := lake.MergeSeen(s.root.Store().Root(), s.old[k.Name], k.Kind, s.hashLen, added, out); err != nil {
			return fmt.Errorf("crawl: seen index %s: %w", key, err)
		}
		seen[key] = out
	}
	return nil
}

func (s *seenSet) close() {
	for _, idx := range s.old {
		_ = idx.Close()
	}
}

// ingest lists the objects the tips bring, reads the ones no seen index has in one
// cat-file pass and writes their rows (atlas/rfc/0004, steps 6 to 8). It writes a
// repo_commits row for every listed commit the repository did not have yet.
func (c *crawler) ingest(ctx context.Context, tips []git.OID) (*counts, *seenSet, error) {
	n := &counts{}
	seen, err := openSeen(c.lake, c.format)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (*counts, *seenSet, error) {
		seen.close()
		return nil, nil, err
	}

	// Step 6: list. The first complete crawl lists the whole mirror; a later one only
	// what the new tips reach and the complete tips do not.
	var listed []git.OID
	collect := func(o git.OID) error { listed = append(listed, o); return nil }
	switch {
	case len(tips) == 0:
	case len(c.state.CompleteTips) == 0:
		err = c.git.AllObjects(ctx, c.mirror, func(i git.ObjectInfo) error { return collect(i.OID) })
	default:
		exclude := make([]git.OID, 0, len(c.state.CompleteTips))
		for _, t := range c.state.CompleteTips {
			exclude = append(exclude, git.OID(t))
		}
		err = c.git.RevListObjects(ctx, c.mirror, tips, exclude, collect)
	}
	if err != nil {
		return fail(fmt.Errorf("crawl: listing objects: %w", err))
	}
	slices.Sort(listed)
	listed = slices.Compact(listed)

	// Drop what the lake has; a commit it has still belongs to this repository.
	var read, commits []git.OID
	for _, o := range listed {
		switch seen.has(o.Bytes()) {
		case "":
			read = append(read, o)
		case "commit":
			commits = append(commits, o)
		}
	}

	shallow, err := git.ShallowCommits(c.mirror)
	if err != nil {
		return fail(err)
	}
	// The commits to diff: in this run, not shallow here (a shallow commit's parents are
	// cut off), and not diffed in the lake yet. The seen ones are read again for their
	// parents only.
	var again []git.OID
	for _, o := range commits {
		if !shallow[o] && !seen.in("diffed", o.Bytes()) {
			again = append(again, o)
		}
	}

	// Step 7, pass 1: commits, trees and tags; new blobs are only noted, so pass 2 reads
	// each blob's content once for its blob row and its file versions.
	parents := map[git.OID][]git.OID{}
	var blobs []git.ObjectInfo
	if len(read)+len(again) > 0 {
		s, err := c.git.OpenStream(ctx, c.mirror)
		if err != nil {
			return fail(err)
		}
		isAgain := make(map[git.OID]bool, len(again))
		for _, o := range again {
			isAgain[o] = true
		}
		want := func(i git.ObjectInfo) bool { return i.Type != "blob" }
		got := 0
		err = s.Each(ctx, slices.Values(slices.Concat(read, again)), want, func(i git.ObjectInfo, b []byte) error {
			got++
			if isAgain[i.OID] {
				isAgain[i.OID] = false
				p, err := git.ParseCommit(b, c.format)
				if err != nil {
					return fmt.Errorf("crawl: commit %s: %w", i.OID, err)
				}
				parents[i.OID] = p.Parents
				return nil
			}
			seen.add(i.Type, i.OID)
			switch i.Type {
			case "commit":
				commits = append(commits, i.OID)
				n.commits++
				p, err := c.writeCommit(i, b)
				parents[i.OID] = p
				return err
			case "tree":
				n.trees++
				return c.writeTree(i, b)
			case "blob":
				blobs = append(blobs, i)
				return nil
			case "tag":
				n.tags++
				return c.writeTag(i, b)
			}
			return fmt.Errorf("crawl: object %s has type %q", i.OID, i.Type)
		})
		if cerr := s.Close(); err == nil {
			err = cerr
		}
		if err == nil && got != len(read)+len(again) {
			err = fmt.Errorf("listed %d objects but read %d", len(read)+len(again), got)
		}
		if err != nil {
			return fail(fmt.Errorf("crawl: reading objects: %w", err))
		}
	}

	// Changes, then pass 2: blob rows and file versions.
	var pairs []git.DiffPair
	for _, o := range commits {
		ps, ok := parents[o]
		if shallow[o] || !ok {
			continue
		}
		p := git.DiffPair{Commit: o}
		if len(ps) > 0 {
			p.Parent = ps[0]
		}
		pairs = append(pairs, p)
	}
	fv, err := c.writeChanges(ctx, pairs, seen, n)
	if err != nil {
		return fail(err)
	}
	if err := c.readBlobs(ctx, blobs, fv, seen, n); err != nil {
		return fail(err)
	}
	if err := c.writeRepoCommits(commits, shallow); err != nil {
		return fail(err)
	}
	if err := c.writeLanguages(); err != nil {
		return fail(err)
	}
	return n, seen, nil
}

// writeRepoCommits writes a repo_commits row for each commit the repository does not
// have yet, or whose shallow flag changed.
func (c *crawler) writeRepoCommits(commits []git.OID, shallow map[git.OID]bool) error {
	slices.Sort(commits)
	commits = slices.Compact(commits)
	have := map[string]bool{} // commit id -> shallow, for the repository's existing rows
	known := map[string]bool{}
	if c.state.LastSnapshot != "" {
		type row struct {
			RepoID    string `parquet:"repo_id"`
			CommitOID string `parquet:"commit_oid"`
			Shallow   bool   `parquet:"shallow"`
		}
		old, err := lake.ReadTable[row](c.lake, lake.TableRepoCommits)
		if err != nil {
			return err
		}
		for _, r := range old {
			if r.RepoID == c.id.repo.RepoID {
				known[r.CommitOID], have[r.CommitOID] = true, r.Shallow
			}
		}
	}
	rows := make([]lake.RepoCommitRow, 0, len(commits))
	for _, o := range commits {
		s := shallow[o]
		if known[string(o)] && have[string(o)] == s {
			continue
		}
		rows = append(rows, lake.RepoCommitRow{RepoID: c.id.repo.RepoID, CommitOID: string(o), FirstRun: c.run.ID(), Shallow: s})
	}
	_, err := c.w.repoCommits.Write(rows...)
	return err
}

// ident is the columns of an author, committer or tagger: the parts when the line has
// the usual shape and valid UTF-8, the raw line otherwise.
type ident struct {
	name, email *string
	raw         []byte
	ts          *int64
	tz          *int16
}

func identOf(id git.Ident) ident {
	if id.OK && utf8.ValidString(id.Name) && utf8.ValidString(id.Email) {
		return ident{name: lake.Ptr(id.Name), email: lake.Ptr(id.Email), ts: lake.Ptr(id.TS), tz: lake.Ptr(id.TZ)}
	}
	return ident{raw: bytes.Clone(id.Raw)}
}

func signature(kind string) string {
	if kind == "" {
		return "none"
	}
	return kind
}

// writeCommit writes a commit's rows and returns its parents.
func (c *crawler) writeCommit(i git.ObjectInfo, b []byte) ([]git.OID, error) {
	p, err := git.ParseCommit(b, c.format)
	if err != nil {
		return nil, fmt.Errorf("crawl: commit %s: %w", i.OID, err)
	}
	a, m := identOf(p.Author), identOf(p.Committer)
	row := lake.CommitRow{
		CommitOID: string(i.OID), TreeOID: string(p.Tree), ParentCount: clamp16(len(p.Parents)),
		AuthorName: a.name, AuthorEmail: a.email, AuthorRaw: a.raw, AuthorTS: a.ts, AuthorTZ: a.tz,
		CommitterName: m.name, CommitterEmail: m.email, CommitterRaw: m.raw, CommitterTS: m.ts, CommitterTZ: m.tz,
		Encoding: lake.OptString(p.Encoding), Signature: signature(p.Signature), HasMergetag: p.MergeTag,
		ExtraHeaders: lake.OptString(strings.Join(p.Extra, ",")), Size: clamp32(i.Size),
	}
	row.Message, row.MessageRaw = lake.Text(p.Message)
	if _, err := c.w.commits.Write(row); err != nil {
		return nil, err
	}
	parents := make([]lake.CommitParentRow, 0, len(p.Parents))
	for idx, par := range p.Parents {
		parents = append(parents, lake.CommitParentRow{CommitOID: string(i.OID), Idx: int16(idx), ParentOID: string(par)})
	}
	_, err = c.w.parents.Write(parents...)
	return p.Parents, err
}

func (c *crawler) writeTag(i git.ObjectInfo, b []byte) error {
	p, err := git.ParseTag(b, c.format)
	if err != nil {
		return fmt.Errorf("crawl: tag %s: %w", i.OID, err)
	}
	row := lake.TagRow{TagOID: string(i.OID), TargetOID: string(p.Object), TargetType: p.Type, Signature: signature(p.Signature)}
	row.Name, row.NameRaw = lake.Text(p.Name)
	row.Message, row.MessageRaw = lake.Text(p.Message)
	if p.Tagger != nil {
		t := identOf(*p.Tagger)
		row.TaggerName, row.TaggerEmail, row.TaggerRaw, row.TaggerTS, row.TaggerTZ = t.name, t.email, t.raw, t.ts, t.tz
	}
	_, err = c.w.tags.Write(row)
	return err
}

// Tree entry kinds by normalized mode.
var entryKinds = map[string]string{
	"100644": "file", "100755": "exec", "120000": "symlink", "040000": "tree", "160000": "gitlink",
}

func (c *crawler) writeTree(i git.ObjectInfo, b []byte) error {
	limits := c.lake.Settings().Limits
	flags := map[string]bool{}
	var rows []lake.TreeEntryRow
	for e, err := range git.ParseTree(b, c.format) {
		if err != nil {
			return fmt.Errorf("crawl: tree %s: %w", i.OID, err)
		}
		if len(rows) >= limits.MaxTreeEntries {
			return fmt.Errorf("crawl: tree %s has more than %d entries", i.OID, limits.MaxTreeEntries)
		}
		mode := e.Mode
		if len(mode) < 6 {
			mode = strings.Repeat("0", 6-len(mode)) + mode
		} else if mode[0] == '0' {
			flags["zeroPaddedFilemode"] = true
		}
		kind, ok := entryKinds[mode]
		if !ok {
			kind, flags["badFilemode"] = "other", true
		}
		name := e.Name
		switch {
		case len(name) == 0:
			flags["emptyName"] = true
		case string(name) == ".":
			flags["hasDot"] = true
		case string(name) == "..":
			flags["hasDotdot"] = true
		case strings.EqualFold(string(name), ".git"):
			flags["hasDotgit"] = true
		}
		if bytes.IndexByte(name, '/') >= 0 {
			flags["fullPathname"] = true
		}
		if len(name) > limits.MaxPathBytes {
			flags["largePathname"] = true
		}
		row := lake.TreeEntryRow{TreeOID: string(i.OID), Mode: mode, Kind: kind, TargetOID: string(e.OID)}
		row.Name, row.NameRaw = lake.Text(name)
		rows = append(rows, row)
	}
	var names []string
	for _, f := range fsckOrder {
		if flags[f] {
			names = append(names, f)
		}
	}
	if _, err := c.w.trees.Write(lake.TreeRow{TreeOID: string(i.OID), EntryCount: clamp32(int64(len(rows))), Size: clamp32(i.Size),
		FsckFlags: lake.OptString(strings.Join(names, ","))}); err != nil {
		return err
	}
	_, err := c.w.entries.Write(rows...)
	return err
}

// fsckOrder is the order of trees.fsck_flags, Git's fsck message names.
var fsckOrder = []string{
	"hasDot", "hasDotdot", "hasDotgit", "emptyName", "fullPathname", "zeroPaddedFilemode", "badFilemode", "largePathname",
}

// writeBlob writes a blob row. b is nil for a blob above the scan limit, which gets
// only its size. With text set, a text blob (valid UTF-8, not binary, at most
// lake.content.max_bytes) also gets its blob_contents row.
func (c *crawler) writeBlob(i git.ObjectInfo, b []byte, text bool) error {
	row := lake.BlobRow{BlobOID: string(i.OID), Size: i.Size, Scanned: b != nil}
	if b != nil {
		binary := bytes.IndexByte(b[:min(len(b), binaryProbe)], 0) >= 0
		row.IsBinary, row.UTF8Valid = lake.Ptr(binary), lake.Ptr(utf8.Valid(b))
		if !binary {
			lines := int64(bytes.Count(b, []byte{'\n'}))
			if len(b) > 0 && b[len(b)-1] != '\n' {
				lines++
			}
			row.LineCount = &lines
		}
		if oid, size, ok := git.ParseLFSPointer(b); ok {
			row.LFSOID, row.LFSSize = lake.Ptr(oid), lake.Ptr(size)
		}
	}
	if text && b != nil && !*row.IsBinary && *row.UTF8Valid && i.Size <= c.lake.Settings().Content.MaxBytes {
		if _, err := c.w.blobContents.Write(lake.BlobContentRow{BlobOID: string(i.OID), Text: string(b)}); err != nil {
			return err
		}
	}
	_, err := c.w.blobs.Write(row)
	return err
}

// clamp32 and clamp16 fit a count or size into the schema's narrower integer columns,
// saturating at the column's maximum; Git objects and counts that large are not expected.
func clamp32(n int64) int32 {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(max(n, 0))
}

func clamp16(n int) int16 {
	if n > math.MaxInt16 {
		return math.MaxInt16
	}
	return int16(max(n, 0))
}
