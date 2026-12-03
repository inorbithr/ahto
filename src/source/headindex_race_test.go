package source

import (
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/perf"
	"github.com/inorbithr/ahto/src/query"
)

// A read with a path and no repository answers the same before the head file index exists
// (ResolveHeads and the batched walk of #651) as after IndexHeads built it, and never waits
// for the index.
func TestGetFileBeforeAndAfterHeadIndex(t *testing.T) {
	f := serve(t, fixture(t))
	ctx := t.Context()
	srv, err := New(f.s, "test", zerolog.Nop()) // no Start: no warm-up has run
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	if err := srv.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	req := &sourcev1.GetFileRequest{Path: fixturePaths[0], StartLine: 1, EndLine: 3}
	read := func() (*sourcev1.GetFileResponse, map[string]bool) {
		rec := perf.NewRecorder()
		out, err := srv.GetFile(perf.WithRecorder(ctx, rec), req)
		if err != nil {
			t.Fatal(err)
		}
		names := map[string]bool{}
		for _, r := range rec.Records() {
			names[r.Name] = true
		}
		return out, names
	}
	before, spans := read()
	if !spans["file.lookup"] {
		t.Fatalf("a read with no head index must take the tree walk; spans %v", spans)
	}
	// The warm-up builds the index beside head_reach; wait for it the way retire does.
	st := srv.peek()
	repos := make([]*query.Repo, 0, len(st.repos))
	for _, r := range st.repos {
		repos = append(repos, r)
	}
	if err := st.engine.ResolveHeads(ctx, repos); err != nil {
		t.Fatal(err)
	}
	if err := st.engine.IndexHeads(ctx, repos); err != nil {
		t.Fatal(err)
	}
	after, spans := read()
	if spans["file.lookup"] || spans["entries.tree"] {
		t.Fatalf("a read with the head index must not walk; spans %v", spans)
	}
	if !proto.Equal(before, after) {
		t.Fatalf("read before the index:\n%v\nread after it:\n%v", before, after)
	}
}
