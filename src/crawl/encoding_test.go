package crawl

import (
	"testing"

	"github.com/inorbithr/ahto/src/git"
)

// TestIdentOfDecodesNonUTF8 covers author lines that are not UTF-8: Latin-1 with no
// encoding header (Linux history from 2007) and ISO-8859-2 named by the header. The name,
// email and time are all kept, and the raw line is kept beside them.
func TestIdentOfDecodesNonUTF8(t *testing.T) {
	cases := []struct {
		line, charset, name string
	}{
		{"Ilpo J\xe4rvinen <x@example.org> 1194758588 +0200", "", "Ilpo Järvinen"},
		{"Rafa\xb3 Bilski <x@example.org> 1194758588 +0200", "ISO-8859-2", "Rafał Bilski"},
		{"Rafa\xb3 Bilski <x@example.org> 1194758588 +0200", "no-such-charset", "Rafa³ Bilski"},
	}
	for _, c := range cases {
		got := identOf(git.ParseIdent([]byte(c.line)), c.charset)
		if got.name == nil || *got.name != c.name {
			t.Fatalf("%q in %q: name %v, want %q", c.line, c.charset, got.name, c.name)
		}
		if got.email == nil || *got.email != "x@example.org" {
			t.Fatalf("%q: email %v", c.line, got.email)
		}
		if got.ts == nil || *got.ts != 1194758588 || got.tz == nil || *got.tz != 120 {
			t.Fatalf("%q: ts %v tz %v, want 1194758588 and 120", c.line, got.ts, got.tz)
		}
		if string(got.raw) != c.line {
			t.Fatalf("%q: raw %q, want the original bytes", c.line, got.raw)
		}
	}
	plain := identOf(git.ParseIdent([]byte("Ada <a@example.org> 1 +0000")), "")
	if plain.raw != nil || plain.name == nil || *plain.name != "Ada" {
		t.Fatalf("UTF-8 line: raw %q name %v, want no raw and the name", plain.raw, plain.name)
	}
}
