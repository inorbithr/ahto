package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
)

// check is one line of `ahto doctor`.
type check struct {
	Name    string         `json:"name"`
	Level   git.CheckLevel `json:"level"`
	Message string         `json:"message"`
}

// DoctorCommand returns the "doctor" command, which checks what ahto needs: Git, the
// lake directory and the linked DuckDB. It fails when a check is an error; a warning
// does not fail it.
func DoctorCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "doctor",
		Usage:    "check Git, the lake and the linked DuckDB",
		Category: "Look after ahto",
		Flags:    []ucli.Flag{outputFlag()},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			checks := doctor(ctx, cfg.Lake)
			t := table{Header: []string{"CHECK", "RESULT", "DETAIL"}}
			failed := 0
			for _, c := range checks {
				t.Rows = append(t.Rows, []string{c.Name, string(c.Level), c.Message})
				if c.Level == git.CheckError {
					failed++
				}
			}
			if err := printRecords(cmd, checks, nil, t); err != nil {
				return err
			}
			if failed > 0 {
				return fmt.Errorf("doctor: %d of %d checks failed", failed, len(checks))
			}
			return nil
		},
	}
}

// doctor runs every check.
func doctor(ctx context.Context, s lake.Settings) []check {
	return []check{checkGit(ctx, s.Git), checkLake(s.Dir), checkDuckDB(ctx)}
}

func checkGit(ctx context.Context, s git.Settings) check {
	c := check{Name: "git"}
	r, err := git.NewRunner(s, git.Target{})
	var v git.Version
	if err == nil {
		v, err = r.Version(ctx)
	}
	if err != nil {
		c.Level, c.Message = git.CheckError, fmt.Sprintf("%s: %v", s.Binary, err)
		return c
	}
	c.Level, c.Message = git.CheckVersion(v)
	return c
}

func checkLake(dir string) check {
	c := check{Name: "lake", Level: git.CheckOK, Message: dir}
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c.Message = dir + " (not created yet; the first crawl creates it)"
	case err != nil:
		c.Level, c.Message = git.CheckError, err.Error()
	case !fi.IsDir():
		c.Level, c.Message = git.CheckError, dir+" is not a directory"
	}
	return c
}

func checkDuckDB(ctx context.Context) check {
	c := check{Name: "duckdb"}
	v, err := duckDBVersion(ctx)
	if err != nil {
		c.Level, c.Message = git.CheckError, err.Error()
		return c
	}
	c.Level, c.Message = git.CheckOK, "DuckDB "+v+" linked"
	return c
}

// duckDBVersion opens a DuckDB database in memory and asks its version.
func duckDBVersion(ctx context.Context) (string, error) {
	var s duckdb.Settings
	s.SetDefaults()
	db, err := duckdb.Open(ctx, s)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	return db.Version(ctx)
}
