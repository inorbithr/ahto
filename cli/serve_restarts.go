package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/restartlog"
)

// restartsKey carries the restart report from `serve` to the gateway's options.
type restartsKey struct{}

// restartsPath is the restart record beside the lake folder (like the write token).
func restartsPath(lakeDir string) string {
	if lakeDir == "" {
		lakeDir = lake.DefaultDir()
	}
	if lakeDir == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(lakeDir), restartlog.File)
}

// beginRestarts notes this start of `serve` in the restart record, logs one ERR line when
// it follows a restart loop (restartlog.Report.Message), and returns a context that carries
// the report for GetInfo and /healthz. The Run is nil when there is no data folder.
func beginRestarts(ctx context.Context, cfg Settings) (context.Context, *restartlog.Run) {
	path := restartsPath(cfg.Lake.Dir)
	if path == "" {
		return ctx, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		log.Warn().Err(err).Msg("startup: cannot keep the restart record")
		return ctx, nil
	}
	run, rep, err := restartlog.Begin(path, restartlog.Options{Linux: runtime.GOOS == "linux"})
	if err != nil {
		log.Warn().Err(err).Str("path", path).Msg("startup: cannot write the restart record")
	}
	switch {
	case rep.Loop:
		log.Error().Int("restarts_recent", rep.Recent).Str("last_unclean_stop", rep.LastUncleanText()).Msg(rep.Message())
	case rep.Unclean():
		log.Warn().Int("restarts_recent", rep.Recent).Str("last_unclean_stop", rep.LastUncleanText()).Msg("startup: the last run ended with no clean stop")
	}
	run.Beat()
	return context.WithValue(ctx, restartsKey{}, rep), run
}

// restartsFrom is the report beginRestarts put in ctx; zero when serve did not.
func restartsFrom(ctx context.Context) restartlog.Report {
	r, _ := ctx.Value(restartsKey{}).(restartlog.Report)
	return r
}
