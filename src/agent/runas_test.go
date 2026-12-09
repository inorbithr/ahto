//go:build unix

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestLookupRunUserRefusals proves run_as refuses the choices that are no separation: root,
// the gateway's own user, and a user that does not exist.
func TestLookupRunUserRefusals(t *testing.T) {
	for _, spec := range []string{"root", "0", strconv.Itoa(os.Geteuid()), "no-such-user-ahto", "no such"} {
		if _, err := lookupRunUser(spec); err == nil {
			t.Errorf("run_as %q was accepted", spec)
		}
	}
}

// TestRunUserEnv proves the run's environment names the run user's home and drops the
// gateway's XDG folders, which hold the gateway's data in the image.
func TestRunUserEnv(t *testing.T) {
	u := &runUser{uid: uint32(os.Geteuid()), home: "/data/agent"}
	got := u.env([]string{"PATH=/bin", "HOME=/data", "XDG_DATA_HOME=/data/share", "XDG_CONFIG_HOME=/data/config", "USER=ahto", "AHTO_AGENT_RUN=1"})
	for _, kv := range got {
		if strings.HasPrefix(kv, "XDG_") || kv == "HOME=/data" || kv == "USER=ahto" {
			t.Errorf("kept %q in %v", kv, got)
		}
	}
	if !slices.Contains(got, "HOME=/data/agent") || !slices.Contains(got, "PATH=/bin") || !slices.Contains(got, "AHTO_AGENT_RUN=1") {
		t.Errorf("env %v", got)
	}
}

// TestRunAsFailsClosed proves a run whose run_as cannot be used does not start the CLI as
// the gateway's user: it is refused, and the CLI never runs.
func TestRunAsFailsClosed(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	cli := fakeCLI(t, `echo ran > `+marker)
	for _, spec := range []string{"root", "no-such-user-ahto"} {
		a := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}, nil, true)
		a.setRunAs(spec)
		if _, err := a.Run(context.Background(), Task{Prompt: "x"}); !errors.Is(err, ErrNotReady) {
			t.Errorf("run_as %q: %v, want ErrNotReady", spec, err)
		}
		c := newCodex(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Binary: cli, Timeout: time.Minute}, nil, true)
		c.setRunAs(spec)
		if _, err := c.Run(context.Background(), Task{Prompt: "x"}); !errors.Is(err, ErrNotReady) {
			t.Errorf("codex run_as %q: %v, want ErrNotReady", spec, err)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the CLI ran")
	}
}

// TestRunAsHidesTheGatewaysFiles is the proof that matters, and runs as root only (the CI
// image of a Linux test host, a container): a run as another user reads its own home and
// cannot read the gateway's 0700 folder. AHTO_TEST_RUN_AS names an existing user.
func TestRunAsHidesTheGatewaysFiles(t *testing.T) {
	spec := os.Getenv("AHTO_TEST_RUN_AS")
	if spec == "" || os.Geteuid() != 0 && os.Getenv("AHTO_TEST_RUN_AS_CAPS") == "" {
		t.Skip("needs AHTO_TEST_RUN_AS and root or CAP_SETUID, CAP_SETGID and CAP_CHOWN")
	}
	data := t.TempDir()
	if err := os.Chmod(data, 0o755); err != nil {
		t.Fatal(err)
	}
	keys := filepath.Join(data, "p2p")
	if err := os.Mkdir(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keys, "node.key"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	cli := fakeCLI(t, `if [ "$1" = --version ]; then echo 1.0.0; exit 0; fi
p=$(cat)
if cat "`+keys+`/node.key" >/dev/null 2>&1; then r=READ; else r=DENIED; fi
printf '{"type":"result","result":"%s uid=%s home=%s","is_error":false,"num_turns":1}\n' "$r" "$(id -u)" "$HOME"`)
	a := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}, nil, true)
	a.setRunAs(spec)
	ch, err := a.Run(context.Background(), Task{Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := Collect(context.Background(), ch)
	if err != nil {
		t.Fatal(err)
	}
	u, err := lookupRunUser(spec)
	if err != nil {
		t.Fatal(err)
	}
	if want := "DENIED uid=" + strconv.Itoa(int(u.uid)) + " home=" + u.home; r.Text != want {
		t.Errorf("run saw %q, want %q", r.Text, want)
	}
	if fi, err := os.Stat(u.home); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("home %v %v, want 0700", fi, err)
	}
}
