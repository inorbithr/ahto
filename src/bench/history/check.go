package history

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/inorbithr/ahto/src/lake/lakedir"
)

// cmdCheck computes every task's truth and prints it with its margin, so a reviewer can
// see each answer and how clear it is. A task without a truth fails the check.
func cmdCheck(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	lake := fs.String("lake", lakedir.Default(), "the lake")
	tasks := fs.String("tasks", "", "the tasks (default the embedded set)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ts, err := LoadTasks(*tasks)
	if err != nil {
		return err
	}
	var bad []string
	perFamily := map[string]int{}
	for _, t := range ts {
		tr, err := TruthOf(ctx, *lake, t)
		if err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", t.ID, err))
			continue
		}
		perFamily[t.Family]++
		_, _ = fmt.Fprintf(stdout, "%-34s %-5d %-5d %s\n", t.ID, tr.Count, tr.Next, shorten(strings.Join(tr.Accept, " | "), 90))
	}
	for _, f := range Families {
		_, _ = fmt.Fprintf(stdout, "%s: %d\n", f, perFamily[f])
	}
	if len(bad) > 0 {
		return fmt.Errorf("%d tasks without a truth:\n  %s", len(bad), strings.Join(bad, "\n  "))
	}
	return nil
}

// cmdGrade grades one answer, to check the checker by hand.
func cmdGrade(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("grade", flag.ContinueOnError)
	lake := fs.String("lake", lakedir.Default(), "the lake")
	tasks := fs.String("tasks", "", "the tasks (default the embedded set)")
	id := fs.String("task", "", "the task id")
	answer := fs.String("answer", "", "the answer")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ts, err := LoadTasks(*tasks)
	if err != nil {
		return err
	}
	for _, t := range ts {
		if t.ID != *id {
			continue
		}
		tr, err := TruthOf(ctx, *lake, t)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "pass=%t accept=%s\n", Accepts(t, tr, *answer), strings.Join(tr.Accept, " | "))
		return nil
	}
	return errors.New("no such task: " + *id)
}

func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}
