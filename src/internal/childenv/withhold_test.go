package childenv

import (
	"slices"
	"testing"
)

// A withheld variable reaches no program, also when a repository's checks file or an
// agent's list names it; a value a caller sets on purpose stays.
func TestWithhold(t *testing.T) {
	parent := []string{"PATH=/bin", "MAIL_UNIT_PW=x", "OTHER=y"}
	Withhold("MAIL_UNIT_PW")
	Withhold("")
	for name, got := range map[string][]string{
		"tools":  Tools(parent, "MAIL_UNIT_PW", "OTHER"),
		"build":  Build(parent, []string{"PATH", "MAIL_*", "OTHER"}),
		"strip":  Strip(parent),
		"prefix": Build(parent, []string{"MAIL_UNIT_PW", "PATH", "OTHER"}),
	} {
		if !slices.Equal(got, []string{"PATH=/bin", "OTHER=y"}) {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := Build(parent, nil, "MAIL_UNIT_PW=set"); !slices.Equal(got, []string{"MAIL_UNIT_PW=set"}) {
		t.Errorf("set: %q", got)
	}
	if parent[1] != "MAIL_UNIT_PW=x" {
		t.Error("Strip changed its argument")
	}
	for v, want := range map[string]bool{"PATH": true, "LC_ALL": true, "GOFLAGS": true, "MAIL_UNIT_PW": false} {
		if Needed(v) != want {
			t.Errorf("Needed(%s) = %v", v, !want)
		}
	}
}
