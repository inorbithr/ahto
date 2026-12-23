// Package restartlog keeps a small record of how `ahto serve` started and stopped, so a
// restart loop (the kernel killing the process, a crash, a supervisor starting it again)
// shows in the log, in GetInfo and in `ahto serve --status` instead of only as a process
// that is always a few seconds old.
//
// The record is one JSON file in the data folder, replaced whole through a temporary file
// and a rename. It holds at most MaxStarts start times, the last time the process was seen
// alive and what its cgroup said then; a clean stop empties it. So it cannot grow.
package restartlog

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/internal/redact"
	"github.com/inorbithr/ahto/src/internal/sysmem"
	"github.com/inorbithr/ahto/src/perf"
	"github.com/inorbithr/ahto/src/safego"
	"github.com/rs/zerolog"
)

const (
	// File is the record's name in the data folder.
	File = "serve-starts.json"
	// MaxStarts bounds the start times kept.
	MaxStarts = 16
	// DefaultStarts and DefaultWindow say what a loop is: a start that follows this many
	// starts within the window, with no clean stop between them.
	DefaultStarts = 3
	DefaultWindow = 10 * time.Minute
	// Beat is how often a running process says it is alive. A run that ends without a clean
	// stop is known to have lived until its last beat.
	Beat = 3 * time.Second
)

// record is the file. Times are RFC 3339 in UTC.
type record struct {
	// Starts are the starts since the last clean stop, oldest first.
	Starts []time.Time `json:"starts"`
	// Alive is the last time the running process wrote the record.
	Alive time.Time `json:"alive"`
	// Clean is true after a clean stop.
	Clean bool `json:"clean"`
	// Cgroup facts at the last write: memory.current, the limit and the oom_kill count.
	MemCurrent uint64 `json:"mem_current,omitempty"`
	MemLimit   uint64 `json:"mem_limit,omitempty"`
	OOMKill    uint64 `json:"oom_kill,omitempty"`
	// MachineOOMKill is the kernel's count for the whole machine in the boot named Boot.
	MachineOOMKill uint64 `json:"machine_oom_kill,omitempty"`
	Boot           string `json:"boot,omitempty"`
	// Listen is the address the running gateway listens on, for a client command run beside
	// it that was given no --listen. A clean stop clears it.
	Listen string `json:"listen,omitempty"`
	// PID is the process that wrote the record.
	PID int `json:"pid,omitempty"`
}

// Options are what Begin needs. The zero value gives the defaults, the real clock and the
// process's own cgroup.
type Options struct {
	// Starts and Window say what a loop is; zero means the defaults.
	Starts int
	Window time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Cgroup reads the own cgroup; nil means sysmem.OwnCgroup.
	Cgroup func() sysmem.Cgroup
	// Linux says the process may have a container limit to name; false (macOS) leaves the
	// "no container limit" advice out.
	Linux bool
	// Listen is the address this gateway listens on, kept in the record while it runs.
	Listen string
}

// Report is what the record said at this start.
type Report struct {
	// Recent is how many starts within the window had no clean stop, not counting this one.
	Recent int
	// LastUnclean is when the last unclean run was last seen alive; zero after a clean stop.
	LastUnclean time.Time
	// Lived is how long that run lived.
	Lived time.Duration
	// Loop is whether Recent reached the threshold; Starts and Window are the threshold.
	Loop    bool
	Starts  int
	Window  time.Duration
	Cgroup  sysmem.Cgroup // the own cgroup now
	Last    sysmem.Cgroup // what the last run's record said of it (Limit, Current, OOMKill)
	OOMRose bool          // oom_kill is higher than the last run saw
	Linux   bool
}

// Unclean is whether the last run ended with no clean stop.
func (r Report) Unclean() bool { return !r.LastUnclean.IsZero() }

// LastUncleanText is LastUnclean as RFC 3339, "" when there is none.
func (r Report) LastUncleanText() string {
	if r.LastUnclean.IsZero() {
		return ""
	}
	return r.LastUnclean.UTC().Format(time.RFC3339)
}

// Run is a running process's record.
type Run struct {
	path string
	opts Options

	mu   sync.Mutex
	rec  record
	done chan struct{}
	wg   sync.WaitGroup
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o Options) cgroup() sysmem.Cgroup {
	if o.Cgroup != nil {
		return o.Cgroup()
	}
	return sysmem.OwnCgroup()
}

// Read is what the record at path says now, for a program that only looks (`serve
// --status`): the recent unclean starts and the last unclean stop. Missing is all zero.
func Read(path string, o Options) Report {
	return report(load(path), o.now(), o, sysmem.Cgroup{})
}

// StaleAfter is how old the last beat may be before the record is not trusted as a running
// gateway's: several beats.
const StaleAfter = 10 * time.Second

// RecordedListen is the address of the running gateway that wrote the record at path, ""
// when there is none: it stopped cleanly, its last beat is older than StaleAfter, or alive
// says its process no longer exists (nil skips that check). A killed gateway therefore does
// not shadow another one on the default address.
func RecordedListen(path string, now time.Time, alive func(pid int) bool) string {
	r := load(path)
	if r.Clean || r.Listen == "" || now.Sub(r.Alive) > StaleAfter {
		return ""
	}
	if alive != nil && r.PID > 0 && !alive(r.PID) {
		return ""
	}
	return r.Listen
}

func load(path string) (r record) {
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &r) != nil {
		return record{}
	}
	return r
}

func report(rec record, now time.Time, o Options, cg sysmem.Cgroup) Report {
	if o.Starts <= 0 {
		o.Starts = DefaultStarts
	}
	if o.Window <= 0 {
		o.Window = DefaultWindow
	}
	rep := Report{Starts: o.Starts, Window: o.Window, Cgroup: cg, Linux: o.Linux,
		Last: sysmem.Cgroup{Limit: rec.MemLimit, Current: rec.MemCurrent, OOMKill: rec.OOMKill, MachineOOMKill: rec.MachineOOMKill, Boot: rec.Boot}}
	if rec.Clean || len(rec.Starts) == 0 {
		return rep
	}
	for _, s := range rec.Starts {
		if now.Sub(s) <= o.Window {
			rep.Recent++
		}
	}
	rep.LastUnclean = rec.Alive
	if last := rec.Starts[len(rec.Starts)-1]; rec.Alive.After(last) {
		rep.Lived = rec.Alive.Sub(last)
	}
	rep.Loop = rep.Recent >= o.Starts
	rep.OOMRose = cg.OOMKill > rec.OOMKill
	return rep
}

// Begin reads the record at path, notes this start in it and returns what it said. A
// failure to write is returned with a usable Run (it then records nothing) and Report.
func Begin(path string, o Options) (*Run, Report, error) {
	now, cg := o.now().UTC(), o.cgroup()
	prev := load(path)
	rep := report(prev, now, o, cg)
	r := &Run{path: path, opts: o, done: make(chan struct{})}
	if !prev.Clean {
		r.rec.Starts = append(r.rec.Starts, prev.Starts...)
	}
	r.rec.Starts = append(r.rec.Starts, now)
	if n := len(r.rec.Starts) - MaxStarts; n > 0 {
		r.rec.Starts = r.rec.Starts[n:]
	}
	r.rec.Alive = now
	r.rec.Listen, r.rec.PID = o.Listen, os.Getpid()
	r.note(cg)
	return r, rep, r.write()
}

func (r *Run) note(cg sysmem.Cgroup) {
	r.rec.MemCurrent, r.rec.MemLimit, r.rec.OOMKill = cg.Current, cg.Limit, cg.OOMKill
	r.rec.MachineOOMKill, r.rec.Boot = cg.MachineOOMKill, cg.Boot
}

func (r *Run) write() error {
	b, err := json.Marshal(r.rec)
	if err != nil {
		return err
	}
	return atomicfile.Write(r.path, append(b, '\n'))
}

// Beat says every Beat that the process is alive and what its cgroup holds, until Stop.
func (r *Run) Beat() {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		t := time.NewTicker(Beat)
		defer t.Stop()
		for {
			select {
			case <-r.done:
				return
			case <-t.C:
				r.mu.Lock()
				r.rec.Alive = r.opts.now().UTC()
				r.note(r.opts.cgroup())
				_ = r.write()
				r.mu.Unlock()
			}
		}
	}()
}

// Abandon ends the beat and leaves the record as a killed process would: no clean stop.
// A test uses it for the kill; serve uses it when it returns with no signal (issue 1334).
func (r *Run) Abandon() {
	close(r.done)
	r.wg.Wait()
}

// Stop ends the beat and records a clean stop, which resets the count. Call it only when
// the process ends by its own choice (a signal, a stdin that closed), not on a failure.
func (r *Run) Stop() error {
	close(r.done)
	r.wg.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rec = record{Clean: true, Alive: r.opts.now().UTC()}
	return r.write()
}

// machineKills is how many programs the kernel killed for memory on the whole machine since
// the last run's record, and whether that is known: both counts were read, in one boot.
func (r Report) machineKills() (n uint64, known bool) {
	if r.Cgroup.Boot == "" || r.Cgroup.Boot != r.Last.Boot || r.Cgroup.MachineOOMKill < r.Last.MachineOOMKill {
		return 0, false
	}
	return r.Cgroup.MachineOOMKill - r.Last.MachineOOMKill, true
}

// Cause is the likely cause of the unclean end of the last run, from what the record kept
// of its cgroup and of the machine: an out-of-memory kill the kernel counted, a run last seen
// at its memory limit, a machine that ran out of memory or was started again, no container
// limit at all, or, when none of those shows, the plain fact that nothing in the record
// explains it. Only the machine's count can rule memory out: the cgroup of a container is
// made anew at every restart, so its own count starts at 0 again (issue 1334).
func (r Report) Cause() string {
	kills, known := r.machineKills()
	switch {
	case r.OOMRose:
		return fmt.Sprintf("the cgroup counted %d out-of-memory kills (it was %d), the container's memory limit is %s: raise --memory or lower lake.limits.query_memory (AHTO_LAKE_LIMITS_QUERY_MEMORY), lake.limits.search_memory (AHTO_LAKE_LIMITS_SEARCH_MEMORY) and GOMEMLIMIT",
			r.Cgroup.OOMKill, r.Last.OOMKill, perf.ByteSize(r.Cgroup.Limit))
	case r.Cgroup.Limit > 0 && r.Last.Limit > 0 && r.Last.Current*10 >= r.Last.Limit*9 && (!known || kills > 0):
		return fmt.Sprintf("the last run held %s of its %s memory limit when it was last seen, so the kernel most likely killed it for memory: raise --memory or lower lake.limits.query_memory (AHTO_LAKE_LIMITS_QUERY_MEMORY), lake.limits.search_memory (AHTO_LAKE_LIMITS_SEARCH_MEMORY) and GOMEMLIMIT",
			perf.ByteSize(r.Last.Current), perf.ByteSize(r.Last.Limit))
	case kills > 0:
		return fmt.Sprintf("the kernel killed programs for memory (%d of them) on this machine since the last run was last seen, which then held %s: most likely the whole machine ran out of memory and this process was one of them. Give the machine more memory, run less beside it, or lower lake.limits.query_memory (AHTO_LAKE_LIMITS_QUERY_MEMORY) and lake.limits.search_memory (AHTO_LAKE_LIMITS_SEARCH_MEMORY)",
			kills, perf.ByteSize(r.Last.Current))
	case known:
		return fmt.Sprintf("the kernel killed no program for memory on this machine since the last run was last seen, which then held %s: it ended without a signal or a log line the process could write (SIGKILL from outside, a runtime stop, or a fatal runtime error such as a stack overflow, a concurrent map access or an exhausted heap)",
			perf.ByteSize(r.Last.Current))
	case r.Cgroup.Boot != "" && r.Last.Boot != "" && r.Cgroup.Boot != r.Last.Boot:
		return fmt.Sprintf("the machine was started again since the last run was last seen, which then held %s: a restart of the machine ends every program on it", perf.ByteSize(r.Last.Current))
	case r.Cgroup.Limit == 0 && r.Linux:
		return "this process has no container memory limit, so a memory kill is the whole machine's: set --memory on the container and lake.limits.query_memory (AHTO_LAKE_LIMITS_QUERY_MEMORY), lake.limits.search_memory (AHTO_LAKE_LIMITS_SEARCH_MEMORY) and GOMEMLIMIT"
	}
	return fmt.Sprintf("the cause is not known: the last run held %s when it was last seen, and the count of out-of-memory kills starts again with a new container, so it does not rule memory out. It ended without a signal or a log line the process could write (SIGKILL from outside, a host or runtime stop, or a fatal runtime error; read the container's exit code with docker inspect before the next restart)",
		perf.ByteSize(r.Last.Current))
}

// Message is the one line to log at ERR when the report is a loop: how often, how long the
// last run lived and the likely cause.
func (r Report) Message() string {
	return fmt.Sprintf("startup: restarted %d times in %d minutes without a clean stop; last run lived %d s; %s",
		r.Recent+1, int(r.Window.Minutes()), int(r.Lived.Seconds()), r.Cause())
}

// PanicText is a panic value as a log-safe text: printed, masked of secrets and URL
// passwords (internal/redact) and cut to 512 bytes.
func PanicText(v any) string { return redact.Text(fmt.Sprint(v), 512) }

// LogPanic is safego.LogPanic, the one place that builds the line for a panic that ends the
// process; importing restartlog is what installs PanicText as its redactor (init below).
func LogPanic(l zerolog.Logger, msg string, v any, fields func(*zerolog.Event)) {
	safego.LogPanic(l, msg, v, fields)
}

func init() { safego.SetText(PanicText) }
