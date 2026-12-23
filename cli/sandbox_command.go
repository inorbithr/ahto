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

// protectedPaths are what no sandboxed program reads or writes, besides the data folder:
// the node's keys and the owner's key file.
func protectedPaths(cfg Settings) []string {
	out := []string{cfg.P2P.Dir, cfg.Identity.OwnerKeyFile}
	for _, n := range cfg.P2P.Networks {
		out = append(out, filepath.Dir(cfg.P2P.KeyPath(n)))
	}
	return slices.DeleteFunc(out, func(p string) bool { return p == "" })
}

// policyFile is what --policy may add to the default policy.
type policyFile struct {
	Read  []string `json:"read"`
	Write []string `json:"write"`
	Hosts []string `json:"hosts"`
}

func readPolicyFile(path string) (policyFile, error) {
	var f policyFile
	b, err := os.ReadFile(path) //nolint:gosec // G304: the file the user names
	if err != nil {
		return f, err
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

// sandboxStart is the start line for argv in the folder dir, with file's additions.
func sandboxStart(cfg Settings, dir, file string, argv []string) (sandbox.Start, error) {
	var none sandbox.Start
	set := cfg.Agents.OSSandbox
	active, err := sandboxConfiner(set)
	if err != nil {
		return none, err
	}
	var add policyFile
	if file != "" {
		if add, err = readPolicyFile(file); err != nil {
			return none, err
		}
	}
	if len(add.Hosts) > 0 && set.Net == agent.OSSandboxNoNet {
		return none, errors.New("policy hosts: agents.os_sandbox.net is none")
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return none, err
	}
	// The file's folders go in with the settings', so that a repository among them is held.
	set.Read = append(slices.Clone(set.Read), add.Read...)
	set.Write = append(slices.Clone(set.Write), add.Write...)
	p, err := agent.DefaultPolicy(set, agent.Task{Dir: dir}, "", runtime.GOOS)
	if err != nil {
		return none, err
	}
	p.Egress = append(p.Egress, add.Hosts...)
	slices.Sort(p.Egress)
	p.Egress = slices.Compact(p.Egress)
	if p, err = p.Resolve(); err != nil {
		return none, err
	}
	if err := p.Validate(protectedPaths(cfg)...); err != nil {
		return none, err
	}
	start, env, err := active.Command(p, argv)
	if err != nil {
		return none, err
	}
	c := active.Confinement()
	return sandbox.Start{
		Argv: start, Env: env, Provider: active.Name(), FS: c.FS, Net: c.Net, Proc: c.Proc, PolicyVersion: p.Version,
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
and answers argv, env, provider, fs, net, proc and policy_version. With no sandbox
provider it fails and answers no argv: this version has none yet.`,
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
			s, err := sandboxStart(cfg, cmd.String("worktree"), cmd.String("policy"), cmd.Args().Slice())
			if err != nil {
				return err
			}
			t := table{Header: []string{"FIELD", "VALUE"}, Rows: [][]string{
				{"argv", fmt.Sprintf("%q", s.Argv)}, {"env", strings.Join(s.Env, " ")}, {"provider", s.Provider},
				{"fs", s.FS}, {"net", s.Net}, {"proc", s.Proc}, {"policy_version", fmt.Sprint(s.PolicyVersion)},
			}}
			return printRecords(cmd, []sandbox.Start{s}, s, t)
		},
	}
}
