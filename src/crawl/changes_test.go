package crawl

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/0x19/ahto/src/git/gittest"
	"github.com/0x19/ahto/src/lake"
)

func changeKey(r lake.ChangeRow) string {
	return r.CommitOID + " " + r.Status + " " + *r.Path
}

func versionKey(r lake.FileVersionRow) string { return *r.Path + " " + r.BlobOID + " " + r.Mode }

// A crawl writes the changes of each commit against its first parent, a file version for
// each new (path, blob, mode), the submodules of .gitmodules and the languages once; a
// second crawl adds none of them.
func TestChangesAndFileVersions(t *testing.T) {
	src := fixture(t)
	gittest.Git(t, src, "checkout", "-q", "dev")
	gittest.Commit(t, src, "dev.go", "package dev\n", "dev")
	gittest.Git(t, src, "checkout", "-q", "main")
	gittest.Git(t, src, "merge", "-q", "--no-ff", "-m", "merge dev", "dev")
	merge := gittest.Git(t, src, "rev-parse", "HEAD")
	gittest.Commit(t, src, ".gitmodules", "[submodule \"ext\"]\n\tpath = ext\n\turl = https://user:s3cret@example.com/ext.git\n", "modules")
	root := gittest.Git(t, src, "rev-list", "--max-parents=0", "HEAD")

	s := testSettings(t)
	res := crawlOnce(t, s, src, Options{Selection: Selection{AllBranches: true}})
	changes := rows[lake.ChangeRow](t, s, lake.TableChanges)
	if int64(len(changes)) != res.NewChanges || res.NewChanges == 0 {
		t.Fatalf("result %+v, %d change rows", res, len(changes))
	}
	byCommit := map[string][]string{}
	for _, c := range changes {
		byCommit[c.CommitOID] = append(byCommit[c.CommitOID], changeKey(c))
		if (c.ParentIdx == nil) != (c.CommitOID == root) {
			t.Errorf("parent_idx of %s: %v", c.CommitOID, c.ParentIdx)
		}
		if (c.Status == "A") != (c.OldOID == nil && c.OldMode == nil) || (c.Status == "D") != (c.NewOID == nil && c.NewMode == nil) {
			t.Errorf("absent side of %+v", c)
		}
	}
	if got := byCommit[root]; !slices.Equal(got, []string{root + " A README.md"}) {
		t.Errorf("root changes %q", got)
	}
	if got := byCommit[merge]; !slices.Equal(got, []string{merge + " A dev.go"}) {
		t.Errorf("merge changes %q, want dev.go against the first parent", got)
	}

	versions := map[string]lake.FileVersionRow{} // each path of the fixture has one version
	all := rows[lake.FileVersionRow](t, s, lake.TableFileVersions)
	for _, v := range all {
		versions[*v.Path] = v
	}
	if len(versions) != len(all) || int64(len(all)) != res.NewFileVersions {
		t.Fatalf("file_versions %d rows over %d paths, result %d", len(all), len(versions), res.NewFileVersions)
	}
	if v := versions["README.md"]; v.Language == nil || *v.Language != "Markdown" || !v.IsDocumentation {
		t.Errorf("README.md %+v", v)
	}
	if v := versions["link"]; v.Language != nil || v.SymlinkTarget == nil || *v.SymlinkTarget != "README.md" {
		t.Errorf("link %+v", v)
	}
	if v := versions["dev.go"]; v.Language == nil || *v.Language != "Go" || v.IsVendor || v.IsTest {
		t.Errorf("dev.go %+v", v)
	}
	subs := rows[lake.SubmoduleRow](t, s, lake.TableSubmodules)
	if len(subs) != 1 || subs[0].Name != "ext" || *subs[0].URL != "https://example.com/ext.git" {
		t.Fatalf("submodules %+v", subs)
	}
	langs := rows[lake.LanguageRow](t, s, lake.TableLanguages)
	if len(langs) < 100 || langs[0].LinguistVersion == "" {
		t.Fatalf("languages: %d rows", len(langs))
	}

	gittest.Commit(t, src, "x.txt", "x\n", "one more")
	again := crawlOnce(t, s, src, Options{Selection: Selection{AllBranches: true}})
	if again.NewChanges != 1 || again.NewFileVersions != 1 {
		t.Fatalf("incremental crawl %+v", again)
	}
	if again = crawlOnce(t, s, src, Options{Selection: Selection{AllBranches: true}}); again.Status != StatusUnchanged || again.NewChanges != 0 || again.NewFileVersions != 0 {
		t.Fatalf("third crawl %+v", again)
	}
	if n := len(rows[lake.LanguageRow](t, s, lake.TableLanguages)); n != len(langs) {
		t.Errorf("languages %d rows after three crawls, want %d", n, len(langs))
	}
	if n := len(rows[lake.SubmoduleRow](t, s, lake.TableSubmodules)); n != 1 {
		t.Errorf("submodules %d rows after three crawls", n)
	}
}

// A shallow crawl does not diff its boundary commit; the full crawl after it does, and
// ends with the changes and file versions of a full crawl from scratch.
func TestShallowThenFullChanges(t *testing.T) {
	src := fixture(t)
	if err := os.WriteFile(filepath.Join(src, "run.sh"), []byte("#!/bin/sh\necho\n"), 0o755); err != nil { //nolint:gosec // an executable fixture file
		t.Fatal(err)
	}
	gittest.Git(t, src, "commit", "-q", "-am", "fourth")
	url := "file://" + src
	shallow := testSettings(t)
	if res := crawlOnce(t, shallow, url, Options{Depth: 1}); res.NewChanges != 0 {
		t.Fatalf("depth 1 diffed its boundary commit: %+v", res)
	}
	crawlOnce(t, shallow, url, Options{})
	full := testSettings(t)
	crawlOnce(t, full, url, Options{})
	a := oids(t, shallow, lake.TableChanges, changeKey)
	b := oids(t, full, lake.TableChanges, changeKey)
	if !slices.Equal(a, b) {
		t.Errorf("changes after shallow then full\n%q\nfull\n%q", a, b)
	}
	if a, b := oids(t, shallow, lake.TableFileVersions, versionKey), oids(t, full, lake.TableFileVersions, versionKey); !slices.Equal(a, b) {
		t.Errorf("file versions after shallow then full\n%q\nfull\n%q", a, b)
	}
}
