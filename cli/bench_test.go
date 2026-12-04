package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/agent"
	bench "github.com/inorbithr/ahto/src/bench/history"
	"github.com/inorbithr/ahto/src/bench/history/historytest"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
)

// benchCLI runs ahto with config body and returns stdout and stderr.
func benchCLI(t *testing.T, body string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT", "LAKE_DIR", "AGENTS_CLAUDE_API_KEY", "AGENTS_CLAUDE_AUTH"} {
		t.Setenv(EnvPrefix+k, "")
	}
	// The gateway reads the file again, and an empty file is no YAML document.
	path := filepath.Join(t.TempDir(), "ahto.yaml")
	if err := os.WriteFile(path, []byte("public: false\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	cmd := New("test")
	cmd.Writer, cmd.ErrWriter = &out, &errs
	err = cmd.Run(t.Context(), append([]string{"ahto", "--config", path, "--log-level", "error"}, args...))
	return out.String(), errs.String(), err
}

// ahto bench run checks its flags and the agent before it touches the lake, asks before
// it spends, and on a small repository with stub agents and its own MCP server prints the
// table and the closing line; a second run finds every run on file. No network, no model.
func TestBenchRun(t *testing.T) {
	// Flags and the agent, before anything runs.
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"bench", "run"}, `"repo" not set`},
		{[]string{"bench", "run", "--repo", "x", "--arms", "files_git,grep"}, `--arms: unknown arm "grep"`},
		{[]string{"bench", "run", "--repo", "x", "--families", "ownership,taste"}, `--families: unknown family "taste"`},
		{[]string{"bench", "run", "--repo", "x", "--questions", "0"}, "--questions 0 is below 1"},
		{[]string{"bench", "run", "--repo", "x", "--seeds", "0"}, "--seeds 0 is below 1"},
	} {
		if _, _, err := benchCLI(t, "", c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
	lakeDir := filepath.Join(t.TempDir(), "lake")
	if _, _, err := benchCLI(t, "agents:\n  claude:\n    auth: api_key\n", "--lake", lakeDir, "bench", "run", "--repo", "x"); err == nil ||
		!strings.Contains(err.Error(), "agents.claude.api_key is empty") || !strings.Contains(err.Error(), "AHTO_AGENTS_CLAUDE_API_KEY") {
		t.Errorf("no key: %v", err)
	}
	if _, err := os.Stat(lakeDir); !os.IsNotExist(err) {
		t.Errorf("a run with no key touched the lake: %v", err)
	}

	// A repository already in the lake, and the questions bench run will pick from it.
	r, pin := historytest.Sample(t)
	if _, err := runCLI(t, "", "--lake", lakeDir, "crawl", r.Dir); err != nil {
		t.Fatal(err)
	}
	rows := lakeRepos(t, lakeDir)
	if len(rows) != 1 {
		t.Fatalf("repositories after the crawl: %+v", rows)
	}
	row := rows[0]
	ts, err := bench.MakeTasks(t.Context(), lakeDir, bench.Pin{Repo: row.DisplayName, ID: row.RepoID, Commit: pin, Share: 1, Security: 1,
		Families: bench.Families, Lenient: true}, bench.DefaultSeed)
	if err != nil || len(ts) != 5 {
		t.Fatalf("the tasks: %v %v", ts, err)
	}
	truths, err := bench.Truths(t.Context(), lakeDir, ts)
	if err != nil {
		t.Fatalf("every task has a truth: %v", err)
	}
	answer := func(wrong string) func(string) string {
		by := map[string]string{}
		for _, task := range ts {
			a := truths[task.ID].Accept[0]
			if task.Family == wrong {
				a = "nobody"
			}
			b, _ := json.Marshal(map[string]string{task.Field(): a})
			by[task.Prompt()] = "ANSWER: " + string(b)
		}
		return func(p string) string { return by[p] }
	}
	plain := &historytest.Agent{Answer: answer(bench.Regression), Cost: 0.04}
	ahto := &historytest.Agent{Answer: answer(""), Cost: 0.01}
	var servers []string
	newBenchAgent = func(s map[string]agent.MCPServer) (agent.Agent, error) {
		if s == nil {
			return plain, nil
		}
		servers = append(servers, s["ahto"].URL)
		return ahto, nil
	}
	t.Cleanup(func() { newBenchAgent = nil })

	out := filepath.Join(t.TempDir(), "runs.jsonl")
	run := []string{"--lake", lakeDir, "bench", "run", "--repo", r.Dir, "--questions", "1", "--out", out}
	// It prices the runs and asks; with no one to ask, it needs --yes.
	_, stderr, err := benchCLI(t, "", run...)
	if err == nil || !strings.Contains(err.Error(), "pass --yes") || !strings.Contains(stderr, "10 runs to do, about $0.4") {
		t.Fatalf("without --yes: %v\n%s", err, stderr)
	}
	doc := filepath.Join(t.TempDir(), "bench.json")
	stdout, stderr, err := benchCLI(t, "", append(run, "--yes", "--json", doc)...)
	if err != nil {
		t.Fatalf("bench run: %v\n%s", err, stderr)
	}
	if len(plain.Tasks) != 5 || len(ahto.Tasks) != 5 {
		t.Fatalf("runs: files+git %d, ahto alone %d, want 5 each", len(plain.Tasks), len(ahto.Tasks))
	}
	// A question pinned to the repository gets the gateway's URL scoped to it (?repo=).
	scoped := 0
	for _, u := range servers {
		if !strings.HasPrefix(u, "http://127.0.0.1:") || !strings.Contains(u, "tools=core") {
			t.Errorf("ahto's MCP: %v", servers)
		}
		if strings.Contains(u, "repo=") {
			scoped++
		}
	}
	if len(servers) == 0 || scoped == 0 {
		t.Errorf("ahto's MCP: %v, want at least one URL scoped with repo=", servers)
	}
	for _, w := range []string{"ownership", "security_fix", "hot_spot", "all", "files+git", "ahto alone", "4/5", "5/5", "ahto alone vs files+git: 4.0× cheaper"} {
		if !strings.Contains(stdout, w) {
			t.Errorf("the table has no %q:\n%s", w, stdout)
		}
	}
	var d struct {
		Schema string `json:"schema"`
	}
	if b, err := os.ReadFile(doc); err != nil || json.Unmarshal(b, &d) != nil || d.Schema != "ahto.bench.history/v1" {
		t.Errorf("--json: %s %v", b, err)
	}
	// The repository was synced, not copied; a second run has nothing to do and needs no --yes.
	if rows := lakeRepos(t, lakeDir); len(rows) != 1 || rows[0].RepoID != row.RepoID {
		t.Errorf("repositories after the bench: %+v", rows)
	}
	again, stderr, err := benchCLI(t, "", run...)
	if err != nil || !strings.Contains(stderr, "0 runs to do") || !strings.Contains(again, "4.0× cheaper") || len(plain.Tasks) != 5 {
		t.Errorf("a second run: %v\n%s\n%s", err, stderr, again)
	}
}

func lakeRepos(t *testing.T, dir string) []lake.RepositoryRow {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = dir
	l, err := lake.Open(context.Background(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	c, err := crawl.LoadCatalog(l)
	if err != nil {
		t.Fatal(err)
	}
	var out []lake.RepositoryRow
	for _, r := range c.Repos() {
		if r.RemovedRun == nil {
			out = append(out, r)
		}
	}
	return out
}
