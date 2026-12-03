package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

// Role is what a piece of text is, and so its colour.
type Role int

// The roles. Accent is the InOrbit amber.
const (
	Text Role = iota
	Accent
	OK
	Warn
	Fail
	Muted
)

// Options are what a Renderer reads besides its writer. The zero value is a program's:
// the process environment, the terminal's width and the clock.
type Options struct {
	Mode  Mode                // Auto detects
	Env   func(string) string // os.Getenv
	Width int                 // 0 asks the terminal
	Now   func() time.Time    // time.Now
	TTY   *bool               // nil asks the writer
	_     struct{}            // keeps the literal keyed
}

// Renderer is a program's stderr. In Fancy mode it keeps one live line at the bottom: a
// write (a log line) clears it first and draws it again after. Plain and JSON never write
// an escape code. A Renderer is safe for concurrent use.
type Renderer struct {
	mu    sync.Mutex
	w     io.Writer
	mode  Mode
	env   func(string) string
	width int
	now   func() time.Time
	tty   *os.File
	line  string // the live line on screen, "" when none
	utf   bool
	true  bool // 24-bit colour
}

// New returns a Renderer on w (stderr when nil).
func New(w io.Writer, o Options) *Renderer {
	if w == nil {
		w = os.Stderr
	}
	if o.Env == nil {
		o.Env = os.Getenv
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	r := &Renderer{w: w, mode: o.Mode, env: o.Env, width: o.Width, now: o.Now, tty: Terminal(w)}
	if r.mode == Auto {
		tty := r.tty != nil
		if o.TTY != nil {
			tty = *o.TTY
		}
		r.mode = Plain
		if Colors(tty, o.Env) {
			r.mode = Fancy
		}
	}
	r.utf = utf8Locale(o.Env)
	c := o.Env("COLORTERM")
	r.true = c == "truecolor" || c == "24bit"
	return r
}

// For is the Renderer that w is or wraps, or a new one on w.
func For(w io.Writer) *Renderer {
	for x := w; x != nil; {
		if r, ok := x.(*Renderer); ok {
			return r
		}
		u, ok := x.(interface{ Unwrap() io.Writer })
		if !ok {
			break
		}
		x = u.Unwrap()
	}
	return New(w, Options{})
}

// Mode is how r writes: Plain, Fancy or JSON.
func (r *Renderer) Mode() Mode { return r.mode }

// Unwrap is the writer underneath, so Terminal sees the terminal.
func (r *Renderer) Unwrap() io.Writer { return r.w }

// Write writes p above the live line, so log lines never tear it.
func (r *Renderer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.line != "" {
		_, _ = io.WriteString(r.w, clear)
	}
	n, err := r.w.Write(p)
	if r.line != "" {
		_, _ = io.WriteString(r.w, r.line)
	}
	return n, err
}

const clear = "\r\x1b[K"

// Status replaces the live line; "" removes it. Only Fancy has one.
func (r *Renderer) Status(line string) {
	if r.mode != Fancy {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.line == line {
		return
	}
	_, _ = io.WriteString(r.w, clear+line)
	r.line = line
}

// Println writes text as a line above the live line.
func (r *Renderer) Println(text string) { _, _ = r.Write([]byte(text + "\n")) }

// Styled writes text as a line in a role's colour (Fancy) or as it is.
func (r *Renderer) Styled(role Role, text string) { r.Println(r.paint(role, text)) }

// Step writes the line that opens a piece of work: "> crawling x" in the accent colour.
func (r *Renderer) Step(text string) {
	if r.mode == Fancy {
		r.Println(r.paint(Accent, r.mark("step")) + " " + text)
		return
	}
	r.Println(text)
}

// Result writes the line that ends a piece of work with its mark: status is ok, warn,
// fail or failed, anything else is a neutral dot. Plain writes text alone.
func (r *Renderer) Result(status, text string) {
	if r.mode != Fancy {
		r.Println(text)
		return
	}
	role := roleOf(status)
	r.Println("  " + r.paint(role, r.mark(status)) + " " + text)
}

func roleOf(status string) Role {
	switch status {
	case "ok":
		return OK
	case "warn":
		return Warn
	case "fail", "failed":
		return Fail
	}
	return Muted
}

// mark is the symbol of a status, with its ASCII fallback.
func (r *Renderer) mark(status string) string {
	u := r.utf
	pick := func(a, b string) string {
		if u {
			return a
		}
		return b
	}
	switch status {
	case "ok":
		return pick("✓", "ok")
	case "warn":
		return pick("⚠", "warn")
	case "fail", "failed":
		return pick("✗", "fail")
	case "step":
		return pick("▸", ">")
	}
	return pick("·", "-")
}

var spinUTF = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// spinner is frame n of the one spinner.
func (r *Renderer) spinner(n int) string {
	if r.utf {
		return spinUTF[n%len(spinUTF)]
	}
	return string("-\\|/"[n%4])
}

// bar is a bar of cells for done of total.
func (r *Renderer) bar(done, total int64, cells int) string {
	full, empty := "#", "-"
	if r.utf {
		full, empty = "█", "░"
	}
	n := int(min(max(done, 0), total) * int64(cells) / total)
	return strings.Repeat(full, n) + strings.Repeat(empty, cells-n)
}

// paint wraps text in a role's colour in Fancy mode.
func (r *Renderer) paint(role Role, text string) string {
	if r.mode != Fancy || role == Text || text == "" {
		return text
	}
	return "\x1b[" + r.sgr(role) + "m" + text + "\x1b[0m"
}

// sgr is the colour of a role: the iohr "inorbit" theme, 24-bit when the terminal says it
// can, else the nearest of 256.
func (r *Renderer) sgr(role Role) string {
	rgb := [...][3]int{Accent: {255, 158, 27}, OK: {52, 199, 89}, Warn: {255, 204, 0}, Fail: {255, 69, 58}, Muted: {142, 142, 147}}
	c256 := [...]int{Accent: 214, OK: 41, Warn: 220, Fail: 203, Muted: 245}
	if r.true {
		return fmt.Sprintf("38;2;%d;%d;%d", rgb[role][0], rgb[role][1], rgb[role][2])
	}
	return fmt.Sprintf("38;5;%d", c256[role])
}

// size is the terminal's width, 100 when it has none.
func (r *Renderer) size() int {
	if r.width > 0 {
		return r.width
	}
	if r.tty != nil {
		if w, _, err := term.GetSize(int(r.tty.Fd())); err == nil && w > 0 { //nolint:gosec // a terminal's descriptor fits an int
			return w
		}
	}
	return 100
}

// seg is a piece of a live line and its role.
type seg struct {
	role Role
	text string
}

// render cuts segs to the width, so the line never wraps and \r redraws it, then colours them.
func (r *Renderer) render(segs []seg) string {
	room := r.size() - 1
	var b strings.Builder
	for _, s := range segs {
		n := utf8.RuneCountInString(s.text)
		if n > room {
			rs := []rune(s.text)
			s.text = string(rs[:max(0, room-1)]) + "…"
			n = room
		}
		room -= n
		b.WriteString(r.paint(s.role, s.text))
		if room <= 0 {
			break
		}
	}
	return b.String()
}

// Duration is d to a tenth of a second under a minute, to the second above.
func Duration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return d.Round(time.Second).String()
}
