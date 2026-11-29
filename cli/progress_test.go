package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/crawl"
)

// A log line written under a status line clears it first and draws it again after.
func TestStatusWriter(t *testing.T) {
	var b bytes.Buffer
	s := newStatusWriter(&b)
	s.println("plain")
	s.status("  fetch 1.0s")
	s.status("  fetch 1.0s") // the same line again writes nothing
	s.println("log line")
	s.status("")
	want := "plain\n" + "\r\x1b[K  fetch 1.0s" + "\r\x1b[Klog line\n  fetch 1.0s" + "\r\x1b[K"
	if b.String() != want {
		t.Errorf("wrote %q, want %q", b.String(), want)
	}
}

func TestSummaryAndDuration(t *testing.T) {
	for _, c := range []struct {
		p    crawl.Progress
		want string
	}{
		{crawl.Progress{Stage: crawl.StageRead, Done: 450, Total: 1000, Detail: "12 commits"}, "450/1000 45%  12 commits"},
		{crawl.Progress{Stage: crawl.StageList, Done: 7}, "7"},
		{crawl.Progress{Stage: crawl.StageFetch, Done: 1, Total: 3, Detail: "Receiving objects:  33% (1/3)"}, "Receiving objects:  33% (1/3)"},
		{crawl.Progress{Stage: crawl.StageWrite, Detail: "snapshot"}, "snapshot"},
	} {
		if got := summary(c.p); got != c.want {
			t.Errorf("summary(%+v) = %q, want %q", c.p, got, c.want)
		}
	}
	for d, want := range map[time.Duration]string{
		1500 * time.Millisecond:               "1.5s",
		90*time.Second + 400*time.Millisecond: "1m30s",
	} {
		if got := duration(d); got != want {
			t.Errorf("duration(%s) = %q, want %q", d, got, want)
		}
	}
}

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
