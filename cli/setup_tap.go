package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/agenttap"
)

// tapSetting is where an agent keeps the base URL of its model API: the file, how to read
// the URL from it, and how to set it ("" takes it out) keeping everything else.
type tapSetting struct {
	path string
	get  func(b []byte) (string, error)
	set  func(b []byte, v string) ([]byte, error)
}

// pointTap sends an agent's model calls through the agent tap, or stops it, as --tap
// says; without --tap it does nothing.
func (s *agentSetup) pointTap(name string) error {
	if s.tap == nil {
		return nil
	}
	switch name {
	case "claude":
		path := filepath.Join(s.home, ".claude", "settings.json")
		if err := s.tapBase(name, claudeBase(path)); err != nil {
			return err
		}
		return s.tapHooks(path)
	case "codex":
		return s.tapBase(name, codexBase(filepath.Join(s.home, ".codex", "config.toml")))
	case "grok":
		if *s.tap {
			s.say("grok: Grok Build reads its API address from its environment only; run it as `ahto agent tap -- grok`")
		}
	default:
		if *s.tap {
			s.say("%s: the agent tap has no route for it; left it as it is", name)
		}
	}
	return nil
}

// tapBase sets one agent's base URL to the tap's, or takes the tap's out. A base URL of
// the person's own (a proxy, a gateway) is never changed or printed.
func (s *agentSetup) tapBase(name string, st tapSetting) error {
	want := ""
	if *s.tap {
		want = tapURL(s.tapAddr, name, s.codexAuth)
	}
	b, err := readIfAny(st.path)
	if err != nil {
		return err
	}
	have, err := st.get(b)
	if err != nil {
		return err
	}
	show := strings.Replace(st.path, s.home, "~", 1)
	switch {
	case have == want && want != "":
		s.say("%s: already sends its model calls through the agent tap at %s", name, s.tapAddr)
		return nil
	case have == want && s.removing:
		return nil
	case have == want:
		s.say("%s: does not send its model calls through the agent tap", name)
		return nil
	case have != "" && !isTapURL(have) && s.removing:
		return nil
	case have != "" && !isTapURL(have):
		s.say("%s: %s has a base URL of its own; left it as it is", name, show)
		return nil
	case s.dry && want == "":
		s.say("%s: would stop sending its model calls through the agent tap (%s)", name, show)
		return nil
	case s.dry:
		s.say("%s: would send its model calls through the agent tap at %s (%s)", name, s.tapAddr, show)
		return nil
	}
	nb, err := st.set(b, want)
	if err != nil {
		return err
	}
	if err := writePrivate(st.path, nb); err != nil {
		return err
	}
	if want == "" {
		s.say("%s: no longer sends its model calls through the agent tap (%s)", name, show)
		return nil
	}
	s.say("%s: sends its model calls through the agent tap at %s (%s); it needs `ahto serve` running, and `ahto setup --agent %s --tap=false` takes it out", name, s.tapAddr, show, name)
	return nil
}

// claudeBase is Claude Code's base URL: env.ANTHROPIC_BASE_URL in its user settings.
func claudeBase(path string) tapSetting {
	const key = "ANTHROPIC_BASE_URL"
	env := func(b []byte) (map[string]any, map[string]any, error) {
		m, err := parseJSON(path, b)
		if err != nil {
			return nil, nil, err
		}
		e, ok := m["env"].(map[string]any)
		if !ok && m["env"] != nil {
			return nil, nil, fmt.Errorf("%s has an env that is not an object; set %s there by hand", path, key)
		}
		if _, err := claudeHooks(path, m); err != nil { // refused before anything is written
			return nil, nil, err
		}
		return m, e, nil
	}
	return tapSetting{
		path: path,
		get: func(b []byte) (string, error) {
			_, e, err := env(b)
			v, _ := e[key].(string)
			return v, err
		},
		set: func(b []byte, v string) ([]byte, error) {
			if _, _, err := env(b); err != nil {
				return nil, err
			}
			return rewriteJSON(path, b, func(m map[string]any) error {
				e, _ := m["env"].(map[string]any)
				if e == nil {
					e = map[string]any{}
				}
				if v == "" {
					delete(e, key)
				} else {
					e[key] = v
				}
				if len(e) == 0 {
					delete(m, "env")
				} else {
					m["env"] = e
				}
				return nil
			})
		},
	}
}

// claudeHookEvents are the Claude Code hook events the tap records.
var claudeHookEvents = []string{"PostToolUse", "PostToolUseFailure"}

// claudeHookTimeout is how long Claude Code waits for the tap, in seconds. The tap answers
// in microseconds, and with `ahto serve` down the post fails at once, as a non-blocking error.
const claudeHookTimeout = 2

// tapHooks adds Claude Code hooks that post its tool runs to the tap, or takes them out.
// Only an http hook whose URL is a tap's hooks route is ever changed or removed; the
// person's own hooks stay as they are.
func (s *agentSetup) tapHooks(path string) error {
	want := ""
	if *s.tap {
		want = tapHookURL(s.tapAddr)
	}
	b, err := readIfAny(path)
	if err != nil {
		return err
	}
	m, err := parseJSON(path, b)
	if err != nil {
		return err
	}
	hooks, err := claudeHooks(path, m)
	if err != nil {
		return err
	}
	found, done := tapHookState(hooks, want)
	show := strings.Replace(path, s.home, "~", 1)
	switch {
	case done:
		s.say("claude: already posts its tool runs to the agent tap")
		return nil
	case want == "" && !found:
		return nil
	case s.dry && want == "":
		s.say("claude: would stop posting its tool runs to the agent tap (%s)", show)
		return nil
	case s.dry:
		s.say("claude: would post its tool runs to the agent tap (%s)", show)
		return nil
	}
	nb, err := rewriteJSON(path, b, func(m map[string]any) error {
		hooks, err := claudeHooks(path, m)
		if err != nil {
			return err
		}
		setTapHooks(m, hooks, want)
		return nil
	})
	if err != nil {
		return err
	}
	if err := writePrivate(path, nb); err != nil {
		return err
	}
	if want == "" {
		s.say("claude: no longer posts its tool runs to the agent tap (%s)", show)
		return nil
	}
	s.say("claude: posts its tool runs to the agent tap (%s)", show)
	return nil
}

// claudeHooks is the hooks object of Claude Code's settings m, nil when it has none. A
// hooks value, or a value of one of the events the tap records, of a shape Claude Code
// does not read is refused, so nothing of the person's is rewritten by a guess.
func claudeHooks(path string, m map[string]any) (map[string]any, error) {
	h, ok := m["hooks"].(map[string]any)
	if !ok && m["hooks"] != nil {
		return nil, fmt.Errorf("%s has hooks that are not an object; add the agent tap's hooks there by hand", path)
	}
	for _, e := range claudeHookEvents {
		if _, ok := h[e].([]any); !ok && h[e] != nil {
			return nil, fmt.Errorf("%s has %s hooks that are not a list; add the agent tap's hooks there by hand", path, e)
		}
	}
	return h, nil
}

// isTapHook says whether a hook handler is one ahto added: an http hook to a tap's hooks
// route on this machine.
func isTapHook(h any) (string, bool) {
	o, _ := h.(map[string]any)
	u, _ := o["url"].(string)
	if o["type"] != "http" || !isTapURL(u) {
		return "", false
	}
	return u, strings.HasSuffix(u, "/tap/"+agenttap.HooksRoute+"/claude")
}

// tapHookState says whether hooks hold any tap hook (found), and whether they hold exactly
// one, posting to want, under each event the tap records and none under any other (done).
func tapHookState(hooks map[string]any, want string) (found, done bool) {
	done = want != ""
	for _, e := range claudeHookEvents {
		if _, ok := hooks[e]; !ok {
			done = false
		}
	}
	for e, groups := range hooks {
		n := 0
		gs, _ := groups.([]any)
		for _, g := range gs {
			o, _ := g.(map[string]any)
			hs, _ := o["hooks"].([]any)
			for _, h := range hs {
				if u, ok := isTapHook(h); ok {
					n++
					done = done && u == want
				}
			}
		}
		found = found || n > 0
		recorded := slices.Contains(claudeHookEvents, e)
		done = done && (recorded && n == 1 || !recorded && n == 0)
	}
	return found, done
}

// setTapHooks takes every tap hook out of hooks, then adds one posting to want under each
// event the tap records ("" adds none). A group, an event or hooks itself left empty by
// that is taken out; one that was empty before stays.
func setTapHooks(m, hooks map[string]any, want string) {
	if hooks == nil {
		hooks = map[string]any{}
	}
	for e, groups := range hooks {
		gs, ok := groups.([]any)
		if !ok {
			continue
		}
		kept := gs[:0:0]
		for _, g := range gs {
			o, ok := g.(map[string]any)
			hs, _ := o["hooks"].([]any)
			if !ok || len(hs) == 0 {
				kept = append(kept, g)
				continue
			}
			left := slices.DeleteFunc(slices.Clone(hs), func(h any) bool { _, tap := isTapHook(h); return tap })
			if len(left) == 0 {
				continue
			}
			o["hooks"] = left
			kept = append(kept, o)
		}
		if len(kept) == 0 && len(gs) != 0 {
			delete(hooks, e)
		} else {
			hooks[e] = kept
		}
	}
	if want != "" {
		for _, e := range claudeHookEvents {
			gs, _ := hooks[e].([]any)
			hooks[e] = append(gs, map[string]any{
				"matcher": "*",
				"hooks":   []any{map[string]any{"type": "http", "url": want, "timeout": claudeHookTimeout}},
			})
		}
	}
	if len(hooks) == 0 {
		delete(m, "hooks")
	} else {
		m["hooks"] = hooks
	}
}

// codexBase is Codex's base URL: openai_base_url among the top-level keys of its config.
// The file is edited by line, so its comments and order stay, and the result is read back:
// an edit that does not give exactly the value asked for is refused.
func codexBase(path string) tapSetting {
	const key = "openai_base_url"
	get := func(b []byte) (string, error) {
		var m map[string]any
		if err := toml.Unmarshal(b, &m); err != nil {
			return "", fmt.Errorf("%s is not TOML ahto can read (%w); set %s there by hand", path, err, key)
		}
		v, ok := m[key].(string)
		if !ok && m[key] != nil {
			return "", fmt.Errorf("%s has a %s that is not a string; set it there by hand", path, key)
		}
		return v, nil
	}
	return tapSetting{
		path: path,
		get:  get,
		set: func(b []byte, v string) ([]byte, error) {
			out := []byte(setTopTOML(string(b), key, v))
			if got, err := get(out); err != nil || got != v {
				return nil, errors.Join(fmt.Errorf("could not set %s in %s; set it there by hand", key, path), err)
			}
			return out, nil
		},
	}
}

// setTopTOML is doc with key = v among its top-level keys, before the first table, or with
// key taken out when v is "". Every other line stays as it is.
func setTopTOML(doc, key, v string) string {
	lines := strings.SplitAfter(doc, "\n")
	at := -1
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") {
			break
		}
		if k, _, ok := strings.Cut(t, "="); ok && strings.TrimSpace(k) == key {
			at = i
			break
		}
	}
	line := key + " = " + agent.TOMLString(v) + "\n"
	switch {
	case at >= 0 && v == "":
		lines = slices.Delete(lines, at, at+1)
	case at >= 0:
		lines[at] = line
	case v != "":
		lines = slices.Insert(lines, 0, line)
	}
	return strings.Join(lines, "")
}
