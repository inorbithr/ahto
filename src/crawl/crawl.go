package crawl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
)

// Crawl statuses, the crawl_runs.status values.
const (
	StatusPublished = "published"
	StatusUnchanged = "unchanged"
)

// Options are the settings of one crawl besides the lake's.
type Options struct {
	// Selection is what the selection flags ask for.
	Selection Selection
	// Depth limits history to N commits per ref when above zero (--depth).
	Depth int
	// As names the repository by id or display name, or AsNew; empty finds it by the
	// identity key of the URL (--as).
	As string
	// ObjectFormat is the format of a new repository whose remote is empty and so does
	// not say (--object-format). A remote that says must match it.
	ObjectFormat git.Format
	// AhtoVersion is recorded in crawl_runs.
	AhtoVersion string
	// SkipUnchanged makes an unchanged crawl write and publish nothing: no crawl_runs row,
	// no manifest, and an empty Result.RunID. A scheduled sync sets it and keeps the time
	// it checked itself, since each manifest makes a gateway open the lake again.
	SkipUnchanged bool
	// Progress, when set, is told each stage as it starts and its progress while it runs
	// (Progress). It is called on the crawl's goroutine and should return quickly.
	Progress func(Progress) `json:"-"`
}

// Result is the summary of one crawl, what `ahto crawl` prints per repository.
type Result struct {
	Input        string `json:"input"`
	Repository   string `json:"repository"`
	RepoID       string `json:"repo_id"`
	RunID        string `json:"run_id"`
	SnapshotID   string `json:"snapshot_id"`
	Status       string `json:"status"`
	RefsSelected int    `json:"refs_selected"`
	NewCommits   int64  `json:"new_commits"`
	NewTrees     int64  `json:"new_trees"`
	NewBlobs     int64  `json:"new_blobs"`
	NewTags      int64  `json:"new_tags"`
	// NewChanges and NewFileVersions are the changes and file_versions rows of the run.
	NewChanges      int64  `json:"new_changes"`
	NewFileVersions int64  `json:"new_file_versions"`
	Warning         string `json:"warning,omitempty"`
}

// crawler is the state of one crawl between Begin and Publish.
type crawler struct {
	lake    *lake.Lake
	run     *lake.Run
	git     *git.Runner
	plan    Plan
	opt     Options
	format  git.Format
	id      identity
	state   lake.RepoState
	seq     int64 // the manifest sequence this run publishes
	mirror  string
	prefix  string // refs/ahto/remote/<remote_id>/
	w       *writers
	started time.Time
	// baseline is the fetched id of the baseline ref or the baseline commit; empty
	// without a baseline.
	baseline git.OID
	// listed is the baseline tree, listed on first use (listBaseline).
	listed *baselineListing
	rep    *reporter
}

// Crawl fetches one remote into the lake, which must be open for writing, and publishes
// one manifest (atlas/rfc/0004, The crawl, step by step). A failed crawl publishes
// nothing.
func Crawl(ctx context.Context, l *lake.Lake, in Input, o Options) (res Result, err error) {
	res = Result{Input: in.Arg, Repository: in.Remote.IdentityKey}
	c := &crawler{lake: l, git: in.runner, opt: o, started: time.Now(), rep: newReporter(o.Progress, in.Arg)}
	c.rep.start(StageDiscover, 0, "listing the remote's refs")
	if c.plan, err = Discover(ctx, l.Settings(), in, o.Selection); err != nil {
		return res, err
	}
	res.Warning, res.RefsSelected = c.plan.Warning, len(c.plan.Selected.Refs)
	nsel := int64(len(c.plan.Selected.Refs) + len(c.plan.Selected.Commits))
	c.rep.tick(nsel, nsel, refList(c.plan.Selected), true)
	if c.format, err = objectFormat(c.plan.Advertised.Format, o.ObjectFormat); err != nil {
		return res, fmt.Errorf("crawl: %s: %w", in.Arg, err)
	}
	cat, err := LoadCatalog(l)
	if err != nil {
		return res, err
	}
	if c.run, err = l.Begin(ctx); err != nil {
		return res, err
	}
	c.w = newWriters(l, c.run)
	defer func() {
		if err != nil {
			c.w.abort()
			_ = c.run.Abort()
		}
	}()
	res.RunID = c.run.ID()
	n := in.Remote
	remote := lake.RemoteRow{URL: n.FetchURL, Scheme: n.Scheme, Host: n.Host, Path: n.Path}
	if c.id, err = cat.resolve(n.IdentityKey, remote, c.format.String(), o.As, c.run.ID()); err != nil {
		return res, fmt.Errorf("crawl: %s: %w", in.Arg, err)
	}
	res.RepoID = c.id.repo.RepoID
	m := l.Current()
	c.seq, c.state = m.Seq+1, m.Repos[c.id.repo.RepoID]
	if c.mirror, err = l.MirrorDir(c.id.repo.RepoID); err != nil {
		return res, err
	}
	if c.mirror, err = filepath.Abs(c.mirror); err != nil {
		return res, err
	}
	c.prefix = "refs/ahto/remote/" + c.id.remote.RemoteID + "/"

	// Step 4: the same refs as last time, all complete, is an unchanged crawl.
	pre := makeSnapshot(c.plan.Advertised, c.format, c.plan.Selected, nil)
	tips := c.tips(nil)
	if o.Depth == 0 && pre.id == c.state.LastSnapshot && subset(tips, c.state.CompleteTips) && c.state.Diffed && !git.IsShallow(c.mirror) {
		res.SnapshotID, res.Status = pre.id, StatusUnchanged
		c.rep.start(StageWrite, 0, "unchanged since the last crawl")
		// A mirror made before HEAD was set still gets it (issue 1122).
		c.pointHead(ctx, nil)
		// An unchanged crawl still repairs a detached snapshot that has no target (issue 758).
		repair, err := c.writeSnapshot(pre)
		if err != nil {
			return res, err
		}
		return c.unchanged(ctx, res, repair)
	}

	// Step 5: fetch the selected refs and keep their tips.
	c.rep.newest = c.headOID()
	fetched, updates, err := c.fetch(ctx)
	if err != nil {
		return res, err
	}
	tips = c.tips(fetched)
	c.baseline = c.baselineOID(fetched)
	c.rep.start(StageKeep, 0, fmt.Sprintf("%d tips", len(tips)))
	if err := c.git.Keep(ctx, c.mirror, tips); err != nil {
		return res, err
	}
	c.pointHead(ctx, fetched)
	// The commit-graph makes git blame of the mirror fast. It is not needed to sync, so a
	// failure to write it is not one.
	_ = c.git.WriteCommitGraph(ctx, c.mirror)
	snap := makeSnapshot(c.plan.Advertised, c.format, c.plan.Selected, fetched)
	res.SnapshotID, res.Status = snap.id, StatusPublished

	// Steps 6 to 8: list, read and write the new objects.
	n2, seen, err := c.ingest(ctx, tips)
	if err != nil {
		return res, err
	}
	defer seen.close()
	res.NewCommits, res.NewTrees, res.NewBlobs, res.NewTags = n2.commits, n2.trees, n2.blobs, n2.tags
	res.NewChanges, res.NewFileVersions = n2.changes, n2.fileVersions

	c.rep.start(StageWrite, 0, "snapshot, ref updates and run")
	repair, err := c.writeSnapshot(snap)
	if err != nil {
		return res, err
	}
	if _, err := c.w.refUpdates.Write(c.refUpdateRows(updates)...); err != nil {
		return res, err
	}
	st := lake.RepoState{LastSnapshot: snap.id, CompleteTips: c.state.CompleteTips, Diffed: c.state.Diffed}
	if o.Depth == 0 {
		// A whole-history run diffed every commit it listed, and ingest lists them all when
		// the lake was not diffed yet.
		st.CompleteTips, st.Diffed = union(c.state.CompleteTips, tips), true
	}
	// Step 4 cannot know a shallow crawl unchanged: a shallow tip is never complete, and
	// another depth brings commits with the same refs. Its result can: no row, no seen id
	// and the same state.
	if c.w.empty() && len(seen.added) == 0 && !c.id.newRemote && reflect.DeepEqual(st, c.state) {
		return c.unchanged(ctx, res, nil)
	}
	if err := c.writeRun(res, n2); err != nil {
		return res, err
	}

	// Steps 10 and 11: merge the seen indexes and publish.
	change := lake.ManifestChange{Seen: map[string]string{}, Replace: repair}
	if err := seen.merge(c.run, change.Seen); err != nil {
		return res, err
	}
	change.Repos = map[string]lake.RepoState{c.id.repo.RepoID: st}
	return res, c.publish(ctx, change)
}

// unchanged ends a crawl that found nothing new: it publishes the run alone, with the
// tables a repair replaces, or nothing at all when Options.SkipUnchanged is set and there is
// no repair.
func (c *crawler) unchanged(ctx context.Context, res Result, repair []string) (Result, error) {
	res.Status = StatusUnchanged
	if c.opt.SkipUnchanged && len(repair) == 0 {
		c.w.abort()
		res.RunID = ""
		return res, c.run.Abort()
	}
	if err := c.writeRun(res, &counts{}); err != nil {
		return res, err
	}
	return res, c.publish(ctx, lake.ManifestChange{Replace: repair})
}

// pointHead sets the mirror's HEAD to the baseline commit (the default branch's tip), which
// the mirror holds: a fetch or an earlier crawl kept it. Without a baseline it leaves HEAD
// as it is. A failure is not one of the crawl: HEAD is for tools that read the mirror.
func (c *crawler) pointHead(ctx context.Context, fetched map[string]git.LocalRef) {
	o := c.baselineOID(fetched)
	if o == "" {
		return
	}
	_ = c.git.SetHead(ctx, c.mirror, o)
}

// objectFormat is the format of the crawl: the remote's, else --object-format, else sha1.
func objectFormat(advertised, flag git.Format) (git.Format, error) {
	switch {
	case advertised == git.FormatUnknown && flag == git.FormatUnknown:
		return git.SHA1, nil
	case advertised == git.FormatUnknown:
		return flag, nil
	case flag != git.FormatUnknown && flag != advertised:
		return 0, fmt.Errorf("--object-format %s, but the remote uses %s", flag, advertised)
	}
	return advertised, nil
}

// tips are the selected tips: the fetched (or, before the fetch, advertised) id of every
// selected ref and every selected commit, sorted and unique.
func (c *crawler) tips(fetched map[string]git.LocalRef) []git.OID {
	var out []git.OID
	for _, r := range c.plan.Selected.Refs {
		if lr, ok := fetched[r.Name]; ok {
			out = append(out, lr.OID)
		} else {
			out = append(out, r.OID)
		}
	}
	out = append(out, c.plan.Selected.Commits...)
	slices.Sort(out)
	return slices.Compact(out)
}

// headOID is the commit the remote's HEAD is at, "" when it was not selected: what query.Repo.Head answers
// once it is crawled, which the baseline need not be.
func (c *crawler) headOID() git.OID {
	a, sel := c.plan.Advertised, c.plan.Selected
	switch a.Head {
	case git.HeadNormal:
		if i := slices.IndexFunc(sel.Refs, func(r git.AdvertisedRef) bool { return r.Name == a.HeadTarget }); i >= 0 {
			return sel.Refs[i].OID
		}
	case git.HeadDetached:
		if slices.Contains(sel.Commits, a.HeadOID) {
			return a.HeadOID
		}
	}
	return ""
}

// baselineOID is the fetched id of the baseline ref, the baseline commit of a detached
// HEAD, or "" without a baseline.
func (c *crawler) baselineOID(fetched map[string]git.LocalRef) git.OID {
	b := c.plan.Selected.Baseline
	if lr, ok := fetched[b]; ok {
		return lr.OID
	}
	if r, ok := c.plan.Advertised.Ref(b); ok {
		return r.OID
	}
	if slices.Contains(c.plan.Selected.Commits, git.OID(b)) {
		return git.OID(b)
	}
	return ""
}

func subset(ids []git.OID, of []string) bool {
	for _, id := range ids {
		if !slices.Contains(of, string(id)) {
			return false
		}
	}
	return true
}

func union(old []string, add []git.OID) []string {
	out := slices.Clone(old)
	for _, id := range add {
		out = append(out, string(id))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// local is the mirror ref a remote ref is fetched into.
func (c *crawler) local(name string) string { return c.prefix + name }

// commitRef is the mirror ref a commit selected by id is fetched into.
func (c *crawler) commitRef(o git.OID) string { return c.prefix + "commits/" + string(o) }

// refChange is one selected ref before and after the fetch, by remote name.
type refChange struct {
	name     string
	old, new git.LocalRef
}

// fetch fetches the selected refs and commits into the mirror, drops the mirror refs of
// refs no longer selected and returns the fetched refs by remote name and the changes.
func (c *crawler) fetch(ctx context.Context) (map[string]git.LocalRef, []refChange, error) {
	r, url, depth := c.git, c.plan.Remote.FetchURL, c.opt.Depth
	c.rep.start(StageFetch, 0, fmt.Sprintf("fetching the %d selected into the mirror", len(c.plan.Selected.Refs)+len(c.plan.Selected.Commits)))
	ctx = git.WithProgress(ctx, c.rep.fetchLine())
	if err := r.InitMirror(ctx, c.mirror, c.format); err != nil {
		return nil, nil, err
	}
	before, err := r.ForEachRef(ctx, c.mirror, c.prefix)
	if err != nil {
		return nil, nil, err
	}
	var refspecs []string
	for _, ref := range c.plan.Selected.Refs {
		refspecs = append(refspecs, "+"+ref.Name+":"+c.local(ref.Name))
	}
	if len(refspecs) > 0 {
		if err := r.Fetch(ctx, c.mirror, url, refspecs, depth); err != nil {
			return nil, nil, fmt.Errorf("crawl: %s: %w", c.plan.Input, err)
		}
	}
	fallback := []string{"+refs/heads/*:" + c.local("refs/heads/*")}
	for _, id := range c.plan.Selected.Commits {
		if r.HasCommit(ctx, c.mirror, id) && !git.IsShallow(c.mirror) {
			if err := r.UpdateRefs(ctx, c.mirror, []git.RefUpdate{{Name: c.commitRef(id), New: id}}); err != nil {
				return nil, nil, err
			}
			continue
		}
		if err := r.FetchCommit(ctx, c.mirror, url, id, c.commitRef(id), fallback, depth); err != nil {
			return nil, nil, fmt.Errorf("crawl: %s: %w", c.plan.Input, err)
		}
	}
	after, err := r.ForEachRef(ctx, c.mirror, c.prefix)
	if err != nil {
		return nil, nil, err
	}

	wanted := map[string]bool{}
	fetched := map[string]git.LocalRef{}
	byLocal := map[string]git.LocalRef{}
	for _, lr := range after {
		byLocal[lr.Name] = lr
	}
	for _, ref := range c.plan.Selected.Refs {
		lr, ok := byLocal[c.local(ref.Name)]
		if !ok {
			return nil, nil, fmt.Errorf("crawl: %s: the fetch did not bring %s", c.plan.Input, ref.Name)
		}
		fetched[ref.Name], wanted[lr.Name] = lr, true
	}
	for _, id := range c.plan.Selected.Commits {
		wanted[c.commitRef(id)] = true
	}
	var drop []git.RefUpdate
	for _, lr := range after {
		if !wanted[lr.Name] {
			drop = append(drop, git.RefUpdate{Name: lr.Name, Old: lr.OID})
		}
	}
	if err := r.UpdateRefs(ctx, c.mirror, drop); err != nil {
		return nil, nil, err
	}

	// The ref updates: every ref the mirror held for this remote before, or holds now.
	changes := map[string]*refChange{}
	at := func(name string) *refChange {
		if changes[name] == nil {
			changes[name] = &refChange{name: name}
		}
		return changes[name]
	}
	for _, lr := range before {
		if name, ok := strings.CutPrefix(lr.Name, c.prefix); ok && strings.HasPrefix(name, "refs/") {
			at(name).old = lr
		}
	}
	for name, lr := range fetched {
		at(name).new = lr
	}
	var out []refChange
	for _, ch := range changes {
		if ch.old.OID != ch.new.OID {
			out = append(out, *ch)
		}
	}
	slices.SortFunc(out, func(a, b refChange) int { return strings.Compare(a.name, b.name) })
	return fetched, out, nil
}

// refUpdateRows are the ref_updates rows of the changes (atlas/rfc/0004, Ref updates and
// force-pushes).
func (c *crawler) refUpdateRows(changes []refChange) []lake.RefUpdateRow {
	rows := make([]lake.RefUpdateRow, 0, len(changes))
	for _, ch := range changes {
		row := lake.RefUpdateRow{RunID: c.run.ID(), RepoID: c.id.repo.RepoID, Name: ch.name,
			OldOID: lake.OptString(string(ch.old.OID)), NewOID: lake.OptString(string(ch.new.OID))}
		switch {
		case ch.old.OID == "":
			row.Kind = "created"
		case ch.new.OID == "":
			row.Kind = "deleted"
		default:
			row.Kind = "forced"
			// is-ancestor peels tags; a ref at a tree or blob is never a fast-forward.
			if ok, err := c.git.IsAncestor(context.Background(), c.mirror, ch.old.OID, ch.new.OID); err == nil && ok {
				row.Kind = "fast_forward"
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// snapshot is a canonical ref list and its rows.
type snapshot struct {
	id   string
	row  lake.SnapshotRow
	refs []lake.RefRow
}

// makeSnapshot computes the snapshot of an advertisement (atlas/rfc/0004, snapshots): the
// SHA-256 of the object format, the sorted lines "name NUL target NUL peeled NUL selected
// NUL fetched" and the HEAD state. fetched is nil before the fetch, when a selected ref
// counts as fetched at its advertised id.
func makeSnapshot(a git.Advertisement, f git.Format, sel Selected, fetched map[string]git.LocalRef) snapshot {
	selected := map[string]bool{}
	for _, r := range sel.Refs {
		selected[r.Name] = true
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "format\x00%s\n", f)
	var refs []lake.RefRow
	for _, r := range a.Refs { // sorted by name
		row := lake.RefRow{TargetOID: string(r.OID), PeeledOID: lake.OptString(string(r.Peeled)), Selected: selected[r.Name]}
		row.Name, row.NameRaw = lake.Text([]byte(r.Name))
		got := ""
		if row.Selected {
			got = string(r.OID)
			if lr, ok := fetched[r.Name]; ok {
				got = string(lr.OID)
				row.TargetType = lake.OptString(lr.Type)
			}
			row.FetchedOID = lake.OptString(got)
		}
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\n", r.Name, r.OID, r.Peeled, strconv.FormatBool(row.Selected), got)
		refs = append(refs, row)
	}
	_, _ = fmt.Fprintf(h, "HEAD\x00%s\x00%s\x00%s\n", a.Head, a.HeadTarget, a.HeadOID)
	id := hex.EncodeToString(h.Sum(nil))
	for i := range refs {
		refs[i].SnapshotID = id
	}
	return snapshot{id: id, refs: refs, row: lake.SnapshotRow{
		SnapshotID: id, ObjectFormat: f.String(), HeadState: a.Head.String(),
		HeadTarget: lake.OptString(a.HeadValue()), RefCount: lake.Int32(int64(len(a.Refs))),
	}}
}

// snapshotRows are the lake's snapshot rows, with the target of a detached HEAD filled in
// on the row of s when the lake has it as NULL: a crawl before issue 731 stored NULL there,
// and the snapshot id (which hashes the HEAD state, not that column) did not change, so the
// row is not written again. stale says it was. found says the lake has the snapshot.
func (c *crawler) snapshotRows(s snapshot) (rows []lake.SnapshotRow, found, stale bool, err error) {
	if rows, err = lake.ReadTable[lake.SnapshotRow](c.lake, lake.TableSnapshots); err != nil {
		return nil, false, false, err
	}
	for i := range rows {
		r := &rows[i]
		if r.SnapshotID != s.id {
			continue
		}
		found = true
		if r.HeadState == git.HeadDetached.String() && r.HeadTarget == nil && s.row.HeadTarget != nil {
			r.HeadTarget, stale = s.row.HeadTarget, true
		}
	}
	return rows, found, stale, nil
}

// writeSnapshot writes the snapshot and its refs unless the lake has the snapshot. When
// the lake has it with a NULL target for a detached HEAD, it rewrites the snapshots table
// with the target filled in and returns the tables the publish must replace.
func (c *crawler) writeSnapshot(s snapshot) (replace []string, err error) {
	rows, found, stale, err := c.snapshotRows(s)
	if err != nil {
		return nil, err
	}
	switch {
	case stale:
		_, err = c.w.snapshots.Write(rows...)
		return []string{lake.TableSnapshots}, err
	case found:
		return nil, nil
	}
	if _, err := c.w.snapshots.Write(s.row); err != nil {
		return nil, err
	}
	_, err = c.w.refs.Write(s.refs...)
	return nil, err
}

// selectionDoc is crawl_runs.selection.
type selectionDoc struct {
	Branches    []string  `json:"branches,omitempty"`
	Tags        []string  `json:"tags,omitempty"`
	Refs        []string  `json:"refs,omitempty"`
	Commits     []git.OID `json:"commits,omitempty"`
	AllBranches bool      `json:"all_branches,omitempty"`
	Baseline    string    `json:"baseline,omitempty"`
}

// ParseSelection reads crawl_runs.selection back, so a later crawl can ask for what an
// earlier run asked for. An empty string is the default selection.
func ParseSelection(doc string) (Selection, error) {
	var d selectionDoc
	if doc == "" {
		return Selection(d), nil
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		return Selection{}, fmt.Errorf("crawl_runs.selection: %w", err)
	}
	return Selection(d), nil
}

// writeRun writes the crawl_runs row and, for a new repository or remote, its identity
// rows.
func (c *crawler) writeRun(res Result, n *counts) error {
	s := c.opt.Selection
	sel, err := json.Marshal(selectionDoc(s))
	if err != nil {
		return err
	}
	if c.id.newRepo {
		c.id.repo.RowSeq = c.seq
		if _, err := c.w.repositories.Write(c.id.repo); err != nil {
			return err
		}
	}
	if c.id.newRemote {
		if _, err := c.w.remotes.Write(c.id.remote); err != nil {
			return err
		}
	}
	_, err = c.w.crawlRuns.Write(lake.CrawlRunRow{
		RunID: c.run.ID(), RepoID: c.id.repo.RepoID, RemoteID: c.id.remote.RemoteID,
		StartedTS: c.started.UnixMicro(), FinishedTS: time.Now().UnixMicro(),
		Status: res.Status, SnapshotID: res.SnapshotID, Selection: string(sel),
		Depth: lake.Int32(int64(c.opt.Depth)), Fsck: c.lake.Settings().Git.Fsck, AhtoVersion: c.opt.AhtoVersion,
		GitVersion: c.plan.Git.String(), SchemaVersion: lake.SchemaVersion, ManifestSeq: c.seq,
		NewCommits: n.commits, NewTrees: n.trees, NewBlobs: n.blobs, NewTags: n.tags,
	})
	return err
}

// publish closes the table files and publishes the run.
func (c *crawler) publish(ctx context.Context, change lake.ManifestChange) error {
	c.rep.start(StagePublish, 0, fmt.Sprintf("manifest %d", c.seq))
	if err := c.w.close(); err != nil {
		return err
	}
	if err := c.run.Publish(ctx, change); err != nil {
		return err
	}
	if got := c.lake.Current().Seq; got != c.seq {
		return errors.New("crawl: the lake published an unexpected manifest sequence")
	}
	return nil
}
