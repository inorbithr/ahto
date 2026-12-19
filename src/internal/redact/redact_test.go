package redact

import (
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/secscan/secscantest"
)

// A short made-up key shaped like an Anthropic one is masked, though no secret rule knows it.
func TestTextMasksAShortAnthropicKey(t *testing.T) {
	short := "sk-ant-" + "abcdefghij1234567890"
	for in, want := range map[string]string{
		"key=" + short + " ok":       "key=[secret] ok",
		"a " + short + " b " + short: "a [secret] b [secret]",
		"sk-ant-" + "ab_cd-ef":       "[secret]",       // exactly 8
		"sk-ant-" + "abcdefg":        "sk-ant-abcdefg", // 7: not a key
		"the sk-ant- prefix alone":   "the sk-ant- prefix alone",
		"sk-ant-" + "abcdefgh\nnext": "[secret]\nnext",
	} {
		if got := Text(in, 256); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestText(t *testing.T) {
	key := secscantest.Fake()["anthropic-key"]
	for _, tc := range []struct {
		name, in string
		n        int
		has      []string
		hasNot   []string
		cut      bool
	}{
		{name: "plain", in: "hello", n: 64, has: []string{"hello"}},
		{name: "secret", in: "ANTHROPIC_API_KEY=" + key, n: 256, hasNot: []string{key}},
		{name: "url password", in: "clone https://u:pw@x/r?token=t", n: 256, has: []string{"***@x/r"}, hasNot: []string{"pw", "token=t"}},
		{name: "escapes", in: "a\x1b[2Jb", n: 64, has: []string{"a[2Jb"}},
		{name: "cut", in: strings.Repeat("é", 100), n: 21, has: []string{"..."}, cut: true},
		{name: "fits exactly", in: strings.Repeat("a", 61), n: 64, has: []string{strings.Repeat("a", 61)}},
		{name: "secret past the cut", in: strings.Repeat("a", 100) + key, n: 64, hasNot: []string{key[:12]}, cut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, cut := TextCut(tc.in, tc.n)
			if cut != tc.cut {
				t.Errorf("cut %v, want %v", cut, tc.cut)
			}
			if Text(tc.in, tc.n) != got {
				t.Error("Text and TextCut differ")
			}
			if len(got) > tc.n {
				t.Errorf("len %d > %d", len(got), tc.n)
			}
			for _, s := range tc.has {
				if !strings.Contains(got, s) {
					t.Errorf("%q does not hold %q", got, s)
				}
			}
			for _, s := range tc.hasNot {
				if strings.Contains(got, s) {
					t.Errorf("%q still holds %q", got, s)
				}
			}
		})
	}
}

func TestValues(t *testing.T) {
	got := Values(`Authorization: Bearer tok-1234567890 {"k":"a\"bcdefghi"} q=a%22bcdefghi short=ab`,
		[]string{"tok-1234567890", `a"bcdefghi`, "ab", ""})
	want := `Authorization: Bearer [secret] {"k":"[secret]"} q=[secret] short=ab`
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestValuesOverlap(t *testing.T) {
	got := Values("x abcdefgh-ZZZZ y abcdefgh", []string{"abcdefgh", "abcdefgh-ZZZZ", "abcdefgh"})
	if got != "x [secret] y [secret]" {
		t.Errorf("got %q", got)
	}
}

func TestValuesBare(t *testing.T) {
	got := Values("a Bearer abcdefgh-1234 b abcdefgh-1234", []string{"Bearer abcdefgh-1234"})
	if got != "a [secret] b [secret]" {
		t.Errorf("got %q", got)
	}
	if n := Reach([]string{`a"bcdefghi`}); n != len(`a\"bcdefghi`) && n != len("a%22bcdefghi") {
		t.Errorf("reach %d", n)
	}
}

func TestValuesAny(t *testing.T) {
	in := "k=ab q=a%2Bb x=ok"
	if got := Values(in, []string{"ab", "a+b"}); got != in {
		t.Errorf("Values masked a value under MinSecret: %q", got)
	}
	got := ValuesAny(in, []string{"ab", "a+b", ""})
	if want := "k=[secret] q=[secret] x=ok"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
