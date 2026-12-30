package cli

import (
	"context"
	"fmt"
	"strconv"

	ucli "github.com/urfave/cli/v3"

	checkrun "github.com/inorbithr/ahto/src/check"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/outside"
	"github.com/inorbithr/ahto/src/task"
)

// checkOutsideCommand is `ahto check outside <pull request>`: the reviewer's card of a change
// from outside (atlas/rfc/0075).
func checkOutsideCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "outside",
		Usage:     "the card of a pull request from outside: where its signs are, never its words",
		ArgsUsage: "<pull request number>",
		Description: "Reads the pull request of " + outside.Repo + " through GitHub's API, as data: nothing of it is checked out, built or run. " +
			"The rules are built from main's own commit, which the checkout must have, and run as a WASM module with no grant. " +
			"Exit 0 is clear (no rule hit, which opens nothing), 3 look closer, 4 stop.",
		Flags: []ucli.Flag{
			&ucli.BoolFlag{Name: "local-rules", Usage: "for work on the rules: build them from this checkout's files, and say so first"},
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			n, err := strconv.Atoi(cmd.Args().First())
			if err != nil || n <= 0 || cmd.Args().Len() != 1 {
				return ucli.Exit("ahto check outside: give one pull request number", 2)
			}
			root, err := checkrun.TopLevel(ctx)
			if err != nil {
				return ucli.Exit("ahto check outside: run it in a checkout of ahto", 2)
			}
			cfg, _ := config.FromContext[Settings](ctx)
			card := outside.Check(ctx, outside.Options{
				Root: root, Number: n, LocalRules: cmd.Bool("local-rules"),
				GitHub: &forge.Client{Token: task.TokenSource(cfg.Tasks.Issues, cfg.Lake.Git)},
			})
			if err := card.Write(cmd.Root().Writer); err != nil {
				return err
			}
			if code := card.Level.ExitCode(); code != 0 {
				return ucli.Exit(fmt.Sprintf("ahto check outside: %s", card.Level), code)
			}
			return nil
		},
	}
}
