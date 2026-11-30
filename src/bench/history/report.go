package history

import (
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"sort"
	"strings"
	"text/tabwriter"
)

// cmdReport sums the runs up per arm and family, with a paired bootstrap interval for
// each pair of arms. Tasks are the clusters: the seeds of one task are not independent.
func cmdReport(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	in := fs.String("in", "history-runs.jsonl", "the runs")
	k := fs.Int("k", 5, "k of pass^k")
	resamples := fs.Int("resamples", 10000, "bootstrap resamples")
	index := fs.String("index", "", "how long ahto took to index the repositories, printed on its own line")
	if err := fs.Parse(args); err != nil {
		return err
	}
	recs, err := readRecords(*in)
	if err != nil {
		return err
	}
	if len(recs) == 0 {
		return fmt.Errorf("%s: no runs", *in)
	}
	r := summarize(recs)

	w := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintf(w, "arm\ttasks\truns\tpass@1\tpass^%d\tin tok\tout tok\tcached\tcalls\ttool errs\tseconds\t$/run\t$ total\terrors\t\n", *k)
	for _, arm := range r.arms {
		s := r.byArm[arm]
		_, _ = fmt.Fprintf(w, "%s\t%d\t%d\t%.3f\t%.3f\t%.0f\t%.0f\t%.0f\t%.1f\t%.1f\t%.0f\t%.3f\t%.2f\t%d\t\n",
			arm, len(s.tasks), s.runs, s.passAt1(), s.passHatK(*k),
			s.mean(s.in), s.mean(s.out), s.mean(s.cached), s.mean(s.calls), s.mean(s.refused), s.mean(s.seconds),
			s.cost/float64(s.runs), s.cost, s.errors)
	}
	_ = w.Flush()
	if *index != "" {
		_, _ = fmt.Fprintf(stdout, "\nindex time (ahto arms, once, not in the per-run numbers): %s\n", *index)
	}

	_, _ = fmt.Fprintln(stdout, "\npass@1 by family")
	w = tabwriter.NewWriter(stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintf(w, "family\t%s\t\n", strings.Join(r.arms, "\t"))
	for _, f := range Families {
		row := []string{f}
		for _, arm := range r.arms {
			row = append(row, fmt.Sprintf("%.3f", r.byArm[arm].family(f).passAt1()))
		}
		_, _ = fmt.Fprintf(w, "%s\t\n", strings.Join(row, "\t"))
	}
	_ = w.Flush()

	_, _ = fmt.Fprintf(stdout, "\npaired difference in pass@1, 95%% bootstrap interval over tasks (%d resamples)\n", *resamples)
	for i, a := range r.arms {
		for _, b := range r.arms[i+1:] {
			d, lo, hi, n := pairedCI(r.byArm[a], r.byArm[b], *resamples)
			_, _ = fmt.Fprintf(stdout, "%s - %s: %+.3f [%+.3f, %+.3f] over %d tasks\n", a, b, d, lo, hi, n)
		}
	}
	return nil
}

// armStats are one arm's runs.
type armStats struct {
	tasks                                    map[string][]bool // task to its runs' passes
	families                                 map[string]string // task to family
	runs, errors                             int
	in, out, cached, calls, refused, seconds float64
	cost                                     float64
}

func (s *armStats) mean(v float64) float64 { return v / float64(max(1, s.runs)) }

// taskRate is a task's share of passing runs.
func taskRate(p []bool) float64 {
	n := 0
	for _, v := range p {
		if v {
			n++
		}
	}
	return float64(n) / float64(len(p))
}

// passAt1 is the mean over tasks of each task's pass rate, so every task weighs the same
// however many seeds it has.
func (s *armStats) passAt1() float64 {
	if len(s.tasks) == 0 {
		return 0
	}
	sum := 0.0
	for _, p := range s.tasks {
		sum += taskRate(p)
	}
	return sum / float64(len(s.tasks))
}

// passHatK is the chance that k runs of a task all pass, mean over tasks, by the unbiased
// estimate C(c,k)/C(n,k) from n runs with c passes. Tasks with fewer than k runs are left out.
func (s *armStats) passHatK(k int) float64 {
	sum, n := 0.0, 0
	for _, p := range s.tasks {
		if len(p) < k {
			continue
		}
		c := 0
		for _, v := range p {
			if v {
				c++
			}
		}
		est := 1.0
		for i := range k {
			est *= float64(c-i) / float64(len(p)-i)
		}
		sum += max(0, est)
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

// family is the arm's stats on one family's tasks, for pass@1.
func (s *armStats) family(f string) *armStats {
	out := &armStats{tasks: map[string][]bool{}}
	for id, p := range s.tasks {
		if s.families[id] == f {
			out.tasks[id] = p
		}
	}
	return out
}

type summary struct {
	arms  []string
	byArm map[string]*armStats
}

func summarize(recs []Record) summary {
	r := summary{byArm: map[string]*armStats{}}
	for _, rec := range recs {
		s := r.byArm[rec.Arm]
		if s == nil {
			s = &armStats{tasks: map[string][]bool{}, families: map[string]string{}}
			r.byArm[rec.Arm] = s
		}
		s.tasks[rec.Task] = append(s.tasks[rec.Task], rec.Pass)
		s.families[rec.Task] = rec.Family
		s.runs++
		if rec.Error != "" {
			s.errors++
		}
		s.in += float64(rec.Usage.InputTokens)
		s.out += float64(rec.Usage.OutputTokens)
		s.cached += float64(rec.Usage.CachedTokens)
		s.calls += float64(rec.Calls)
		s.refused += float64(rec.Refused)
		s.seconds += rec.Seconds
		s.cost += rec.Usage.CostUSD
	}
	for _, arm := range Arms {
		if r.byArm[arm] != nil {
			r.arms = append(r.arms, arm)
		}
	}
	for arm := range r.byArm {
		if !contains(r.arms, arm) {
			r.arms = append(r.arms, arm)
		}
	}
	return r
}

// pairedCI is the mean over shared tasks of a's pass rate minus b's, and its 95 %
// percentile bootstrap interval from resampling tasks with a fixed seed.
func pairedCI(a, b *armStats, resamples int) (d, lo, hi float64, n int) {
	var diffs []float64
	var ids []string
	for id := range a.tasks {
		if _, ok := b.tasks[id]; ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		diffs = append(diffs, taskRate(a.tasks[id])-taskRate(b.tasks[id]))
	}
	if len(diffs) == 0 {
		return 0, 0, 0, 0
	}
	mean := func(pick func(int) float64) float64 {
		sum := 0.0
		for i := range diffs {
			sum += pick(i)
		}
		return sum / float64(len(diffs))
	}
	d = mean(func(i int) float64 { return diffs[i] })
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a seeded, repeatable resample, not a secret
	means := make([]float64, max(1, resamples))
	for r := range means {
		means[r] = mean(func(int) float64 { return diffs[rng.IntN(len(diffs))] })
	}
	sort.Float64s(means)
	at := func(q float64) float64 { return means[min(len(means)-1, int(q*float64(len(means))))] }
	return d, at(0.025), at(0.975), len(diffs)
}
