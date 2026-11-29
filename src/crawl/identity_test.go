package crawl

import (
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// Find takes the end of a display name, as owner/name or a URL is, when no whole name
// matches (atlas/studies/0009).
func TestFindByNameTail(t *testing.T) {
	removed := "run"
	c := &Catalog{repos: map[string]lake.RepositoryRow{}}
	for _, r := range []lake.RepositoryRow{
		{RepoID: "1", DisplayName: "github.com/Owner/Name"},
		{RepoID: "2", DisplayName: "gitlab.com/other/name"},
		{RepoID: "3", DisplayName: "github.com/owner/gone", RemovedRun: &removed},
		{RepoID: "4", DisplayName: "file:/srv/ahto"},
	} {
		c.repos[r.RepoID] = r
	}
	for name, want := range map[string]string{
		"github.com/Owner/Name":             "1",
		"owner/name":                        "1",
		"Owner/Name/":                       "1",
		"https://github.com/owner/name.git": "1",
		"git@github.com:owner/name.git":     "1",
		"other/name":                        "2",
		"ahto":                              "4",
		"2":                                 "2",
	} {
		if r, err := c.Find(name); err != nil || r.RepoID != want {
			t.Errorf("Find(%q) = %s, %v; want %s", name, r.RepoID, err, want)
		}
	}
	for name, msg := range map[string]string{
		"name":       "2 repositories are named",
		"owner/gone": "no repository",
		"wner/name":  "no repository",
	} {
		if _, err := c.Find(name); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("Find(%q): %v, want %q", name, err, msg)
		}
	}
}
