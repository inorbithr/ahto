package task

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// The node's id changes while tasks and artifacts are written: networking goes on and off
// under a running gateway. Every author's ops are numbered 1 to n with no gap and no number
// twice, signed by that author or not at all, each scoped op names the one before it in its
// chain, and a restart with the same options goes on from the same place.
func TestIdentityChangesWhileTheStoreIsWritten(t *testing.T) {
	t.Parallel()
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "tasks.duckdb")
	signAs := func(id string) func([]byte) ([]byte, error) {
		return func(b []byte) ([]byte, error) { return append([]byte(id+":"), b...), nil }
	}
	st, err := Open(ctx, Settings{Path: path}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	local := st.PeerID()
	project := add(t, st, "", "project").GetId()
	art := NewServer(st, nil).Artifacts()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				switch i {
				case 0: // a write that is refused gives its number back
					_, _ = st.AddTask(ctx, &taskv1.AddTaskRequest{ParentId: "none", Title: "refused"})
				case 1:
					if _, err := st.AddTask(ctx, &taskv1.AddTaskRequest{ParentId: project, Title: "t"}); err != nil {
						t.Error(err)
						return
					}
				default:
					if _, err := art.CreateArtifact(ctx, &artifactv1.CreateArtifactRequest{Project: project, Title: "a", Kind: "picture", Private: i == 3}); err != nil {
						t.Error(err)
						return
					}
				}
				_ = st.PeerID()
			}
		})
	}
	ids := []string{"peer-a", "", "peer-b", "peer-a", ""}
	for range 6 {
		for _, id := range ids {
			var sign func([]byte) ([]byte, error)
			if id != "" {
				sign = signAs(id)
			}
			if err := st.SetIdentity(ctx, id, sign); err != nil {
				t.Fatal(err)
			}
			for range 2 { // at least these are written as id
				add(t, st, project, "as "+id)
			}
		}
	}
	close(stop)
	wg.Wait()
	if st.PeerID() != local {
		t.Fatalf("off gives %s, not the store's own id %s", st.PeerID(), local)
	}

	rows, err := st.db.QueryContext(ctx, `SELECT op_id, peer_id, seq, scope, network, COALESCE(prev_hash, ''), sig FROM task_ops ORDER BY peer_id, seq`)
	if err != nil {
		t.Fatal(err)
	}
	last, heads := map[string]int64{}, map[[2]string]string{}
	for rows.Next() {
		var id, peer, scope, network, prev string
		var seq int64
		var sig []byte
		if err := rows.Scan(&id, &peer, &seq, &scope, &network, &prev, &sig); err != nil {
			t.Fatal(err)
		}
		if seq != last[peer]+1 {
			t.Fatalf("%s: op %d follows %d", peer, seq, last[peer])
		}
		last[peer] = seq
		want := ""
		if peer != local {
			want = peer + ":" + id
		}
		if string(sig) != want {
			t.Fatalf("%s op %d is signed %q", peer, seq, sig)
		}
		if scope != "" {
			chain := [2]string{peer, network}
			if prev != heads[chain] {
				t.Fatalf("%s op %d follows %q in its chain, want %q", peer, seq, prev, heads[chain])
			}
			heads[chain] = id
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	if len(last) != 3 {
		t.Fatalf("authors = %v", last)
	}

	// Live and after a restart, each identity goes on from the same place.
	for _, id := range []string{"peer-a", "peer-b", ""} {
		if err := st.SetIdentity(ctx, id, nil); err != nil {
			t.Fatal(err)
		}
		live := [4]any{st.peer, st.seq, st.heads[0], st.heads[1]}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if st, err = Open(ctx, Settings{Path: path}, Options{PeerID: id}); err != nil {
			t.Fatal(err)
		}
		if again := [4]any{st.peer, st.seq, st.heads[0], st.heads[1]}; again != live || st.seq != last[st.peer] {
			t.Fatalf("live %v, after a restart %v, log %d", live, again, last[st.peer])
		}
	}
	// A change that fails changes nothing.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := st.SetIdentity(gone, "peer-a", signAs("peer-a")); err == nil || st.peer != local || st.sign != nil {
		t.Fatalf("a failed change: %v, now %s", err, st.peer)
	}
	if err := st.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
		t.Fatal(err)
	}
}
