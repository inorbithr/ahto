package source

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/jsonval"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// The rpcs of the developer workbench boards (atlas/prd/0002, atlas/rfc/0005 section of
// 2026-11-23): the code city, the authors of a path, its upkeep, its blame and read-only
// SQL.

// ListFileStats lists the files of a commit with their history counts.
func (s *Server) ListFileStats(ctx context.Context, req *sourcev1.ListFileStatsRequest) (*sourcev1.ListFileStatsResponse, error) {
	limit, err := paging.Size("limit", req.GetLimit(), defaultLimit, maxLimit)
	if err != nil {
		return nil, err
	}
	return cached(ctx, s, "ListFileStats", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.ListFileStatsResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		files, total, err := r.FileStats(ctx, commit, req.GetPath(), limit)
		if err != nil {
			return nil, err
		}
		out := &sourcev1.ListFileStatsResponse{Total: total, Files: make([]*sourcev1.FileStat, 0, len(files))}
		for _, f := range files {
			out.Files = append(out.Files, fileStat(f))
		}
		return out, nil
	})
}

// GetFileSummary sums up the files of a commit under a path.
func (s *Server) GetFileSummary(ctx context.Context, req *sourcev1.GetFileSummaryRequest) (*sourcev1.GetFileSummaryResponse, error) {
	top := int(req.GetTop())
	switch {
	case top == 0:
		top = defaultTop
	case top < 0 || top > maxTop:
		return nil, status.Errorf(codes.InvalidArgument, "top %d is outside 0 to %d", top, maxTop)
	}
	repo, err := s.repoOf(ctx, req.GetRepo(), req.GetCommit(), req.GetPath())
	if err != nil {
		return nil, err
	}
	return cached(ctx, s, "GetFileSummary", repo, req, func(st *state, r *query.Repo) (*sourcev1.GetFileSummaryResponse, error) {
		return s.fileSummary(ctx, st, r, req, top)
	})
}

// fileSummary is the GetFileSummary answer for r. It holds no name, so public mode changes
// nothing. The argument-free call (top 0 and the default are one) at the head is kept across manifests.
func (s *Server) fileSummary(ctx context.Context, st *state, r *query.Repo, req *sourcev1.GetFileSummaryRequest, top int) (*sourcev1.GetFileSummaryResponse, error) {
	key := proto.CloneOf(req)
	key.Top = 0
	keep, err := headCall(ctx, r, key)
	if err != nil {
		return nil, err
	}
	key.Top = int32(top) //nolint:gosec // top is 1 to maxTop
	return keptRead(ctx, s, st, r, "GetFileSummary", key, keep && top == defaultTop, func() (*sourcev1.GetFileSummaryResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		sum, err := r.FileSummary(ctx, commit, req.GetPath(), top)
		if err != nil {
			return nil, err
		}
		out := &sourcev1.GetFileSummaryResponse{Files: sum.Files, Bytes: sum.Bytes, Lines: sum.Lines, Folders: sum.Folders,
			Top: make([]*sourcev1.FileStat, 0, len(sum.Top))}
		for _, f := range sum.Top {
			out.Top = append(out.Top, fileStat(f))
		}
		for _, l := range sum.Languages {
			out.Languages = append(out.Languages, &sourcev1.LanguageCount{Language: l.Language, Files: l.Files, Lines: l.Lines})
		}
		return out, nil
	})
}

// defaultTop and maxTop bound GetFileSummary's top.
const defaultTop, maxTop = 10, 50

// ListAuthors lists the authors of the commits that change a path.
func (s *Server) ListAuthors(ctx context.Context, req *sourcev1.ListAuthorsRequest) (*sourcev1.ListAuthorsResponse, error) {
	return cached(ctx, s, "ListAuthors", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.ListAuthorsResponse, error) {
		return s.authors(ctx, st, r, req, true)
	})
}

// authors is the ListAuthors answer for r, as public mode shows it when public is set. Its
// raw answer (no name or email hidden) is the argument-free call's kept answer (keptRead),
// which readStats reads.
func (s *Server) authors(ctx context.Context, st *state, r *query.Repo, req *sourcev1.ListAuthorsRequest, public bool) (*sourcev1.ListAuthorsResponse, error) {
	out, err := keptRead(ctx, s, st, r, "ListAuthors", req, argless(req), func() (*sourcev1.ListAuthorsResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		rg, err := rangeArg(req.GetSince(), req.GetUntil())
		if err != nil {
			return nil, err
		}
		limit, err := paging.Size("limit", req.GetLimit(), 0, math.MaxInt32)
		if err != nil {
			return nil, err
		}
		if full, ok, err := s.authorsOfHead(ctx, st, r, req, commit); err != nil || ok {
			return full, err
		}
		authors, err := r.AuthorsIn(ctx, commit, req.GetPath(), rg)
		if err != nil {
			return nil, err
		}
		total := int64(len(authors))
		active, err := activeSince(req.GetActiveSince(), authors)
		if err != nil {
			return nil, err
		}
		if limit > 0 && len(authors) > limit {
			authors = authors[:limit]
		}
		return &sourcev1.ListAuthorsResponse{Authors: owners(authors, false), Total: total, Active: active}, nil
	})
	if err != nil || !public || !s.public.Load() {
		return out, err
	}
	out = proto.CloneOf(out)
	for _, o := range out.Authors {
		o.Name, o.Email = hidden(o.Name, true), email(o.Email, true)
	}
	return out, nil
}

// authorsOfHead answers a call for the whole history of the default branch's head, with a
// limit or an active_since and no path or window, from the kept answer of the call with no
// argument (the one the stats read), so a page's totals cost one pass over the list and no
// walk of the commits. ok is false for any other call.
func (s *Server) authorsOfHead(ctx context.Context, st *state, r *query.Repo, req *sourcev1.ListAuthorsRequest, commit git.OID) (*sourcev1.ListAuthorsResponse, bool, error) {
	if req.GetPath() != "" || req.GetSince() != nil || req.GetUntil() != nil || (req.GetLimit() == 0 && req.GetActiveSince() == nil) {
		return nil, false, nil
	}
	if at, err := atHead(ctx, r, commit); err != nil || !at {
		return nil, false, err
	}
	limit := int(req.GetLimit())
	whole, err := s.authors(ctx, st, r, &sourcev1.ListAuthorsRequest{Repo: req.GetRepo()}, false)
	if err != nil {
		return nil, false, err
	}
	out := &sourcev1.ListAuthorsResponse{Authors: whole.GetAuthors(), Total: whole.GetTotal()}
	if since := req.GetActiveSince(); since != nil {
		if err := since.CheckValid(); err != nil {
			return nil, false, status.Errorf(codes.InvalidArgument, "active_since: %v", err)
		}
		for _, a := range whole.GetAuthors() {
			if l := a.GetLastTime(); l != nil && l.GetSeconds() >= since.GetSeconds() {
				out.Active++
			}
		}
	}
	if limit > 0 && len(out.Authors) > limit {
		out.Authors = out.Authors[:limit]
	}
	return out, true, nil
}

// activeSince is how many of authors have a commit at or after since, counted from the
// last change each carries; 0 when since is unset.
func activeSince(since *timestamppb.Timestamp, authors []query.Owner) (int64, error) {
	if since == nil {
		return 0, nil
	}
	if err := since.CheckValid(); err != nil {
		return 0, status.Errorf(codes.InvalidArgument, "active_since: %v", err)
	}
	from := since.AsTime().Unix()
	var n int64
	for i := range authors {
		if l := authors[i].Last; l != nil && *l >= from {
			n++
		}
	}
	return n, nil
}

// GetUpkeep says whether a path is still kept up at as_of: only the changes authored at
// or before as_of count, and an author's emails are one author (query.Repo.Upkeep). Without
// as_of it is now, to the minute, so the answer is cached like the others for that minute.
func (s *Server) GetUpkeep(ctx context.Context, req *sourcev1.GetUpkeepRequest) (*sourcev1.GetUpkeepResponse, error) {
	asOf := time.Now().UTC().Truncate(time.Minute)
	if req.GetAsOf() != nil {
		if err := req.GetAsOf().CheckValid(); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "as_of: %v", err)
		}
		asOf = req.GetAsOf().AsTime()
	}
	key := proto.CloneOf(req)
	key.AsOf = timestamppb.New(asOf)
	return cached(ctx, s, "GetUpkeep", req.GetRepo(), key, func(st *state, r *query.Repo) (*sourcev1.GetUpkeepResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		u, err := r.Upkeep(ctx, commit, req.GetPath(), asOf)
		if err != nil {
			return nil, err
		}
		return &sourcev1.GetUpkeepResponse{LastChange: unixTime(u.Last), MonthsIdle: lake.Int32(u.MonthsIdle),
			ActiveAuthors: owners(u.Active, s.public.Load()), Authors: lake.Int32(u.Authors), AsOf: timestamppb.New(asOf)}, nil
	})
}

// GetBlame blames a file at a commit with git on the repository's mirror, whole or a range
// of lines. The whole blame is cached like the lake's answers, since the commit fixes it;
// a range is cut from it.
func (s *Server) GetBlame(ctx context.Context, req *sourcev1.GetBlameRequest) (*sourcev1.GetBlameResponse, error) {
	start, end := int(req.GetStartLine()), int(req.GetEndLine())
	if start < 0 || end < 0 || (end > 0 && start > end) {
		return nil, status.Errorf(codes.InvalidArgument, "lines %d to %d are not a range; they count from 1 and 0 means the first or the last", start, end)
	}
	whole := proto.CloneOf(req)
	whole.StartLine, whole.EndLine, whole.AuthorsOnly = 0, 0, false
	out, err := s.blame(ctx, whole)
	if err != nil {
		return nil, err
	}
	if start > 1 || end != 0 {
		if start > int(out.GetTotalLines()) {
			return nil, status.Errorf(codes.InvalidArgument, "start_line %d is past the last line, %d", start, out.GetTotalLines())
		}
		out = blameLines(out, max(start, 1), end)
	}
	if req.GetAuthorsOnly() {
		return blameAuthors(out, int(req.GetLimit())), nil
	}
	return out, nil
}

// blameAuthors sums a blame up by author: the lines each one last changed and the
// commits they come from, most lines first, then by name, the first limit of them (0 is every
// author; the MCP gateway sets 10 for a call that names none). An author is their email, or their name where the email is hidden.
func blameAuthors(b *sourcev1.GetBlameResponse, limit int) *sourcev1.GetBlameResponse {
	by := map[string]*sourcev1.BlameCommit{}
	for _, c := range b.GetCommits() {
		by[c.GetCommit()] = c
	}
	type tally struct {
		a       *sourcev1.BlameAuthor
		commits map[string]bool
	}
	authors := map[string]*tally{}
	for _, h := range b.GetHunks() {
		c := by[h.GetCommit()]
		key := c.GetEmail()
		if key == "" {
			key = c.GetAuthor()
		}
		t := authors[key]
		if t == nil {
			t = &tally{a: &sourcev1.BlameAuthor{Author: c.GetAuthor(), Email: c.GetEmail()}, commits: map[string]bool{}}
			authors[key] = t
		}
		t.a.Lines += h.GetLines()
		t.commits[h.GetCommit()] = true
	}
	out := &sourcev1.GetBlameResponse{TotalLines: b.GetTotalLines(), Authors: make([]*sourcev1.BlameAuthor, 0, len(authors))}
	for _, t := range authors {
		t.a.Commits = lake.Int32(len(t.commits))
		out.Authors = append(out.Authors, t.a)
	}
	slices.SortFunc(out.Authors, func(x, y *sourcev1.BlameAuthor) int {
		if c := cmp.Compare(y.GetLines(), x.GetLines()); c != 0 {
			return c
		}
		return cmp.Compare(x.GetAuthor(), y.GetAuthor())
	})
	out.AuthorsTotal = int32(len(out.Authors))
	if limit > 0 {
		out.Authors = out.Authors[:min(limit, len(out.Authors))]
	}
	return out
}

// blameLines is the part of a whole blame from line start to end (0 for the last): the
// hunks across the range, cut to it, and the commits they name.
func blameLines(b *sourcev1.GetBlameResponse, start, end int) *sourcev1.GetBlameResponse {
	if end == 0 || end > int(b.GetTotalLines()) {
		end = int(b.GetTotalLines())
	}
	out := &sourcev1.GetBlameResponse{TotalLines: b.GetTotalLines()}
	named := map[string]bool{}
	for _, h := range b.GetHunks() {
		first, last := int(h.GetLine()), int(h.GetLine()+h.GetLines())-1
		if last < start || first > end {
			continue
		}
		cut := max(start-first, 0)
		out.Hunks = append(out.Hunks, &sourcev1.BlameHunk{Commit: h.GetCommit(), Path: h.GetPath(),
			OriginalLine: h.GetOriginalLine() + lake.Int32(cut), Line: lake.Int32(first + cut),
			Lines: lake.Int32(min(last, end) - first - cut + 1)})
		named[h.GetCommit()] = true
	}
	for _, c := range b.GetCommits() {
		if named[c.GetCommit()] {
			out.Commits = append(out.Commits, c)
		}
	}
	return out
}

func (s *Server) blame(ctx context.Context, req *sourcev1.GetBlameRequest) (*sourcev1.GetBlameResponse, error) {
	return cached(ctx, s, "GetBlame", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.GetBlameResponse, error) {
		commit, err := commitArg(ctx, r, req.GetCommit())
		if err != nil {
			return nil, err
		}
		o, err := r.Lookup(ctx, commit, req.GetPath())
		if err != nil {
			return nil, err
		}
		if o.Kind != "file" && o.Kind != "exec" && o.Kind != "symlink" {
			return nil, status.Errorf(codes.InvalidArgument, "%s at %s is a %s; only a file is blamed", o.Path, commit, o.Kind)
		}
		dir, err := st.engine.MirrorDir(r.Row.RepoID)
		if err != nil {
			return nil, err
		}
		done, err := s.place(ctx, s.blames, false)
		if err != nil {
			return nil, err
		}
		defer done()
		b, err := s.runner.Blame(ctx, dir, commit, o.Path)
		if errors.Is(err, git.ErrBlameTooLarge) {
			return nil, status.Errorf(codes.ResourceExhausted, "the blame of %s at %s is larger than an answer", o.Path, commit)
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// The git error names the mirror's directory: the log has it, the client not.
			s.logger.Warn().Err(err).Str("repo", r.Row.RepoID).Msg("source: git blame failed")
			return nil, status.Errorf(codes.Internal, "git blame of %s at %s failed on the mirror", o.Path, commit)
		}
		lg, err := r.Logins(ctx)
		if err != nil {
			return nil, err
		}
		hide := s.public.Load()
		out := &sourcev1.GetBlameResponse{Hunks: make([]*sourcev1.BlameHunk, 0, len(b.Hunks)), Commits: make([]*sourcev1.BlameCommit, 0, len(b.Commits))}
		for _, h := range b.Hunks {
			out.Hunks = append(out.Hunks, &sourcev1.BlameHunk{Commit: string(h.Commit), Path: h.Path,
				OriginalLine: lake.Int32(h.OrigLine), Line: lake.Int32(h.Line), Lines: lake.Int32(h.Lines)})
			out.TotalLines = max(out.TotalLines, lake.Int32(h.Line+h.Lines-1))
		}
		for _, c := range b.Commits {
			out.Commits = append(out.Commits, &sourcev1.BlameCommit{Commit: string(c.OID), Author: hidden(c.Author, hide), Email: email(c.AuthorEmail, hide),
				AuthorTime: timestamppb.New(time.Unix(c.AuthorTime, 0)), Subject: hidden(c.Summary, hide), Boundary: c.Boundary,
				Previous: string(c.Previous), PreviousPath: c.PreviousPath, Profile: profileOf(c.Author, c.AuthorEmail, lg.Of(c.AuthorEmail))})
		}
		return out, nil
	})
}

// GetSchema lists the tables RunQuery reads with their columns (lake.TableNames order). It needs no
// lake: the schema is the code's. table names one table, or several separated by commas,
// so an agent reads every table a query joins in one call; empty lists every table.
func (s *Server) GetSchema(ctx context.Context, req *sourcev1.GetSchemaRequest) (*sourcev1.GetSchemaResponse, error) {
	var names, derived []string
	seen := map[string]bool{}
	for _, n := range strings.Split(req.GetTable(), ",") {
		// A table named twice is listed once.
		if n = strings.TrimSpace(n); n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if strings.HasPrefix(n, lake.DerivedPrefix) {
			derived = append(derived, n)
		} else {
			if _, ok := lake.Rows[n]; !ok {
				return nil, status.Errorf(codes.InvalidArgument, "no table %q; the tables are %s", n, strings.Join(lake.Tables, ", "))
			}
			names = append(names, n)
		}
	}
	all := len(names) == 0 && len(derived) == 0
	var st *state
	var docs map[string]map[string]string
	if all || len(derived) > 0 {
		// The lake's own tables need no open lake, so the whole listing answers without one.
		// The tables the lake's functions wrote (fn_<name>) are what the function's manifest
		// made them, so DuckDB says their columns (play retest, 2026-11-29: the schema left
		// out an fn_ table of 203,153 rows).
		var release func()
		var err error
		if st, release, err = s.acquire(ctx); err != nil {
			if !all {
				return nil, err
			}
			st = nil
		} else {
			defer release()
			if s.columnDocs != nil {
				docs = s.columnDocs()
			}
		}
	}
	var list []string
	switch {
	case all && st == nil:
		list = lake.TableNames(nil)
	case all:
		list = lake.TableNames(st.engine.Derived())
	default:
		list = names
		if st != nil {
			found := st.engine.Derived()
			list = append(list, slices.DeleteFunc(slices.Clone(derived), func(n string) bool { return !slices.Contains(found, n) })...)
			if missing := slices.DeleteFunc(slices.Clone(derived), func(n string) bool { return slices.Contains(found, n) }); len(missing) > 0 {
				return nil, status.Errorf(codes.InvalidArgument, "no table %q; the functions of the lake have not written it", strings.Join(missing, ","))
			}
		}
	}
	tables, err := WalkTables(ctx, list, func(ctx context.Context, t string) (*sourcev1.SchemaTable, error) {
		if _, ok := lake.Rows[t]; ok {
			cols, err := lake.Columns(t)
			if err != nil {
				return nil, status.Error(codes.InvalidArgument, err.Error())
			}
			return schemaTable(t, cols), nil
		}
		fn, err := st.engine.DerivedColumns(ctx, t, docs[t])
		if err != nil {
			return nil, s.queryError(ctx, err)
		}
		return schemaTable(t, fn), nil
	})
	if err != nil {
		return nil, err
	}
	return &sourcev1.GetSchemaResponse{Tables: tables}, nil
}

// schemaTable is the response row of a table and its columns.
func schemaTable(name string, cols []lake.Column) *sourcev1.SchemaTable {
	st := &sourcev1.SchemaTable{Name: name}
	for _, c := range cols {
		st.Columns = append(st.Columns, &sourcev1.SchemaColumn{Name: c.Name, Type: c.Type, Description: c.Doc})
	}
	return st
}

// RunQuery runs one read-only SELECT over the views of the lake, or over the run views
// alone while there is no lake yet (queryEngine). It is never cached, and
// neither it nor the gateway logs the SQL.
func (s *Server) RunQuery(ctx context.Context, req *sourcev1.RunQueryRequest) (*sourcev1.RunQueryResponse, error) {
	rows, timeout, err := selectArgs(req.GetLimit(), req.GetTimeout())
	if err != nil {
		return nil, err
	}
	ctx, done, err := s.admitQuery(ctx, timeout)
	if err != nil {
		return nil, err
	}
	defer done()
	ctx = s.withRuns(ctx)
	engine, release, err := s.queryEngine(ctx)
	if err != nil {
		return nil, err
	}
	release = sync.OnceFunc(release)
	defer release()
	if err := s.gateColdSQL(req.GetSql()); err != nil {
		return nil, err
	}
	if ok, reads, err := s.isolates(ctx, engine, req.GetSql()); err != nil {
		return nil, s.queryError(ctx, err)
	} else if ok {
		return s.runIsolated(ctx, engine, req.GetSql(), rows, reads)
	}
	res, truncated, err := engine.Select(ctx, req.GetSql(), rows)
	if err != nil {
		return nil, s.queryError(ctx, err)
	}
	out := &sourcev1.RunQueryResponse{Columns: res.Columns, Types: res.Types, Truncated: truncated, Rows: make([]*structpb.ListValue, 0, len(res.Rows))}
	for _, row := range res.Rows {
		out.Rows = append(out.Rows, jsonval.List(row))
	}
	return out, nil
}

// StreamQuery streams the rows of one read-only SELECT as RunQuery runs it, chunk rows to
// a message, as DuckDB reads them. Like RunQuery it is never cached and never logged.
func (s *Server) StreamQuery(req *sourcev1.StreamQueryRequest, stream grpc.ServerStreamingServer[sourcev1.StreamQueryResponse]) error {
	rows, timeout, err := selectArgs(req.GetLimit(), req.GetTimeout())
	if err != nil {
		return err
	}
	chunk, err := chunkArg(req.GetChunk(), 500, 5000)
	if err != nil {
		return err
	}
	ctx, done, err := s.admitQuery(stream.Context(), timeout)
	if err != nil {
		return err
	}
	defer done()
	ctx = s.withRuns(ctx)
	engine, release, err := s.queryEngine(ctx)
	if err != nil {
		return err
	}
	release = sync.OnceFunc(release)
	defer release()
	if err := s.gateColdSQL(req.GetSql()); err != nil {
		return err
	}
	if ok, reads, err := s.isolates(ctx, engine, req.GetSql()); err != nil {
		return s.queryError(ctx, err)
	} else if ok {
		return s.streamIsolated(ctx, engine, req.GetSql(), rows, chunk, reads, stream.Send)
	}
	if err := streamSelect(ctx, engine, req.GetSql(), rows, chunk, stream.Send, s.ctx.Err); err != nil {
		var sent sendError
		if errors.As(err, &sent) {
			return sent.err
		}
		return s.queryError(ctx, err)
	}
	return nil
}

// headViews finds the names in a client's SQL that read what the head load fills: the
// head_reach table and the commits_of macro (its head forms read head_reach).
var headViews = regexp.MustCompile(`(?i)\b(head_reach|commits_of)\b`)

// gateColdSQL answers stillReading for client SQL that reads head_reach (or commits_of)
// while the heads of the first manifest are loading (#1422): head_reach holds rows only for
// the repositories filled so far, so a query over every repository (commits_of(NULL,
// 'head')) would answer complete-looking and short. Other SQL reads tables the crawl
// wrote, which are complete, and runs at once.
func (s *Server) gateColdSQL(sql string) error {
	if st := s.peek(); st != nil && st.cold.Load() && headViews.MatchString(sql) {
		return stillReading("the heads of the repositories")
	}
	return nil
}

// sendError is a failure of send in streamSelect, which is the caller's and not the query's.
type sendError struct{ err error }

func (e sendError) Error() string { return e.err.Error() }

// streamSelect runs sql on engine as Select checks it and calls send with its rows, chunk
// rows to a message, the last one with Done set. stop is asked after each message and
// ends the query with its error. It is what StreamQuery runs in process and what a query
// worker runs in its own process (isolate.go). An error from send is a sendError; any
// other is the query's.
func streamSelect(ctx context.Context, engine *query.Engine, sql string, rows, chunk int, send func(*sourcev1.StreamQueryResponse) error, stop func() error) error {
	msg := &sourcev1.StreamQueryResponse{}
	var sendErr error
	truncated, err := engine.SelectEach(ctx, sql, rows, func(cols, types []string) error {
		msg.Columns, msg.Types = cols, types
		return nil
	}, func(row []any) error {
		msg.Rows = append(msg.Rows, jsonval.List(row))
		msg.Sent++
		if len(msg.Rows) < chunk {
			return nil
		}
		if sendErr = send(msg); sendErr != nil {
			return sendErr
		}
		msg = &sourcev1.StreamQueryResponse{Sent: msg.Sent}
		return stop()
	})
	switch {
	case sendErr != nil:
		return sendError{sendErr}
	case err != nil:
		return err
	}
	msg.Truncated, msg.Done = truncated, true
	if err := send(msg); err != nil {
		return sendError{err}
	}
	return nil
}

// errBusy refuses a client's query in public mode while lake.limits.query_running others
// run and none ends within lake.limits.query_wait.
var errBusy = status.Error(codes.ResourceExhausted, "too many queries are running; try again in a moment")

// errFileBusy refuses a caller's read of a large file that got no turn (Server.wholeFile).
var errFileBusy = status.Error(codes.ResourceExhausted, "ahto is reading or sending other large files; try again in a moment")

// errGrepBusy refuses a search that got no turn for git grep within Server.placeWait.
var errGrepBusy = status.Error(codes.ResourceExhausted, "ahto is searching code without an index for other callers; try again in a moment")

// errReadBusy refuses a caller's read of a commit that got no place within Server.placeWait.
var errReadBusy = status.Error(codes.ResourceExhausted, "ahto is reading other commits for other callers; try again in a moment")

// errQueryMemory answers a question that DuckDB had no memory left for.
var errQueryMemory = status.Error(codes.ResourceExhausted, "the gateway had no memory left for this query; the query itself may be fine: try again in a moment, or ask for less at once")

// admitQuery starts a query a client sends: its context ends after timeout (none when 0),
// and done ends it. In public mode the timeout is at most lake.limits.query_time, and the
// query first takes one of lake.limits.query_running places, waiting at most
// lake.limits.query_wait for one, else errBusy; done gives it back. DuckDB bounds memory
// for the engine only (lake.limits.query_memory), not per query, so the places are what
// keep a few heavy queries from taking all of it (atlas/rfc/0032).
func (s *Server) admitQuery(ctx context.Context, timeout time.Duration) (context.Context, func(), error) {
	if !s.public.Load() {
		if timeout <= 0 {
			ctx, cancel := context.WithCancel(ctx)
			return ctx, cancel, nil
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		return ctx, cancel, nil
	}
	l := s.settings.Limits
	if err := takePlace(ctx, s.queries, l.QueryWait); err != nil {
		return nil, nil, err
	}
	most := cmp.Or(l.QueryTime, lake.DefaultQueryTime)
	if timeout <= 0 || timeout > most {
		timeout = most
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	return ctx, func() { cancel(); <-s.queries }, nil
}

// takePlace takes one of the places of the channel places (the public-mode query places,
// or the worker slots), waiting at most wait.
func takePlace(ctx context.Context, places chan struct{}, wait time.Duration) error {
	select {
	case places <- struct{}{}:
		return nil
	default:
	}
	if wait <= 0 {
		return errBusy
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case places <- struct{}{}:
		return nil
	case <-t.C:
		return errBusy
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
}

// place takes one of places, for at most placeWait, and returns what gives it back. The warm-up, which runs one at a
// time already (Server.heavy), and a dependency sync, which writes what it reads, take none and never wait behind callers.
func (s *Server) place(ctx context.Context, places chan struct{}, warmUp bool) (func(), error) {
	if warmUp {
		return func() {}, nil
	}
	err := takePlace(ctx, places, s.placeWait)
	if errors.Is(err, errBusy) {
		err = errReadBusy
	}
	if err != nil {
		return nil, err
	}
	return func() { <-places }, nil
}

// selectArgs are the row limit and the timeout of a query a client sends, checked as
// query.SelectArgs checks them.
func selectArgs(limit int32, d *durationpb.Duration) (int, time.Duration, error) {
	var timeout time.Duration
	if d != nil {
		if err := d.CheckValid(); err != nil {
			return 0, 0, status.Errorf(codes.InvalidArgument, "timeout: %v", err)
		}
		timeout = d.AsDuration()
	}
	rows, timeout, err := query.SelectArgs(int(limit), timeout)
	if err != nil {
		return 0, 0, StatusOf(err)
	}
	return rows, timeout, nil
}

// queryError is the status of a failed query a client sent: the deadline when the
// timeout ran out, else the engine's own message, as an invalid argument since the
// query is the client's. Outside public mode an error DuckDB names in parts keeps its
// text and carries a QueryError detail with where it points; in public mode it says
// only its kind.
func (s *Server) queryError(ctx context.Context, err error) error {
	return queryStatus(ctx, s.public.Load(), err)
}

// ownLack is whether err may be the engine's own lack of memory or spill space, which
// buildhealth reads from the text. The engine has one kind for both; an error of another kind
// is a wrong query whose own words came back in the message ('out of memory'::INT).
func ownLack(err error) bool {
	var qe *query.QueryError
	return !errors.As(err, &qe) || qe.Kind == "out of memory"
}

// queryStatus is queryError for a gateway that is public or not; the query worker, which
// has no Server, answers with it too.
func queryStatus(ctx context.Context, public bool, err error) error {
	var qe *query.QueryError
	var pe query.PathError
	switch {
	case isStatus(err):
		return err // from a query worker, or the refusal of one
	case errors.As(err, &pe):
		return StatusOf(err) // a path that is not in the snapshot, from Named.Empty
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "the query ran past its timeout")
	case lacksMemory(err):
		// The engine's memory is shared by every question that runs: the caller did nothing wrong.
		return errQueryMemory
	case errors.As(err, &qe) && public:
		if qe.Kind == "parser" {
			return status.Error(codes.InvalidArgument, "the query does not parse (parser error)")
		}
		return status.Errorf(codes.InvalidArgument, "the query failed (%s error)", qe.Kind)
	case errors.As(err, &qe):
		msg, d := qe.Error(), &sourcev1.QueryError{Kind: qe.Kind, Message: qe.Message, Length: int32(qe.Length)} //nolint:gosec // a query is far below 2^31
		if qe.Position >= 0 {
			msg += fmt.Sprintf(" (at character %d)", qe.Position)
			d.Position = proto.Int32(int32(qe.Position)) //nolint:gosec // as above
		}
		st, derr := status.New(codes.InvalidArgument, msg).WithDetails(d)
		if derr != nil {
			return status.Error(codes.InvalidArgument, msg)
		}
		return st.Err()
	case errors.Is(err, query.ErrInvalid), errors.Is(err, query.ErrDenied), errors.Is(err, context.Canceled), errors.Is(err, duckdb.ErrArrowNotBuilt):
		return StatusOf(err)
	case public:
		return status.Error(codes.InvalidArgument, "the query failed")
	}
	return status.Error(codes.InvalidArgument, "the query failed: "+err.Error())
}

func owners(in []query.Owner, hide bool) []*sourcev1.Owner {
	out := make([]*sourcev1.Owner, 0, len(in))
	for _, o := range in {
		p := profileOf(deref(o.Name), deref(o.Email), o.Account)
		if o.NameFrom == query.NameEmail { // a role address stands in for the name: a robot, not a person
			if p == nil {
				p = &sourcev1.Profile{}
			}
			p.Bot = true
		}
		out = append(out, &sourcev1.Owner{Name: hidden(deref(o.Name), hide), Email: email(deref(o.Email), hide), Commits: o.Commits,
			FirstTime: unixTime(o.First), LastTime: unixTime(o.Last), Profile: p, NameSource: nameSources[o.NameFrom]})
	}
	return out
}

// nameSources is the NameSource of each query.Owner NameFrom.
var nameSources = map[string]sourcev1.NameSource{
	query.NameCommitted:   sourcev1.NameSource_NAME_SOURCE_COMMIT,
	query.NameMailmap:     sourcev1.NameSource_NAME_SOURCE_MAILMAP,
	query.NameSignedOffBy: sourcev1.NameSource_NAME_SOURCE_SIGNED_OFF_BY,
	query.NameEmail:       sourcev1.NameSource_NAME_SOURCE_EMAIL,
	query.NameCommitter:   sourcev1.NameSource_NAME_SOURCE_COMMITTER,
	query.NameUnknown:     sourcev1.NameSource_NAME_SOURCE_UNKNOWN,
}

// email is an author's email address, empty when hide is set.
func email(addr string, hide bool) string {
	if hide {
		return ""
	}
	return addr
}

// unixTime is a time in Unix seconds as a timestamp, nil for nil.
func unixTime(ts *int64) *timestamppb.Timestamp {
	if ts == nil {
		return nil
	}
	return timestamppb.New(time.Unix(*ts, 0))
}

// isStatus is whether err is a gRPC status already.
func isStatus(err error) bool {
	_, ok := status.FromError(err)
	return ok
}
