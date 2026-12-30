package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/skills"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/settings"
)

// setupRecord is what ahto setup wrote on this machine, so --remove takes back that and nothing
// that was changed since. It holds hashes only: an entry carries the write token.
type setupRecord struct {
	Entries map[string]string `json:"entries,omitempty"` // by agent, or claude:<folder> for one at local scope
	Skills  map[string]string `json:"skills,omitempty"`  // by path from the home folder
}

// releasedSkills are the hashes of the SKILL.md files the releases up to v0.2.18 copied, which kept
// no record. The list is closed: every later release records what it writes.
var releasedSkills = []string{
	"29c608bc57978cbe994b5d4801be4bdc3db6e922d7fc45e16c7f4f77232c5f4b",
	"52dc114efbd1912f681f06c99c0a5dadd42d5a55d052b4f9560c82ab20eb53b0",
	"5c87d377a615a6597377a215212add2b18553c5d940ec34faa512f1817e15cae",
	"a127fc856a73704693c1413a9f20d321f54f722862de1c42c5368e5b229b741a",
}

func sumOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// entrySum is the hash of an agent's ahto server as its config holds it, whatever the order of
// its keys. "" when there is none.
func entrySum(e map[string]any) string {
	if len(e) == 0 {
		return ""
	}
	b, err := json.Marshal(e)
	if err != nil {
		return ""
	}
	return sumOf(b)
}

func (s *agentSetup) loadRecord() (setupRecord, error) {
	r := setupRecord{}
	b, err := readIfAny(s.recordPath)
	if err == nil && len(b) > 0 {
		if err = json.Unmarshal(b, &r); err != nil {
			err = fmt.Errorf("the record of what ahto setup wrote, %s, cannot be read: %w", s.recordPath, err)
		}
	}
	if r.Entries == nil {
		r.Entries = map[string]string{}
	}
	if r.Skills == nil {
		r.Skills = map[string]string{}
	}
	return r, err
}

// record changes the record of what setup wrote. An empty one is removed.
func (s *agentSetup) record(edit func(r *setupRecord)) error {
	if s.recordPath == "" || s.dry {
		return nil
	}
	r, err := s.loadRecord()
	if err != nil {
		return err
	}
	edit(&r)
	if len(r.Entries)+len(r.Skills) == 0 {
		return settings.WriteFile(s.recordPath, nil)
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return settings.WriteFile(s.recordPath, append(b, '\n'))
}

// recordEntry records the ahto server that agent has now, right after setup wrote it.
func (s *agentSetup) recordEntry(agent string) error {
	scope := ""
	if agent == "claude" {
		if scope = s.claudeEntry.scope; scope == "" {
			scope = "user"
		}
	}
	e, err := s.entry(agent, scope)
	if err != nil {
		return err
	}
	if sum := entrySum(e); sum != "" {
		return s.record(func(r *setupRecord) { r.Entries[s.entryKey(agent, scope)] = sum })
	}
	return nil
}

func (s *agentSetup) entryKey(agent, scope string) string {
	if scope == "local" {
		return agent + ":" + s.localRoot()
	}
	return agent
}

// remove takes back what setup wrote for the agents (only, or every one): their ahto server, the
// tap's addresses and the skills. What was changed since, or was never setup's, stays and is named.
// With noSkills (--skills=false) only the ahto servers go, as `ahto setup --skills=false` writes only them.
func (s *agentSetup) remove(only []string) error {
	if err := knownAgents(only); err != nil {
		return err
	}
	rec, err := s.loadRecord()
	if err != nil {
		return err
	}
	off := false
	s.tap, s.removing = &off, true
	var errs []error
	var roots []string
	for _, a := range setupAgents {
		if len(only) > 0 && !slices.Contains(only, a) {
			continue
		}
		scopes := []string{""}
		if a == "claude" {
			scopes = []string{"user", "local"}
		}
		for _, scope := range scopes {
			if err := s.removeEntry(a, scope, rec); err != nil {
				errs = append(errs, err)
				s.say("%s: %v", a, err)
			}
		}
		if s.noSkills {
			continue
		}
		if err := s.pointTap(a); err != nil {
			errs = append(errs, err)
			s.say("%s: %v", a, err)
		}
		if !slices.Contains(roots, skillRoot[a]) {
			roots = append(roots, skillRoot[a])
		}
	}
	for _, r := range roots {
		if user := s.stillReads(r, only); user != "" {
			s.say("skills in ~/%s: left, %s reads them too and keeps its ahto server", r, user)
			continue
		}
		errs = append(errs, s.removeSkills(r, rec))
	}
	if len(only) == 0 || slices.Contains(only, "claude") {
		for _, k := range slices.Sorted(maps.Keys(rec.Entries)) {
			if dir, ok := strings.CutPrefix(k, "claude:"); ok && dir != s.localRoot() {
				s.say("claude: ahto setup also wrote an ahto server for the folder %s only; run ahto setup --remove there", dir)
			}
		}
	}
	return errors.Join(errs...)
}

// stillReads names an agent outside only that reads the skill folder root and has an ahto server.
func (s *agentSetup) stillReads(root string, only []string) string {
	if len(only) == 0 {
		return ""
	}
	for _, a := range setupAgents {
		if skillRoot[a] != root || slices.Contains(only, a) {
			continue
		}
		if e, _ := s.entry(a, ""); len(e) > 0 {
			return a
		}
	}
	return ""
}

// removeEntry takes out the agent's ahto server when it is as setup wrote it: the recorded one, or,
// where there is no record (v0.2.18 and older kept none), one of exactly the form setup writes.
func (s *agentSetup) removeEntry(agent, scope string, rec setupRecord) error {
	key, in := s.entryKey(agent, scope), ""
	if scope != "" {
		in = " in the " + scope + " scope"
	}
	e, err := s.entry(agent, scope)
	if err != nil {
		return err
	}
	forget := func() error { return s.record(func(r *setupRecord) { delete(r.Entries, key) }) }
	want, known := rec.Entries[key]
	switch {
	case len(e) == 0:
		return forget()
	case known && want != entrySum(e):
		s.say("%s: the MCP server ahto%s was changed since ahto setup wrote it; left it as it is", agent, in)
		return nil
	case !known && !ownForm(e):
		s.say("%s: the MCP server ahto%s is not one ahto setup wrote; left it as it is", agent, in)
		return nil
	case s.dry:
		s.say("%s: would take out the MCP server ahto%s", agent, in)
		return nil
	}
	switch agent {
	case "claude":
		if _, lookErr := s.lookPath("claude"); lookErr != nil {
			return errors.New("the claude command was not found, so its MCP server ahto stays")
		}
		err = s.run("claude", "mcp", "remove", "ahto", "--scope", scope)
	case "codex", "grok":
		err = dropTOMLServer(s.tomlPath(agent))
	default:
		path, key := s.jsonAgent(agent)
		err = dropJSON(path, key)
	}
	if err != nil {
		return err
	}
	s.say("%s: took out the MCP server ahto%s", agent, in)
	return forget()
}

// ownForm says whether an ahto server has exactly the form setup writes, and nothing more: ahto
// mcp-proxy on stdio, or an address on this machine with a headers helper or the write token.
func ownForm(e map[string]any) bool {
	str := func(k string) string { v, _ := e[k].(string); return v }
	only := func(keys ...string) bool {
		for k := range e {
			if !slices.Contains(keys, k) {
				return false
			}
		}
		return true
	}
	if cmd := entryCommand(e); cmd != nil {
		return only("command", "args", "type", "name") && ownProxy(cmd)
	}
	u, err := url.Parse(str("url") + str("serverUrl"))
	if err != nil || u.Path != "/mcp" || !protocol.LoopbackAddr(u.Host) {
		return false
	}
	if h := str("headersHelper"); h != "" {
		return only("type", "url", "headersHelper") && ahtoShaped(h)
	}
	for _, k := range []string{"headers", "http_headers"} {
		h, _ := e[k].(map[string]any)
		if _, token := h["Ahto-Write"]; len(h) > 1 || (len(h) == 1 && !token) {
			return false
		}
	}
	return only("type", "name", "url", "serverUrl", "headers", "http_headers")
}

// ownProxy is ahtoShaped for a proxy command: ahto by name or path, or docker or podman exec of it,
// then mcp-proxy with --url and a role.
func ownProxy(cmd []string) bool {
	head, at, role := proxyParts(cmd)
	if at == "" || len(head) == 0 {
		return false
	}
	if len(head) == 1 {
		if filepath.Base(head[0]) != "ahto" {
			return false
		}
	} else if head[len(head)-1] != "ahto" || !shapedExec(head) {
		return false
	}
	listen, r, extra := helperFlags(strings.Join(role, " "))
	_, ok := grantsKey(r)
	return ok && listen == "" && len(extra) == 0
}

// dropJSON takes key.ahto out of a JSON config file, and key with it when nothing else is in it.
func dropJSON(path, key string) error {
	b, err := readIfAny(path)
	if err != nil {
		return err
	}
	out, err := rewriteJSON(path, b, func(m map[string]any) error {
		servers, _ := m[key].(map[string]any)
		if delete(servers, "ahto"); len(servers) == 0 {
			delete(m, key)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return writePrivate(path, out)
}

// dropTOMLServer takes [mcp_servers.ahto] out of a codex-style config.toml.
func dropTOMLServer(path string) error {
	b, err := readIfAny(path)
	if err != nil {
		return err
	}
	_, rest := splitTOMLTable(b, "mcp_servers.ahto")
	// Without the blank line setup put before its table. A file with nothing else keeps an empty line.
	return writePrivate(path, []byte(strings.TrimRight(rest, "\n")+"\n"))
}

// removeSkills takes the skill files setup copied out of root (under home), each only when it is
// as setup wrote it, and then the folders that are left empty.
func (s *agentSetup) removeSkills(root string, rec setupRecord) error {
	all, err := skills.All()
	if err != nil {
		return err
	}
	files := map[string][]string{} // by skill folder: the hashes of an own file are found by path
	own := map[string][]string{}
	add := func(rel string, sums ...string) {
		if _, ok := own[rel]; !ok {
			name, _, _ := strings.Cut(strings.TrimPrefix(rel, root+"/"), "/")
			files[name] = append(files[name], rel)
		}
		own[rel] = append(own[rel], sums...)
	}
	for rel, sum := range rec.Skills {
		if strings.HasPrefix(rel, root+"/") && filepath.IsLocal(rel) {
			add(rel, sum)
		}
	}
	for _, sk := range all {
		for _, f := range sk.Files {
			rel := root + "/" + sk.Name + "/" + f.Path
			if _, known := rec.Skills[rel]; known {
				continue
			}
			add(rel, sumOf(f.Data))
			if f.Path == "SKILL.md" {
				add(rel, releasedSkills...)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := s.removeSkill(root, name, files[name], own); err != nil {
			return err
		}
	}
	return nil
}

func (s *agentSetup) removeSkill(root, name string, files []string, own map[string][]string) error {
	dir := filepath.Join(s.home, root, name)
	show := "~/" + root + "/" + name
	fi, err := os.Lstat(dir)
	switch {
	case err == nil && fi.Mode()&fs.ModeSymlink != 0:
		s.say("skill %s: %s is a link; left it as it is", name, show)
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return s.forgetSkills(files)
	case err != nil:
		return err
	}
	slices.Sort(files)
	var gone []string
	left := false
	for _, rel := range files {
		p := filepath.Join(s.home, rel)
		b, err := os.ReadFile(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			gone = append(gone, rel)
			continue
		case err != nil:
			return err
		case !slices.Contains(own[rel], sumOf(b)):
			s.say("skill %s: ~/%s is not as ahto setup wrote it; left it as it is", name, rel)
			left = true
			continue
		case !s.dry:
			if err := os.Remove(p); err != nil {
				return err
			}
		}
		gone = append(gone, rel)
	}
	switch {
	case left:
	case s.dry:
		s.say("skill %s: would take out %s", name, show)
		return nil
	default:
		s.say("skill %s: took out %s", name, show)
	}
	if s.dry {
		return nil
	}
	for _, rel := range gone { // the folders setup made for them; one with a file in it stays
		for d := filepath.Dir(filepath.Join(s.home, rel)); len(d) >= len(dir); d = filepath.Dir(d) {
			if os.Remove(d) != nil {
				break
			}
		}
	}
	return s.forgetSkills(gone)
}

func (s *agentSetup) forgetSkills(files []string) error {
	return s.record(func(r *setupRecord) {
		for _, f := range files {
			delete(r.Skills, f)
		}
	})
}
