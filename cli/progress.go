package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rs/zerolog/log"
	"golang.org/x/term"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/logger"
)

// statusWriter is the CLI's stderr. It can hold one status line at the bottom of a
// terminal: a write (a log line) clears it first and draws it again after.
type statusWriter struct {
	mu   sync.Mutex
	w    io.Writer
	line string // the status line on screen, "" when none
}

func newStatusWriter(w io.Writer) *statusWriter {
	if w == nil {
		w = os.Stderr
	}
	return &statusWriter{w: w}
}

func (s *statusWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.line != "" {
		_, _ = io.WriteString(s.w, "\r\x1b[K")
	}
	n, err := s.w.Write(p)
	if s.line != "" {
		_, _ = io.WriteString(s.w, s.line)
	}
	return n, err
}

// Unwrap is the writer underneath, so logger.Terminal sees the terminal.
func (s *statusWriter) Unwrap() io.Writer { return s.w }

// status replaces the status line; "" removes it.
func (s *statusWriter) status(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.line == line {
		return
	}
	_, _ = io.WriteString(s.w, "\r\x1b[K"+line)
	s.line = line
}

// println writes text as a line above the status line.
func (s *statusWriter) println(text string) { _, _ = s.Write([]byte(text + "\n")) }

// logEvery is how often a stage logs its progress off a terminal, so a long stage (the
// blobs of a big repository) shows it is moving in a service log.
var logEvery = time.Minute

// crawlView shows crawl.Progress on stderr. On a terminal it keeps one live line per
// stage, redrawn as the stage moves and every second, and leaves a line with the stage's
// time and last detail when the stage ends. Elsewhere each stage's start and end is an
// info log line, and a stage logs its progress at most every logEvery in between.
type crawlView struct {
	mu     sync.Mutex
	out    *statusWriter
	term   *os.File // nil when stderr is not a terminal
	input  string
	stage  string
	since  time.Time
	logged time.Time // the last log line off a terminal
	last   crawl.Progress
	stop   chan struct{}
	done   chan struct{}
	once   sync.Once
}

// newCrawlView starts a view on w, the command's error writer.
func newCrawlView(w io.Writer) *crawlView {
	sw, ok := w.(*statusWriter)
	if !ok {
		sw = newStatusWriter(w)
	}
	v := &crawlView{out: sw, term: logger.Terminal(sw)}
	if v.term != nil {
		v.stop, v.done = make(chan struct{}), make(chan struct{})
		go v.tick()
	}
	return v
}

// tick redraws the live line every second, so the elapsed time moves while a stage
// reports nothing (a remote that is still counting its objects).
func (v *crawlView) tick() {
	defer close(v.done)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-v.stop:
			return
		case <-t.C:
			v.mu.Lock()
			v.draw()
			v.mu.Unlock()
		}
	}
}

// report is the crawl.Options.Progress and syncer.RefreshOptions.Progress func.
func (v *crawlView) report(p crawl.Progress) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if p.Input != "" && p.Input != v.input {
		v.end()
		v.input = p.Input
		if v.term != nil {
			v.out.println("crawling " + p.Input)
		}
	}
	if p.Stage != v.stage {
		v.end()
		v.stage, v.since, v.logged = p.Stage, time.Now(), time.Now()
		if v.term == nil {
			log.Info().Str("input", v.input).Str("stage", p.Stage).Msg(p.Detail)
		}
	} else if v.term == nil && time.Since(v.logged) >= logEvery {
		v.logged = time.Now()
		log.Info().Str("input", v.input).Str("stage", p.Stage).Int64("done", p.Done).Int64("total", p.Total).
			Str("took", duration(time.Since(v.since))).Msg(p.Detail)
	}
	v.last = p
	v.draw()
}

// end ends the current stage: on a terminal its line stays, with its time.
func (v *crawlView) end() {
	if v.stage == "" {
		return
	}
	took := time.Since(v.since)
	if v.term != nil {
		v.out.status("")
		v.out.println(v.fit(fmt.Sprintf("  %-8s %7s  %s", v.stage, duration(took), summary(v.last))))
	} else {
		log.Info().Str("input", v.input).Str("stage", v.stage).Int64("done", v.last.Done).Int64("total", v.last.Total).
			Str("took", duration(took)).Msg(v.last.Detail)
	}
	v.stage = ""
}

// draw redraws the live line of the current stage.
func (v *crawlView) draw() {
	if v.term == nil || v.stage == "" {
		return
	}
	v.out.status(v.fit(fmt.Sprintf("  %-8s %7s  %s", v.stage, duration(time.Since(v.since)), summary(v.last))))
}

// close ends the last stage and stops the redraw. A second call does nothing.
func (v *crawlView) close() {
	v.once.Do(func() {
		if v.stop != nil {
			close(v.stop)
			<-v.done
		}
	})
	v.mu.Lock()
	defer v.mu.Unlock()
	v.end()
	v.input = ""
}

// fit cuts s to the terminal's width, so the line never wraps and \r redraws it.
func (v *crawlView) fit(s string) string {
	width := 100
	if w, _, err := term.GetSize(int(v.term.Fd())); err == nil && w > 0 { //nolint:gosec // a terminal's descriptor fits an int
		width = w
	}
	if utf8.RuneCountInString(s) < width {
		return s
	}
	r := []rune(s)
	return string(r[:max(0, width-2)]) + "…"
}

// summary is a progress report's counts and detail: "450/1000 45%  commits 12, ...".
// git's fetch lines carry their own counts.
func summary(p crawl.Progress) string {
	var counts string
	switch {
	case p.Stage == crawl.StageFetch:
	case p.Total > 0:
		counts = fmt.Sprintf("%d/%d %d%%", p.Done, p.Total, p.Done*100/p.Total)
	case p.Done > 0:
		counts = fmt.Sprint(p.Done)
	}
	return strings.TrimSpace(counts + "  " + p.Detail)
}

// duration is d to a tenth of a second under a minute, to the second above.
func duration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return d.Round(time.Second).String()
}
