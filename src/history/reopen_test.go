package history

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/inorbithr/ahto/sdk/go/ahto/history/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

// A forget closes the file and opens it again. A caller that gives up in between, or an
// open that fails, must not leave the store shut for everyone.
func TestForgetOpensAgain(t *testing.T) {
	now := time.Date(2030, 3, 10, 12, 0, 0, 0, time.UTC)
	st, err := Open(context.Background(), Settings{Enabled: true, Path: filepath.Join(t.TempDir(), "h", "history.duckdb"), KeepDays: 30, MaxBytes: DefaultMaxBytes},
		Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	put := func(owner, id string) {
		t.Helper()
		e := &pb.HistoryEvent{Id: id, SessionId: id, Happened: timestamppb.New(now), Kind: "request", Text: "x"}
		if _, err := st.PutBatch(context.Background(), owner, &pb.PutHistoryBatchRequest{Events: []*pb.HistoryEvent{e}}); err != nil {
			t.Fatal(err)
		}
	}
	put("ann", "a1")
	put("ann", "a2")
	put("bob", "b1")
	openReal := st.openFile

	// The caller gives up at the swap: the file is opened all the same.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st.openFile = func(ctx context.Context) (*duckdb.DB, error) {
		cancel()
		return openReal(ctx)
	}
	f, err := st.Forget(ctx, "ann", "a1")
	if err != nil || !f.Rewritten {
		t.Fatalf("forget given up at the swap = %+v, %v", f, err)
	}
	if _, err := st.Status(context.Background(), "bob"); err != nil {
		t.Fatalf("status after it: %v", err)
	}

	// The open fails: the next use says so, and a later one opens.
	down := errors.New("no file today")
	st.openFile = func(context.Context) (*duckdb.DB, error) { return nil, down }
	f, err = st.Forget(context.Background(), "ann", "a2")
	if err != nil || f.Rewritten || f.Events != 1 {
		t.Fatalf("forget with a failing open = %+v, %v", f, err)
	}
	if _, err := st.Status(context.Background(), "bob"); !errors.Is(err, down) {
		t.Fatalf("status while the open fails = %v", err)
	}
	if _, err := st.Forget(context.Background(), "ann", "a2"); !errors.Is(err, down) {
		t.Fatalf("forget while the open fails = %v", err)
	}
	st.openFile = openReal
	got, err := st.Status(context.Background(), "bob")
	if err != nil || got.Events != 1 {
		t.Fatalf("status once it opens = %v, %v", got, err)
	}
	put("bob", "b2")
}

// A copy that fails must not stop the rewrites after it.
func TestForgetAfterAFailedCopy(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, Settings{Enabled: true, Path: filepath.Join(t.TempDir(), "h", "history.duckdb"), KeepDays: 30, MaxBytes: DefaultMaxBytes}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	for _, id := range []string{"a1", "a2"} {
		e := &pb.HistoryEvent{Id: id, SessionId: id, Happened: timestamppb.Now(), Kind: "request", Text: "x"}
		if _, err := st.PutBatch(ctx, "ann", &pb.PutHistoryBatchRequest{Events: []*pb.HistoryEvent{e}}); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string) {
		t.Helper()
		if _, err := st.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	// DuckDB cannot copy the rows of a table that refers to itself.
	exec("CREATE TABLE self (n INTEGER PRIMARY KEY, up INTEGER REFERENCES self(n))")
	exec("INSERT INTO self VALUES (1, NULL)")
	exec("INSERT INTO self VALUES (2, 1)")
	if f, err := st.Forget(ctx, "ann", "a1"); err != nil || f.Rewritten {
		t.Fatalf("forget with a copy that fails = %+v, %v", f, err)
	}
	exec("DROP TABLE self")
	if f, err := st.Forget(ctx, "ann", "a2"); err != nil || !f.Rewritten {
		t.Fatalf("the forget after it = %+v, %v", f, err)
	}
}

// Out of memory in the copy, DuckDB gives up the whole database: the store opens its file again
// and goes on. The history's own tables have no index, which is what takes the memory; a table
// with one stands in for it.
func TestForgetAfterACopyOutOfMemory(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, Settings{Enabled: true, Path: filepath.Join(t.TempDir(), "h", "history.duckdb"), KeepDays: 30, MaxBytes: DefaultMaxBytes}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	limits := []string{"32MiB", "40MiB", "48MiB"} // DuckDB gives up at these on Linux
	for i := range len(limits) + 1 {
		id := string(rune('a' + i))
		e := &pb.HistoryEvent{Id: id, SessionId: id, Happened: timestamppb.Now(), Kind: "request", Text: "x"}
		if _, err := st.PutBatch(ctx, "ann", &pb.PutHistoryBatchRequest{Events: []*pb.HistoryEvent{e}}); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string) {
		t.Helper()
		if _, err := st.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE keys (k VARCHAR PRIMARY KEY)")
	exec("INSERT INTO keys SELECT sha256(i::VARCHAR) FROM range(200000) r(i)")
	exec("CHECKPOINT")
	failed := 0
	for i, limit := range limits {
		exec("SET threads = 1")
		exec("SET memory_limit = '" + limit + "'")
		f, err := st.Forget(ctx, "ann", string(rune('a'+i)))
		if err != nil {
			t.Fatalf("%s: forget = %+v, %v", limit, f, err)
		}
		if !f.Rewritten {
			failed++
		}
		if got, err := st.Status(ctx, "ann"); err != nil || got.Events != uint64(len(limits)-i) {
			t.Fatalf("%s: status after it = %v, %v", limit, got, err)
		}
	}
	if failed == 0 {
		t.Error("no copy ran out of memory, so this test shows nothing")
	}
	exec("RESET memory_limit")
	if f, err := st.Forget(ctx, "ann", string(rune('a'+len(limits)))); err != nil || !f.Rewritten {
		t.Fatalf("the forget after it = %+v, %v", f, err)
	}
}
