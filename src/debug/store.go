// Package debug is ahto's debugger without execution (atlas/prd/0005, atlas/rfc/0021): it
// takes what running services send, OpenTelemetry traces and logs over OTLP/HTTP and Go
// panics, keeps it a few days in a DuckDB file beside the lake, and reads it back joined
// to the code of the build that ran. Nothing here pauses, changes or runs a process.
package debug

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/agenttap"
	"github.com/inorbithr/ahto/src/internal/tick"
)

// touchEvery is how often a build that keeps sending has its time written.
const touchEvery = time.Minute

// Store is the debug store of one node. It is safe for concurrent use.
type Store struct {
	db   *duckdb.DB
	days int
	now  func() time.Time

	mu      sync.Mutex
	touched map[[3]string]int64 // the last time a build's last_us was written, by its commit too

	// probeMu orders the writes to debug_probes, so a limit checked is a limit kept.
	probeMu sync.Mutex

	// tap is the agent tap's ring, nil while the tap is off (SetTap).
	tap atomic.Pointer[agenttap.Ring]
}

// Open opens (or makes) the store file read-write, brings its schema up to date and drops
// what is older than the retention. It fails when another process holds the file.
func Open(ctx context.Context, s Settings) (*Store, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	db, _, err := duckdb.OpenStore(ctx, duckdb.StoreFile{Name: "debug", Migrations: "debug", Key: "debug.path", Path: s.Path, Limits: s.Limits})
	if err != nil {
		return nil, err
	}
	st := &Store{db: db, days: s.RetentionDays, now: time.Now, touched: map[[3]string]int64{}}
	if _, err := st.Prune(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("debug store %s: %w", s.Path, err)
	}
	return st, nil
}

// Close closes the file.
func (st *Store) Close() error { return st.db.Close() }

// RetentionDays is how many days the store keeps what it got.
func (st *Store) RetentionDays() int { return st.days }

func (st *Store) nowUS() int64 { return st.now().UnixMicro() }

// Prune drops everything received before the retention and answers how many rows went.
func (st *Store) Prune(ctx context.Context) (int64, error) {
	cut := st.now().Add(-time.Duration(st.days) * 24 * time.Hour).UnixMicro()
	var n int64
	for _, q := range []string{
		`DELETE FROM debug_spans WHERE received_us < ?`,
		`DELETE FROM debug_logs WHERE received_us < ?`,
		`DELETE FROM debug_crashes WHERE last_us < ?`,
		`DELETE FROM debug_builds WHERE last_us < ?`,
		`DELETE FROM debug_sites WHERE received_us < ?`,
		// A commit's time is up to touchEvery behind the last record it sent.
		fmt.Sprintf(`DELETE FROM debug_build_commits WHERE last_us + %d < ?`, 2*touchEvery.Microseconds()),
		`DELETE FROM debug_probes WHERE state NOT IN ('pending', 'live') AND ended_us < ?`,
	} {
		res, err := st.db.ExecContext(ctx, q, cut)
		if err != nil {
			return n, err
		}
		k, _ := res.RowsAffected()
		n += k
	}
	_, err := st.expireProbes(ctx)
	return n, err
}

// PruneEvery prunes the store every interval until ctx ends.
func (st *Store) PruneEvery(ctx context.Context, every time.Duration) {
	tick.Every(ctx, every, func(ctx context.Context) { _, _ = st.Prune(ctx) })
}

// build is what a resource says about the build that sent it.
type build struct {
	Service, Version string
	// Revisions are what to try against the lake, in order (see revisions).
	Revisions []string
	// Commit is the commit it says it was built from, or "" (see commitOf).
	Commit   string
	Modified bool
}

// touchBuild records that the build sent something now, before what it sent is stored: which
// commits sent under a service and version decides who may read it. It writes at most once a
// minute per build and commit.
func (st *Store) touchBuild(ctx context.Context, b build) error {
	now := st.nowUS()
	k := [3]string{b.Service, b.Version, b.Commit}
	st.mu.Lock()
	last, ok := st.touched[k]
	st.mu.Unlock()
	if ok && now-last < touchEvery.Microseconds() {
		return nil
	}
	if _, err := st.db.ExecContext(ctx, `INSERT INTO debug_build_commits (service, version, commit_id, last_us) VALUES (?, ?, ?, ?)
ON CONFLICT (service, version, commit_id) DO UPDATE SET last_us = greatest(last_us, excluded.last_us)`, b.Service, b.Version, b.Commit, now); err != nil {
		return err
	}
	revs, _ := json.Marshal(b.Revisions)
	_, err := st.db.ExecContext(ctx, `
INSERT INTO debug_builds (service, version, revisions, modified, repository, commit_id, tried_us, first_us, last_us)
VALUES (?, ?, ?, ?, '', '', 0, ?, ?)
ON CONFLICT (service, version) DO UPDATE SET last_us = excluded.last_us, modified = excluded.modified,
  revisions = excluded.revisions`, b.Service, b.Version, string(revs), b.Modified, now, now)
	if err == nil {
		st.mu.Lock()
		st.touched[k] = now
		st.mu.Unlock()
	}
	return err
}

// commits is every commit the builds named, "" for a sender that named none, by service and
// version, sorted.
func (st *Store) commits(ctx context.Context) (map[buildKey][]string, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT service, version, commit_id FROM debug_build_commits ORDER BY ALL`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[buildKey][]string{}
	for rows.Next() {
		var k buildKey
		var c string
		if err := rows.Scan(&k.Service, &k.Version, &c); err != nil {
			return nil, err
		}
		out[k] = append(out[k], c)
	}
	return out, rows.Err()
}

// spanRow is one row of debug_spans.
type spanRow struct {
	TraceID, SpanID, Parent, Service, Version, Name, Kind string
	StartUS, EndUS                                        int64
	Error                                                 bool
	StatusMessage, ErrorText                              string
	Attributes                                            []kv
	Events                                                []event
	CodeFile                                              string
	CodeLine                                              int32
	CodeFunction                                          string
}

// kv is an attribute with its value as text; it is stored as a JSON pair.
type kv [2]string

type event struct {
	Name       string `json:"name"`
	TimeUS     int64  `json:"time_us"`
	Attributes []kv   `json:"attributes"`
}

// logRow is one row of debug_logs.
type logRow struct {
	TimeUS                     int64
	Service, Version, Severity string
	SeverityNumber             int32
	Body, TraceID, SpanID      string
	Attributes                 []kv
	CodeFile                   string
	CodeLine                   int32
	CodeFunction               string
	// ProbeID is the probe the record is a hit of (ahto.probe.id); "" for any other record.
	ProbeID string
}

func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

// addSpans writes the spans one resource sent.
func (st *Store) addSpans(ctx context.Context, b build, rows []spanRow) error {
	if len(rows) == 0 {
		return nil
	}
	if err := st.touchBuild(ctx, b); err != nil {
		return err
	}
	now := st.nowUS()
	vals := make([][]any, len(rows))
	for i, r := range rows {
		vals[i] = []any{r.TraceID, r.SpanID, r.Parent, r.Service, r.Version, r.Name, r.Kind, r.StartUS, r.EndUS,
			r.Error, r.StatusMessage, r.ErrorText, jsonText(r.Attributes), jsonText(r.Events),
			r.CodeFile, r.CodeLine, r.CodeFunction, now}
	}
	_, err := st.db.AppendRows(ctx, "", "debug_spans", vals)
	return err
}

// addLogs writes the log records one resource sent.
func (st *Store) addLogs(ctx context.Context, b build, rows []logRow) error {
	if len(rows) == 0 {
		return nil
	}
	if err := st.touchBuild(ctx, b); err != nil {
		return err
	}
	now := st.nowUS()
	vals := make([][]any, len(rows))
	for i, r := range rows {
		vals[i] = []any{r.TimeUS, r.Service, r.Version, r.Severity, r.SeverityNumber, r.Body, r.TraceID, r.SpanID,
			jsonText(r.Attributes), r.CodeFile, r.CodeLine, r.CodeFunction, now, r.ProbeID}
	}
	_, err := st.db.AppendRows(ctx, "", "debug_logs", vals)
	return err
}

// maxRaw is how much of a crash's text the store keeps.
const maxRaw = 64 << 10

// crashRow is one row of debug_crashes.
type crashRow struct {
	ID, Service, Version, Panic, Source string
	Count                               int32
	FirstUS, LastUS                     int64
	Raw, TraceID                        string
}

// addCrash joins a crash to its group, or starts one, and answers the group.
func (st *Store) addCrash(ctx context.Context, b build, source, traceID, raw string, c crash) (crashRow, error) {
	if err := st.touchBuild(ctx, b); err != nil {
		return crashRow{}, err
	}
	if len(raw) > maxRaw {
		raw = strings.ToValidUTF8(raw[:maxRaw], "")
	}
	id := groupID(b.Service, b.Version, c)
	now := st.nowUS()
	if _, err := st.db.ExecContext(ctx, `
INSERT INTO debug_crashes (id, service, version, panic, source, count, first_us, last_us, raw, trace_id)
VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET count = debug_crashes.count + 1, last_us = excluded.last_us,
  panic = excluded.panic, source = excluded.source, raw = excluded.raw, trace_id = excluded.trace_id`,
		id, b.Service, b.Version, c.Panic, source, now, now, raw, traceID); err != nil {
		return crashRow{}, err
	}
	return st.crash(ctx, id)
}

const crashCols = `id, service, version, panic, source, count, first_us, last_us, raw, trace_id`

// scanCrash reads crashCols, then into more, which takes what a query selects after them.
func scanCrash(sc interface{ Scan(...any) error }, more ...any) (crashRow, error) {
	var r crashRow
	err := sc.Scan(append([]any{&r.ID, &r.Service, &r.Version, &r.Panic, &r.Source, &r.Count, &r.FirstUS, &r.LastUS, &r.Raw, &r.TraceID}, more...)...)
	return r, err
}

// errNotFound is a trace or a crash the store does not have (any more).
var errNotFound = errors.New("not found")

func (st *Store) crash(ctx context.Context, id string) (crashRow, error) {
	r, err := scanCrash(st.db.QueryRowContext(ctx, `SELECT `+crashCols+` FROM debug_crashes WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, errNotFound
	}
	return r, err
}

// crashes lists crash groups, newest first, and how many match in all.
func (st *Store) crashes(ctx context.Context, only *buildSet, service string, sinceUS int64, offset, size int) ([]crashRow, int, error) {
	where, args := only.and(`(? = '' OR service = ?) AND last_us >= ?`, []any{service, service, sinceUS}, "service", "version")
	rows, err := st.db.QueryContext(ctx, `
SELECT `+crashCols+`, count(*) OVER () FROM debug_crashes
WHERE `+where+`
ORDER BY last_us DESC, id LIMIT ? OFFSET ?`, append(slices.Clone(args), size, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var out []crashRow
	total := 0
	for rows.Next() {
		r, err := scanCrash(rows, &total)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(out) == 0 && offset > 0 {
		total, err = st.count(ctx, `SELECT count(*) FROM debug_crashes WHERE `+where, args...)
	}
	return out, total, err
}

func (st *Store) count(ctx context.Context, q string, args ...any) (int, error) {
	var n int
	err := st.db.QueryRowContext(ctx, q, args...).Scan(&n)
	return n, err
}

// buildRow is one row of debug_builds.
type buildRow struct {
	Service, Version   string
	Revisions          []string
	Modified           bool
	Repository, Commit string
	TriedUS            int64
	FirstUS, LastUS    int64
}

const buildCols = `service, version, revisions, modified, repository, commit_id, tried_us, first_us, last_us`

func scanBuild(sc interface{ Scan(...any) error }) (buildRow, error) {
	var r buildRow
	var revs string
	err := sc.Scan(&r.Service, &r.Version, &revs, &r.Modified, &r.Repository, &r.Commit, &r.TriedUS, &r.FirstUS, &r.LastUS)
	if err == nil {
		_ = json.Unmarshal([]byte(revs), &r.Revisions)
	}
	return r, err
}

// builds lists every build, newest first.
func (st *Store) builds(ctx context.Context) ([]buildRow, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT `+buildCols+` FROM debug_builds ORDER BY last_us DESC, service, version`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []buildRow
	for rows.Next() {
		r, err := scanBuild(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (st *Store) build(ctx context.Context, service, version string) (buildRow, bool, error) {
	r, err := scanBuild(st.db.QueryRowContext(ctx, `SELECT `+buildCols+` FROM debug_builds WHERE service = ? AND version = ?`, service, version))
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

// setMapped records what a build mapped to (empty when it mapped to nothing) and when.
func (st *Store) setMapped(ctx context.Context, service, version, repo, commit string) error {
	_, err := st.db.ExecContext(ctx, `UPDATE debug_builds SET repository = ?, commit_id = ?, tried_us = ? WHERE service = ? AND version = ?`,
		repo, commit, st.nowUS(), service, version)
	return err
}

// counts is what a service, or one build of it, sent, for ListTargets.
type counts struct{ Traces, Errors, Logs, Crashes int64 }

// buildKey names one build: its service.name and service.version.
type buildKey struct{ Service, Version string }

// counts sums what each service sent and what each of its builds sent. A trace with spans
// in two builds of one service counts once for the service and once for each build.
func (st *Store) counts(ctx context.Context) (map[string]*counts, map[buildKey]*counts, error) {
	bySvc, byBuild := map[string]*counts{}, map[buildKey]*counts{}
	get := func(s string, v sql.NullString) *counts {
		if !v.Valid { // the (service) grouping set
			if bySvc[s] == nil {
				bySvc[s] = &counts{}
			}
			return bySvc[s]
		}
		k := buildKey{s, v.String}
		if byBuild[k] == nil {
			byBuild[k] = &counts{}
		}
		return byBuild[k]
	}
	const sets = ` GROUP BY GROUPING SETS ((service), (service, version))`
	for _, q := range []struct {
		sql string
		set func(c *counts, a, b int64)
	}{
		{`SELECT service, CASE WHEN grouping(version) = 0 THEN version END, count(DISTINCT trace_id),
       count(DISTINCT trace_id) FILTER (WHERE error) FROM debug_spans` + sets,
			func(c *counts, a, b int64) { c.Traces, c.Errors = a, b }},
		{`SELECT service, CASE WHEN grouping(version) = 0 THEN version END, count(*), 0 FROM debug_logs` + sets,
			func(c *counts, a, _ int64) { c.Logs = a }},
		{`SELECT service, CASE WHEN grouping(version) = 0 THEN version END, count(*), 0 FROM debug_crashes` + sets,
			func(c *counts, a, _ int64) { c.Crashes = a }},
	} {
		rows, err := st.db.QueryContext(ctx, q.sql)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var s string
			var v sql.NullString
			var a, b int64
			if err := rows.Scan(&s, &v, &a, &b); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			q.set(get(s, v), a, b)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, nil, err
		}
	}
	return bySvc, byBuild, nil
}

// traceRow is a trace summed up from its spans.
type traceRow struct {
	TraceID, Service, Version, Root string
	StartUS, DurationUS             int64
	Spans                           int32
	Error                           bool
	ErrorMessage                    string
	// The build of the span ErrorMessage came from; empty when there is none.
	ErrorService, ErrorVersion string
}

// buildSet is the builds a caller may read, Services[i] with Versions[i]; a nil one is all.
type buildSet struct {
	Services, Versions []string
	in                 map[buildKey]bool // the same
}

func (b *buildSet) has(service, version string) bool {
	return b == nil || b.in[buildKey{service, version}]
}

// and narrows the condition where, with its args, to the rows whose build, in the two columns, is
// in the set. The condition stays as it is for all builds.
func (b *buildSet) and(where string, args []any, service, version string) (string, []any) {
	if b == nil {
		return where, args
	}
	return where + ` AND ` + inBuilds(service, version), append(slices.Clone(args), b.Services, b.Versions)
}

func inBuilds(service, version string) string {
	return `(` + service + `, ` + version + `) IN (SELECT unnest(?::VARCHAR[]), unnest(?::VARCHAR[]))`
}

// traceFilter narrows findTraces.
type traceFilter struct {
	// Only keeps the traces whose root, and whose error message, are from these builds.
	Only          *buildSet
	Service       string
	ErrorsOnly    bool
	MinDurationUS int64
	SinceUS       int64
	Query         string
	TraceID       string
}

// rootKey orders a trace's spans root first (no parent), then by start: the root span
// names the trace, and a trace whose root has not arrived is named by its first span.
const rootKey = `(CASE WHEN parent_span_id = '' THEN 0 ELSE 4611686018427387904 END + start_us)`

// tracesCTE is the traces, each with the service and version of its error message as errorBuild says:
// a filter on builds needs them, and they take a tenth more time.
func tracesCTE(errorBuild string) string {
	return `
WITH t AS (
  SELECT trace_id,
    arg_min(service, ` + rootKey + `) AS service,
    arg_min(version, ` + rootKey + `) AS version,
    arg_min(name, ` + rootKey + `) AS root,
    min(start_us) AS start_us,
    max(end_us) - min(start_us) AS duration_us,
    count(*) AS spans,
    bool_or(error) AS error,
    coalesce(arg_min(error_text, start_us) FILTER (WHERE error), '') AS error_message,
    ` + errorBuild + `
  FROM debug_spans
  WHERE (? = '' OR trace_id = ?)
  GROUP BY trace_id
)
SELECT trace_id, service, version, root, start_us, duration_us, spans, error, error_message, error_service, error_version, count(*) OVER ()
FROM t
WHERE (? = '' OR service = ?) AND (NOT ? OR error) AND duration_us >= ? AND start_us >= ?
  AND (? = '' OR root ILIKE '%' || ? || '%' ESCAPE '\')`
}

const (
	errorBuildOf = `coalesce(arg_min(service, start_us) FILTER (WHERE error), '') AS error_service,
    coalesce(arg_min(version, start_us) FILTER (WHERE error), '') AS error_version`
	noErrorBuild = `'' AS error_service, '' AS error_version`
)

// findTraces lists traces, newest first, and how many match in all.
func (st *Store) findTraces(ctx context.Context, f traceFilter, offset, size int) ([]traceRow, int, error) {
	q := escapeLike(f.Query)
	build := noErrorBuild
	if f.Only != nil || f.TraceID != "" { // one trace: a caller may ask what its builds are from
		build = errorBuildOf
	}
	where, args := f.Only.and(tracesCTE(build), []any{f.TraceID, f.TraceID, f.Service, f.Service, f.ErrorsOnly, f.MinDurationUS, f.SinceUS, q, q},
		"service", "version")
	if f.Only != nil {
		where += ` AND (error_message = '' OR ` + inBuilds("error_service", "error_version") + `)`
		args = append(args, f.Only.Services, f.Only.Versions)
	}
	rows, err := st.db.QueryContext(ctx, where+`
ORDER BY start_us DESC, trace_id
LIMIT ? OFFSET ?`, append(args, size, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var out []traceRow
	total := 0
	for rows.Next() {
		var r traceRow
		if err := rows.Scan(&r.TraceID, &r.Service, &r.Version, &r.Root, &r.StartUS, &r.DurationUS, &r.Spans, &r.Error, &r.ErrorMessage,
			&r.ErrorService, &r.ErrorVersion, &total); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(out) == 0 && offset > 0 {
		// Past the last page: count without the page.
		var all []traceRow
		all, total, err = st.findTraces(ctx, f, 0, 1)
		_ = all
	}
	return out, total, err
}

// escapeLike makes s a literal ILIKE pattern part.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

const spanCols = `trace_id, span_id, parent_span_id, service, version, name, kind, start_us, end_us, error,
  status_message, error_text, attributes, events, code_file, code_line, code_function`

// spans are a trace's spans in start order.
func (st *Store) spans(ctx context.Context, traceID string) ([]spanRow, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT `+spanCols+` FROM debug_spans WHERE trace_id = ? ORDER BY start_us, span_id`, traceID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []spanRow
	for rows.Next() {
		var r spanRow
		var attrs, events string
		if err := rows.Scan(&r.TraceID, &r.SpanID, &r.Parent, &r.Service, &r.Version, &r.Name, &r.Kind, &r.StartUS, &r.EndUS,
			&r.Error, &r.StatusMessage, &r.ErrorText, &attrs, &events, &r.CodeFile, &r.CodeLine, &r.CodeFunction); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(attrs), &r.Attributes)
		_ = json.Unmarshal([]byte(events), &r.Events)
		out = append(out, r)
	}
	return out, rows.Err()
}

// logFilter narrows logs.
type logFilter struct {
	Only        *buildSet // keeps the records of these builds
	Service     string
	MinSeverity int32
	TraceID     string
	Query       string
	SinceUS     int64
	// ProbeID keeps the hits of one probe.
	ProbeID string
	// Oldest lists in time order (a trace's logs); the default is newest first.
	Oldest bool
}

const logCols = `time_us, service, version, severity, severity_number, body, trace_id, span_id, attributes, code_file, code_line, code_function, probe_id`

// logs lists log records and how many match in all.
func (st *Store) logs(ctx context.Context, f logFilter, offset, size int) ([]logRow, int, error) {
	order := "time_us DESC"
	if f.Oldest {
		order = "time_us"
	}
	where := `(? = '' OR service = ?) AND severity_number >= ? AND (? = '' OR trace_id = ?) AND time_us >= ?
  AND (? = '' OR body ILIKE '%' || ? || '%' ESCAPE '\') AND (? = '' OR probe_id = ?)`
	q := escapeLike(f.Query)
	args := []any{f.Service, f.Service, f.MinSeverity, f.TraceID, f.TraceID, f.SinceUS, q, q, f.ProbeID, f.ProbeID}
	where, args = f.Only.and(where, args, "service", "version")
	rows, err := st.db.QueryContext(ctx, `SELECT `+logCols+`, count(*) OVER () FROM debug_logs WHERE `+where+
		` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, size, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var out []logRow
	total := 0
	for rows.Next() {
		var r logRow
		var attrs string
		if err := rows.Scan(&r.TimeUS, &r.Service, &r.Version, &r.Severity, &r.SeverityNumber, &r.Body, &r.TraceID, &r.SpanID,
			&attrs, &r.CodeFile, &r.CodeLine, &r.CodeFunction, &r.ProbeID, &total); err != nil {
			return nil, 0, err
		}
		_ = json.Unmarshal([]byte(attrs), &r.Attributes)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(out) == 0 && offset > 0 {
		total, err = st.count(ctx, `SELECT count(*) FROM debug_logs WHERE `+where, args...)
	}
	return out, total, err
}
