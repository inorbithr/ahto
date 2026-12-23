//go:build unix

package agent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestOSSandboxSettings proves the sandbox is off unless asked for, and what is refused.
func TestOSSandboxSettings(t *testing.T) {
	var s Settings
	s.SetDefaults()
	if s.OSSandbox.On() || s.OSSandbox.Mode != OSSandboxOff || s.OSSandbox.Net != OSSandboxGate {
		t.Fatalf("defaults = %+v", s.OSSandbox)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	s.OSSandbox = OSSandbox{Mode: "yes", Provider: "docker", Net: "open", Read: []string{"rel"}, Write: []string{"/"},
		EgressHosts: []string{"*.example.org"}, ToolchainHosts: []string{DefaultToolchain, "1.2.3.4"}}
	err := s.Validate()
	for _, want := range []string{"os_sandbox.mode", "os_sandbox.provider", "os_sandbox.net", "os_sandbox.read[0]",
		"os_sandbox.write[0]", "os_sandbox.egress_hosts[0]", "os_sandbox.toolchain_hosts[1]"} {
		if err == nil || !strings.Contains(err.Error(), "agents."+want) {
			t.Errorf("%v, want %s", err, want)
		}
	}
}

// repo lays out the files of a repository and a linked worktree of it, as git does.
func repo(t *testing.T) (main, linked string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main, linked = filepath.Join(base, "main"), filepath.Join(base, "linked")
	for path, content := range map[string]string{
		"main/.git/HEAD":                       "ref: refs/heads/main\n",
		"main/.git/config":                     "[core]\n",
		"main/.git/objects/x":                  "",
		"main/.git/hooks/pre-commit":           "",
		"main/.git/info/exclude":               "",
		"main/.git/modules/lib/a/HEAD":         "",
		"main/.git/modules/lib/a/config":       "",
		"main/.git/modules/lib/a/hooks/h":      "",
		"main/.git/worktrees/linked/HEAD":      "ref: refs/heads/side\n",
		"main/.git/worktrees/linked/commondir": "../..\n",
		"main/.git/worktrees/linked/gitdir":    linked + "/.git\n",
		"linked/.git":                          "gitdir: " + main + "/.git/worktrees/linked\n",
		"other/.git/HEAD":                      "",
		"other/.git/objects/x":                 "",
		"run/tmp/x":                            "",
		"run/home/x":                           "",
		"home/x":                               "",
		"plain/x":                              "",
	} {
		file := filepath.Join(base, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	return main, linked
}

// TestDefaultPolicy proves what a normal checkout, a linked worktree, a run and a
// terminal tab may write, and that hooks and config are read only in both.
func TestDefaultPolicy(t *testing.T) {
	main, linked := repo(t)
	base := filepath.Dir(main)
	run := filepath.Join(base, "run")
	var set OSSandbox
	set.setDefaults()
	git := main + "/.git"
	always := []string{git + "/hooks", git + "/info", git + "/config", git + "/modules/lib/a/hooks", git + "/modules/lib/a/config"}
	for name, c := range map[string]struct {
		dir, run    string
		write, read []string
	}{
		"checkout, tab": {main, "", []string{main}, always},
		"checkout, run": {main, run, []string{main, run + "/tmp", run + "/home"}, always},
		"linked": {linked, "", []string{linked, git}, append([]string{linked + "/.git",
			git + "/worktrees/linked/commondir", git + "/worktrees/linked/gitdir"}, always...)},
		"no repository": {base + "/plain", "", []string{base + "/plain"}, nil},
	} {
		p, err := DefaultPolicy(set, Task{Dir: c.dir}, c.run, "linux")
		if err == nil {
			err = p.Validate()
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		slices.Sort(c.write)
		if !slices.Equal(p.Write, c.write) {
			t.Errorf("%s: write = %v, want %v", name, p.Write, c.write)
		}
		for _, r := range c.read {
			if !slices.Contains(p.Read, r) {
				t.Errorf("%s: read lacks %s: %v", name, r, p.Read)
			}
		}
		// A name git reads and nobody has made yet is sealed, so the program cannot make it.
		if c.read != nil && !slices.Contains(p.Sealed, git+"/config.worktree") {
			t.Errorf("%s: config.worktree can be made: %v", name, p.Sealed)
		}
		if p.Gateway != (c.run != "") || !slices.Contains(p.Egress, "proxy.golang.org") {
			t.Errorf("%s: gateway %v, egress %v", name, p.Gateway, p.Egress)
		}
	}
	// An isolated linked worktree may write the config, never the hooks; a checkout may not.
	for _, c := range []struct {
		dir    string
		config bool
	}{{linked, false}, {main, true}} {
		p, err := DefaultPolicy(set, Task{Dir: c.dir, Isolated: true}, "", "linux")
		if err != nil || slices.Contains(p.Read, git+"/config") != c.config || !slices.Contains(p.Read, git+"/hooks") {
			t.Errorf("isolated %s: %v, %v", c.dir, p.Read, err)
		}
	}

	set.Net = OSSandboxNoNet
	if p, err := DefaultPolicy(set, Task{Dir: main}, "", "darwin"); err != nil || len(p.Egress) != 0 {
		t.Errorf("net none: %v, %v", p.Egress, err)
	}
	set.Read = []string{base + "/none"}
	if _, err := DefaultPolicy(set, Task{Dir: main}, "", "linux"); err == nil {
		t.Error("a settings folder that does not exist passed")
	}
	if _, err := DefaultPolicy(OSSandbox{}, Task{Dir: main}, "", "windows"); err == nil {
		t.Error("windows has no policy")
	}
}

// TestDefaultPolicyBadGit proves a .git that points where it should not is refused.
func TestDefaultPolicyBadGit(t *testing.T) {
	main, linked := repo(t)
	base := filepath.Dir(main)
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{
		"not a git folder":   base + "/plain",
		"missing":            base + "/none",
		"another repository": base + "/other/.git",
		"another's worktree": main + "/.git/worktrees/linked",
	} {
		dir := filepath.Join(base, "plain")
		write(dir+"/.git", "gitdir: "+target+"\n")
		if _, err := DefaultPolicy(OSSandbox{}, Task{Dir: dir}, "", "linux"); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
	write(linked+"/.git", "hello\n")
	if _, err := DefaultPolicy(OSSandbox{}, Task{Dir: linked}, "", "linux"); err == nil {
		t.Error("a .git file without gitdir passed")
	}
	write(main+"/.git/commondir", base+"/other/.git\n")
	if _, err := DefaultPolicy(OSSandbox{}, Task{Dir: main}, "", "linux"); err == nil {
		t.Error("a checkout whose commondir points elsewhere passed")
	}
}
