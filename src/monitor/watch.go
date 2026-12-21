package monitor

import (
	"sync"
	"sync/atomic"
	"time"
)

// Source says where a recorded run came from.
type Source uint8

// The sources of a run a watcher is sent. A TestMonitor check is neither: it keeps nothing.
const (
	SourceScheduled Source = 1
	SourceRunOnce   Source = 2
)

type eventKind uint8

const (
	evRun eventKind = iota + 1
	evAdded
	evChanged
	evRemoved
)

// event is what the runner tells its watchers. It holds the monitor, not a copy of its
// state: the service reads the state when it sends, so a watcher always sees the newest.
type event struct {
	kind eventKind
	m    *mon
	res  Result    // evRun
	at   time.Time // evRun
	src  Source    // evRun
}

// WatchQueue is how many events a watcher may be behind before it is cut.
const WatchQueue = 256

// watcher is one WatchMonitors stream's queue. id is the monitor it follows, empty for all.
type watcher struct {
	id   string
	ch   chan event
	cut  chan struct{} // closed when the queue was full
	once sync.Once
}

// fanout hands each event to every watcher. The list is copy on write behind an atomic
// pointer, so emit with no watcher is one load and a length check; emit never waits: a full
// queue cuts its watcher, it does not slow the scheduler.
type fanout struct {
	mu   sync.Mutex
	list atomic.Pointer[[]*watcher]
}

// watched reports whether any watcher is registered: one atomic load.
func (f *fanout) watched() bool {
	ws := f.list.Load()
	return ws != nil && len(*ws) > 0
}

func (f *fanout) emit(e event) {
	ws := f.list.Load()
	if ws == nil {
		return
	}
	for _, w := range *ws {
		if w.id != "" && w.id != e.m.item.ID {
			continue
		}
		select {
		case w.ch <- e:
		default:
			w.once.Do(func() { close(w.cut) })
		}
	}
}

func (f *fanout) add(w *watcher) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var old []*watcher
	if p := f.list.Load(); p != nil {
		old = *p
	}
	next := append(append(make([]*watcher, 0, len(old)+1), old...), w)
	f.list.Store(&next)
}

func (f *fanout) remove(w *watcher) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var next []*watcher
	if p := f.list.Load(); p != nil {
		for _, x := range *p {
			if x != w {
				next = append(next, x)
			}
		}
	}
	f.list.Store(&next)
}

// Watch registers a watcher of the monitor id (all when empty) and returns it with its
// stop. Register before reading the state to send first, so nothing between is missed.
func (r *Runner) watch(id string) (*watcher, func()) {
	w := &watcher{id: id, ch: make(chan event, WatchQueue), cut: make(chan struct{})}
	r.fan.add(w)
	return w, func() { r.fan.remove(w) }
}
