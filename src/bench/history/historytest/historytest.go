// Package historytest builds small git repositories with several authors and dated
// commits for the History bench's tests, and stands in for the agent so a test runs the
// bench without a model.
package historytest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// Repo is a work tree whose commits each name their author and date.
type Repo struct {
	t   testing.TB
	Dir string
	day int
}

// New makes an empty repository in a new temporary folder.
func New(t testing.TB) *Repo {
	t.Helper()
	gittest.RequireGit(t)
	r := &Repo{t: t, Dir: filepath.Join(t.TempDir(), "repo")}
	if err := os.MkdirAll(r.Dir, 0o750); err != nil {
		t.Fatal(err)
	}
	r.git(nil, "init", "-q", "-b", "main")
	return r
}

func (r *Repo) git(env []string, args ...string) string {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "git", append([]string{"-C", r.Dir}, args...)...) //nolint:gosec // test fixtures run git with arguments from the test
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Write writes a file of the work tree.
func (r *Repo) Write(path, body string) {
	r.t.Helper()
	p := filepath.Join(r.Dir, path)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// Commit commits paths as who ("Name|mail") on the next day of January 2025, and returns
// the commit id.
func (r *Repo) Commit(who, msg string, paths ...string) string {
	r.t.Helper()
	r.day++
	return r.CommitAt(time.Date(2025, 1, r.day, 12, 0, 0, 0, time.UTC).Format(time.RFC3339), who, msg, paths...)
}

// CommitAt commits paths as who ("Name|mail") at date, RFC 3339, author and committer
// date alike, and returns the commit id.
func (r *Repo) CommitAt(date, who, msg string, paths ...string) string {
	r.t.Helper()
	name, mail, _ := strings.Cut(who, "|")
	env := []string{
		"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + mail, "GIT_AUTHOR_DATE=" + date,
		"GIT_COMMITTER_NAME=c", "GIT_COMMITTER_EMAIL=c@x", "GIT_COMMITTER_DATE=" + date,
	}
	r.git(nil, append([]string{"add", "--"}, paths...)...)
	r.git(env, "commit", "-q", "-m", msg)
	return r.git(nil, "rev-parse", "HEAD")
}

// Mirror clones the repository bare into lake as the lake keeps it, git/<id>.git.
func (r *Repo) Mirror(lake, id string) {
	r.t.Helper()
	gittest.Git(r.t, "", "clone", "-q", "--bare", "--", r.Dir, filepath.Join(lake, "git", id+".git"))
}

// Parse is the line of core.go that Sample's third commit adds: the answer of its
// regression question.
const Parse = "func Parse(input string) error { return parseAll(input, true) }"

// Sample is a repository with a question in every family of the bench, and its head, the
// pin. Ada writes most of core.go and util.go, which always change together; Bob adds
// Parse on day 3 and fixes CVE-2025-1234 on day 6; Cy writes notes.md. January 2025 has
// seven commits, six of them to core.go; the pin is in March.
func Sample(t testing.TB) (r *Repo, pin string) {
	t.Helper()
	r = New(t)
	ada, bob, cy := "Ada|ada@example.com", "Bob|bob@example.com", "Cy|cy@example.com"
	core, util := []string{"a1", "a2", "a3"}, []string{"u1"}
	step := func(who, msg string, coreLine, utilLine string) {
		paths := []string{}
		if coreLine != "" {
			core = append(core, coreLine)
			r.Write("core.go", strings.Join(core, "\n")+"\n")
			paths = append(paths, "core.go")
		}
		if utilLine != "" {
			util = append(util, utilLine)
			r.Write("util.go", strings.Join(util, "\n")+"\n")
			paths = append(paths, "util.go")
		}
		r.Commit(who, msg, paths...)
	}
	r.Write("core.go", strings.Join(core, "\n")+"\n")
	r.Write("util.go", strings.Join(util, "\n")+"\n")
	r.Commit(ada, "start", "core.go", "util.go") // day 1
	step(ada, "a4", "a4", "u2")                  // day 2
	step(bob, "parse", Parse, "u3")              // day 3
	step(ada, "a5", "a5", "u4")                  // day 4
	r.Write("notes.md", "notes\n")
	r.Commit(cy, "notes", "notes.md")                                 // day 5
	step(bob, "parse: fix CVE-2025-1234 in header reading", "b6", "") // day 6
	step(ada, "a7", "a7", "")                                         // day 7
	r.Write("notes.md", "notes\nmore\n")
	pin = r.CommitAt("2025-03-03T12:00:00Z", cy, "more notes", "notes.md")
	return r, pin
}

// Agent stands in for claude: each run answers Answer(prompt) at Cost dollars, with no
// model and no network.
type Agent struct {
	Answer func(prompt string) string
	Cost   float64

	mu    sync.Mutex
	Tasks []agent.Task // every task it was given
}

// Info says it is a stub.
func (a *Agent) Info() agent.Info { return agent.Info{Name: "stub", Kind: "stub", Enabled: true} }

// Check is always ready.
func (a *Agent) Check(context.Context) agent.Status { return agent.Status{Ready: true} }

// Run answers at once.
func (a *Agent) Run(_ context.Context, t agent.Task) (<-chan agent.Event, error) {
	a.mu.Lock()
	a.Tasks = append(a.Tasks, t)
	a.mu.Unlock()
	ch := make(chan agent.Event, 2)
	ch <- agent.Event{Kind: agent.EventUsage, Usage: &agent.Usage{InputTokens: 100, OutputTokens: 10, CostUSD: a.Cost, Turns: 1}}
	ch <- agent.Event{Kind: agent.EventDone, Text: a.Answer(t.Prompt)}
	close(ch)
	return ch, nil
}

// MCP serves the named tools, read only and answering nothing, over streamable HTTP, and
// returns the URL: enough for the bench to list ahto's tools without a lake.
func MCP(t testing.TB, tools ...string) string {
	t.Helper()
	s := mcp.NewServer(&mcp.Implementation{Name: "ahto", Version: "test"}, nil)
	for _, n := range tools {
		s.AddTool(&mcp.Tool{Name: n, InputSchema: map[string]any{"type": "object"}, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{}, nil
			})
	}
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	t.Cleanup(srv.Close)
	return srv.URL
}
