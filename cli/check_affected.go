package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	checkrun "github.com/inorbithr/ahto/src/check"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/source"
)

// checkAffectedCommand is `ahto check affected`: the tests relevant_tests finds for the
// change since the merge base with --base, run with the check environment (RFC 0042, G20).
func checkAffectedCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "affected",
		Usage: "run the tests the change since the base can reach",
		Description: "Reads the change against the merge base with --base (committed, staged, unstaged and untracked files), " +
			"asks relevant_tests at that merge base which tests reach it, and runs them: one go test per package with -run, " +
			"one pytest with the test ids. A changed test file runs whole. The lake must hold the merge base (ahto crawl).",
		Flags: []ucli.Flag{
			repoFlag(),
			&ucli.StringFlag{Name: "base", Usage: "the branch the change is against; default origin/HEAD, else main, else master"},
			&ucli.IntFlag{Name: "jobs", Aliases: []string{"j"}, Value: checkrun.DefaultJobs(), Usage: "the most test commands at a time (below 1 runs as 1); default the number of CPUs in CI, a quarter of them elsewhere"},
			&ucli.BoolFlag{Name: "dry-run", Aliases: []string{"n"}, Usage: "print the commands, run nothing"},
		},
		Action: checkAffected,
	}
}

func checkAffected(ctx context.Context, cmd *ucli.Command) error {
	out, errw := cmd.Root().Writer, cmd.Root().ErrWriter
	root, err := checkrun.TopLevel(ctx)
	if err != nil {
		return err
	}
	r := &checkrun.Repo{Dir: root}
	r.ShareMachine(max(cmd.Int("jobs"), 1))
	base := cmd.String("base")
	if base == "" {
		if base, err = r.DefaultBase(ctx); err != nil {
			return err
		}
	}
	ch, err := r.Change(ctx, base)
	if err != nil {
		return fmt.Errorf("the change against %s: %w", base, err)
	}
	changed := append(append([]string{}, ch.Paths...), ch.Untracked...)
	if ch.Diff == "" && len(ch.Untracked) == 0 {
		_, err := fmt.Fprintf(out, "ahto check affected: no change against %s\n", base)
		return err
	}
	args, err := changeArgs(ch)
	if err != nil {
		return err
	}
	args["limit"] = strconv.Itoa(function.MaxBuiltinRows)
	hits, err := affectedTests(ctx, cmd, ch.MergeBase, args)
	if err != nil {
		return fmt.Errorf("relevant_tests at %s (the merge base with %s): %w; run `ahto crawl` if the lake does not have it", short(ch.MergeBase), base, err)
	}
	if len(hits) >= function.MaxBuiltinRows {
		return fmt.Errorf("the change reaches %d tests or more; run the whole suite", function.MaxBuiltinRows)
	}
	jobs, notes := checkrun.PlanTests(root, hits, changed)
	for _, n := range notes {
		if _, err := fmt.Fprintln(errw, "ahto check affected: "+n); err != nil {
			return err
		}
	}
	if len(jobs) == 0 {
		_, err := fmt.Fprintln(out, "ahto check affected: no tests reach this change")
		return err
	}
	if cmd.Bool("dry-run") {
		for _, j := range jobs {
			if _, err := fmt.Fprintln(out, j.Line()); err != nil {
				return err
			}
		}
		return nil
	}
	start := time.Now()
	failed := 0
	for _, res := range r.RunJobs(ctx, jobs, cmd.Int("jobs"), out) {
		if res.Err != nil {
			failed++
		}
	}
	msg := fmt.Sprintf("ahto check affected: %d passed, %d failed in %s", len(jobs)-failed, failed, time.Since(start).Round(time.Millisecond))
	if failed > 0 {
		return ucli.Exit(msg, 1)
	}
	_, err = fmt.Fprintln(out, msg)
	return err
}

// changeArgs are relevant_tests' change args: the diff and the untracked files as paths,
// or every changed path when the diff has more ranges than impact reads. A change past
// that cap even as paths is refused, since the answer would be most of the tree.
func changeArgs(ch checkrun.Change) (map[string]string, error) {
	if strings.Count(ch.Diff, "\n@@ ")+len(ch.Untracked) <= source.MaxImpactRanges {
		// relevant_tests splits paths on commas and white space, so an untracked file
		// named with one would silently lose its tests.
		for _, p := range ch.Untracked {
			if strings.ContainsAny(p, ", \t\n") {
				return nil, fmt.Errorf("%q: an untracked path with a space or comma cannot be named; git add it, or run the whole suite", p)
			}
		}
		return map[string]string{"diff": ch.Diff, "paths": joinPaths(ch.Untracked)}, nil
	}
	all := append(append([]string{}, ch.Paths...), ch.Untracked...)
	if len(all) > source.MaxImpactRanges {
		return nil, fmt.Errorf("the change has more than %d files; run the whole suite", source.MaxImpactRanges)
	}
	for _, p := range all {
		if strings.ContainsAny(p, ", \t\n") {
			return nil, fmt.Errorf("%q: a path with a space or comma cannot be named in a change this large; run the whole suite", p)
		}
	}
	return map[string]string{"paths": joinPaths(all)}, nil
}

func joinPaths(ps []string) string { return strings.Join(ps, "\n") }

// affectedTests calls relevant_tests at the merge base and returns its rows.
func affectedTests(ctx context.Context, cmd *ucli.Command, at string, args map[string]string) ([]checkrun.Hit, error) {
	var hits []checkrun.Hit
	err := openBackends(ctx, cmd, "relevant_tests", func(_ *source.Server, fns *function.Server) error {
		repo, err := selectRepo(ctx, cmd)
		if err != nil {
			return err
		}
		rr, err := callRows(ctx, fns, "relevant_tests", repo, at, args)
		if err != nil {
			return err
		}
		defer rr.Release()
		rows, err := readerRows(rr)
		if err != nil {
			return err
		}
		hits = make([]checkrun.Hit, 0, len(rows))
		for _, row := range rows {
			hits = append(hits, checkrun.Hit{Path: text(row["path"]), Test: text(row["test"]), Why: text(row["why"]), Command: text(row["command"])})
		}
		return nil
	})
	return hits, err
}

// text is a row value as a string; NULL is empty.
func text(v any) string {
	s, _ := v.(string)
	return s
}
