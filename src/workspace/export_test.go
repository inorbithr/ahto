package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

func TestExport(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			w := newWS(t, 0)
			repo, oid := fixture(t, format)
			gittest.Git(t, repo, "config", "remote.origin.url", "https://token@example.com/x.git")
			bare := gittest.Bare(t, repo)
			dir := filepath.Join(t.TempDir(), "export")
			got, err := w.Export(t.Context(), bare, "HEAD", dir)
			if err != nil || got != oid {
				t.Fatalf("Export gave %s, %v; want %s", got, err, oid)
			}
			if s := gittest.Git(t, dir, "status", "--porcelain"); s != "" {
				t.Errorf("the export is not clean: %q", s)
			}
			if b := gittest.Git(t, dir, "rev-parse", BaseRef); b != string(oid) {
				t.Errorf("%s is %s", BaseRef, b)
			}
			if _, err := os.Stat(filepath.Join(dir, ".env")); err == nil {
				t.Error("an untracked file came along")
			}
			if cfg := gittest.Git(t, dir, "config", "--local", "--list"); strings.Contains(cfg, "remote") || strings.Contains(cfg, "token") {
				t.Errorf("the source's config came along: %s", cfg)
			}
			if packs, _ := filepath.Glob(filepath.Join(dir, ".git", "objects", "pack", "*")); len(packs) != 0 {
				t.Errorf("objects copied: %v", packs)
			}
			if _, err := w.Export(t.Context(), bare, "HEAD", dir); err == nil {
				t.Error("exported into a folder that is not empty")
			}
			for _, c := range []struct{ src, rev, dir string }{
				{bare, "no-such-rev", filepath.Join(t.TempDir(), "x")},
				{"relative", "HEAD", filepath.Join(t.TempDir(), "x")},
				{t.TempDir(), "HEAD", filepath.Join(t.TempDir(), "x")},
			} {
				if _, err := w.Export(t.Context(), c.src, c.rev, c.dir); err == nil {
					t.Errorf("%+v exported", c)
				}
				if entries, _ := os.ReadDir(c.dir); len(entries) != 0 {
					t.Errorf("%+v left %d entries", c, len(entries))
				}
			}
		})
	}
}
