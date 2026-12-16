package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol/clientidem"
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
// the report for GetInfo and /healthz. listen is the address serve binds, which a client
// command beside it reads (gatewayListen). The Run is nil when there is no data folder.
func beginRestarts(ctx context.Context, cfg Settings, listen string) (context.Context, *restartlog.Run) {
	path := restartsPath(cfg.Lake.Dir)
	if path == "" {
		return ctx, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		log.Warn().Err(err).Msg("startup: cannot keep the restart record")
		return ctx, nil
	}
	run, rep, err := restartlog.Begin(path, restartlog.Options{Linux: runtime.GOOS == "linux", Listen: listen})
	if err != nil {
		log.Warn().Err(err).Str("path", path).Msg("startup: cannot write the restart record")
	}
	switch {
	case rep.Loop:
		log.Error().Int("restarts_recent", rep.Recent).Str("last_unclean_stop", rep.LastUncleanText()).Msg(rep.Message())
	case rep.Unclean():
		log.Warn().Int("restarts_recent", rep.Recent).Str("last_unclean_stop", rep.LastUncleanText()).Str("cause", rep.Cause()).Msg("startup: the last run ended with no clean stop")
	}
	run.Beat()
	return context.WithValue(ctx, restartsKey{}, rep), run
}

// restartsFrom is the report beginRestarts put in ctx; zero when serve did not.
func restartsFrom(ctx context.Context) restartlog.Report {
	r, _ := ctx.Value(restartsKey{}).(restartlog.Report)
	return r
}

// recordedListen is the address the running gateway on this machine wrote in its record.
func recordedListen(cfg Settings) string {
	if p := restartsPath(cfg.Lake.Dir); p != "" {
		return restartlog.RecordedListen(p, time.Now(), processAlive)
	}
	return ""
}

// dialFailed is the one line for a gateway that did not answer: where it was dialed and how
// to name another address.
func dialFailed(addr string, err error) error {
	if _, ok := clientidem.OutcomeKey(err); ok {
		return plain(err) // the gateway answered some time ago and the write is unknown: plain adds the hint
	}
	return &gatewayDown{err: fmt.Errorf("the gateway at %s did not answer; start it with `ahto serve`, or if it was started on another address name it with --listen <host:port> or AHTO_PROTOCOL_LISTEN: %w", addr, plain(err)), why: plain(err).Error()}
}

// gatewayDown is a gateway that did not answer (dialFailed), so a caller that can wait for it
// (ahto mcp-proxy) tells it from one that answered with a refusal. Its text is the one line
// dialFailed always gave.
type gatewayDown struct {
	err  error
	why  string // the short reason, for a status line
	sent bool   // the request may have reached the gateway before it went away
}

func (d *gatewayDown) Error() string { return d.err.Error() }
func (d *gatewayDown) Unwrap() error { return d.err }
