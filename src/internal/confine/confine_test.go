package confine

import (
	"bytes"
	"context"
	"errors"
	"github.com/inorbithr/ahto/src/internal/confine/confinetest"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// init makes the test binary its own probe: run inside a view it tries one thing and exits 0
// when that worked, 1 when it did not. The tests bind the binary read-only into the view, so
// no tool of the host is needed (no nc, no python).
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
		if c, err = (&net.Dialer{}).DialContext(context.Background(), "unix", os.Args[2]); err == nil {
			_ = c.Close()
		}
	case "abstract":
		var c net.Conn
		if c, err = (&net.Dialer{}).DialContext(context.Background(), "unix", "@"+os.Args[2]); err == nil {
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
	v                             View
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
	v, err := View{RW: []string{w.clone, w.home}, RO: []string{exe}}.Clean([]string{w.fakeHome})
	if err != nil {
		t.Fatal(err)
	}
	w.v = v
	return w
}

// run is the exit code of the test binary run in the view to do what on path (0 worked, 1
// refused). It skips where the platform has no confinement.
func (w world) run(t *testing.T, open bool, what, path string) int {
	t.Helper()
	exe, _ := os.Executable()
	cmd := exec.CommandContext(context.Background(), exe, what, path) //nolint:gosec // the test's own binary
	cmd.Dir, cmd.Env = w.clone, []string{"PATH=" + SystemPath, "AHTO_TEST_PROBE=1"}
	if err := Cmd(cmd, w.v, open); err != nil {
		if errors.Is(err, ErrNoConfinement) {
			confinetest.SkipOrFail(t, err)
		}
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		return 1
	}
	t.Fatalf("%s %s: the view did not run the probe: %v: %s", what, path, err, out.String())
	return -1
}

// A command run in the view can use its clone and its HOME, and can neither read, list nor
// write anything of the user's home, not even through a link in the clone.
func TestViewHidesTheHome(t *testing.T) {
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
		if got := w.run(t, false, c.what, c.path); got != c.want {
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
	if got := w.run(t, true, "read", w.canary); got != 1 { // the open network does not open the files
		t.Errorf("with the network open the canary was read (exit %d)", got)
	}
}

// The read-only folders are read-only: a write into one fails whatever its mode.
func TestViewReadOnlyIsReadOnly(t *testing.T) {
	w := newWorld(t)
	tool := filepath.Join(filepath.Dir(w.clone), "tool")
	if err := os.MkdirAll(tool, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tool, "go"), []byte("bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	v, err := View{RW: []string{w.clone}, RO: []string{exe, tool}}.Clean([]string{w.fakeHome})
	if err != nil {
		t.Fatal(err)
	}
	w.v = v
	for _, c := range []struct {
		what, path string
		want       int
	}{{"read", filepath.Join(tool, "go"), 0}, {"write", filepath.Join(tool, "go"), 1}, {"write", filepath.Join(tool, "new"), 1}} {
		if got := w.run(t, false, c.what, c.path); got != c.want {
			t.Errorf("%s %s: exit %d, want %d", c.what, filepath.Base(c.path), got, c.want)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(tool, "go")); string(b) != "bin" {
		t.Errorf("the read-only tool is now %q", b)
	}
}

// A folder that is, or holds, the user's home is refused: the view would show it.
func TestViewRefusesAFolderThatHoldsTheHome(t *testing.T) {
	w := newWorld(t)
	for _, ro := range []string{w.fakeHome, filepath.Dir(w.fakeHome), "/"} {
		if _, err := (View{RO: []string{ro}}).Clean([]string{w.fakeHome}); err == nil {
			t.Errorf("a read-only %s was accepted", ro)
		}
	}
	if _, err := (View{RO: []string{w.clone}}).Clean([]string{w.fakeHome}); err != nil {
		t.Errorf("a folder beside the home was refused: %v", err)
	}
	if _, err := (View{RW: []string{filepath.Join(w.fakeHome, ".ssh")}}).Clean([]string{w.fakeHome}); err != nil {
		t.Errorf("a folder below the home (a work folder there) was refused: %v", err)
	}
}

// A read-write path the agent may have made is never a link: binding its target would hand the
// grader whatever the link points at. A read-only path (the toolchain) may be one.
func TestCleanRefusesASymlinkedReadWritePath(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	real, link := filepath.Join(root, "real"), filepath.Join(root, "link")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := (View{RW: []string{real}}).Clean(nil); err != nil {
		t.Errorf("a plain folder: %v", err)
	}
	if _, err := (View{RW: []string{link}}).Clean(nil); err == nil {
		t.Error("a symlinked read-write path was accepted")
	}
	if _, err := (View{RO: []string{link}}).Clean(nil); err != nil {
		t.Errorf("a symlinked read-only path (a toolchain link): %v", err)
	}
	if err := PlainDir(link); err == nil {
		t.Error("PlainDir accepted a link")
	}
	if err := PlainDir(filepath.Join(real, "nope")); err == nil {
		t.Error("PlainDir accepted a missing path")
	}
}
