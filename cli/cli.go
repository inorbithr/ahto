// Package cli is ahto's command line: the root command, its global flags and
// the wiring that loads the config and sets up the logger before any command
// runs. Add a command by appending to Commands in New.
package cli

import (
	"context"
	"encoding/json"
	"os"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/0x19/ahto/src/config"
	"github.com/0x19/ahto/src/logger"
)

// EnvPrefix starts every environment variable ahto reads.
const EnvPrefix = "AHTO_"

// Run builds the root command and runs it with args (os.Args).
func Run(ctx context.Context, args []string, version string) error {
	return New(version).Run(ctx, args)
}

// New returns the root command.
//
// Settings are resolved in this order, later wins: the defaults of the
// environment, the --config file, AHTO_* variables, then flags.
func New(version string) *ucli.Command {
	return &ucli.Command{
		Name:    "ahto",
		Usage:   "the ahto command line",
		Version: version,
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "env", Aliases: []string{"e"}, Usage: "environment: development, test, staging or production (or " + EnvPrefix + "ENV; default development)"},
			&ucli.StringFlag{Name: "config", Aliases: []string{"c"}, Usage: "path of a JSON config file (or " + EnvPrefix + "CONFIG)"},
			&ucli.StringFlag{Name: "log-level", Usage: "trace, debug, info, warn, error, fatal, panic or disabled (or " + EnvPrefix + "LOG_LEVEL)"},
			&ucli.StringFlag{Name: "log-format", Usage: "console or json (or " + EnvPrefix + "LOG_FORMAT)"},
		},
		Before: setup,
		Commands: []*ucli.Command{
			{
				Name:  "config",
				Usage: "print the settings in effect as JSON",
				Action: func(ctx context.Context, cmd *ucli.Command) error {
					cfg, _ := config.FromContext(ctx)
					enc := json.NewEncoder(cmd.Root().Writer)
					enc.SetIndent("", "  ")
					return enc.Encode(cfg)
				},
			},
		},
	}
}

// setup runs before every command: it loads the config, installs the logger
// and puts the config into the context for the commands.
func setup(ctx context.Context, cmd *ucli.Command) (context.Context, error) {
	env, err := config.EnvironmentFrom(EnvPrefix, nil)
	if cmd.IsSet("env") {
		env, err = config.ParseEnvironment(cmd.String("env"))
	}
	if err != nil {
		return ctx, err
	}

	var sources []config.Source
	path := cmd.String("config")
	if path == "" {
		path = os.Getenv(EnvPrefix + "CONFIG")
	}
	if path != "" {
		sources = append(sources, config.File(path))
	}
	sources = append(sources, config.Env(EnvPrefix, nil), config.Func("flags", func(_ context.Context, c *config.Config) error {
		if cmd.IsSet("log-level") {
			c.Log.Level = cmd.String("log-level")
		}
		if cmd.IsSet("log-format") {
			c.Log.Format = cmd.String("log-format")
		}
		return nil
	}))

	cfg, err := config.Load(ctx, env, sources...)
	if err != nil {
		return ctx, err
	}
	if err := logger.Setup(logger.Options{Level: cfg.Log.Level, Format: cfg.Log.Format, Output: cmd.Root().ErrWriter}); err != nil {
		return ctx, err
	}
	log.Debug().Str("env", string(cfg.Env)).Str("config_file", path).Msg("config loaded")
	return config.WithContext(ctx, cfg), nil
}
