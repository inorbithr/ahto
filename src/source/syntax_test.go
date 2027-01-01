package source

import (
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/protocol"
)

// TestGetSyntax: the tree of a Go file at a commit, parsed on demand before ahto parse and
// read from syntax_nodes after it, node for node the same as go/parser gives.
func TestGetSyntax(t *testing.T) {
	t.Parallel()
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
	if _, err = f.srv.GetSyntax(t.Context(), &sourcev1.GetSyntaxRequest{Commit: "main", Path: "demo.go"}); err != nil {
		t.Errorf("a branch for commit: %v", err)
	}

	// After ahto parse the server reads the stored nodes.
	l := laketest.OpenWrite(t, f.s)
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

	s, release, err := f.srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = parse.Load(t.Context(), s.engine, gittest.Git(t, w, "rev-parse", "v1:demo.go"), "Go", 3, 0, nil)
	if many := (*parse.TooManyNodesError)(nil); !errors.As(err, &many) || many.Nodes != int64(len(parse.Go([]byte(v1), parse.Options{Nodes: true}).Nodes)) {
		t.Errorf("a stored tree over the number of nodes: %v", err)
	}
}

// TestGetSyntaxOneAtATime: a file over lake.parse.max_bytes is refused by its size, and the calls for trees that are not
// kept are answered one after the other, or that the gateway is busy.
func TestGetSyntaxOneAtATime(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	most := "package demo\n\n// " + strings.Repeat("a", 1000) + "\n"
	gittest.Commit(t, w, "most.go", most, "most")
	gittest.Commit(t, w, "over.go", most+"\n", "over")
	gittest.Commit(t, w, "demo.go", "package demo\n\nfunc F() int { return 1 }\n", "demo")
	gittest.Commit(t, w, "many.go", "package demo\n\nfunc G() int { return 2 }\n", "many")
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, true)
	s.Parse.MaxBytes = int64(len(most)) // before the start: the server reads its settings every PollInterval
	srv := serveSettings(t, w, s).srv
	get := func(path string) (*sourcev1.GetSyntaxResponse, error) {
		return srv.GetSyntax(t.Context(), &sourcev1.GetSyntaxRequest{Path: path})
	}
	if got, err := get("most.go"); err != nil || len(got.GetNodes()) == 0 {
		t.Fatalf("a file at the limit: %d nodes, %v", len(got.GetNodes()), err)
	}
	if _, err := get("over.go"); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "lake.parse.max_bytes") {
		t.Errorf("a file over the limit: %v", err)
	}

	srv.syntaxNodes = 3
	many := func(what string) {
		if _, err := get("many.go"); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "more than 3") {
			t.Errorf("%s: %v", what, err)
		}
	}
	many("a tree over the number of nodes")
	srv.syntaxNodes = maxSyntaxNodes

	srv.placeWait = 50 * time.Millisecond
	srv.syntax <- struct{}{}
	if _, err := get("demo.go"); !errors.Is(err, errReadBusy) {
		t.Errorf("without a place: %v, want %v", err, errReadBusy)
	}
	if _, err := get("most.go"); err != nil {
		t.Errorf("a kept tree: %v", err)
	}
	many("a kept refusal")
	srv.placeWait = time.Minute
	var wg sync.WaitGroup
	var done atomic.Int32
	trees := make([]*sourcev1.GetSyntaxResponse, 8)
	for i := range trees {
		wg.Go(func() {
			var err error
			if trees[i], err = get("demo.go"); err != nil {
				t.Error(err)
			}
			done.Add(1)
		})
	}
	time.Sleep(200 * time.Millisecond)
	if n := done.Load(); n != 0 {
		t.Errorf("%d answers while the place is taken", n)
	}
	<-srv.syntax
	wg.Wait()
	for i, tree := range trees {
		if len(tree.GetNodes()) == 0 || tree.GetNodes()[0] != trees[0].GetNodes()[0] {
			t.Errorf("call %d read the file again", i)
		}
	}
	if len(srv.syntax) != 0 {
		t.Error("the place was not given back")
	}
}

// TestSyntaxNodesFitNoAnswer: maxSyntaxNodes refuses no tree that the gateway could have carried. The nodes here are as
// small as nodes get: a kind of one letter, all of them children of the first, at one byte each.
func TestSyntaxNodesFitNoAnswer(t *testing.T) {
	t.Parallel()
	nodes := make([]*sourcev1.SyntaxNode, maxSyntaxNodes)
	for i := range nodes {
		nodes[i] = &sourcev1.SyntaxNode{Kind: "a", Depth: 1, Start: int32(i), End: int32(i + 1)}
	}
	if n := proto.Size(&sourcev1.GetSyntaxResponse{Nodes: nodes}); n <= protocol.MaxBodyBytes {
		t.Errorf("%d nodes take %d bytes, and an answer may have %d", len(nodes), n, protocol.MaxBodyBytes)
	}
}
