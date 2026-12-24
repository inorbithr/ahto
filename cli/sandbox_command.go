package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/sandbox"
)

// sandboxConfiner is the provider agents.os_sandbox would use on this machine now. No
// provider is built yet, so it is only ever an error; a test puts a stand-in here.
var sandboxConfiner = func(agent.OSSandbox) (sandbox.Confiner, error) {
	return nil, errors.New("no sandbox provider is built into this version of ahto yet")
}

// sandboxCapabilities is what GetInfo names of the sandbox: nothing with the mode off or
// with no provider that can run.
func sandboxCapabilities(cfg Settings) []string {
	set := cfg.Agents.OSSandbox
	if !set.On() {
		return nil
	}
	active, err := sandboxConfiner(set)
	if err != nil {
		return nil
	}
	return sandbox.CapabilityNames(active, set.Mode == agent.OSSandboxRequire, cfg.Agents.RunAs != "")
}

// policyFile is what --policy may add to the default policy.
type policyFile struct {
	Read  []string `json:"read"`
	Write []string `json:"write"`
	Hosts []string `json:"hosts"`
}

// maxPolicyFile is the most a policy file may hold.
const maxPolicyFile = 1 << 20

// openPolicyFile opens the --policy file once: what is checked and what is read are this
// open file (RFC 0061 R10). Opening does not wait for the other end of a named pipe.
func openPolicyFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: the file the user names
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = fmt.Errorf("policy %s: not a regular file", path)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func readPolicyFile(r io.Reader, path string) (policyFile, error) {
	var f policyFile
	b, err := io.ReadAll(io.LimitReader(r, maxPolicyFile+1))
	if err != nil {
		return f, err
	}
	if len(b) > maxPolicyFile {
		return f, fmt.Errorf("policy %s: larger than %d bytes", path, maxPolicyFile)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&f); err != nil {
		return f, fmt.Errorf("policy %s: %w", path, err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return f, fmt.Errorf("policy %s: more than one JSON value", path)
	}
	return f, nil
}

// policyPlaced refuses a policy file the run could change (RFC 0061 R10): one that lies
// in the folder dir or a folder p writes, after links are followed, or is reached over a
// link in one, one that has a second name (a hard link may lie anywhere), or one whose
// path no longer names the open file f. path is absolute.
func policyPlaced(p sandbox.Policy, dir, path string, f *os.File) error {
	p.Write = append(slices.Clone(p.Write), dir)
	if err := p.WritesNone(path); err != nil {
		return fmt.Errorf("policy %s: the run could write it: %w", path, err)
	}
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	now, err := os.Stat(path)
	if err != nil || !os.SameFile(opened, now) {
		return fmt.Errorf("policy %s: the file changed while it was read", path)
	}
	if hardLinks(opened) > 1 {
		return fmt.Errorf("policy %s: the file has a second name (a hard link)", path)
	}
	return nil
}

// sandboxPolicy is the checked policy of the folder dir with file's additions, and the
// provider that would confine a program by it.
func sandboxPolicy(cfg Settings, dir, file string) (sandbox.Policy, sandbox.Confiner, error) {
	var none sandbox.Policy
	set := cfg.Agents.OSSandbox
	active, err := sandboxConfiner(set)
	if err != nil {
		return none, nil, err
	}
	var add policyFile
	var opened *os.File
	if file != "" {
		if file, err = filepath.Abs(file); err != nil {
			return none, nil, err
		}
		if opened, err = openPolicyFile(file); err != nil {
			return none, nil, err
		}
		defer func() { _ = opened.Close() }()
		if add, err = readPolicyFile(opened, file); err != nil {
			return none, nil, err
		}
	}
	if len(add.Hosts) > 0 && set.Net == agent.OSSandboxNoNet {
		return none, nil, errors.New("policy hosts: agents.os_sandbox.net is none")
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return none, nil, err
	}
	// The file's folders go in with the settings', so that a repository among them is held.
	set.Read = append(slices.Clone(set.Read), add.Read...)
	set.Write = append(slices.Clone(set.Write), add.Write...)
	p, err := agent.DefaultPolicy(set, agent.Task{Dir: dir}, "", runtime.GOOS)
	if err != nil {
		return none, nil, err
	}
	p.Egress = append(p.Egress, add.Hosts...)
	slices.Sort(p.Egress)
	p.Egress = slices.Compact(p.Egress)
	if p, err = p.Resolve(); err != nil {
		return none, nil, err
	}
	keep, public := protectedPaths(cfg, cfg.Env)
	if err := errors.Join(p.Validate(keep...), p.WritesNone(public...)); err != nil {
		return none, nil, err
	}
	if opened != nil {
		if err := policyPlaced(p, dir, file, opened); err != nil {
			return none, nil, err
		}
	}
	return p, active, nil
}

// sandboxStart is the start line for argv in the folder dir, with file's additions: it
// starts ahto's launcher (self, the running ahto) with settings, the flags that give it
// the same settings, and the launcher starts argv (RFC 0061 R1, R24). Every part is an
// argument of its own; none passes a shell.
func sandboxStart(cfg Settings, self string, settings []string, dir, file string, argv []string) (sandbox.Start, error) {
	var none sandbox.Start
	p, active, err := sandboxPolicy(cfg, dir, file)
	if err != nil {
		return none, err
	}
	// The provider is asked as well here, so that what it refuses starts no tab.
	_, env, err := active.Command(p, argv)
	if err != nil {
		return none, err
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return none, err
	}
	start := append([]string{self}, settings...)
	start = append(start, "sandbox", "launch", "--worktree", dir)
	if file != "" {
		if file, err = filepath.Abs(file); err != nil {
			return none, err
		}
		start = append(start, "--policy", file)
	}
	c := active.Confinement()
	return sandbox.Start{
		Argv: append(append(start, "--"), argv...), Env: env, Provider: active.Name(),
		FS: c.FS, Net: c.Net, Proc: c.Proc, PolicyVersion: p.Version, Terminal: "own",
	}, nil
}

// sandboxCommandCommand returns "sandbox command".
func sandboxCommandCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "command",
		Usage:     "answer the start line that would run a program sandboxed in a folder; start nothing",
		ArgsUsage: "-- <program> [args...]",
		Description: `Builds the sandbox policy of the folder from agents.os_sandbox, adds the read and
write folders and hosts of --policy ({"read": [], "write": [], "hosts": []}), checks it
and answers argv, env, provider, fs, net, proc, policy_version and terminal. argv starts
ahto's launcher, which gives the program a terminal of its own. With no sandbox provider
it fails and answers no argv: this version has none yet.`,
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "worktree", Usage: "the folder the program works in", Required: true},
			&ucli.StringFlag{Name: "policy", Usage: "a JSON file of further read and write folders and hosts"},
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if !cmd.Args().Present() {
				return errors.New("name the program to run after --")
			}
			cfg, _ := config.FromContext[Settings](ctx)
			self, err := os.Executable()
			if err != nil {
				return err
			}
			settings, err := settingsFlags(cmd)
			if err != nil {
				return err
			}
			s, err := sandboxStart(cfg, self, settings, cmd.String("worktree"), cmd.String("policy"), cmd.Args().Slice())
			if err != nil {
				return err
			}
			t := table{Header: []string{"FIELD", "VALUE"}, Rows: [][]string{
				{"argv", fmt.Sprintf("%q", s.Argv)}, {"env", strings.Join(s.Env, " ")}, {"provider", s.Provider},
				{"fs", s.FS}, {"net", s.Net}, {"proc", s.Proc}, {"policy_version", fmt.Sprint(s.PolicyVersion)},
				{"terminal", s.Terminal},
			}}
			return printRecords(cmd, []sandbox.Start{s}, s, t)
		},
	}
}
