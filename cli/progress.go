package cli

import (
	"io"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/ui"
)

// logEvery is how often a stage logs its progress off a terminal, so a long stage (the
// blobs of a big repository) shows it is moving in a service log.
var logEvery = time.Minute

// crawlView shows crawl.Progress on stderr through src/ui: live lines on a terminal, log
// lines (with their fields) off one, JSON events with --progress=json.
type crawlView struct{ t *ui.Tracker }

// newCrawlView starts a view on w, the command's error writer.
func newCrawlView(w io.Writer) *crawlView {
	t := ui.For(w).Track()
	t.Intro, t.LogEvery = "crawling", logEvery
	t.Log = func(e ui.Event, took time.Duration, kind string) {
		ev := log.Info().Str("input", e.Scope).Str("stage", e.Phase)
		if kind != "start" {
			ev = ev.Int64("done", e.Done).Int64("total", e.Total).Str("took", ui.Duration(took))
		}
		ev.Msg(e.Detail)
	}
	return &crawlView{t}
}

// report is the crawl.Options.Progress and syncer.RefreshOptions.Progress func. git's fetch
// lines carry their own counts, so the stage reports none.
func (v *crawlView) report(p crawl.Progress) {
	e := ui.Event{Scope: p.Input, Phase: p.Stage, Done: p.Done, Total: p.Total, Detail: p.Detail}
	if p.Stage == crawl.StageFetch {
		e.Done, e.Total = 0, 0
	}
	v.t.Report(e)
}

// close ends the last stage and stops the redraw. A second call does nothing.
func (v *crawlView) close() { v.t.Close() }
