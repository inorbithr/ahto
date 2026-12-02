package skills

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The shipped skills load, keep the Agent Skills limits (name up to 64 characters,
// description up to 1024) and stay short enough to load whole.
func TestShippedSkills(t *testing.T) {
	all, err := All()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 {
		t.Fatal("no skills embedded")
	}
	for _, s := range all {
		if len(s.Name) > 64 || len(s.Description) > 1024 {
			t.Errorf("%s: name %d or description %d characters over the limit", s.Name, len(s.Name), len(s.Description))
		}
		if n := bytes.Count(s.Files[0].Data, []byte("\n")); n > 120 {
			t.Errorf("%s: SKILL.md has %d lines; keep it under 120", s.Name, n)
		}
	}
}

// The agent folders in the repository point at the shipped skills, so a checkout and an
// installed ahto give agents the same text.
func TestRepositoryLinks(t *testing.T) {
	all, err := All()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		for _, dir := range []string{"../.claude/skills", "../.agents/skills"} {
			got, err := os.ReadFile(filepath.Join(dir, s.Name, "SKILL.md"))
			if err != nil {
				t.Fatalf("%s: %v", dir, err)
			}
			if !bytes.Equal(got, s.Files[0].Data) {
				t.Errorf("%s/%s/SKILL.md differs from skills/%s", dir, s.Name, s.Name)
			}
		}
	}
}

func TestFrontmatter(t *testing.T) {
	got, err := Frontmatter([]byte("---\nname: x\ndescription: \"a: b\"\nmetadata:\n  k: v\n---\nbody"))
	if err != nil {
		t.Fatal(err)
	}
	if got["name"] != "x" || got["description"] != "a: b" || got["k"] != "" {
		t.Errorf("got %v", got)
	}
	if _, err := Frontmatter([]byte("no front matter")); err == nil {
		t.Error("want an error without ---")
	}
}
