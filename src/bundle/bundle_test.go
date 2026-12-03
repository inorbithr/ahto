package bundle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/lakedir"
)

func buildLake(t *testing.T, path string, bytes int64) (string, lake.Manifest) {
	t.Helper()
	dir := t.TempDir()
	lm := lake.Manifest{Seq: 1, Tables: map[string][]lake.File{"commits": {{Path: path, Rows: 1, Bytes: bytes}}}}
	for name, content := range map[string]string{
		path: "abcd", lakedir.Marker: "{}", lakedir.Current: "m\n", "manifest/" + lakedir.ManifestName(1): "{}",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, lm
}

func TestBuildSizeMismatch(t *testing.T) {
	dir, lm := buildLake(t, "data/commits/p.parquet", 99)
	_, err := Build(dir, lm, Meta{Name: "demo", CrawledAt: time.Now()})
	if err == nil || !strings.Contains(err.Error(), "is 4 bytes, the lake manifest says 99") {
		t.Fatalf("err = %v, want a size mismatch", err)
	}
}

func TestBuildRefusesNamesOutsideRoot(t *testing.T) {
	for _, name := range []string{"../escape.parquet", "/etc/passwd"} {
		dir, lm := buildLake(t, "data/commits/p.parquet", 4)
		lm.Tables["commits"][0].Path = name
		if _, err := Build(dir, lm, Meta{Name: "demo", CrawledAt: time.Now()}); err == nil {
			t.Errorf("Build accepted %q", name)
		}
	}
}

func TestBuildOK(t *testing.T) {
	dir, lm := buildLake(t, "data/commits/p.parquet", 4)
	m, err := Build(dir, lm, Meta{Name: "demo", CrawledAt: time.Now()})
	if err != nil || len(m.Files) != 4 {
		t.Fatalf("files = %d, err = %v; want 4 files", len(m.Files), err)
	}
}
