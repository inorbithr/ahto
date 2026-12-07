package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/records"
	"github.com/inorbithr/ahto/src/syncer"
)

// CrawlCommand returns the "crawl" command, which fetches repositories into the lake
// (atlas/rfc/0004, CLI review).
func CrawlCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "crawl",
		Usage:       "fetch repositories into the lake and index them",
		Description: "Each crawl adds the new commits, then derives the read models and parses the new source files.",
		Category:    "Start here",
		ArgsUsage:   "<url|path>...",
		Flags: []ucli.Flag{
			&ucli.StringSliceFlag{Name: "branch", Usage: "a branch, refs/heads/NAME; a glob where * does not cross /; repeat for more"},
			&ucli.StringSliceFlag{Name: "tag", Usage: "a tag, refs/tags/NAME; a glob; repeat for more"},
			&ucli.StringSliceFlag{Name: "ref", Usage: "a full ref name such as refs/notes/commits; a glob; repeat for more"},
			&ucli.StringSliceFlag{Name: "commit", Usage: "a commit id that may not be at any ref; repeat for more"},
			&ucli.BoolFlag{Name: "all-branches", Usage: "every branch"},
			&ucli.StringFlag{Name: "baseline", Value: "default", Usage: "the ref \"current\" views use: default (the default branch), none or a ref"},
			&ucli.BoolFlag{Name: "dry-run", Usage: "list the remote's refs and the selection only; fetch and write nothing"},
			&ucli.IntFlag{Name: "depth", Usage: "fetch only the last N commits of each ref; 0 fetches all history"},
			&ucli.StringFlag{Name: "object-format", Usage: "sha1 or sha256, for a new repository whose remote is empty"},
			&ucli.BoolFlag{Name: "no-fsck", Usage: "do not check fetched objects (lake.git.fsck) for this run"},
			&ucli.StringFlag{Name: "as", Usage: "the repository to crawl into: an id, a display name, or \"new\" for a new one"},
			&ucli.DurationFlag{Name: "lock-timeout", Usage: "how long to wait for another ahto process writing the lake (lake.lock_timeout)"},
			&ucli.BoolFlag{Name: "no-parse", Usage: "skip the parse stage (lake.parse.enabled) for this run; ahto parse catches up later"},
			&ucli.StringFlag{Name: "sync-every", Usage: "how often ahto serve syncs the repository: a duration from 1m to 720h, or off; " +
				"without it the repository syncs every lake.sync_interval, and only while ahto serve runs"},
			noSyntaxNodesFlag(),
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() == 0 {
				return errors.New("crawl needs a URL or a path, for example: ahto crawl --dry-run https://github.com/golang/example")
			}
			cfg, _ := config.FromContext[Settings](ctx)
			if cmd.Bool("no-fsck") {
				cfg.Lake.Git.Fsck = false
			}
			if cmd.IsSet("lock-timeout") {
				cfg.Lake.LockTimeout = cmd.Duration("lock-timeout")
			}
			// Every argument is checked before any git process starts.
			inputs, err := crawl.ResolveInputs(cfg.Lake, cmd.Args().Slice())
			if err != nil {
				return err
			}
			sel := selectionFlags(cmd)
			if _, err := syncEvery(cmd); err != nil {
				return err
			}
			if !cmd.Bool("dry-run") {
				var errs []error
				for _, g := range placeInputs(cmd, cfg.Lake, inputs) {
					s := cfg.Lake
					s.Dir = g.dir
					errs = append(errs, runCrawl(ctx, cmd, s, g.inputs, sel))
				}
				return errors.Join(errs...)
			}
			placeInputs(cmd, cfg.Lake, inputs) // logs where each would go
			var plans []crawl.Plan
			var errs []error
			for _, in := range inputs {
				p, err := crawl.Discover(ctx, cfg.Lake, in, sel)
				if err != nil {
					errs = append(errs, err)
					continue
				}
				if p.Warning != "" {
					log.Warn().Msg(p.Warning)
				}
				plans = append(plans, p)
			}
			if len(plans) > 0 {
				if err := printPlans(cmd, plans); err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		},
	}
}

// lakeGroup is the inputs one lake directory takes.
type lakeGroup struct {
	dir    string
	inputs []crawl.Input
}

// placeInputs groups the inputs by the lake each is crawled into (lake.locations by repo,
// then by organization, else lake.dir), in the order the lakes are first named. --lake on
// the command line puts them all into its lake.
func placeInputs(cmd *ucli.Command, s lake.Settings, inputs []crawl.Input) []lakeGroup {
	var out []lakeGroup
	for _, in := range inputs {
		p := lake.Placement{Dir: s.Dir, By: "flag"}
		if !cmd.IsSet("lake") {
			p = s.DirFor(in.Remote.IdentityKey)
		}
		log.Info().Str("input", in.Arg).Str("lake", p.Dir).Str("by", p.By).Str("match", p.Match).Msg("lake for this repository")
		i := slices.IndexFunc(out, func(g lakeGroup) bool { return g.dir == p.Dir })
		if i < 0 {
			out = append(out, lakeGroup{dir: p.Dir})
			i = len(out) - 1
		}
		out[i].inputs = append(out[i].inputs, in)
	}
	return out
}

// runCrawl crawls every input into the lake, one repository after the other, and
// prints a summary line per repository. A failed repository does not stop the others.
func runCrawl(ctx context.Context, cmd *ucli.Command, s lake.Settings, inputs []crawl.Input, sel crawl.Selection) error {
	o := crawl.Options{Selection: sel, Depth: cmd.Int("depth"), As: cmd.String("as"), AhtoVersion: cmd.Root().Version}
	if o.Depth < 0 {
		return fmt.Errorf("--depth %d is below 0", o.Depth)
	}
	if o.As != "" && len(inputs) > 1 {
		return errors.New("--as names one repository; give one URL or path with it")
	}
	if f := cmd.String("object-format"); f != "" {
		var err error
		if o.ObjectFormat, err = git.ParseFormat(f); err != nil {
			return fmt.Errorf("--object-format: %w", err)
		}
	}
	l, err := lake.Open(ctx, s, lake.Write)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	// Each stage of each crawl, then derive and parse, shows on stderr as it runs.
	view := newCrawlView(cmd.Root().ErrWriter)
	defer view.close()
	o.Progress = view.report
	var results []crawl.Result
	var repos []string // the repositories crawled: the parse stage reads their blobs only
	var errs []error
	for _, in := range inputs {
		res, err := crawl.Crawl(ctx, l, in, o)
		if err != nil {
			if !strings.Contains(err.Error(), in.Arg) { // most crawl errors name the input already
				err = fmt.Errorf("%s: %w", in.Arg, err)
			}
			errs = append(errs, err)
			continue
		}
		if res.Warning != "" {
			log.Warn().Str("repository", res.Repository).Msg(res.Warning)
		}
		results = append(results, res)
		if res.RepoID != "" { // none: the parse stage falls back to the whole lake
			repos = append(repos, res.RepoID)
		}
		if every, _ := syncEvery(cmd); every != nil && res.RepoID != "" {
			if err := syncer.StoreInterval(s.Dir, res.RepoID, *every); err != nil {
				errs = append(errs, fmt.Errorf("%s: --sync-every was not saved: %w", in.Arg, err))
			}
		}
	}
	if len(results) > 0 {
		syncer.CompactSmall(ctx, l, log.Logger)
		// The read models and the parse tables follow the published crawl; a failure
		// leaves them behind until ahto storage derive or ahto parse runs. A parse that fails
		// (a full disk) is an error of the command: its slices stay, ahto parse continues.
		if _, err := syncer.Refresh(ctx, l, syncer.RefreshOptions{Repos: repos, NoParse: cmd.Bool("no-parse"), NoSyntaxNodes: cmd.Bool("no-syntax-nodes"), Progress: view.report}, log.Logger); err != nil {
			errs = append(errs, err)
		}
		view.close()
		t := table{Header: []string{"REPOSITORY", "STATUS", "REFS", "COMMITS", "TREES", "BLOBS", "TAGS", "SNAPSHOT", "RUN"}}
		for _, r := range results {
			t.Rows = append(t.Rows, []string{r.Repository, r.Status, fmt.Sprint(r.RefsSelected), fmt.Sprint(r.NewCommits),
				fmt.Sprint(r.NewTrees), fmt.Sprint(r.NewBlobs), fmt.Sprint(r.NewTags), short(r.SnapshotID), r.RunID})
		}
		if err := printRecords(cmd, results, nil, t); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// syncEvery is --sync-every: nil when it is not given, 0 for off.
func syncEvery(cmd *ucli.Command) (*time.Duration, error) {
	if !cmd.IsSet("sync-every") {
		return nil, nil
	}
	v := strings.TrimSpace(cmd.String("sync-every"))
	var d time.Duration
	if v != "off" {
		var err error
		if d, err = time.ParseDuration(v); err != nil {
			return nil, fmt.Errorf("--sync-every %q is not a duration such as 30m or 24h, or off", v)
		}
	}
	if err := syncer.CheckInterval(d); err != nil {
		return nil, fmt.Errorf("--sync-every: %w", err)
	}
	return &d, nil
}

// short is the first 12 characters of an id, for text tables.
func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func selectionFlags(cmd *ucli.Command) crawl.Selection {
	s := crawl.Selection{
		Branches:    cmd.StringSlice("branch"),
		Tags:        cmd.StringSlice("tag"),
		Refs:        cmd.StringSlice("ref"),
		AllBranches: cmd.Bool("all-branches"),
	}
	if cmd.IsSet("baseline") {
		s.Baseline = cmd.String("baseline")
	}
	for _, c := range cmd.StringSlice("commit") {
		s.Commits = append(s.Commits, git.OID(c))
	}
	return s
}

// planDoc is a plan as JSON.
type planDoc struct {
	Input      string              `json:"input"`
	Repository string              `json:"repository"`
	FetchURL   string              `json:"fetch_url"`
	Scheme     string              `json:"scheme"`
	Git        string              `json:"git"`
	Format     string              `json:"format"`
	Head       string              `json:"head"`
	HeadTarget string              `json:"head_target,omitempty"`
	HeadOID    git.OID             `json:"head_oid,omitempty"`
	Advertised int                 `json:"refs_advertised"`
	Baseline   string              `json:"baseline,omitempty"`
	Refs       []git.AdvertisedRef `json:"refs"`
	Commits    []git.OID           `json:"commits"`
}

// planRow is one selected ref or commit, for jsonl and csv.
type planRow struct {
	Repository string  `json:"repository"`
	Kind       string  `json:"kind"`
	Name       string  `json:"name,omitempty"`
	OID        git.OID `json:"oid"`
	Peeled     git.OID `json:"peeled,omitempty"`
}

func docOf(p crawl.Plan) planDoc {
	a := p.Advertised
	return planDoc{
		Input: p.Input, Repository: p.Remote.IdentityKey, FetchURL: git.Redact(p.Remote.FetchURL),
		Scheme: p.Remote.Scheme, Git: p.Git.String(), Format: a.Format.String(), Head: a.Head.String(),
		HeadTarget: a.HeadTarget, HeadOID: a.HeadOID, Advertised: len(a.Refs), Baseline: p.Selected.Baseline,
		Refs: nonNil(p.Selected.Refs), Commits: nonNil(p.Selected.Commits),
	}
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func printPlans(cmd *ucli.Command, plans []crawl.Plan) error {
	var docs []planDoc
	var rows []planRow
	t := table{Header: []string{"REPOSITORY", "KIND", "NAME", "OID", "PEELED"}}
	for _, p := range plans {
		d := docOf(p)
		docs = append(docs, d)
		for _, r := range d.Refs {
			rows = append(rows, planRow{Repository: d.Repository, Kind: "ref", Name: r.Name, OID: r.OID, Peeled: r.Peeled})
		}
		for _, c := range d.Commits {
			rows = append(rows, planRow{Repository: d.Repository, Kind: "commit", OID: c})
		}
	}
	for _, r := range rows {
		t.Rows = append(t.Rows, []string{r.Repository, r.Kind, r.Name, string(r.OID), string(r.Peeled)})
	}
	if cmd.String("output") != "text" {
		return printRecords(cmd, rows, docs, t)
	}
	w := cmd.Root().Writer
	for i, d := range docs {
		if i > 0 {
			_, _ = io.WriteString(w, "\n")
		}
		if err := printPlanText(w, d); err != nil {
			return err
		}
	}
	return nil
}

func printPlanText(w io.Writer, d planDoc) error {
	head := d.Head
	switch {
	case d.HeadTarget != "" && d.HeadOID != "":
		head += ", " + d.HeadTarget + " at " + string(d.HeadOID)
	case d.HeadTarget != "":
		head += ", points at " + d.HeadTarget + ", which does not exist"
	case d.HeadOID != "":
		head += ", at " + string(d.HeadOID)
	}
	baseline := d.Baseline
	if baseline == "" {
		baseline = "none"
	}
	info := table{Rows: [][]string{
		{"repository", d.Repository},
		{"fetch url", d.FetchURL},
		{"git", d.Git},
		{"object format", d.Format},
		{"head", head},
		{"refs advertised", fmt.Sprint(d.Advertised)},
		{"selected", fmt.Sprintf("%d refs, %d commits", len(d.Refs), len(d.Commits))},
		{"baseline", baseline},
		{"plan", "dry run: nothing fetched, nothing written"},
	}}
	info.Header, info.Rows = info.Rows[0], info.Rows[1:]
	if err := writeTable(w, info); err != nil {
		return err
	}
	if len(d.Refs)+len(d.Commits) == 0 {
		return nil
	}
	_, _ = io.WriteString(w, "\n")
	t := table{Header: []string{"KIND", "NAME", "OID", "PEELED"}}
	for _, r := range d.Refs {
		t.Rows = append(t.Rows, []string{"ref", r.Name, string(r.OID), records.Dash(string(r.Peeled))})
	}
	for _, c := range d.Commits {
		t.Rows = append(t.Rows, []string{"commit", "-", string(c), "-"})
	}
	return writeTable(w, t)
}
