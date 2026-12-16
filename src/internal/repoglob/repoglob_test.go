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

func TestMatchAll(t *testing.T) {
	for key, want := range map[string]bool{
		"example.com/acme/app": true, "gitlab.example/a/b/c/d": true, "": false,
	} {
		if got := Match(All, key); got != want {
			t.Errorf("%q: %v, want %v", key, got, want)
		}
	}
	if !Valid(All) {
		t.Error("All is not a valid glob")
	}
}
