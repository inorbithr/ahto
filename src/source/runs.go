package source

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow/array"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/runs"
)

// runTable is the agent run table a network admin may read with SQL and the run
// built-ins (RFC 0033), and the check that says who the caller is.
type runTable struct {
	src   query.RunSource
	admit RunAdmit
}

// RunAdmit says who the caller of ctx is for the run table: its person ("" with identity
// off), whether it is a network admin, or why it may read nothing. A member that is not
// an admin passes with admin false.
type RunAdmit func(ctx context.Context) (person string, admin bool, err error)

// SetRuns lets a network admin read src, the run table of `ahto serve`, through RunQuery,
// StreamQuery and the run built-ins, and a member the runs it started through the run
// built-ins only (RFC 0042, G23). admit says who the caller of ctx is: the same check as
// the agent service's. Without it (nil src), or with a nil admit, every read of the run
// table is refused.
func (s *Server) SetRuns(src query.RunSource, admit RunAdmit) {
	if src == nil {
		s.runs.Store(nil)
		return
	}
	s.runs.Store(&runTable{src: src, admit: admit})
}

// admitRuns is the run table for the caller of ctx if it is a network admin, or why it
// may not read it. A public gateway lets no one. SQL and a worker's run views are an
// admin's only; the run built-ins use admitRunsAs.
func (s *Server) admitRuns(ctx context.Context) (query.RunSource, error) {
	src, _, admin, err := s.admitRunsAs(ctx)
	if err == nil && !admin {
		return nil, status.Error(codes.PermissionDenied, "not a network admin")
	}
	return src, err
}

// admitRunsAs is the run table with who the caller of ctx is: its person and whether it
// is a network admin. A member that is not one gets the table too; the caller narrows
// what it reads to the runs the person started.
func (s *Server) admitRunsAs(ctx context.Context) (src query.RunSource, person string, admin bool, err error) {
	t := s.runs.Load()
	switch {
	case s.public.Load():
		return nil, "", false, errors.New("this gateway is public")
	case t == nil:
		return nil, "", false, errors.New("this gateway keeps no run table (ahto serve does)")
	case t.admit == nil:
		return nil, "", false, errors.New("no check of the caller is set")
	}
	if person, admin, err = t.admit(ctx); err != nil {
		return nil, "", false, err
	}
	return t.src, person, admin, nil
}

// queryEngine is the engine for one workbench query or run built-in, and its release.
// While there is no lake yet it is an engine with the run views only (query.OpenRuns):
// the run table is not in the lake (RFC 0033), so a gateway that only dispatches agents
// still answers SQL over its runs. Any other failure of acquire stays the answer.
func (s *Server) queryEngine(ctx context.Context) (*query.Engine, func(), error) {
	st, release, err := s.acquire(ctx)
	if err == nil {
		return st.engine, release, nil
	}
	if cur := s.peek(); cur == nil || !errors.Is(cur.err, lake.ErrNoLake) {
		return nil, nil, err
	}
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	if s.runsOnly == nil {
		e, oerr := openLocked(ctx, func() (*query.Engine, error) { return query.OpenRuns(ctx, s.settings) })
		if oerr != nil {
			return nil, nil, status.Errorf(codes.Unavailable, "%v; the run views: %v", err, oerr)
		}
		s.runsOnly = &state{engine: e, gone: make(chan struct{})}
	}
	st = s.runsOnly
	st.users.Add(1)
	return st.engine, st.users.Done, nil
}

// withRuns is ctx in which a client's SQL may read the run views once admitRuns lets it;
// it is asked only when the query names one.
func (s *Server) withRuns(ctx context.Context) context.Context {
	return query.WithRuns(ctx, s.admitRuns)
}

// runQuery is the SQL of a run built-in and its args. owner is the person whose runs it
// may read: "" for every run (a network admin), else only the runs that person started,
// as a bound parameter.
type runQuery func(call function.BuiltinCall, owner string) (string, []any, error)

// runBuiltin makes b run q over the run views: it is bounded like a workbench query
// (admitQuery), admits the caller first (admitRunsAs: an admin reads every run, a member
// the runs it started, RFC 0042 G23), and answers the rows as Arrow. Releasing the reader
// frees the query.
func (s *Server) runBuiltin(b function.Builtin, q runQuery) function.Builtin {
	b.NoRepository = true
	b.Run = func(ctx context.Context, call function.BuiltinCall) (_ array.RecordReader, err error) {
		src, person, admin, err := s.admitRunsAs(ctx)
		if err == nil && !admin && person == "" {
			err = status.Error(codes.PermissionDenied, "not a network admin")
		}
		if err != nil {
			return nil, StatusOf(query.Refusal(err))
		}
		owner := person
		if admin {
			owner = ""
		}
		sql, args, err := q(call, owner)
		if err != nil {
			return nil, err
		}
		ctx = query.WithRuns(ctx, func(context.Context) (query.RunSource, error) { return src, nil })
		return s.heldQuery(ctx, func(ctx context.Context) (*query.Engine, func(), string, []any, error) {
			engine, release, err := s.queryEngine(ctx)
			return engine, release, sql, args, err
		})
	}
	return b
}

// heldQuery runs the SQL that open gives on the engine it gives, bounded like a workbench
// query (admitQuery), and answers the rows as Arrow. Releasing the reader frees the query
// and what open holds.
func (s *Server) heldQuery(ctx context.Context, open func(context.Context) (*query.Engine, func(), string, []any, error)) (array.RecordReader, error) {
	ctx, done, err := s.admitQuery(ctx, 0)
	if err != nil {
		return nil, err
	}
	engine, release, sql, args, err := open(ctx)
	if err != nil {
		done()
		return nil, err
	}
	rr, err := engine.QueryArrow(ctx, sql, args...)
	if err != nil {
		release()
		done()
		return nil, s.queryError(ctx, err)
	}
	return &heldReader{RecordReader: rr, done: func() { release(); done() }}, nil
}

// runStates are the states a run_summary call may ask for (src/runs/state.go).
var runStates = append([]string{"any"}, func() (names []string) {
	for _, st := range runs.States {
		names = append(names, string(st))
	}
	return names
}()...)

// runTools are the built-ins over the agent run table, for agentTools: what a run changed,
// and one line per run. They read no repository; an admin reads every run, a member the runs it started.
func (s *Server) runTools() []function.Builtin {
	return []function.Builtin{
		s.runBuiltin(function.Builtin{
			Name: "run_changes", Title: "Changes of an agent run", Category: function.CategoryObservability,
			Description: "What one agent run changed, in one bounded answer: the run (section commit: its state, peer, provider, agent, repository, base commit, " +
				"diff hash and times, name the field and detail its value), the files it changed (files, path), the commands it ran (commands, detail) and the hosts " +
				"its sandbox reached or was refused (hosts, name the host and detail reached or refused). Without run_id it answers the latest run. " +
				"Each section has at most limit rows; a section cut short ends with a more row that says how many were left out. " +
				"A run_id the table does not have, or one another person started, answers one not_found row. A network admin of ahto serve reads every run; any other caller " +
				"reads only the runs it started; it reads no repository.",
			Tags:    []string{"agent", "run", "patch", "diff", "files", "commands", "hosts"},
			Params:  []function.Param{{Name: "run_id", Type: function.ParamString, Description: "the run's id, as ahto agent run prints it; empty is the latest run"}, sectionLimit(50)},
			Columns: sectionCols,
		}, runChanges),
		s.runBuiltin(function.Builtin{
			Name: "run_summary", Title: "Agent runs", Category: function.CategoryObservability,
			Description: "One row per agent run, newest first: its state, peer, provider, agent, repository, base commit, diff hash, times (Unix seconds), " +
				"the error of a run that failed, the model it used with its tokens, cost in US dollars and turns, and how many files it changed, commands it ran and hosts it reached. Call run_changes with a run_id for the lists. " +
				"A network admin of ahto serve reads every run; any other caller reads only the runs it started; it reads no repository.",
			Tags: []string{"agent", "run", "status", "history"},
			Params: []function.Param{
				{Name: "state", Type: function.ParamChoice, Default: "any", Choices: runStates, Description: "only the runs in this state"},
				{Name: "since", Type: function.ParamString, Description: "only the runs created since: a duration back from now (24h) or a time (RFC 3339); empty is every run"},
				limitParam(50)},
			Columns: []function.Col{{Name: "run_id", Type: function.Text, Description: "the run's id"}, {Name: "state", Type: function.Text, Description: "the run's state"}, {Name: "peer", Type: function.Text, Description: "the peer that started the run"},
				{Name: "provider", Type: function.Text, Description: "the agent's provider"}, {Name: "agent", Type: function.Text, Description: "the agent's name"}, {Name: "repo", Type: function.Text, Description: "the repository the run worked in"},
				{Name: "base_commit", Type: function.Text, Description: "the commit the run started from"}, {Name: "diff_sha256", Type: function.Text, Description: "the hash of the diff the run produced"},
				{Name: "created_at", Type: function.Int, Description: "Unix seconds"}, {Name: "started_at", Type: function.Int, Description: "Unix seconds"},
				{Name: "ended_at", Type: function.Int, Description: "Unix seconds"}, {Name: "error", Type: function.Text, Description: "why a failed run failed; empty otherwise"},
				{Name: "files", Type: function.Int, Description: "files changed"}, {Name: "commands", Type: function.Int, Description: "commands run"},
				{Name: "hosts", Type: function.Int, Description: "hosts reached"},
				{Name: "model", Type: function.Text, Description: "the model the agent used"}, {Name: "input_tokens", Type: function.Int, Description: "input tokens the agent used"}, {Name: "output_tokens", Type: function.Int, Description: "output tokens the agent used"},
				{Name: "cached_tokens", Type: function.Int, Description: "input tokens served from cache"}, {Name: "cost_usd", Type: function.Float, Description: "US dollars, 0 when the agent reported none"}, {Name: "cost_known", Type: function.Bool, Description: "whether cost_usd is a price; false means unknown, not free"},
				{Name: "turns", Type: function.Int, Description: "turns the agent took"},
				{Name: "tool_calls", Type: function.Int, Description: "tool calls the agent made"}, {Name: "failed_tool_calls", Type: function.Int, Description: "tool calls that failed"}},
		}, runSummary),
	}
}

// epochSQL is the SQL of a time column as Unix seconds.
func epochSQL(col string) string { return `epoch(` + col + `)::BIGINT` }

// runChanges is run_changes: the sections of one run of the run_changes view, as cut
// reads them. Every text is masked; the store cleaned it already.
func runChanges(call function.BuiltinCall, owner string) (string, []any, error) {
	id := strings.TrimSpace(call.Args["run_id"])
	var where []string
	var args []any
	if id != "" {
		where, args = append(where, `run_id = ?`), append(args, id)
	}
	if owner != "" { // a member's: another person's run is a run the table does not have
		where, args = append(where, `started_by = ?`), append(args, owner)
	}
	pick := ``
	if len(where) > 0 {
		pick = `WHERE ` + strings.Join(where, ` AND `) + ` `
	}
	if id == "" {
		pick += `ORDER BY created_at DESC LIMIT 1`
	}
	// The fields of the run are never cut: their rn is 0 or less (cut).
	field := func(i int, name, val string) string {
		return `SELECT 1 AS o, 'commit' AS section, NULL::VARCHAR AS path, NULL::BIGINT AS line, '` + name + `' AS name, (` + val + `)::VARCHAR AS detail, ` +
			strconv.Itoa(i-20) + `::BIGINT AS rn FROM c`
	}
	items := func(o int, section, list, put string, off string) string {
		return `SELECT ` + strconv.Itoa(o) + `, '` + section + `', ` + put + `, generate_subscripts(` + list + `, 1)` + off + ` FROM c`
	}
	sql := `WITH c AS (SELECT * FROM run_changes ` + pick + `),
u0 AS (
  ` + field(1, "run", "run_id") + `
  UNION ALL ` + field(2, "state", "state") + `
  UNION ALL ` + field(3, "peer", "peer") + `
  UNION ALL ` + field(4, "provider", "provider") + `
  UNION ALL ` + field(5, "agent", "agent") + `
  UNION ALL ` + field(6, "repo", "repo") + `
  UNION ALL ` + field(7, "base_commit", "base_commit") + `
  UNION ALL ` + field(8, "diff_sha256", "diff_sha256") + `
  UNION ALL ` + field(9, "created_at", epochSQL("created_at")) + `
  UNION ALL ` + field(10, "started_at", epochSQL("started_at")) + `
  UNION ALL ` + field(11, "ended_at", epochSQL("ended_at")) + `
  UNION ALL SELECT 1, 'commit', NULL, NULL, 'diff_truncated', 'the diff was cut at its size limit; its hash is of the part kept', -8 FROM c WHERE diff_truncated
  UNION ALL SELECT 1, 'commit', NULL, NULL, 'lists_cut', 'a list had more entries than the run table keeps', -7 FROM c WHERE lists_cut
  UNION ALL ` + items(2, "files", "files", `unnest(files), NULL::BIGINT, NULL::VARCHAR, NULL::VARCHAR`, "") + `
  UNION ALL ` + items(3, "commands", "commands", `NULL, NULL, NULL, unnest(commands)`, "") + `
  UNION ALL ` + items(4, "hosts", "hosts", `NULL, NULL, unnest(hosts), 'reached'`, "") + `
  UNION ALL ` + items(4, "hosts", "refused_hosts", `NULL, NULL, unnest(refused_hosts), 'refused'`, " + len(hosts)") + `
  UNION ALL SELECT 0, 'not_found', NULL, NULL, ?::VARCHAR, ?::VARCHAR, 1 WHERE NOT EXISTS (SELECT 1 FROM c)
),
u AS (SELECT o, section, ` + query.HideEmailsSQL("path") + ` AS path, line, ` + query.HideEmailsSQL("name") + ` AS name, ` + query.HideEmailsSQL("detail") + ` AS detail, rn
  FROM u0 WHERE section <> 'commit' OR (detail IS NOT NULL AND detail <> ''))
` + cut(call, "")
	missing := "no run has this id"
	if id == "" {
		missing = "the run table has no run yet"
	}
	return sql, append(args, id, missing), nil
}

// runSummary is run_summary: one row per run of the run_changes view, with its error.
func runSummary(call function.BuiltinCall, owner string) (string, []any, error) {
	var where []string
	var args []any
	if owner != "" {
		where, args = append(where, `c.started_by = ?`), append(args, owner)
	}
	if st := call.Args["state"]; st != "" && st != "any" {
		where, args = append(where, `c.state = ?`), append(args, st)
	}
	if v := strings.TrimSpace(call.Args["since"]); v != "" {
		t, err := since(v, time.Now())
		if err != nil {
			return "", nil, status.Error(codes.InvalidArgument, err.Error())
		}
		where, args = append(where, `epoch(c.created_at) >= ?`), append(args, float64(t.Unix()))
	}
	cond := ""
	if len(where) > 0 {
		cond = "WHERE " + strings.Join(where, " AND ")
	}
	return `SELECT c.run_id, c.state, ` + query.HideEmailsSQL("c.peer") + ` AS peer, c.provider, c.agent, ` + query.HideEmailsSQL("c.repo") + ` AS repo, c.base_commit, c.diff_sha256,
  ` + epochSQL("c.created_at") + ` AS created_at, ` + epochSQL("c.started_at") + ` AS started_at, ` + epochSQL("c.ended_at") + ` AS ended_at,
  ` + query.HideEmailsSQL("r.error") + ` AS error, len(c.files)::BIGINT AS files, len(c.commands)::BIGINT AS commands, len(c.hosts)::BIGINT AS hosts,
  c.model, c.input_tokens, c.output_tokens, c.cached_tokens, c.cost_usd, c.cost_known, c.turns::BIGINT AS turns, c.tool_calls::BIGINT AS tool_calls, c.failed_tool_calls::BIGINT AS failed_tool_calls
FROM run_changes c JOIN runs r ON r.id = c.run_id ` + cond + `
ORDER BY c.created_at DESC, c.run_id LIMIT ` + limit(call), args, nil
}

// since is the time a since param names, from now: a duration back (24h) or a time (RFC 3339).
func since(v string, now time.Time) (time.Time, error) {
	if d, err := time.ParseDuration(v); err == nil {
		if d < 0 {
			return time.Time{}, errors.New("since is a duration back from now, such as 24h, so it is not negative")
		}
		return now.Add(-d), nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, errors.New("since is a duration back from now (24h) or a time (RFC 3339, 2026-11-30T00:00:00Z)")
	}
	return t, nil
}
