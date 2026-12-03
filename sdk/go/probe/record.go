package probe

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
)

// A record probe set on a site starts a recording when that line runs. The agent follows
// the goroutine that ran it: every site that goroutine runs while the call is still on its
// stack, in that function or in the functions it calls, is one step, sent as a log record
// with the values in scope, like a snapshot. Steps are numbered from 1 and carry how deep
// below the recorded call they ran, so the debugger can step over, into and out of calls
// in the recording. Only sites are steps: the lines between them are not seen.
//
// A recording ends when the call returns (the goroutine runs a site outside it), after
// RecordSteps steps, after RecordFor, or when the probe has no steps left. One recording
// runs at a time per agent; the line running in another goroutine meanwhile is not
// recorded. While a recording runs, Site.On is true on every site and each Hit reads its
// goroutine's id, so the service pays for a few more value copies during it, at most
// RecordFor long.
//
// The recorded call is told apart by its callers and the lines they called from, so the
// same function called again from the same line, with no site run between the two calls,
// looks like the same call: such a recording goes on into the next call until a limit.
const (
	// RecordSteps is the most steps one recording keeps.
	RecordSteps = 32
	// RecordFor is the longest a recording runs.
	RecordFor = 2 * time.Second

	recordFrames = 16  // callers the first step names at most
	maxStack     = 128 // frames read at most
)

// recording is the call being recorded. Only the followed goroutine reads steps.
type recording struct {
	probe   *armed
	id      string
	goid    int64
	until   time.Time
	fn      string  // the recorded function
	callers []frame // the frames above it when it started, innermost first
	steps   int
}

type frame struct {
	fn, file string
	line     int
}

// begin starts a recording at the record probe's site, unless one is already running.
func (a *Agent) begin(ctx context.Context, s *Site, p *armed, now time.Time, vars []Var) {
	fr := userStack()
	if len(fr) == 0 {
		return
	}
	r := &recording{probe: p, id: newID(), goid: goid(), until: now.Add(RecordFor), fn: fr[0].fn,
		callers: append([]frame(nil), fr[1:]...)}
	if !a.rec.CompareAndSwap(nil, r) {
		return
	}
	if p.left.Add(-1) < 0 {
		a.rec.CompareAndSwap(r, nil)
		return
	}
	r.steps = 1
	a.send(a.step(ctx, s, r, fr, 0, now, vars, true))
}

// follow takes a site's hit as the recording's next step when the followed goroutine
// runs it inside the recorded call. It says whether the hit was taken; a hit that is not
// a step goes on as an ordinary hit of the site.
func (a *Agent) follow(ctx context.Context, s *Site, r *recording, vars []Var) bool {
	if goid() != r.goid {
		return false
	}
	now := time.Now()
	if now.After(r.until) {
		a.rec.CompareAndSwap(r, nil)
		return false
	}
	fr := userStack()
	depth, ok := r.within(fr)
	if !ok {
		a.rec.CompareAndSwap(r, nil) // the call returned
		return false
	}
	if r.steps >= RecordSteps || r.probe.left.Add(-1) < 0 {
		a.rec.CompareAndSwap(r, nil)
		return true
	}
	r.steps++
	a.send(a.step(ctx, s, r, fr, depth, now, vars, false))
	if r.steps >= RecordSteps {
		a.rec.CompareAndSwap(r, nil)
	}
	return true
}

// step is one step of a recording; the first names its callers.
func (a *Agent) step(ctx context.Context, s *Site, r *recording, fr []frame, depth int, now time.Time, vars []Var, first bool) *logspb.LogRecord {
	rec := a.record(ctx, s, r.probe, now, vars)
	rec.Attributes = append(rec.Attributes,
		&commonpb.KeyValue{Key: "ahto.record.id", Value: str(r.id)},
		&commonpb.KeyValue{Key: "ahto.record.step", Value: intValue(int64(r.steps))},
		&commonpb.KeyValue{Key: "ahto.record.depth", Value: intValue(int64(depth))},
	)
	rec.Attributes = append(rec.Attributes, at(fr, r.goid, first)...)
	return rec
}

// at says where a hit ran: its function (code.function.name), its goroutine
// (ahto.probe.goroutine) and, with frames, its stack (ahto.probe.frames), innermost first.
func at(fr []frame, g int64, frames bool) []*commonpb.KeyValue {
	var kv []*commonpb.KeyValue
	if len(fr) > 0 {
		kv = append(kv, &commonpb.KeyValue{Key: "code.function.name", Value: str(fr[0].fn)})
	}
	if g > 0 {
		kv = append(kv, &commonpb.KeyValue{Key: "ahto.probe.goroutine", Value: intValue(g)})
	}
	if frames && len(fr) > 0 {
		kv = append(kv, &commonpb.KeyValue{Key: "ahto.probe.frames", Value: frameList(fr)})
	}
	return kv
}

// within says whether the frames fr, innermost first, are inside the recorded call, and
// how many calls below it: the recorded function is on the stack with the same callers,
// at the same lines, as when the recording started.
func (r *recording) within(fr []frame) (int, bool) {
	for k := range fr {
		if fr[k].fn == r.fn && sameFrames(fr[k+1:], r.callers) {
			return k, true
		}
	}
	return 0, false
}

func sameFrames(a, b []frame) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// userStack is the stack of the code that called Site.Hit, innermost first.
func userStack() []frame {
	pcs := make([]uintptr, maxStack)
	n := runtime.Callers(2, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	var out []frame
	seen := false
	for {
		f, more := frames.Next()
		switch {
		case seen:
			out = append(out, frame{fn: f.Function, file: f.File, line: f.Line})
		case strings.HasSuffix(f.Function, "probe.(*Site).Hit"):
			seen = true
		}
		if !more {
			break
		}
	}
	return out
}

// frameList names a stack's frames as "function file:line", the file by its
// base name only, so no path of the machine that built the service leaves it.
func frameList(fr []frame) *commonpb.AnyValue {
	vals := make([]*commonpb.AnyValue, 0, min(len(fr), recordFrames))
	for _, f := range fr[:min(len(fr), recordFrames)] {
		vals = append(vals, str(f.fn+" "+path.Base(strings.ReplaceAll(f.file, `\`, "/"))+":"+strconv.Itoa(f.line)))
	}
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: vals}}}
}

// goid is the running goroutine's id, from the first line of its stack trace
// ("goroutine 18 [running]:"). The runtime has no cheaper way to tell goroutines apart.
func goid() int64 {
	var b [64]byte
	s := bytes.TrimPrefix(b[:runtime.Stack(b[:], false)], []byte("goroutine "))
	if i := bytes.IndexByte(s, ' '); i > 0 {
		id, _ := strconv.ParseInt(string(s[:i]), 10, 64)
		return id
	}
	return 0
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
