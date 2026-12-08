package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A fake git that records how many fetches overlap: it makes a marker folder, counts the
// markers, sleeps and removes its own.
const countingGit = `#!/bin/sh
d="%s"
mkdir "$d/run.$$"
ls "$d" | grep -c '^run\.' >> "$d/seen"
sleep 0.2
rmdir "$d/run.$$"
`

// Eight fetches started together run two at a time (the default), and one at a time when
// max_fetches is 1: the gate is what bounds the git children at a gateway start (#1209).
func TestFetchRunsAtMostMaxFetchesAtOnce(t *testing.T) {
	for _, tc := range []struct{ set, want int }{{0, DefaultMaxFetches}, {1, 1}, {3, 3}} {
		t.Run(strconv.Itoa(tc.want), func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "git")
			if err := os.WriteFile(bin, []byte(fmt.Sprintf(countingGit, dir)), 0o755); err != nil {
				t.Fatal(err)
			}
			var s Settings
			s.SetDefaults()
			s.Binary, s.MaxFetches = bin, tc.set
			r, err := NewRunner(s, Target{Scheme: "file"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { fetchGate.setLimit(DefaultMaxFetches) })
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					if err := r.Fetch(t.Context(), t.TempDir(), "x", []string{"+a:b"}, 1); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			raw, err := os.ReadFile(filepath.Join(dir, "seen"))
			if err != nil {
				t.Fatal(err)
			}
			peak, n := 0, 0
			for _, f := range strings.Fields(string(raw)) {
				v, _ := strconv.Atoi(f)
				peak, n = max(peak, v), n+1
			}
			if n != 8 || peak != tc.want {
				t.Fatalf("%d fetches ran, at most %d at once; want 8 and %d", n, peak, tc.want)
			}
		})
	}
}

// A fetch that waits for a slot gives up when its context ends.
func TestFetchWaitEndsWithContext(t *testing.T) {
	var g gate
	g.limit, g.wake = 1, make(chan struct{})
	rel, err := g.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := g.acquire(ctx); err == nil {
		t.Fatal("a second acquire got a slot of a full gate")
	}
}
