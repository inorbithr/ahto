// Package selfreview is ahto's read-only self-review engine (PRD 0010, RFC 0040, ADR 0036).
// It senses where ahto should improve next by composing ahto's existing built-ins over a
// target repository, ranks the findings into one evidenced list, and (elsewhere, in file.go)
// files that list into the PRD 0004 task tree. It derives no new signal and writes no code:
// every Finding carries the exact built-in call that produced it, and an item with no
// evidence rows is dropped — the same discipline as the compare-evidence rule.
package selfreview

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Settings is the self-review section of the config (`self_review:`).
type Settings struct {
	// Nightly lets the scheduled run (`ahto self-review --nightly`) file tasks. Off by
	// default: RFC 0040 turns it on only after the owner's top-five spot check (Study 0051)
	// agrees on four of five. AHTO_SELF_REVIEW_NIGHTLY=true turns it on as well.
	Nightly bool `yaml:"nightly"`
	// Repo names the repository the nightly run reviews when the lake holds several and no
	// --repo is given (issue 600). Empty keeps the single-repository default.
	Repo string `yaml:"repo"`
}

// Row is one row of a built-in's answer, column name to value, as the function service
// marshals it (int64, float64, string, bool, nil). The helpers num/str read it tolerantly.
type Row = map[string]any

// Caller runs one of ahto's built-ins over a repository and returns its rows. The engine
// depends only on this, so every pass is unit-testable against a fake that returns fixture
// rows — no lake, no gateway (RFC 0040 rollout step 1). In production, the cli adapter wraps
// *function.Server (see cli): a built-in streams through fns.Stream.
type Caller interface {
	Builtin(ctx context.Context, name, repo, at string, args map[string]string) ([]Row, error)
}

// Signal names a sensing pass. The weights (Options.Weights) are keyed by these.
type Signal string

const (
	Hotspot   Signal = "hotspot"   // churn x complexity
	Duplicate Signal = "duplicate" // exact body-hash copies
	WeakTest  Signal = "weak-test" // exported symbol no test reaches
	Risk      Signal = "risk"      // security findings + hygiene
)

// Finding is one atomic signal at one place, with the evidence that proves it. Raw is the
// pass's own un-normalized score; Rank fills Score and Related.
type Finding struct {
	Signal   Signal
	File     string
	Line     int
	Symbol   string
	Raw      float64
	Detail   string // one line a human reads: what and why
	Evidence []Row  // the built-in's rows that produced this finding
	Call     string // the exact built-in call, e.g. `largest_functions(path=src/x.go)`
	Salt     string // set by Sense only when two findings would share a key (see Disambiguate)
}

// Key is the stable identity used to upsert and reconcile the task that carries this finding.
// A re-run produces the same key for the same unfixed problem, so the task updates in place;
// a fixed problem does not reappear, so its task is retired (file.go).
func (f Finding) Key() string {
	sym := f.Symbol
	if sym == "" {
		sym = fmt.Sprintf("L%d", f.Line)
	}
	k := fmt.Sprintf("selfreview:%s:%s:%s", f.Signal, f.File, sym)
	if f.Salt != "" {
		k += "~" + f.Salt
	}
	return k
}

// Disambiguate makes every key unique. Most symbols are unique per file, but a rule id, a tag,
// "parse-error" or an overloaded name can repeat in one file. Only the findings that collide
// get a salt: first a short hash of their detail, then (if still equal) their line, then their
// position in the group. A finding that does not collide keeps its plain key, so keys stay
// stable across runs for everything else.
func Disambiguate(fs []Finding) {
	for _, step := range []func(i int, f *Finding){
		func(_ int, f *Finding) { f.Salt = shortHash(f.Detail) },
		func(_ int, f *Finding) { f.Salt += fmt.Sprintf("@L%d", f.Line) },
		func(i int, f *Finding) { f.Salt += fmt.Sprintf("#%d", i) },
	} {
		groups := map[string][]int{}
		for i := range fs {
			groups[fs[i].Key()] = append(groups[fs[i].Key()], i)
		}
		changed := false
		for _, idx := range groups {
			if len(idx) < 2 {
				continue
			}
			for n, i := range idx {
				step(n, &fs[i])
			}
			changed = true
		}
		if !changed {
			return
		}
	}
}

func shortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])[:6]
}

// Ranked is a Finding with its place in the backlog: Score is the weighted, normalized score;
// Related names the other signals that hit the same file:line (compounding problems rise).
type Ranked struct {
	Finding
	Score   float64
	Related []Signal
}

// Options tunes a run. Zero value is usable: DefaultWeights and sane caps are applied.
type Options struct {
	Weights  map[Signal]float64 // per-signal weight; defaults sum to 1
	Top      int                // keep only the top N ranked (0 = all)
	TestCap  int                // weak-test pass: at most this many exported symbols probed (0 = default 80)
	HotLimit int                // hotspot/duplicate list limit (0 = default 50)
}

// DefaultWeights are the RFC 0040 defaults: hotspots and weak tests lead, risk next, exact
// duplication last because it is the narrowest (and so least often the highest-leverage) signal.
func DefaultWeights() map[Signal]float64 {
	return map[Signal]float64{Hotspot: 0.30, WeakTest: 0.30, Risk: 0.25, Duplicate: 0.15}
}

func (o Options) weights() map[Signal]float64 {
	if len(o.Weights) > 0 {
		return o.Weights
	}
	return DefaultWeights()
}

func (o Options) testCap() int {
	if o.TestCap > 0 {
		return o.TestCap
	}
	return 80
}

func (o Options) hotLimit() int {
	if o.HotLimit > 0 {
		return o.HotLimit
	}
	return 50
}

// Result is one run: the ranked backlog and a human-readable note per pass (so a thin signal
// says so rather than silently yielding nothing — RFC 0040).
type Result struct {
	Ranked []Ranked
	Notes  map[Signal]string
	// Complete says, per signal, that its pass ran without an error and without hitting a
	// list limit or probe cap. Only then does a finding's absence prove it cleared, so File
	// closes a task only for a complete signal.
	Complete map[Signal]bool
}

// Sense runs the four passes over repo at commit `at` ("" = the repository's head) and ranks
// their findings. A pass that errors does not sink the run: its error becomes its note and the
// other passes still rank, so one missing table (no bench regressions, say) never blanks the
// backlog.
func Sense(ctx context.Context, c Caller, repo, at string, opt Options) (Result, error) {
	if repo == "" {
		return Result{}, fmt.Errorf("selfreview: repo is required")
	}
	res := Result{Notes: map[Signal]string{}, Complete: map[Signal]bool{}}
	var all []Finding
	for _, p := range []struct {
		sig Signal
		run func(context.Context, Caller, string, string, Options) ([]Finding, string, bool, error)
	}{
		{Hotspot, senseHotspots},
		{Duplicate, senseDuplicates},
		{WeakTest, senseWeakTests},
		{Risk, senseRisk},
	} {
		got, note, complete, err := p.run(ctx, c, repo, at, opt)
		if err != nil {
			res.Notes[p.sig] = "pass failed: " + err.Error()
			continue
		}
		res.Notes[p.sig] = note
		res.Complete[p.sig] = complete
		all = append(all, got...)
	}
	Disambiguate(all)
	res.Ranked = Rank(all, opt)
	return res, nil
}

// Rank normalizes each signal's Raw to 0..1 (min-max within the signal), multiplies by the
// signal's weight, adds a co-location bonus when another signal hits the same file:line, and
// sorts descending. The component weight and the related signals are kept so a human can see
// why an item sits where it does.
func Rank(findings []Finding, opt Options) []Ranked {
	w := opt.weights()
	// min and max of Raw within each signal, for min-max normalization.
	type span struct{ min, max float64 }
	spans := map[Signal]*span{}
	for _, f := range findings {
		s := spans[f.Signal]
		if s == nil {
			spans[f.Signal] = &span{f.Raw, f.Raw}
			continue
		}
		s.min, s.max = math.Min(s.min, f.Raw), math.Max(s.max, f.Raw)
	}
	// signals present at each file:line, for the co-location bonus.
	at := map[string]map[Signal]bool{}
	loc := func(f Finding) string { return fmt.Sprintf("%s:%d", f.File, f.Line) }
	for _, f := range findings {
		if at[loc(f)] == nil {
			at[loc(f)] = map[Signal]bool{}
		}
		at[loc(f)][f.Signal] = true
	}
	out := make([]Ranked, 0, len(findings))
	for _, f := range findings {
		s := spans[f.Signal]
		norm := 1.0
		if s.max > s.min {
			norm = (f.Raw - s.min) / (s.max - s.min)
		}
		score := norm * w[f.Signal]
		var related []Signal
		for sig := range at[loc(f)] {
			if sig != f.Signal {
				related = append(related, sig)
			}
		}
		// Each other signal at the same place adds 10% of this item's own score, capped at +50%.
		bonus := math.Min(0.5, 0.10*float64(len(related)))
		score *= 1 + bonus
		sort.Slice(related, func(i, j int) bool { return related[i] < related[j] })
		out = append(out, Ranked{Finding: f, Score: score, Related: related})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Key() < out[j].Key()
	})
	if opt.Top > 0 && len(out) > opt.Top {
		out = out[:opt.Top]
	}
	return out
}

// num reads a numeric column tolerantly (int64/float64/int/uint64/float32); missing or
// non-numeric is 0.
func num(r Row, key string) float64 {
	switch x := r[key].(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int64:
		return float64(x)
	case int:
		return float64(x)
	case int32:
		return float64(x)
	case uint64:
		return float64(x)
	case uint32:
		return float64(x)
	}
	return 0
}

// str reads a string column tolerantly; missing is "".
func str(r Row, key string) string {
	switch x := r[key].(type) {
	case string:
		return x
	case fmt.Stringer:
		return x.String()
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", x))
	}
}
