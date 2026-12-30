package cli

import (
	"context"
	"fmt"

	ucli "github.com/urfave/cli/v3"

	checkrun "github.com/inorbithr/ahto/src/check"
)

// CheckCommand is `ahto check`: the repository's checks with their passes remembered
// (src/check). The front answers it before the engine starts; this is the same command
// when the engine is run directly.
func CheckCommand() *ucli.Command {
	return &ucli.Command{
		Name:            "check",
		Usage:           "run the repository's checks, skipping the unchanged ones",
		Description:     "The checks are in ci/checks.json. A check whose inputs did not change since its last pass is skipped.",
		Category:        "Tools",
		SkipFlagParsing: true,
		Commands:        []*ucli.Command{checkAffectedCommand(), checkOutsideCommand()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if code := checkrun.Main(ctx, cmd.Args().Slice(), cmd.Root().Writer, cmd.Root().ErrWriter); code != 0 {
				return ucli.Exit(fmt.Sprintf("ahto check: exit %d", code), code)
			}
			return nil
		},
	}
}
