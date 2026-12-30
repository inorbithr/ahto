package source

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/syncer"
)

// statsMonths is how many calendar months RepositoryStats.monthly_commits holds.
const statsMonths = 36

// statsWorkers is how many repositories ListRepositories reads the stats of at once when
// it orders by a stat.
const statsWorkers = 4

// The orders and states of ListRepositoriesRequest.
var (
	repoOrders = []string{"", "name", "last_change", "changes", "size"}
	repoStates = []string{"", "ok", "needs_attention"}
)

// ListRepositories lists the repositories that are not removed: those whose name holds
// every word of the query and that are in the state asked, in the order asked, a page at
// a time, with the stats of each when asked (PRD 0002, the Repositories board).
func (s *Server) ListRepositories(ctx context.Context, req *sourcev1.ListRepositoriesRequest) (*sourcev1.ListRepositoriesResponse, error) {
	order, state := req.GetOrderBy(), req.GetState()
	if !slices.Contains(repoOrders, order) {
		return nil, status.Errorf(codes.InvalidArgument, "order_by %q is not one of name, last_change, changes or size", order)
	}
	if !slices.Contains(repoStates, state) {
		return nil, status.Errorf(codes.InvalidArgument, "state %q is not ok or needs_attention", state)
	}
	size, from, err := paging.Args(req, maxLimit, maxLimit)
	if err != nil {
		return nil, err
	}
	st, release, err := s.acquire(ctx)
	if err != nil {
		// No lake yet is no repository, not a gateway that cannot answer. One that is there and cannot be read stays an error.
		if cur := s.peek(); cur != nil && errors.Is(cur.err, lake.ErrNoLake) {
			return &sourcev1.ListRepositoriesResponse{}, nil
		}
		return nil, err
	}
	defer release()

	type row struct {
		lake.RepositoryRow
		lastError string
		stats     *repoStats
	}
	words := strings.Fields(strings.ToLower(req.GetQuery()))
	out := &sourcev1.ListRepositoriesResponse{}
	var rows []row
	for _, r := range st.live {
		name := strings.ToLower(r.DisplayName)
		if !all(words, func(w string) bool { return strings.Contains(name, w) }) {
			continue
		}
		x := row{RepositoryRow: r, lastError: s.lastError(r.RepoID)}
		_, snap := st.repos[r.RepoID]
		attention := !snap || x.lastError != ""
		if attention {
			out.NeedsAttentionCount++
		} else {
			out.OkCount++
		}
		if (state == "ok" && attention) || (state == "needs_attention" && !attention) {
			continue
		}
		rows = append(rows, x)
	}
	out.TotalSize = int64(len(rows))

	// statsOf reads the stats of rows[i], several at once; a repository whose stats cannot
	// be read is listed without them.
	statsOf := func(idx []int) {
		statsEach(idx, func(i int) {
			if rows[i].stats == nil {
				rows[i].stats = s.repoStats(ctx, st, rows[i].RepoID)
			}
		})
	}
	if order != "" && order != "name" {
		statsOf(everyRow(len(rows)))
		// A repository without stats goes last; ties go by name (st.live is by name).
		slices.SortStableFunc(rows, func(a, b row) int {
			if a.stats == nil || b.stats == nil {
				return cmp.Compare(boolInt(a.stats == nil), boolInt(b.stats == nil))
			}
			switch order {
			case "last_change":
				return cmp.Compare(b.stats.lastTS, a.stats.lastTS)
			case "changes":
				return cmp.Compare(b.stats.changes, a.stats.changes)
			default:
				return cmp.Compare(b.stats.bytes, a.stats.bytes)
			}
		})
	}

	if from > len(rows) {
		return nil, paging.ErrToken
	}
	to := min(from+size, len(rows))
	out.NextPageToken = paging.Next(req, from, size, len(rows))
	page := make([]int, 0, to-from)
	for i := from; i < to; i++ {
		page = append(page, i)
	}
	if req.GetStats() {
		statsOf(page)
	}
	if req.GetTotals() {
		statsOf(everyRow(len(rows)))
		got := make([]*repoStats, len(rows))
		cold := false
		for i := range rows {
			got[i] = rows[i].stats
			_, snap := st.repos[rows[i].RepoID]
			cold = cold || (snap && rows[i].stats == nil && st.warmOf(rows[i].RepoID, "") != nil)
		}
		if !cold { // totals of some repositories would look like the lake's
			out.Totals = totals(got)
		}
	}
	hide := s.public.Load()
	for _, i := range page {
		repo, err := s.repository(ctx, st, rows[i].RepositoryRow)
		if err != nil {
			return nil, StatusOf(err)
		}
		if req.GetStats() {
			repo.Stats = rows[i].stats.message(hide)
			if repo.Stats == nil {
				repo.Stats = &sourcev1.RepositoryStats{}
			}
			repo.Stats.LastError = rows[i].lastError
		}
		out.Repositories = append(out.Repositories, repo)
	}
	return out, nil
}

// statsEach runs read for each of idx, statsWorkers at a time, and returns once all are
// done.
func statsEach(idx []int, read func(i int)) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, statsWorkers)
	for _, i := range idx {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			read(i)
		}()
	}
	wg.Wait()
}

// lastError is the error of the repository's last sync job that ended, when it failed.
func (s *Server) lastError(repo string) string { return lastFailure(s.sync.Jobs(repo)) }

// lastFailure is the error of the newest of jobs (newest first) that ended, when it failed. A
// job the gateway's shutdown cut short is not a failure of the repository: the one before it
// counts, so a restart does not make a repository need attention.
func lastFailure(jobs []syncer.Job) string {
	for _, j := range jobs {
		switch {
		case j.State == syncer.StateFailed && syncer.IsStopped(j.Error):
		case j.State == syncer.StateFailed:
			return j.Error
		case j.State == syncer.StateDone:
			return ""
		}
	}
	return ""
}

// repoStats is what RepositoryStats says of a repository, before public mode hides
// anything.
type repoStats struct {
	head       string
	firstMonth time.Time
	monthly    []int64
	changes    int64
	people     int64
	top        []string
	files      int64
	bytes      int64
	lastTS     int64
	lastAuthor string
	// lastSubject is the first line of the head's message, emails not yet hidden.
	lastSubject string
	// firstTS is the author time of the earliest change at or after query.MinPlausibleTS (owners skips
	// earlier ones), 0 when unknown. lastTS is the head's author time, or the newest such change when
	// the head's is not plausible, 0 when unknown. names is every author's name, one each, and
	// nameless how many authors have none, for LakeTotals.
	firstTS  int64
	names    []string
	nameless int64
}

// statsEntry is one repository's stats at one snapshot, read once.
type statsEntry struct {
	once  sync.Once
	stats *repoStats
}

// cacheSize is the size of a statsEntry in the kept cache. It is added empty and filled
// once, so the weight is the size of a filled one: about a kilobyte, with a month each.
func (*statsEntry) cacheSize() int64 { return 2048 }

// repoStats is the stats of a repository in st for the current month, read once per
// snapshot and month and kept across manifests (Server.kept); nil when the repository has
// no snapshot or its stats cannot be read. A failed read is dropped, so the next call
// tries again.
func (s *Server) repoStats(ctx context.Context, st *state, repo string) *repoStats {
	r, ok := st.repos[repo]
	if !ok || st.warmOf(repo, "") != nil {
		return nil // no snapshot, or its head is still loading after a start: not read cold
	}
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	key := "stats\x00" + repo + "\x00" + r.Version() + "\x00" + month.Format("2006-01")
	e := s.kept.getOrAdd(key, func() any { return &statsEntry{} }).(*statsEntry)
	e.once.Do(func() {
		start := time.Now()
		var err error
		// The stats outlive this call: a cancelled caller must not keep a half read.
		if e.stats, err = s.readStats(context.WithoutCancel(ctx), st, r, month); err != nil {
			s.logger.Warn().Err(err).Str("repo", r.Row.DisplayName).Msg("source: repository stats")
			s.kept.del(key)
			return
		}
		s.logger.Debug().Str("repo", r.Row.DisplayName).Dur("took", time.Since(start)).Msg("source: repository stats")
	})
	return e.stats
}

// readStats reads the stats of r at its head, with monthly commits up to month. Its months, authors,
// file summary and last change are the kept answers of GetActivity, ListAuthors, GetFileSummary and
// ListHistory (keptRead), raw as main read them, so one read of a snapshot serves these calls and the stats (#1368).
func (s *Server) readStats(ctx context.Context, st *state, r *query.Repo, month time.Time) (*repoStats, error) {
	o, err := r.Resolve(ctx, "HEAD", "")
	if err != nil {
		return nil, err
	}
	head := o.Commit
	out := &repoStats{head: string(head), firstMonth: month.AddDate(0, 1-statsMonths, 0), monthly: make([]int64, statsMonths)}
	id := r.Row.RepoID
	months, err := s.activity(ctx, st, r, &sourcev1.GetActivityRequest{Repo: id, Bucket: "month"})
	if err != nil {
		return nil, err
	}
	for _, b := range months.GetBuckets() {
		t := b.GetStart().AsTime()
		i := (t.Year()-out.firstMonth.Year())*12 + int(t.Month()-out.firstMonth.Month())
		if i >= 0 && i < statsMonths {
			out.monthly[i] += b.GetCommits()
		}
	}
	ar, err := s.authors(ctx, st, r, &sourcev1.ListAuthorsRequest{Repo: id}, false)
	if err != nil {
		return nil, err
	}
	authors := make([]query.Owner, 0, len(ar.GetAuthors()))
	for _, a := range ar.GetAuthors() {
		o := query.Owner{Name: &a.Name, Commits: a.GetCommits()}
		if a.GetFirstTime() != nil {
			first := a.GetFirstTime().AsTime().Unix()
			o.First = &first
		}
		if a.GetLastTime() != nil {
			last := a.GetLastTime().AsTime().Unix()
			o.Last = &last
		}
		authors = append(authors, o)
	}
	for _, a := range authors {
		out.changes += a.Commits
	}
	people := query.ByName(authors)
	out.people = int64(len(people))
	var newest int64 // the newest plausible change of any author, for a head with no plausible date
	for _, p := range people {
		name := strings.TrimSpace(deref(p.Name))
		if name == "" {
			out.nameless++
		} else {
			out.names = append(out.names, name)
		}
		if name != "" && len(out.top) < 3 {
			out.top = append(out.top, name)
		}
		if p.First != nil && (out.firstTS == 0 || *p.First < out.firstTS) {
			out.firstTS = *p.First
		}
		if p.Last != nil {
			newest = max(newest, *p.Last) // owners sets Last only from plausible times
		}
	}
	fs, err := s.fileSummary(ctx, st, r, &sourcev1.GetFileSummaryRequest{Repo: id}, defaultTop)
	if err != nil {
		return nil, err
	}
	out.files, out.bytes = fs.GetFiles(), fs.GetBytes()
	hist, err := s.history(ctx, st, r, &sourcev1.ListHistoryRequest{Repo: id}, "", defaultLimit, false)
	if err != nil {
		return nil, err
	}
	if last := hist.GetCommits(); len(last) > 0 {
		if t := last[0].GetAuthorTime(); t != nil && query.Plausible(t.AsTime().Unix()) {
			out.lastTS = t.AsTime().Unix()
		}
		out.lastAuthor = last[0].GetAuthor()
		out.lastSubject = last[0].GetSubject()
	}
	if out.lastTS == 0 {
		out.lastTS = newest
	}
	return out, nil
}

// message is the stats as RepositoryStats, names with their emails hidden when hide; nil
// for nil.
func (x *repoStats) message(hide bool) *sourcev1.RepositoryStats {
	if x == nil {
		return nil
	}
	out := &sourcev1.RepositoryStats{HeadCommit: x.head, MonthlyCommits: x.monthly, FirstMonth: x.firstMonth.Format("2006-01"),
		Changes: x.changes, People: x.people, Files: x.files, Bytes: x.bytes, LastChangeAuthor: hidden(x.lastAuthor, hide)}
	for _, name := range x.top {
		out.TopPeople = append(out.TopPeople, hidden(name, hide))
	}
	if x.lastTS != 0 {
		out.LastChangeTime = timestamppb.New(time.Unix(x.lastTS, 0))
	}
	return out
}

// totals sums the stats of the repositories that have them; people are counted once per
// name across all of them.
func totals(stats []*repoStats) *sourcev1.LakeTotals {
	out := &sourcev1.LakeTotals{}
	names := map[string]struct{}{}
	var first, last int64
	for _, x := range stats {
		if x == nil {
			continue
		}
		out.Repositories++
		out.Changes += x.changes
		out.Files += x.files
		out.Bytes += x.bytes
		out.People += x.nameless
		for _, n := range x.names {
			names[n] = struct{}{}
		}
		if x.firstTS != 0 && (first == 0 || x.firstTS < first) {
			first = x.firstTS
		}
		last = max(last, x.lastTS)
	}
	out.People += int64(len(names))
	if first != 0 {
		out.FirstChangeTime = timestamppb.New(time.Unix(first, 0))
	}
	if last != 0 {
		out.LastChangeTime = timestamppb.New(time.Unix(last, 0))
	}
	return out
}

// everyRow is the indexes 0 to n-1.
func everyRow(n int) []int {
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	return idx
}

// all reports whether f holds for every element of xs.
func all[T any](xs []T, f func(T) bool) bool {
	for _, x := range xs {
		if !f(x) {
			return false
		}
	}
	return true
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// repoSummarySchema is the schema of repo_summary's rows.
var repoSummarySchema = arrow.NewSchema([]arrow.Field{
	{Name: "repo", Type: arrow.BinaryTypes.String},
	{Name: "commits", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
	{Name: "authors", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
	{Name: "first_time", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
	{Name: "last_time", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
	{Name: "last_commit", Type: arrow.BinaryTypes.String, Nullable: true},
	{Name: "last_subject", Type: arrow.BinaryTypes.String, Nullable: true},
}, nil)

// loadingNote is the last_subject of a repo_summary row whose repository is still loading.
const loadingNote = "loading: ahto is still reading this repository's head; ask again in a minute"

// repoSummary is the repo_summary built-in: one row per repository ListRepositories
// lists, from the stats it reads (repoStats), so it sees exactly what the listing sees.
// A call that names a repository answers that one only, and is refused as the other
// built-ins are when it is removed or has no snapshot.
func (s *Server) repoSummary() function.Builtin {
	return function.Builtin{
		Name: "repo_summary", Title: "Repositories at a glance", Category: function.CategoryHistory, OptionalRepository: true,
		Description: "One row per repository the gateway lists, or the one named: commits and authors along the head's first-parent history, " +
			"the first and last author time (unix seconds) and the head commit with its subject. A repository without a snapshot has empty counts; one whose head is still loading after a start has empty counts and \"loading: ...\" as its subject.",
		Tags:   []string{"repositories", "commits", "authors", "overview"},
		Params: []function.Param{limitParam(100)},
		Columns: []function.Col{{Name: "repo", Type: function.Text, Description: "the repository's name"}, {Name: "commits", Type: function.Int, Description: "commits along the head's first-parent history"}, {Name: "authors", Type: function.Int, Description: "distinct authors of those commits"},
			{Name: "first_time", Type: function.Int, Description: "author time of the first commit, Unix seconds"}, {Name: "last_time", Type: function.Int, Description: "author time of the last commit, Unix seconds"},
			{Name: "last_commit", Type: function.Text, Description: "the head commit's id"}, {Name: "last_subject", Type: function.Text, Description: "the head commit's subject line"}},
		Run: func(ctx context.Context, call function.BuiltinCall) (array.RecordReader, error) {
			st, release, err := s.acquire(ctx)
			if err != nil {
				return nil, err
			}
			defer release()
			rows := st.live
			if call.Repository != "" {
				r, err := st.repo(call.Repository)
				if err != nil {
					return nil, err
				}
				rows = []lake.RepositoryRow{r.Row}
			}
			rows = rows[:min(len(rows), call.Int("limit"))]
			stats := make([]*repoStats, len(rows))
			statsEach(everyRow(len(rows)), func(i int) { stats[i] = s.repoStats(ctx, st, rows[i].RepoID) })

			b := array.NewRecordBuilder(memory.DefaultAllocator, repoSummarySchema)
			defer b.Release()
			for i, row := range rows {
				b.Field(0).(*array.StringBuilder).Append(row.DisplayName)
				x := stats[i]
				if x == nil {
					for f := 1; f < len(repoSummarySchema.Fields())-1; f++ {
						b.Field(f).AppendNull()
					}
					// Empty counts mean "no snapshot" for the others: a repository whose head is
					// still loading (#1422) says so in the one text column left.
					if _, snap := st.repos[row.RepoID]; snap && st.warmOf(row.RepoID, "") != nil {
						b.Field(6).(*array.StringBuilder).Append(loadingNote)
					} else {
						b.Field(6).AppendNull()
					}
					continue
				}
				b.Field(1).(*array.Int64Builder).Append(x.changes)
				b.Field(2).(*array.Int64Builder).Append(x.people)
				if x.firstTS != 0 {
					b.Field(3).(*array.Int64Builder).Append(x.firstTS)
				} else {
					b.Field(3).AppendNull()
				}
				if x.lastTS != 0 {
					b.Field(4).(*array.Int64Builder).Append(x.lastTS)
				} else {
					b.Field(4).AppendNull()
				}
				b.Field(5).(*array.StringBuilder).Append(x.head)
				b.Field(6).(*array.StringBuilder).Append(query.HideEmails(x.lastSubject))
			}
			rec := b.NewRecordBatch()
			defer rec.Release()
			return array.NewRecordReader(repoSummarySchema, []arrow.RecordBatch{rec})
		},
	}
}

// sharedAuthors is the shared_authors built-in: the people who committed to two or more
// of the repositories ListRepositories lists, one row each, told apart as the author
// counts are (query.AuthorKeySQL). A call that names a repository keeps the people of that
// one only.
func (s *Server) sharedAuthors() function.Builtin {
	return function.Builtin{
		Name: "shared_authors", Title: "Authors across repositories", Category: function.CategoryHistory, OptionalRepository: true,
		Description: "The people who committed to two or more of the listed repositories, most repositories first: the repositories, " +
			"their commits there and the author time (unix seconds) of the last one. With a repository, only the people who also committed to it. " +
			"A fork shares its parent's commits, so the parent's authors show in both.",
		Tags:   []string{"authors", "people", "repositories", "ownership", "multi-repo"},
		Params: []function.Param{limitParam(100)},
		Columns: []function.Col{{Name: "author", Type: function.Text, Description: "the person, named as author counts name them"},
			{Name: "repo_count", Type: function.Int, Description: "how many of the listed repositories they committed to"},
			{Name: "repos", Type: function.Text, Description: "the repositories, comma separated"},
			{Name: "commits", Type: function.Int, Description: "distinct commits across them"},
			{Name: "last_time", Type: function.Int, Description: "author time of the last commit, Unix seconds"}},
		Run: func(ctx context.Context, call function.BuiltinCall) (array.RecordReader, error) {
			return s.heldQuery(ctx, func(ctx context.Context) (*query.Engine, func(), string, []any, error) {
				st, release, err := s.acquire(ctx)
				if err != nil {
					return nil, nil, "", nil, err
				}
				var focus any
				if call.Repository != "" {
					r, err := st.repo(call.Repository)
					if err != nil {
						release()
						return nil, nil, "", nil, err
					}
					focus = r.Row.RepoID
				}
				values := make([]string, 0, len(st.live))
				var args []any
				for _, row := range st.live {
					values = append(values, "(?::VARCHAR, ?::VARCHAR)")
					args = append(args, row.RepoID, row.DisplayName)
				}
				if len(values) == 0 {
					values = append(values, "(NULL::VARCHAR, NULL::VARCHAR)")
				}
				args = append(args, focus, focus)
				return st.engine, release, `WITH live(repo_id, repo) AS (VALUES ` + strings.Join(values, ", ") + `),
a AS (SELECT ` + query.AuthorKeySQL("c") + ` AS k, c.author_name, c.author_ts, c.commit_oid, l.repo, l.repo_id
  FROM ` + lake.TableRepoCommits + ` rc JOIN live l ON l.repo_id = rc.repo_id JOIN commits c ON c.commit_oid = rc.commit_oid)
SELECT ` + query.HideEmailsSQL("arg_max(author_name, author_ts)") + ` AS author, count(DISTINCT repo) AS repo_count,
  string_agg(DISTINCT repo, ', ' ORDER BY repo) AS repos, count(DISTINCT commit_oid) AS commits, max(author_ts) FILTER (WHERE ` + query.PlausibleSQL("author_ts") + `) AS last_time
FROM a WHERE k IS NOT NULL GROUP BY k
HAVING count(DISTINCT repo) >= 2 AND (?::VARCHAR IS NULL OR bool_or(repo_id = ?))
ORDER BY repo_count DESC, commits DESC, author LIMIT ` + limit(call), args, nil
			})
		},
	}
}
