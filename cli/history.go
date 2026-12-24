package cli

import (
	"context"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	historystore "github.com/inorbithr/ahto/src/history"
	"github.com/inorbithr/ahto/src/safego"
)

// historyService is the history store's service (package history, atlas/rfc/0053). Only
// `ahto serve` opens the file, and only with history.enabled and no public mode; any other
// gateway answers that history is off.
func historyService(ctx context.Context, cmd *ucli.Command, cfg Settings) (*historystore.Server, func()) {
	if cmd.Name != "serve" || !cfg.History.Enabled || cfg.Public {
		return historystore.NewServer(nil, cfg.History), func() {}
	}
	cfg.History.Limits = storeLimits(cfg)
	st, err := historystore.Open(ctx, cfg.History, historystore.Options{})
	if err != nil {
		log.Warn().Err(err).Msg("the history store is not open; history is off")
		return historystore.NewServer(nil, cfg.History), func() {}
	}
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	safego.Go("history end", func() { defer close(done); st.Run(runCtx) })
	return historystore.NewServer(st, cfg.History), func() {
		stop()
		<-done
		if err := st.Close(); err != nil {
			log.Warn().Err(err).Msg("closing the history store")
		}
	}
}
