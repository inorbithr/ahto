package crawl

import (
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git"
)

const (
	oidA = git.OID("1111111111111111111111111111111111111111")
	oidB = git.OID("2222222222222222222222222222222222222222")
	oidC = git.OID("3333333333333333333333333333333333333333")
)

func refs(names ...string) []git.AdvertisedRef {
	var out []git.AdvertisedRef
	for _, n := range names {
		out = append(out, git.AdvertisedRef{Name: n, OID: oidA})
	}
	slices.SortFunc(out, func(x, y git.AdvertisedRef) int { return strings.Compare(x.Name, y.Name) })
	return out
}

func TestSelectRefs(t *testing.T) {
	all := refs("refs/heads/main", "refs/heads/dev", "refs/heads/feature/x", "refs/tags/v1.0", "refs/tags/v1.1", "refs/tags/v2.0", "refs/notes/commits")
	normal := git.Advertisement{Format: git.SHA1, Head: git.HeadNormal, HeadTarget: "refs/heads/main", HeadOID: oidA, Refs: all}
	detached := git.Advertisement{Format: git.SHA1, Head: git.HeadDetached, HeadOID: oidB, Refs: all}
	dangling := git.Advertisement{Format: git.SHA1, Head: git.HeadDangling, HeadTarget: "refs/heads/gone", Refs: all}
	empty := git.Advertisement{Head: git.HeadEmpty}

	for _, tc := range []struct {
		name     string
		a        git.Advertisement
		sel      Selection
		refs     []string
		commits  []git.OID
		baseline string
		err      string
	}{
		{name: "implicit default branch", a: normal, refs: []string{"refs/heads/main"}, baseline: "refs/heads/main"},
		{name: "branch glob does not cross /", a: normal, sel: Selection{Branches: []string{"*"}},
			refs: []string{"refs/heads/dev", "refs/heads/main"}, baseline: "refs/heads/main"},
		{name: "all branches", a: normal, sel: Selection{AllBranches: true},
			refs: []string{"refs/heads/dev", "refs/heads/feature/x", "refs/heads/main"}, baseline: "refs/heads/main"},
		{name: "tag glob and baseline none", a: normal, sel: Selection{Tags: []string{"v1.*"}, Baseline: "none"},
			refs: []string{"refs/tags/v1.0", "refs/tags/v1.1"}},
		{name: "full ref", a: normal, sel: Selection{Refs: []string{"refs/notes/*"}, Baseline: "none"}, refs: []string{"refs/notes/commits"}},
		{name: "baseline by short name", a: normal, sel: Selection{Baseline: "v2.0"}, refs: []string{"refs/tags/v2.0"}, baseline: "refs/tags/v2.0"},
		{name: "baseline branch before tag", a: normal, sel: Selection{Baseline: "dev"}, refs: []string{"refs/heads/dev"}, baseline: "refs/heads/dev"},
		{name: "commit is lower-cased and kept", a: normal, sel: Selection{Commits: []git.OID{git.OID(strings.ToUpper(string(oidC)))}, Baseline: "none"}, commits: []git.OID{oidC}},
		{name: "detached HEAD", a: detached, refs: nil, commits: []git.OID{oidB}, baseline: string(oidB)},
		{name: "dangling with flags means none", a: dangling, sel: Selection{Branches: []string{"dev"}}, refs: []string{"refs/heads/dev"}},
		{name: "dangling alone", a: dangling, err: "refs/heads/gone, which does not exist"},
		{name: "dangling with explicit default", a: dangling, sel: Selection{Branches: []string{"dev"}, Baseline: "default"}, err: "no default branch"},
		{name: "empty remote", a: empty},
		{name: "empty remote with explicit default", a: empty, sel: Selection{AllBranches: true, Baseline: "default"}, err: "remote is empty"},
		{name: "glob matching nothing", a: normal, sel: Selection{Branches: []string{"nope"}, Tags: []string{"v9*"}}, err: `--tag "v9*" matches no advertised ref`},
		{name: "bad glob", a: normal, sel: Selection{Refs: []string{"refs/[x"}}, err: "syntax error"},
		{name: "bad commit", a: normal, sel: Selection{Commits: []git.OID{"abc"}}, err: "not a full object id"},
		{name: "commit of the other format", a: normal, sel: Selection{Commits: []git.OID{git.OID(strings.Repeat("a", 64))}}, err: "the remote uses sha1"},
		{name: "unknown baseline", a: normal, sel: Selection{Baseline: "refs/heads/nope"}, err: `--baseline "refs/heads/nope"`},
	} {
		got, err := selectRefs(tc.a, tc.sel)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: error = %v; want %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		var names []string
		for _, r := range got.Refs {
			names = append(names, r.Name)
		}
		if !slices.Equal(names, tc.refs) || !slices.Equal(got.Commits, tc.commits) || got.Baseline != tc.baseline {
			t.Errorf("%s: refs %v commits %v baseline %q; want %v %v %q", tc.name, names, got.Commits, got.Baseline, tc.refs, tc.commits, tc.baseline)
		}
	}
}

func TestSelectionPatterns(t *testing.T) {
	s := Selection{Refs: []string{"refs/heads/x", "refs/notes/*", "refs/pull/*/head"}, Baseline: "refs/changes/1"}
	if got := s.Patterns(); !slices.Equal(got, []string{"refs/notes/*", "refs/pull/*/head", "refs/changes/1"}) {
		t.Errorf("Patterns = %v", got)
	}
	if got := (Selection{Baseline: "main"}).Patterns(); got != nil {
		t.Errorf("a short baseline adds a pattern: %v", got)
	}
}
