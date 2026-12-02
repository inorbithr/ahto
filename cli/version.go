package cli

import (
	"context"
	"runtime"
	"runtime/debug"
	"strconv"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
)

// component is one line of `ahto version`.
type component struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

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
			t := table{Header: []string{"COMPONENT", "VERSION"}}
			for _, c := range cs {
				t.Rows = append(t.Rows, []string{c.Name, c.Version})
			}
			return printRecords(cmd, cs, nil, t)
		},
	}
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
	cgo := "unknown"
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "CGO_ENABLED" {
				cgo = s.Value
			}
		}
	}
	return []component{
		{"ahto", ahto},
		{"go", runtime.Version()},
		{"git", gitV},
		{"duckdb", duckV},
		{"lake schema", strconv.Itoa(lake.SchemaVersion)},
		{"platform", runtime.GOOS + "/" + runtime.GOARCH},
		{"cgo", cgo},
	}
}
