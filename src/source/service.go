package source

import (
	"context"
	"errors"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// Pages of ListHistory and FindFiles: the default and the largest.
const (
	defaultLimit = 50
	maxLimit     = 1000
)

// Resolve turns a rev and a path into a commit id and what the path names.
func (s *Server) Resolve(ctx context.Context, req *sourcev1.ResolveRequest) (*sourcev1.ResolveResponse, error) {
	st, release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	r, err := st.repoAt(ctx, req.GetRepo(), req.GetRev())
	if err != nil {
		return nil, err
	}
	o, err := r.Resolve(ctx, req.GetRev(), req.GetPath())
	if err != nil {
		return nil, StatusOf(err)
	}
	return &sourcev1.ResolveResponse{Repo: r.Row.RepoID, Commit: string(o.Commit), Object: o.OID, Kind: o.Kind, Mode: o.Mode, Path: o.Path, Snapshot: r.Snapshot}, nil
}

// ListRefs lists the branches and tags of the last snapshot in name order, one page at a
// time.
func (s *Server) ListRefs(ctx context.Context, req *sourcev1.ListRefsRequest) (*sourcev1.ListRefsResponse, error) {
	size, offset, err := paging.Args(req, 200, maxLimit)
	if err != nil {
		return nil, err
	}
	return cached(ctx, s, "ListRefs", req.GetRepo(), req, func(_ *state, r *query.Repo) (*sourcev1.ListRefsResponse, error) {
		refs, err := r.Refs(ctx, req.GetKind())
		if err != nil {
			return nil, err
		}
		out := &sourcev1.ListRefsResponse{Repo: r.Row.RepoID, Snapshot: r.Snapshot, TotalSize: int64(len(refs)), NextPageToken: paging.Next(req, offset, size, len(refs))}
		for _, ri := range paging.Slice(refs, offset, size) {
			out.Refs = append(out.Refs, &sourcev1.Ref{Name: ri.Name, ShortName: strings.TrimPrefix(strings.TrimPrefix(ri.Name, "refs/heads/"), "refs/tags/"),
				Kind: ri.Kind, Target: ri.Target, Commit: ri.Commit, Selected: ri.Selected})
		}
		return out, nil
	})
}

// GetTree lists a directory at a commit.
func (s *Server) GetTree(ctx context.Context, req *sourcev1.GetTreeRequest) (*sourcev1.GetTreeResponse, error) {
	return cached(ctx, s, "GetTree", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.GetTreeResponse, error) {
		return s.tree(ctx, st, r, req)
	})
}

// tree is the GetTree answer for r. The root folder of the head is kept across manifests (keptRead).
func (s *Server) tree(ctx context.Context, st *state, r *query.Repo, req *sourcev1.GetTreeRequest) (*sourcev1.GetTreeResponse, error) {
	keep, err := headCall(ctx, r, req)
	if err != nil {
		return nil, err
	}
	out, err := keptRead(ctx, s, st, r, "GetTree", req, keep, func() (*sourcev1.GetTreeResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		o, entries, err := r.Tree(ctx, commit, req.GetPath())
		if err != nil {
			return nil, err
		}
		lg, err := r.Logins(ctx)
		if err != nil {
			return nil, err
		}
		out := &sourcev1.GetTreeResponse{Commit: string(commit), Path: o.Path, Tree: o.OID, Entries: make([]*sourcev1.TreeEntry, 0, len(entries))}
		for _, e := range entries {
			out.Entries = append(out.Entries, treeEntry(e, false, lg))
		}
		return out, nil
	})
	if err != nil || !s.public.Load() {
		return out, err
	}
	out = proto.CloneOf(out)
	for _, e := range out.Entries {
		if c := e.LastChange; c != nil {
			c.Author, c.Subject = hidden(c.Author, true), hidden(c.Subject, true)
		}
	}
	return out, nil
}

// GetFile returns a file at a commit with its owners and co-changes, and with content set
// its text, whole or a range of lines. A range of lines answers the entry and the lines
// without the owners and the co-changes: they were about half of such an answer, and an
// agent reading lines asks who owns the file in a call of its own (Study 0009).
func (s *Server) GetFile(ctx context.Context, req *sourcev1.GetFileRequest) (*sourcev1.GetFileResponse, error) {
	start, end := int(req.GetStartLine()), int(req.GetEndLine())
	if start < 0 || end < 0 || (end > 0 && start > end) {
		return nil, status.Errorf(codes.InvalidArgument, "lines %d to %d are not a range; they count from 1 and 0 means the first or the last", start, end)
	}
	var match *regexp.Regexp
	if m := req.GetMatch(); m != "" {
		var err error
		if match, err = regexp.Compile(m); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "match is not a regular expression: %v", err)
		}
	}
	tr := &callTrace{method: "GetFile", start: time.Now(), file: &query.FileTimings{}}
	defer tr.log(s)
	// The blob reads below look the repository up by name: one a commit picked (repoAt) is
	// named here, or a ranged read with a commit and no repository found the entry and then
	// answered not_found for the text (the History bench, 2026-12-03).
	// A read with neither a repository nor a commit reads the one repository whose head has
	// the path (repoOf): the bench's agents left the repository out of a third of their reads.
	repo, err := s.repoOf(ctx, req.GetRepo(), req.GetCommit(), req.GetPath())
	if err != nil {
		return nil, err
	}
	if repo != req.GetRepo() {
		req = proto.CloneOf(req)
		req.Repo = repo
	}
	// A start_line past the end is refused as soon as the entry is known, before the owners and
	// the co-changes are read (issue 348): the gate reads the blob, which the text needs after.
	var data []byte
	var gate func(query.Entry) error
	if start > 0 {
		gate = func(e query.Entry) error {
			if e.Kind == "gitlink" || e.Kind == "tree" {
				return nil
			}
			t := time.Now()
			b, done, err := s.wholeFile(ctx, req.GetRepo(), git.OID(e.OID), s.reads, s.placeWait)
			tr.blob = time.Since(t)
			if err != nil {
				return err
			}
			defer done()
			if len(b) <= freeRead { // a larger one is read again below: it is not held while the entry is answered
				data = b
			}
			if _, binary, total, _ := fileText(b, start, end, nil); !binary && int32(start) > total {
				return status.Errorf(codes.InvalidArgument, "start_line %d is past the last line, %d", start, total)
			}
			return nil
		}
	}
	// A range of lines or a match asks for the text even without content: answering the
	// entry alone gave an agent nothing and no reason (an MCP retest, 2026-11-27). A match
	// answers like a range, without the owners and the co-changes.
	part := start > 0 || end > 0 || match != nil
	out, err := s.file(ctx, req, tr, gate, part)
	want := req.GetContent() || part
	if err != nil || !want || out.GetRawUrl() == "" {
		return out, err
	}
	if data == nil { // the gate read it when this call computed the answer
		t := time.Now()
		var done func()
		if data, done, err = s.wholeFile(ctx, req.GetRepo(), git.OID(out.GetEntry().GetOid()), s.reads, s.placeWait); err != nil {
			return nil, err
		}
		defer done()
		tr.blob = time.Since(t)
	}
	out = proto.CloneOf(out) // the cached answer is shared
	out.Text, out.Binary, out.TotalLines, out.NextStartLine = fileText(data, start, end, match)
	out.Truncated = out.GetNextStartLine() > 0
	if start > int(out.GetTotalLines()) && !out.GetBinary() {
		return nil, status.Errorf(codes.InvalidArgument, "start_line %d is past the last line, %d", start, out.GetTotalLines())
	}
	if !out.GetBinary() {
		out.Manifest = s.manifestCounts(ctx, req, out.GetCommit(), out.GetEntry().GetOid(), data)
	}
	return out, nil
}

// repoOf is the id of the repository a request that names none reads, else name as it is: with
// a commit id, the one repository holding that commit (repoAt); with no commit or HEAD, the
// one repository whose head has path. A path in several repositories is refused with their
// names; a path in none, or a lake with one repository, keeps name and repo's answer.
func (s *Server) repoOf(ctx context.Context, name, commit, path string) (string, error) {
	if name != "" || (commit == "" && path == "") {
		return name, nil
	}
	st, release, err := s.acquire(ctx)
	if err != nil {
		return name, nil
	}
	defer release()
	if commit != "" && commit != "HEAD" {
		if r, err := st.repoAt(ctx, name, commit); err == nil {
			return r.Row.RepoID, nil
		}
		return name, nil
	}
	if _, err := st.repo(name); err == nil || path == "" {
		return name, nil // the lake's only repository
	}
	ids, err := s.holdersOfPath(ctx, st, path)
	return oneHolder(st, name, ids, err, path+" is in")
}

// oneHolder is the one repository of ids, the holders of what (a path, a symbol), else
// name: none, or an error finding them, keeps name; several are refused with their names.
func oneHolder(st *state, name string, ids []string, err error, what string) (string, error) {
	switch {
	case isStillReading(err):
		return "", err // some repositories are cold: no one is named from part of them
	case err != nil || len(ids) == 0:
		return name, nil //nolint:nilerr // a failed lookup keeps the name; the call then answers for it
	case len(ids) == 1:
		return ids[0], nil
	}
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = st.repos[id].Row.DisplayName
	}
	return "", status.Errorf(codes.InvalidArgument, "%s %d repositories (%s); name one with repo",
		what, len(ids), strings.Join(names, ", "))
}

// keptCounts is manifestCounts' answer for one blob, with the project files its reader asked for.
type keptCounts struct {
	siblings [][2]string // name and what sibling below says of it
	counts   *sourcev1.ManifestCounts
}

// manifestCounts counts the packages a manifest pins, with the parser ListDependencies
// uses; nil when the file is not one ahto reads, is over the limit of its kind or does not parse. A model that counted a go.mod's
// requires by eye got 22 for 21 in the history benchmark (Study 0009).
//
// A blob is counted once for the same project files beside it, in one of the places for manifests. The text never waits
// for a place: with none free the answer has no counts.
func (s *Server) manifestCounts(ctx context.Context, req *sourcev1.GetFileRequest, commit, oid string, data []byte) *sourcev1.ManifestCounts {
	p := req.GetPath()
	eco, ok := deps.Kind(p)
	if !ok || int64(len(data)) > deps.MaxBytes(p) {
		return nil
	}
	const failed = "failed"
	sibling := func(name string) string { // the blob id, "" when there is no such file, or failed
		f, err := s.file(ctx, &sourcev1.GetFileRequest{Repo: req.GetRepo(), Commit: commit, Path: path.Join(path.Dir(p), name)}, nil, nil, true)
		switch {
		case status.Code(err) == codes.NotFound || err == nil && f.GetRawUrl() == "":
			return ""
		case err != nil:
			return failed
		}
		return f.GetEntry().GetOid()
	}
	key := "ManifestCounts\x00" + path.Base(p) + "\x00" + oid
	if v, ok := s.kept.get(key); ok {
		k := v.(*keptCounts)
		if !slices.ContainsFunc(k.siblings, func(b [2]string) bool { return sibling(b[0]) != b[1] }) {
			return k.counts
		}
	}
	if takePlace(ctx, s.manifests, 0) != nil {
		return nil
	}
	defer func() { <-s.manifests }()
	k, whole, unread := &keptCounts{}, true, false
	direct, indirect, err := deps.Counts(p, data, func(name string) []byte { // a lockfile reads its project file to tell direct packages
		id := sibling(name)
		k.siblings = append(k.siblings, [2]string{name, id})
		switch id {
		case "":
			return nil
		case failed:
			whole, unread = false, true
			return deps.Unread
		}
		b, err := s.blobUpTo(ctx, req.GetRepo(), git.OID(id), deps.MaxBytes(name))
		if err != nil {
			whole, unread = whole && errors.As(err, new(*git.TooLargeError)), true
			return deps.Unread
		}
		return b
	})
	if err == nil && !unread { // without the project file some lock files do not say which packages are direct
		k.counts = &sourcev1.ManifestCounts{Ecosystem: eco, Direct: int32(direct), Indirect: int32(indirect)} //nolint:gosec // a manifest's lines
	}
	if whole && ctx.Err() == nil {
		s.kept.add(key, k)
	}
	return k.counts
}

// file is the entry of a file with its owners and co-changes. What it answers depends on the
// repository, the commit and the path only: content, start_line and end_line choose the text
// GetFile cuts from the blob afterwards. So the cache key leaves them out, and every range
// of a file, and every refusal of one, reads the answer one call computed (RFC 0042).
// tr, when not nil, collects the call's timings. gate, when not nil, may refuse the request
// from the entry before the owners and co-changes are read; a refusal is not cached.
// entryOnly answers the entry without the owners and co-changes, under a key of its own;
// a whole answer already kept serves it too.
func (s *Server) file(ctx context.Context, req *sourcev1.GetFileRequest, tr *callTrace, gate func(query.Entry) error, entryOnly bool) (*sourcev1.GetFileResponse, error) {
	key := &sourcev1.GetFileRequest{Repo: req.GetRepo(), Commit: req.GetCommit(), Path: req.GetPath()}
	method := "GetFile"
	if entryOnly {
		method = "GetFileEntry"
	}
	return cachedTraced(ctx, s, method, req.GetRepo(), key, tr, func(st *state, r *query.Repo) (*sourcev1.GetFileResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		// A manifest a busy gateway installs about every 2 s starts a new state with a cold cache,
		// yet the answer is the same when this repository's snapshot, the author logins files and
		// the lake are: owners and co-changes follow the first-parent history up to the commit
		// and the .mailmap at the snapshot's head, and the profiles come from author_logins.
		// So the answer is kept across states under all of them (issue 348, ADR 0041).
		hide := s.public.Load()
		ck := strings.Join([]string{"GetFile", st.lakeID, r.Row.RepoID, r.Version(), st.logins, strconv.FormatBool(hide), string(commit), req.GetPath()}, "\x00")
		if v, ok := s.kept.get(ck); ok {
			if !entryOnly {
				return v.(*sourcev1.GetFileResponse), nil
			}
			out := proto.CloneOf(v.(*sourcev1.GetFileResponse))
			out.Owners, out.CoChanges = nil, nil
			return out, nil
		}
		if entryOnly {
			ck = "GetFileEntry" + ck[len("GetFile"):]
			if v, ok := s.kept.get(ck); ok {
				return v.(*sourcev1.GetFileResponse), nil
			}
		}
		if !st.cold.Load() { // while cold a read of one repository does not walk the others
			if err := s.buildHeadIndex(ctx, st, st.reposOf()); err != nil && ctx.Err() != nil {
				return nil, err
			}
		}
		f, err := r.FileTimed(ctx, commit, req.GetPath(), tr.fileTimings(), gate, entryOnly)
		if err != nil {
			return nil, err
		}
		lg, err := r.Logins(ctx)
		if err != nil {
			return nil, err
		}
		out := &sourcev1.GetFileResponse{Commit: string(commit), Entry: treeEntry(f.Entry, hide, lg)}
		out.Owners = owners(f.Owners, hide)
		for _, c := range f.CoChanges {
			out.CoChanges = append(out.CoChanges, &sourcev1.CoChange{Path: c.Path, Commits: c.Commits})
		}
		if f.Entry.Kind != "gitlink" && f.Entry.Kind != "tree" {
			out.RawUrl = RawURL(r.Row.RepoID, f.Entry.OID, f.Entry.Path)
		}
		s.kept.add(ck, out)
		return out, nil
	})
}

// RawURL is where the bytes of a blob are, with the path that names the content type.
func RawURL(repo, oid, path string) string {
	u := rawPath + url.PathEscape(repo) + "/blob/" + oid
	if path != "" {
		u += "?path=" + url.QueryEscape(path)
	}
	return u
}

// ListHistory lists the first-parent commits that change a path, a page at a time.
func (s *Server) ListHistory(ctx context.Context, req *sourcev1.ListHistoryRequest) (*sourcev1.ListHistoryResponse, error) {
	field, n := "page_size", req.GetPageSize()
	if n == 0 {
		field, n = "limit", req.GetLimit()
	}
	limit, err := paging.Size(field, n, defaultLimit, maxLimit)
	if err != nil {
		return nil, err
	}
	scope := paging.Scope(req)
	after, err := paging.Decode(paging.KindCommit, scope, req.GetPageToken())
	if err != nil {
		return nil, err
	}
	// A path with no repository reads the one repository that has it (repoOf): the history
	// bench's agents left the repository out of 6 of its 12 refused calls (study 0009).
	repo, err := s.repoOf(ctx, req.GetRepo(), req.GetCommit(), req.GetPath())
	if err != nil {
		return nil, err
	}
	// The kept answer holds the raw next position: a page token carries the scope of the
	// request that asked, which a call by another name or commit must not inherit.
	out, err := cached(ctx, s, "ListHistory", repo, req, func(st *state, r *query.Repo) (*sourcev1.ListHistoryResponse, error) {
		return s.history(ctx, st, r, req, after, limit, true)
	})
	if err != nil || out.GetNextPageToken() == "" {
		return out, err
	}
	out = proto.CloneOf(out)
	out.NextPageToken = paging.Encode(paging.KindCommit, scope, out.GetNextPageToken())
	return out, nil
}

// history is the ListHistory page of r after a position, as public mode shows it when public
// is set. Its raw page (no name hidden) is the argument-free call's kept answer (keptRead),
// which readStats reads.
func (s *Server) history(ctx context.Context, st *state, r *query.Repo, req *sourcev1.ListHistoryRequest, after string, limit int, public bool) (*sourcev1.ListHistoryResponse, error) {
	first := proto.CloneOf(req)
	first.PageSize = 0
	keep, err := headCall(ctx, r, first)
	if err != nil {
		return nil, err
	}
	if keep && limit > defaultLimit {
		keep, first = false, req
	}
	size := limit
	if keep {
		size = defaultLimit // a shorter first page is cut from the kept one
	}
	out, err := keptRead(ctx, s, st, r, "ListHistory", first, keep, func() (*sourcev1.ListHistoryResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		rg, err := rangeArg(req.GetSince(), req.GetUntil())
		if err != nil {
			return nil, err
		}
		commits, next, err := r.History(ctx, commit, req.GetPath(), after, size, rg, req.GetOldestFirst())
		if err != nil {
			return nil, err
		}
		lg, err := r.Logins(ctx)
		if err != nil {
			return nil, err
		}
		page := &sourcev1.ListHistoryResponse{NextPageToken: next, Commits: make([]*sourcev1.CommitSummary, 0, len(commits))}
		for i := range commits {
			page.Commits = append(page.Commits, commitSummary(&commits[i], false, lg))
		}
		return page, nil
	})
	if err == nil && len(out.GetCommits()) > limit {
		out = &sourcev1.ListHistoryResponse{Commits: out.GetCommits()[:limit], NextPageToken: out.GetCommits()[limit-1].GetCommit()}
	}
	if err != nil || !public || !s.public.Load() {
		return out, err
	}
	out = proto.CloneOf(out)
	for _, c := range out.Commits {
		c.Author, c.Subject = hidden(c.Author, true), hidden(c.Subject, true)
	}
	return out, nil
}

// GetCommit returns a commit and its changes against its first parent.
func (s *Server) GetCommit(ctx context.Context, req *sourcev1.GetCommitRequest) (*sourcev1.GetCommitResponse, error) {
	return cached(ctx, s, "GetCommit", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.GetCommitResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		c, err := r.Commit(ctx, commit)
		if err != nil {
			return nil, err
		}
		hide := s.public.Load()
		out := &sourcev1.GetCommitResponse{Commit: c.Commit, Tree: c.Tree, Parents: c.Parents,
			Author: signature(c.Author, hide), Committer: signature(c.Committer, hide), Message: hidden(deref(c.Message), hide)}
		stats := s.numStat(ctx, st, r, commit, c.Parents)
		for _, ch := range c.Changes {
			fc := &sourcev1.FileChange{Status: ch.Status, Path: deref(ch.Path),
				OldMode: deref(ch.OldMode), NewMode: deref(ch.NewMode), OldOid: deref(ch.OldOID), NewOid: deref(ch.NewOID)}
			if n, ok := stats[fc.Path]; ok {
				fc.Binary = n.Binary
				if !n.Binary {
					fc.Additions, fc.Deletions = proto.Int32(lake.Int32(n.Added)), proto.Int32(lake.Int32(n.Deleted))
				}
			}
			out.Changes = append(out.Changes, fc)
		}
		return out, nil
	})
}

// numStat counts the lines of each change of commit against its first parent with git on
// the repository's mirror. Counts are extras: a missing mirror or a git failure is logged
// and gives none, and the commit is still answered.
func (s *Server) numStat(ctx context.Context, st *state, r *query.Repo, commit git.OID, parents []string) map[string]git.Stat {
	dir, err := st.engine.MirrorDir(r.Row.RepoID)
	if err != nil {
		return nil
	}
	var parent git.OID
	if len(parents) > 0 {
		parent = git.OID(parents[0])
	}
	stats, err := s.runner.NumStat(ctx, dir, commit, parent)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.Warn().Err(err).Str("repo", r.Row.RepoID).Msg("source: git numstat failed")
		}
		return nil
	}
	return stats
}

// FindFiles finds the files of a commit whose path holds a text.
func (s *Server) FindFiles(ctx context.Context, req *sourcev1.FindFilesRequest) (*sourcev1.FindFilesResponse, error) {
	limit, err := paging.Size("limit", req.GetLimit(), defaultLimit, maxLimit)
	if err != nil {
		return nil, err
	}
	return cached(ctx, s, "FindFiles", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.FindFilesResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		files, total, err := r.FindFiles(ctx, commit, req.GetText(), req.GetExclude(), limit)
		if err != nil {
			return nil, err
		}
		out := &sourcev1.FindFilesResponse{Total: total, Files: make([]*sourcev1.FileMatch, 0, len(files))}
		for _, f := range files {
			out.Files = append(out.Files, &sourcev1.FileMatch{Path: deref(f.Path), Kind: f.Kind, Mode: f.Mode, Oid: f.OID})
		}
		return out, nil
	})
}

// GetActivity counts the commits and authors that change a path per bucket of time.
func (s *Server) GetActivity(ctx context.Context, req *sourcev1.GetActivityRequest) (*sourcev1.GetActivityResponse, error) {
	return cached(ctx, s, "GetActivity", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.GetActivityResponse, error) {
		return s.activity(ctx, st, r, req)
	})
}

// activity is the GetActivity answer for r. It holds no name. The months of the whole history of
// the head, which the start page and the repository stats read, are kept across manifests.
func (s *Server) activity(ctx context.Context, st *state, r *query.Repo, req *sourcev1.GetActivityRequest) (*sourcev1.GetActivityResponse, error) {
	whole := proto.CloneOf(req)
	whole.Bucket = ""
	keep, err := headCall(ctx, r, whole)
	if err != nil {
		return nil, err
	}
	return keptRead(ctx, s, st, r, "GetActivity", req, keep && req.GetBucket() == "month", func() (*sourcev1.GetActivityResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		rg, err := rangeArg(req.GetSince(), req.GetUntil())
		if err != nil {
			return nil, err
		}
		buckets, err := r.Activity(ctx, commit, req.GetPath(), req.GetBucket(), rg)
		if err != nil {
			return nil, err
		}
		out := &sourcev1.GetActivityResponse{Buckets: make([]*sourcev1.ActivityBucket, 0, len(buckets))}
		for _, b := range buckets {
			out.Buckets = append(out.Buckets, &sourcev1.ActivityBucket{Start: timestamppb.New(time.Unix(b.Start, 0)), Commits: b.Commits, Authors: b.Authors,
				Commit: b.Commit, AuthorTime: timestamppb.New(time.Unix(b.AuthorTime, 0)), FirstCommit: b.FirstCommit})
		}
		return out, nil
	})
}

// rangeArg is the author-time window of since and until; an unset end is open.
func rangeArg(since, until *timestamppb.Timestamp) (query.Range, error) {
	var rg query.Range
	for _, e := range []struct {
		name string
		ts   *timestamppb.Timestamp
		to   *time.Time
	}{{"since", since, &rg.Since}, {"until", until, &rg.Until}} {
		if e.ts == nil {
			continue
		}
		if err := e.ts.CheckValid(); err != nil {
			return rg, status.Errorf(codes.InvalidArgument, "%s: %v", e.name, err)
		}
		*e.to = e.ts.AsTime()
	}
	return rg, nil
}

// WatchSnapshots sends the state of the lake, then again after each publish.
func (s *Server) WatchSnapshots(_ *sourcev1.WatchSnapshotsRequest, stream grpc.ServerStreamingServer[sourcev1.WatchSnapshotsResponse]) error {
	ctx := stream.Context()
	for {
		st, release, err := s.acquire(ctx)
		if err != nil {
			return err
		}
		msg := &sourcev1.WatchSnapshotsResponse{ManifestSeq: st.seq}
		for _, row := range st.live {
			if r, ok := st.repos[row.RepoID]; ok {
				msg.Repositories = append(msg.Repositories, &sourcev1.RepositorySnapshot{Repo: row.RepoID, Snapshot: r.Snapshot})
			}
		}
		gone := st.gone
		release()
		if err := stream.Send(msg); err != nil {
			return err
		}
		select {
		case <-gone:
		case <-ctx.Done():
			return nil
		case <-s.ctx.Done():
			return nil
		}
	}
}

// cached answers a call whose answer never changes from the state's cache, or calls fn
// and keeps what it returns.
func cached[T proto.Message](ctx context.Context, s *Server, method, repo string, req proto.Message, fn func(*state, *query.Repo) (T, error)) (T, error) {
	return cachedTraced(ctx, s, method, repo, req, nil, fn)
}

// cachedTraced is cached that records its timings in tr. With no tr it keeps its own and
// logs the call if it is slow; with one the caller logs it, as it adds phases after.
func cachedTraced[T proto.Message](ctx context.Context, s *Server, method, repo string, req proto.Message, tr *callTrace, fn func(*state, *query.Repo) (T, error)) (T, error) {
	var zero T
	if tr == nil {
		tr = &callTrace{method: method, start: time.Now()}
		defer tr.log(s)
	}
	st, release, err := s.acquire(ctx)
	tr.acquire = time.Since(tr.start)
	if err != nil {
		return zero, err
	}
	defer release()
	var commit string
	if c, ok := req.(interface{ GetCommit() string }); ok {
		commit = c.GetCommit()
	}
	r, err := st.repoAt(ctx, repo, commit)
	if err != nil {
		return zero, err
	}
	tr.repo, tr.seq = r.Row.RepoID, st.seq
	key, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return zero, StatusOf(err)
	}
	// Public mode is in the key: its answers hide what the others show.
	v := st.version(r.Row.RepoID)
	if method == "GetReview" {
		v = st.at // the forge's answer, not the lake's: read again with every manifest
	}
	k := method + "\x00" + v + "\x00" + r.Row.RepoID + "\x00" + strconv.FormatBool(s.public.Load()) + "\x00" + string(key)
	if v, ok := st.cache.get(k); ok {
		tr.hit = true
		return v.(T), nil
	}
	out, err := fn(st, r)
	if err != nil {
		return zero, StatusOf(err)
	}
	st.cache.add(k, out)
	return out, nil
}

// argless is whether m asks for nothing but a repository: the call of the warm-up and of the
// repository stats. Only that form is kept across manifests (keptRead); a path, a range, a
// limit or a page token has as many answers as a client has arguments, and a client that
// pages must not push the code scans and security analyses out of s.kept.
func argless(m proto.Message) bool {
	only := true
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		only = fd.Name() == "repo"
		return only
	})
	return only
}

// atHead is whether commit is r's head. A head that does not resolve (its branch was not crawled) is
// no reason to refuse a call that names a commit: it only is not the head's call.
func atHead(ctx context.Context, r *query.Repo, commit git.OID) (bool, error) {
	head, err := commitArg(ctx, r, "")
	if err != nil {
		return false, ctx.Err()
	}
	return head == commit, nil
}

// headCall is whether m, which names a repository and maybe a commit, is the argument-free call
// about r's head (argless): with no commit, or with the head's own id, as the web app names it.
func headCall(ctx context.Context, r *query.Repo, m proto.Message) (bool, error) {
	x := m.ProtoReflect()
	fd := x.Descriptor().Fields().ByName("commit")
	if commit := x.Get(fd).String(); commit != "" {
		asked, err := commitArg(ctx, r, commit)
		if err != nil {
			return false, err
		}
		if at, err := atHead(ctx, r, asked); err != nil || !at {
			return false, err
		}
		x = proto.Clone(m).ProtoReflect()
		x.Clear(fd)
	}
	return argless(x.Interface()), nil
}

// keptRead is fn's answer, kept in s.kept when keep is set. A new manifest (a crawl of another
// repository, a sync that found nothing) starts a state with a cold cache and new query
// repositories, yet an answer that follows the repository's snapshot, the author logins files
// and the lake alone is the same in it, as file's is (issue 348, ADR 0041). So the first call
// after such a manifest reads it from s.kept, not from the lake again: ListHistory,
// ListAuthors and GetFileSummary took 10 to 18 s on the largest demo repositories (#1368).
// The kept answer is raw: public mode hides names on the way out, so one key serves both
// modes and the stats read what main's read (no hidden name merges two people).
func keptRead[T proto.Message](ctx context.Context, s *Server, st *state, r *query.Repo, method string, req proto.Message, keep bool, fn func() (T, error)) (T, error) {
	if !keep {
		return fn()
	}
	var zero T
	// The key names the repository and the commit as they resolve, so a call by name, by
	// HEAD, by branch or by the commit's id reads one answer, and so does the warm-up's.
	same := proto.Clone(req)
	f := same.ProtoReflect().Descriptor().Fields()
	if fd := f.ByName("commit"); fd != nil {
		commit, err := commitArg(ctx, r, same.ProtoReflect().Get(fd).String())
		if err != nil {
			return zero, err
		}
		same.ProtoReflect().Set(fd, protoreflect.ValueOfString(string(commit)))
	}
	if fd := f.ByName("repo"); fd != nil {
		same.ProtoReflect().Set(fd, protoreflect.ValueOfString(r.Row.RepoID))
	}
	key, err := proto.MarshalOptions{Deterministic: true}.Marshal(same)
	if err != nil {
		return zero, StatusOf(err)
	}
	ck := strings.Join([]string{method, st.lakeID, r.Row.RepoID, r.Version(), st.logins, string(key)}, "\x00")
	if v, ok := s.kept.get(ck); ok {
		return v.(T), nil
	}
	// Not in memory: after a restart, or an answer too heavy for s.kept (the authors of linux).
	if b, ok := r.KeptAnswer(method, ck); ok {
		if out := zero.ProtoReflect().New().Interface().(T); proto.Unmarshal(b, out) == nil {
			s.kept.add(ck, out)
			return out, nil
		}
	}
	out, err := fn()
	if err == nil {
		s.kept.add(ck, out)
		if s.warming.Load() { // a gateway; a one-shot command leaves the lake's folder alone
			if b, err := proto.Marshal(out); err == nil {
				r.KeepAnswer(method, ck, b)
			}
		}
	}
	return out, err
}

func treeEntry(e query.Entry, hide bool, lg query.Logins) *sourcev1.TreeEntry {
	out := &sourcev1.TreeEntry{Name: e.Name, Path: e.Path, Kind: e.Kind, Mode: e.Mode, Oid: e.OID,
		Size: e.Size, Lines: e.Lines, Binary: e.Binary, Language: deref(e.Language),
		Vendored: e.Vendored, Generated: e.Generated, Test: e.Test, Documentation: e.Documentation,
		SymlinkTarget: deref(e.SymlinkTarget), Commits: e.Commits, Authors: e.Authors, Role: e.Role()}
	if e.Last != nil {
		out.LastChange = commitSummary(e.Last, hide, lg)
	}
	return out
}

// The helpers below take hide, public mode: an email address never leaves the gateway
// then. A signature or an owner has no email, and a message, a subject or a name has
// each address replaced by query.HiddenEmail (study 0007, 2026-11-24): some authors put
// their address in the name field, and git keeps it (2026-11-25).

func commitSummary(c *query.CommitSummary, hide bool, lg query.Logins) *sourcev1.CommitSummary {
	out := &sourcev1.CommitSummary{Commit: c.Commit, Author: hidden(deref(c.Author), hide), Subject: hidden(deref(c.Subject), hide),
		Profile: profileOf(deref(c.Author), deref(c.AuthorEmail), lg.Of(deref(c.AuthorEmail)))}
	if c.AuthorTS != nil {
		out.AuthorTime = timestamppb.New(time.Unix(*c.AuthorTS, 0))
	}
	if c.CommitTS != nil {
		out.CommitTime = timestamppb.New(time.Unix(*c.CommitTS, 0))
	}
	return out
}

func signature(sig query.Signature, hide bool) *sourcev1.Signature {
	out := &sourcev1.Signature{Name: hidden(deref(sig.Name), hide)}
	if !hide {
		out.Email = deref(sig.Email)
	}
	if sig.TS != nil {
		out.Time = timestamppb.New(time.Unix(*sig.TS, 0))
	}
	if sig.TZ != nil {
		out.TzMinutes = int32(*sig.TZ)
	}
	return out
}

// hidden is text with its email addresses hidden when hide is set.
func hidden(text string, hide bool) string {
	if hide {
		return query.HideEmails(text)
	}
	return text
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
