// Package skills holds the agent skills ahto ships: Markdown folders in the Agent Skills
// format (a SKILL.md with name and description front matter). The repository links them
// into .claude/skills and .agents/skills, the gateway serves them over MCP (skills/list,
// skills/get), and ahto setup installs them for the agents it finds.
package skills

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed ahto-mcp
var files embed.FS

// Skill is one skill folder: its name (the folder), description and files by path
// relative to the folder, SKILL.md first.
type Skill struct {
	Name        string
	Description string
	Files       []File
}

// File is one file of a skill.
type File struct {
	Path string
	Data []byte
}

// Write copies every skill into root/<name>/, as ahto setup does for a user folder, and
// returns the skill names. A bench arm uses it for a project folder (<dir>/.claude/skills).
func Write(root string) ([]string, error) {
	all, err := All()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, sk := range all {
		for _, f := range sk.Files {
			p := filepath.Join(root, sk.Name, filepath.FromSlash(f.Path))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // a skill is public text the agent reads
				return nil, err
			}
			if err := os.WriteFile(p, f.Data, 0o644); err != nil { //nolint:gosec // a skill is public text the agent reads
				return nil, err
			}
		}
		names = append(names, sk.Name)
	}
	return names, nil
}

// All gives every skill ahto ships, in name order.
func All() ([]Skill, error) {
	dirs, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, err
	}
	var out []Skill
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		s, err := load(d.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func load(name string) (Skill, error) {
	s := Skill{Name: name}
	err := fs.WalkDir(files, name, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := files.ReadFile(p)
		if err != nil {
			return err
		}
		f := File{Path: strings.TrimPrefix(p, name+"/"), Data: data}
		if f.Path == "SKILL.md" {
			s.Files = append([]File{f}, s.Files...)
		} else {
			s.Files = append(s.Files, f)
		}
		return nil
	})
	if err != nil {
		return s, err
	}
	if len(s.Files) == 0 || s.Files[0].Path != "SKILL.md" {
		return s, fmt.Errorf("skill %s: no SKILL.md", name)
	}
	front, err := Frontmatter(s.Files[0].Data)
	if err != nil {
		return s, fmt.Errorf("skill %s: %w", name, err)
	}
	if front["name"] != name {
		return s, fmt.Errorf("skill %s: front matter name is %q, want the folder name", name, front["name"])
	}
	if s.Description = front["description"]; s.Description == "" {
		return s, fmt.Errorf("skill %s: no description", name)
	}
	return s, nil
}

// Frontmatter reads the flat "key: value" lines between the leading --- lines of a
// SKILL.md. It is enough for name and description; nested values are not read.
func Frontmatter(md []byte) (map[string]string, error) {
	text := strings.ReplaceAll(string(md), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return nil, errors.New("SKILL.md does not start with ---")
	}
	block, _, ok := strings.Cut(rest, "\n---")
	if !ok {
		return nil, errors.New("SKILL.md front matter has no closing ---")
	}
	out := map[string]string{}
	for line := range strings.SplitSeq(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(line, " ") {
			continue
		}
		out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return out, nil
}
