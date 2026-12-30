package monitor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/internal/tick"
)

// Health is what a monitor says about its target, the values of ahto.monitor.v1.Health.
type Health uint8

// The healths.
const (
	Unknown Health = 3
	Up      Health = 1
	Down    Health = 2
)

// mon is a monitor while it runs. The scan reads only nextDue and busy (atomics); the
// state is two integers under the monitor's own mutex, never a shared lock.
type mon struct {
	item     Item
	interval int64 // ns
	ring     *Ring
	nextDue  atomic.Int64 // unix ns
	busy     atomic.Bool
	gone     atomic.Bool
	recErr   atomic.Bool

	mu      sync.Mutex
	health  Health
	misses  int
	lastRun int64 // unix ns, 0 before the first run
	failed  failure
}

// failure is the last failed check of a monitor, in memory only: Replace makes a new mon, so any
// change ends it, and so does a restart.
type failure struct {
	at  time.Time // zero when there is none
	res Result
}

// observe moves the state machine by one result: up after one pass, down after fail_after
// misses in a row.
func (m *mon) observe(ok bool, at int64) (from, to Health) {
	m.mu.Lock()
	from = m.health
	if ok {
		m.misses, m.health = 0, Up
	} else if m.misses++; m.misses >= m.item.FailAfter {
		m.health = Down
	}
	m.lastRun = at
	to = m.health
	m.mu.Unlock()
	return from, to
}

func (m *mon) state() (Health, int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.health, m.lastRun
}

// Runner runs the monitors: one goroutine on tick.Every at a 1 s base walks a slice of
// at most Max monitors comparing an int64, and a fixed pool of workers started once runs
// the due checks. With no monitor nothing is started and no file is made.
type Runner struct {
	dir          string
	prober       Prober
	workers      int
	allowPrivate bool
	base         time.Duration
	now          func() time.Time

	list atomic.Pointer[[]*mon] // copy on write under mu
	mu   sync.Mutex
	work chan *mon
	wg   sync.WaitGroup // checks queued or running, for Drain
	ctx  context.Context
	stop context.CancelFunc
	live sync.WaitGroup // the loop and the workers
	once sync.Once
	fan  fanout // the watchers of WatchMonitors
}

// RunnerOptions configure a Runner. Dir and Prober are required.
type RunnerOptions struct {
	Dir          string
	Prober       Prober
	Workers      int           // 0 means 8
	Max          int           // 0 means 64: the size of the queue
	AllowPrivate bool          // monitors.allow_private
	Base         time.Duration // the tick, 0 means 1 s
	Now          func() time.Time
}

// NewRunner returns a Runner with no monitor. Start gives it its context.
func NewRunner(o RunnerOptions) *Runner {
	r := &Runner{dir: o.Dir, prober: o.Prober, workers: o.Workers, allowPrivate: o.AllowPrivate, base: o.Base, now: o.Now}
	if r.workers <= 0 {
		r.workers = DefaultWorkers
	}
	if r.base <= 0 {
		r.base = time.Second
	}
	if r.now == nil {
		r.now = time.Now
	}
	if o.Max <= 0 {
		o.Max = DefaultMax
	}
	r.work = make(chan *mon, o.Max)
	empty := []*mon{}
	r.list.Store(&empty)
	return r
}

// Start gives the runner the context its goroutines end with and starts the loop when
// there are monitors. Add starts it for the first monitor otherwise.
func (r *Runner) Start(ctx context.Context) {
	r.mu.Lock()
	r.ctx, r.stop = context.WithCancel(ctx)
	n := len(*r.list.Load())
	r.mu.Unlock()
	if n > 0 {
		r.begin()
	}
}

func (r *Runner) begin() {
	r.once.Do(func() {
		for range r.workers {
			r.live.Go(r.worker)
		}
		r.live.Go(func() {
			tick.Every(r.ctx, r.base, func(context.Context) { r.scan(r.now().UnixNano()) })
		})
	})
}

// Close stops the loop and the workers, waits for them and closes every ring.
func (r *Runner) Close() {
	r.mu.Lock()
	stop := r.stop
	r.mu.Unlock()
	if stop != nil {
		stop()
	}
	r.live.Wait()
	for _, m := range *r.list.Load() {
		_ = m.ring.Close()
	}
}

// scan queues every monitor that is due at now (unix ns). It reads no clock and allocates
// nothing: a walk over the slice, an atomic compare for each monitor.
func (r *Runner) scan(now int64) {
	for _, m := range *r.list.Load() {
		if m.item.Paused || now < m.nextDue.Load() || !m.busy.CompareAndSwap(false, true) {
			continue
		}
		m.nextDue.Store(now + m.interval)
		r.wg.Add(1)
		select {
		case r.work <- m:
		default: // the queue holds Max entries and a monitor is queued once: not reached
			m.busy.Store(false)
			r.wg.Done()
		}
	}
}

func (r *Runner) worker() {
	for {
		select {
		case <-r.ctx.Done():
			return
		case m := <-r.work:
			r.run(m)
		}
	}
}

// run checks m once and records the result. The only clock read besides the tick's.
func (r *Runner) run(m *mon) {
	defer r.wg.Done()
	defer m.busy.Store(false)
	if m.gone.Load() {
		return
	}
	res := r.prober.Probe(r.ctx, &m.item, m.item.Private && r.allowPrivate)
	if r.ctx.Err() != nil || m.gone.Load() {
		return
	}
	r.record(m, res, r.now())
}

// ErrBusy says a check of the monitor is running: one at a time for a monitor.
var ErrBusy = errors.New("monitor: a check of this monitor is running")

// Once checks m now, out of its schedule, through the same prober and the same private
// rule as run, and records the result like a scheduled run. It leaves nextDue alone and
// takes the monitor's busy flag, so a scheduled check and this never overlap. It is not
// on the scan path.
func (r *Runner) Once(ctx context.Context, m *mon) (Result, time.Time, error) {
	if !m.busy.CompareAndSwap(false, true) {
		return Result{}, time.Time{}, ErrBusy
	}
	defer m.busy.Store(false)
	res := r.Test(ctx, &m.item)
	if err := ctx.Err(); err != nil || m.gone.Load() {
		return res, time.Time{}, errors.Join(ErrGone, err)
	}
	at := r.now()
	r.keep(m, res, at, SourceRunOnce)
	return res, at, nil
}

// ErrGone says the monitor was removed or changed, or the call ended, before its result was kept.
var ErrGone = errors.New("monitor: the monitor was removed or changed, or the call ended")

// Test checks a monitor once and keeps nothing: the prober and private rule of run.
func (r *Runner) Test(ctx context.Context, it *Item) Result {
	return r.prober.Probe(ctx, it, it.Private && r.allowPrivate)
}

// record keeps the result of a scheduled check.
func (r *Runner) record(m *mon, res Result, at time.Time) { r.keep(m, res, at, SourceScheduled) }

// keep keeps res as a sample, moves the state and tells the watchers. 0 allocations, with
// or without watchers: the event is a value the fan-out copies into each queue.
func (r *Runner) keep(m *mon, res Result, at time.Time, src Source) {
	s := Sample{At: uint32(at.Unix()), LatencyMS: res.LatencyMS, Class: res.Class&0x0f | min(res.StatusClass, 15)<<4}
	if res.OK {
		s.Flags = 1
	}
	m.mu.Lock()
	if m.gone.Load() { // removed or changed: the file is gone or holds another target's checks
		m.mu.Unlock()
		return
	}
	err := m.ring.Record(s)
	if !res.OK {
		m.failed = failure{at, res}
	}
	m.mu.Unlock()
	if err != nil && m.recErr.CompareAndSwap(false, true) {
		log.Warn().Err(err).Msg("monitor: cannot keep a run in the history file")
	}
	from, to := m.observe(res.OK, at.UnixNano())
	if !r.fan.watched() {
		return
	}
	// The gone check and the emits are one step under m.mu, and Remove sets gone under the
	// same lock before it emits removed: no run or change follows a removed event.
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gone.Load() {
		return
	}
	r.fan.emit(event{kind: evRun, m: m, run: s, at: at, src: src})
	if from != to {
		r.fan.emit(event{kind: evChanged, m: m})
	}
}

// Drain waits until every queued check has finished. For tests.
func (r *Runner) Drain() { r.wg.Wait() }

var errFull = errors.New("monitor: no room for another monitor")

// Add starts a monitor already normalized and valid. Its first run comes within one
// interval, offset by a hash of its id so monitors never all fire in one second.
func (r *Runner) Add(it Item) error {
	m, err := r.open(it)
	if err != nil {
		return err
	}
	r.mu.Lock()
	old := *r.list.Load()
	if len(old) >= cap(r.work) {
		r.mu.Unlock()
		_ = m.ring.Close()
		return errFull
	}
	m.nextDue.Store(r.now().UnixNano() + offset(it.ID, m.interval))
	next := append(append(make([]*mon, 0, len(old)+1), old...), m)
	r.list.Store(&next)
	started := r.ctx != nil
	r.mu.Unlock()
	r.fan.emit(event{kind: evAdded, m: m})
	if started {
		r.begin()
	}
	return nil
}

// open makes the monitor and its ring, and replays the newest samples through the state
// machine so the health survives a restart.
func (r *Runner) open(it Item) (*mon, error) {
	m := &mon{item: it, interval: int64(it.IntervalSecs) * int64(time.Second), health: Unknown}
	ring, err := OpenRing(r.path(it.ID), it.room(), it.targetHash())
	if err != nil {
		return nil, err
	}
	m.ring = ring
	if ss, err := ring.Samples(nil); err == nil {
		for _, s := range ss[max(0, len(ss)-min(MaxFailAfter, ring.Telling())):] {
			m.observe(s.OK(), int64(s.At)*int64(time.Second))
		}
	}
	return m, nil
}

func (r *Runner) path(id string) string { return filepath.Join(r.dir, id+".ring") }

// offset is a hash of id modulo the interval, in ns.
func offset(id string, interval int64) int64 {
	return int64(fnv32(id)) % interval
}

func fnv32(s string) uint32 {
	h := uint32(2166136261)
	for i := range len(s) {
		h = (h ^ uint32(s[i])) * 16777619
	}
	return h
}

// Remove stops the monitor and deletes its history file by exact path. It reports whether
// the monitor was there.
func (r *Runner) Remove(id string) bool {
	r.mu.Lock()
	old := *r.list.Load()
	var gone *mon
	next := make([]*mon, 0, len(old))
	for _, m := range old {
		if m.item.ID == id {
			gone = m
		} else {
			next = append(next, m)
		}
	}
	if gone == nil {
		r.mu.Unlock()
		return false
	}
	gone.mu.Lock()
	gone.gone.Store(true)
	gone.mu.Unlock()
	r.list.Store(&next)
	r.mu.Unlock()
	r.fan.emit(event{kind: evRemoved, m: gone})
	_ = gone.ring.Close()
	if err := os.Remove(r.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Warn().Err(err).Msg("monitor: cannot delete a history file")
	}
	return true
}

// Replace puts it, already normalized and valid, in the place of the monitor with its id. The
// history goes on in the same file; with another target it starts anew, because the old
// answers came from somewhere else. When what passes is another, the health is unknown, also after
// a restart. A check that runs meanwhile is not kept. It reports whether the monitor was there.
func (r *Runner) Replace(it Item) bool {
	r.mu.Lock()
	next := slices.Clone(*r.list.Load())
	i := slices.IndexFunc(next, func(m *mon) bool { return m.item.ID == it.ID })
	if i < 0 {
		r.mu.Unlock()
		return false
	}
	old := next[i]
	m := &mon{item: it, interval: int64(it.IntervalSecs) * int64(time.Second), ring: old.ring}
	old.mu.Lock()
	old.gone.Store(true) // from here on nothing of the old one is written
	m.health, m.misses, m.lastRun = old.health, old.misses, old.lastRun
	old.mu.Unlock()
	again := !it.judgesAs(&old.item)
	var err error
	if again {
		m.health, m.misses = Unknown, 0
		err = m.ring.Mark()
	}
	if it.Target != old.item.Target {
		m.lastRun = 0
		err = m.ring.Reset(it.targetHash())
	}
	if err != nil {
		log.Warn().Err(err).Msg("monitor: cannot write to a history file that a monitor was changed: it still counts the checks before")
	}
	if err := m.ring.Grow(it.room()); err != nil {
		log.Warn().Err(err).Msg("monitor: cannot give a history file more room: it holds fewer days")
	}
	if again || old.item.Paused || m.interval != old.interval {
		m.nextDue.Store(r.now().UnixNano() + offset(it.ID, m.interval))
	} else {
		m.nextDue.Store(old.nextDue.Load())
	}
	next[i] = m
	r.list.Store(&next)
	r.mu.Unlock()
	r.fan.emit(event{kind: evChanged, m: m})
	return true
}

// Monitors is the monitors in the order they were added.
func (r *Runner) Monitors() []*mon { return *r.list.Load() }

// Find is the monitor with this id or name.
func (r *Runner) Find(idOrName string) *mon {
	ms := *r.list.Load()
	for _, m := range ms {
		if m.item.ID == idOrName {
			return m
		}
	}
	for _, m := range ms {
		if m.item.Name == idOrName {
			return m
		}
	}
	return nil
}

// Next is when m runs next.
func (m *mon) Next() time.Time { return time.Unix(0, m.nextDue.Load()) }
