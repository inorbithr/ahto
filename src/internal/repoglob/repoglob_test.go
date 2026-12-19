package repoglob

import "testing"

func TestMatch(t *testing.T) {
	globs := []string{"example.com/acme/*", "example.org/one/app"}
	for key, want := range map[string]bool{
		"example.com/acme/app":       true,
		"example.org/one/app":        true,
		"example.com/acme/app/extra": false, // * does not cross a slash
		"example.com/other/app":      false,
		"example.org/one/app2":       false,
		"":                           false,
	} {
		if got := Any(globs, key); got != want {
			t.Errorf("%q: %v, want %v", key, got, want)
		}
	}
	if Any(nil, "example.com/acme/app") {
		t.Error("an empty list matches a repo")
	}
	if Match("*", "") {
		t.Error("* matches an empty key")
	}
}

func TestValid(t *testing.T) {
	for g, want := range map[string]bool{
		"example.com/acme/*":         true,
		"*":                          true,
		"":                           false,
		"https://example.com/acme/x": false,
		"example.com/[acme":          false,
	} {
		if got := Valid(g); got != want {
			t.Errorf("%q: %v, want %v", g, got, want)
		}
	}
}

func TestSyntax(t *testing.T) {
	// Syntax checks the pattern only: an empty glob or one with a scheme is well formed.
	for g, want := range map[string]bool{"refs/heads/*": true, "": true, "a://b": true, "[x": false} {
		if got := Syntax(g) == nil; got != want {
			t.Errorf("%q: %v, want %v", g, got, want)
		}
	}
}

func TestRepoIgnoresCase(t *testing.T) {
	long := "example.com/acme/"
	for i := 0; i < 300; i++ {
		long += "A"
	}
	for _, c := range []struct {
		glob, key string
		want      bool
	}{
		{"github.com/acme/*", "github.com/Acme/app", true},   // owner
		{"github.com/acme/*", "github.com/acme/App", true},   // repo
		{"github.com/acme/app", "github.com/ACME/APP", true}, // exact glob
		{"GitHub.com/Acme/*", "github.com/acme/app", true},   // glob in mixed case
		{"github.com/acme/*", "GitHub.com/acme/app", true},   // host
		{"github.com/acme/ap[p]", "github.com/Acme/APP", true},
		{"github.com/acme/*", "github.com/Acme/app/extra", false}, // * stays one segment
		{"github.com/acme/*", "github.com/Acme", false},
		{"github.com/acme/*", "github.com/other/app", false},
		{"github.com/acme/*", "", false},
		{"example.com/acme/" + long[17:], long, true}, // longer than the stack buffer
		{"example.com/acme/*", long, true},
		{"*/*/*", "Example.com/Acme/App", true},
	} {
		if got := Repo(c.glob, c.key); got != c.want {
			t.Errorf("Repo(%q, %q) = %v, want %v", c.glob, c.key, got, c.want)
		}
		if got := Any([]string{"other/x/y", c.glob}, c.key); got != c.want {
			t.Errorf("Any(%q, %q) = %v, want %v", c.glob, c.key, got, c.want)
		}
	}
	// Match stays byte-exact for names that are case-sensitive (refs, paths, rpc names).
	if Match("refs/heads/main", "refs/heads/Main") {
		t.Error("Match folds case")
	}
}

func BenchmarkRepo(b *testing.B) {
	for _, c := range []struct{ name, glob, key string }{
		{"lower", "github.com/acme/*", "github.com/acme/app"},
		{"mixed", "github.com/acme/*", "github.com/Acme/App"},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				Repo(c.glob, c.key)
			}
		})
	}
}
