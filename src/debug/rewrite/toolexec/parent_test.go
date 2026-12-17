package toolexec

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func writeFile(t *testing.T, base, rel, body string) string {
	t.Helper()
	p := filepath.Join(base, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestReplacedModuleNotSelected: with the main module's directory known (from the parent go
// command), a package of a module pulled in with a local replace is not rewritten on an
// empty package list, while the main module's own packages are (#784).
func TestReplacedModuleNotSelected(t *testing.T) {
	base := t.TempDir()
	writeFile(t, base, "app/go.mod", "module example.com/app\n")
	own := writeFile(t, base, "app/svc/svc.go", "package svc\n")
	dep := writeFile(t, base, "dep/pkg/pkg.go", "package pkg\n")
	writeFile(t, base, "dep/go.mod", "module example.com/dep\n")

	// Without the main module directory the replaced module looks like the main one.
	if got, _ := Selected(Config{}, []string{dep}); !got {
		t.Fatal("setup: the replaced module is expected to be selected without a directory")
	}
	c := Config{Dir: mainModuleDir(filepath.Join(base, "app", "svc"), "")}
	if c.Dir != filepath.Join(base, "app") {
		t.Fatalf("module root %q", c.Dir)
	}
	if got, path := Selected(c, []string{own}); !got || path != "example.com/app/svc" {
		t.Errorf("own package: %v %q", got, path)
	}
	if got, _ := Selected(c, []string{dep}); got {
		t.Error("a replaced module is selected")
	}
}

// TestMainModuleDir: the nearest go.mod above go's directory is the main module, unless a
// workspace applies (several main modules), then the old rule is kept (#784).
func TestMainModuleDir(t *testing.T) {
	base := t.TempDir()
	writeFile(t, base, "go.mod", "module example.com/unrelated\n")
	writeFile(t, base, "app/go.mod", "module example.com/app\n")
	sub := filepath.Join(base, "app", "cmd")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := mainModuleDir(sub, ""); got != filepath.Join(base, "app") {
		t.Errorf("nearest go.mod: %q", got)
	}
	if got := mainModuleDir(sub, "off"); got != filepath.Join(base, "app") {
		t.Errorf("GOWORK=off: %q", got)
	}
	if got := mainModuleDir(sub, filepath.Join(base, "go.work")); got != "" {
		t.Errorf("GOWORK set: %q", got)
	}
	if got := mainModuleDir("", ""); got != "" {
		t.Errorf("unknown directory: %q", got)
	}
	if got := mainModuleDir(t.TempDir(), ""); got != "" {
		t.Errorf("no go.mod above: %q", got)
	}
	writeFile(t, base, "go.work", "go 1.27\nuse ./app\n")
	if got := mainModuleDir(sub, ""); got != "" {
		t.Errorf("go.work above the directory: %q", got)
	}
	// Config that already names its packages or module is left alone.
	if c := withMainModule(Config{Dir: "/x"}); c.Dir != "/x" {
		t.Error("an explicit directory was replaced")
	}
	if c := withMainModule(Config{Packages: []string{"p"}}); c.Dir != "" {
		t.Error("a package list got a directory")
	}
}

func TestIsGoCommand(t *testing.T) {
	for exe, want := range map[string]bool{"/usr/local/go/bin/go": true, "go": true, `C:\go\bin\go.exe`: false || filepath.Separator == '\\', "/bin/sh": false, "": false, "/x/gofmt": false} {
		if got := isGoCommand(exe); got != want {
			t.Errorf("%q: %v", exe, got)
		}
	}
}

// TestParentProbes reads a real child process: its directory and executable, by /proc where
// there is one and by lsof and ps otherwise (both are exercised on every host that has them).
func TestParentProbes(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	// On a loaded CI runner starting ps can take longer than the 2 s production bound
	// (main run 50141242068, 2026-12-17: psComm ""). The test checks what the probes find,
	// not how fast, so it gives them more time. No test in this package runs in parallel.
	old := probeTimeout
	probeTimeout = 30 * time.Second
	t.Cleanup(func() { probeTimeout = old })
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), sleep, "30")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	want, _ := filepath.EvalSymlinks(dir)
	same := func(got string) bool { g, _ := filepath.EvalSymlinks(got); return g == want }
	pid := cmd.Process.Pid
	if got := parentDir(pid); !same(got) {
		t.Errorf("parentDir %q, want %q", got, want)
	}
	if got := parentExe(pid); filepath.Base(got) != "sleep" && filepath.Base(got) != "gsleep" && filepath.Base(got) != "busybox" && filepath.Base(got) != "coreutils" {
		t.Errorf("parentExe %q", got)
	}
	if _, err := exec.LookPath("lsof"); err == nil {
		if got := lsofDir(pid); !same(got) {
			t.Errorf("lsofDir %q, want %q", got, want)
		}
	}
	if _, err := exec.LookPath("ps"); err == nil {
		if got := psComm(pid); filepath.Base(got) != "sleep" && filepath.Base(got) != "gsleep" && filepath.Base(got) != "busybox" && filepath.Base(got) != "coreutils" {
			t.Errorf("psComm %q", got)
		}
	}
}
