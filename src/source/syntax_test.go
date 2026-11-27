package source

import (
	"net/url"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/parse"
	sourcev1 "github.com/inorbithr/ahto/src/pb/ahto/source/v1"
)

// TestGetSyntax: the tree of a Go file at a commit, parsed on demand before ahto parse and
// read from syntax_nodes after it, node for node the same as go/parser gives.
func TestGetSyntax(t *testing.T) {
	w := gittest.Init(t)
	v1 := "package demo\n\n// F is f.\nfunc F() int { return 1 }\n"
	v2 := "package demo\n\nfunc G(s string) string { return s + \"\xff\" }\n"
	gittest.Commit(t, w, "demo.go", v1, "v1")
	old := gittest.Git(t, w, "rev-parse", "HEAD")
	gittest.Git(t, w, "tag", "v1")
	gittest.Commit(t, w, "demo.go", v2, "v2")
	gittest.Commit(t, w, "README.md", "# demo\n", "readme")
	f := serve(t, w)

	res, err := f.srv.Resolve(t.Context(), &sourcev1.ResolveRequest{Rev: "main"})
	if err != nil {
		t.Fatal(err)
	}
	head := res.GetCommit()
	check := func(commit, src string, stored bool) {
		t.Helper()
		got, err := f.srv.GetSyntax(t.Context(), &sourcev1.GetSyntaxRequest{Commit: commit, Path: "demo.go"})
		if err != nil {
			t.Fatal(err)
		}
		res := parse.Go([]byte(src), parse.Options{Nodes: true})
		want := res.Nodes
		if got.GetStored() != stored || got.GetStatus() != res.Status || got.GetCommit() != commit || len(got.GetNodes()) != len(want) {
			t.Fatalf("%s: stored %v status %s, %d nodes, want stored %v, %s and %d nodes", commit, got.GetStored(), got.GetStatus(), len(got.GetNodes()), stored, res.Status, len(want))
		}
		for i, n := range got.GetNodes() {
			name := n.GetName() + string(n.GetNameRaw())
			w := want[i]
			if n.GetKind() != w.Kind || n.GetParent() != w.Parent || n.GetDepth() != w.Depth || n.GetStart() != w.Start || n.GetEnd() != w.End || name != w.Name {
				t.Fatalf("%s node %d: %+v, want %+v", commit, i, n, w)
			}
		}
	}
	check(head, v2, false) // v2 has invalid UTF-8 in a literal: a syntax error, its tree kept
	check(old, v1, false)
	if st := parse.Go([]byte(v2), parse.Options{}).Status; st != lake.ParseSyntaxError {
		t.Errorf("v2 status %s, want %s", st, lake.ParseSyntaxError)
	}

	var rest sourcev1.GetSyntaxResponse
	a := f.rest(t, "/v1/source/syntax", url.Values{"commit": {old}, "path": {"demo.go"}}, &rest)
	if len(rest.GetNodes()) == 0 || rest.GetNodes()[0].GetKind() != "File" || a.Header.Get("ETag") == "" {
		t.Errorf("REST: %d nodes, ETag %q", len(rest.GetNodes()), a.Header.Get("ETag"))
	}
	_, err = f.srv.GetSyntax(t.Context(), &sourcev1.GetSyntaxRequest{Commit: head, Path: "README.md"})
	if status.Code(err) != codes.FailedPrecondition {
		t.Errorf("README.md: %v", err)
	}
	_, err = f.srv.GetSyntax(t.Context(), &sourcev1.GetSyntaxRequest{Commit: "main", Path: "demo.go"})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("a branch for commit: %v", err)
	}

	// After ahto parse the server reads the stored nodes.
	l, err := lake.Open(t.Context(), f.s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	st, err := parse.Run(t.Context(), l, parse.RunOptions{})
	_ = l.Close()
	if err != nil || st.Parsed != 2 {
		t.Fatalf("parse: %+v %v", st, err)
	}
	if err := f.srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(head, v2, true)
	check(old, v1, true)
}
