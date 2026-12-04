package redact

import (
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/secscan/secscantest"
)

func TestText(t *testing.T) {
	key := secscantest.Fake()["anthropic-key"]
	for _, tc := range []struct {
		name, in string
		n        int
		has      []string
		hasNot   []string
	}{
		{name: "plain", in: "hello", n: 64, has: []string{"hello"}},
		{name: "secret", in: "ANTHROPIC_API_KEY=" + key, n: 256, hasNot: []string{key}},
		{name: "url password", in: "clone https://u:pw@x/r?token=t", n: 256, has: []string{"***@x/r"}, hasNot: []string{"pw", "token=t"}},
		{name: "escapes", in: "a\x1b[2Jb", n: 64, has: []string{"a[2Jb"}},
		{name: "cut", in: strings.Repeat("é", 100), n: 21, has: []string{"..."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Text(tc.in, tc.n)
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
