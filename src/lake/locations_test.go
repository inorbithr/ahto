package lake

import (
	"strings"
	"testing"
)

// A repository named by a location goes there even when another location holds its
// organization; else the longest organization wins; else lake.dir. URL, ssh and host-path
// forms of the same repository match.
func TestDirFor(t *testing.T) {
	s := Settings{Dir: "/lake", Locations: []Location{
		{Dir: "/big", Repos: []string{"https://github.com/torvalds/linux.git"}, Orgs: []string{"github.com/rust-lang"}},
		{Dir: "/gitlab", Orgs: []string{"gitlab.com/acme", "gitlab.com/acme/platform"}},
		{Dir: "/kernel-org", Orgs: []string{"GitHub.com/torvalds"}},
		{Dir: "/platform", Orgs: []string{"git@gitlab.com:acme/platform/core"}},
	}}
	for _, c := range []struct {
		key, dir, by, match string
	}{
		{"github.com/torvalds/linux", "/big", "repo", "github.com/torvalds/linux"},
		{"github.com/torvalds/subsurface", "/kernel-org", "org", "github.com/torvalds"},
		{"github.com/rust-lang/rust", "/big", "org", "github.com/rust-lang"},
		{"github.com/rust-lang-nursery/x", "/lake", "default", ""},
		{"gitlab.com/acme/web", "/gitlab", "org", "gitlab.com/acme"},
		{"gitlab.com/acme/platform/api", "/gitlab", "org", "gitlab.com/acme/platform"},
		{"gitlab.com/acme/platform/core/db", "/platform", "org", "gitlab.com/acme/platform/core"},
		{"github.com/golang/go", "/lake", "default", ""},
	} {
		if p := s.DirFor(c.key); p != (Placement{Dir: c.dir, By: c.by, Match: c.match}) {
			t.Errorf("DirFor(%s) = %+v, want %s by %s %s", c.key, p, c.dir, c.by, c.match)
		}
	}
}

func TestValidateLocations(t *testing.T) {
	s := Settings{Dir: "/lake", Locations: []Location{
		{Dir: "/a", Repos: []string{"github.com/torvalds/linux"}},
		{Repos: []string{"https://github.com/torvalds/linux"}},
		{Dir: "/c"},
		{Dir: "/d", Orgs: []string{"  "}},
	}}
	var msgs []string
	for _, err := range s.validateLocations() {
		msgs = append(msgs, err.Error())
	}
	got := strings.Join(msgs, "\n")
	for _, want := range []string{
		"lake.locations[1].dir: empty",
		"lake.locations[1].repos[0]: github.com/torvalds/linux is in lake.locations[0] too",
		"lake.locations[2]: names no repos and no orgs",
		`lake.locations[3].orgs[0]: "  ": empty`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if len(msgs) != 4 {
		t.Errorf("%d errors, want 4:\n%s", len(msgs), got)
	}
	ok := Settings{Locations: []Location{{Dir: "/a", Repos: []string{"github.com/a/b"}, Orgs: []string{"github.com/a"}}}}
	if errs := ok.validateLocations(); len(errs) != 0 {
		t.Errorf("a repo and its org in one location: %v", errs)
	}
}
