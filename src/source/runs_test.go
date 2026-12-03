package source

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/runs"
)

// runKey is a fake GitHub token the runs of runFixture print, run and clone with.
var runKey = "ghp_" + strings.Repeat("Zq7Xw2Lp9K", 4)[:36]

// runFixture is a small repository served, and a run table at path with two runs: a
// finished one with many events and a patch (created 2026-11-29 10:00 UTC), and a failed
// one (2026-11-30 10:00 UTC). The table is set on the server for an admin, until deny is
// set.
type runFixture struct {
	*fixtureServer
	st       *runs.Store
	path     string
	done     string
	failed   string
	deny     atomic.Bool
	admitted atomic.Int64
	member   atomic.Pointer[string] // when set, the caller is this member person, not an admin
}

func newRunFixture(t *testing.T) *runFixture {
	t.Helper()
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.go", "package a\n", "add a")
	gittest.Git(t, w, "tag", "v1") // crawlInto asks for every tag
	return runFixtureOn(t, serve(t, w))
}

// runFixtureOn is newRunFixture on the server fs.
func runFixtureOn(t *testing.T, fs *fixtureServer) *runFixture {
	t.Helper()
	f := &runFixture{fixtureServer: fs, path: filepath.Join(t.TempDir(), "runs", "runs.duckdb")}

	var mu sync.Mutex
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); now = now.Add(time.Second); return now }
	set := func(t time.Time) { mu.Lock(); now = t; mu.Unlock() }
	st, err := runs.Open(t.Context(), runs.Settings{Path: f.path}, runs.Options{Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f.st = st
	ctx := t.Context()
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	r, err := st.Create(ctx, runs.New{Agent: "claude", Model: "claude-sonnet-5-5", BaseCommit: "0123456789abcdef0123456789abcdef01234567", Provider: "firecracker",
		Repo: "https://x-access-token:" + runKey + "@example.com/r.git"})
	must(r, err)
	f.done = r.ID
	must(st.Assign(ctx, r.ID, "linux-1", time.Hour))
	must(st.Start(ctx, r.ID, "linux-1", time.Hour))
	must(st.AddEvent(ctx, r.ID, "tool", "export GITHUB_TOKEN="+runKey))
	for i := range 100 {
		must(st.AddEvent(ctx, r.ID, "tool_call", fmt.Sprintf(`{"name":"Bash","input":{"command":"go test ./pkg/m%d/... -run TestCase%d -count=1"}}`, i, i)))
		must(st.AddEvent(ctx, r.ID, "tool_result", fmt.Sprintf("ok  \texample.com/m/pkg/m%d\t0.%03ds\n--- PASS: TestCase%d (0.00s)\nPASS\ncoverage: %d.0%% of statements", i, i, i, i%100)))
	}
	files := make([]string, 12)
	for i := range files {
		files[i] = fmt.Sprintf("pkg/m%d/m.go", i)
	}
	must(st.AddPatch(ctx, r.ID, "patch: 12 files", runs.Patch{
		Files: files, Commands: []string{"git clone https://x-access-token:" + runKey + "@example.com/r.git", "go test ./...", "go vet ./..."},
		Hosts: []string{"proxy.golang.org", "sum.golang.org"}, RefusedHosts: []string{"evil.example.com"},
		BaseCommit: "0123456789abcdef0123456789abcdef01234567", DiffSHA256: strings.Repeat("ab", 32),
	}))
	must(st.Transition(ctx, r.ID, runs.Change{From: runs.Running, To: runs.Finished, Peer: "linux-1",
		Usage: &runs.Usage{InputTokens: 1200, OutputTokens: 340, CachedTokens: 900, CostUSD: 0.05, Turns: 4}}))

	set(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC))
	r, err = st.Create(ctx, runs.New{Agent: "codex", BaseCommit: "fedcba9876543210fedcba9876543210fedcba98", Provider: "docker", Repo: "https://example.com/r.git"})
	must(r, err)
	f.failed = r.ID
	must(st.Assign(ctx, r.ID, "linux-2", time.Hour))
	must(st.Start(ctx, r.ID, "linux-2", time.Hour))
	must(st.Fail(ctx, r.ID, "linux-2", 2, "the agent exited 2; mail ops@example.com"))

	f.srv.SetRuns(st, func(context.Context) (string, bool, error) {
		f.admitted.Add(1)
		if f.deny.Load() {
			return "", false, status.Error(codes.PermissionDenied, "not a network admin")
		}
		if p := f.member.Load(); p != nil {
			return *p, false, nil
		}
		return "", true, nil
	})
	return f
}

// call runs the run built-in name with no repository, its defaults under args.
func (f *runFixture) call(t *testing.T, name string, args map[string]string) ([]map[string]string, error) {
	t.Helper()
	return callBuiltin(t, f.srv.Builtins(), "", name, args)
}

// A network admin reads the run views with RunQuery; anyone else, a gateway with no run
// table and a public gateway are refused with 403 by RunQuery, StreamQuery and the run
// built-ins, and the Arrow query route and a function's SQL never read them.
func TestRunTablePermissions(t *testing.T) {
	if !duckdb.ArrowBuilt {
		t.Skip("the run built-ins answer Arrow; build with -tags=duckdb_arrow")
	}
	f := newRunFixture(t)
	_, resp, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT id, state FROM runs ORDER BY created_at", Limit: 10})
	if got := fmt.Sprint(resp.GetRows()); !strings.Contains(got, f.done) || !strings.Contains(got, f.failed) {
		t.Fatalf("an admin's RunQuery: %s", body)
	}
	if rows, err := f.call(t, "run_summary", nil); err != nil || len(rows) != 2 {
		t.Fatalf("an admin's run_summary: %v %v", rows, err)
	}

	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	refused := func(why string) {
		t.Helper()
		for _, sql := range []string{"SELECT * FROM runs", "SELECT count(*) FROM run_events", "SELECT files FROM run_changes"} {
			ans, _, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: sql, Limit: 10})
			if ans.StatusCode != http.StatusForbidden || !strings.Contains(string(body), why) {
				t.Errorf("RunQuery %s: %d %s; want 403 saying %q", sql, ans.StatusCode, body, why)
			}
			ans, body = f.get(t, "/v1/source/query/stream?"+url.Values{"sql": {sql}}.Encode())
			if ans.StatusCode == http.StatusOK && !strings.Contains(string(body), "network admin") || strings.Contains(string(body), f.done) {
				t.Errorf("StreamQuery %s: %d %s; want a refusal", sql, ans.StatusCode, body)
			}
		}
		for _, name := range []string{"run_changes", "run_summary"} {
			if _, err := f.call(t, name, nil); status.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), why) {
				t.Errorf("%s: %v; want PermissionDenied saying %q", name, err, why)
			}
		}
	}
	f.deny.Store(true)
	refused("not a network admin")
	f.deny.Store(false)
	f.srv.SetPublic(true)
	refused("this gateway is public")
	f.srv.SetPublic(false)
	f.srv.SetRuns(nil, nil)
	refused("keeps no run table")
	f.srv.SetRuns(f.st, nil)
	refused("no check of the caller")
	f.srv.SetRuns(f.st, func(context.Context) (string, bool, error) { return "", true, nil })

	// The Arrow query route and a function's SQL carry no gate, even for an admin.
	ans, body := f.get(t, "/arrow/v1/"+repo+"/query?"+url.Values{"sql": {"SELECT * FROM runs"}}.Encode())
	if ans.StatusCode == http.StatusOK || strings.Contains(string(body), f.done) {
		t.Errorf("the Arrow query route read the run table: %d %s", ans.StatusCode, body)
	}
	if rr, err := f.srv.FunctionSQL().QueryArrow(t.Context(), "SELECT * FROM runs"); err == nil || status.Code(err) != codes.PermissionDenied {
		if rr != nil {
			rr.Release()
		}
		t.Errorf("a function's SQL read the run table: %v", err)
	}
}

// A gateway with no lake yet, as one that only dispatches agents, still answers an admin's
// SQL over the run views and the run built-ins, since the run table is not in the lake
// (atlas/rfc/0033). Nothing else answers: the lake tables are missing, the engine reads no
// file, and the run views stay an admin's only.
func TestRunsWithoutLake(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	// ahto serve makes the cache folder before a first crawl makes the lake.
	if err := os.MkdirAll(filepath.Join(s.Dir, "cache", "wasm"), 0o700); err != nil {
		t.Fatal(err)
	}
	f := runFixtureOn(t, serveSettings(t, "", s))

	ans, resp, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT run_id, state, files FROM run_changes ORDER BY created_at", Limit: 10})
	if got := fmt.Sprint(resp.GetRows()); ans.StatusCode != http.StatusOK || !strings.Contains(got, f.done) || !strings.Contains(got, "pkg/m0/m.go") {
		t.Fatalf("RunQuery over run_changes with no lake: %d %s", ans.StatusCode, body)
	}
	ans, body = f.get(t, "/v1/source/query/stream?"+url.Values{"sql": {"SELECT id FROM runs"}}.Encode())
	if ans.StatusCode != http.StatusOK || !strings.Contains(string(body), f.failed) {
		t.Errorf("StreamQuery over runs with no lake: %d %s", ans.StatusCode, body)
	}
	for _, sql := range []string{"SELECT * FROM repositories", "SELECT * FROM read_text('/etc/hosts')"} {
		if ans, _, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: sql, Limit: 10}); ans.StatusCode == http.StatusOK {
			t.Errorf("RunQuery %s with no lake: %d %s; want a refusal", sql, ans.StatusCode, body)
		}
	}
	f.deny.Store(true)
	if ans, _, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT * FROM runs", Limit: 10}); ans.StatusCode != http.StatusForbidden {
		t.Errorf("a non-admin's RunQuery with no lake: %d %s; want 403", ans.StatusCode, body)
	}
	f.deny.Store(false)
	if duckdb.ArrowBuilt {
		if rows, err := f.call(t, "run_changes", nil); err != nil || !strings.Contains(fmt.Sprint(rows), f.failed) {
			t.Errorf("run_changes with no lake: %v %v", rows, err)
		}
	}
}

// run_changes and run_summary answer the run table in a few bounded rows, through the
// function service with no repository, and with every secret, login and address masked.
func TestRunBuiltins(t *testing.T) {
	if !duckdb.ArrowBuilt {
		t.Skip("the run built-ins answer Arrow; build with -tags=duckdb_arrow")
	}
	f := newRunFixture(t)

	rows, err := f.call(t, "run_changes", map[string]string{"run_id": f.done, "limit": "5"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []map[string]string{
		{"section": "commit", "name": "run", "detail": f.done},
		{"section": "commit", "name": "state", "detail": "finished"},
		{"section": "commit", "name": "provider", "detail": "firecracker"},
		{"section": "commit", "name": "repo", "detail": "https://***@example.com/r.git"},
		{"section": "commit", "name": "diff_sha256", "detail": strings.Repeat("ab", 32)},
		{"section": "commit", "name": "created_at", "detail": "1795946401"},
		{"section": "files", "path": "pkg/m0/m.go"},
		{"section": "files", "path": "pkg/m4/m.go"},
		{"section": "more", "name": "files", "detail": "7 more of 12; raise limit to see them"},
		{"section": "commands", "detail": "go test ./..."},
		{"section": "hosts", "name": "proxy.golang.org", "detail": "reached"},
		{"section": "hosts", "name": "evil.example.com", "detail": "refused"},
	} {
		if !has(rows, want) {
			t.Errorf("run_changes has no row %v:\n%v", want, rows)
		}
	}
	if has(rows, map[string]string{"section": "files", "path": "pkg/m5/m.go"}) {
		t.Errorf("run_changes went past its limit: %v", rows)
	}

	latest, err := f.call(t, "run_changes", nil)
	if err != nil || !has(latest, map[string]string{"section": "commit", "name": "run", "detail": f.failed}) {
		t.Errorf("run_changes without run_id: %v %v; want the latest run", latest, err)
	}
	missing, err := f.call(t, "run_changes", map[string]string{"run_id": "01NOSUCHRUN"})
	if err != nil || len(missing) != 1 || !has(missing, map[string]string{"section": "not_found", "name": "01NOSUCHRUN", "detail": "no run has this id"}) {
		t.Errorf("run_changes of an unknown run: %v %v", missing, err)
	}

	sum, err := f.call(t, "run_summary", nil)
	if err != nil || len(sum) != 2 || sum[0]["run_id"] != f.failed || sum[1]["run_id"] != f.done {
		t.Fatalf("run_summary: %v %v; want both runs, newest first", sum, err)
	}
	if !has(sum, map[string]string{"run_id": f.done, "files": "12", "commands": "3", "hosts": "2", "state": "finished"}) ||
		!has(sum, map[string]string{"run_id": f.failed, "state": "failed", "error": "the agent exited 2; mail [email hidden]"}) {
		t.Errorf("run_summary rows %v", sum)
	}
	for args, want := range map[string]string{
		"state=failed":                      f.failed,
		"state=finished":                    f.done,
		"since=2026-11-30T00:00:00Z":        f.failed,
		"state=finished&since=8760h":        f.done,
		"state=running":                     "",
		"since=2026-12-01T00:00:00Z":        "",
		"state=any&limit=1":                 f.failed,
		"since=2026-11-29T01:00:00%2B01:00": f.failed + "," + f.done,
	} {
		q, _ := url.ParseQuery(args)
		a := map[string]string{}
		for k := range q {
			a[k] = q.Get(k)
		}
		got, err := f.call(t, "run_summary", a)
		if err != nil {
			t.Errorf("run_summary %s: %v", args, err)
			continue
		}
		var ids []string
		for _, r := range got {
			ids = append(ids, r["run_id"])
		}
		if strings.Join(ids, ",") != want {
			t.Errorf("run_summary %s: %v, want %s", args, ids, want)
		}
	}
	if _, err := f.call(t, "run_summary", map[string]string{"since": "yesterday"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("run_summary since=yesterday: %v; want InvalidArgument", err)
	}

	// Through the function service: listed, and called with no repository.
	fns, err := function.NewServer(function.ServerOptions{Dir: t.TempDir(), Resolve: f.srv.FunctionResolve(), Builtins: f.srv.Builtins(), Logger: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	list, err := fns.List(t.Context(), &functionv1.ListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"run_changes", "run_summary"} {
		if !slices.ContainsFunc(list.GetFunctions(), func(fn *functionv1.FunctionInfo) bool { return fn.GetName() == name && fn.GetDescription() != "" }) {
			t.Errorf("function List has no %s", name)
		}
	}
	res, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: "run_changes", Args: map[string]string{"run_id": f.done}})
	if err != nil || res.GetError() != nil {
		t.Fatalf("Call run_changes with no repository: %v %v", err, res.GetError())
	}
	call, err := protojson.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	f.deny.Store(true)
	if res, err := fns.Call(t.Context(), &functionv1.CallRequest{Name: "run_summary"}); status.Code(err) != codes.PermissionDenied && !strings.Contains(res.GetError().GetMessage(), "not a network admin") {
		t.Errorf("Call run_summary by a non-admin: %v %v", err, res)
	}
	f.deny.Store(false)

	// What an agent reads: every event of the run as raw SQL, against the run_changes
	// view and the run_changes built-in (RFC 0033, "Queries become functions").
	_, ev, events := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT * FROM run_events WHERE run_id = '" + f.done + "'", Limit: 1000})
	_, _, view := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT * FROM run_changes WHERE run_id = '" + f.done + "'", Limit: 10})
	t.Logf("bytes: %d run_events rows %d, the run_changes view %d, the run_changes built-in %d", len(ev.GetRows()), len(events), len(view), len(call))
	if len(call) >= len(events)/10 {
		t.Errorf("the built-in answered %d bytes, the events %d; want under a tenth", len(call), len(events))
	}

	// No answer and no byte of the run table file holds the key.
	var all strings.Builder
	fmt.Fprint(&all, rows, latest, sum, string(call), string(events), string(view))
	for _, v := range runs.Views {
		_, _, b := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT * FROM " + v.Name, Limit: 1000})
		all.Write(b)
	}
	if !strings.Contains(all.String(), f.done) {
		t.Fatal("the answers do not hold the run")
	}
	if strings.Contains(all.String(), runKey) || strings.Contains(all.String(), runKey[4:]) || strings.Contains(all.String(), "ops@example.com") {
		t.Errorf("an answer holds the key or the address")
	}
	f.srv.SetRuns(nil, nil)
	if err := f.st.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), f.done) {
		t.Fatal("the run table file does not hold the run")
	}
	if strings.Contains(string(data), runKey) || strings.Contains(string(data), runKey[4:]) {
		t.Errorf("the run table file holds the key")
	}
}

// TestRunModelCost: a finished run's model, tokens and cost read back over SQL from the
// run views, with no lake, and from the run_summary function.
func TestRunModelCost(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	if err := os.MkdirAll(filepath.Join(s.Dir, "cache", "wasm"), 0o700); err != nil {
		t.Fatal(err)
	}
	f := runFixtureOn(t, serveSettings(t, "", s))
	_, resp, body := f.runQuery(t, &sourcev1.RunQueryRequest{
		Sql: "SELECT model, sum(cost_usd) AS usd, sum(input_tokens) AS tin, sum(output_tokens) AS tout, sum(cached_tokens) AS tc, sum(turns) AS turns FROM runs WHERE model <> '' GROUP BY model", Limit: 10})
	got := fmt.Sprint(resp.GetRows())
	for _, want := range []string{"claude-sonnet-5-5", "0.05", "1200", "340", "900"} {
		if !strings.Contains(got, want) {
			t.Fatalf("runs view lacks %s: %s %s", want, got, body)
		}
	}
	if !duckdb.ArrowBuilt {
		return
	}
	rows, err := f.call(t, "run_summary", nil)
	if err != nil || !has(rows, map[string]string{"run_id": f.done, "model": "claude-sonnet-5-5", "input_tokens": "1200", "turns": "4"}) {
		t.Errorf("run_summary: %v %v", rows, err)
	}
}

// A member that is not a network admin reads only the runs it started, through run_summary
// and run_changes (RFC 0042, G23): started_by is a bound parameter of the SQL. Another
// person's run id answers exactly as an id the table does not have, a member with no runs
// gets an empty answer, a run with no started_by (made with identity off, or before the
// column) is an admin's only, and SQL over the run views stays an admin's.
func TestRunBuiltinsOfAMember(t *testing.T) {
	if !duckdb.ArrowBuilt {
		t.Skip("the run built-ins answer Arrow; build with -tags=duckdb_arrow")
	}
	f := newRunFixture(t)
	ctx := t.Context()
	start := func(by string) string {
		t.Helper()
		r, err := f.st.Create(ctx, runs.New{Agent: "claude", StartedBy: by})
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	a1, a2, b1 := start("alice"), start("alice"), start("bob")
	ids := func(rows []map[string]string) []string {
		var out []string
		for _, r := range rows {
			out = append(out, r["run_id"])
		}
		return out
	}
	as := func(person string) { f.member.Store(&person) }

	// An admin reads every run, the two with no started_by included.
	rows, err := f.call(t, "run_summary", nil)
	if err != nil || len(rows) != 5 {
		t.Fatalf("an admin's run_summary: %v %v; want 5 runs", ids(rows), err)
	}

	as("alice")
	rows, err = f.call(t, "run_summary", nil)
	if want := []string{a2, a1}; err != nil || !slices.Equal(ids(rows), want) {
		t.Fatalf("alice's run_summary: %v %v; want %v (hers, newest first)", ids(rows), err, want)
	}
	runOf := func(rows []map[string]string) string {
		for _, r := range rows {
			if r["section"] == "commit" && r["name"] == "run" {
				return r["detail"]
			}
		}
		return ""
	}
	if rows, err = f.call(t, "run_changes", nil); err != nil || runOf(rows) != a2 {
		t.Fatalf("alice's run_changes with no run_id: %v %v; want her latest run %s", rows, err, a2)
	}
	if rows, err = f.call(t, "run_changes", map[string]string{"run_id": a1}); err != nil || runOf(rows) != a1 {
		t.Fatalf("alice's run_changes of her run: %v %v", rows, err)
	}

	// Another person's run, an old run with no started_by and an unknown id are one answer:
	// the not_found row, which echoes only the id the caller asked with.
	for name, id := range map[string]string{"an unknown id": "01NOSUCHRUN", "bob's run": b1, "a run with no started_by": f.done} {
		want := []map[string]string{{"section": "not_found", "name": id, "detail": "no run has this id"}}
		got, err := f.call(t, "run_changes", map[string]string{"run_id": id})
		if err != nil || !slices.EqualFunc(got, want, maps.Equal[map[string]string]) {
			t.Fatalf("alice's run_changes of %s: %v %v; want %v", name, got, err, want)
		}
	}

	// A member with no runs: an empty summary, not an error; no run_changes answer is not_found.
	as("carol")
	if rows, err = f.call(t, "run_summary", nil); err != nil || len(rows) != 0 {
		t.Fatalf("carol's run_summary: %v %v; want none and no error", ids(rows), err)
	}
	if rows, err = f.call(t, "run_changes", nil); err != nil || len(rows) != 1 || rows[0]["section"] != "not_found" {
		t.Fatalf("carol's run_changes: %v %v; want one not_found row", rows, err)
	}

	// SQL over the run views is an admin's: a member is refused.
	as("alice")
	ans, _, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT id FROM runs", Limit: 10})
	if ans.StatusCode != http.StatusForbidden || strings.Contains(string(body), a1) {
		t.Fatalf("a member's RunQuery: %d %s; want 403", ans.StatusCode, body)
	}

	// Identity off (no person, admin) is what it was: every run.
	f.member.Store(nil)
	if rows, err = f.call(t, "run_summary", nil); err != nil || len(rows) != 5 {
		t.Fatalf("run_summary with identity off: %v %v; want 5 runs", ids(rows), err)
	}
}
