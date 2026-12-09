package history

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/inorbithr/ahto/src/agenttap"
	"io"
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// cmdReport sums the runs up per arm and family, with a paired bootstrap interval for
// each pair of arms. Tasks are the clusters: the seeds of one task are not independent.
func cmdReport(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	in := fs.String("in", "history-runs.jsonl", "the runs")
	k := fs.Int("k", 5, "k of pass^k")
	resamples := fs.Int("resamples", 10000, "bootstrap resamples")
	index := fs.String("index", "", "how long ahto took to index the repositories, printed on its own line")
	asJSON := fs.Bool("json", false, "write the "+docSchema+" document the site reads as bench/latest.json, not the tables")
	tasks := fs.String("tasks", "", "the tasks, for -json's questions (default the embedded set)")
	mcpURL := fs.String("mcp", "", "with -json, ahto's MCP: the document then carries the baseline configuration with ahto's tool definitions")
	if err := fs.Parse(args); err != nil {
		return err
	}
	recs, err := ReadRecords(*in)
	if err != nil {
		return err
	}
	if len(recs) == 0 {
		return fmt.Errorf("%s: no runs", *in)
	}
	r := summarize(recs)
	if *asJSON {
		ts, err := LoadTasks(*tasks)
		if err != nil {
			return err
		}
		d := r.document(ts)
		if *mcpURL != "" {
			defs, notes, err := ToolDefs(ctx, *mcpURL)
			if err != nil {
				return err
			}
			c := BuildConfig(recs, defs, notes)
			d.Config = &c
		}
		out, err := json.MarshalIndent(d, "", " ")
		if err != nil {
			return err
		}
		_, err = stdout.Write(append(out, '\n'))
		return err
	}

	w := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintf(w, "arm\ttasks\truns\tpass@1\tpass^%d\tin tok\tout tok\tcached\tcalls\ttool errs\tseconds\tp50 s\tp95 s\tp99 s\t$/run\t$ total\terrors\t\n", *k)
	for _, arm := range r.arms {
		s := r.byArm[arm]
		hatK := "n/a" // no task has k runs
		if v, ok := s.passHatK(*k); ok {
			hatK = fmt.Sprintf("%.3f", v)
		}
		_, _ = fmt.Fprintf(w, "%s\t%d\t%d\t%.3f\t%s\t%.0f\t%.0f\t%.0f\t%.1f\t%.1f\t%.0f\t%.1f\t%.1f\t%.1f\t%.3f\t%.2f\t%d\t\n",
			arm, len(s.tasks), s.runs, s.passAt1(), hatK,
			s.mean(s.in), s.mean(s.out), s.mean(s.cached), s.mean(s.calls), s.mean(s.refused), s.mean(s.seconds),
			s.percentile(50), s.percentile(95), s.percentile(99),
			s.cost/float64(s.runs), s.cost, s.errors)
	}
	_ = w.Flush()
	if note := notionalNote(r.arms); note != "" {
		_, _ = fmt.Fprintln(stdout, note)
	}
	if *index != "" {
		_, _ = fmt.Fprintf(stdout, "\nindex time (ahto arms, once, not in the per-run numbers): %s\n", *index)
	}

	_, _ = fmt.Fprintln(stdout, "\npass@1 by family")
	w = tabwriter.NewWriter(stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintf(w, "family\t%s\t\n", strings.Join(r.arms, "\t"))
	for _, f := range r.families() {
		row := []string{f}
		for _, arm := range r.arms {
			row = append(row, fmt.Sprintf("%.3f", r.of(r.byFamily, arm, f).passAt1()))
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

// usdNote labels an arm's dollars: the claude-code arms run on a subscription, so Claude
// Code's price is notional, not billed.
func usdNote(arm string) string {
	if contains(ClaudeArms, arm) {
		return Notional
	}
	return ""
}

// notionalNote is the table's footnote for the claude-code arms among arms, or "".
func notionalNote(arms []string) string {
	var of []string
	for _, a := range arms {
		if usdNote(a) != "" {
			of = append(of, a)
		}
	}
	if len(of) == 0 {
		return ""
	}
	return "dollars for " + strings.Join(of, ", ") + " are " + Notional + ": Claude Code's price for the tokens, not a bill"
}

// armStats are the stats of some runs: one arm's, or one arm's on a family or a task.
type armStats struct {
	tasks                                    map[string][]bool // task to its runs' passes
	runs, errors                             int
	in, out, cached, calls, refused, seconds float64
	cost                                     float64
	secs                                     []float64 // each run's seconds, for the median
}

func newStats() *armStats { return &armStats{tasks: map[string][]bool{}} }

func (s *armStats) add(rec Record) {
	if rec.Outcome == OutcomeRefused {
		return // never started: neither a pass nor a fail
	}
	s.tasks[rec.Task] = append(s.tasks[rec.Task], rec.Pass)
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
	s.secs = append(s.secs, rec.Seconds)
	s.cost += rec.Usage.CostUSD
}

func (s *armStats) mean(v float64) float64 { return v / float64(max(1, s.runs)) }

// median is the median of the runs' seconds: the mean of the two middle ones when even.
func (s *armStats) median() float64 {
	if len(s.secs) == 0 {
		return 0
	}
	v := slices.Clone(s.secs)
	slices.Sort(v)
	n := len(v)
	if n%2 == 1 {
		return v[n/2]
	}
	return (v[n/2-1] + v[n/2]) / 2
}

// percentile is the nearest-rank percentile of the runs' seconds: sort the run times and
// take the ceil(pct*n/100)-th value (pct a whole number, so the rank is exact integer
// arithmetic). Nothing is interpolated, so the answer is a time a run really took. With few
// runs the high percentiles are the slowest run: p99 of 48 runs is rank 48, and p95 is rank
// 46. p50 is the lower middle run for an even n, where median() above takes the mean of the
// two middle ones, so the two can differ; seconds_median keeps that method. No runs gives 0.
func (s *armStats) percentile(pct int) float64 {
	n := len(s.secs)
	if n == 0 {
		return 0
	}
	v := slices.Clone(s.secs)
	slices.Sort(v)
	return v[agenttap.Rank(n, pct)]
}

// passes counts a task's passing runs.
func passes(p []bool) int {
	n := 0
	for _, v := range p {
		if v {
			n++
		}
	}
	return n
}

// taskRate is a task's share of passing runs.
func taskRate(p []bool) float64 { return float64(passes(p)) / float64(len(p)) }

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
// estimate C(c,k)/C(n,k) from n runs with c passes. Tasks with fewer than k runs are left
// out; ok is false when that leaves none, so a 3-seed run does not read as pass^5 = 0.
func (s *armStats) passHatK(k int) (v float64, ok bool) {
	sum, n := 0.0, 0
	for _, p := range s.tasks {
		if len(p) < k {
			continue
		}
		c := passes(p)
		est := 1.0
		for i := range k {
			est *= float64(c-i) / float64(len(p)-i)
		}
		sum += max(0, est)
		n++
	}
	if n == 0 {
		return 0, false
	}
	return sum / float64(n), true
}

// families are the Families that have runs in some arm, in Families' order: a run of one
// family does not list the others as 0.
func (r summary) families() []string {
	var fs []string
	for _, f := range Families {
		for _, arm := range r.arms {
			if r.of(r.byFamily, arm, f).runs > 0 {
				fs = append(fs, f)
				break
			}
		}
	}
	return fs
}

// summary is the runs summed up per arm, per arm and family, and per arm and task.
type summary struct {
	arms     []string
	byArm    map[string]*armStats
	byFamily map[string]map[string]*armStats // arm to family to stats
	byTask   map[string]map[string]*armStats // arm to task to stats
	tasks    map[string]bool                 // every task id in the runs
	seeds    map[int]bool
	models   []string  // in the order they first appear
	newest   time.Time // the newest run's start
}

// of is an arm's stats on one family or task, empty when it has no runs there.
func (r summary) of(by map[string]map[string]*armStats, arm, key string) *armStats {
	if s := by[arm][key]; s != nil {
		return s
	}
	return newStats()
}

func summarize(recs []Record) summary {
	r := summary{
		byArm: map[string]*armStats{}, byFamily: map[string]map[string]*armStats{},
		byTask: map[string]map[string]*armStats{}, tasks: map[string]bool{}, seeds: map[int]bool{},
	}
	sub := func(by map[string]map[string]*armStats, arm, key string) *armStats {
		if by[arm] == nil {
			by[arm] = map[string]*armStats{}
		}
		if by[arm][key] == nil {
			by[arm][key] = newStats()
		}
		return by[arm][key]
	}
	for _, rec := range recs {
		s := r.byArm[rec.Arm]
		if s == nil {
			s = newStats()
			r.byArm[rec.Arm] = s
		}
		s.add(rec)
		sub(r.byFamily, rec.Arm, rec.Family).add(rec)
		sub(r.byTask, rec.Arm, rec.Task).add(rec)
		r.tasks[rec.Task], r.seeds[rec.Seed] = true, true
		if !contains(r.models, rec.Model) {
			r.models = append(r.models, rec.Model)
		}
		if rec.At.After(r.newest) {
			r.newest = rec.At
		}
	}
	for _, arm := range Arms {
		if r.byArm[arm] != nil {
			r.arms = append(r.arms, arm)
		}
	}
	var other []string
	for arm := range r.byArm {
		if !contains(r.arms, arm) {
			other = append(other, arm)
		}
	}
	sort.Strings(other)
	r.arms = append(r.arms, other...)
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

// docSchema names the JSON document report -json writes: the site reads it as
// bench/latest.json (atlas/rfc/0031, "The site's file"). A new field may be added in v1;
// a removed or renamed one is v2.
const docSchema = "ahto.bench.history/v1"

type benchDoc struct {
	Schema     string      `json:"schema"`
	MeasuredAt string      `json:"measured_at"` // the newest run's start, UTC, to the second
	Model      string      `json:"model"`
	Runs       int         `json:"runs"`
	Tasks      int         `json:"tasks"`
	Seeds      int         `json:"seeds"`
	Arms       []armDoc    `json:"arms"`
	Families   []perArmDoc `json:"families"`
	Questions  []perArmDoc `json:"questions"`
	Config     *Config     `json:"config,omitempty"` // the baseline, when report -mcp is given
}

type armDoc struct {
	Arm              string  `json:"arm"`
	Runs             int     `json:"runs"`
	Tasks            int     `json:"tasks"`
	PassAt1          float64 `json:"pass_at_1"`
	USDPerRun        float64 `json:"usd_per_run"`
	SecondsMean      float64 `json:"seconds_mean"`
	SecondsMedian    float64 `json:"seconds_median"`
	SecondsP50       float64 `json:"seconds_p50"`
	SecondsP95       float64 `json:"seconds_p95"`
	SecondsP99       float64 `json:"seconds_p99"`
	CallsMean        float64 `json:"calls_mean"`
	TokensInMean     int64   `json:"tokens_in_mean"`
	TokensOutMean    int64   `json:"tokens_out_mean"`
	TokensCachedMean int64   `json:"tokens_cached_mean"`
	// USDNote says the dollars are not a bill: set on the claude-code arms (Notional).
	USDNote string `json:"usd_note,omitempty"`
}

type familyArm struct {
	PassAt1     float64 `json:"pass_at_1"`
	USDPerRun   float64 `json:"usd_per_run"`
	SecondsMean float64 `json:"seconds_mean"`
	SecondsP50  float64 `json:"seconds_p50"`
	SecondsP95  float64 `json:"seconds_p95"`
	SecondsP99  float64 `json:"seconds_p99"`
}

type questionArm struct {
	Passed      int     `json:"passed"`
	Runs        int     `json:"runs"`
	USDPerRun   float64 `json:"usd_per_run"`
	SecondsMean float64 `json:"seconds_mean"`
}

type questionHead struct {
	ID       string `json:"id"`
	Family   string `json:"family"`
	Repo     string `json:"repo"`
	Commit   string `json:"commit"`
	Question string `json:"question"`
	// Supersedes and SupersededBy tie a reworded question to the one it replaces; both
	// stay listed with their runs.
	Supersedes   string `json:"supersedes,omitempty"`
	SupersededBy string `json:"superseded_by,omitempty"`
}

// perArmDoc is a JSON object of fixed fields (head) followed by one field per arm, in
// report order, so a template reads families[0].files_git.pass_at_1 without a loop.
type perArmDoc struct {
	head any
	arms []string
	vals []any
}

func (d perArmDoc) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(d.head)
	if err != nil {
		return nil, err
	}
	b = b[:len(b)-1] // drop the closing brace
	for i, arm := range d.arms {
		k, _ := json.Marshal(arm)
		v, err := json.Marshal(d.vals[i])
		if err != nil {
			return nil, err
		}
		if len(b) > 1 {
			b = append(b, ',')
		}
		b = append(append(append(b, k...), ':'), v...)
	}
	return append(b, '}'), nil
}

// round is x to places decimals, as Python's round: the nearest decimal to x's exact value.
func round(x float64, places int) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', places, 64), 64)
	return v
}

// whole is x rounded to an integer, halves to even.
func whole(x float64) int64 { return int64(math.RoundToEven(x)) }

// document is the summary as the site's file. Questions are the tasks of ts that have runs,
// in ts's order; a run of a task not in ts counts in arms and families only.
func (r summary) document(ts []Task) benchDoc {
	d := benchDoc{
		Schema: docSchema, MeasuredAt: r.newest.UTC().Truncate(time.Second).Format(time.RFC3339),
		Model: strings.Join(r.models, ","), Tasks: len(r.tasks), Seeds: len(r.seeds),
		Arms: []armDoc{}, Families: []perArmDoc{}, Questions: []perArmDoc{},
	}
	for _, arm := range r.arms {
		s := r.byArm[arm]
		d.Runs += s.runs
		d.Arms = append(d.Arms, armDoc{
			Arm: arm, Runs: s.runs, Tasks: len(s.tasks),
			PassAt1: round(s.passAt1(), 4), USDPerRun: round(s.mean(s.cost), 4),
			SecondsMean: round(s.mean(s.seconds), 1), SecondsMedian: round(s.median(), 1),
			SecondsP50: round(s.percentile(50), 1), SecondsP95: round(s.percentile(95), 1), SecondsP99: round(s.percentile(99), 1),
			CallsMean:    round(s.mean(s.calls), 2),
			TokensInMean: whole(s.mean(s.in)), TokensOutMean: whole(s.mean(s.out)), TokensCachedMean: whole(s.mean(s.cached)),
			USDNote: usdNote(arm),
		})
	}
	for _, f := range r.families() {
		e := perArmDoc{head: struct {
			Family string `json:"family"`
		}{f}}
		for _, arm := range r.arms {
			if s := r.byFamily[arm][f]; s != nil {
				e.arms = append(e.arms, arm)
				e.vals = append(e.vals, familyArm{round(s.passAt1(), 4), round(s.mean(s.cost), 4), round(s.mean(s.seconds), 1),
					round(s.percentile(50), 1), round(s.percentile(95), 1), round(s.percentile(99), 1)})
			}
		}
		d.Families = append(d.Families, e)
	}
	old := SupersededBy(ts)
	for _, t := range ts {
		if !r.tasks[t.ID] {
			continue
		}
		e := perArmDoc{head: questionHead{ID: t.ID, Family: t.Family, Repo: t.Repo, Commit: t.Commit[:min(12, len(t.Commit))], Question: t.Question(),
			Supersedes: t.Supersedes, SupersededBy: old[t.ID]}}
		for _, arm := range r.arms {
			if s := r.byTask[arm][t.ID]; s != nil {
				e.arms = append(e.arms, arm)
				e.vals = append(e.vals, questionArm{passes(s.tasks[t.ID]), s.runs, round(s.mean(s.cost), 4), round(s.mean(s.seconds), 1)})
			}
		}
		d.Questions = append(d.Questions, e)
	}
	return d
}
