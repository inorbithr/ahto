package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow/array"
	ucli "github.com/urfave/cli/v3"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/selfreview"
	"github.com/inorbithr/ahto/src/source"
)

// SelfReviewCommand returns "self-review": ahto reads a repository with its own built-ins and
// ranks where it should improve next (PRD 0010, RFC 0040). It is read-only; with
// --write-tasks it files the top of the list into the task tree and retires the tasks whose
// signal has cleared.
func SelfReviewCommand() *ucli.Command {
	return &ucli.Command{
		Name:  "self-review",
		Usage: "rank where a repository should improve next, from ahto's own built-ins",
		Description: "Four passes over the repository: hotspots (hot_files with largest_functions), duplicates " +
			"(duplicate_functions), weak tests (exported_api with explain_symbol) and risk (security findings, " +
			"parse_errors, FIXME/HACK/XXX). Each item carries the call that produced it. With --write-tasks the top N are " +
			"filed under one self-review task, updated in place on every run and marked done when their signal clears.",
		Category: "Look after ahto",
		Flags: []ucli.Flag{
			repoFlag(), atFlag(), outputFlag(),
			&ucli.IntFlag{Name: "top", Value: 10, Usage: "keep the best N items; 0 is all"},
			&ucli.BoolFlag{Name: "write-tasks", Usage: "file the top N into the task tree and retire the cleared ones"},
			&ucli.BoolFlag{Name: "nightly", Usage: "the scheduled run: does nothing unless self_review.nightly is on (AHTO_SELF_REVIEW_NIGHTLY), then acts as --write-tasks"},
			gatewayFlag("with --write-tasks, host:port of a running gateway to call instead of opening the store"),
		},
		Action: selfReview,
	}
}

// reviewItem is one ranked item as --output json prints it.
type reviewItem struct {
	Rank     int              `json:"rank"`
	Score    float64          `json:"score"`
	Signal   string           `json:"signal"`
	File     string           `json:"file"`
	Line     int              `json:"line,omitempty"`
	Symbol   string           `json:"symbol,omitempty"`
	Detail   string           `json:"detail"`
	Related  []string         `json:"also_flagged_by,omitempty"`
	Call     string           `json:"call"`
	Key      string           `json:"key"`
	Evidence []selfreview.Row `json:"evidence"`
}

type reviewDoc struct {
	Repo  string            `json:"repo"`
	Items []reviewItem      `json:"items"`
	Notes map[string]string `json:"notes"`
	Filed *selfreview.Filed `json:"filed,omitempty"`
}

func selfReview(ctx context.Context, cmd *ucli.Command) error {
	write := cmd.Bool("write-tasks")
	if cmd.Bool("nightly") {
		// The one switch for the scheduled run: until the owner's spot check agrees (Study 0051)
		// a timer or cron line that calls --nightly is a no-op.
		cfg, _ := config.FromContext[Settings](ctx)
		if !cfg.SelfReview.Nightly {
			_, _ = fmt.Fprintln(cmd.Root().Writer, "self-review --nightly: off (set self_review.nightly: true after the spot check agrees)")
			return nil
		}
		write = true
		// The scheduled line carries no --repo: a lake with several repositories names the
		// one to review in config (issue 600).
		if cmd.String("repo") == "" && cfg.SelfReview.Repo != "" {
			if err := cmd.Set("repo", cfg.SelfReview.Repo); err != nil {
				return err
			}
		}
	}
	// Security findings come from the analysis, which opens the lake itself: read them first,
	// so the lake is closed again before the function service opens it.
	sec := &reviewBackend{}
	if err := analyse(ctx, cmd, func(_ *scope, a *query.Analysis, scan scanFunc) error {
		cs, err := scan(nil)
		if err != nil {
			return err
		}
		sec.rows = securityRows(a.WithCode(cs).Findings)
		return nil
	}); err != nil {
		sec.err = err
	}
	repo, err := selectRepo(ctx, cmd)
	if err != nil {
		return err
	}
	at := cmd.String("at")
	top := cmd.Int("top")
	var res selfreview.Result
	err = openBackends(ctx, cmd, "hot_files", func(_ *source.Server, fns *function.Server) error {
		sec.fns = fns
		var err error
		res, err = selfreview.Sense(ctx, sec, repo, at, selfreview.Options{})
		return err
	})
	if err != nil {
		return err
	}
	doc := reviewDoc{Repo: repo, Notes: map[string]string{}, Items: []reviewItem{}}
	if write {
		err = withTasks(ctx, cmd, func(tc taskv1.TaskServiceClient) error {
			f, err := selfreview.File(ctx, tc, repo, res.Ranked, res.Complete, top, time.Now())
			doc.Filed = &f
			return err
		})
		if err != nil {
			return err
		}
	}
	shown := res.Ranked
	if top > 0 && top < len(shown) {
		shown = shown[:top]
	}
	t := newTable(len(shown), "RANK", "SCORE", "SIGNAL", "WHERE", "WHAT")
	for i, r := range shown {
		where := r.File
		if r.Line > 0 {
			where += ":" + strconv.Itoa(r.Line)
		}
		var rel []string
		for _, s := range r.Related {
			rel = append(rel, string(s))
		}
		doc.Items = append(doc.Items, reviewItem{Rank: i + 1, Score: r.Score, Signal: string(r.Signal), File: r.File, Line: r.Line,
			Symbol: r.Symbol, Detail: r.Detail, Related: rel, Call: r.Call, Key: r.Key(), Evidence: r.Evidence})
		t.Add(strconv.Itoa(i+1), strconv.FormatFloat(r.Score, 'f', 3, 64), string(r.Signal), where, clip(r.Detail, textCellWidth))
	}
	for s, n := range res.Notes {
		doc.Notes[string(s)] = n
	}
	if err := printRecords(cmd, doc.Items, doc, t); err != nil {
		return err
	}
	if textOutput(cmd) {
		w := cmd.Root().Writer
		for _, s := range []selfreview.Signal{selfreview.Hotspot, selfreview.Duplicate, selfreview.WeakTest, selfreview.Risk} {
			if n := res.Notes[s]; n != "" {
				_, _ = fmt.Fprintf(w, "%s: %s\n", s, n)
			}
		}
		if f := doc.Filed; f != nil {
			_, _ = fmt.Fprintf(w, "tasks: %d added, %d updated, %d closed, %d unchanged, %d held open (pass incomplete)\n", len(f.Created), len(f.Updated), len(f.Closed), f.Kept, f.Held)
		}
	}
	return nil
}

// reviewBackend is the engine's Caller over the function service, and its SecuritySource over
// the findings read before the lake was handed to that service.
type reviewBackend struct {
	fns  *function.Server
	rows []selfreview.Row
	err  error
}

func (b *reviewBackend) Builtin(ctx context.Context, name, repo, at string, args map[string]string) ([]selfreview.Row, error) {
	rr, err := callRows(ctx, b.fns, name, repo, at, args)
	if err != nil {
		return nil, err
	}
	defer rr.Release()
	return readerRows(rr)
}

func (b *reviewBackend) Findings(context.Context, string, string) ([]selfreview.Row, error) {
	return b.rows, b.err
}

// readerRows is every row of rr as a map, values copied out of the record's buffers.
func readerRows(rr array.RecordReader) ([]selfreview.Row, error) {
	var out []selfreview.Row
	for rr.Next() {
		rec := rr.RecordBatch()
		for i := range int(rec.NumRows()) {
			out = append(out, recordRow(rec, i))
		}
	}
	return out, rr.Err()
}

// securityRows maps findings to the rows the Risk pass reads: severity, rule, path, line, title.
func securityRows(fs []query.Finding) []selfreview.Row {
	out := make([]selfreview.Row, 0, len(fs))
	for _, f := range fs {
		path := f.Path
		if path == "" && len(f.Paths) > 0 {
			path = f.Paths[0]
		}
		rule := f.RuleID
		if rule == "" {
			rule = f.ID
		}
		title := f.Title
		if title == "" {
			title = f.Summary
		}
		out = append(out, selfreview.Row{"severity": strings.ToLower(f.Severity), "rule": rule, "path": path, "line": int64(f.Line), "title": title})
	}
	return out
}
