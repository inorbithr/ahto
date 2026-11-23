package cli

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/0x19/ahto/src/adapters"
	"github.com/0x19/ahto/src/config"
	"github.com/0x19/ahto/src/lake"
	"github.com/0x19/ahto/src/protocol"
)

// Settings is what the ahto command line loads: the base config and one section per
// part of the system.
type Settings struct {
	config.Config `yaml:",inline"`

	// Protocol is the gateway.
	Protocol protocol.Settings `yaml:"protocol"`

	// Adapters are the databases and files ahto reads and writes, by name; see
	// package adapters. `ahto migrate` runs their schema migrations.
	Adapters adapters.Settings `yaml:"adapters"`

	// Lake is where crawled repositories are kept; see package lake.
	Lake lake.Settings `yaml:"lake"`
}

// SetDefaults fills the settings env starts from.
func (s *Settings) SetDefaults(env config.Environment) {
	s.Config.SetDefaults(env)
	s.Protocol.SetDefaults()
	s.Lake.SetDefaults()
}

// Validate reports every problem of the settings.
func (s Settings) Validate() error {
	return errors.Join(s.Config.Validate(), s.Protocol.Validate(), s.Adapters.Validate(), s.Lake.Validate())
}

// gateway builds the gateway from the settings in the context.
func gateway(ctx context.Context, cmd *ucli.Command) (*protocol.Gateway, error) {
	cfg, _ := config.FromContext[Settings](ctx)
	if cmd.IsSet("listen") {
		cfg.Protocol.Listen = cmd.String("listen")
	}
	return protocol.New(ctx, cfg.Protocol, protocol.Options{
		Version:     cmd.Root().Version,
		Environment: string(cfg.Env),
		Logger:      log.Logger,
	})
}

// ServeCommand returns the "serve" command, which runs the gateway until interrupted.
func ServeCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "serve",
		Usage: "run the gateway: MCP, JSON-RPC, WebSocket, GraphQL, MQTT, gRPC, OpenAPI and the REST routes of every backend on one port, with no authentication",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "listen", Usage: "host:port to bind (or protocol.listen; default " + protocol.DefaultListen + ")"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			g, err := gateway(ctx, cmd)
			if err != nil {
				return err
			}
			defer g.Close()
			return protocol.Serve(ctx, g)
		},
	}
}

// MCPToolsCommand returns the "mcp-tools" command, which prints the MCP tool table as
// JSON without serving it.
func MCPToolsCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "mcp-tools",
		Usage: "print the MCP tools the gateway would list, as JSON",
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			g, err := gateway(ctx, cmd)
			if err != nil {
				return err
			}
			defer g.Close()
			out, err := json.MarshalIndent(map[string]any{
				"server": map[string]string{"name": protocol.ServerName, "version": cmd.Root().Version},
				"tools":  g.Tools(),
			}, "", "  ")
			if err != nil {
				return err
			}
			_, err = cmd.Root().Writer.Write(append(out, '\n'))
			return err
		},
	}
}
