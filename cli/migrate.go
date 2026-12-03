package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/config"

	// Every adapter kind ahto opens from the adapters section of its config.
	_ "github.com/inorbithr/ahto/src/adapters/clickhouse"
	_ "github.com/inorbithr/ahto/src/adapters/duckdb"
	_ "github.com/inorbithr/ahto/src/adapters/parquet"
	_ "github.com/inorbithr/ahto/src/adapters/postgres"
)

// MigrateCommand runs the schema migrations of the adapters in the config: the SQL
// files of migrations/<kind>, embedded in the binary, run by goose. A kind with no
// migrations (parquet) is listed and skipped.
func MigrateCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "migrate",
		Usage:       "run the schema migrations of the configured databases",
		Description: "Each adapter kind's migrations are in migrations/<kind>, embedded in the binary.",
		Category:    "Gateway",
		Commands: []*ucli.Command{
			{
				Name:      "status",
				Usage:     "list every migration of each adapter and whether it ran",
				ArgsUsage: "[adapter ...]",
				Action: func(ctx context.Context, cmd *ucli.Command) error {
					t := table{Header: []string{"ADAPTER", "KIND", "MIGRATION", "STATE", "APPLIED"}}
					err := withAdapters(func(ctx context.Context, _ io.Writer, m *adapters.Migrator, kind string) error {
						st, err := m.Status(ctx)
						if err != nil {
							return err
						}
						if len(st) == 0 {
							t.Rows = append(t.Rows, []string{m.Name(), kind, "-", "no migrations", "-"})
						}
						for _, s := range st {
							state, at := "pending", "-"
							if s.Applied {
								state, at = "applied", s.AppliedAt.UTC().Format(time.RFC3339)
							}
							t.Rows = append(t.Rows, []string{m.Name(), kind, s.Name, state, at})
						}
						return nil
					})(ctx, cmd)
					return errors.Join(err, writeTable(cmd.Root().Writer, t))
				},
			},
			{
				Name:      "up",
				Usage:     "apply every pending migration of each adapter",
				ArgsUsage: "[adapter ...]",
				Action: withAdapters(func(ctx context.Context, w io.Writer, m *adapters.Migrator, kind string) error {
					if !m.Has() {
						_, err := fmt.Fprintf(w, "%s (%s): no migrations\n", m.Name(), kind)
						return err
					}
					res, err := m.Up(ctx)
					for _, r := range res {
						_, _ = fmt.Fprintf(w, "%s (%s): applied %s in %s\n", m.Name(), kind, r.Name, r.Duration.Round(time.Millisecond))
					}
					if err != nil {
						return err
					}
					if len(res) == 0 {
						v, err := m.Version(ctx)
						if err != nil {
							return err
						}
						_, err = fmt.Fprintf(w, "%s (%s): up to date at version %d\n", m.Name(), kind, v)
						return err
					}
					return nil
				}),
			},
			{
				Name:      "down",
				Usage:     "roll back the latest applied migration of one adapter",
				ArgsUsage: "<adapter>",
				Action: func(ctx context.Context, cmd *ucli.Command) error {
					if cmd.Args().Len() != 1 {
						return errors.New("migrate down rolls back one adapter: name it")
					}
					return withAdapters(func(ctx context.Context, w io.Writer, m *adapters.Migrator, kind string) error {
						r, err := m.Down(ctx)
						switch {
						case err != nil:
							return err
						case r == nil:
							_, err = fmt.Fprintf(w, "%s (%s): nothing to roll back\n", m.Name(), kind)
						default:
							_, err = fmt.Fprintf(w, "%s (%s): rolled back %s in %s\n", m.Name(), kind, r.Name, r.Duration.Round(time.Millisecond))
						}
						return err
					})(ctx, cmd)
				},
			},
			{
				Name:        "create",
				Usage:       "write the next migration of a kind into <dir>/<kind>",
				Description: "For the source tree.",
				ArgsUsage:   "<kind> <name>",
				Flags: []ucli.Flag{
					&ucli.StringFlag{Name: "dir", Value: "migrations", Usage: "the migrations directory of the source tree"},
				},
				Action: func(_ context.Context, cmd *ucli.Command) error {
					if cmd.Args().Len() != 2 {
						return errors.New("migrate create needs a kind and a name, for example: migrate create postgres add_orders")
					}
					path, err := adapters.CreateMigration(cmd.String("dir"), cmd.Args().Get(0), cmd.Args().Get(1))
					if err != nil {
						return err
					}
					_, err = fmt.Fprintf(cmd.Root().Writer, "created %s\n", path)
					return err
				},
			},
		},
	}
}

// withAdapters opens the adapters the arguments name (all of them when none is
// named), without the others, and runs do on the migrator of each, in name order.
func withAdapters(do func(context.Context, io.Writer, *adapters.Migrator, string) error) ucli.ActionFunc {
	return func(ctx context.Context, cmd *ucli.Command) error {
		cfg, _ := config.FromContext[Settings](ctx)
		names := cmd.Args().Slice()
		if len(names) == 0 {
			names = cfg.Adapters.Names()
		}
		if len(names) == 0 {
			return errors.New("the config has no adapters: add an adapters section")
		}
		var only adapters.Settings
		for _, name := range names {
			e, ok := cfg.Adapters.Entry(name)
			if !ok {
				return fmt.Errorf("no adapter has the name %q (configured: %v)", name, cfg.Adapters.Names())
			}
			if err := only.Set(name, e.Kind, e.Options); err != nil {
				return err
			}
		}
		set, err := only.Open(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = set.Close() }()
		var errs []error
		for _, name := range set.Names() {
			e, _ := only.Entry(name)
			m, err := set.Migrator(name)
			if err == nil {
				err = do(ctx, cmd.Root().Writer, m, e.Kind)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("adapters.%s (%s): %w", name, e.Kind, err))
			}
		}
		return errors.Join(errs...)
	}
}
