package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/inorbithr/ahto/src/agent"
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
		return s.tapBase(name, claudeBase(filepath.Join(s.home, ".claude", "settings.json")))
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
	case have == want:
		s.say("%s: does not send its model calls through the agent tap", name)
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
