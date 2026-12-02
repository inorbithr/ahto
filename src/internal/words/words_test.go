package words

import "testing"

func TestCount(t *testing.T) {
	for n, want := range map[int]string{0: "0 graded findings", 1: "1 graded finding", 21: "21 graded findings"} {
		if got := Count(n, "graded finding"); got != want {
			t.Errorf("Count(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestClip(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exactly10!", 10, "exactly10!"},
		{"longer than ten", 10, "longer tha..."},
		{"aé", 2, "a..."}, // é is two bytes; the cut does not split it
		{"", 0, ""},
	} {
		if got := Clip(c.s, c.n); got != c.want {
			t.Errorf("Clip(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}

// TestPrintable proves escape sequences, other control characters, bidi overrides and
// bad bytes are dropped, and newlines, tabs and ordinary text kept.
func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"plain text, déjà vu":            "plain text, déjà vu",
		"line one\n\tline two":           "line one\n\tline two",
		"\x1b[2J\x1b]0;title\x07cleared": "[2J]0;titlecleared",
		"a\rb\x00c\x7fd\u0085e":          "abcde",
		"safe\u202etxt.exe\u2066x\u2069": "safetxt.exex",
		"bad \xff byte":                  "bad  byte",
	} {
		if got := Printable(in); got != want {
			t.Errorf("Printable(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCut(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{{"short", 10, "short"}, {"longer than ten", 10, "longer tha"}, {"aé", 2, "a"}} {
		if got := Cut(c.s, c.n); got != c.want {
			t.Errorf("Cut(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}
