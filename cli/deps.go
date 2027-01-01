package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	checkrun "github.com/inorbithr/ahto/src/check"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/depwatch"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/workspace"
)

// DepsCommand returns the "deps" command group: the versions the registries list and the
// updates ahto would propose (atlas/rfc/0027), the same data as the DepsService, and the
// train those updates make, built and checked in a scratch export (apply --dry-run).
// Nothing is written to a repository or pushed.
func DepsCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "deps",
		Usage: "plan dependency updates from the versions the registries list",
		Description: "Go modules and npm packages from the manifests, GitHub Actions from the workflows and mise tools from mise.toml. " +
			"The cooldown comes from .ahto/deps.yaml, else .github/dependabot.yml, else 7 days.",
		Category: "Ask the lake",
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
			{
				Name: "apply", Usage: "build the update train in a scratch export and check it", ArgsUsage: "[repo]",
				Description: "Takes the updates past their cooldown (majors are held, each is its own item), applies each with the ecosystem's tool " +
					"(go get and go mod tidy, pnpm update --lockfile-only --ignore-scripts, mise.toml and mise lock, the workflows' uses: pins), " +
					"one commit each, in an export of the repository's head, and runs the checks of ci/checks.json whose inputs changed. " +
					"A failing batch is split in halves until the update that breaks it is found. " +
					"The tools and checks run with CI set and no token in their environment. Only --dry-run is built: nothing is pushed.",
				Flags: []ucli.Flag{outputFlag(),
					&ucli.BoolFlag{Name: "dry-run", Usage: "build and check the train locally; required (the push and the pull request are not built yet)"},
					&ucli.BoolFlag{Name: "each", Usage: "also try every update alone first, to measure each"},
					&ucli.BoolFlag{Name: "keep", Usage: "keep the export and print its path"},
					&ucli.BoolFlag{Name: "diff", Usage: "print the train's diff"},
					&ucli.StringFlag{Name: "checks", Usage: "the checks file in the repository", Value: "ci/checks.json"},
					&ucli.IntFlag{Name: "jobs", Aliases: []string{"j"}, Usage: "checks to run at once; default the number of CPUs in CI, a quarter of them elsewhere", Value: checkrun.DefaultJobs()},
				},
				Action: depsApply,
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
	return withEngine(ctx, func(ls []*lake.Lake, e *query.Engine) error {
		c, err := crawl.LoadCatalog(ls...)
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
			t, why, err := depsTarget(ctx, ls, e, row, at)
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
func depsTarget(ctx context.Context, ls []*lake.Lake, e *query.Engine, row lake.RepositoryRow, at string) (depwatch.Target, []string, error) {
	r, err := e.Repo(row)
	if err != nil {
		return depwatch.Target{}, nil, err
	}
	s := &scope{lakes: ls, engine: e, repo: r}
	commit, err := s.at(ctx, at, "commit")
	if err != nil {
		return depwatch.Target{}, nil, err
	}
	read := func(oid git.OID, most int64) ([]byte, error) { return s.blobUpTo(ctx, oid, most) }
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

// depsApply builds the train of one repository (RFC 0027, chunk 2): it plans from the
// lake, then closes it and works in an export that borrows the mirror's objects.
func depsApply(ctx context.Context, cmd *ucli.Command) error {
	if !cmd.Bool("dry-run") {
		return errors.New("only --dry-run is built: ahto does not push the train or open its pull request yet (RFC 0027, chunk 3)")
	}
	if cmd.Args().Len() > 1 {
		return errors.New("apply takes one repository")
	}
	o := depwatch.ApplyOptions{Checks: cmd.String("checks"), Jobs: cmd.Int("jobs"), Each: cmd.Bool("each"), Out: cmd.Root().ErrWriter}
	err := withEngine(ctx, func(ls []*lake.Lake, e *query.Engine) error {
		c, err := crawl.LoadCatalog(ls...)
		if err != nil {
			return err
		}
		row, err := c.Select(cmd.Args().First(), "repository")
		if err != nil {
			return err
		}
		tg, _, err := depsTarget(ctx, ls, e, row, "")
		if err != nil {
			return err
		}
		rows, err := e.PackageVersions(ctx)
		if err != nil {
			return err
		}
		res := depwatch.Plan(tg, depwatch.NewIndex(rows), time.Now())
		if len(res.Unknown) > 0 {
			_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "%d dependencies not read by a sync yet; run `ahto deps sync`\n", len(res.Unknown))
		}
		o.Repo, o.Commit, o.Updates = tg.Repo, git.OID(tg.Commit), res.Updates
		if o.Source, err = e.MirrorDir(row.RepoID); err != nil {
			return err
		}
		runner, err := git.NewRunner(ls[0].Settings().Git, git.Target{})
		if err != nil {
			return err
		}
		o.Workspace = workspace.New(runner, 0)
		return nil
	})
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "ahto-deps-")
	if err != nil {
		return err
	}
	o.Dir = filepath.Join(tmp, "export")
	if cmd.Bool("keep") {
		_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "export: %s\n", o.Dir)
	} else {
		defer func() { _ = os.RemoveAll(tmp) }()
	}
	rep, err := depwatch.Apply(ctx, o)
	if err != nil {
		return err
	}
	t := table{Header: []string{"ECOSYSTEM", "NAME", "FROM", "TO", "KIND"}}
	for _, u := range rep.Train {
		t.Rows = append(t.Rows, []string{u.Ecosystem, u.Name, u.From, u.To, u.Kind})
	}
	if !textOutput(cmd) {
		return printRecords(cmd, rep.Train, rep, t)
	}
	w := cmd.Root().Writer
	head := "nothing to commit"
	if rep.Head != "" {
		head = "head " + short(rep.Head)
	}
	_, _ = fmt.Fprintf(w, "%s: train of %d updates on %s, %s (%.1fs)\n", rep.Repo, len(rep.Train), short(rep.Base), head, rep.Seconds)
	if err := printRecords(cmd, rep.Train, rep, t); err != nil {
		return err
	}
	for _, b := range rep.Breakers {
		_, _ = fmt.Fprintf(w, "breaker  %s: %s\n", b.Label(), b.Reason)
	}
	for _, u := range rep.Held {
		_, _ = fmt.Fprintf(w, "held     %s: a major, its own item\n", u.Label())
	}
	if rep.Pending > 0 {
		_, _ = fmt.Fprintf(w, "pending  %d updates still in their cooldown\n", rep.Pending)
	}
	for i, tr := range rep.Trials {
		var failed []string
		for _, c := range tr.Checks {
			if c.Outcome == "fail" {
				failed = append(failed, c.Name)
			}
		}
		verdict := "pass"
		if !tr.Pass {
			verdict = "fail " + strings.Join(failed, ", ")
		}
		what := fmt.Sprintf("%d updates", len(tr.Updates))
		if len(tr.Updates) == 1 {
			what = tr.Updates[0]
		}
		_, _ = fmt.Fprintf(w, "trial %-3d %s: applied in %.1fs, %d checks in %.1fs, %d unchanged: %s\n",
			i+1, what, tr.ApplySeconds, len(tr.Checks), tr.CheckSeconds, tr.Unchanged, verdict)
	}
	if cmd.Bool("diff") {
		_, err = fmt.Fprint(w, rep.Diff)
	}
	return err
}
