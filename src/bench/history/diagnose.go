package history

import (
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
)

// cmdDiagnose reads saved runs only (no agent, no spend) and says where an arm's input tokens
// and tool calls went: the prompt every model call carries against what the answers added,
// and which tools each try picked. See atlas/studies/0009 (2026-12-07 diagnosis).
func cmdDiagnose(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("diagnose", flag.ContinueOnError)
	in := fs.String("in", "history-runs.jsonl", "the runs")
	tries := fs.Bool("tries", false, "also list the tools of every try")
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
	arms := summarize(recs).arms
	w := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintln(w, "arm\truns\tprompt/call\tprompt tokens read: mean (min-max)\tof it the prompt carried each call\tinput metric: mean (min-max)\tcached: mean\t")
	for _, arm := range arms {
		var of []Record
		for _, r := range recs {
			if r.Arm == arm {
				of = append(of, r)
			}
		}
		p := promptPerCall(of)
		var total, fixed, input, cached []float64
		for _, r := range of {
			t := float64(r.Usage.InputTokens + r.Usage.CachedTokens)
			total = append(total, t)
			fixed = append(fixed, min(t, p*float64(r.Usage.Turns)))
			input = append(input, float64(r.Usage.InputTokens))
			cached = append(cached, float64(r.Usage.CachedTokens))
		}
		_, _ = fmt.Fprintf(w, "%s\t%d\t%.0f\t%s\t%s\t%s\t%.0f\t\n", arm, len(of), p, spread(total), pct(fixed, total), spread(input), mean(cached))
	}
	_ = w.Flush()
	_, _ = fmt.Fprintln(stdout, "\nprompt/call is the system prompt, tool definitions and question: the median of (tokens read - the call and its result) / 2 over the arm's one-call runs whose result is short enough to be saved whole.")
	_, _ = fmt.Fprintln(stdout, "\ntool calls by tool, per arm")
	for _, arm := range arms {
		n := map[string]int{}
		for _, r := range recs {
			if r.Arm == arm {
				for k, v := range r.Tools {
					n[k] += v
				}
			}
		}
		var parts []string
		for k, v := range n {
			parts = append(parts, fmt.Sprintf("%s %d", strings.TrimPrefix(k, "mcp__ahto__"), v))
		}
		sort.Strings(parts)
		_, _ = fmt.Fprintf(stdout, "%s: %s\n", arm, strings.Join(parts, ", "))
	}
	_, _ = fmt.Fprintln(stdout, "\ntries that used ahto tools, shell and file tools, or both, per arm")
	for _, arm := range arms {
		kinds := map[string]int{}
		var first = map[string]int{}
		for _, r := range recs {
			if r.Arm != arm {
				continue
			}
			kinds[triesKind(r)]++
			if len(r.Trace) > 0 {
				first[toolKind(r.Trace[0].Tool)]++
			}
		}
		_, _ = fmt.Fprintf(stdout, "%s: tries %v; first call %v\n", arm, kinds, first)
	}
	if *tries {
		_, _ = fmt.Fprintln(stdout, "\ntry\tarm\tcalls\ttools")
		sorted := append([]Record(nil), recs...)
		sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].key() < sorted[j].key() })
		for _, r := range sorted {
			var parts []string
			for _, s := range r.Trace {
				parts = append(parts, strings.TrimPrefix(s.Tool, "mcp__ahto__"))
			}
			_, _ = fmt.Fprintf(stdout, "%s\t%s\t%d\t%s\n", r.key(), r.Arm, r.Calls, strings.Join(parts, " > "))
		}
	}
	return nil
}

func toolKind(name string) string {
	if strings.HasPrefix(name, "mcp__ahto__") {
		return "ahto"
	}
	return "shell/files"
}

func triesKind(r Record) string {
	seen := map[string]bool{}
	for k := range r.Tools {
		seen[toolKind(k)] = true
	}
	switch {
	case len(seen) == 0:
		return "none"
	case len(seen) == 2:
		return "both"
	case seen["ahto"]:
		return "ahto"
	}
	return "shell/files"
}

// promptPerCall estimates the tokens every model call of an arm carries before any tool
// result: with one tool call a run makes two model calls, and the second repeats the first's
// prompt plus the call and its result, so tokens read = 2 prompt + call + result. A result
// saved whole (the trace cuts one at 300 bytes) gives the prompt; the median of those is it.
func promptPerCall(recs []Record) float64 {
	var est []float64
	for _, r := range recs {
		if r.Calls != 1 || r.Usage.Turns != 2 || len(r.Trace) != 1 || len(r.Trace[0].Output) >= 290 {
			continue
		}
		call := float64(len(r.Trace[0].Input)+60) / 3.5
		res := float64(len(r.Trace[0].Output)) / 3.3
		est = append(est, (float64(r.Usage.InputTokens+r.Usage.CachedTokens)-call-res)/2)
	}
	if len(est) == 0 {
		return 0
	}
	sort.Float64s(est)
	return est[len(est)/2]
}

func mean(x []float64) float64 {
	s := 0.0
	for _, v := range x {
		s += v
	}
	return s / float64(max(1, len(x)))
}

func spread(x []float64) string {
	lo, hi := x[0], x[0]
	for _, v := range x {
		lo, hi = min(lo, v), max(hi, v)
	}
	return fmt.Sprintf("%.0f (%.0f-%.0f)", mean(x), lo, hi)
}

// pct is the share of the totals the parts make: mean, min and max of each run's share.
func pct(part, total []float64) string {
	var sh []float64
	for i := range part {
		sh = append(sh, 100*part[i]/total[i])
	}
	lo, hi := sh[0], sh[0]
	for _, v := range sh {
		lo, hi = min(lo, v), max(hi, v)
	}
	return fmt.Sprintf("%.0f%% (%.0f-%.0f%%)", mean(sh), lo, hi)
}
