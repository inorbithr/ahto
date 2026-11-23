package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0x19/ahto/src/git/gittest"
	"github.com/0x19/ahto/src/parse"
)

// A crawl runs the parse stage, so ahto parse after it parses nothing; inspect --ast
// prints the tree of a Go file from syntax_nodes, or parses it now when a crawl left the
// nodes out with --no-syntax-nodes.
func TestParseAndInspectAST(t *testing.T) {
	ahto, lakeDir, w := lakeCLI(t)
	var st parse.Stats
	if err := json.Unmarshal([]byte(ahto("parse", "-o", "json")), &st); err != nil || st.Parsed != 0 || st.Blobs != 0 {
		t.Fatalf("parse after crawl: %+v %v", st, err)
	}

	src := gittest.Git(t, w, "cat-file", "-p", "HEAD:sub/b.go") + "\n"
	want := parse.Go([]byte(src), parse.Options{Nodes: true})
	ast := func(ahto func(...string) string, stored bool) {
		t.Helper()
		var d astDoc
		if err := json.Unmarshal([]byte(ahto("inspect", "-o", "json", "--ast", "HEAD:sub/b.go")), &d); err != nil {
			t.Fatal(err)
		}
		if d.Stored != stored || d.Status != want.Status || d.Blob != gittest.Git(t, w, "rev-parse", "HEAD:sub/b.go") || len(d.Nodes) != len(want.Nodes) {
			t.Fatalf("inspect --ast: stored %v status %s, %d nodes; want stored %v, %s, %d nodes", d.Stored, d.Status, len(d.Nodes), stored, want.Status, len(want.Nodes))
		}
		for i, n := range d.Nodes {
			w := want.Nodes[i]
			if n.Kind != w.Kind || n.Parent != w.Parent || n.Start != w.Start || n.End != w.End || (n.Name != nil) != w.HasName {
				t.Fatalf("node %d: %+v, want %+v", i, n, w)
			}
		}
	}
	ast(ahto, true)
	if out := ahto("storage", "status"); !strings.Contains(out, "syntax_nodes") || !strings.Contains(out, "parse_status") {
		t.Errorf("storage status lists no parsing table:\n%s", out)
	}

	other := ahtoOn(t, filepath.Join(t.TempDir(), "lake"))
	other("crawl", "--all-branches", "--tag", "*", "--no-syntax-nodes", w)
	ast(other, false)

	for _, bad := range [][]string{{"--ast", "HEAD"}, {"--ast", "HEAD:nope.go"}, {"--ast", "HEAD:sub"}, {"--ast", "HEAD:sub/b.go", "HEAD"}} {
		if _, err := runCLI(t, "", append([]string{"--lake", lakeDir, "inspect"}, bad...)...); err == nil {
			t.Errorf("ahto inspect %q succeeded", bad)
		}
	}
}
