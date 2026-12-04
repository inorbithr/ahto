package debug

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
)

// frame is one frame of a goroutine's stack, as the panic printed it.
type frame struct {
	Function string `json:"function"`
	File     string `json:"file"`
	Line     int32  `json:"line"`
}

// goroutine is one goroutine of a panic or a dump.
type goroutine struct {
	ID          int64
	State       string
	WaitMinutes int32
	Frames      []frame
	CreatedBy   string
}

// crash is what parseCrash read from the text of a Go panic or a goroutine dump.
type crash struct {
	// Panic is the panic value, or the fatal error; empty for a plain dump.
	Panic      string
	Goroutines []goroutine
}

// parseCrash reads the text Go writes to stderr when it panics (or a goroutine dump, or
// runtime/debug.Stack): the "panic:" or "fatal error:" lines, then a "goroutine N
// [state, M minutes]:" header per goroutine, its frames as a function line and a
// "\tfile:line +0x.." line, and a "created by" pair at the end. Lines it does not know
// are skipped, so a log around the panic does no harm. The first goroutine is the one
// that crashed.
func parseCrash(text string) crash {
	var c crash
	var panicLines []string
	inPanic := false
	var g *goroutine
	var fn string    // the function line waiting for its file line
	created := false // fn is a "created by" line
	flush := func() {
		if g != nil {
			c.Goroutines = append(c.Goroutines, *g)
			g = nil
		}
	}
	for raw := range strings.Lines(text) {
		line := strings.TrimRight(raw, "\r\n")
		trim := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "goroutine ") && strings.HasSuffix(trim, ":"):
			flush()
			inPanic = false
			if gr, ok := parseHeader(trim); ok {
				g = &gr
			}
			fn = ""
			continue
		case strings.HasPrefix(line, "panic: ") || strings.HasPrefix(line, "fatal error: "):
			if c.Panic == "" && g == nil && len(c.Goroutines) == 0 {
				inPanic = true
				panicLines = append(panicLines, line[strings.Index(line, ": ")+2:])
			}
			continue
		}
		if inPanic {
			// A value printed over several lines, a "[recovered]" chain or the signal line.
			if trim != "" {
				panicLines = append(panicLines, trim)
			}
			continue
		}
		if g == nil {
			continue
		}
		switch {
		case trim == "":
			flush()
			fn = ""
		case strings.HasPrefix(line, "\t") && fn != "":
			file, ln := parseFileLine(trim)
			if created {
				g.CreatedBy = fn
			} else {
				g.Frames = append(g.Frames, frame{Function: fn, File: file, Line: ln})
			}
			fn = ""
		case strings.HasPrefix(trim, "created by "):
			fn, created = strings.TrimPrefix(trim, "created by "), true
			if i := strings.Index(fn, " in goroutine "); i >= 0 {
				fn = fn[:i]
			}
			g.CreatedBy = fn
		case strings.HasPrefix(trim, "...") && strings.Contains(trim, "frames elided"):
		default:
			fn, created = funcName(trim), false
		}
	}
	flush()
	c.Panic = strings.Join(panicLines, "\n")
	return c
}

// parseHeader reads "goroutine 18 [chan receive, 3 minutes]:" and "goroutine 1 gp=0x..
// m=0 mp=0x.. [running]:" (GOTRACEBACK=crash).
func parseHeader(h string) (goroutine, bool) {
	rest := strings.TrimPrefix(h, "goroutine ")
	sp := strings.IndexByte(rest, ' ')
	if sp < 0 {
		return goroutine{}, false
	}
	id, err := strconv.ParseInt(rest[:sp], 10, 64)
	if err != nil {
		return goroutine{}, false
	}
	g := goroutine{ID: id}
	open, end := strings.IndexByte(rest, '['), strings.LastIndexByte(rest, ']')
	if open < 0 || end < open {
		return g, true
	}
	parts := strings.Split(rest[open+1:end], ", ")
	g.State = parts[0]
	for _, p := range parts[1:] {
		if n, ok := strings.CutSuffix(p, " minutes"); ok {
			if m, err := strconv.ParseInt(n, 10, 32); err == nil {
				g.WaitMinutes = int32(m)
			}
		}
	}
	return g, true
}

// funcName drops the arguments from a frame's function line: "main.(*T).M(0xc0, ...)" is
// "main.(*T).M".
func funcName(s string) string {
	if strings.HasSuffix(s, ")") {
		if i := strings.LastIndexByte(s, '('); i > 0 {
			return s[:i]
		}
	}
	return s
}

// parseFileLine reads "/src/app/main.go:12 +0x1d".
func parseFileLine(s string) (string, int32) {
	if i := strings.LastIndex(s, " +0x"); i >= 0 {
		s = s[:i]
	} else if i := strings.IndexByte(s, ' '); i >= 0 {
		s = s[:i]
	}
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return s, 0
	}
	n, err := strconv.ParseInt(s[i+1:], 10, 32)
	if err != nil {
		return s, 0
	}
	return s[:i], int32(n)
}

// ownFrame reports whether a frame is in the service's own code: not the runtime, the
// standard library (its import paths have no dot in their first element) or the
// OpenTelemetry SDK that printed a stack for an exception event.
func ownFrame(f frame) bool {
	fn := f.Function
	if fn == "" || strings.HasPrefix(fn, "go.opentelemetry.io/") {
		return false
	}
	path := fn
	if i := strings.LastIndexByte(fn, '/'); i >= 0 {
		path = fn[:i]
	} else if i := strings.IndexByte(fn, '.'); i >= 0 {
		path = fn[:i]
	}
	first, _, _ := strings.Cut(path, "/")
	return first == "main" || strings.Contains(first, ".")
}

// top is the first frame of the crashing goroutine in the service's own code, else its
// first frame outside the runtime, else its first frame. A stack taken by a deferred
// recover (runtime/debug.Stack) starts with the handler; the frames that panicked come
// after its "panic(" frame, so the search starts after the nearest one, the first. When a
// deferred function panics during a panic the stack reads handler, panic(second), deferred
// function, panic(first), original frames: the deferred function is the real crasher and
// follows the first "panic(" (#763).
func (c crash) top() (frame, bool) {
	if len(c.Goroutines) == 0 || len(c.Goroutines[0].Frames) == 0 {
		return frame{}, false
	}
	fs := c.Goroutines[0].Frames
	if i := slices.IndexFunc(fs, func(f frame) bool { return f.Function == "panic" }); i >= 0 && i+1 < len(fs) {
		fs = fs[i+1:]
	}
	if i := slices.IndexFunc(fs, ownFrame); i >= 0 {
		return fs[i], true
	}
	if i := slices.IndexFunc(fs, func(f frame) bool { return !strings.HasPrefix(f.Function, "runtime.") }); i >= 0 {
		return fs[i], true
	}
	return fs[0], true
}

// groupFrames is how many frames of the crashing stack name its group.
const groupFrames = 16

// groupID names a crash group: the service, the build and the crashing goroutine's
// stack (its first frames' functions and lines). Two crashes of one bug in one build
// join; the same bug in the next build starts a new group, since its lines may move.
func groupID(service, version string, c crash) string {
	h := sha256.New()
	h.Write([]byte(service + "\x00" + version + "\x00"))
	if len(c.Goroutines) > 0 {
		for i, f := range c.Goroutines[0].Frames {
			if i == groupFrames {
				break
			}
			h.Write([]byte(f.Function + ":" + strconv.Itoa(int(f.Line)) + "\n"))
		}
	} else {
		h.Write([]byte(c.Panic))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// goroutineGroup is goroutines with one state and one stack.
type goroutineGroup struct {
	State  string
	IDs    []int64
	Frames []frame
}

// groups gathers the goroutines by state and stack, the biggest group first.
func (c crash) groups() []goroutineGroup {
	var out []goroutineGroup
	at := map[string]int{}
	for _, g := range c.Goroutines {
		var b strings.Builder
		b.WriteString(g.State)
		for _, f := range g.Frames {
			b.WriteString("\n" + f.Function + "\x00" + f.File + ":" + strconv.Itoa(int(f.Line)))
		}
		k := b.String()
		if i, ok := at[k]; ok {
			out[i].IDs = append(out[i].IDs, g.ID)
			continue
		}
		at[k] = len(out)
		out = append(out, goroutineGroup{State: g.State, IDs: []int64{g.ID}, Frames: g.Frames})
	}
	slices.SortStableFunc(out, func(a, b goroutineGroup) int { return len(b.IDs) - len(a.IDs) })
	return out
}
