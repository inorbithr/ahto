package source

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// TestReleases checks the releases built-in against git: version tags only, newest version
// first by number, an annotated tag peeled to its commit, and the prefix and limit params.
func TestReleases(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.txt", "a\n", "a")
	gittest.Git(t, w, "tag", "v0.9.9")
	gittest.Git(t, w, "tag", "go1.2.3")
	gittest.Commit(t, w, "a.txt", "b\n", "b")
	gittest.Git(t, w, "tag", "-a", "v0.10.0", "-m", "release")
	gittest.Git(t, w, "tag", "v1.0")         // not MAJOR.MINOR.PATCH
	gittest.Git(t, w, "tag", "v0.10.0-rc.1") // a pre-release is not a release
	gittest.Git(t, w, "tag", "1.0.0")        // no prefix

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	f := serveSettings(t, w, s)
	if !duckdb.ArrowBuilt {
		return // a built-in runs over Arrow
	}
	commit := func(rev string) string { return strings.TrimSpace(gittest.Git(t, w, "rev-parse", rev+"^{commit}")) }
	ts := strings.TrimSpace(gittest.Git(t, w, "log", "-1", "--format=%ct", "v0.10.0"))

	got := func(args map[string]string) []string {
		t.Helper()
		rows, err := runTool(t, f, "releases", args)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r["release"]+" "+r["commit"])
		}
		return out
	}
	if want := []string{"v0.10.0 " + commit("v0.10.0"), "v0.9.9 " + commit("v0.9.9")}; !slices.Equal(got(nil), want) {
		t.Errorf("releases = %v, want %v", got(nil), want)
	}
	rows, err := runTool(t, f, "releases", map[string]string{"limit": "1"})
	if err != nil || len(rows) != 1 || rows[0]["release"] != "v0.10.0" || rows[0]["committer_ts"] != ts {
		t.Errorf("limit 1 = %v %v, want v0.10.0 at %s", rows, err, ts)
	}
	if want := []string{"go1.2.3 " + commit("go1.2.3")}; !slices.Equal(got(map[string]string{"prefix": "go"}), want) {
		t.Errorf("prefix go = %v", got(map[string]string{"prefix": "go"}))
	}
	if want := []string{"1.0.0 " + commit("1.0.0")}; !slices.Equal(got(map[string]string{"prefix": ""}), want) {
		t.Errorf("no prefix = %v", got(map[string]string{"prefix": ""}))
	}
}
