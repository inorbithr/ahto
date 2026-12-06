package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/skills"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/settings"
	"github.com/inorbithr/ahto/src/ui"
)

// setupAgents are the agents ahto setup knows, in the order it reports them.
var setupAgents = []string{"claude", "codex", "grok", "gemini", "cursor", "vscode"}

// skillRoot is the user skill folder each agent reads, under home. Codex, Gemini CLI and VS
// Code read the open standard's ~/.agents/skills. Cursor reads that too, but only
// ~/.cursor/skills shows in its / menu and syncs to its Cloud Agents (cursor.com/docs/skills,
// read 2026-12-02). Grok Build reads ~/.grok/skills (docs.x.ai/build/settings, read
// 2026-12-06).
var skillRoot = map[string]string{
	"claude": ".claude/skills",
	"codex":  ".agents/skills",
	"grok":   ".grok/skills",
	"gemini": ".agents/skills",
	"cursor": ".cursor/skills",
	"vscode": ".agents/skills",
}

// SetupCommand registers the gateway's MCP server with the coding agents on this machine
// and installs ahto's skills where they look for them, so an agent knows the tools and
// when to use them. It changes nothing an agent already has under the name ahto.
func SetupCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "setup",
		Usage:    "connect Claude Code, Codex, Grok, Gemini, Cursor and VS Code to ahto",
		Category: "Start here",
		Description: "For each agent found (or each --agent): adds an MCP server named ahto at --mcp-url,\n" +
			"with the write token a loopback gateway asks of every write (never printed), and\n" +
			"copies the ahto-mcp skill to ~/.claude/skills (Claude Code), ~/.grok/skills (Grok Build),\n" +
			"~/.cursor/skills (Cursor) or ~/.agents/skills (Codex, Gemini CLI, VS Code). A server already\n" +
			"named ahto is left as it is. Run it again after an upgrade to bring the skill up to date.\n" +
			"--tap also sends Claude Code's and Codex's model calls through the agent tap at --tap-listen\n" +
			"(ANTHROPIC_BASE_URL in ~/.claude/settings.json, openai_base_url in ~/.codex/config.toml),\n" +
			"so the debugger shows them; --tap=false takes that out. A base URL of your own is left as\n" +
			"it is. Grok Build reads its address from its environment only: run it as ahto agent tap -- grok.\n" +
			"Last it offers the public crawl bundle (what ahto bundle fetch downloads, with its signature\n" +
			"and hash checks), showing its size first; the answer defaults to no, and with no terminal\n" +
			"nothing is downloaded unless --bundle is given. It needs a trusted publisher key\n" +
			"(--bundle-key or " + envBundleKeys + ").",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "mcp-url", Usage: "the gateway's MCP endpoint (default: http://<protocol.listen>/mcp)"},
			&ucli.StringSliceFlag{Name: "agent", Usage: "set up only this agent: " + strings.Join(setupAgents, ", ") + " (repeat for more; default: every one found)"},
			&ucli.BoolFlag{Name: "dry-run", Usage: "say what would change and change nothing"},
			&ucli.BoolFlag{Name: "bundle", Usage: "download the public crawl bundle (ahto bundle fetch) without asking"},
			bundleURLFlag("bundle-url"),
			bundleKeyFlag("bundle-key"),
			&ucli.BoolFlag{Name: "tap", Usage: "send Claude Code's and Codex's model calls through the agent tap (--tap=false takes it out)"},
			tapListenFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			url := cmd.String("mcp-url")
			if url == "" {
				listen := cfg.Protocol.Listen
				if listen == "" {
					listen = protocol.DefaultListen
				}
				url = "http://" + gatewayAddr(listen) + "/mcp"
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			confDir, _ := os.UserConfigDir()
			s := &agentSetup{
				out: cmd.Root().Writer, home: home, configDir: confDir, url: url, dry: cmd.Bool("dry-run"),
				lookPath: exec.LookPath,
				run: func(name string, args ...string) error {
					c := exec.CommandContext(ctx, name, args...) //nolint:gosec // an agent CLI from setupAgents, with ahto's own arguments
					var stderr bytes.Buffer
					c.Stderr = &stderr
					if err := c.Run(); err != nil {
						return fmt.Errorf("%s %s: %w: %s", name, args[0], err, strings.TrimSpace(stderr.String()))
					}
					return nil
				},
				token: func() string { t, _ := resolveWriteToken(cfg, false); return t },
			}
			if cmd.IsSet("tap") {
				on := cmd.Bool("tap")
				listen := cmd.String("tap-listen")
				if on && (listen == "" || listen == "off") {
					return errors.New("--tap needs the agent tap on: --tap-listen is off")
				}
				s.tap, s.tapAddr, s.codexAuth = &on, gatewayAddr(listen), cfg.Agents.Codex.Auth
			}
			s.bundle = &bundleOffer{
				yes: cmd.Bool("bundle"), base: cmd.String("bundle-url"), keys: cmd.StringSlice("bundle-key"),
				dir:         lakedir.Bundles(bundlePrefix),
				interactive: ui.Terminal(os.Stdin) != nil,
				ask:         func(q string) bool { return ui.Ask(os.Stdin, s.out, q) },
			}
			if s.bundle.dir == "" {
				s.bundle = nil
				s.say("crawl bundle: left out, neither XDG_DATA_HOME nor HOME is set")
			}
			return s.setup(ctx, cmd.StringSlice("agent"))
		},
	}
}

// agentSetup is one run of ahto setup. lookPath and run are exec's in use and fakes in tests.
type agentSetup struct {
	out             io.Writer
	home, configDir string
	url             string
	dry             bool
	lookPath        func(string) (string, error)
	run             func(name string, args ...string) error
	token           func() string
	tok             *string
	bundle          *bundleOffer // the crawl bundle step; nil leaves it out
	tap             *bool        // --tap: nil leaves the agents' base URLs alone
	tapAddr         string       // the tap's address, as the agents reach it
	codexAuth       string       // how codex signs in, which picks its tap route
}

func (s *agentSetup) say(format string, a ...any) { _, _ = fmt.Fprintf(s.out, format+"\n", a...) }

// writeToken is the gateway's write token, read once.
func (s *agentSetup) writeToken() string {
	if s.tok == nil {
		t := s.token()
		s.tok = &t
	}
	return *s.tok
}

func (s *agentSetup) setup(ctx context.Context, only []string) error {
	for _, a := range only {
		if !slices.Contains(setupAgents, a) {
			return fmt.Errorf("unknown agent %q: ahto setup knows %s", a, strings.Join(setupAgents, ", "))
		}
	}
	// The bundle step does not depend on an agent being found, and its failure does not
	// undo the agents already set up.
	return errors.Join(s.connect(only), s.offerBundle(ctx))
}

func (s *agentSetup) connect(only []string) error {
	var errs []error
	var roots []string // skill folders to fill, each once, in agent order
	found, added := 0, 0
	for _, a := range setupAgents {
		if len(only) > 0 && !slices.Contains(only, a) {
			continue
		}
		if !s.present(a) {
			if len(only) > 0 {
				s.say("%s: not found on this machine; skipped", a)
			}
			continue
		}
		found++
		if ok, err := s.register(a); err != nil {
			errs = append(errs, err)
			s.say("%s: %v", a, err)
		} else if ok {
			added++
		}
		if err := s.pointTap(a); err != nil {
			errs = append(errs, err)
			s.say("%s: %v", a, err)
		}
		if r := skillRoot[a]; !slices.Contains(roots, r) {
			roots = append(roots, r)
		}
	}
	for _, r := range roots {
		errs = append(errs, s.installSkills(filepath.Join(s.home, r)))
	}
	if found == 0 {
		s.say("no agent found (%s); install one, or name it with --agent", strings.Join(setupAgents, ", "))
		return nil
	}
	switch {
	case s.dry:
	case added > 0:
		s.say("ahto answers them while `ahto serve` runs at %s", s.url)
	default:
		// Every agent kept the server it had, which may name another address than s.url.
		s.say("ahto answers them while `ahto serve` runs at the address their ahto server names")
	}
	return errors.Join(errs...)
}

// present says whether an agent is installed: its command on PATH, or Cursor's folder.
func (s *agentSetup) present(agent string) bool {
	bin := map[string]string{"claude": "claude", "codex": "codex", "grok": "grok", "gemini": "gemini", "cursor": "cursor", "vscode": "code"}[agent]
	if _, err := s.lookPath(bin); err == nil {
		return true
	}
	if agent == "cursor" {
		_, err := os.Stat(filepath.Join(s.home, ".cursor"))
		return err == nil
	}
	return false
}

// register adds the MCP server to one agent unless it already has one named ahto, and
// says whether it added it.
func (s *agentSetup) register(agent string) (bool, error) {
	has, err := s.has(agent)
	if err != nil {
		return false, err
	}
	if has {
		s.say("%s: already has an MCP server named ahto; left it as it is (if its writes are refused, remove it there and run ahto setup again)", agent)
		return false, nil
	}
	if s.dry {
		s.say("%s: would add the MCP server ahto at %s with its write token", agent, s.url)
		return false, nil
	}
	tok := s.writeToken()
	headers := map[string]string{}
	if tok != "" {
		headers["Ahto-Write"] = tok
	}
	switch agent {
	case "claude", "gemini", "grok":
		args := []string{"mcp", "add"}
		if agent != "grok" { // grok mcp add writes the user config and has no --scope
			args = append(args, "--scope", "user")
		}
		args = append(args, "--transport", "http", "ahto", s.url)
		if tok != "" {
			args = append(args, "--header", "Ahto-Write: "+tok) // variadic: last, or it swallows the name and URL
		}
		err = s.run(agent, args...)
	case "vscode":
		b, _ := json.Marshal(map[string]any{"name": "ahto", "type": "http", "url": s.url, "headers": headers})
		err = s.run("code", "--add-mcp", string(b))
	case "codex":
		err = s.addCodex(headers)
	case "cursor":
		err = editJSON(filepath.Join(s.home, ".cursor", "mcp.json"), "mcpServers", map[string]any{"url": s.url, "headers": headers})
	}
	if err != nil {
		return false, err
	}
	if tok == "" {
		s.say("%s: added the MCP server ahto without a write token (the gateway uses none, so writes follow its own rules)", agent)
	} else {
		s.say("%s: added the MCP server ahto with its write token", agent)
	}
	return true, nil
}

// has says whether an agent already has a server named ahto, from its own command or file.
func (s *agentSetup) has(agent string) (bool, error) {
	switch agent {
	case "claude":
		return s.run("claude", "mcp", "get", "ahto") == nil, nil
	case "codex", "grok":
		b, err := readIfAny(filepath.Join(s.home, "."+agent, "config.toml"))
		return bytes.Contains(b, []byte("[mcp_servers.ahto]")), err
	case "gemini":
		return jsonHas(filepath.Join(s.home, ".gemini", "settings.json"), "mcpServers")
	case "cursor":
		return jsonHas(filepath.Join(s.home, ".cursor", "mcp.json"), "mcpServers")
	case "vscode":
		if s.configDir == "" {
			return false, nil
		}
		return jsonHas(filepath.Join(s.configDir, "Code", "User", "mcp.json"), "servers")
	}
	return false, nil
}

// addCodex appends the server to ~/.codex/config.toml: codex mcp add takes no header.
func (s *agentSetup) addCodex(headers map[string]string) error {
	path := filepath.Join(s.home, ".codex", "config.toml")
	old, err := readIfAny(path)
	if err != nil {
		return err
	}
	var b bytes.Buffer
	b.Write(old)
	if len(old) > 0 && !bytes.HasSuffix(old, []byte("\n")) {
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "\n[mcp_servers.ahto]\nurl = %s\n", agent.TOMLString(s.url))
	if t, ok := headers["Ahto-Write"]; ok {
		fmt.Fprintf(&b, "http_headers = { %s = %s }\n", agent.TOMLString("Ahto-Write"), agent.TOMLString(t))
	}
	return writePrivate(path, b.Bytes())
}

// installSkills copies every shipped skill to dir/<name>, leaving a folder that is a link
// (someone's own checkout) alone.
func (s *agentSetup) installSkills(root string) error {
	all, err := skills.All()
	if err != nil {
		return err
	}
	for _, sk := range all {
		dir := filepath.Join(root, sk.Name)
		show := strings.Replace(dir, s.home, "~", 1)
		if fi, err := os.Lstat(dir); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			s.say("skill %s: %s is a link; left it as it is", sk.Name, show)
			continue
		}
		same := true
		for _, f := range sk.Files {
			b, err := os.ReadFile(filepath.Join(dir, f.Path))
			same = same && err == nil && bytes.Equal(b, f.Data)
		}
		switch {
		case same:
			s.say("skill %s: %s is current", sk.Name, show)
			continue
		case s.dry:
			s.say("skill %s: would write %s", sk.Name, show)
			continue
		}
		for _, f := range sk.Files {
			p := filepath.Join(dir, f.Path)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // a skill is public text the agent reads
				return err
			}
			if err := os.WriteFile(p, f.Data, 0o644); err != nil { //nolint:gosec // a skill is public text the agent reads
				return err
			}
		}
		s.say("skill %s: wrote %s", sk.Name, show)
	}
	return nil
}

func readIfAny(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// jsonHas says whether a JSON config file has ahto under key. A missing file has nothing.
func jsonHas(path, key string) (bool, error) {
	m, err := readJSON(path)
	if err != nil {
		return false, err
	}
	servers, _ := m[key].(map[string]any)
	_, ok := servers["ahto"]
	return ok, nil
}

func readJSON(path string) (map[string]any, error) {
	b, err := readIfAny(path)
	if err != nil {
		return nil, err
	}
	return parseJSON(path, b)
}

// parseJSON is the JSON config b read from path; empty is an empty object.
func parseJSON(path string, b []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber() // numbers come back exactly as written
	if err := d.Decode(&m); err != nil {
		return nil, fmt.Errorf("%s is not plain JSON (%w); add ahto there by hand", path, err)
	}
	if d.More() {
		return nil, fmt.Errorf("%s is not plain JSON (more than one value); add ahto there by hand", path)
	}
	return m, nil
}

// editJSON sets key.ahto in a JSON config file, keeping everything else in it.
func editJSON(path, key string, server map[string]any) error {
	b, err := readIfAny(path)
	if err != nil {
		return err
	}
	out, err := rewriteJSON(path, b, func(m map[string]any) error {
		servers, _ := m[key].(map[string]any)
		if servers == nil {
			servers = map[string]any{}
		}
		servers["ahto"] = server
		m[key] = servers
		return nil
	})
	if err != nil {
		return err
	}
	return writePrivate(path, out)
}

// rewriteJSON is the JSON config b read from path with edit applied. Every value stays as
// it was, numbers exactly, but the file comes back with its keys sorted and indented by two
// spaces.
func rewriteJSON(path string, b []byte, edit func(m map[string]any) error) ([]byte, error) {
	m, err := parseJSON(path, b)
	if err != nil {
		return nil, err
	}
	if err := edit(m); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(m); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// writePrivate writes a config that holds a token: 0600, its folder made if missing, and
// written to a temp file renamed into place so a crash never leaves a truncated config.
// A symlinked config is written through the link.
func writePrivate(path string, b []byte) error {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		path = r // a config linked into a dotfiles folder stays a link
	}
	return settings.WriteFile(path, b)
}
