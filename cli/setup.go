package cli

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	ucli "github.com/urfave/cli/v3"
	"go.yaml.in/yaml/v4"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/skills"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/settings"
	"github.com/inorbithr/ahto/src/ui"
)

// setupAgents are the agents ahto setup knows, in the order it reports them.
var setupAgents = []string{"claude", "codex", "grok", "gemini", "antigravity", "cursor", "vscode"}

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
	// Antigravity (the Gemini CLI's replacement) reads ~/.gemini/config/skills (its docs and the
	// installed app, read 2026-12-08, issue 1234).
	"antigravity": ".gemini/config/skills",
	"cursor":      ".cursor/skills",
	"vscode":      ".agents/skills",
}

// SetupCommand registers the gateway's MCP server with the coding agents on this machine
// and installs ahto's skills where they look for them, so an agent knows the tools and
// when to use them. It changes nothing an agent already has under the name ahto.
func SetupCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "setup",
		Usage:    "connect Claude Code, Codex, Grok, Gemini, Antigravity, Cursor, VS Code to ahto",
		Category: "Start here",
		Description: "For each agent found (or each --agent): adds an MCP server named ahto at --mcp-url,\n" +
			"with the write token a loopback gateway asks of every write (never printed), and\n" +
			"copies the ahto-mcp skill to ~/.claude/skills (Claude Code), ~/.grok/skills (Grok Build),\n" +
			"~/.cursor/skills (Cursor) or ~/.agents/skills (Codex, Gemini CLI, VS Code). A server already\n" +
			"named ahto is left as it is, unless it points at --mcp-url and lacks the auth the gateway needs\n" +
			"(Claude Code only): then it is replaced in the same scope. --tools core+task writes the address with\n" +
			"?tools=core+task, so one entry lists the core tools and the task group (a client that offers only\n" +
			"listed tools cannot call the rest); an ahto entry at the same gateway with another ?tools= is\n" +
			"updated in place, never added twice. Run it again after an upgrade to bring the skill up to date.\n" +
			"With identity on (see --identity) Claude Code gets a headersHelper, ahto mcp-headers, that signs in\n" +
			"with the node's key on each connection, instead of a fixed header; the session carries the network\n" +
			"owner's rights. Codex, Grok, Gemini CLI, Cursor and VS Code cannot run a command for headers, so\n" +
			"with identity on they get ahto mcp-proxy instead, an MCP server on stdio that forwards to the\n" +
			"gateway with the same sign-in. --agent-role says whose rights those sessions carry: member (the\n" +
			"default) is an agent credential of its own, a device key admitted as a member, that reads and cannot\n" +
			"write; tasks is one that also writes tasks (read and tasks.write); source is one that also adds and\n" +
			"syncs repositories and functions (read and source.write); network is one that also lists networks, peers and members (read and network.read); phone is one that carries the phone link (read and phone.link); a list of grant names such as\n" +
			"read,tasks.write is one with exactly those; owner is the node's key. For a gateway in a container the helper and the proxy must run there:\n" +
			"--helper-prefix \"docker exec ahto\" (the helper still dials the host and port of --mcp-url).\n" +
			"Claude Code's entry is written at user scope, so every project has it; with --agent-role owner that\n" +
			"is the owner's rights everywhere, so add it at local scope by hand to keep it to one folder.\n" +
			"--skills=false copies no skill. --remove takes back what setup wrote: the ahto server of each agent (or\n" +
			"of each --agent), the tap's addresses and the skills. Setup keeps the hashes of what it writes in\n" +
			"~/.config/ahto/setup.json, so what was changed since is left and named. A key it made stays.\n" +
			"--tap also sends Claude Code's and Codex's model calls through the agent tap at --tap-listen\n" +
			"(ANTHROPIC_BASE_URL in ~/.claude/settings.json, openai_base_url in ~/.codex/config.toml),\n" +
			"so the debugger shows them; --tap=false takes that out. A base URL of your own is left as\n" +
			"it is. Grok Build reads its address from its environment only: run it as ahto agent tap -- grok.\n" +
			"Last it offers the public crawl bundle (what ahto bundle fetch downloads, with its signature\n" +
			"and hash checks), showing its size first; the answer defaults to no, and with no terminal\n" +
			"nothing is downloaded unless --bundle is given. It needs a trusted publisher key\n" +
			"(--bundle-key or " + envBundleKeys + ").",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "mcp-url", Usage: "the gateway's MCP endpoint (default: http://<protocol.listen>/mcp; with --helper-prefix, the protocol.listen read there with `<prefix> ahto config`, not this host's)"},
			&ucli.StringSliceFlag{Name: "agent", Usage: "set up only this agent: " + strings.Join(setupAgents, ", ") + " (repeat for more; default: every one found)"},
			&ucli.StringFlag{Name: "tools", Usage: "the tools each agent's list shows: core+task is the core tools and the task group, written as ?tools= on the address (agents that call only listed tools, such as Claude Code, reach no others). An ahto entry already there is updated in place. Default: the gateway's own list (core)"},
			&ucli.StringFlag{Name: "identity", Value: "auto", Usage: "does the gateway ask for a sign-in: auto (ask the gateway at --mcp-url), on or off"},
			&ucli.StringFlag{Name: "helper-prefix", Usage: "run the headers helper through this command, for a gateway in a container (for example \"docker exec ahto\", which then runs ahto mcp-headers inside it). The stdio proxy runs through it too, so a docker or podman exec gets -i for it; any other prefix must pass stdin, which setup checks with an MCP handshake before it writes"},
			&ucli.StringFlag{Name: "owner-key", Usage: "with identity on and the gateway in a container on this machine (no network key here): an admin key file of its network, read once to admit the agent's own key and never written to the settings; when left out, an identity.owner_key_file already set is read instead (that file stays where the setting points, and any program of this OS user, agents included, can read it). Needs --gateway-peer (--gateway-network is optional). Keep that key off the agent user's disk afterwards (removable media, or another OS user)"},
			&ucli.StringFlag{Name: "gateway-peer", Usage: "with --owner-key: the gateway's peer id, from where it runs (`ahto p2p id --network <n>`); the owner key signs for no other gateway (setting identity.gateway_peer)"},
			&ucli.StringFlag{Name: "gateway-network", Usage: "with --owner-key, optional: also pin the network, the `sign-in fingerprint` that `ahto p2p network --network <n>` prints where the gateway runs (setting identity.gateway_network); the peer id alone already names one gateway"},
			&ucli.StringFlag{Name: "agent-role", Value: "member", Usage: "with identity on, whose rights the agents' sessions carry: " + strings.Join(identity.AgentPresets(), ", ") + " (agent credentials, member reads only), a list of grants such as read,tasks.write, or owner (the node's key)"},
			&ucli.BoolFlag{Name: "skills", Value: true, Usage: "copy ahto's skill to the agents' skill folders (--skills=false copies none)"},
			&ucli.BoolFlag{Name: "remove", Usage: "take back what ahto setup wrote (the agents' ahto server, the tap's addresses, the skills) and leave what was changed since; with --agent, for that agent only; with --skills=false, the servers only"},
			&ucli.BoolFlag{Name: "dry-run", Usage: "say what would change and change nothing"},
			&ucli.BoolFlag{Name: "bundle", Usage: "download the public crawl bundle (ahto bundle fetch) without asking"},
			bundleURLFlag("bundle-url"),
			bundleKeyFlag("bundle-key"),
			&ucli.BoolFlag{Name: "tap", Usage: "send Claude Code's and Codex's model calls through the agent tap (--tap=false takes it out)"},
			tapListenFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			remove := cmd.Bool("remove")
			if remove {
				for _, f := range cmd.LocalFlagNames() {
					if f != "remove" && f != "agent" && f != "dry-run" && f != "skills" {
						return fmt.Errorf("--remove goes with --agent, --skills and --dry-run only, not --%s", f)
					}
				}
			}
			capture := func(name string, args ...string) (string, error) {
				c := exec.CommandContext(ctx, name, args...) //nolint:gosec // an agent CLI from setupAgents, or the command --helper-prefix names, with ahto's own arguments
				out, err := c.Output()
				return string(out), err
			}
			url := cmd.String("mcp-url")
			switch prefix := cmd.String("helper-prefix"); {
			case url != "" || remove:
			case prefix != "":
				// The gateway the prefix reaches, not this host's own protocol.listen.
				u, err := prefixedMCPURL(prefix, capture)
				if err != nil {
					return err
				}
				url = u
				_, _ = fmt.Fprintf(cmd.Root().Writer, "mcp-url: %s, from protocol.listen where %q runs\n", url, prefix)
			default:
				url = "http://" + listenTarget(cfg.Protocol.Listen) + "/mcp"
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
				capture: capture,
				token:   func() string { t, _ := resolveWriteToken(cfg, false); return t },
			}
			if dir, err := identity.RemoteDir(); err == nil {
				s.recordPath = filepath.Join(dir, "setup.json")
			}
			s.noSkills = !cmd.Bool("skills")
			if remove {
				return s.remove(cmd.StringSlice("agent"))
			}
			if t := strings.TrimSpace(cmd.String("tools")); t != "" {
				if err := protocol.ValidateTools(t); err != nil {
					return fmt.Errorf("--tools: %w", plain(err))
				}
				s.tools = strings.ToLower(strings.Join(strings.Fields(t), ""))
			}
			s.probe = probeIdentity
			s.prove = proveStdioMCP
			s.handshake = handshakeHelper
			if r := cmd.String("agent-role"); r != "owner" {
				g, err := identity.ParseAgentGrants(r)
				if err != nil {
					return fmt.Errorf("--agent-role is owner, %w", plain(err))
				}
				s.agent = &g
			}
			if err := s.chooseAuth(ctx, cmd.String("identity"), cmd.String("helper-prefix")); err != nil {
				return err
			}
			if s.identity && cmd.String("helper-prefix") == "" && !s.dry {
				// A gateway elsewhere on this machine's loopback and no network key here: the
				// agent gets a key of its own, admitted once by the --owner-key admin key.
				pin := hostAdmitOf(cfg, cmd.String("owner-key"), cmd.String("gateway-peer"), cmd.String("gateway-network"))
				if err := admitHostAgent(ctx, cfg, s.listen, s.agent, pin, s.say); err != nil {
					return err
				}
				// One real sign-in, as the entry will make it, before anything is written or
				// reported as added: an entry that cannot sign in is a failure, not a success.
				if _, err := mcpHeaders(ctx, cfg, s.listen, s.agent); err != nil {
					return fmt.Errorf("an ahto entry written now could not sign in, so none was written: %w", err)
				}
			}
			if !s.identity && cmd.IsSet("agent-role") {
				s.say("agent-role: ignored, identity is off on this gateway (the agents use the write token)")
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

// prefixedMCPURL is the gateway's MCP endpoint as the target a --helper-prefix reaches has it:
// the protocol.listen that `<prefix> ahto config` prints, which setup uses when --mcp-url is
// not given. The host's own listen port says nothing about a gateway in a container. The
// prefix runs as the gateway's user, like the helper does; only that one setting is read.
func prefixedMCPURL(prefix string, capture func(name string, args ...string) (string, error)) (string, error) {
	f := asGatewayUserArgs(strings.Fields(prefix))
	if len(f) == 0 {
		return "", errors.New("--helper-prefix is empty")
	}
	out, err := capture(f[0], append(slices.Clone(f[1:]), "ahto", "config")...)
	if err != nil {
		return "", fmt.Errorf("could not read protocol.listen with %q (name the gateway with --mcp-url): %w", prefix+" ahto config", err)
	}
	var c struct {
		Protocol struct {
			Listen string `yaml:"listen"`
		} `yaml:"protocol"`
	}
	if err := yaml.Load([]byte(out), &c); err != nil {
		return "", fmt.Errorf("%q printed no settings I can read (name the gateway with --mcp-url): %w", prefix+" ahto config", err)
	}
	if c.Protocol.Listen == "" {
		return "", fmt.Errorf("%q printed no protocol.listen (name the gateway with --mcp-url)", prefix+" ahto config")
	}
	return "http://" + listenTarget(c.Protocol.Listen) + "/mcp", nil
}

// agentSetup is one run of ahto setup. lookPath and run are exec's in use and fakes in tests.
type agentSetup struct {
	out             io.Writer
	home, configDir string
	url             string
	appDirs         []string // where Grok Build.app is looked for; nil is /Applications and ~/Applications
	tools           string   // --tools: the ?tools= value the agents' address carries ("" leaves the address as --mcp-url)
	dry             bool
	lookPath        func(string) (string, error)
	run             func(name string, args ...string) error
	capture         func(name string, args ...string) (string, error) // run, answering its output
	token           func() string
	tok             *string
	identity        bool                                          // the gateway asks every call for a sign-in
	helper          string                                        // the command that prints the headers when identity is on
	listen          string                                        // host:port of --mcp-url, which the helper and the proxy dial
	proxy           []string                                      // the command and arguments of the stdio proxy, for agents that cannot run a helper
	prefixed        bool                                          // --helper-prefix is set: the proxy runs through it, and an entry that runs it another way is rewritten
	handshake       func(mcpURL string, helper []string) error    // runs an entry's headers helper and makes one MCP call with its headers; errHelperRefused when the gateway refuses it; nil skips the check
	prove           func(ctx context.Context, cmd []string) error // drives cmd as an MCP server on stdio (initialize, tools/list); nil skips the check
	agent           *identity.AgentGrants                         // the sessions are this agent credential's; nil is the node key's (owner)
	claudeEntry     claudeEntry
	cwd             string // the folder a local-scope entry belongs to; "" is the working folder
	probe           func(ctx context.Context, mcpURL string) (bool, error)
	unsure          bool         // --identity auto got no answer from the gateway
	bundle          *bundleOffer // the crawl bundle step; nil leaves it out
	tap             *bool        // --tap: nil leaves the agents' base URLs alone
	tapAddr         string       // the tap's address, as the agents reach it
	codexAuth       string       // how codex signs in, which picks its tap route
	noSkills        bool         // --skills=false: no skill is copied
	recordPath      string       // the record of what setup wrote (setupRecord); "" keeps none
	removing        bool         // --remove: an agent without the tap is not worth a line
}

// endpoint is the address an agent's ahto server is written with: s.url, with ?tools= when
// --tools names the groups the agent's list shows (core+task: the core tools and the task
// group; a client that calls only listed tools reaches no others).
func (s *agentSetup) endpoint() string {
	if s.tools == "" {
		return s.url
	}
	return baseURL(s.url) + "?tools=" + s.tools
}

// baseURL is u without its query.
func baseURL(u string) string { b, _, _ := strings.Cut(u, "?"); return b }

// staleTools says whether an entry's address u is this gateway's with another ?tools= than
// --tools writes: ahto setup --tools updates it in place instead of adding a second entry.
func (s *agentSetup) staleTools(u string) bool {
	return s.tools != "" && u != s.endpoint() && baseURL(u) == baseURL(s.url)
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
	if err := knownAgents(only); err != nil {
		return err
	}
	if err := s.proveProxy(ctx, only); err != nil {
		return err
	}
	// The bundle step does not depend on an agent being found, and its failure does not
	// undo the agents already set up.
	return errors.Join(s.connect(only), s.offerBundle(ctx))
}

func knownAgents(only []string) error {
	for _, a := range only {
		if !slices.Contains(setupAgents, a) {
			return fmt.Errorf("unknown agent %q: ahto setup knows %s", a, strings.Join(setupAgents, ", "))
		}
	}
	return nil
}

func (s *agentSetup) connect(only []string) error {
	var errs []error
	var roots []string // skill folders to fill, each once, in agent order
	found, added := 0, 0
	for _, a := range setupAgents {
		if len(only) > 0 && !slices.Contains(only, a) {
			continue
		}
		if a == "grok" && s.grokBuildOnly() {
			// The Grok Build app has no grok command and keeps its data in ~/.cursor (its
			// product.json dataFolderName, read 2026-12-08), so its ahto server and skill
			// are the ones of the cursor entry below.
			s.say("grok: Grok Build.app has no grok command and keeps its data in ~/.cursor; set up with the cursor entry")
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
			errs = append(errs, s.recordEntry(a))
		}
		if err := s.pointTap(a); err != nil {
			errs = append(errs, err)
			s.say("%s: %v", a, err)
		}
		if r := skillRoot[a]; !s.noSkills && !slices.Contains(roots, r) {
			roots = append(roots, r)
		}
	}
	for _, r := range roots {
		errs = append(errs, s.installSkills(r))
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
	if agent == "antigravity" {
		// The app puts no command on PATH: look for the bundle, or the terminal client's commands.
		for _, c := range []string{"antigravity", "agy", "antigravity-cli"} {
			if _, err := s.lookPath(c); err == nil {
				return true
			}
		}
		return s.hasApp("Antigravity.app")
	}
	bin := map[string]string{"claude": "claude", "codex": "codex", "grok": "grok", "gemini": "gemini", "cursor": "cursor", "vscode": "code"}[agent]
	if _, err := s.lookPath(bin); err == nil {
		return true
	}
	if agent == "cursor" {
		if s.grokBuildOnly() {
			return true // the Grok Build app reads ~/.cursor
		}
		_, err := os.Stat(filepath.Join(s.home, ".cursor"))
		return err == nil
	}
	return false
}

// grokBuildOnly says whether Grok Build is installed as its app only: no grok command on
// PATH, but Grok Build.app in /Applications or ~/Applications (macOS).
func (s *agentSetup) grokBuildOnly() bool {
	if _, err := s.lookPath("grok"); err == nil {
		return false
	}
	return s.hasApp("Grok Build.app")
}

// hasApp says whether a macOS app bundle is in /Applications or ~/Applications.
func (s *agentSetup) hasApp(name string) bool {
	dirs := s.appDirs
	if dirs == nil {
		dirs = []string{"/Applications", filepath.Join(s.home, "Applications")}
	}
	for _, dir := range dirs {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// register adds the MCP server to one agent, or brings one it has under the name ahto
// up to date when it points at s.url and lacks the auth the gateway needs, and says whether
// it changed the agent. A server that points elsewhere is never touched.
func (s *agentSetup) register(agent string) (bool, error) {
	has, err := s.has(agent)
	if err != nil {
		return false, err
	}
	if s.identity && agent != "claude" {
		return s.registerProxy(agent, has)
	}
	if has {
		return s.refresh(agent)
	}
	if s.dry {
		from := ""
		if agent == "claude" {
			from = " (its files name none; a dry run does not start Claude Code)"
		}
		s.say("%s: would add the MCP server ahto at %s with %s%s", agent, s.endpoint(), s.authName(), from)
		return false, nil
	}
	tok := s.writeToken()
	headers := map[string]string{}
	if tok != "" && !s.identity {
		headers["Ahto-Write"] = tok
	}
	switch agent {
	case "claude", "gemini", "grok":
		err = s.run(agent, s.addArgs(agent, tok, "user")...)
	case "vscode":
		b, _ := json.Marshal(map[string]any{"name": "ahto", "type": "http", "url": s.endpoint(), "headers": headers})
		err = s.run("code", "--add-mcp", string(b))
	case "codex":
		err = s.addCodex(headers)
	case "cursor":
		path, key := s.jsonAgent("cursor")
		err = editJSON(path, key, map[string]any{"url": s.endpoint(), "headers": headers})
	case "antigravity":
		path, key := s.jsonAgent("antigravity")
		err = editJSON(path, key, map[string]any{"serverUrl": s.endpoint(), "headers": headers})
	}
	if err != nil {
		return false, err
	}
	switch {
	case s.identity:
		s.say("%s: added the MCP server ahto with a headers helper that signs in (%s)", agent, s.helperShown())
	case tok == "":
		s.say("%s: added the MCP server ahto without a write token (the gateway uses none, so writes follow its own rules)", agent)
	default:
		s.say("%s: added the MCP server ahto with its write token", agent)
	}
	return true, nil
}

func (s *agentSetup) authName() string {
	if s.identity {
		return "a headers helper that signs in"
	}
	return "its write token"
}

// helperShown is the helper command for the output: it holds no secret.
func (s *agentSetup) helperShown() string { return s.helper }

// addArgs is the claude, gemini or grok command line that adds ahto. With identity on
// (Claude Code only) the server is JSON with a headersHelper; else it carries the write token.
func (s *agentSetup) addArgs(agent, tok, scope string) []string {
	if s.identity {
		b, _ := json.Marshal(map[string]any{"type": "http", "url": s.endpoint(), "headersHelper": s.helper})
		return []string{"mcp", "add-json", "--scope", scope, "ahto", string(b)}
	}
	args := []string{"mcp", "add"}
	if agent != "grok" { // grok mcp add writes the user config and has no --scope
		args = append(args, "--scope", scope)
	}
	args = append(args, "--transport", "http", "ahto", s.endpoint())
	if tok != "" {
		args = append(args, "--header", "Ahto-Write: "+tok) // variadic: last, or it swallows the name and URL
	}
	return args
}

// refresh handles an agent that already has a server named ahto. Only Claude Code's can be
// read back (claude mcp get), so only it is brought up to date: when it points at s.url and
// lacks what the gateway needs (with identity on, any entry, since its headersHelper cannot
// be read back; with identity off, the current write token). It is replaced in its own scope.
func (s *agentSetup) refresh(agent string) (bool, error) {
	keep := func(why string) (bool, error) {
		s.say("%s: already has an MCP server named ahto; left it as it is%s", agent, printable(why))
		return false, nil
	}
	if agent != "claude" {
		return keep(" (if its writes are refused, remove it there and run ahto setup again)")
	}
	if s.unsure {
		return keep(" (gateway unreachable, entry kept; use --identity on|off to choose)")
	}
	e := s.claudeEntry
	if e.url == "" {
		return keep(" (its address could not be read)")
	}
	stale := s.staleTools(e.url)
	if e.url != s.url && e.url != s.endpoint() && !stale {
		return keep(" (it points at " + cmp.Or(e.written, e.url) + ", not " + s.url + ")")
	}
	refused := ""
	if h := s.keptHelper(e.scope); s.identity && h != "" {
		// One handshake with the helper as it stands. Only the gateway's refusal counts, and
		// only a helper ahto wrote is replaced for it: someone else's helper is kept, with the
		// line to run, and a helper that did not run is kept and reported.
		// A dry run makes none: it changes nothing and signs in nowhere.
		kind, why := s.checkHelper(h)
		untried, refusal, failure := "", "", ""
		if s.dry {
			untried = "; not tried in a dry run, and a run replaces one of ahto's that the gateway refuses"
			if kind == helperOther {
				untried = "; not tried in a dry run"
			}
		} else {
			refusal, failure = s.probeHelper(h, e.url)
		}
		switch {
		case failure != "" && s.agent != nil && (kind != helperOther || ahtoShaped(h)):
			// A helper ahto wrote that does not run (a node key the network revoked, a container
			// that cannot reach it) is treated like a refused one: the agent helper handshakes
			// first, and only then does it replace the entry.
			refused = "did not run: " + failure
		case failure != "":
			return keep(" (its headers helper did not run, so it was not replaced: " + failure + ")")
		case kind == helperOther && refusal != "":
			return keep(" (it has a headers helper, kept: " + why + "; the gateway refuses it: " + refusal +
				"; to replace it, run claude mcp remove ahto --scope " + e.scope + " and then ahto setup again)")
		case kind == helperOther || (kind == helperOtherRole && refusal == ""):
			return keep(" (it has a headers helper, kept: " + why + untried + ")")
		case refusal != "":
			if s.agent == nil {
				return keep(" (its headers helper was refused: " + refusal + "; --agent-role owner signs in with the node's key, which an agent never gets, so run setup again with an agent role)")
			}
			refused = "was refused: " + refusal
		case kind == helperCurrent && !stale:
			return keep(" (it already has a headers helper" + untried + ")")
		}
	}
	tok := ""
	if !s.identity {
		if tok = s.writeToken(); !stale && (tok == "" || e.headers["Ahto-Write"] == tok) {
			return keep("")
		}
	}
	switch e.scope {
	case "local", "user":
	default:
		return keep(" (it is in the " + e.scope + " scope, a file you share: edit it there)")
	}
	if s.dry {
		s.say("%s: would replace the MCP server ahto in the %s scope with %s at %s", agent, e.scope, s.authName(), s.endpoint())
		return false, nil
	}
	if refused != "" {
		// The new helper must work before the old entry goes: a replacement that is refused too
		// (the credential cannot be admitted, the container is down) leaves the entry as it was.
		argv, _ := splitCommand(s.helper)
		if err := s.handshake(s.endpoint(), argv); err != nil {
			return keep(" (its headers helper " + refused + "; the agent credential helper " + s.helper + " did not work either: " + err.Error() + ")")
		}
	}
	args := s.addArgs(agent, tok, e.scope)
	if err := s.run("claude", "mcp", "remove", "ahto", "--scope", e.scope); err != nil {
		return false, err
	}
	if err := s.run("claude", args...); err != nil {
		return false, fmt.Errorf("removed the old ahto server from the %s scope but could not add the new one; add it again with ahto setup: %w", e.scope, err)
	}
	s.say("%s: replaced the MCP server ahto in the %s scope; it now has %s at %s", agent, e.scope, s.authName(), s.endpoint())
	if refused != "" {
		s.say("%s: its old headers helper %s; the new one signs in with the agent credential %s, never the node's key", agent, refused, s.roleName())
	}
	return true, nil
}

// errHelperRefused is a headers helper whose sign-in the gateway refuses: only the gateway's
// own answer counts (401, 403, or unauthenticated in a 200).
var errHelperRefused = errors.New("refused")

// errHelperFailed is a headers helper that did not run to an answer. It is reported and the
// entry is kept.
var errHelperFailed = errors.New("did not run")

// probeHelper runs the kept helper h once (handshake). refusal is the gateway's refusal of it;
// failure is why it did not run to an answer (a timeout, a missing binary, a container that
// is down). Both are "" when it works, or when the gateway could not be reached.
func (s *agentSetup) probeHelper(h, mcpURL string) (refusal, failure string) {
	if s.handshake == nil {
		return "", ""
	}
	argv, err := splitCommand(h)
	if err != nil {
		return "", ""
	}
	switch err := s.handshake(mcpURL, argv); {
	case errors.Is(err, errHelperRefused):
		return err.Error(), ""
	case errors.Is(err, errHelperFailed):
		return "", err.Error()
	}
	return "", ""
}

// handshakeHelper is agentSetup.handshake: it makes the headers with argv (the way
// `ahto mcp-proxy --headers-helper` does) and sends one tools/list to mcpURL with them. Only
// the gateway's answer is a refusal (errHelperRefused): a 401 or 403, or an unauthenticated
// tool result ("sign in first"). A helper that did not run is errHelperFailed; any other
// failure is returned as it is.
func handshakeHelper(mcpURL string, argv []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), proveTimeout)
	defer cancel()
	p, err := newMCPProxy(mcpURL, helperHeaders(asGatewayUserArgs(argv)))
	if err != nil {
		return err
	}
	var out bytes.Buffer
	err = p.exchange(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`), &out)
	var d *gatewayDown
	var a *gatewayAnswer
	switch {
	case err == nil && unauthenticatedResult(bytes.TrimSpace(out.Bytes())):
		return fmt.Errorf("%w: the gateway answered unauthenticated (sign in first)", errHelperRefused)
	case err == nil:
		return nil
	case errors.As(err, &a) && (a.status == http.StatusUnauthorized || a.status == http.StatusForbidden):
		return fmt.Errorf("%w: the gateway answered %d", errHelperRefused, a.status)
	case errors.As(err, &d) && strings.HasPrefix(d.why, "the headers helper"):
		// The helper did not run (a timeout, a prompt, a missing binary, a container that is
		// down): no answer from the gateway, so no refusal.
		return fmt.Errorf("%w: %s", errHelperFailed, d.why)
	}
	return err
}

// helperKind says what refresh does with a stored helper h when identity is on.
type helperKind int

const (
	helperCurrent   helperKind = iota // ahto's shape, the right address and role: keep
	helperStale                       // ahto's shape and role, a missing or other address: replace
	helperOther                       // another command or shape (someone else's): keep, and say why
	helperOtherRole                   // ahto's shape with another role than this run's: keep, unless the gateway refuses it
)

// checkHelper reads h against the helper this run would write. It is ahto's only when it is
// `<head> mcp-headers`, then an optional `--listen X` (or `--listen=X`), then an optional
// `--member` or `--grants X`, and nothing else, where <head> is the new helper's own. The role is never
// changed: a helper with another --member or --grants setting is kept, unless the gateway refuses it
// or it does not run: then refresh replaces it with this run's role, after the new helper handshakes.
func (s *agentSetup) checkHelper(h string) (helperKind, string) {
	i := strings.Index(s.helper, " mcp-headers")
	if i < 0 || s.listen == "" {
		return helperOther, "it cannot be compared with the one ahto would write"
	}
	rest, ok := strings.CutPrefix(h, s.helper[:i+len(" mcp-headers")])
	if !ok || (rest != "" && rest[0] != ' ') {
		return helperOther, "its command is not " + s.helper[:i+len(" mcp-headers")] + ", so it is not one ahto wrote"
	}
	got, have, f := helperFlags(rest)
	have, ok = grantsKey(have)
	if !ok {
		return helperOther, "its --grants value is not one ahto wrote"
	}
	if len(f) > 0 {
		return helperOther, "it has more than --listen and --member or --grants (" + strings.Join(f, " ") + "), so it is not one ahto wrote"
	}
	if want := s.roleName(); have != want {
		return helperOtherRole, "its role differs from this run's (" + have + " there, " + want + " here); setup never changes the role"
	}
	if got != s.listen {
		return helperStale, ""
	}
	return helperCurrent, ""
}

// ahtoShaped is whether h is the shape setup writes for an ahto helper, whatever address or
// role: `ahto mcp-headers` by name or by the path of the binary setup wrote, or `docker|podman exec [-u <user>] <container> ahto
// mcp-headers`, then --listen and a role as helperFlags reads them, and nothing else. checkHelper
// compares with the helper this run would write (another prefix is "someone else's" there); a
// helper that did not run is replaced when it is ahto's by shape, since the run's agent helper
// handshakes first. A path to another binary, a flag before exec (-H, --context), docker run,
// -e, -w, and a shell in between are not setup's.
func ahtoShaped(h string) bool {
	hp, ok := readHelper(h)
	if !ok || len(hp.head) == 0 {
		return false
	}
	head := hp.head
	if len(head) == 1 {
		// ahto by name, or the quoted path of the binary an older setup wrote (shellQuote of
		// os.Executable), which may be gone after an upgrade.
		if filepath.Base(strings.Trim(head[0], `'"`)) != "ahto" {
			return false
		}
	} else if head[len(head)-1] != "ahto" || !shapedExec(head) {
		return false
	}
	_, ok = grantsKey(hp.role)
	return ok && len(hp.extra) == 0
}

// helperParts is a stored `<head> mcp-headers [--listen X] [role]` helper read once: the words
// before mcp-headers, and what helperFlags makes of the rest. ahtoShaped, ahto doctor's
// pathOf and the entry readers all go through readHelper.
type helperParts struct {
	head   []string
	listen string
	role   string // as written (see helperFlags)
	extra  []string
}

// readHelper splits h at " mcp-headers"; false when h has none (another command).
func readHelper(h string) (helperParts, bool) {
	i := strings.Index(h, " mcp-headers")
	if i < 0 {
		return helperParts{}, false
	}
	hp := helperParts{head: strings.Fields(h[:i])}
	hp.listen, hp.role, hp.extra = helperFlags(h[i+len(" mcp-headers"):])
	return hp, true
}

// grantsKey is the credential key of a role as helperFlags returns it: owner and member as
// they are, a preset or a list of grants as the key identity.ParseAgentGrants gives it. false
// for a grants value ahto would not have written.
func grantsKey(role string) (string, bool) {
	if role == "owner" || role == "member" {
		return role, true
	}
	g, err := identity.ParseAgentGrants(strings.Trim(role, `'"`))
	if err != nil {
		return role, false
	}
	return g.Key, true
}

// shapedExec is whether the words head (a prefix and the binary's name) are `docker|podman exec`
// with at most the user and tty flags setup adds, and one container before ahto.
func shapedExec(head []string) bool {
	f := strings.Fields(splitHead(head)) // the prefix: docker or podman, and no -i
	if is, _ := execFlag(f, 'i', "--interactive"); !is {
		return false
	}
	for _, fl := range []struct {
		short byte
		long  string
	}{{'e', "--env"}, {'w', "--workdir"}} {
		if _, has := execFlag(f, fl.short, fl.long); has {
			return false
		}
	}
	rest := f[2:]
	for len(rest) > 0 {
		switch a := rest[0]; {
		case a == "-u" || a == "--user":
			rest = rest[min(2, len(rest)):]
		case strings.HasPrefix(a, "--user=") || a == "-t" || a == "--tty" || a == "--interactive":
			rest = rest[1:]
		default:
			return len(rest) == 1 && !strings.HasPrefix(a, "-")
		}
	}
	return false
}

// helperFlags reads what follows `mcp-headers` in a helper (or in an mcp-proxy command's
// words): an optional --listen X (or --listen=X), then an optional --member or --grants X
// (or --grants=X). It returns the address, the role as written ("owner" when none, "member",
// or the grants value) and the words left over. checkHelper and ahto doctor both read a
// stored helper through it.
func helperFlags(rest string) (listen, role string, extra []string) {
	f := strings.Fields(rest)
	if len(f) > 1 && f[0] == "--listen" {
		listen, f = strings.Trim(f[1], `'"`), f[2:]
	} else if len(f) > 0 && strings.HasPrefix(f[0], "--listen=") {
		listen, f = strings.Trim(strings.TrimPrefix(f[0], "--listen="), `'"`), f[1:]
	}
	role = "owner"
	switch {
	case len(f) > 0 && f[0] == "--member":
		role, f = "member", f[1:]
	case len(f) > 1 && f[0] == "--grants":
		role, f = f[1], f[2:]
	case len(f) > 0 && strings.HasPrefix(f[0], "--grants="):
		role, f = strings.TrimPrefix(f[0], "--grants="), f[1:]
	}
	return listen, role, f
}

// roleName is the credential this run sets up: the key of its agent grants, or owner.
func (s *agentSetup) roleName() string {
	if s.agent != nil {
		return s.agent.Key
	}
	return "owner"
}

// roleArgs is the flags that carry the role to the helper and the proxy: none for owner,
// --member for member (as before presets), else --grants and the preset or list.
func (s *agentSetup) roleArgs() []string {
	switch {
	case s.agent == nil:
		return nil
	case s.agent.Key == "member":
		return []string{"--member"}
	}
	return []string{"--grants", s.agent.Spec()}
}

// keptHelper is the headersHelper of Claude Code's ahto server in scope, read from its
// config file (claude mcp get does not show it). "" for none or a file that cannot be read.
func (s *agentSetup) keptHelper(scope string) string {
	if scope == "project" { // a file the project shares: setup neither runs nor replaces its helper
		return ""
	}
	e, _ := s.entry("claude", scope)
	h, _ := e["headersHelper"].(string)
	return h
}

// folder is the folder a local-scope entry belongs to.
func (s *agentSetup) folder() string {
	if s.cwd == "" {
		// os.Getwd answers the shell's PWD, links and all; Claude Code keeps its entries under the real path.
		s.cwd, _ = os.Getwd()
		if p, err := filepath.EvalSymlinks(s.cwd); err == nil {
			s.cwd = p
		}
	}
	return s.cwd
}

// entry is the ahto server in the agent's own config file, nil when it has none. Claude Code has
// one per scope: user is mcpServers in .claude.json, local is projects[folder].mcpServers.
func (s *agentSetup) entry(agent, scope string) (map[string]any, error) {
	var m map[string]any
	key := "mcpServers"
	switch agent {
	case "codex", "grok":
		b, err := readIfAny(s.tomlPath(agent))
		if err != nil {
			return nil, err
		}
		t, _ := splitTOMLTable(b, "mcp_servers.ahto")
		if err := toml.Unmarshal([]byte(t), &m); err != nil {
			return nil, fmt.Errorf("the ahto server in %s cannot be read: %w", s.tomlPath(agent), err)
		}
		key = "mcp_servers"
	default:
		path := claudeJSONPath(s.home)
		if agent != "claude" {
			if path, key = s.jsonAgent(agent); path == "" {
				return nil, nil
			}
		} else if scope == "project" {
			return s.projectEntry()
		}
		b, err := readIfAny(path)
		if err != nil || !bytes.Contains(b, []byte(`"ahto"`)) { // a file without it need not be plain JSON
			return nil, err
		}
		if m, err = parseJSON(path, b); err != nil {
			return nil, err
		}
		if scope == "local" {
			p, _ := m["projects"].(map[string]any)
			m, _ = p[s.localRoot()].(map[string]any)
		}
	}
	servers, _ := m[key].(map[string]any)
	e, _ := servers["ahto"].(map[string]any)
	return e, nil
}

// entryCommand is the command and arguments of an entry that runs a program, nil for another.
func entryCommand(e map[string]any) []string {
	c, _ := e["command"].(string)
	if c == "" {
		return nil
	}
	cmd := []string{c}
	args, _ := e["args"].([]any)
	for _, x := range args {
		a, _ := x.(string)
		cmd = append(cmd, a)
	}
	return cmd
}

// chooseAuth decides whether the gateway asks for a sign-in (mode on, off, or auto: ask the
// gateway) and, if so, what command prints the headers for it.
func (s *agentSetup) chooseAuth(ctx context.Context, mode, prefix string) error {
	switch mode {
	case "on":
		s.identity = true
	case "off":
	case "auto", "":
		on, err := s.probe(ctx, s.url)
		if err != nil {
			s.say("identity: could not ask the gateway at %s (%v); treating it as off for a new entry (use --identity on to say otherwise)", s.url, err)
			s.unsure = true
		}
		s.identity = on
	default:
		return fmt.Errorf("--identity is auto, on or off, not %q", mode)
	}
	if !s.identity {
		return nil
	}
	role := ""
	for _, a := range s.roleArgs() {
		role += " " + shellQuote(a)
	}
	proxy := append([]string{"mcp-proxy", "--url", s.endpoint()}, s.roleArgs()...)
	// The helper dials the gateway at the host and port of --mcp-url, with or without a
	// prefix: a prefixed one runs where the gateway is, but that gateway may listen on
	// another port than its own protocol.listen.
	addr, err := urlDialAddr(s.url)
	if err != nil {
		return fmt.Errorf("--mcp-url %w", err)
	}
	s.listen = addr
	listen := " --listen " + shellQuote(s.listen) + role
	if prefix != "" {
		prefix = asGatewayUser(prefix)
		s.helper = prefix + " ahto mcp-headers" + listen
		s.proxy = append(append(interactivePrefix(strings.Fields(prefix)), "ahto"), proxy...)
		s.prefixed = true
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		exe = "ahto"
	}
	s.helper = shellQuote(exe) + " mcp-headers" + listen
	s.proxy = append([]string{exe}, proxy...)
	return nil
}

// interactivePrefix adds -i to a prefix that is `docker exec` or `podman exec` without it. The
// proxy speaks MCP on stdin, and an exec without -i gives it none: the client then waits for
// answers that never come (issue 1223). The headers helper needs no stdin, so it keeps the
// prefix as written. Any other prefix is left alone: setup's check of the written command
// (proveProxy) fails for one that drops stdin.
func interactivePrefix(f []string) []string {
	if is, has := execFlag(f, 'i', "--interactive"); !is || has {
		return f
	}
	return append([]string{f[0], "exec", "-i"}, f[2:]...)
}

// gatewayUser is the user the gateway image runs as (deploy/docker/Dockerfile, uid 10001).
const gatewayUser = "ahto"

// asGatewayUser adds -u ahto to a prefix that is `docker exec` or `podman exec` with no user
// of its own. An exec runs as the image's default user unless told otherwise, and the
// helper must run as the user that owns the gateway's files: it writes the node's own agent
// list there (identity.LocalAgents), which no other user may write. A prefix that names a
// user, and any other prefix, is left as written.
func asGatewayUser(prefix string) string {
	f := strings.Fields(prefix)
	return strings.Join(asGatewayUserArgs(f), " ")
}

// asGatewayUserArgs is asGatewayUser for a command already split into words (the
// mcp-proxy --headers-helper), which it returns unchanged unless it needs the user.
func asGatewayUserArgs(f []string) []string {
	if is, has := execFlag(f, 'u', "--user"); !is || has {
		return f
	}
	return append([]string{f[0], "exec", "-u", gatewayUser}, f[2:]...)
}

// execFlag reads the words f of a `docker exec` or `podman exec` command: whether it is one,
// and whether it carries the short flag (alone or in a cluster of them) or the long flag.
func execFlag(f []string, short byte, long string) (isExec, has bool) {
	if len(f) < 2 || f[1] != "exec" || (filepath.Base(f[0]) != "docker" && filepath.Base(f[0]) != "podman") {
		return false, false
	}
	valued := map[string]bool{"--user": true, "--env": true, "--workdir": true, "--env-file": true, "--detach-keys": true}
	for i := 2; i < len(f); i++ {
		a := f[i]
		switch {
		case a == long || strings.HasPrefix(a, long+"="):
			return true, true
		case strings.HasPrefix(a, "--"):
			if valued[a] {
				i++ // its value is the next word
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			// A cluster of short flags: the flag anywhere before one that takes a value (-u, -e,
			// -w, whose value is the rest of the word or the next one) is present.
			for j := 1; j < len(a); j++ {
				if a[j] == short {
					return true, true
				}
				if strings.IndexByte("euw", a[j]) >= 0 {
					if j == len(a)-1 {
						i++
					}
					break
				}
			}
		default:
			return true, false // the container name: flags end here
		}
	}
	return true, false
}

// shellQuote leaves a plain word as it is and single-quotes anything else.
func shellQuote(w string) string {
	if w != "" && strings.Trim(w, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+:@%") == "" {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}

// probeIdentity asks the gateway whose MCP endpoint is mcpURL for a sign-in challenge,
// which needs no key: an answer means identity is on, a refusal that identity is off.
func probeIdentity(ctx context.Context, mcpURL string) (bool, error) {
	addr, err := urlDialAddr(mcpURL)
	if err != nil {
		return false, fmt.Errorf("--mcp-url %w", err)
	}
	scheme, _, _ := strings.Cut(strings.ToLower(mcpURL), "://")
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = identity.CallJSON(ctx, http.MethodPost, scheme+"://"+addr+"/v1/identity/signin/challenge", "",
		&identityv1.CreateSignInChallengeRequest{}, &identityv1.CreateSignInChallengeResponse{})
	var se *identity.StatusError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &se) && (se.Status == http.StatusBadRequest || se.Status == http.StatusNotFound || se.Status == http.StatusNotImplemented):
		return false, nil // FAILED_PRECONDITION: identity is off on this node
	case errors.As(err, &se) && se.Status >= 300 && se.Status < 400: // nothing is sent after it
		return false, redirected(scheme)
	}
	return false, errors.New("no answer")
}

// redirected says what to do when the gateway answers a call with a redirect. For http it is
// most often a server in front that sends http to https; for https another page, such as a
// sign-in, stands in front.
func redirected(scheme string) error {
	if scheme == "http" {
		return errors.New("the gateway redirected; use its https URL")
	}
	return errors.New("the gateway redirected; use the address it answers on")
}

// claudeEntry is what `claude mcp get ahto` shows of a server: its scope (local, user,
// project), its URL and its fixed headers. A headersHelper is not shown.
type claudeEntry struct {
	scope, url string
	written    string // the url as the file has it, when that was read: what is shown, since url may hold a value of the environment
	headers    map[string]string
}

// envInURL is what Claude Code fills in from the environment: ${NAME} and ${NAME:-default}, not a bare $NAME.
var envInURL = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*(:-[^}]*)?\}`)

// claudeFromFiles fills claudeEntry from Claude Code's own files, in the order Claude Code takes them. A dry run
// asks no `claude mcp get`: that connects to the server, with the entry's headers.
func (s *agentSetup) claudeFromFiles() (bool, error) {
	for _, scope := range []string{"local", "project", "user"} {
		m, err := s.entry("claude", scope)
		if err != nil {
			return false, fmt.Errorf("a dry run does not start Claude Code, and its file cannot be read: %w", err)
		}
		if m == nil {
			continue
		}
		e := claudeEntry{scope: scope, headers: map[string]string{}}
		e.written, _ = m["url"].(string)
		e.url = envInURL.ReplaceAllStringFunc(e.written, func(v string) string {
			name, def, _ := strings.Cut(v[2:len(v)-1], ":-")
			return cmp.Or(os.Getenv(name), def)
		})
		h, _ := m["headers"].(map[string]any)
		for k, v := range h {
			e.headers[k], _ = v.(string)
		}
		s.claudeEntry = e
		return true, nil
	}
	s.claudeEntry = claudeEntry{}
	return false, nil
}

// projectEntry is the ahto server of the nearest .mcp.json that names one, from the folder upwards, as Claude Code takes
// it. Claude Code leaves it out until the person has approved it; the files do not say that in one place, so this does not look.
func (s *agentSetup) projectEntry() (map[string]any, error) {
	for dir := s.folder(); ; dir = filepath.Dir(dir) {
		path := filepath.Join(dir, ".mcp.json")
		b, err := readIfAny(path)
		if err != nil {
			return nil, err
		}
		if bytes.Contains(b, []byte(`"ahto"`)) {
			m, err := parseJSON(path, b)
			if err != nil {
				return nil, err
			}
			servers, _ := m["mcpServers"].(map[string]any)
			if e, _ := servers["ahto"].(map[string]any); e != nil {
				return e, nil
			}
		}
		if dir == filepath.Dir(dir) {
			return nil, nil
		}
	}
}

// localRoot is the folder Claude Code keeps an entry of the local scope under.
func (s *agentSetup) localRoot() string { return git.MainRoot(s.folder()) }

func parseClaudeGet(out string) claudeEntry {
	e := claudeEntry{headers: map[string]string{}}
	inHeaders := false
	for _, l := range strings.Split(out, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, "Scope:"):
			f := strings.Fields(strings.TrimPrefix(t, "Scope:"))
			if len(f) > 0 {
				e.scope = strings.ToLower(f[0])
			}
			inHeaders = false
		case strings.HasPrefix(t, "URL:"):
			e.url = strings.TrimSpace(strings.TrimPrefix(t, "URL:"))
			inHeaders = false
		case t == "Headers:":
			inHeaders = true
		case inHeaders && strings.HasPrefix(l, "    "):
			if k, v, ok := strings.Cut(t, ": "); ok {
				e.headers[k] = v
			}
		default:
			inHeaders = false
		}
	}
	return e
}

// has says whether an agent already has a server named ahto, from its own command or file.
func (s *agentSetup) has(agent string) (bool, error) {
	switch agent {
	case "claude":
		if s.dry {
			return s.claudeFromFiles()
		}
		out, err := s.capture("claude", "mcp", "get", "ahto")
		s.claudeEntry = parseClaudeGet(out)
		return err == nil, nil
	case "codex", "grok":
		b, err := readIfAny(s.tomlPath(agent))
		t, _ := splitTOMLTable(b, "mcp_servers.ahto")
		return t != "", err
	case "gemini", "antigravity", "cursor", "vscode":
		if path, key := s.jsonAgent(agent); path != "" {
			return jsonHas(path, key)
		}
	}
	return false, nil
}

// addCodex appends the server to ~/.codex/config.toml: codex mcp add takes no header.
func (s *agentSetup) addCodex(headers map[string]string) error {
	body := fmt.Sprintf("url = %s\n", agent.TOMLString(s.endpoint()))
	if t, ok := headers["Ahto-Write"]; ok {
		body += fmt.Sprintf("http_headers = { %s = %s }\n", agent.TOMLString("Ahto-Write"), agent.TOMLString(t))
	}
	return setTOMLServer(s.tomlPath("codex"), body)
}

// tomlPath is the config.toml of an agent that keeps its servers in TOML (codex, grok).
func (s *agentSetup) tomlPath(agent string) string {
	return filepath.Join(s.home, "."+agent, "config.toml")
}

// setTOMLServer sets [mcp_servers.ahto] in a codex-style config.toml to body, taking out
// the table it had (with its sub-tables) and keeping the rest of the file.
func setTOMLServer(path, body string) error {
	old, err := readIfAny(path)
	if err != nil {
		return err
	}
	_, rest := splitTOMLTable(old, "mcp_servers.ahto")
	if rest = strings.TrimRight(rest, "\n"); rest != "" {
		rest += "\n"
	}
	return writePrivate(path, []byte(rest+"\n[mcp_servers.ahto]\n"+body))
}

// splitTOMLTable cuts the table [name] and its sub-tables [name.x] out of b: table is those
// lines ("" when there are none) and rest is everything else. Comments after the table's last key
// are not its own (they belong to what follows, or are a table commented out), so they are in rest.
func splitTOMLTable(b []byte, name string) (table, rest string) {
	var in, out, after strings.Builder // after: comments and the lines behind them, until it is known whose they are
	skip := false
	for _, l := range strings.SplitAfter(string(b), "\n") {
		t := strings.TrimSpace(l)
		head := strings.HasPrefix(t, "[")
		if head {
			skip = t == "["+name+"]" || strings.HasPrefix(t, "["+name+".")
		}
		if skip && (strings.HasPrefix(t, "#") || (t == "" && after.Len() > 0)) {
			after.WriteString(l)
			continue
		}
		to := &out
		if skip {
			to = &in
		}
		to.WriteString(after.String())
		after.Reset()
		to.WriteString(l)
	}
	out.WriteString(after.String())
	return in.String(), out.String()
}

// installSkills copies every shipped skill to root/<name> under home and records each file, leaving
// a folder that is a link (someone's own checkout) alone.
func (s *agentSetup) installSkills(root string) error {
	all, err := skills.All()
	if err != nil {
		return err
	}
	for _, sk := range all {
		dir := filepath.Join(s.home, root, sk.Name)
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
		if err := s.record(func(r *setupRecord) {
			for _, f := range sk.Files {
				r.Skills[root+"/"+sk.Name+"/"+f.Path] = sumOf(f.Data)
			}
		}); err != nil {
			return err
		}
		s.say("skill %s: wrote %s", sk.Name, show)
	}
	return nil
}

func readIfAny(path string) ([]byte, error) {
	b, err := os.ReadFile(path) //nolint:gosec // the agent config file setup edits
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

// registerProxy sets up an agent that cannot run a command for headers (every one but Claude
// Code) when identity is on: its ahto server is ahto mcp-proxy on stdio, which signs in and
// forwards to the gateway. An entry it has already is kept unless it is the plain HTTP
// server at s.url, which the gateway refuses, and that is replaced.
func (s *agentSetup) registerProxy(agent string, has bool) (bool, error) {
	if len(s.proxy) == 0 {
		return false, errors.New("no proxy command (chooseAuth was not run with identity on)")
	}
	if has {
		kind, at, have, err := s.proxyEntry(agent)
		if err != nil {
			return false, err
		}
		keep := func(why string) (bool, error) {
			s.say("%s: already has an MCP server named ahto; left it as it is%s", agent, printable(why))
			return false, nil
		}
		switch {
		case s.unsure:
			return keep(" (gateway unreachable, entry kept; use --identity on|off to choose)")
		case kind == "proxy" && !s.staleTools(at) && !s.relaunch(have):
			return keep(" (it already signs in through ahto mcp-proxy)")
		case kind != "http" && kind != "proxy":
			return keep(" (it points elsewhere, or its address could not be read)")
		case s.dry:
			s.say("%s: would replace the MCP server ahto at %s with ahto mcp-proxy, which signs in, at %s", agent, at, s.endpoint())
			return false, nil
		}
		if err := s.writeProxy(agent, true); err != nil {
			return false, err
		}
		s.say("%s: replaced the MCP server ahto with ahto mcp-proxy, which signs in (%s)", agent, s.proxyShown())
		return true, nil
	}
	if s.dry {
		s.say("%s: would add the MCP server ahto as ahto mcp-proxy, which signs in", agent)
		return false, nil
	}
	if err := s.writeProxy(agent, false); err != nil {
		return false, err
	}
	s.say("%s: added the MCP server ahto as ahto mcp-proxy, which signs in (%s)", agent, s.proxyShown())
	return true, nil
}

// relaunch says whether an entry's proxy command (command and arguments) runs the proxy
// another way than this run's --helper-prefix does, with the same role: a host `ahto
// mcp-proxy` where the prefix says the gateway's container, or a `docker exec` with no -i. The
// role is never changed, so an entry with another one is kept.
func (s *agentSetup) relaunch(have []string) bool {
	if !s.prefixed {
		return false
	}
	h, _, r := proxyParts(have)
	wh, _, wr := proxyParts(s.proxy)
	return !slices.Equal(h, wh) && slices.Equal(r, wr)
}

// proxyParts splits a proxy command (command and arguments) into what runs it (everything
// before mcp-proxy), its --url value, and the other arguments after mcp-proxy (the role).
func proxyParts(c []string) (head []string, url string, role []string) {
	i := slices.Index(c, "mcp-proxy")
	if i < 0 {
		return c, "", nil
	}
	role = slices.Clone(c[i+1:])
	if j := slices.Index(role, "--url"); j >= 0 && j+1 < len(role) {
		url = role[j+1]
		role = slices.Delete(role, j, j+2)
	}
	return c[:i], url, role
}

// proveProxy drives the exact proxy command setup will write, as an MCP client would:
// initialize, then one read (tools/list). A command that does not answer is a failure, so
// nothing is written for it.
func (s *agentSetup) proveProxy(ctx context.Context, only []string) error {
	if s.prove == nil || !s.identity || s.dry || len(s.proxy) == 0 {
		return nil
	}
	for _, a := range setupAgents {
		if a != "claude" && (len(only) == 0 || slices.Contains(only, a)) && s.present(a) {
			if err := s.prove(ctx, s.proxy); err != nil {
				return fmt.Errorf("the entry setup would write (%s) did not answer an MCP handshake, so none was written: %w", s.proxyShown(), err)
			}
			return nil
		}
	}
	return nil
}

// proxyShown is the proxy command for the output: it holds no secret.
func (s *agentSetup) proxyShown() string { return strings.Join(s.proxy, " ") }

// proxyServer is the stdio server entry of the proxy, for the agents that keep JSON.
func (s *agentSetup) proxyServer() map[string]any {
	args := make([]any, 0, len(s.proxy))
	for _, a := range s.proxy[1:] {
		args = append(args, a)
	}
	return map[string]any{"command": s.proxy[0], "args": args}
}

// jsonAgent is where an agent that keeps its servers in a JSON file has them.
func (s *agentSetup) jsonAgent(agent string) (path, key string) {
	switch agent {
	case "cursor":
		return filepath.Join(s.home, ".cursor", "mcp.json"), "mcpServers"
	case "gemini":
		return filepath.Join(s.home, ".gemini", "settings.json"), "mcpServers"
	case "antigravity":
		// antigravity.google/docs/mcp and the installed app, read 2026-12-08: the global config is
		// ~/.gemini/config/mcp_config.json, not Gemini CLI's settings.json.
		return filepath.Join(s.home, ".gemini", "config", "mcp_config.json"), "mcpServers"
	case "vscode":
		if s.configDir != "" {
			return filepath.Join(s.configDir, "Code", "User", "mcp.json"), "servers"
		}
	}
	return "", ""
}

// writeProxy writes the proxy as the agent's ahto server. replace says one is there to take out.
func (s *agentSetup) writeProxy(agent string, replace bool) error {
	switch agent {
	case "codex", "grok":
		return s.writeProxyTOML(s.tomlPath(agent))
	case "vscode":
		if !replace {
			srv := s.proxyServer()
			srv["name"], srv["type"] = "ahto", "stdio"
			b, _ := json.Marshal(srv)
			return s.run("code", "--add-mcp", string(b))
		}
	}
	path, key := s.jsonAgent(agent)
	if path == "" {
		return fmt.Errorf("%s: cannot find its config folder; add the ahto server by hand: %s", agent, s.proxyShown())
	}
	srv := s.proxyServer()
	if agent == "vscode" {
		srv["type"] = "stdio"
	}
	return editJSON(path, key, srv)
}

// writeProxyTOML sets [mcp_servers.ahto] in a codex-style config.toml to the stdio proxy.
func (s *agentSetup) writeProxyTOML(path string) error {
	args := make([]string, 0, len(s.proxy))
	for _, a := range s.proxy[1:] {
		args = append(args, agent.TOMLString(a))
	}
	return setTOMLServer(path, fmt.Sprintf("command = %s\nargs = [%s]\n", agent.TOMLString(s.proxy[0]), strings.Join(args, ", ")))
}

// proxyEntry says what an agent's ahto server is: "proxy" (ahto mcp-proxy on stdio), "http"
// (the plain server at s.url, or at it with another ?tools= when --tools is set) or "other",
// the gateway address it holds (a proxy's --url, an http entry's url) and, for a proxy, its
// command and arguments.
func (s *agentSetup) proxyEntry(name string) (kind, at string, cmd []string, err error) {
	e, err := s.entry(name, "")
	if err != nil {
		return "", "", nil, err
	}
	if cmd = entryCommand(e); cmd != nil {
		if !slices.Contains(cmd[1:], "mcp-proxy") {
			return "other", "", nil, nil
		}
		_, at, _ = proxyParts(cmd)
		return "proxy", at, cmd, nil
	}
	u, _ := e["url"].(string)
	if u == "" {
		u, _ = e["serverUrl"].(string) // Antigravity's key for a remote server
	}
	if u == s.url || s.staleTools(u) {
		return "http", u, nil, nil
	}
	return "other", u, nil, nil
}

// proveTimeout is how long the handshake may take (a variable so a test can shorten it).
var proveTimeout = 30 * time.Second

// proveStdioMCP runs cmd as an MCP server on stdio and drives it as a client would: initialize,
// the initialized notification, then tools/list. It succeeds when tools/list is answered with
// a result, and otherwise returns what the command said on stderr.
func proveStdioMCP(ctx context.Context, cmd []string) error {
	ctx, cancel := context.WithTimeout(ctx, proveTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, cmd[0], cmd[1:]...) //nolint:gosec // the command setup is about to write, run as the agent would
	var stderr bytes.Buffer
	c.Stderr = &stderr
	c.WaitDelay = 2 * time.Second // a grandchild that keeps the pipes open must not hold Wait past the kill
	in, err := c.StdinPipe()
	if err != nil {
		return err
	}
	out, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	defer func() { _ = in.Close(); cancel(); _ = c.Wait() }()
	_, _ = io.WriteString(in, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"ahto-setup","version":"0"}}}`+"\n"+
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"+
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`+"\n")
	type verdict struct{ err error }
	done := make(chan verdict, 1)
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
		for sc.Scan() {
			var m struct {
				ID     json.Number     `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID.String() != "2" {
				continue
			}
			switch {
			case m.Error != nil:
				done <- verdict{fmt.Errorf("tools/list: %s", m.Error.Message)}
			case len(m.Result) == 0:
				done <- verdict{errors.New("tools/list: no result")}
			default:
				done <- verdict{}
			}
			return
		}
		done <- verdict{errors.New("")}
	}()
	var v verdict
	select {
	case v = <-done:
	case <-ctx.Done():
		return errors.New("no answer to initialize and tools/list within " + proveTimeout.String())
	}
	if v.err == nil || v.err.Error() != "" {
		return v.err
	}
	_ = c.Wait() // stdout closed: the command is gone, so stderr is complete
	why := strings.TrimSpace(stderr.String())
	if why == "" {
		why = "no answer to initialize and tools/list (a prefix that runs the proxy must pass stdin, as docker exec -i does)"
	}
	return errors.New(why)
}
