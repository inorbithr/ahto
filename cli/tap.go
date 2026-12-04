package cli

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/agenttap"
)

// tapRing is how many packets the agent tap keeps: a list's largest page.
const tapRing = 4096

// tapRoutes are the agent tap's routes for these settings: one per provider API the
// agents speak to, at the base URL each agent is set to, and local/<name> for every
// agent whose model is served on this machine.
func tapRoutes(s *agent.Settings) []agenttap.Route {
	routes := []agenttap.Route{
		{Name: "anthropic", Upstream: cmp.Or(s.Claude.BaseURL, agent.AnthropicAPI)},
		{Name: "openai", Upstream: cmp.Or(s.Codex.BaseURL, agent.OpenAIAPI)},
		{Name: "codex", Upstream: agent.ChatGPTAPI},
		{Name: "xai", Upstream: cmp.Or(s.Grok.BaseURL, agent.XAIAPI+"/v1")},
	}
	local := func(name string, c agent.Config) {
		if c.Local() {
			routes = append(routes, agenttap.Route{Name: agenttap.Local + "/" + name, Upstream: c.BaseURL})
		}
	}
	for _, n := range agent.Names {
		local(n, *s.Get(n))
	}
	for _, n := range slices.Sorted(maps.Keys(s.Custom)) {
		local(n, s.Custom[n])
	}
	return routes
}

// tapListen starts the agent tap --tap-listen asks for, or answers nil when it is off
// ("" or "off", or --stdio). The default port may be taken: then the gateway runs without
// the tap and says so; an address asked for by name that does not bind is an error. The
// func stops the tap.
func tapListen(ctx context.Context, cmd *ucli.Command, s *agent.Settings) (*agenttap.Tap, func(), error) {
	addr := cmd.String("tap-listen")
	if addr == "" || addr == "off" || cmd.Bool("stdio") {
		return nil, func() {}, nil
	}
	tctx, cancel := context.WithCancel(ctx)
	tap, err := agenttap.NewTap(tctx, agenttap.NewRing(tapRing), tapRoutes(s), agenttap.Options{Bodies: cmd.Bool("tap-bodies")})
	if err != nil {
		cancel()
		return nil, nil, err
	}
	stop := func() { cancel(); tap.Close() }
	bound, err := tap.Listen(tctx, addr)
	if err != nil {
		stop()
		if !cmd.IsSet("tap-listen") {
			log.Warn().Err(err).Msg("the agent tap is off")
			return nil, func() {}, nil
		}
		return nil, nil, err
	}
	log.Info().Str("addr", "http://"+bound+"/tap/").Msg("agent tap listening")
	return tap, stop, nil
}
