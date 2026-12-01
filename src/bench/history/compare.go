package history

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
)

// Way is how the table and the closing line name an arm.
func Way(arm string) string {
	switch arm {
	case FilesGit:
		return "files+git"
	case FilesGitAhto:
		return "files+git+ahto"
	case AhtoOnly:
		return "ahto alone"
	}
	return arm
}

// perRun is what one run of an arm costs, from the full run of atlas/rfc/0031 (sonnet,
// 50 tasks, 5 seeds). An estimate uses it until the runs file has runs of its own.
var perRun = map[string]struct{ usd, seconds float64 }{
	FilesGit:     {0.023, 10},
	FilesGitAhto: {0.032, 10},
	AhtoOnly:     {0.060, 12},
}

// Estimate is what the runs still to do should cost, roughly.
type Estimate struct {
	Runs    int     // runs not yet in the runs file
	USD     float64 // their dollars
	Seconds float64 // their agent seconds, one after another
	From    string  // where the per-run numbers come from
}

// EstimateRuns counts the runs of ts not yet in o.Out and prices them per arm: by the mean
// of the arm's runs already in o.Out, or by the full run's numbers when it has none.
func EstimateRuns(o RunOptions, ts []Task) (Estimate, error) {
	todo, err := todo(o, ts)
	if err != nil {
		return Estimate{}, err
	}
	recs, err := ReadRecords(o.Out)
	if err != nil && !os.IsNotExist(err) {
		return Estimate{}, err
	}
	r := summarize(recs)
	e := Estimate{From: "the prices of the bench's full run"}
	for _, arm := range o.Arms {
		n := float64(todo[arm])
		e.Runs += todo[arm]
		if s := r.byArm[arm]; s != nil && s.runs > 0 {
			e.USD += n * s.mean(s.cost)
			e.Seconds += n * s.mean(s.seconds)
			e.From = "the runs already in " + o.Out
			continue
		}
		e.USD += n * perRun[arm].usd
		e.Seconds += n * perRun[arm].seconds
	}
	return e, nil
}

// Select is the runs of recs on ts and arms, seeds 1 to seeds: one bench run's runs out of
// a file that may hold others.
func Select(recs []Record, ts []Task, arms []string, seeds int) []Record {
	ids := map[string]bool{}
	for _, t := range ts {
		ids[t.ID] = true
	}
	var out []Record
	for _, r := range recs {
		if ids[r.Task] && contains(arms, r.Arm) && r.Seed >= 1 && r.Seed <= seeds {
			out = append(out, r)
		}
	}
	return out
}

// WriteDocument writes recs as the ahto.bench.history/v1 document, as report -json does.
func WriteDocument(path string, recs []Record, ts []Task) error {
	b, err := json.MarshalIndent(summarize(recs).document(ts), "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644) //nolint:gosec // results to share, not secrets
}

// Compare prints recs per family and overall, one row per arm: how many it got right, and
// its dollars and seconds per question. A family in families with no runs gets one line
// that says so, with none[family] as the reason when there is one. Then one line sets ahto
// alone against files and git, when both ran.
func Compare(w io.Writer, recs []Record, families []string, none map[string]string) {
	r := summarize(recs)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "family\tway\tright\t$/question\ts/question")
	row := func(label string, by func(arm string) *armStats) {
		for i, arm := range r.arms {
			s := by(arm)
			if s.runs == 0 {
				continue
			}
			if i > 0 {
				label = ""
			}
			right := 0
			for _, p := range s.tasks {
				right += passes(p)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%d/%d\t%.3f\t%.0f\n", label, Way(arm), right, s.runs, s.mean(s.cost), s.mean(s.seconds))
		}
	}
	for _, f := range families {
		ran := false
		for _, arm := range r.arms {
			ran = ran || r.of(r.byFamily, arm, f).runs > 0
		}
		if !ran {
			why := none[f]
			if why == "" {
				why = "no question"
			}
			_, _ = fmt.Fprintf(tw, "%s\tnone: %s\t\t\t\n", f, why)
			continue
		}
		row(f, func(arm string) *armStats { return r.of(r.byFamily, arm, f) })
	}
	row("all", func(arm string) *armStats { return r.byArm[arm] })
	_ = tw.Flush()
	if line := verdict(r.byArm[AhtoOnly], r.byArm[FilesGit]); line != "" {
		_, _ = fmt.Fprintln(w, "\n"+line)
	}
}

// verdict is "ahto alone vs files+git: X× cheaper, Y× faster", or more expensive or
// slower, as the runs say; empty when either arm has no runs.
func verdict(a, g *armStats) string {
	if a == nil || g == nil || a.runs == 0 || g.runs == 0 {
		return ""
	}
	right := func(s *armStats) int {
		n := 0
		for _, p := range s.tasks {
			n += passes(p)
		}
		return n
	}
	return fmt.Sprintf("%s vs %s: %s, %s (right %d/%d vs %d/%d)", Way(AhtoOnly), Way(FilesGit),
		ratio(a.mean(a.cost), g.mean(g.cost), "cheaper", "more expensive", "the same cost"),
		ratio(a.mean(a.seconds), g.mean(g.seconds), "faster", "slower", "the same time"),
		right(a), a.runs, right(g), g.runs)
}

// ratio says how a compares with b, where less is better: "2.1× less", "1.4× more".
func ratio(a, b float64, less, more, same string) string {
	switch {
	case a <= 0 || b <= 0:
		return "no " + strings.TrimSuffix(strings.TrimPrefix(same, "the same "), " ") + " to compare"
	case a < b:
		return fmt.Sprintf("%.1f× %s", b/a, less)
	case a > b:
		return fmt.Sprintf("%.1f× %s", a/b, more)
	}
	return same
}
