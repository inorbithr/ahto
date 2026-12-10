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
		"config is the home":  checkBenchHome(home, home, home, home),
		"relative bench home": checkBenchHome("bench", home, home, cfg),
		"missing bench home":  checkBenchHome(filepath.Join(root, "nope"), home, home, cfg),
		"the root":            checkBenchHome("/", home, home, cfg),
		"a folder above":      checkBenchHome(root, home, home, cfg), // the real home is under -bench-home
		"root, root home":     checkBenchHome("/", "/", "/", cfg),
	} {
		if err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for _, c := range credentialPaths {
		p := filepath.Join(home, filepath.FromSlash(c))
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
	// CLAUDE_CONFIG_DIR is not a place a credential lives, nor under one, even a folder that
	// does not exist yet and even through a link.
	for _, c := range credentialPaths {
		for _, rel := range []string{c, c + "/inner"} {
			p := filepath.Join(home, filepath.FromSlash(rel))
			if err := os.MkdirAll(p, 0o700); err != nil {
				continue // a path under a file made above
			}
			err := checkBenchHome(home, home, home, p)
			if err == nil {
				t.Errorf("CLAUDE_CONFIG_DIR=~/%s was accepted", rel)
			}
			_ = os.RemoveAll(filepath.Join(home, strings.SplitN(c, "/", 2)[0]))
		}
	}
	link := filepath.Join(home, "innocent")
	if err := os.Symlink(mk("bench", ".ssh"), link); err != nil {
		t.Fatal(err)
	}
	if err := checkBenchHome(home, home, home, link); err == nil {
		t.Error("CLAUDE_CONFIG_DIR through a link to ~/.ssh was accepted")
	}
}

// Every fix run is checked, whatever its agent and wherever its arm runs: a stubbed agent and a
// peer-only run are not exempt. Only a run with no fix task is not.
func TestSetupBenchHomeAppliesToEveryFixRun(t *testing.T) {
	fix := []Task{{ID: "f", Family: Fix}}
	look := []Task{{ID: "l", Family: Lookup}}
	stub := func(map[string]agent.MCPServer) (agent.Agent, error) { return nil, nil }
	for name, c := range map[string]struct {
		b    *bench
		ts   []Task
		fail bool
	}{
		"real agent, fix":   {&bench{f: RunOptions{Arms: []string{FilesGit}}}, fix, true},
		"stubbed agent":     {&bench{f: RunOptions{Arms: []string{FilesGit}, NewAgent: stub}}, fix, true},
		"no fix task":       {&bench{f: RunOptions{Arms: []string{FilesGit}}}, look, false},
		"peer only":         {&bench{f: RunOptions{Arms: []string{FilesGitAhto}, FixPeer: FixPeer{Peer: "p"}}}, fix, true},
		"peer and host arm": {&bench{f: RunOptions{Arms: []string{FilesGit, FilesGitAhto}, FixPeer: FixPeer{Peer: "p"}}}, fix, true},
		"scratch arm":       {&bench{f: RunOptions{Arms: []string{FilesGitAhto}, ScratchLake: "x"}}, fix, true},
	} {
		if err := c.b.setupBenchHome(c.ts); (err != nil) != c.fail {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A symbolic link where the grader's HOME goes (planted by the agent in a folder it may write)
// is never bound read-write: the run is refused and what the link points at is untouched.
func TestPlantedHomeSymlinkIsRefused(t *testing.T) {
	unconfinedForTest(t) // refusals come before any confinement
	secret, _ := filepath.EvalSymlinks(t.TempDir())
	canary := filepath.Join(secret, "canary")
	if err := os.WriteFile(canary, []byte("canary"), 0o600); err != nil {
		t.Fatal(err)
	}
	clone, _ := filepath.EvalSymlinks(t.TempDir())
	task := Task{ID: "p", Family: Fix, TestCmd: "echo pwned > " + canary + "; touch " + secret + "/new"}
	check := func(what string, ans string, ok bool) {
		t.Helper()
		if ok {
			t.Errorf("%s: the grader ran with a planted link: %s", what, ans)
		}
		if b, _ := os.ReadFile(canary); string(b) != "canary" {
			t.Errorf("%s: the canary is now %q", what, b)
		}
		if _, err := os.Stat(filepath.Join(secret, "new")); err == nil {
			t.Errorf("%s: a file was made in the linked folder", what)
		}
	}
	// 1. the prefetched HOME is replaced by a link to the secret folder.
	graderLangs["fake"] = graderLang{prefetch: `echo fetched > "$HOME/dep"`}
	defer delete(graderLangs, "fake")
	task.Lang = "fake"
	b := &bench{f: RunOptions{Lake: t.TempDir(), Work: t.TempDir(), GraderNetworkOpen: true}}
	if err := b.prefetchFix(context.Background(), task, clone); err != nil {
		t.Fatal(err)
	}
	root := b.homes[clone]
	if err := os.RemoveAll(filepath.Join(root, "prefetch")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "prefetch")); err != nil {
		t.Fatal(err)
	}
	ans, ok := b.runGrader(context.Background(), task, clone)
	check("prefetch replaced", ans, ok)
	if !strings.Contains(ans, "symbolic link") {
		t.Errorf("refusal: %q", ans)
	}
	// 2. nothing was prefetched; the link sits where the home will be made.
	task.Lang = ""
	root, err := b.homeRootFor(clone)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "home")); err != nil {
		t.Fatal(err)
	}
	ans, ok = b.runGrader(context.Background(), task, clone)
	check("home planted", ans, ok)
	// 3. the view itself refuses a read-write path that is a link.
	if _, err := b.newView(clone, filepath.Join(filepath.Dir(root), "x"), toolchain{}); err == nil {
		t.Error("a missing home was accepted")
	}
	lnk := filepath.Join(t.TempDir(), "lnk")
	if err := os.Symlink(secret, lnk); err != nil {
		t.Fatal(err)
	}
	if _, err := b.newView(clone, lnk, toolchain{}); err == nil {
		t.Error("newView bound a symlinked HOME")
	}
	if _, err := b.newView(lnk, clone, toolchain{}); err == nil {
		t.Error("newView bound a symlinked clone")
	}
	if len(b.homes) != 0 {
		t.Errorf("homes left: %v", b.homes)
	}
}

// With a real confiner too: a link to a secret folder at the home's place never reaches the view.
func TestPlantedHomeSymlinkNeverReachesTheConfinedGrader(t *testing.T) {
	needConfinement(t)
	secret, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.WriteFile(filepath.Join(secret, "canary"), []byte("canary"), 0o600); err != nil {
		t.Fatal(err)
	}
	clone, _ := filepath.EvalSymlinks(t.TempDir())
	b := &bench{f: RunOptions{Lake: t.TempDir(), Work: t.TempDir(), GraderNetworkOpen: true}, hide: []string{secret}}
	root, err := b.homeRootFor(clone)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "home")); err != nil {
		t.Fatal(err)
	}
	ans, ok := b.runGrader(context.Background(), Task{ID: "p", Family: Fix, TestCmd: "echo pwned > " + filepath.Join(secret, "canary")}, clone)
	if ok {
		t.Errorf("the grader ran: %s", ans)
	}
	if got, _ := os.ReadFile(filepath.Join(secret, "canary")); string(got) != "canary" {
		t.Errorf("the canary is now %q", got)
	}
}

// writeUnder never follows a link the agent made, in a folder of the path or at the file.
func TestWriteUnderRefusesLinksAndHardLinks(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	clone := filepath.Join(root, "clone")
	outside := filepath.Join(root, "outside")
	for _, d := range []string{clone, outside, filepath.Join(clone, "pkg")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	victim := filepath.Join(outside, "victim")
	if err := os.WriteFile(victim, []byte("victim"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func() string { b, _ := os.ReadFile(victim); return string(b) }
	if err := writeUnder(clone, "pkg/new_test.go", []byte("ok")); err != nil {
		t.Fatalf("a plain write: %v", err)
	}
	if err := writeUnder(clone, "a/b/c_test.go", []byte("deep")); err != nil {
		t.Fatalf("a write that makes folders: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(clone, "a", "b", "c_test.go")); string(b) != "deep" {
		t.Errorf("deep file: %q", b)
	}
	if err := writeUnder(clone, "pkg/new_test.go", []byte("again")); err != nil {
		t.Errorf("an overwrite of a plain file: %v", err)
	}
	// a link at the test path
	if err := os.Symlink(victim, filepath.Join(clone, "pkg", "x_test.go")); err != nil {
		t.Fatal(err)
	}
	// a link as a folder of the path
	if err := os.Symlink(outside, filepath.Join(clone, "linkdir")); err != nil {
		t.Fatal(err)
	}
	// a dangling link to a file that does not exist yet
	if err := os.Symlink(filepath.Join(outside, "fresh"), filepath.Join(clone, "pkg", "dangling_test.go")); err != nil {
		t.Fatal(err)
	}
	// a hard link to a file outside
	if err := os.Link(victim, filepath.Join(clone, "pkg", "hard_test.go")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	for _, rel := range []string{"pkg/x_test.go", "linkdir/victim", "linkdir/new", "pkg/dangling_test.go", "pkg/hard_test.go", "../outside/victim", "/etc/passwd", ""} {
		if err := writeUnder(clone, rel, []byte("pwned")); err == nil {
			t.Errorf("%q was written", rel)
		}
	}
	if read() != "victim" {
		t.Errorf("the file outside the clone is now %q", read())
	}
	if _, err := os.Stat(filepath.Join(outside, "fresh")); err == nil {
		t.Error("a dangling link was followed and its target made")
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); err == nil {
		t.Error("a file was made through a linked folder")
	}
}

// After the agent has run (or setup has resolved every toolchain) a toolchain that was not
// resolved before is an error, not a mise run in the agent's clone; a resolved one still serves.
func TestToolchainIsNeverResolvedAfterTheAgent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	b := &bench{}
	if _, err := b.toolchainOf(ctx, Task{Lang: "unknown"}, dir); err != nil {
		t.Fatalf("before the agent: %v", err) // a language with no tools resolves to nothing
	}
	b.sealToolchains()
	if _, err := b.toolchainOf(ctx, Task{Lang: "unknown"}, dir); err != nil {
		t.Errorf("a language resolved at setup is served from the cache: %v", err)
	}
	for _, lang := range []string{"", Python, Rust} {
		_, err := b.toolchainOf(ctx, Task{Lang: lang}, dir)
		if !errors.Is(err, ErrToolchainSealed) {
			t.Errorf("lang %q after the agent: %v", lang, err)
		}
	}
	// A planted mise on the PATH is never run: the call fails before any lookup.
	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(filepath.Join(bin, "mise"), []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755); err != nil { //nolint:gosec // a test script
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, _ = b.toolchainOf(ctx, Task{Lang: ""}, dir)
	if _, err := os.Stat(marker); err == nil {
		t.Error("mise ran after the agent")
	}
}
