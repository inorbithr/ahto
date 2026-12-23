package crawl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// A local repository is shown by its folder, never its full path, and an old row that
// carries the path is shown by the folder too.
func TestLocalDisplayName(t *testing.T) {
	for _, c := range []struct{ name, key, want string }{
		{"file:/home/someone/src/ahto", "file:/home/someone/src/ahto", "ahto"},
		{"file:/srv/mirror.git", "file:/srv/mirror.git", "mirror"},
		{"file:C:/work/repo", "file:C:/work/repo", "repo"},
		{"file:/", "file:/", "file:/"},
		{"file:C:/", "file:C:/", "file:C:/"},
		{"renamed", "file:/srv/ahto", "renamed"},
		{"github.com/owner/name", "github.com/owner/name", "github.com/owner/name"},
	} {
		if got := lake.DisplayName(c.name, c.key); got != c.want {
			t.Errorf("DisplayName(%q, %q) = %q, want %q", c.name, c.key, got, c.want)
		}
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "my-folder")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	c := &Catalog{repos: map[string]lake.RepositoryRow{}}
	id, err := c.resolve("file:"+filepath.ToSlash(src), lake.RemoteRow{URL: src}, "sha1", "", "run")
	if err != nil || id.repo.DisplayName != "my-folder" || id.repo.IdentityKey != "file:"+filepath.ToSlash(src) {
		t.Fatalf("resolve: %+v, %v", id.repo, err)
	}
}

// Find takes the end of a display name, as owner/name or a URL is, when no whole name
// matches (atlas/studies/0009).
func TestFindByNameTail(t *testing.T) {
	removed := "run"
	c := &Catalog{repos: map[string]lake.RepositoryRow{}}
	for _, r := range []lake.RepositoryRow{
		{RepoID: "1", DisplayName: "github.com/Owner/Name"},
		{RepoID: "2", DisplayName: "gitlab.com/other/name"},
		{RepoID: "3", DisplayName: "github.com/owner/gone", RemovedRun: &removed},
		{RepoID: "4", IdentityKey: "file:/srv/ahto", DisplayName: "ahto"},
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
		"/srv/ahto":                         "4", // found by its path, shown by its folder
		"file:/srv/ahto":                    "4",
		"srv/ahto":                          "4",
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

// A user is the part before "@" in the host of an address, never a slash-separated path
// that ends in "@name": github.com/acme/x@secret does not name a repository ending in secret.
func TestFindAtSignIsNotAUserInAPath(t *testing.T) {
	c := NewCatalog(
		lake.RepositoryRow{RepoID: "1", IdentityKey: "github.com/acme/x", DisplayName: "github.com/acme/x"},
		lake.RepositoryRow{RepoID: "2", IdentityKey: "github.com/other/secret", DisplayName: "github.com/other/secret"},
	)
	for _, name := range []string{"github.com/acme/x@secret", "acme/x@secret", "https://github.com/acme/x@secret"} {
		if r, err := c.Find(name); err == nil {
			t.Errorf("Find(%q) = %s, want no repository", name, r.IdentityKey)
		}
	}
	for name, want := range map[string]string{
		"git@github.com:other/secret.git":      "2",
		"https://user@github.com/other/secret": "2",
		"user@github.com/other/secret":         "2",
	} {
		if r, err := c.Find(name); err != nil || r.RepoID != want {
			t.Errorf("Find(%q) = %s, %v; want %s", name, r.RepoID, err, want)
		}
	}
}

func TestAnyKeyJudgesEveryRepositoryOfAName(t *testing.T) {
	gone := "1"
	c := NewCatalog(
		lake.RepositoryRow{RepoID: "1", IdentityKey: "file:/a/shared", DisplayName: "shared"},
		lake.RepositoryRow{RepoID: "2", IdentityKey: "file:/b/shared.git", DisplayName: "file:/b/shared.git"},
		lake.RepositoryRow{RepoID: "3", IdentityKey: "github.com/acme/api", DisplayName: "github.com/acme/api", RemovedRun: &gone},
	)
	c.forgotten = []lake.Forgotten{{RepoID: "4", IdentityKey: "github.com/acme/old", DisplayName: "github.com/acme/old"}}
	for _, tc := range []struct {
		name, key string
		want      bool
	}{
		{"shared", "file:/a/shared", true},
		{"shared", "file:/b/shared.git", true}, // shown by its folder
		{"2", "file:/b/shared.git", true},
		{"acme/api", "github.com/acme/api", true}, // removed
		{"api", "file:/a/shared", false},
		{"", "github.com/acme/api", true},
		{"none", "file:/a/shared", false},
		{"4", "github.com/acme/old", true}, // taken out by gc: its id and its names still mean it
		{"acme/old", "github.com/acme/old", true},
		{"old", "github.com/acme/api", false},
		{"", "github.com/acme/old", false}, // the lake holds none of its rows
	} {
		if got := c.AnyKey(tc.name, func(key string) bool { return key == tc.key }); got != tc.want {
			t.Errorf("AnyKey(%q) for %s = %v, want %v", tc.name, tc.key, got, tc.want)
		}
	}
}
