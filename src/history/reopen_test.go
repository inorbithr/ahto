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
