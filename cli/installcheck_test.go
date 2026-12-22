package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/upgrade"
)

func ahtoStub(t *testing.T, dir, version string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ahto"), []byte("#!/bin/sh\necho \"ahto version "+version+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestCheckOnPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixtures are shell scripts named ahto, not ahto.exe")
	}
	root := t.TempDir()
	ahtoStub(t, filepath.Join(root, "dev"), "v0.2.2-36-gabc1234-dirty")
	ahtoStub(t, filepath.Join(root, "brew"), "v0.2.0")
	both := filepath.Join(root, "dev") + string(os.PathListSeparator) + filepath.Join(root, "brew")
	versionOf := upgrade.BinaryVersion
	c := checkOnPath("v0.2.2-36-gabc1234-dirty", both, versionOf)
	if c.Level != git.CheckWarn {
		t.Fatalf("level %s: %s", c.Level, c.Message)
	}
	for _, want := range []string{"build from source", "2 ahto on PATH", filepath.Join(root, "dev", "ahto") + " v0.2.2-36-gabc1234-dirty", filepath.Join(root, "brew", "ahto") + " v0.2.0"} {
		if !strings.Contains(c.Message, want) {
			t.Errorf("message lacks %q: %s", want, c.Message)
		}
	}
	if c := checkOnPath("v0.2.4", filepath.Join(root, "brew"), versionOf); c.Level != git.CheckOK {
		t.Errorf("one release on PATH: %s %s", c.Level, c.Message)
	}
	if c := checkOnPath("v0.2.4", both, versionOf); c.Level != git.CheckWarn {
		t.Errorf("two on PATH: %s %s", c.Level, c.Message)
	}
}

func TestSourceBuildWarning(t *testing.T) {
	for _, c := range []struct {
		version, output string
		terminal, warn  bool
	}{
		{"v0.2.4", "text", true, false},
		{"v0.2.11-rc.1", "text", true, false},
		{"v0.2.2-3-gabc1234-dirty", "text", true, true},
		{"v0.2.2-3-gabc1234-dirty", "json", true, false},
		{"v0.2.2-3-gabc1234-dirty", "text", false, false},
	} {
		if got := sourceBuildWarning(c.version, c.output, c.terminal) != ""; got != c.warn {
			t.Errorf("%+v: warning %v", c, got)
		}
	}
}

func TestWarnSourceBuildFollowsStderr(t *testing.T) {
	var buf bytes.Buffer // a log or a pipe, not a terminal
	warnSourceBuild(&buf, "v0.2.2-3-gabc1234-dirty", "text")
	if buf.Len() != 0 {
		t.Errorf("wrote to a non-terminal stderr: %q", buf.String())
	}
}

func installCheck(t *testing.T, path string) (string, error) {
	t.Helper()
	var errs bytes.Buffer
	root := &ucli.Command{Name: "ahto", ErrWriter: &errs, Commands: []*ucli.Command{InstallCheckCommand()}}
	err := root.Run(context.Background(), []string{"ahto", "install-check", path})
	return errs.String(), err
}

func TestInstallCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixtures are shell scripts named ahto, not ahto.exe")
	}
	root := t.TempDir()
	ahtoStub(t, filepath.Join(root, "release"), "v0.2.4")
	ahtoStub(t, filepath.Join(root, "edge"), "v0.3.0-edge.1")
	ahtoStub(t, filepath.Join(root, "dev"), "v0.2.2-36-gabc1234-dirty")
	broken := filepath.Join(root, "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, "ahto"), []byte("#!/bin/sh\nexit 7\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "dir", "ahto"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, path, why string // why is empty when the file may be replaced
	}{
		{"release", filepath.Join(root, "release", "ahto"), "release v0.2.4"},
		{"edge release", filepath.Join(root, "edge", "ahto"), "release v0.3.0-edge.1"},
		{"unreadable version", filepath.Join(broken, "ahto"), "cannot tell what it is"},
		{"directory", filepath.Join(root, "dir", "ahto"), "a directory"},
		{"earlier dev build", filepath.Join(root, "dev", "ahto"), ""},
		{"empty slot", filepath.Join(root, "none", "ahto"), ""},
	} {
		msg, err := installCheck(t, c.path)
		if c.why == "" {
			if err != nil {
				t.Errorf("%s: refused: %v %s", c.name, err, msg)
			}
			continue
		}
		if err == nil || !strings.Contains(msg, c.why) || !strings.Contains(msg, c.path) {
			t.Errorf("%s: err %v, message %q (want path and %q)", c.name, err, msg, c.why)
		}
	}
}
