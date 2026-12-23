//go:build unix

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/sandbox"
)

// standIn is a provider that confines nothing: it puts its own word before the argv.
type standIn struct{ sandbox.Provider }

func (standIn) Name() string { return "seatbelt" }
func (standIn) Confinement() sandbox.Confinement {
	return sandbox.Confinement{FS: "seatbelt", Net: "gate", Proc: "seatbelt"}
}
func (standIn) Command(p sandbox.Policy, argv []string) ([]string, []string, error) {
	return append([]string{"confine"}, argv...), []string{"WRITE=" + strings.Join(p.Write, ":"), "HOSTS=" + strings.Join(p.Egress, ",")}, nil
}

func runSandboxCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root := &ucli.Command{Name: "ahto", Writer: &out, ErrWriter: &out, Commands: []*ucli.Command{SandboxCommand()}}
	err := root.Run(t.Context(), append([]string{"ahto", "sandbox", "command"}, args...))
	return out.String(), err
}

// noProvider is a machine where nothing can confine a program.
func noProvider(agent.OSSandbox, string) (sandbox.Confiner, error) {
	return nil, sandbox.Refuse(sandbox.ReasonNoProvider, "no sandbox provider here")
}

// Without a provider "sandbox command" fails and prints no argv; with one it answers the
// start line as a list, and an unknown field of the policy file is an error.
func TestSandboxCommand(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, more, file := filepath.Join(base, "work"), filepath.Join(base, "more"), filepath.Join(base, "policy.json")
	for _, d := range []string{dir, more} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	policy := func(s string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"--worktree", dir, "--policy", file, "--output", "json", "--", "agent", "--flag", "a b"}
	policy(`{"write":["` + more + `"],"hosts":["extra.example.org"],"gate_port":3128}`)

	old := sandboxConfiner
	t.Cleanup(func() { sandboxConfiner = old })
	sandboxConfiner = noProvider
	out, err := runSandboxCommand(t, args...)
	if err == nil || !strings.Contains(out, `"reason":"no_provider"`) || strings.Contains(out, "argv") {
		t.Fatalf("without a provider: %q, %v", out, err)
	}
	sandboxConfiner = func(agent.OSSandbox, string) (sandbox.Confiner, error) { return standIn{}, nil }
	out, err = runSandboxCommand(t, args...)
	if err != nil {
		t.Fatal(err)
	}
	var s sandbox.Start
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !slices.Equal(s.Argv, []string{"confine", "agent", "--flag", "a b"}) || s.Provider != "seatbelt" ||
		s.Net != "gate" || s.PolicyVersion != sandbox.PolicyVersion ||
		s.Env[0] != "WRITE="+more+":"+dir || !strings.Contains(s.Env[1], "extra.example.org") ||
		!slices.Contains(s.Hosts, "extra.example.org") {
		t.Errorf("start = %+v", s)
	}
	for name, content := range map[string]string{
		"unknown field": `{"writes":[]}`,
		"two values":    `{} {}`,
		"root":          `{"write":["/"]}`,
		"data folder":   `{"read":["` + filepath.Join(base, "data") + `"]}`,
		"bad host":      `{"hosts":["*.example.org"],"gate_port":3128}`,
		"no gate port":  `{"hosts":["extra.example.org"]}`,
		"port 0":        `{"local_ports":[0]}`,
		"not a socket":  `{"sockets":["` + file + `"]}`,
	} {
		policy(content)
		if name == "data folder" {
			if err := os.MkdirAll(filepath.Join(base, "data", "ahto"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		out, err := runSandboxCommand(t, args...)
		if err == nil || strings.Contains(out, "confine") || !strings.Contains(out, `"reason":"bad_policy"`) {
			t.Errorf("%s: %q, %v", name, out, err)
		}
	}
}

// The sandbox is named only with the mode on and a provider that can run.
func TestSandboxCapabilities(t *testing.T) {
	var cfg Settings
	cfg.Agents.OSSandbox.Mode = agent.OSSandboxRequire
	old := sandboxConfiner
	t.Cleanup(func() { sandboxConfiner = old })
	sandboxConfiner = noProvider
	if got := sandboxCapabilities(cfg, "test"); got != nil {
		t.Errorf("without a provider: %v", got)
	}
	sandboxConfiner = func(agent.OSSandbox, string) (sandbox.Confiner, error) { return standIn{}, nil }
	want := []string{"agent-sandbox", "agent-sandbox.seatbelt", "agent-sandbox.fs.seatbelt",
		"agent-sandbox.net.gate", "agent-sandbox.require"}
	if got := sandboxCapabilities(cfg, "test"); !slices.Equal(got, want) {
		t.Errorf("capabilities = %v, want %v", got, want)
	}
	cfg.Agents.OSSandbox.Mode = agent.OSSandboxOff
	if got := sandboxCapabilities(cfg, "test"); got != nil {
		t.Errorf("mode off: %v", got)
	}
}
