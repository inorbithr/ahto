package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
)

// ahto inspect shows a commit, tree, blob and tag as git cat-file does, by id, HEAD or a
// ref, and fails on an object the lake does not have.
func TestInspect(t *testing.T) {
	ahto, lakeDir, w := lakeCLI(t)
	obj := func(arg string) objectDoc {
		t.Helper()
		var d objectDoc
		if err := json.Unmarshal([]byte(ahto("inspect", "-o", "json", arg)), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	rev := func(r string) string { t.Helper(); return gittest.Git(t, w, "rev-parse", r) }

	merge := gittest.Git(t, w, "log", "-1", "--format=%H", "--grep=merge dev")
	for _, arg := range []string{merge, "HEAD", "main", "refs/heads/dev"} {
		d := obj(arg)
		want := rev(arg)
		if d.Kind != "commit" || d.OID != want || d.Object["tree_oid"] != rev(want+"^{tree}") {
			t.Errorf("inspect %s = %s %s %v, want commit %s", arg, d.Kind, d.OID, d.Object["tree_oid"], want)
		}
		if parents := strings.Fields(gittest.Git(t, w, "log", "-1", "--format=%P", want)); !slices.Equal(d.Parents, parents) {
			t.Errorf("inspect %s parents = %q, want %q", arg, d.Parents, parents)
		}
	}

	tree := rev("HEAD^{tree}")
	d := obj(tree)
	var got []string
	for _, e := range d.Entries {
		got = append(got, strings.TrimLeft(e.Mode, "0")+" "+e.OID+" "+deref(e.Name))
	}
	want := strings.Split(gittest.Git(t, w, "-c", "core.quotePath=false", "ls-tree", "--format=%(objectmode) %(objectname) %(path)", tree), "\n")
	for i := range want {
		want[i] = strings.TrimLeft(want[i], "0")
	}
	slices.Sort(got)
	slices.Sort(want)
	if d.Kind != "tree" || !slices.Equal(got, want) {
		t.Errorf("inspect tree %s = %s\n%q\nls-tree\n%q", tree, d.Kind, got, want)
	}

	blob := rev("HEAD:sub/b.go")
	d = obj(blob)
	if d.Kind != "blob" || d.Text == nil || strings.TrimSuffix(*d.Text, "\n") != gittest.Git(t, w, "cat-file", "-p", blob) || !slices.Contains(d.Paths, "sub/b.go") {
		t.Errorf("inspect blob %s = %+v", blob, d)
	}
	if out := ahto("inspect", blob); !strings.Contains(out, "is_binary") || !strings.HasSuffix(out, "\n\nfunc B() {}\n") {
		t.Errorf("inspect blob text:\n%s", out)
	}

	for _, arg := range []string{"v1", "refs/tags/v1", rev("v1")} {
		if d := obj(arg); d.Kind != "tag" || d.OID != rev("v1") || d.Object["target_oid"] != rev("v1^{commit}") || d.Object["name"] != "v1" {
			t.Errorf("inspect %s = %+v", arg, d)
		}
	}

	for _, bad := range [][]string{{"inspect"}, {"inspect", "a", "b"}, {"inspect", "nope"}, {"inspect", strings.Repeat("f", 40)},
		{"inspect", "--repo", "nope", "HEAD"}} {
		if _, err := runCLI(t, "", append([]string{"--lake", lakeDir}, bad...)...); err == nil {
			t.Errorf("ahto %q succeeded", bad)
		}
	}
}
