package repoglob

import (
	"strings"
	"testing"
)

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
		if got := AllowAny(globs, key); got != want {
			t.Errorf("%q: %v, want %v", key, got, want)
		}
	}
	if AllowAny(nil, "example.com/acme/app") {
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

func TestDenyIgnoresCaseOnEveryHost(t *testing.T) {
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
		{"git.example.com/acme/*", "git.example.com/Acme/app", true}, // self-hosted
		{"file:/srv/acme/*", "file:/srv/Acme/app", true},             // file key
		{"github.com/acme/*", "github.com/Acme/app/extra", false},    // * stays one segment
		{"github.com/acme/*", "github.com/Acme", false},
		{"github.com/acme/*", "github.com/other/app", false},
		{"github.com/acme/*", "", false},
	} {
		if got := Deny(c.glob, c.key); got != c.want {
			t.Errorf("Deny(%q, %q) = %v, want %v", c.glob, c.key, got, c.want)
		}
		if got := DenyAny([]string{"other/x/y", c.glob}, c.key); got != c.want {
			t.Errorf("DenyAny(%q, %q) = %v, want %v", c.glob, c.key, got, c.want)
		}
	}
	if DenyAny(nil, "github.com/a/b") {
		t.Error("an empty list denies")
	}
}

func TestAllowFoldsOnlyCaseInsensitiveForges(t *testing.T) {
	for _, c := range []struct {
		glob, key string
		want      bool
	}{
		{"github.com/acme/*", "github.com/Acme/app", true},
		{"github.com/acme/app", "GitHub.com/ACME/App", true},
		{"GitHub.com/Acme/*", "github.com/acme/app", true},
		{"gitlab.com/acme/*", "gitlab.com/Acme/app", true},
		{"codeberg.org/acme/*", "codeberg.org/Acme/app", true},
		{"bitbucket.org/acme/*", "bitbucket.org/Acme/app", true},
		{"github.com/acme/*", "github.com/Acme/app/extra", false}, // * stays one segment
		{"github.com/acme/*", "github.com/other/app", false},
		{"git.example.com/acme/*", "git.example.com/Acme/app", false}, // self-hosted: byte-exact
		{"git.example.com/Acme/*", "git.example.com/Acme/app", true},
		{"ssh.example.com/acme/app", "ssh.example.com/Acme/app", false},
		{"file:/srv/acme/app", "file:/srv/Acme/app", false},
		{"*/*/*", "git.example.com/Acme/app", true},
		{"*/*/*", "Example.com/Acme/App", true}, // * still matches any case
		{"github.com/acme/*", "", false},
	} {
		if got := Allow(c.glob, c.key); got != c.want {
			t.Errorf("Allow(%q, %q) = %v, want %v", c.glob, c.key, got, c.want)
		}
		if got := AllowAny([]string{"other/x/y", c.glob}, c.key); got != c.want {
			t.Errorf("AllowAny(%q, %q) = %v, want %v", c.glob, c.key, got, c.want)
		}
	}
}

// The fold is the ASCII rule at every length: the Kelvin sign (U+212A) and the dotted capital I
// (U+0130) never match k and i, below or above the stack buffer.
func TestFoldIsASCIIAtEveryLength(t *testing.T) {
	for _, pad := range []int{0, 300} {
		p := strings.Repeat("a", pad)
		for _, c := range []struct {
			glob, key string
			want      bool
		}{
			{"github.com/acme/" + p + "k", "github.com/acme/" + p + "K", true},
			{"github.com/acme/" + p + "k", "github.com/acme/" + p + "\u212a", false},
			{"github.com/acme/" + p + "i", "github.com/acme/" + p + "\u0130", false},
			{"github.com/acme/" + p + "\u212a", "github.com/acme/" + p + "k", false},
		} {
			if got := Deny(c.glob, c.key); got != c.want {
				t.Errorf("pad %d: Deny(%q, %q) = %v, want %v", pad, c.glob, c.key, got, c.want)
			}
			if got := Allow(c.glob, c.key); got != c.want {
				t.Errorf("pad %d: Allow(%q, %q) = %v, want %v", pad, c.glob, c.key, got, c.want)
			}
		}
		// a long mixed-case key matches like a short one
		long := "github.com/Acme/" + p + "App"
		if !Deny("github.com/acme/*", long) || !Allow("github.com/acme/*", long) {
			t.Errorf("pad %d: mixed case key missed", pad)
		}
	}
	// Match stays byte-exact for names that are case-sensitive (refs, paths, rpc names).
	if Match("refs/heads/main", "refs/heads/Main") {
		t.Error("Match folds case")
	}
}

func TestHostFoldIsASCII(t *testing.T) {
	for _, c := range []struct {
		host string
		want bool
	}{
		{"github.com", true},
		{"GitHub.COM", true},
		{"GITLAB.com", true},
		{"Codeberg.Org", true},
		{"BITBUCKET.ORG", true},
		{"bitbuc\u212aet.org", false}, // Kelvin sign for k
		{"g\u0130thub.com", false},    // dotted capital I for i
		{"github.com\u212a", false},   // trailing non-ASCII
		{"\u017fitlab.com", false},    // long s
		{"github.co", false},
		{"example.com", false},
	} {
		key := c.host + "/acme/app"
		if got := foldHost(key); got != c.want {
			t.Errorf("foldHost(%q) = %v, want %v", key, got, c.want)
		}
		// the same host decides whether Allow folds the owner's case
		if got := Allow("*/acme/*", c.host+"/Acme/app"); got != c.want {
			t.Errorf("Allow on host %q = %v, want %v", c.host, got, c.want)
		}
		// Deny folds the owner's case on every host; a non-ASCII host never matches the ASCII glob host
		if got := Deny("github.com/acme/*", c.host+"/Acme/app"); got != (c.host == "github.com" || c.host == "GitHub.COM") {
			t.Errorf("Deny on host %q = %v", c.host, got)
		}
	}
	if !equalASCIIFold("GitHub.com", "github.COM") || equalASCIIFold("k", "\u212a") || equalASCIIFold("a", "ab") {
		t.Error("equalASCIIFold is not the ASCII fold")
	}
}

func BenchmarkDeny(b *testing.B) {
	for _, c := range []struct{ name, glob, key string }{
		{"lower", "github.com/acme/*", "github.com/acme/app"},
		{"mixed", "github.com/acme/*", "github.com/Acme/App"},
		{"long", "github.com/acme/*", "github.com/Acme/" + strings.Repeat("A", 300)},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				Deny(c.glob, c.key)
			}
		})
	}
}
