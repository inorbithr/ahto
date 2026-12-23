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

// sandboxConfiner is the provider agents.os_sandbox would use on this machine now:
// Seatbelt on macOS, none elsewhere. A test puts a stand-in here.
var sandboxConfiner = func(set agent.OSSandbox, version string) (sandbox.Confiner, error) {
	if set.Provider != "" && set.Provider != "auto" && set.Provider != "seatbelt" {
		return nil, sandbox.Refuse(sandbox.ReasonNoProvider,
			"agents.os_sandbox.provider %q is not built into this version of ahto", set.Provider)
	}
	return sandbox.NewSeatbelt(context.Background(), version)
}

// sandboxCapabilities is what GetInfo names of the sandbox: nothing with the mode off or
// with no provider that can run.
func sandboxCapabilities(cfg Settings, version string) []string {
	set := cfg.Agents.OSSandbox
	if !set.On() {
		return nil
	}
	active, err := sandboxConfiner(set, version)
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
	Read       []string `json:"read"`
	Write      []string `json:"write"`
	Hosts      []string `json:"hosts"`
	GatePort   uint16   `json:"gate_port"`
	LocalPorts []uint16 `json:"local_ports"`
	Sockets    []string `json:"sockets"`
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

// sandboxStart is the start line for argv in the folder dir, with file's additions. An
// error is a *sandbox.Refusal, or is taken as a bad policy.
func sandboxStart(cfg Settings, version, dir, file string, argv []string) (sandbox.Start, error) {
	var none sandbox.Start
	set := cfg.Agents.OSSandbox
	active, err := sandboxConfiner(set, version)
	if err != nil {
		return none, err
	}
	var add policyFile
	if file != "" {
		if add, err = readPolicyFile(file); err != nil {
			return none, err
		}
	}
	switch {
	case len(add.Hosts) > 0 && set.Net == agent.OSSandboxNoNet:
		return none, errors.New("policy hosts: agents.os_sandbox.net is none")
	case len(add.Hosts) > 0 && add.GatePort == 0:
		return none, errors.New("policy hosts: with no gate_port there is no proxy to hold the program to them")
	case add.GatePort != 0 && set.Net == agent.OSSandboxNoNet:
		return none, errors.New("policy gate_port: agents.os_sandbox.net is none")
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return none, err
	}
	p, err := agent.DefaultPolicy(set, agent.Task{Dir: dir}, "", runtime.GOOS)
	if err != nil {
		return none, err
	}
	p.Read = append(p.Read, add.Read...)
	p.Write = append(p.Write, add.Write...)
	p.Egress = append(p.Egress, add.Hosts...)
	slices.Sort(p.Egress)
	p.Egress = slices.Compact(p.Egress)
	p.GatePort, p.LocalPorts, p.Sockets = add.GatePort, add.LocalPorts, add.Sockets
	if p, err = p.Resolve(); err != nil {
		return none, err
	}
	if err := p.Validate(protectedPaths(cfg)...); err != nil {
		return none, err
	}
	// A program named by a path is that file seen from the folder, not from here.
	if strings.ContainsRune(argv[0], filepath.Separator) && !filepath.IsAbs(argv[0]) {
		argv = append([]string{filepath.Join(dir, argv[0])}, argv[1:]...)
	}
	start, env, err := active.Command(p, argv)
	if err != nil {
		return none, err
	}
	c := active.Confinement()
	s := sandbox.Start{
		Argv: start, Env: env, Provider: active.Name(), FS: c.FS, Net: c.Net, Proc: c.Proc, PolicyVersion: p.Version,
	}
	// Without a gate port nothing reaches another host, so there is nothing to name.
	if p.GatePort != 0 {
		s.Hosts = p.Egress
	}
	return s, nil
}

// refusal is why no start line was answered, as --output json prints it.
type refusal struct {
	Reason string `json:"reason"`
	Error  string `json:"error"`
}

// sandboxCommandCommand returns "sandbox command".
func sandboxCommandCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "command",
		Usage:     "answer the start line that would run a program sandboxed in a folder; start nothing",
		ArgsUsage: "-- <program> [args...]",
		Description: `Builds the sandbox policy of the folder from agents.os_sandbox, adds the read and
write folders, hosts and ways out of --policy ({"read": [], "write": [], "hosts": [],
"gate_port": 0, "local_ports": [], "sockets": []}), checks it and answers argv, env,
provider, fs, net, proc, policy_version and hosts. env is the whole environment of the
program. hosts are what the proxy on gate_port is to let through; the sandbox cannot
name them. On failure it answers no argv and exits non-zero; with --output json it
prints {"reason", "error"}, where reason is no_provider, broken, bad_policy,
program_not_found or nested. The provider is Seatbelt, on macOS.`,
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "worktree", Usage: "the folder the program works in", Required: true},
			&ucli.StringFlag{Name: "policy", Usage: "a JSON file of further folders, hosts, ports and sockets"},
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if !cmd.Args().Present() {
				return errors.New("name the program to run after --")
			}
			cfg, _ := config.FromContext[Settings](ctx)
			s, err := sandboxStart(cfg, cmd.Root().Version, cmd.String("worktree"), cmd.String("policy"), cmd.Args().Slice())
			if err != nil {
				if cmd.String("output") == "json" {
					r := refusal{Reason: sandbox.ReasonBadPolicy, Error: err.Error()}
					if no := (*sandbox.Refusal)(nil); errors.As(err, &no) {
						r.Reason = no.Reason
					}
					if werr := json.NewEncoder(cmd.Root().Writer).Encode(r); werr != nil {
						return errors.Join(err, werr)
					}
				}
				return err
			}
			t := table{Header: []string{"FIELD", "VALUE"}, Rows: [][]string{
				{"argv", fmt.Sprintf("%q", s.Argv)}, {"env", strings.Join(s.Env, " ")}, {"provider", s.Provider},
				{"fs", s.FS}, {"net", s.Net}, {"proc", s.Proc}, {"policy_version", fmt.Sprint(s.PolicyVersion)},
				{"hosts", strings.Join(s.Hosts, " ")},
			}}
			return printRecords(cmd, []sandbox.Start{s}, s, t)
		},
	}
}
