package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/depwatch"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// DepsCommand returns the "deps" command group: the versions the registries list and the
// updates ahto would propose (atlas/rfc/0027), the same data as the DepsService. It reads
// and plans only; nothing is written to a repository.
func DepsCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "deps",
		Usage: "plan dependency updates from the versions the registries list",
		Description: "Go modules and npm packages from the manifests, GitHub Actions from the workflows and mise tools from mise.toml. " +
			"The cooldown comes from .ahto/deps.yaml, else .github/dependabot.yml, else 7 days.",
		Category: "Query",
		Commands: []*ucli.Command{
			{
				Name: "sync", Usage: "read the registries for the direct dependencies of repositories",
				ArgsUsage:   "[repo...]",
				Description: "At their default branch heads; with no repository, every one. Replaces package_versions and logs the new updates in deps_shadow.",
				Action:      depsSync,
			},
			{
				Name: "outdated", Usage: "list the updates ahto would propose", ArgsUsage: "[repo]",
				Description: "From the versions the last sync read: per direct dependency the newest version past its cooldown. With no repository, every one.",
				Flags: []ucli.Flag{atFlag(), outputFlag(),
					&ucli.BoolFlag{Name: "pending", Usage: "also the updates still in their cooldown"},
				},
				Action: depsOutdated,
			},
		},
	}
}

// depsTargets reads the targets of the repositories named (every one with a snapshot
// when none) at at, with the engine still open for fn. A repository named that cannot be
// planned fails; with none named it is skipped with why.
func depsTargets(ctx context.Context, names []string, at string, fn func(*query.Engine, []depwatch.Target, [][]string, []string) error) error {
	if len(names) != 1 && at != "" {
		return errors.New("--at needs one repository")
	}
	return withEngine(ctx, func(l *lake.Lake, e *query.Engine) error {
		c, err := crawl.LoadCatalog(l)
		if err != nil {
			return err
		}
		var rows []lake.RepositoryRow
		for _, row := range c.Repos() {
			if row.RemovedRun == nil && len(names) == 0 {
				rows = append(rows, row)
			}
		}
		if len(names) > 0 {
			for _, n := range names {
				row, err := c.Select(n, "repository")
				if err != nil {
					return err
				}
				rows = append(rows, row)
			}
		}
		var (
			ts      []depwatch.Target
			bad     [][]string
			skipped []string
		)
		for _, row := range rows {
			t, why, err := depsTarget(ctx, l, e, row, at)
			if err != nil {
				if len(names) > 0 || ctx.Err() != nil {
					return err
				}
				skipped = append(skipped, row.DisplayName+": "+err.Error())
				continue
			}
			ts, bad = append(ts, t), append(bad, why)
		}
		return fn(e, ts, bad, skipped)
	})
}

// depsTarget is the target of one repository at at, from its analysis and pin files.
func depsTarget(ctx context.Context, l *lake.Lake, e *query.Engine, row lake.RepositoryRow, at string) (depwatch.Target, []string, error) {
	r, err := e.Repo(row)
	if err != nil {
		return depwatch.Target{}, nil, err
	}
	s := &scope{lake: l, engine: e, repo: r}
	commit, err := s.at(ctx, at, "commit")
	if err != nil {
		return depwatch.Target{}, nil, err
	}
	read := func(oid git.OID) ([]byte, error) { return s.blob(ctx, string(oid)) }
	a, err := r.Analyse(ctx, commit, read)
	if err != nil {
		return depwatch.Target{}, nil, err
	}
	return depwatch.Load(ctx, r, row.DisplayName, commit, a, read)
}

func depsSync(ctx context.Context, cmd *ucli.Command) error {
	o := depwatch.Options{}
	var skipped []string
	err := depsTargets(ctx, cmd.Args().Slice(), "", func(e *query.Engine, ts []depwatch.Target, _ [][]string, sk []string) error {
		o.Targets, skipped = ts, sk
		var err error
		if o.Previous, err = e.PackageVersions(ctx); err != nil {
			return err
		}
		o.Shadow, err = e.DepsShadow(ctx)
		return err
	})
	if err != nil {
		return err
	}
	l, err := openLake(ctx, lake.Write)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	rep, err := depwatch.Sync(ctx, l, o)
	if err != nil {
		return err
	}
	w := cmd.Root().Writer
	for _, s := range skipped {
		_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "skipped %s\n", s)
	}
	for _, r := range rep.Ecosystems {
		line := fmt.Sprintf("%-15s %-22s %d packages, %d versions", r.Ecosystem, r.Source, r.Packages, r.Versions)
		if r.Unchanged > 0 {
			line += fmt.Sprintf(", %d unchanged", r.Unchanged)
		}
		if r.Skipped > 0 {
			line += fmt.Sprintf(", %d skipped", r.Skipped)
		}
		if r.Failed > 0 {
			line += fmt.Sprintf(", %d failed: %s", r.Failed, strings.Join(r.Errors, "; "))
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(w, "%d versions, %d new updates proposed, manifest %d\n", rep.Versions, rep.Proposed, rep.Seq)
	return err
}

// outdatedRow is one update as `ahto deps outdated` prints it.
type outdatedRow struct {
	Repo   string `json:"repo"`
	Commit string `json:"commit"`
	depwatch.Update
}

func depsOutdated(ctx context.Context, cmd *ucli.Command) error {
	return depsTargets(ctx, cmd.Args().Slice(), cmd.String("at"), func(e *query.Engine, ts []depwatch.Target, bad [][]string, skipped []string) error {
		rows, err := e.PackageVersions(ctx)
		if err != nil {
			return err
		}
		ix, now := depwatch.NewIndex(rows), time.Now()
		var recs []outdatedRow
		t := table{Header: []string{"REPO", "ECOSYSTEM", "NAME", "FROM", "TO", "LATEST", "KIND", "ELIGIBLE"}}
		unknown := 0
		for i, tg := range ts {
			res := depwatch.Plan(tg, ix, now)
			unknown += len(res.Unknown)
			skipped = append(skipped, bad[i]...)
			for _, u := range res.Updates {
				if u.Pending && !cmd.Bool("pending") {
					continue
				}
				recs = append(recs, outdatedRow{Repo: tg.Repo, Commit: tg.Commit, Update: u})
				when := "now"
				switch {
				case u.Security:
					when = "now (security)"
				case u.Pending:
					when = day(u.Eligible.UnixMicro())
				}
				t.Rows = append(t.Rows, []string{tg.Repo, u.Ecosystem, u.Name, u.From, u.To, u.Latest, u.Kind, when})
			}
		}
		for _, s := range skipped {
			_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "skipped %s\n", s)
		}
		if unknown > 0 {
			_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "%d dependencies not read by a sync yet; run `ahto deps sync`\n", unknown)
		}
		return printRecords(cmd, recs, nil, t)
	})
}
