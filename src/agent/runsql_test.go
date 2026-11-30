package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/runs"
)

// milestoneSQL is the query of RFC 0033 and docs/querying.md: per run, what it changed.
const milestoneSQL = `SELECT run_id, state, peer, provider, base_commit, diff_sha256, files, commands, hosts
FROM run_changes ORDER BY created_at DESC LIMIT 10`

// queryEngine is a locked-down query engine over an empty lake.
func queryEngine(t *testing.T) *query.Engine {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	w, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	if err := e.LockDown(t.Context()); err != nil {
		t.Fatal(err)
	}
	return e
}

// TestDispatchThenQuery is the milestone of RFC 0033: after a run dispatched to a peer's
// sandbox, one SQL query on the caller's run table lists the files the run changed, the
// commands it ran, the hosts it reached and its diff hash. The peer's credential, which
// the fake agent prints, is in no encoding in the answer, in any view, or in either run
// table's files.
func TestDispatchThenQuery(t *testing.T) {
	ctx := context.Background()
	box := &fakeBox{diff: []byte("+x\n")}
	peer, peerSt := newPeer(t, peerSettings(), box)
	caller, callerSt := newCaller(t, peer, 0)
	stream, err := dial(t, caller).Run(ctx, &agentv1.RunRequest{
		Name: Claude, Prompt: "fix it", On: "linux", RepoUrl: testRepo, Commit: testCommit, EgressHosts: []string{"proxy.golang.org"},
	})
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := drain[*agentv1.RunResponse](stream)
	if err != nil {
		t.Fatal(err)
	}
	id := msgs[0].GetRunId()

	sum := sha256.Sum256(box.diff)
	e := queryEngine(t)
	admitted := query.WithRuns(ctx, func(context.Context) (query.RunSource, error) { return callerSt, nil })
	res, _, err := e.Select(admitted, milestoneSQL, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("rows %v", res.Rows)
	}
	got := strings.TrimSpace(fmt.Sprintln(res.Rows[0]...))
	want := id + " finished linux firecracker " + testCommit + " " + hex.EncodeToString(sum[:]) +
		" [key.txt main.go] [echo [secret] > key.txt go test ./...] [api.anthropic.com]"
	t.Logf("%s\n%s", milestoneSQL, got)
	if got != want {
		t.Errorf("the milestone query\n got %s\nwant %s", got, want)
	}

	var all strings.Builder
	fmt.Fprint(&all, res.Rows)
	for _, st := range []*runs.Store{callerSt, peerSt} {
		for _, v := range runs.Views {
			r, _, err := e.Select(query.WithRuns(ctx, func(context.Context) (query.RunSource, error) { return st, nil }), "SELECT * FROM "+v.Name, 1000)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprint(&all, r.Rows)
		}
	}
	for _, enc := range encodings(testCred) {
		if strings.Contains(all.String(), enc) {
			t.Errorf("a run view holds the credential as %q", enc)
		}
	}

	// The files, once both stores are closed, hold none of it either; the run id is
	// there, so the search reads the rows.
	_ = callerSt.Close()
	_ = peerSt.Close()
	var files strings.Builder
	n := 0
	_ = filepath.WalkDir(filepath.Dir(t.TempDir()), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(d.Name(), "runs.duckdb") {
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			files.Write(data)
			n++
		}
		return nil
	})
	if n == 0 || !strings.Contains(files.String(), id) {
		t.Fatalf("read %d run table files; the run id is not in them", n)
	}
	for _, enc := range encodings(testCred) {
		if strings.Contains(files.String(), enc) {
			t.Errorf("a run table file holds the credential as %q", enc)
		}
	}
}
