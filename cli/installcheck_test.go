package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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
		{"v0.2.2-3-gabc1234-dirty", "text", true, true},
		{"v0.2.2-3-gabc1234-dirty", "json", true, false},
		{"v0.2.2-3-gabc1234-dirty", "text", false, false},
	} {
		if got := sourceBuildWarning(c.version, c.output, c.terminal) != ""; got != c.warn {
			t.Errorf("%+v: warning %v", c, got)
		}
	}
}
