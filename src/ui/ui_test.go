package ui

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"
)

func env(kv ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

// The one colour rule: a terminal, NO_COLOR unset or empty, TERM set and not dumb.
func TestColorsMatrix(t *testing.T) {
	for _, c := range []struct {
		name string
		tty  bool
		env  func(string) string
		want bool
	}{
		{"terminal", true, env("TERM", "xterm-256color"), true},
		{"no COLORTERM still colours", true, env("TERM", "xterm"), true},
		{"pipe", false, env("TERM", "xterm"), false},
		{"NO_COLOR", true, env("TERM", "xterm", "NO_COLOR", "1"), false},
		{"NO_COLOR empty", true, env("TERM", "xterm", "NO_COLOR", ""), true},
		{"TERM dumb", true, env("TERM", "dumb"), false},
		{"TERM unset", true, env(), false},
	} {
		if got := Colors(c.tty, c.env); got != c.want {
			t.Errorf("%s: Colors = %v, want %v", c.name, got, c.want)
		}
		r := New(&bytes.Buffer{}, Options{Env: c.env, TTY: &c.tty})
		if (r.Mode() == Fancy) != c.want {
			t.Errorf("%s: mode %v", c.name, r.Mode())
		}
	}
	if m, err := ParseMode("json"); err != nil || m != JSON {
		t.Errorf("json: %v %v", m, err)
	}
	if _, err := ParseMode("fancy"); err == nil {
		t.Error("fancy is detected, not asked for")
	}
}

// run feeds a tracker a small crawl on a fixed clock and returns what it wrote.
func run(t *testing.T, o Options) string {
	t.Helper()
	var b bytes.Buffer
	now := time.Unix(0, 0)
	o.Now = func() time.Time { return now }
	if o.Width == 0 {
		o.Width = 60
	}
	r := New(&b, o)
	tr := r.Track()
	tr.Intro = "crawling"
	tr.Report(Event{Scope: "github.com/a/b", Phase: "read", Detail: "commits"})
	now = now.Add(1500 * time.Millisecond)
	tr.Report(Event{Scope: "github.com/a/b", Phase: "read", Done: 450, Total: 1000, Detail: "12 commits"})
	now = now.Add(1500 * time.Millisecond)
	tr.Report(Event{Scope: "github.com/a/b", Phase: "write", Detail: "snapshot"})
	tr.Close()
	return b.String()
}

// Plain is one line per event and never an escape code.
func TestPlainNoEscapes(t *testing.T) {
	tty := true
	for name, o := range map[string]Options{
		"pipe":     {Env: env("TERM", "xterm")},
		"NO_COLOR": {Env: env("TERM", "xterm", "NO_COLOR", "1"), TTY: &tty},
		"dumb":     {Env: env("TERM", "dumb"), TTY: &tty},
		"forced":   {Mode: Plain, Env: env("TERM", "xterm"), TTY: &tty},
	} {
		got := run(t, o)
		if strings.ContainsAny(got, "\x1b\r") {
			t.Errorf("%s: escape code in %q", name, got)
		}
		want := "read: commits\nread ok 3.0s 450/1000 45%  12 commits\nwrite: snapshot\nwrite ok 0.0s snapshot\n"
		if got != want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
	}
}

// Fancy draws the step, a live line with a spinner and a bar, and an ok mark per phase.
func TestFancyGolden(t *testing.T) {
	got := run(t, Options{Mode: Fancy, Width: 100, Env: env("TERM", "xterm")})
	for _, want := range []string{
		"\x1b[38;5;214m▸\x1b[0m crawling github.com/a/b\n",
		"\x1b[38;5;214m⠋\x1b[0m",
		"\x1b[38;5;214m█████████░░░░░░░░░░░\x1b[0m  45%  450/1000  \x1b[38;5;245m12 commits\x1b[0m",
		"\x1b[38;5;41m✓\x1b[0m \x1b[38;5;214mread    \x1b[0m\x1b[38;5;245m    3.0s  \x1b[0m450/1000 45%  12 commits\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}

// A line is cut to the width, so it never wraps.
func TestFancyFitsWidth(t *testing.T) {
	got := run(t, Options{Mode: Fancy, Width: 30, Env: env("TERM", "xterm")})
	for _, l := range strings.Split(got, "\r\x1b[K") {
		plain := stripSGR(strings.TrimSuffix(l, "\n"))
		if n := len([]rune(plain)); n > 30 && !strings.Contains(plain, "\n") {
			t.Errorf("%d columns: %q", n, plain)
		}
	}
}

func stripSGR(s string) string {
	for {
		i := strings.Index(s, "\x1b[")
		if i < 0 {
			return s
		}
		j := strings.IndexByte(s[i:], 'm')
		if j < 0 {
			return s
		}
		s = s[:i] + s[i+j+1:]
	}
}

// JSON writes the v1 events and a phase_end, and Decode reads them and skips other lines.
func TestJSONEvents(t *testing.T) {
	got := run(t, Options{Mode: JSON})
	lines := strings.Split(strings.TrimSpace(got), "\n")
	want := []string{
		`{"event":"progress","v":1,"scope":"github.com/a/b","phase":"read","done":0,"failed":0,"queued":0,"bytes":0,"detail":"commits"}`,
		`{"event":"progress","v":1,"scope":"github.com/a/b","phase":"read","done":450,"total":1000,"failed":0,"queued":0,"bytes":0,"detail":"12 commits"}`,
		`{"event":"phase_end","v":1,"scope":"github.com/a/b","phase":"read","status":"ok","took_ms":3000}`,
		`{"event":"progress","v":1,"scope":"github.com/a/b","phase":"write","done":0,"failed":0,"queued":0,"bytes":0,"detail":"snapshot"}`,
		`{"event":"phase_end","v":1,"scope":"github.com/a/b","phase":"write","status":"ok","took_ms":0}`,
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
	if strings.Contains(got, "\x1b") {
		t.Error("escape code in JSON")
	}
	e, ok := Decode([]byte(`{"event":"progress","v":1,"phase":"blobs","done":5,"future":{"x":1}}`))
	if !ok || e.Phase != "blobs" || e.Done != 5 || e.Total != 0 {
		t.Errorf("unknown field or missing total: %+v %v", e, ok)
	}
	for _, l := range []string{want[2], `a log line`, `{"level":"info"}`, ``} {
		if _, ok := Decode([]byte(l)); ok {
			t.Errorf("%q decoded as progress", l)
		}
	}
}

// A line written under the live line clears it first and draws it again after; Plain has
// no live line and writes no escape.
func TestRendererLiveLine(t *testing.T) {
	var b bytes.Buffer
	r := New(&b, Options{Mode: Fancy, Env: env("TERM", "xterm")})
	r.Println("plain")
	r.Status("  fetch 1.0s")
	r.Status("  fetch 1.0s") // the same line again writes nothing
	r.Println("log line")
	r.Status("")
	want := "plain\n" + "\r\x1b[K  fetch 1.0s" + "\r\x1b[Klog line\n  fetch 1.0s" + "\r\x1b[K"
	if b.String() != want {
		t.Errorf("wrote %q, want %q", b.String(), want)
	}
	b.Reset()
	p := New(&b, Options{Mode: Plain})
	p.Status("live")
	p.Println("line")
	p.Result("ok", "feed ok 3 records")
	p.Styled(Fail, "! bad")
	if b.String() != "line\nfeed ok 3 records\n! bad\n" {
		t.Errorf("plain wrote %q", b.String())
	}
}

// Result marks a line ok, warn or fail in Fancy.
func TestResultMarks(t *testing.T) {
	var b bytes.Buffer
	r := New(&b, Options{Mode: Fancy, Env: env("TERM", "xterm")})
	r.Result("ok", "a")
	r.Result("warn", "b")
	r.Result("failed", "c")
	for _, want := range []string{"✓", "⚠", "✗", "[38;5;41m", "[38;5;220m", "[38;5;203m"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in %q", want, b.String())
		}
	}
}

// A failing or warning phase ends with that mark in Plain and Fancy.
func TestCloseWith(t *testing.T) {
	var b bytes.Buffer
	tr := New(&b, Options{Mode: Plain}).Track()
	tr.Report(Event{Phase: "derive"})
	tr.CloseWith("warn")
	if !strings.Contains(b.String(), "derive warn ") {
		t.Errorf("got %q", b.String())
	}
}

func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{1500 * time.Millisecond: "1.5s", 90*time.Second + 400*time.Millisecond: "1m30s"} {
		if got := Duration(d); got != want {
			t.Errorf("Duration(%s) = %q, want %q", d, got, want)
		}
	}
	for _, c := range []struct {
		e    Event
		want string
	}{
		{Event{Done: 450, Total: 1000, Detail: "12 commits"}, "450/1000 45%  12 commits"},
		{Event{Done: 7}, "7"},
		{Event{Detail: "snapshot"}, "snapshot"},
	} {
		if got := counts(c.e); got != c.want {
			t.Errorf("counts(%+v) = %q, want %q", c.e, got, c.want)
		}
	}
}

// The bar for 0, a part, the whole, and an unknown total; the transfer line with and without
// a rate.
func TestBarAndTransfer(t *testing.T) {
	r := New(&bytes.Buffer{}, Options{Mode: Plain})
	for _, c := range []struct {
		done, total int64
		want        string
	}{
		{0, 100, "░░░░░░░░░░"},
		{50, 100, "█████░░░░░"},
		{100, 100, "██████████"},
		{500, 100, "██████████"},
		{-5, 100, "░░░░░░░░░░"},
		{5, 0, "░░░░░░░░░░"},
	} {
		if got := r.bar(c.done, c.total, 10); got != c.want {
			t.Errorf("bar(%d,%d) = %q, want %q", c.done, c.total, got, c.want)
		}
	}
	for _, c := range []struct {
		done, total int64
		took        time.Duration
		want        string
	}{
		{0, 0, 0, "  0%  0 B/0 B"},
		{10 << 20, 40 << 20, 500 * time.Millisecond, " 25%  10.0 MiB/40.0 MiB"},
		{10 << 20, 40 << 20, 2 * time.Second, " 25%  10.0 MiB/40.0 MiB  5.0 MiB/s  eta 6.0s"},
		{40 << 20, 40 << 20, 8 * time.Second, "100%  40.0 MiB/40.0 MiB  5.0 MiB/s"},
	} {
		if got := Transfer(c.done, c.total, c.took); got != c.want {
			t.Errorf("Transfer(%d,%d,%v) = %q, want %q", c.done, c.total, c.took, got, c.want)
		}
	}
}

// A byte phase says its sizes in Plain (no escape code) and in Fancy draws a bar with them.
func TestTrackerBytes(t *testing.T) {
	feed := func(o Options) string {
		var b bytes.Buffer
		now := time.Unix(0, 0)
		o.Now, o.Width = func() time.Time { return now }, 100
		tr := New(&b, o).Track()
		tr.Report(Event{Scope: "ahto", Phase: "download", Unit: UnitBytes})
		now = now.Add(2 * time.Second)
		tr.Report(Event{Scope: "ahto", Phase: "download", Unit: UnitBytes, Done: 10 << 20, Total: 40 << 20})
		tr.Close()
		return b.String()
	}
	if got, want := feed(Options{Mode: Plain}), "download\ndownload ok 2.0s 10.0 MiB/40.0 MiB 25%\n"; got != want {
		t.Errorf("plain %q, want %q", got, want)
	}
	got := feed(Options{Mode: Fancy, Env: env("TERM", "xterm")})
	for _, want := range []string{"█████░░░░░░░░░░░░░░░", " 25%  10.0 MiB/40.0 MiB  5.0 MiB/s  eta 6.0s", "10.0 MiB/40.0 MiB 25%\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("fancy lacks %q in %q", want, got)
		}
	}
}

func TestSummaryPlainIsText(t *testing.T) {
	var b bytes.Buffer
	New(&b, Options{Mode: Plain}).Summary("ok", "done")
	if b.String() != "done\n" {
		t.Errorf("%q", b.String())
	}
	b.Reset()
	New(&b, Options{Mode: Fancy}).Summary("fail", "broke")
	if !strings.Contains(b.String(), "✗\x1b[0m broke") {
		t.Errorf("%q", b.String())
	}
}

// A byte phase with no total (the server sent no length) draws no bar and no percent, in
// Fancy and in Plain; a count past the total stays at 100%.
func TestTrackerBytesNoTotalAndOver(t *testing.T) {
	feed := func(o Options, e Event) string {
		var b bytes.Buffer
		now := time.Unix(0, 0)
		o.Now, o.Width = func() time.Time { return now }, 100
		tr := New(&b, o).Track()
		tr.Report(Event{Scope: "ahto", Phase: "download", Unit: UnitBytes})
		now = now.Add(2 * time.Second)
		e.Scope, e.Phase, e.Unit = "ahto", "download", UnitBytes
		tr.Report(e)
		tr.Close()
		return b.String()
	}
	fancy := Options{Mode: Fancy, Env: env("TERM", "xterm")}
	got := feed(fancy, Event{Done: 5 << 20})
	if !strings.Contains(got, "5.0 MiB\n") || strings.Contains(got, "%") || strings.Contains(got, "█") {
		t.Errorf("fancy, no total: %q", got)
	}
	if got := feed(Options{Mode: Plain}, Event{Done: 5 << 20}); got != "download\ndownload ok 2.0s 5.0 MiB\n" {
		t.Errorf("plain, no total: %q", got)
	}
	if got := feed(Options{Mode: Plain}, Event{Done: 12 << 20, Total: 10 << 20}); !strings.Contains(got, "100%") || strings.Contains(got, "120%") {
		t.Errorf("over the total: %q", got)
	}
}

// Clean drops what could move the cursor or reorder text and keeps a line on one line.
func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"v0.1.9":                "v0.1.9",
		"v0.1\x1b[2J":           "v0.1[2J",
		"a\tb\nc":               "a b c",
		"a\x00b\x07c\u202ed":    "abcd",
		"bad\xffbyte":           "badbyte",
		"/home/ünï/ahto":        "/home/ünï/ahto",
		"title\x1b]0;x\x07done": "title]0;xdone",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

// A terminal takes escape codes only when it is one and the platform lets them switch on
// (a Windows console without virtual terminal processing stays Plain).
func TestTakesEscapes(t *testing.T) {
	f := os.Stdout
	yes, no := func(*os.File) bool { return true }, func(*os.File) bool { return false }
	for _, k := range []struct {
		what   string
		f      *os.File
		enable func(*os.File) bool
		want   bool
	}{
		{"terminal, enabled", f, yes, true},
		{"terminal, console refuses", f, no, false},
		{"not a terminal", nil, yes, false},
	} {
		if got := takesEscapes(k.f, k.enable); got != k.want {
			t.Errorf("%s: %v, want %v", k.what, got, k.want)
		}
	}
	called := false
	takesEscapes(nil, func(*os.File) bool { called = true; return true })
	if called {
		t.Error("a pipe is asked to switch on escape codes")
	}
}
