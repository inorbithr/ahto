package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/restartlog"
)

// serve started four times with no clean stop between (a kill each time) logs one ERR line on the
// fourth and carries restarts_recent for GetInfo and /healthz; a clean stop resets it.
func TestServeRestartLoop(t *testing.T) {
	var logs bytes.Buffer
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)
	log.Logger = zerolog.New(&logs)
	var cfg Settings
	cfg.Lake.Dir = filepath.Join(t.TempDir(), "share", "lake")

	var ctx context.Context
	for i := range 4 {
		logs.Reset()
		var run *restartlog.Run
		ctx, run = beginRestarts(t.Context(), cfg, "")
		if got := restartsFrom(ctx).Recent; got != i {
			t.Fatalf("start %d: restarts_recent %d, want %d", i+1, got, i)
		}
		if i < 3 {
			run.Abandon()
		}
	}
	if n := strings.Count(logs.String(), `"level":"error"`); n != 1 || !strings.Contains(logs.String(), "startup: restarted 4 times in 10 minutes without a clean stop; last run lived") {
		t.Errorf("fourth start logged %q", logs.String())
	}
	if restartsFrom(ctx).LastUncleanText() == "" {
		t.Error("no last_unclean_stop after a loop")
	}

	_, run := beginRestarts(t.Context(), cfg, "")
	if err := run.Stop(); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	ctx, run = beginRestarts(t.Context(), cfg, "")
	defer run.Abandon()
	if r := restartsFrom(ctx); r.Recent != 0 || r.LastUncleanText() != "" || logs.Len() != 0 {
		t.Errorf("after a clean stop: %+v, log %q", r, logs.String())
	}
}
