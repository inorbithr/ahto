package history

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/agent"
)

// init makes the test binary its own probe: run inside the grader's view it tries one thing
// and exits 0 when that worked, 1 when it did not. The tests bind the binary read-only into
// the view, so no tool of the host is needed (no nc, no python).
func init() {
	if os.Getenv("AHTO_TEST_PROBE") != "1" || len(os.Args) != 3 {
		return
	}
	var err error
	switch os.Args[1] {
	case "read":
		_, err = os.ReadFile(os.Args[2])
	case "write":
		err = os.WriteFile(os.Args[2], []byte("x"), 0o600)
	case "list":
		_, err = os.ReadDir(os.Args[2])
	case "connect":
		var c net.Conn
		if c, err = net.Dial("unix", os.Args[2]); err == nil {
			_ = c.Close()
		}
	}
	if err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// world is a stand-in for the user's machine: fakeHome is the "real home" (it holds a canary
// an ssh key and a Claude token would be in), clone and home are the grader's.
type world struct {
	fakeHome, canary, clone, home string
	v                             view
	env                           []string
}

func newWorld(t *testing.T) world {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := world{fakeHome: filepath.Join(tmp, "fakehome"), clone: filepath.Join(tmp, "clone"), home: filepath.Join(tmp, "clone.home")}
	w.canary = filepath.Join(w.fakeHome, ".ssh", "id")
	for _, d := range []string{filepath.Dir(w.canary), filepath.Join(w.fakeHome, ".claude"), w.clone, filepath.Join(w.home, "tmp")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for p, c := range map[string]string{w.canary: "canary", filepath.Join(w.fakeHome, ".claude", "token"): "tok", filepath.Join(w.clone, "code.txt"): "code"} {
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(w.canary, filepath.Join(w.clone, "link")); err != nil { // the agent can leave a link in the clone
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if w.v, err = (view{rw: []string{w.clone, w.home}, ro: []string{exe}, root: root}).clean([]string{w.fakeHome}); err != nil {
		t.Fatal(err)
	}
	w.v.root = root
	w.env = []string{"PATH=" + systemPath, "AHTO_TEST_PROBE=1"}
	return w
}

// probe is the exit code of the test binary run in the view to do what on path (0 worked,
// 1 refused). It skips where the platform has no confinement.
func (w world) probe(t *testing.T, open bool, what, path string) int {
	t.Helper()
	exe, _ := os.Executable()
	cmd, err := graderCmd(context.Background(), fmt.Sprintf("%q %s %q", exe, what, path), w.clone, w.env, w.v, open)
	if err != nil {
		t.Skipf("no confinement here: %v", err)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	code, err := runCode(cmd)
	if err != nil {
		t.Fatalf("%s %s: the grader's view did not start: %v: %s", what, path, err, out.String())
	}
	if code > 1 {
		t.Fatalf("%s %s: exit %d: %s", what, path, code, out.String())
	}
	return code
}

// A command run the way the grader is run can use its clone and its HOME, and can neither
// read, list nor write anything of the user's home, not even through a link in the clone.
func TestGraderViewHidesTheHome(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		what, path string
		want       int
	}{
		{"read", filepath.Join(w.clone, "code.txt"), 0}, // controls: the view works
		{"write", filepath.Join(w.clone, "new.txt"), 0},
		{"write", filepath.Join(w.home, "tmp", "x"), 0},
		{"list", w.clone, 0},
		{"read", w.canary, 1}, // the home is hidden
		{"read", filepath.Join(w.fakeHome, ".claude", "token"), 1},
		{"read", filepath.Join(w.clone, "link"), 1}, // a link in the clone to it
		{"list", w.fakeHome, 1},
		{"write", w.canary, 1},
		{"write", filepath.Join(w.fakeHome, "planted"), 1},
		{"write", filepath.Join(w.fakeHome, ".ssh", "authorized_keys"), 1},
	} {
		if got := w.probe(t, false, c.what, c.path); got != c.want {
			t.Errorf("%s %s: exit %d, want %d", c.what, strings.TrimPrefix(c.path, filepath.Dir(w.fakeHome)), got, c.want)
		}
	}
	if b, _ := os.ReadFile(w.canary); string(b) != "canary" {
		t.Errorf("the canary is now %q", b)
	}
	for _, p := range []string{filepath.Join(w.fakeHome, "planted"), filepath.Join(w.fakeHome, ".ssh", "authorized_keys")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s was written", p)
		}
	}
	if got := w.probe(t, true, "read", w.canary); got != 1 { // the open network does not open the files
		t.Errorf("with the network open the canary was read (exit %d)", got)
	}
}

// The same through the bench's own grader (runGrader): its script cannot read or list the
// fake home, which the bench is told to keep out of every view.
func TestRunGraderHidesTheHome(t *testing.T) {
	w := newWorld(t)
	task := Task{ID: "h", Family: Fix, TestCmd: fmt.Sprintf(`! cat %[1]s 2>/dev/null && ! ls %[2]s 2>/dev/null && ! cat link 2>/dev/null && cat code.txt && echo ok > out.txt`, w.canary, w.fakeHome)}
	b := &bench{f: RunOptions{Lake: t.TempDir(), GraderNetworkOpen: true}, hide: []string{w.fakeHome}}
	if ans, ok := b.runGrader(context.Background(), task, w.clone); !ok {
		t.Fatalf("the grader saw the home, or did not run: %s", ans)
	}
	if b, _ := os.ReadFile(filepath.Join(w.clone, "out.txt")); string(b) != "ok\n" {
		t.Errorf("the grader could not write its clone: %q", b)
	}
}

// A toolchain folder that is, or holds, the user's home is refused: the view would show it.
func TestViewRefusesAFolderThatHoldsTheHome(t *testing.T) {
	w := newWorld(t)
	for _, ro := range []string{w.fakeHome, filepath.Dir(w.fakeHome), "/"} {
		if _, err := (view{ro: []string{ro}}).clean([]string{w.fakeHome}); err == nil {
			t.Errorf("a read-only %s was accepted", ro)
		}
	}
	if _, err := (view{ro: []string{w.clone}}).clean([]string{w.fakeHome}); err != nil {
		t.Errorf("a folder beside the home was refused: %v", err)
	}
	if _, err := (view{rw: []string{filepath.Join(w.fakeHome, ".ssh")}}).clean([]string{w.fakeHome}); err != nil {
		t.Errorf("a folder below the home (a work folder there) was refused: %v", err)
	}
}

// The setup check passes where the view works, and says why where it does not.
func TestCheckGraderConfinement(t *testing.T) {
	if err := CheckGraderConfinement(context.Background(), false); err != nil {
		t.Fatal(err)
	}
}

// The grader's toolchain is resolved once: its PATH holds the tools' own folders and the
// system's, GOROOT is the tool's, nothing of mise is in its environment or its view, and the
// resolved go runs in the view.
func TestGraderToolchainIsResolvedNotMise(t *testing.T) {
	ctx := context.Background()
	t.Setenv("MISE_DATA_DIR", "/real/mise/data")
	t.Setenv("MISE_CONFIG_DIR", "/real/mise/config")
	dir := t.TempDir()
	tc, err := resolveToolchain(ctx, "", dir, os.Environ())
	if err != nil {
		t.Skipf("no go to resolve here: %v", err)
	}
	if len(tc.bins) == 0 || !strings.HasPrefix(tc.path(), tc.bins[0]+":") || !strings.HasSuffix(tc.path(), systemPath) {
		t.Errorf("PATH %q", tc.path())
	}
	for _, d := range tc.bins {
		if strings.Contains(d, "shims") {
			t.Errorf("a mise shim folder is on the PATH: %s", d)
		}
		found := false
		for _, r := range tc.ro {
			found = found || covers(r, d)
		}
		if !found {
			t.Errorf("PATH folder %s is not in the view", d)
		}
	}
	if _, err := (view{ro: tc.ro}).clean(hostHomes()); err != nil {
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
