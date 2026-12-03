package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/ui"
)

// Off a terminal the view draws no live line and close is safe twice.
func TestCrawlViewOffTerminal(t *testing.T) {
	var b bytes.Buffer
	v := newCrawlView(&b)
	v.report(crawl.Progress{Input: "x", Stage: crawl.StageFetch, Detail: "Receiving objects"})
	v.report(crawl.Progress{Input: "x", Stage: crawl.StageKeep})
	v.close()
	v.close()
	if bytes.Contains(b.Bytes(), []byte("\x1b[K")) {
		t.Errorf("drew a live line off a terminal: %q", b.String())
	}
}

// Off a terminal a long stage logs its progress between its start and its end.
func TestCrawlViewLogsProgress(t *testing.T) {
	var logs bytes.Buffer
	old, oldEvery := log.Logger, logEvery
	log.Logger, logEvery = zerolog.New(&logs), 0
	t.Cleanup(func() { log.Logger, logEvery = old, oldEvery })

	v := newCrawlView(io.Discard)
	v.report(crawl.Progress{Input: "x", Stage: crawl.StageBlobs, Total: 10, Detail: "blobs"})
	v.report(crawl.Progress{Input: "x", Stage: crawl.StageBlobs, Done: 4, Total: 10, Detail: "4 of 10 blobs"})
	v.close()
	for _, want := range []string{`"stage":"blobs","done":4,"total":10`, `"message":"4 of 10 blobs"`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("the log lacks %s:\n%s", want, logs.String())
		}
	}
}

// With --progress=json the view writes one progress event per report and a phase_end when
// a stage ends, and a reader that knows only v1 parses them.
func TestCrawlViewJSON(t *testing.T) {
	var b bytes.Buffer
	v := newCrawlView(ui.New(&b, ui.Options{Mode: ui.JSON}))
	v.report(crawl.Progress{Input: "x", Stage: crawl.StageRead, Done: 1, Total: 4})
	v.report(crawl.Progress{Input: "x", Stage: crawl.StageWrite})
	v.close()
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 4 || !strings.Contains(lines[1], `"event":"phase_end"`) || !strings.Contains(lines[3], `"phase":"write","status":"ok"`) {
		t.Fatalf("lines = %q", lines)
	}
	if e, ok := ui.Decode([]byte(lines[0])); !ok || e.Phase != "read" || e.Done != 1 || e.Total != 4 || e.Scope != "x" {
		t.Errorf("decoded %+v %v", e, ok)
	}
}
