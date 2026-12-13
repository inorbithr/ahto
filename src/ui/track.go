package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/internal/tick"
	"github.com/inorbithr/ahto/src/perf"
)

// redrawEvery is how often the live line moves, so the spinner turns and the time runs
// while a phase reports nothing (a remote that is still counting its objects).
const redrawEvery = 120 * time.Millisecond

// Tracker shows a run's Events: in Fancy mode one live line per phase, with a spinner, or
// a bar once the phase has a total, left as a line with its mark and time when the phase
// ends; in Plain mode a line when a phase starts and ends and, at most every LogEvery,
// between; in JSON mode the event lines.
type Tracker struct {
	// Intro opens a scope in Fancy mode: "crawling" gives the step "crawling <scope>".
	Intro string
	// LogEvery is how often Plain says a phase is still moving. 0 says it at every report.
	LogEvery time.Duration
	// Log, when set, takes the Plain lines in place of the writer (kind is start, progress or
	// end), so a service log keeps its fields.
	Log func(e Event, took time.Duration, kind string)

	r      *Renderer
	mu     sync.Mutex
	scope  string
	phase  string
	since  time.Time
	logged time.Time
	last   Event
	frame  int
	stop   chan struct{}
	done   chan struct{}
	once   sync.Once
}

// Track starts a Tracker on r. Close it when the run ends.
func (r *Renderer) Track() *Tracker {
	t := &Tracker{r: r, LogEvery: time.Minute}
	if r.mode == Fancy {
		t.stop, t.done = make(chan struct{}), make(chan struct{})
		go func() {
			defer close(t.done)
			tick.Until(context.Background(), redrawEvery, t.stop, func(context.Context) bool {
				t.mu.Lock()
				t.draw()
				t.mu.Unlock()
				return true
			})
		}()
	}
	return t
}

// Report takes one event. A new scope or phase ends the one before as ok.
func (t *Tracker) Report(e Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e.Event, e.V = "progress", 1
	if e.Scope != "" && e.Scope != t.scope {
		t.end("ok")
		t.scope = e.Scope
		if t.r.mode == Fancy {
			t.r.Step(strings.TrimSpace(t.Intro + " " + e.Scope))
		}
	}
	now := t.r.now()
	if e.Phase != t.phase {
		t.end("ok")
		t.phase, t.since, t.logged = e.Phase, now, now
		t.say(e, 0, "start")
	} else if now.Sub(t.logged) >= t.LogEvery {
		t.logged = now
		t.say(e, now.Sub(t.since), "progress")
	}
	t.last = e
	if t.r.mode == JSON {
		b, _ := json.Marshal(e)
		t.r.Println(string(b))
	}
	t.draw()
}

// Close ends the last phase as ok and stops the redraw. A second call does nothing.
func (t *Tracker) Close() { t.CloseWith("ok") }

// CloseWith is Close with the status of the last phase: ok, warn or fail.
func (t *Tracker) CloseWith(status string) {
	t.once.Do(func() {
		if t.stop != nil {
			close(t.stop)
			<-t.done
		}
	})
	t.mu.Lock()
	defer t.mu.Unlock()
	t.end(status)
	t.scope = ""
}

// end ends the current phase with its mark and time.
func (t *Tracker) end(status string) {
	if t.phase == "" {
		return
	}
	took := t.r.now().Sub(t.since)
	switch t.r.mode {
	case Fancy:
		t.r.Status("")
		t.r.Println(t.r.render([]seg{
			{Text, "  "}, {roleOf(status), t.r.mark(status)}, {Text, " "}, {Accent, fmt.Sprintf("%-8s", t.phase)},
			{Muted, fmt.Sprintf(" %7s  ", Duration(took))}, {Text, counts(t.last)},
		}))
	case JSON:
		b, _ := json.Marshal(phaseEnd{Event: "phase_end", V: 1, Scope: t.scope, Phase: t.phase, Status: status, TookMS: took.Milliseconds()})
		t.r.Println(string(b))
	default:
		kind := "end"
		if status != "ok" {
			kind += " " + status
		}
		t.say(t.last, took, kind)
	}
	t.phase = ""
}

// say writes a Plain line, or hands it to Log.
func (t *Tracker) say(e Event, took time.Duration, kind string) {
	if t.r.mode != Plain {
		return
	}
	e.Scope = t.scope
	if t.Log != nil {
		t.Log(e, took, kind)
		return
	}
	line := e.Phase
	switch kind {
	case "start":
		if e.Detail != "" {
			line += ": " + e.Detail
		}
	case "progress":
		line += " " + Duration(took) + " " + counts(e)
	default: // end, end warn, end fail
		status := "ok"
		if f := strings.Fields(kind); len(f) > 1 {
			status = f[1]
		}
		line += " " + status + " " + Duration(took) + " " + counts(e)
	}
	t.r.Println(strings.TrimSpace(line))
}

// draw redraws the live line of the current phase.
func (t *Tracker) draw() {
	if t.r.mode != Fancy || t.phase == "" {
		return
	}
	e := t.last
	segs := []seg{{Text, "  "}, {Accent, t.r.spinner(t.frame)}, {Text, " "}, {Accent, fmt.Sprintf("%-8s", t.phase)},
		{Muted, fmt.Sprintf(" %7s  ", Duration(t.r.now().Sub(t.since)))}}
	t.frame++
	switch {
	case e.Total > 0 && e.Unit == UnitBytes:
		segs = append(segs, seg{Accent, t.r.bar(e.Done, e.Total, 20)}, seg{Text, " " + Transfer(e.Done, e.Total, t.r.now().Sub(t.since))}, seg{Muted, "  " + e.Detail})
	case e.Total > 0:
		segs = append(segs, seg{Accent, t.r.bar(e.Done, e.Total, 20)}, seg{Text, fmt.Sprintf(" %3d%%  %d/%d  ", e.Done*100/e.Total, e.Done, e.Total)}, seg{Muted, e.Detail})
	default:
		segs = append(segs, seg{Text, counts(e)})
	}
	t.r.Status(t.r.render(segs))
}

// counts is an event's counts and detail: "450/1000 45%  12 commits".
func counts(e Event) string {
	var c string
	switch {
	case e.Unit == UnitBytes && e.Total > 0:
		c = perf.ByteSize(uint64(max(e.Done, 0))) + "/" + perf.ByteSize(uint64(e.Total)) + fmt.Sprintf(" %d%%", percent(e.Done, e.Total))
	case e.Unit == UnitBytes && e.Done > 0:
		c = perf.ByteSize(uint64(e.Done))
	case e.Total > 0:
		c = fmt.Sprintf("%d/%d %d%%", e.Done, e.Total, e.Done*100/e.Total)
	case e.Done > 0:
		c = fmt.Sprint(e.Done)
	}
	return strings.TrimSpace(c + "  " + e.Detail)
}

// UnitBytes is Event.Unit for a transfer: Done and Total are bytes.
const UnitBytes = "bytes"

// Transfer is a byte count as a person reads it: " 15%  12.4 MiB/82.0 MiB  9.1 MiB/s  eta 8s".
// The rate and the eta are left out until there is a second of data and a total.
func Transfer(done, total int64, took time.Duration) string {
	done = max(done, 0)
	s := fmt.Sprintf("%3d%%  %s/%s", percent(done, total), perf.ByteSize(uint64(done)), perf.ByteSize(uint64(max(total, 0))))
	if took >= time.Second && done > 0 {
		rate := float64(done) / took.Seconds()
		s += "  " + perf.ByteSize(uint64(rate)) + "/s"
		if total > done {
			s += "  eta " + Duration(time.Duration(float64(total-done)/rate*float64(time.Second)))
		}
	}
	return s
}

// percent is done of total as a whole number from 0 to 100; 0 for an unknown total.
func percent(done, total int64) int {
	if total <= 0 {
		return 0
	}
	return int(min(max(done, 0), total) * 100 / total)
}
