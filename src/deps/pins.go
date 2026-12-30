package deps

import (
	"bufio"
	"bytes"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

// Pins are the tools a repository uses outside its package manifests: the actions its
// GitHub workflows call and the tools its mise.toml installs (atlas/rfc/0027, chunk 1).
// They are read apart from the manifests (Parse), so the security analysis does not
// change; the dependency watch reads both.

// The ecosystems of pins. Neither is an OSV ecosystem.
const (
	Actions = "GitHub Actions"
	Mise    = "mise"
)

// PinPattern is a regular expression over full paths that matches every file ParsePins
// reads, for a query that lists them at a commit.
const PinPattern = `^\.github/workflows/[^/]+\.ya?ml$|(^|/)action\.ya?ml$|(^|/)\.?mise\.toml$`

var (
	pinFile = regexp.MustCompile(PinPattern)
	// uses matches a step's or a job's `uses: owner/repo[/path]@ref`, with the version
	// comment a pinned SHA carries (`# v4.2.1`).
	uses = regexp.MustCompile(`^\s*(?:-\s*)?uses:\s*["']?([^\s"'@#]+)@([^\s"'#]+)["']?\s*(?:#\s*(\S+))?`)
	// versionish is a version as a tag or comment spells it.
	versionish = regexp.MustCompile(`^v?\d+(\.\d+)*([-+][0-9A-Za-z.-]+)?$`)
)

// IsPin says whether ParsePins reads the file at p.
func IsPin(p string) bool { return pinFile.MatchString(p) }

// ParsePins reads the pins of the workflow, action or mise.toml at p. Every dependency it
// returns has Path set to p, Direct set, and a version: for an action pinned by commit,
// the version its comment names, else the ref itself.
func ParsePins(p string, data []byte) ([]Dependency, error) {
	var ds []Dependency
	var err error
	switch {
	case !IsPin(p):
		return nil, fmt.Errorf("%s: not a file of pins ahto reads", p)
	case strings.HasSuffix(p, ".toml"):
		ds, err = parseMise(data)
	default:
		ds = parseUses(data)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	seen := map[[2]string]bool{}
	out := ds[:0]
	for _, d := range ds {
		key := [2]string{d.Name, d.Version}
		if d.Name == "" || d.Version == "" || seen[key] {
			continue
		}
		seen[key] = true
		d.Path, d.Direct = p, true
		out = append(out, d)
	}
	return out, nil
}

// parseUses reads the `uses:` lines of a workflow or composite action. Local actions
// (./path) and container images (docker://) are not pins of a repository.
func parseUses(data []byte) []Dependency {
	var out []Dependency
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		m := uses.FindStringSubmatch(sc.Text())
		if m == nil || strings.HasPrefix(m[1], ".") || strings.Contains(m[1], ":") {
			continue
		}
		parts := strings.Split(m[1], "/")
		if len(parts) < 2 {
			continue
		}
		v := m[2]
		if m[3] != "" && versionish.MatchString(m[3]) {
			v = m[3]
		}
		out = append(out, Dependency{Ecosystem: Actions, Name: path.Join(parts[0], parts[1]), Version: v})
	}
	return out
}

// parseMise reads the [tools] table of a mise.toml: a tool's version is a string, the
// first of a list, or the version key of a table.
func parseMise(data []byte) ([]Dependency, error) {
	var f struct {
		Tools map[string]any `toml:"tools"`
	}
	if err := toml.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	var out []Dependency
	for name, v := range f.Tools {
		if s := miseVersion(v); s != "" {
			out = append(out, Dependency{Ecosystem: Mise, Name: name, Version: s})
		}
	}
	slices.SortFunc(out, func(a, b Dependency) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func miseVersion(v any) string {
	for {
		switch t := v.(type) {
		case string:
			return t
		case []any:
			if len(t) == 0 {
				return ""
			}
			v = t[0]
		case map[string]any:
			v = t["version"]
		default:
			return ""
		}
	}
}

// IsVersion says whether s reads as a version (v1, 1.2.3, v4.2.1-rc.1), not a branch,
// a commit or a word such as latest.
func IsVersion(s string) bool { return versionish.MatchString(s) }

// IsCommit says whether ref is a full commit id, as a pinned `uses:` spells it.
func IsCommit(ref string) bool { return commitRef.MatchString(ref) }

var commitRef = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// RewriteUses moves every `uses:` of the action name (owner/repo, any path under it) at
// version from, as ParsePins reads it, to version to, and returns the file and how many
// lines changed. A tag pin becomes to; a commit pin becomes the commit sha returns, with its
// comment set to to. sha is called once, and only when a commit pin is found.
func RewriteUses(data []byte, name, from, to string, sha func() (string, error)) ([]byte, int, error) {
	lines := bytes.SplitAfter(data, []byte("\n"))
	var commit string
	n := 0
	for i, line := range lines {
		m := uses.FindSubmatchIndex(line)
		if m == nil {
			continue
		}
		parts := strings.Split(string(line[m[2]:m[3]]), "/")
		if len(parts) < 2 || path.Join(parts[0], parts[1]) != name {
			continue
		}
		ref, comment := string(line[m[4]:m[5]]), ""
		if m[6] >= 0 {
			comment = string(line[m[6]:m[7]])
		}
		v := ref
		if comment != "" && versionish.MatchString(comment) {
			v = comment
		}
		if v != from {
			continue
		}
		var out []byte
		switch {
		case IsCommit(ref) && m[6] >= 0:
			if commit == "" {
				s, err := sha()
				if err != nil {
					return nil, 0, err
				}
				if !IsCommit(s) {
					return nil, 0, fmt.Errorf("%s %s: %q is not a commit id", name, to, s)
				}
				commit = s
			}
			out = slices.Concat(line[:m[4]], []byte(commit), line[m[5]:m[6]], []byte(to), line[m[7]:])
		case IsCommit(ref):
			return nil, 0, fmt.Errorf("%s@%s has no version comment to move", name, ref)
		default:
			out = slices.Concat(line[:m[4]], []byte(to), line[m[5]:])
		}
		lines[i] = out
		n++
	}
	return bytes.Join(lines, nil), n, nil
}

// SetMise moves the tool name in the [tools] table of a mise.toml from version from to
// to, keeping the rest of the file as it is: a string, the first of a list or the version
// key of a table, on the tool's line. It says whether it found the tool at from.
func SetMise(data []byte, name, from, to string) ([]byte, bool) {
	lines := bytes.SplitAfter(data, []byte("\n"))
	tools := false
	for i, line := range lines {
		t := strings.TrimSpace(string(line))
		if strings.HasPrefix(t, "[") {
			tools = t == "[tools]"
			continue
		}
		if !tools {
			continue
		}
		key, rest, ok := strings.Cut(t, "=")
		if !ok || strings.Trim(strings.TrimSpace(key), `"'`) != name {
			continue
		}
		for _, q := range []string{`"`, `'`} {
			old := q + from + q
			if j := strings.Index(rest, old); j >= 0 {
				at := len(line) - len(strings.TrimLeft(string(line), " \t")) + len(key) + 1 + j
				lines[i] = slices.Concat(line[:at], []byte(q+to+q), line[at+len(old):])
				return bytes.Join(lines, nil), true
			}
		}
	}
	return data, false
}
