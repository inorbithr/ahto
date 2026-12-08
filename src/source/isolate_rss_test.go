//go:build unix

package source

import (
	"sync/atomic"
	"testing"
	"time"
)

// touch returns n bytes that are resident.
func touch(n int) []byte {
	b := make([]byte, n)
	for i := 0; i < n; i += 4096 {
		b[i] = 1
	}
	return b
}

// The memory cap of a worker limits what a statement adds, not what the worker started
// with: a worker that starts above the cap still answers a tiny statement, and one that
// grows past the cap is still stopped.
func TestCapWatchCountsGrowthOverBaseline(t *testing.T) {
	const capBytes = 100 << 20
	start := touch(300 << 20) // the baseline is three times the cap
	var fired atomic.Int32
	w := newCapWatch(0, func(string) { fired.Add(1) })
	w.begin(caps{RSS: capBytes}, 0)
	time.Sleep(500 * time.Millisecond)
	if n := fired.Load(); n != 0 {
		t.Fatalf("a tiny statement on a worker that started above the cap was stopped (%d)", n)
	}
	grew := touch(250 << 20)
	deadline := time.Now().Add(5 * time.Second)
	for fired.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if fired.Load() == 0 {
		t.Error("a statement that grew past the cap was not stopped")
	}
	if len(start)+len(grew) == 0 {
		t.Fatal("unreachable")
	}
}
