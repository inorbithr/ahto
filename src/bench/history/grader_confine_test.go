package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/internal/confine"
	"github.com/inorbithr/ahto/src/internal/confine/confinetest"
)

// needConfinement skips (loudly), or fails in the confinement job, where the host cannot
// confine a command.
func needConfinement(t *testing.T) {
	t.Helper()
	if err := CheckGraderConfinement(context.Background(), true); err != nil {
		confinetest.SkipOrFail(t, err)
	}
}

// fakeHome stands for the user's home: a folder with a canary an ssh key would be in, and a
// clone beside it (the grader's) with a link to the canary.
func fakeHome(t *testing.T) (home, canary, clone string) {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, clone = filepath.Join(tmp, "fakehome"), filepath.Join(tmp, "clone")
	canary = filepath.Join(home, ".ssh", "id")
	for _, d := range []string{filepath.Dir(canary), clone} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for p, c := range map[string]string{canary: "canary", filepath.Join(clone, "code.txt"): "code"} {
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(canary, filepath.Join(clone, "link")); err != nil {
		t.Fatal(err)
	}
	return home, canary, clone
}

// The same through the bench's own grader (runGrader): its script cannot read or list the
// fake home, which the bench is told to keep out of every view.
func TestRunGraderHidesTheHome(t *testing.T) {
	needConfinement(t)
	home, canary, clone := fakeHome(t)
	task := Task{ID: "h", Family: Fix, TestCmd: fmt.Sprintf(`! cat %[1]s 2>/dev/null && ! ls %[2]s 2>/dev/null && ! cat link 2>/dev/null && ! (echo x > %[1]s) 2>/dev/null && cat code.txt && echo ok > out.txt`, canary, home)}
	b := &bench{f: RunOptions{Lake: t.TempDir(), GraderNetworkOpen: true}, hide: []string{home}}
	if ans, ok := b.runGrader(context.Background(), task, clone); !ok {
		t.Fatalf("the grader saw the home, or did not run: %s", ans)
	}
	if b, _ := os.ReadFile(filepath.Join(clone, "out.txt")); string(b) != "ok\n" {
		t.Errorf("the grader could not write its clone: %q", b)
	}
	if b, _ := os.ReadFile(canary); string(b) != "canary" {
		t.Errorf("the canary is now %q", b)
	}
}

// The setup check passes where the view works, and says why where it does not.
func TestCheckGraderConfinement(t *testing.T) {
	if err := CheckGraderConfinement(context.Background(), false); err != nil {
		if errors.Is(err, confine.ErrNoConfinement) {
			confinetest.SkipOrFail(t, err)
		}
		t.Fatal(err)
	}
}

// The grader's toolchain is resolved once: its PATH holds the tools' own folders and the
// system's, GOROOT is the tool's, nothing of mise is in its environment or its view, and the
// resolved go runs in the view.
func TestGraderToolchainIsResolvedNotMise(t *testing.T) {
	needConfinement(t)
	ctx := context.Background()
	t.Setenv("MISE_DATA_DIR", "/real/mise/data")
	t.Setenv("MISE_CONFIG_DIR", "/real/mise/config")
	dir := t.TempDir()
	tc, err := resolveToolchain(ctx, "", dir, os.Environ())
	if err != nil {
		t.Skipf("no go to resolve here: %v", err)
	}
	if len(tc.bins) == 0 || !strings.HasPrefix(tc.path(), tc.bins[0]+":") || !strings.HasSuffix(tc.path(), confine.SystemPath) {
		t.Errorf("PATH %q", tc.path())
	}
	for _, d := range tc.bins {
		if strings.Contains(d, "shims") {
			t.Errorf("a mise shim folder is on the PATH: %s", d)
		}
		found := false
		for _, r := range tc.ro {
			found = found || confine.Covers(r, d)
		}
		if !found {
			t.Errorf("PATH folder %s is not in the view", d)
		}
	}
	if _, err := (confine.View{RO: tc.ro}).Clean(confine.HostHomes()); err != nil {
		t.Errorf("the toolchain view holds the home: %v", err)
	}
	env := graderEnv(os.Environ(), Task{}, "/h", tc, false)
	for _, kv := range env {
		if strings.HasPrefix(kv, "MISE_") {
			t.Errorf("%s reached the grader", kv)
		}
	}
	task := Task{ID: "tc", Family: Fix, TestCmd: `go version >/dev/null && test "$GOROOT" = "$(go env GOROOT)" && test -z "${MISE_DATA_DIR-}" && ! command -v mise >/dev/null`}
	b := &bench{f: RunOptions{Lake: t.TempDir(), GraderNetworkOpen: true}}
	if ans, ok := b.runGrader(ctx, task, dir); !ok {
		t.Errorf("go did not run in the view: %s", ans)
	}
}

func TestRecordSaysTheGraderNetworkWasOpen(t *testing.T) {
	for open, want := range map[bool]bool{true: true, false: false} {
		b, _ := json.Marshal(Record{Task: "t", GraderNetworkOpen: open})
		if got := strings.Contains(string(b), `"grader_network_open":true`); got != want {
			t.Errorf("open=%v: %s", open, b)
		}
	}
}

// -bench-home: the run is refused unless the user's home is the bench's own.
func TestCheckBenchHome(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	mk := func(rel ...string) string {
		p := filepath.Join(append([]string{root}, rel...)...)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	home, cfg, other := mk("bench"), mk("bench", "cfg"), mk("other")
	if err := checkBenchHome(home, home, home, cfg); err != nil {
		t.Errorf("a clean bench home: %v", err)
	}
	for name, err := range map[string]error{
		"no flag":             checkBenchHome("", home, home, cfg),
		"HOME elsewhere":      checkBenchHome(home, other, home, cfg),
		"passwd home":         checkBenchHome(home, home, other, cfg),
		"no config dir":       checkBenchHome(home, home, home, ""),
		"config elsewhere":    checkBenchHome(home, home, home, other),
		"relative bench home": checkBenchHome("bench", home, home, cfg),
		"missing bench home":  checkBenchHome(filepath.Join(root, "nope"), home, home, cfg),
	} {
		if err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for _, c := range []string{".ssh", ".aws", ".claude", ".claude.json", ".config/gh", ".netrc"} {
		p := filepath.Join(home, c)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := checkBenchHome(home, home, home, cfg)
		if err == nil || !strings.Contains(err.Error(), p) {
			t.Errorf("%s in the home: %v", c, err)
		}
		_ = os.Remove(p)
	}
	// The config folder may itself be ~/.claude: it is the bench's own sign-in.
	own := mk("bench", ".claude")
	if err := checkBenchHome(home, home, home, own); err != nil {
		t.Errorf("CLAUDE_CONFIG_DIR=~/.claude: %v", err)
	}
}

// A fix task with a real agent needs -bench-home; stubbed agents and a peer-only run do not.
func TestSetupBenchHomeAppliesToRealAgentsOnTheHost(t *testing.T) {
	fix := []Task{{ID: "f", Family: Fix}}
	look := []Task{{ID: "l", Family: Lookup}}
	for name, c := range map[string]struct {
		b    *bench
		ts   []Task
		fail bool
	}{
		"real agent, fix":   {&bench{f: RunOptions{Arms: []string{FilesGit}}}, fix, true},
		"stubbed agent":     {&bench{f: RunOptions{Arms: []string{FilesGit}, NewAgent: func(map[string]agent.MCPServer) (agent.Agent, error) { return nil, nil }}}, fix, false},
		"no fix task":       {&bench{f: RunOptions{Arms: []string{FilesGit}}}, look, false},
		"peer only":         {&bench{f: RunOptions{Arms: []string{FilesGitAhto}, FixPeer: FixPeer{Peer: "p"}}}, fix, false},
		"peer and host arm": {&bench{f: RunOptions{Arms: []string{FilesGit, FilesGitAhto}, FixPeer: FixPeer{Peer: "p"}}}, fix, true},
	} {
		if err := c.b.setupBenchHome(c.ts); (err != nil) != c.fail {
			t.Errorf("%s: %v", name, err)
		}
	}
}
