package crawl

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

func changeKey(r lake.ChangeRow) string {
	return r.CommitOID + " " + r.Status + " " + *r.Path
}

func versionKey(r lake.FileVersionRow) string { return *r.Path + " " + r.BlobOID + " " + r.Mode }

// A crawl writes the changes of each commit against its first parent, a file version for
// each new (path, blob, mode) with its role, the submodules of .gitmodules and the languages once; a
// second crawl adds none of them.
func TestChangesAndFileVersions(t *testing.T) {
	src := fixture(t)
	gittest.Git(t, src, "checkout", "-q", "dev")
	gittest.Commit(t, src, "dev.go", "package dev\n", "dev")
	gittest.Git(t, src, "checkout", "-q", "main")
	gittest.Git(t, src, "merge", "-q", "--no-ff", "-m", "merge dev", "dev")
	merge := gittest.Git(t, src, "rev-parse", "HEAD")
	gittest.Commit(t, src, "devops/Dockerfile", "FROM scratch\n", "image")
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
	for p, want := range map[string]string{"README.md": "docs", "dev.go": "code", "devops/Dockerfile": "build", ".gitmodules": "config"} {
		if v := versions[p]; v.Role == nil || *v.Role != want {
			t.Errorf("%s role %v, want %s", p, v.Role, want)
		}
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

// blob_contents keeps the text blobs of the baseline tree by default, of every new blob
// with scope all and none with scope none; binary, non-UTF-8 and blobs above
// lake.content.max_bytes never get a row, and a later crawl adds only new blobs.
func TestBlobContents(t *testing.T) {
	src := fixture(t)
	gittest.Git(t, src, "checkout", "-q", "dev")
	gittest.Commit(t, src, "dev.txt", "dev\n", "dev only")
	gittest.Git(t, src, "checkout", "-q", "main")
	gittest.Commit(t, src, "README.md", "hello again\n", "new readme")
	gittest.Commit(t, src, "big.txt", strings.Repeat("x", 65), "above max_bytes")
	if err := os.WriteFile(filepath.Join(src, "latin1.txt"), []byte{'c', 'a', 'f', 0xe9}, 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, src, "add", "latin1.txt")
	gittest.Git(t, src, "commit", "-q", "-m", "not UTF-8")
	head := []string{"README.md", "run.sh", "link", "sub/a.txt"} // the text blobs of HEAD
	// texts is blob id to text, without the final newline gittest.Git trims.
	texts := func(s lake.Settings) map[string]string {
		out := map[string]string{}
		for _, r := range rows[lake.BlobContentRow](t, s, lake.TableBlobContents) {
			if _, dup := out[r.BlobOID]; dup {
				t.Errorf("blob %s twice", r.BlobOID)
			}
			out[r.BlobOID] = strings.TrimSuffix(r.Text, "\n")
		}
		return out
	}
	want := func(extra ...string) map[string]string {
		out := map[string]string{}
		for _, p := range head {
			extra = append(extra, "HEAD:"+p)
		}
		for _, rev := range extra {
			out[gittest.Git(t, src, "rev-parse", rev)] = gittest.Git(t, src, "show", rev)
		}
		return out
	}
	for _, tc := range []struct {
		scope string
		want  map[string]string
	}{
		{lake.ContentBaseline, want()},
		{lake.ContentAll, want("HEAD~3:README.md", "dev:dev.txt")},
		{lake.ContentNone, map[string]string{}},
	} {
		s := testSettings(t)
		s.Content.MaxBytes = 64
		s.Content.Scope = tc.scope
		crawlOnce(t, s, src, Options{Selection: Selection{AllBranches: true}})
		if got := texts(s); !maps.Equal(got, tc.want) {
			t.Errorf("scope %s: %q, want %q", tc.scope, got, tc.want)
		}
		if tc.scope != lake.ContentBaseline {
			continue
		}
		// A later crawl adds the new baseline blob and keeps the rows it has.
		gittest.Commit(t, src, "later.txt", "later\n", "later")
		crawlOnce(t, s, src, Options{Selection: Selection{AllBranches: true}})
		tc.want[gittest.Git(t, src, "rev-parse", "HEAD:later.txt")] = "later"
		if got := texts(s); !maps.Equal(got, tc.want) {
			t.Errorf("scope baseline after a second crawl: %q, want %q", got, tc.want)
		}
		gittest.Git(t, src, "reset", "-q", "--hard", "HEAD~1")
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
