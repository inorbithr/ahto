package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func scopeOf(t *testing.T, paths ...string) Scope {
	t.Helper()
	s, err := ParseScope(paths)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestParseScopeRefuses(t *testing.T) {
	for _, p := range []string{"", "/", "/abs/x", "..", "../x", "a/../b", "a/..", "./a", "a//b", ".git", ".git/config", `a\b`, "a\x00b", "a//"} {
		if _, err := ParseScope([]string{"ok/x", p}); !errors.Is(err, ErrUnsafe) {
			t.Errorf("ParseScope(%q) = %v; want ErrUnsafe", p, err)
		}
	}
	s, err := ParseScope([]string{"pkg/a/", "main.go"})
	if err != nil || !s.Allows("pkg/a") || !s.Allows("pkg/a/x.go") || !s.Allows("main.go") {
		t.Errorf("ParseScope trailing slash: %v", err)
	}
	if s, err := ParseScope(nil); err != nil || !s.Empty() || !s.Allows("anything") {
		t.Errorf("no paths must declare nothing: %v", err)
	}
}

func TestScopeAllows(t *testing.T) {
	s := scopeOf(t, "pkg/a", "main.go")
	for p, ok := range map[string]bool{
		"pkg/a": true, "pkg/a/x.go": true, "pkg/a/b/c.go": true, "main.go": true,
		"pkg/ab/x.go": false, "pkg/ab": false, "pkg": false, "pkg/": false, "pkg/b/a": false,
		"main.go/x": true, "main.gox": false, "xpkg/a/x.go": false, "": false, "other": false,
	} {
		if got := s.Allows(p); got != ok {
			t.Errorf("Allows(%q) = %v; want %v", p, got, ok)
		}
	}
}

func TestScopeOutsideSorted(t *testing.T) {
	s := scopeOf(t, "pkg/a")
	got := s.Outside(slices.Values([]string{"z.go", "pkg/a/x.go", "b.go", "pkg/ab/y.go"}))
	if want := []string{"b.go", "pkg/ab/y.go", "z.go"}; !slices.Equal(got, want) {
		t.Errorf("Outside = %v; want %v", got, want)
	}
	if got := (Scope{}).Outside(slices.Values([]string{"z.go"})); got != nil {
		t.Errorf("an empty scope refuses nothing; got %v", got)
	}
}

// TestApplyInScope covers the whole flow: a patch is applied, or refused before
// anything is written, by the paths the run declared.
func TestApplyInScope(t *testing.T) {
	cases := []struct {
		name  string
		scope []string
		edit  func(t *testing.T, work string)
		want  []string // refused paths; nil means applied
	}{
		{"no declared paths", nil, func(t *testing.T, work string) {
			write(t, work, "a.txt", "changed\n", 0o644)
			write(t, work, "sub/c.txt", "changed\n", 0o644)
		}, nil},
		{"inside the scope", []string{"sub", "a.txt"}, func(t *testing.T, work string) {
			write(t, work, "a.txt", "changed\n", 0o644)
			write(t, work, "sub/c.txt", "changed\n", 0o644)
			write(t, work, "sub/new/d.txt", "new\n", 0o644)
		}, nil},
		{"one path outside", []string{"sub", "a.txt"}, func(t *testing.T, work string) {
			write(t, work, "a.txt", "changed\n", 0o644)
			write(t, work, "b.txt", "changed\n", 0o644)
		}, []string{"b.txt"}},
		{"prefix boundary", []string{"pkg/a"}, func(t *testing.T, work string) {
			write(t, work, "pkg/a/x.go", "in\n", 0o644)
			write(t, work, "pkg/ab/x.go", "out\n", 0o644)
		}, []string{"pkg/ab/x.go"}},
		{"rename out of scope", []string{"sub"}, func(t *testing.T, work string) {
			if err := os.Rename(filepath.Join(work, "ren.txt"), filepath.Join(work, "sub", "ren.txt")); err != nil {
				t.Fatal(err)
			}
		}, []string{"ren.txt"}},
		{"rename into the scope from outside both", []string{"sub"}, func(t *testing.T, work string) {
			if err := os.Rename(filepath.Join(work, "sub", "c.txt"), filepath.Join(work, "moved.txt")); err != nil {
				t.Fatal(err)
			}
		}, []string{"moved.txt"}},
		{"delete outside", []string{"sub"}, func(t *testing.T, work string) {
			if err := os.Remove(filepath.Join(work, "del.txt")); err != nil {
				t.Fatal(err)
			}
		}, []string{"del.txt"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWS(t, 0)
			repo, base := fixture(t, "sha1")
			work, _ := unpack(t, w, repo)
			c.edit(t, work)
			patch, err := w.Patch(t.Context(), work, base)
			if err != nil {
				t.Fatal(err)
			}
			before := state(t, repo)
			err = w.ApplyIn(t.Context(), repo, base, patch, scopeOf(t, c.scope...))
			if c.want == nil {
				if err != nil {
					t.Fatalf("ApplyIn = %v; want applied", err)
				}
				if state(t, repo) == before {
					t.Error("ApplyIn applied nothing")
				}
				return
			}
			var oos *OutOfScopeError
			if !errors.Is(err, ErrOutOfScope) || !errors.As(err, &oos) {
				t.Fatalf("ApplyIn = %v; want ErrOutOfScope", err)
			}
			if !slices.Equal(oos.Paths, c.want) {
				t.Errorf("refused paths = %v; want %v", oos.Paths, c.want)
			}
			if after := state(t, repo); after != before {
				t.Errorf("a refused ApplyIn changed the repository:\n%s\n---\n%s", before, after)
			}
		})
	}
}

// TestApplyIsApplyInEmptyScope: Apply holds a patch to nothing.
func TestApplyIsApplyInEmptyScope(t *testing.T) {
	w := newWS(t, 0)
	repo, base := fixture(t, "sha1")
	work, _ := unpack(t, w, repo)
	patch := patchOf(t, w, work, base, "b.txt", "changed\n")
	if err := w.Apply(t.Context(), repo, base, patch); err != nil {
		t.Fatalf("Apply = %v", err)
	}
}

func TestOutOfScopeErrorShowsAFew(t *testing.T) {
	e := &OutOfScopeError{}
	for i := range 12 {
		e.Paths = append(e.Paths, string(rune('a'+i))+".go")
	}
	if got := e.Error(); !errors.Is(e, ErrOutOfScope) || !strings.HasSuffix(got, " and 2 more") {
		t.Errorf("Error() = %q", got)
	}
}

var sinkPaths []string

func BenchmarkScopeOutside(b *testing.B) {
	s, _ := ParseScope([]string{"src/agent", "src/workspace", "cli", "docs/agents.md"})
	files := make([]string, 1000)
	for i := range files {
		files[i] = "src/workspace/dir/file.go"
	}
	b.ReportAllocs()
	for b.Loop() {
		sinkPaths = s.Outside(slices.Values(files))
	}
}
