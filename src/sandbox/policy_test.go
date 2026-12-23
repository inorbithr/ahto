//go:build unix

package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestPolicy proves what Resolve and Validate refuse, and that a good policy passes.
func TestPolicy(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := func(name string) string {
		d := filepath.Join(base, name)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		return d
	}
	home, work, tools := dir("home"), dir("work"), dir("tools")
	secret, hooks, sub := dir("work/secret"), dir("work/hooks"), dir("work/hooks/sub")
	data, keys := dir("xdg/ahto"), dir("keys")
	inData, inKeys := dir("xdg/ahto/p2p"), dir("keys/node")
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "xdg"))
	link := filepath.Join(base, "link")
	if err := os.Symlink(work, link); err != nil {
		t.Fatal(err)
	}
	toData := filepath.Join(work, "todata")
	if err := os.Symlink(data, toData); err != nil {
		t.Fatal(err)
	}

	// hooks lies inside work: read only there.
	good := Policy{Version: PolicyVersion, Read: []string{tools, hooks}, Write: []string{link}, Hide: []string{secret}, Egress: []string{"proxy.golang.org"}, Ports: []uint16{443}}
	got, err := good.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Write) != 1 || got.Write[0] != work {
		t.Fatalf("write = %v, want the link's target %s", got.Write, work)
	}
	if err := got.Validate(keys); err != nil {
		t.Fatal(err)
	}
	if err := good.Validate(keys); err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Errorf("unresolved link: %v", err)
	}

	for name, c := range map[string]struct {
		change func(*Policy)
		want   string
	}{
		"version":            {func(p *Policy) { p.Version = 2 }, "version 2"},
		"no version":         {func(p *Policy) { p.Version = 0 }, "version 0"},
		"relative":           {func(p *Policy) { p.Read = []string{"tools"} }, "not absolute"},
		"unclean":            {func(p *Policy) { p.Read = []string{work + "/../tools"} }, "not clean"},
		"missing":            {func(p *Policy) { p.Read = []string{base + "/none"} }, "none"},
		"write root":         {func(p *Policy) { p.Write = []string{"/"} }, "root"},
		"write home":         {func(p *Policy) { p.Write = []string{home} }, "whole home"},
		"write above":        {func(p *Policy) { p.Write = []string{base} }, "whole home"},
		"data":               {func(p *Policy) { p.Read = []string{data} }, "keys and data"},
		"in data":            {func(p *Policy) { p.Write = []string{inData} }, "keys and data"},
		"link to data":       {func(p *Policy) { p.Read = []string{toData} }, "keys and data"},
		"holds data":         {func(p *Policy) { p.Read = []string{filepath.Join(base, "xdg")} }, "keys and data"},
		"keys":               {func(p *Policy) { p.Read = []string{inKeys} }, "keys and data"},
		"write /tmp":         {func(p *Policy) { p.Write = []string{"/tmp"} }, "whole of /tmp"},
		"write /var/tmp":     {func(p *Policy) { p.Write = []string{"/var/tmp"} }, "whole of /var/tmp"},
		"write in read only": {func(p *Policy) { p.Read, p.Write = []string{hooks}, []string{work, sub} }, "which is read only"},
		"read and write":     {func(p *Policy) { p.Read = []string{work} }, "which is read only"},
		"hide outside":       {func(p *Policy) { p.Hide = []string{keys} }, "not inside read or write"},
		"under hide":         {func(p *Policy) { p.Read, p.Hide = []string{secret}, []string{secret} }, "inside the hidden"},
		"wildcard":           {func(p *Policy) { p.Egress = []string{"*.example.org"} }, "wildcard"},
		"address":            {func(p *Policy) { p.Egress = []string{"10.0.0.1"} }, "address"},
		"port":               {func(p *Policy) { p.Ports = []uint16{0} }, "not a port"},
		"negative":           {func(p *Policy) { p.Procs = -1 }, "0 or more"},
	} {
		p := Policy{Version: PolicyVersion, Read: []string{tools}, Write: []string{work}}
		c.change(&p)
		// As a builder does it: links first, then the rules.
		r, err := p.Resolve()
		if err == nil {
			err = r.Validate(keys)
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	for _, whole := range []string{"/proc", "/sys", "/dev/shm"} {
		if !exists(whole) {
			continue
		}
		p := Policy{Version: PolicyVersion, Write: []string{whole}}
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "whole") {
			t.Errorf("%s: %v", whole, err)
		}
	}
}

// TestPolicyNamedWays proves the fields that open something: a sealed name need not
// exist but its links are followed, and a socket is a socket outside ahto's folders.
func TestPolicyNamedWays(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	work, file := filepath.Join(base, "work"), filepath.Join(base, "file")
	if err := errors.Join(os.Mkdir(work, 0o700), os.WriteFile(file, nil, 0o600),
		os.Symlink(work, filepath.Join(base, "link"))); err != nil {
		t.Skip(err)
	}
	p, err := Policy{Version: PolicyVersion, Write: []string{work},
		Sealed: []string{filepath.Join(base, "link", "a", "b")}}.Resolve()
	if want := filepath.Join(work, "a", "b"); err != nil || !slices.Equal(p.Sealed, []string{want}) {
		t.Fatalf("sealed = %v, %v; want %s", p.Sealed, err, want)
	}
	if err := p.Validate(); err != nil {
		t.Error(err)
	}
	if _, err := (Policy{Sealed: []string{file + "/under"}}).Resolve(); err == nil {
		t.Error("a name below a file was taken")
	}
	for name, bad := range map[string]Policy{
		"local port 0":       {LocalPorts: []uint16{0}},
		"socket is a file":   {Sockets: []string{file}},
		"socket is missing":  {Sockets: []string{filepath.Join(base, "none")}},
		"sealed is a link":   {Sealed: []string{filepath.Join(base, "link", "x")}},
		"sealed is relative": {Sealed: []string{"x"}},
	} {
		bad.Version = PolicyVersion
		if err := bad.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestPolicySealed proves a sealed name need not exist, keeps its own name when it is a
// link, and has the links of its folder followed.
func TestPolicySealed(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	work, file := filepath.Join(base, "work"), filepath.Join(base, "file")
	if err := errors.Join(os.Mkdir(work, 0o700), os.WriteFile(file, nil, 0o600),
		os.Symlink(work, filepath.Join(base, "link")), os.Symlink("none", filepath.Join(work, "dangling"))); err != nil {
		t.Skip(err)
	}
	p, err := Policy{Version: PolicyVersion, Write: []string{work},
		Sealed: []string{filepath.Join(base, "link", "a", "b"), filepath.Join(work, "dangling")}}.Resolve()
	want := []string{filepath.Join(work, "a", "b"), filepath.Join(work, "dangling")}
	if err != nil || !slices.Equal(p.Sealed, want) {
		t.Fatalf("sealed = %v, %v; want %v", p.Sealed, err, want)
	}
	if err := p.Validate(); err != nil {
		t.Error(err)
	}
	if _, err := (Policy{Sealed: []string{file + "/under"}}).Resolve(); err == nil {
		t.Error("a name below a file was taken")
	}
	for name, path := range map[string]string{"under a link": filepath.Join(base, "link", "x"), "relative": "x"} {
		if err := (Policy{Version: PolicyVersion, Sealed: []string{path}}).Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestPolicyOwnTempFolder proves no policy writes the whole of $TMPDIR, only a folder
// below it.
func TestPolicyOwnTempFolder(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The home folder is outside $TMPDIR, so the refusal below has no other cause.
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	tmp := filepath.Join(base, "tmp")
	if err := os.MkdirAll(filepath.Join(tmp, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp+"/")
	if err := (Policy{Version: PolicyVersion, Write: []string{tmp}}).Validate(); err == nil {
		t.Error("the whole of $TMPDIR was taken")
	}
	if err := (Policy{Version: PolicyVersion, Write: []string{filepath.Join(tmp, "run")}}).Validate(); err != nil {
		t.Error(err)
	}
}
