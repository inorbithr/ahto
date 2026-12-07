package p2p

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
	// The node saves when its log changed, which is seldom; the loop here saves every few
	// milliseconds, far more often than a real node, with a pause as a real one has.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var saveErr atomic.Value
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
			if _, _, err := node.SaveMerged(path); err != nil {
				saveErr.Store(err)
				return
			}
		}
	})
	// The saver is stopped and joined on every way out, so it never logs after the test.
	var once sync.Once
	finish := func() { once.Do(func() { close(stop); wg.Wait() }) }
	defer finish()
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
			finish()
			t.Fatalf("admin write %d: %v", i, err)
		}
	}
	finish()
	if err, _ := saveErr.Load().(error); err != nil {
		t.Fatal(err)
	}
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
