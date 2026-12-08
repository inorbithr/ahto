package git

import (
	"context"
	"sync"
)

// DefaultMaxFetches is how many `git fetch` children one process runs at once when the
// settings do not say. A fetch of a big repository holds 1.3 to 1.7 GB resident, so eight
// at a gateway start cost more than the gateway itself (#1209).
const DefaultMaxFetches = 2

// fetchGate is the one limit on concurrent fetches in the process, shared by every Runner:
// the syncer, a crawl from the command line and an agent dispatch all take a slot.
var fetchGate = gate{limit: DefaultMaxFetches, wake: make(chan struct{})}

// gate is a counting limit whose size can change and whose wait ends with a context.
type gate struct {
	mu    sync.Mutex
	limit int
	n     int
	wake  chan struct{} // closed, and replaced, when a slot frees or the limit changes
}

// setLimit sets the number of slots; zero or less means DefaultMaxFetches.
func (g *gate) setLimit(n int) {
	if n <= 0 {
		n = DefaultMaxFetches
	}
	g.mu.Lock()
	g.limit = n
	g.signal()
	g.mu.Unlock()
}

func (g *gate) signal() {
	close(g.wake)
	g.wake = make(chan struct{})
}

// acquire waits for a slot; the returned func gives it back. It fails when ctx ends first.
func (g *gate) acquire(ctx context.Context) (func(), error) {
	for {
		g.mu.Lock()
		if g.n < g.limit {
			g.n++
			g.mu.Unlock()
			return g.release, nil
		}
		w := g.wake
		g.mu.Unlock()
		select {
		case <-w:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (g *gate) release() {
	g.mu.Lock()
	g.n--
	g.signal()
	g.mu.Unlock()
}
