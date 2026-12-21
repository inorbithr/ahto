package cli

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"strconv"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/buildinfo"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/identity/provider"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/ui"
	"github.com/inorbithr/ahto/src/upgrade"
)

// component is one line of `ahto version`; buildinfo.Field is the same shape.
type component = buildinfo.Field

// VersionCommand returns the "version" command: ahto, Go, Git, the linked DuckDB, the
// lake schema version and how the binary was built.
func VersionCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "version",
		Usage:    "print the versions of ahto, Go, Git, DuckDB and the lake schema",
		Category: "Look after ahto",
		Flags:    []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			cs := versions(ctx, cmd.Root().Version, cfg.Lake.Git)
			cs = append(cs, component{Name: "sso", Version: "google secret: " + cfg.Identity.SSO.Google.SecretSource(provider.NameGoogle)})
			t := table{Header: []string{"COMPONENT", "VERSION"}}
			for _, c := range cs {
				t.Rows = append(t.Rows, []string{c.Name, c.Version})
			}
			if err := printRecords(cmd, cs, nil, t); err != nil {
				return err
			}
			warnSourceBuild(cmd.Root().ErrWriter, cmd.Root().Version, cmd.String("output"))
			return nil
		},
	}
}

// warnSourceBuild writes the warning to w, the stderr of the command, when w is a terminal:
// `ahto version > file` keeps it, `2> log` does not.
func warnSourceBuild(w io.Writer, version, output string) {
	if m := sourceBuildWarning(version, output, ui.Terminal(w) != nil); m != "" {
		_, _ = fmt.Fprintln(w, m)
	}
}

// sourceBuildWarning is the one line `ahto version` adds on a terminal when this ahto is a
// build from source, not a release (#1642). terminal is whether stderr, where the line goes,
// is one: empty for a release, for -o json and when stderr is a file or a pipe.
func sourceBuildWarning(version, output string, terminal bool) string {
	if upgrade.IsRelease(version) || output != "text" || !terminal {
		return ""
	}
	return "warning: this ahto is a build from source (" + ui.Clean(version) + "); `ahto doctor` lists every ahto on PATH, `ahto update --force` installs the newest release"
}

func versions(ctx context.Context, ahto string, gs git.Settings) []component {
	gitV := "not found"
	if r, err := git.NewRunner(gs, git.Target{}); err == nil {
		if v, err := r.Version(ctx); err == nil {
			gitV = v.String()
		}
	}
	duckV, err := duckDBVersion(ctx)
	if err != nil {
		duckV = "error: " + err.Error()
	}
	cs := []component{
		{Name: "ahto", Version: ahto},
		{Name: "go", Version: runtime.Version()},
		{Name: "git", Version: gitV},
		{Name: "duckdb", Version: duckV},
		{Name: "lake schema", Version: strconv.Itoa(lake.SchemaVersion)},
		{Name: "platform", Version: runtime.GOOS + "/" + runtime.GOARCH},
		{Name: "cgo", Version: buildinfo.CGO()},
	}
	// RFC 0054: new entries go after the old ones, in the same shape, so a reader that looks
	// an entry up by name, or reads the first seven, is unaffected.
	return append(cs, buildinfo.Fields(ahto)...)
}
