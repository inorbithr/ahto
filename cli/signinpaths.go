package cli

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/ui"
)

// This file is the identity section of `ahto doctor`: every way something on this machine
// signs in to the gateway, the key each one uses (its fingerprint, never the key) and whether
// that key is live or revoked on the gateway's log. After a key was regenerated, agent
// sign-in kept failing in several places at once because each place used another key.

// keyReport is what one sign-in path uses: the key's fingerprint and what the membership log
// says of it. `ahto doctor --key-of <role>` prints it as JSON, so a --helper-prefix target can
// be asked what its own ahto signs in with.
type keyReport struct {
	Fingerprint string `json:"fingerprint,omitempty"`
	Source      string `json:"source"`                 // what names the key: the node key, identity.owner_key_file, an agent credential
	Node        bool   `json:"node_key,omitempty"`     // it is the gateway's own node key
	State       string `json:"state"`                  // live, revoked, unknown (the log is not on that machine) or none (no key there)
	Entry       uint64 `json:"revoked_at,omitempty"`   // the log entry that revoked it
	Time        string `json:"revoked_time,omitempty"` // when the log entry that revoked it was made (RFC 3339, UTC)
	File        string `json:"file,omitempty"`         // the agent credential's key file (a path, never its content)
}

// pathStatus is the answer for one sign-in path, the one record behind `ahto doctor`'s line
// and `ahto identity status` (text and -o json): the check line, the key, whether the path
// works and why not, and the remedy. Its JSON is the documented shape (docs/identity.md).
type pathStatus struct {
	check
	Key    keyReport `json:"key"`
	Works  *bool     `json:"works"`            // true works, false refused, null not known
	Reason string    `json:"reason,omitempty"` // revoked, unverified, no_key, not_made, node_key, helper_refused, helper_failed, unreadable, fixed_header
	Fix    string    `json:"fix,omitempty"`    // what to run, when something is wrong
}

func boolp(b bool) *bool { return &b }

// localKeyReport is the key this machine's ahto signs in with for role: "owner" (the command
// line's owner key, identity.owner_key_file else the node key), or an agent credential's key
// (the key of its grants, "member" for the default). mcpURL is the gateway an agent credential
// is for: the key file `ahto setup` kept for that address (hostAgentKeyFile) is looked at first.
func localKeyReport(cfg Settings, role, mcpURL string) keyReport {
	if role == "" || role == "owner" {
		k, _, err := ownerKey(cfg)
		if err != nil {
			return keyReport{State: "none", Source: "no network key here (" + err.Error() + ")"}
		}
		r := keyOf(cfg, k.Public().(ed25519.PublicKey))
		r.Source = "the node key"
		if cfg.Identity.OwnerKeyFile != "" {
			r.Source = "identity.owner_key_file"
		}
		if nk, _, err := nodeKey(cfg); err == nil {
			r.Node = nk.Public().(ed25519.PublicKey).Equal(k.Public())
			if r.Node {
				r.Source = "the node key"
			}
		}
		return r
	}
	path := lakedir.AgentKey(role)
	if f := keptAgentKeyFile(cfg, role, mcpURL); f != "" {
		path = f
	}
	if path == "" {
		return keyReport{State: "none", Source: "agent credential " + role + " (no data folder)"}
	}
	k, _, err := p2p.LoadEd25519(path, false)
	if err != nil {
		return keyReport{State: "none", Source: "agent credential " + role + " (not made yet; the first helper run admits it)", File: path}
	}
	r := keyOf(cfg, k.Public().(ed25519.PublicKey))
	r.Source, r.File = "agent credential "+role, path
	return r
}

// keptAgentKeyFile is the key file setup kept on this machine for the agent credential role at
// the gateway of mcpURL (hostAgentKeyFile, the path admitHostAgent and hostAgentHeaders use), or
// "" when there is none: no address, no such role, or no file there.
func keptAgentKeyFile(cfg Settings, role, mcpURL string) string {
	if mcpURL == "" {
		return ""
	}
	addr, err := urlDialAddr(mcpURL)
	if err != nil {
		return ""
	}
	g, err := identity.ParseAgentGrants(role)
	if err != nil {
		return ""
	}
	f, err := hostAgentKeyFile(gatewayBaseOf(cfg, addr), &g)
	if err != nil || !fileExists(f) {
		return ""
	}
	return f
}

// keyOf is the report of the Ed25519 key pub on the node's own log (logRevoke, the lookup the
// sign-in refusal's cause uses).
func keyOf(cfg Settings, pub ed25519.PublicKey) keyReport {
	r := keyReport{Fingerprint: identity.KeyFingerprint(p2p.TagEd25519(pub)), State: "unknown"}
	switch e, revoked, haveLog := logRevoke(cfg, pub); {
	case revoked:
		r.State, r.Entry = "revoked", e.Index
		r.Time = time.Unix(int64(e.Time), 0).UTC().Format(time.RFC3339) //nolint:gosec // a log time
	case haveLog:
		r.State = "live"
	}
	return r
}

// signinDoctor reads the sign-in paths of this machine. key asks the ahto at a prefix (a
// container) for a key report; nil prefix is this machine.
type signinDoctor struct {
	cfg        Settings
	claudeJSON string // Claude Code's config file; "" when there is none
	prefix     string // --helper-prefix: a container CLI to check even with no entry that names it
	run        func(argv []string) ([]byte, error)
	handshake  func(mcpURL string, helper []string) error // runs an entry's helper and makes one call with its headers (handshakeHelper); nil skips it
	seen       map[string]keyReport
}

// checks is the doctor's identity section: one line per sign-in path.
func (d *signinDoctor) checks() []check {
	st := d.statuses()
	out := make([]check, len(st))
	for i, s := range st {
		out[i] = s.check
	}
	return out
}

// statuses is every sign-in path of this machine, answered once for `ahto doctor` and
// `ahto identity status`.
func (d *signinDoctor) statuses() []pathStatus {
	var out []pathStatus
	out = append(out, d.line("sign-in: host CLI", nil, "owner", "", true))
	prefixes := []string{}
	if d.prefix != "" {
		prefixes = append(prefixes, d.prefix)
	}
	entries := claudeEntries(d.claudeJSON)
	var paths []entryPath
	for _, e := range entries {
		if p, ok := pathOf(e); ok {
			paths = append(paths, p)
			if p.prefix != "" && !slices.Contains(prefixes, p.prefix) {
				prefixes = append(prefixes, p.prefix)
			}
		}
	}
	for _, p := range prefixes {
		out = append(out, d.line("sign-in: container CLI via "+p, strings.Fields(p), "owner", "", false))
	}
	for _, p := range paths {
		name := "sign-in: " + p.kind + " " + p.name
		if p.url != "" {
			name += " " + p.url
		}
		if p.fixed {
			out = append(out, pathStatus{check: check{Name: name, Level: git.CheckOK, Message: "no key: it sends a fixed header (the write token), not a sign-in"},
				Key: keyReport{State: "none", Source: "a fixed header"}, Works: boolp(true), Reason: "fixed_header"})
			continue
		}
		c := d.line(name, strings.Fields(p.prefix), p.role, p.url, false)
		out = append(out, d.tryHelper(c, p))
	}
	return out
}

// tryHelper adds to c what one call with the entry's own helper says: the gateway refusing it
// is a failure, a helper that does not run is a warning (the entry is not at fault yet).
func (d *signinDoctor) tryHelper(c pathStatus, p entryPath) pathStatus {
	if d.handshake == nil || p.helper == "" || p.url == "" {
		return c
	}
	argv, err := splitCommand(p.helper)
	if err != nil {
		return c
	}
	switch err := d.handshake(p.url, argv); {
	case errors.Is(err, errHelperRefused):
		c.Level, c.Message = git.CheckError, c.Message+"; the gateway refuses its helper ("+ui.Clean(err.Error())+")"
		c.Works, c.Reason = boolp(false), "helper_refused"
	case errors.Is(err, errHelperFailed):
		if c.Level == git.CheckOK {
			c.Level = git.CheckWarn
		}
		c.Message += "; its helper did not run: " + ui.Clean(err.Error())
		if c.Works == nil || *c.Works {
			c.Works, c.Reason = nil, "helper_failed"
		}
	}
	return c
}

// line is the status of one path: the key at prefix (this machine when empty) for role.
func (d *signinDoctor) line(name string, prefix []string, role, url string, host bool) pathStatus {
	c := pathStatus{check: check{Name: name}}
	r, err := d.report(prefix, role, url)
	if err != nil {
		c.Level, c.Message = git.CheckWarn, "could not read the key there: "+ui.Clean(err.Error())
		c.Reason = "unreadable"
		return c
	}
	c.Key = r
	key := r.Fingerprint
	if key == "" {
		key = "no key"
	}
	c.Message = fmt.Sprintf("key %s (%s), %s", key, ui.Clean(r.Source), r.State)
	if r.State == "revoked" {
		c.Message = fmt.Sprintf("key %s (%s), revoked at log entry %d", key, ui.Clean(r.Source), r.Entry)
	}
	fix, hint := d.fix(prefix, role, url, host)
	// The message reads "fix: <command>" and, when there is one, the hint on the next line;
	// Fix carries the command alone.
	said := fix
	if hint != "" {
		said += "\n" + hint
	}
	switch {
	case r.State == "revoked":
		c.Level, c.Message, c.Fix = git.CheckError, c.Message+"; "+said, strings.TrimPrefix(fix, "fix: ")
		c.Works, c.Reason = boolp(false), "revoked"
	case r.Node && !host:
		c.Level, c.Message, c.Fix = git.CheckWarn, c.Message+"; this path signs in with the gateway's own node key, which an agent never needs; "+said, strings.TrimPrefix(fix, "fix: ")
		c.Works, c.Reason = boolp(r.State == "live"), "node_key"
		if r.State != "live" {
			c.Works = nil // the log is not on that machine, so only the gateway knows
		}
	case r.Node:
		c.Level, c.Message = git.CheckOK, c.Message+"; the gateway's own node key (identity.owner_key_file names a key of your own)"
		if r.State == "live" {
			c.Works = boolp(true)
		} else {
			c.Reason = "unverified"
		}
	default:
		c.Level = git.CheckOK
		switch r.State {
		case "live":
			c.Works = boolp(true)
		case "none":
			if role == "" || role == "owner" {
				c.Works, c.Reason, c.Fix = boolp(false), "no_key", strings.TrimPrefix(fix, "fix: ")
			} else {
				c.Reason = "not_made"
			}
		default:
			c.Reason = "unverified" // the log is not on that machine, so only the gateway knows
		}
	}
	return c
}

// fix is the line that repairs a path whose key is revoked or is the node key, and the hint
// that goes with it when the command holds a placeholder (empty otherwise). The hint is not
// part of the command: it is for the message, never for the `fix` field.
func (d *signinDoctor) fix(prefix []string, role, url string, host bool) (line, hint string) {
	if host {
		return "bind another key with ahto identity add-key --new-key <file> and set identity.owner_key_file to it (docs/identity.md#locked-out-of-the-cli)", ""
	}
	if url != "" {
		// An MCP entry: the line that moves it to an agent key kept on this machine. A
		// --helper-prefix here would only read the container's key again, the revoked one.
		role = entryRoleFor(role)
		line = "fix: ahto setup --identity on --agent claude --agent-role " + shellQuote(role) + " --mcp-url " + shellQuote(url)
		line = ui.Clean(line)
		if r, err := d.report(nil, role, url); err != nil || r.State == "none" {
			// No agent key is kept: setup admits one and pins the gateway it signs for. The hint
			// is its own line, not a comment: zsh does not read # as one at its prompt.
			line += " --gateway-peer PEER_ID"
			hint = "replace PEER_ID with what ahto p2p id --network NETWORK prints where the gateway runs"
		}
		return line, hint
	}
	line = "fix: ahto setup --identity on --agent-role " + shellQuote(agentRoleFor(role))
	if len(prefix) > 0 {
		line += " --helper-prefix " + shellQuote(strings.Join(prefix, " "))
	}
	return ui.Clean(line), ""
}

// entryRoleFor is the --agent-role to suggest for an MCP entry: its own role, or tasks when it
// signs in as the owner (the node key, which an agent never gets).
func entryRoleFor(role string) string {
	if role == "" || role == "owner" {
		return "tasks"
	}
	return role
}

// agentRoleFor is the --agent-role to suggest: the role the path had, except that an owner path
// (the node key) becomes the default agent credential, member.
func agentRoleFor(role string) string {
	if role == "" || role == "owner" {
		return "member"
	}
	return role
}

// report is the key report for role at prefix, asked once.
func (d *signinDoctor) report(prefix []string, role, url string) (keyReport, error) {
	k := strings.Join(prefix, " ") + "|" + role
	if len(prefix) == 0 {
		k += "|" + url // a key kept here depends on the gateway; a container's answer does not
	}
	if r, ok := d.seen[k]; ok {
		return r, nil
	}
	var r keyReport
	if len(prefix) == 0 {
		r = localKeyReport(d.cfg, role, url)
	} else {
		argv := append(slices.Clone(asGatewayUserArgs(prefix)), "ahto", "doctor", "--key-of", role)
		out, err := d.run(argv)
		if err != nil {
			return r, fmt.Errorf("%s: %w (is the prefix right, and is this ahto new enough to answer --key-of?)", strings.Join(prefix, " "), err)
		}
		if err := json.Unmarshal(out, &r); err != nil {
			return r, fmt.Errorf("%s printed no key report", strings.Join(prefix, " "))
		}
	}
	if d.seen == nil {
		d.seen = map[string]keyReport{}
	}
	d.seen[k] = r
	return r, nil
}

// entryPath is one MCP entry of Claude Code that signs in: what it is called, where it
// points, and which command (prefix, "" for this machine) and role make its headers.
type entryPath struct {
	kind   string // "MCP entry" (a headersHelper) or "relay" (an ahto mcp-proxy command)
	name   string
	url    string
	prefix string // the container command before `ahto`, "" for a helper on this machine
	role   string // owner, member or the grants key
	fixed  bool   // no sign-in at all: a fixed header
	helper string // the command that makes the headers, when the entry names one
}

// mcpEntry is a server in Claude Code's config, read for its name, URL and the command that
// makes its headers: nothing else is kept (a fixed header may be a secret).
type mcpEntry struct {
	name, scope, url, helper, command string
	args                              []string
}

// claudeEntries are the ahto-pointing servers in Claude Code's config file: the user scope's
// and every project's. A server points at ahto when it is named ahto, has an ahto
// mcp-headers helper, or runs ahto mcp-proxy.
func claudeEntries(path string) []mcpEntry {
	if path == "" {
		return nil
	}
	m, err := readJSON(path)
	if err != nil {
		return nil
	}
	var out []mcpEntry
	add := func(scope string, servers map[string]any) {
		names := make([]string, 0, len(servers))
		for n := range servers {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			sv, _ := servers[n].(map[string]any)
			e := mcpEntry{name: n, scope: scope}
			e.url, _ = sv["url"].(string)
			e.helper, _ = sv["headersHelper"].(string)
			e.command, _ = sv["command"].(string)
			if a, ok := sv["args"].([]any); ok {
				for _, w := range a {
					if s, ok := w.(string); ok {
						e.args = append(e.args, s)
					}
				}
			}
			if n == "ahto" || strings.Contains(e.helper, " mcp-headers") || slices.Contains(e.args, "mcp-proxy") {
				out = append(out, e)
			}
		}
	}
	top, _ := m["mcpServers"].(map[string]any)
	add("user", top)
	projects, _ := m["projects"].(map[string]any)
	dirs := make([]string, 0, len(projects))
	for p := range projects {
		dirs = append(dirs, p)
	}
	slices.Sort(dirs)
	for _, p := range dirs {
		pm, _ := projects[p].(map[string]any)
		ps, _ := pm["mcpServers"].(map[string]any)
		add("local", ps)
	}
	return out
}

// pathOf reads which command and role make an entry's headers.
func pathOf(e mcpEntry) (entryPath, bool) {
	p := entryPath{kind: "MCP entry", name: e.name + " (" + e.scope + ")", url: e.url, role: "owner"}
	switch {
	case e.helper != "":
		i := strings.Index(e.helper, " mcp-headers")
		if i < 0 {
			return p, false // another command: not an ahto helper
		}
		p.helper = e.helper
		p.prefix = splitHead(strings.Fields(e.helper[:i]))
		_, p.role, _ = helperFlags(e.helper[i+len(" mcp-headers"):])
	case slices.Contains(e.args, "mcp-proxy"):
		p.kind = "relay"
		words := append([]string{e.command}, e.args...)
		head, u, role := proxyParts(words)
		p.url = cmp.Or(u, e.url)
		if j := slices.Index(role, "--headers-helper"); j >= 0 && j+1 < len(role) {
			// the relay signs in through that helper, as ahto mcp-headers
			p.helper = role[j+1]
			h, err := splitCommand(role[j+1])
			if err != nil {
				return p, false
			}
			if k := slices.Index(h, "mcp-headers"); k >= 0 {
				p.prefix = splitHead(h[:k])
				_, p.role, _ = helperFlags(strings.Join(h[k+1:], " "))
				p.role = roleKey(p.role)
				return p, true
			}
		}
		p.prefix = splitHead(head)
		_, p.role, _ = helperFlags(strings.Join(role, " "))
	case e.url != "":
		p.fixed = true
	default:
		return p, false
	}
	p.role = roleKey(p.role)
	return p, true
}

// splitHead is the container command in front of ahto: `docker exec ... <container> ahto`
// without its last word, the ahto binary. "" for a command that is this machine's own.
func splitHead(w []string) string {
	if len(w) < 2 || (filepath.Base(w[0]) != "docker" && filepath.Base(w[0]) != "podman") {
		return ""
	}
	// -i is what setup adds for a proxy's stdin: the same container with or without it.
	w = slices.DeleteFunc(slices.Clone(w[:len(w)-1]), func(a string) bool { return a == "-i" || a == "--interactive" })
	return strings.Join(w, " ")
}

// roleKey is the credential a role as written in a helper names: owner and member as they
// are, a preset or a list of grants as its key (identity.ParseAgentGrants, the one ahto setup
// writes it with).
func roleKey(role string) string {
	if role == "owner" || role == "member" {
		return role
	}
	if g, err := identity.ParseAgentGrants(strings.Trim(role, `'"`)); err == nil {
		return g.Key
	}
	return role
}

// claudeJSONPath is Claude Code's config file for home, the one ahto setup edits.
func claudeJSONPath(home string) string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".claude.json")
}

// runPrefixed runs argv and returns its output, for the --key-of question to a container.
func runPrefixed(ctx context.Context) func(argv []string) ([]byte, error) {
	return func(argv []string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, argv[0], argv[1:]...).Output() //nolint:gosec // the command a stored helper or --helper-prefix names, then ahto's own arguments
	}
}
