package p2p

import (
	"path/filepath"
	"sync"
	"testing"
)

// TestLogFileWritersLoseNothing: the node's save and an admin write race on one log file.
// Each admin write reads the file, adds an entry and writes it back (as signEntry does); the
// node saves in a loop (as saveLog does). Without the shared lock the node's rename of
// its older copy drops an admin entry (issue 1081); with it every entry is in the file.
func TestLogFileWritersLoseNothing(t *testing.T) {
	key, ca, genesis := testMeshCA(t)
	path := filepath.Join(t.TempDir(), "acme.members")
	if err := genesis.Save(path); err != nil {
		t.Fatal(err)
	}
	node, err := LoadLog(path, "acme", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	const admins = 40
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, _, err := node.SaveMerged(path); err != nil {
				t.Error(err)
				return
			}
		}
	})
	for i := range admins {
		id := randomID(t)
		err := WithLogLock(path, func() error {
			l, err := LoadLog(path, "acme", nil, "")
			if err != nil {
				return err
			}
			if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: id.String(), Name: "m"}); err != nil {
				return err
			}
			return l.Save(path)
		})
		if err != nil {
			t.Fatalf("admin write %d: %v", i, err)
		}
	}
	close(stop)
	wg.Wait()
	if _, _, err := node.SaveMerged(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadLog(path, "acme", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := uint64(admins + 1); got.Len() != want || node.Len() != want {
		t.Errorf("file holds %d entries, node %d, want %d (ca %s)", got.Len(), node.Len(), want, ca[:6])
	}
}
