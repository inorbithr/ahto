package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/ui"
	"github.com/inorbithr/ahto/src/upgrade"
)

// errNotOurs is what `ahto install-check` returns when the file is not a dev build's to replace.
var errNotOurs = errors.New("not replaced")

// InstallCheckCommand is the hidden "install-check <path>": scripts/install.sh asks it, with
// the build it just made, whether it may replace the ahto at <path>. It exits 0 when the file
// is missing or an earlier build from source, and 1, saying why, for a release (stable or
// edge), a package-managed binary (the same tests `ahto upgrade` uses), a directory, or a file
// whose version it cannot read: it does not replace what it cannot identify.
func InstallCheckCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "install-check",
		Usage:     "say whether a build from source may replace the ahto at a path",
		ArgsUsage: "<path>",
		Category:  "Look after ahto",
		Hidden:    true,
		Action: func(_ context.Context, cmd *ucli.Command) error {
			path := cmd.Args().First()
			if path == "" {
				return errors.New("install-check needs the path of the ahto to replace")
			}
			fi, err := os.Stat(path)
			if errors.Is(err, fs.ErrNotExist) {
				return nil // an empty slot is ours to fill
			} else if err != nil {
				return err
			}
			if fi.IsDir() {
				_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "%s is not replaced: it is a directory\n", ui.Clean(path))
				return errNotOurs
			}
			if why, no := upgrade.NotOurs(upgrade.Resolve(path), upgrade.BinaryVersion(path), upgrade.DpkgInfo); no {
				_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "%s is not replaced: %s\n", ui.Clean(path), why)
				return errNotOurs
			}
			return nil
		},
	}
}
