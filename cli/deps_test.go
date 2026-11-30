package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// ahto deps outdated plans a crawled repository with no network: before a sync it proposes
// nothing and lists nothing; --at needs one repository. The DepsService test in
// src/source syncs from fake registries.
func TestDepsOutdated(t *testing.T) {
	lakeDir := filepath.Join(t.TempDir(), "lake")
	ahto := ahtoOn(t, lakeDir)
	work := gittest.Init(t)
	gittest.Commit(t, work, "go.mod", "module x\n\ngo 1.25\n\nrequire example.com/fetch v1.4.0\n", "go")
	ahto("crawl", work)

	var rows []outdatedRow
	if err := json.Unmarshal([]byte(ahto("deps", "outdated", "-o", "json")), &rows); err != nil || len(rows) != 0 {
		t.Fatalf("outdated before a sync = %v, %v", rows, err)
	}
	if out := ahto("deps", "outdated"); strings.Contains(out, "example.com/fetch") {
		t.Fatalf("outdated before a sync lists %q", out)
	}
	if _, err := runCLI(t, "", "--lake", lakeDir, "deps", "outdated", "--at", "HEAD"); err == nil || !strings.Contains(err.Error(), "--at needs one repository") {
		t.Fatalf("--at with no repository: %v", err)
	}
}
