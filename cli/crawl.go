package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/0x19/ahto/src/config"
	"github.com/0x19/ahto/src/crawl"
	"github.com/0x19/ahto/src/git"
)

// CrawlCommand returns the "crawl" command, which fetches repositories into the lake
// (atlas/rfc/0004, CLI review).
func CrawlCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "crawl",
		Usage:     "fetch and index repositories",
		ArgsUsage: "<url|path>...",
		Flags: []ucli.Flag{
			&ucli.StringSliceFlag{Name: "branch", Usage: "a branch, refs/heads/NAME; a glob where * does not cross /; repeat for more"},
			&ucli.StringSliceFlag{Name: "tag", Usage: "a tag, refs/tags/NAME; a glob; repeat for more"},
			&ucli.StringSliceFlag{Name: "ref", Usage: "a full ref name such as refs/notes/commits; a glob; repeat for more"},
			&ucli.StringSliceFlag{Name: "commit", Usage: "a commit id that may not be at any ref; repeat for more"},
			&ucli.BoolFlag{Name: "all-branches", Usage: "every branch"},
			&ucli.StringFlag{Name: "baseline", Value: "default", Usage: "the ref \"current\" views use: default (the default branch), none or a ref"},
			&ucli.BoolFlag{Name: "dry-run", Usage: "list the remote's refs and the selection only; fetch and write nothing"},
			outputFlag(),
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if cmd.Args().Len() == 0 {
				return errors.New("crawl needs a URL or a path, for example: ahto crawl --dry-run https://github.com/golang/example")
			}
			cfg, _ := config.FromContext[Settings](ctx)
			// Every argument is checked before any git process starts.
			inputs, err := crawl.ResolveInputs(cfg.Lake, cmd.Args().Slice())
			if err != nil {
				return err
			}
			if !cmd.Bool("dry-run") {
				return errors.New("crawl: only --dry-run is built so far; fetching lands with Phase 1 task 7 (atlas/rfc/0004)")
			}
			sel := selectionFlags(cmd)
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
	t := table{header: []string{"REPOSITORY", "KIND", "NAME", "OID", "PEELED"}}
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
		t.rows = append(t.rows, []string{r.Repository, r.Kind, r.Name, string(r.OID), string(r.Peeled)})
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
	info := table{rows: [][]string{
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
	info.header, info.rows = info.rows[0], info.rows[1:]
	if err := writeTable(w, info); err != nil {
		return err
	}
	if len(d.Refs)+len(d.Commits) == 0 {
		return nil
	}
	_, _ = io.WriteString(w, "\n")
	t := table{header: []string{"KIND", "NAME", "OID", "PEELED"}}
	for _, r := range d.Refs {
		t.rows = append(t.rows, []string{"ref", r.Name, string(r.OID), dash(string(r.Peeled))})
	}
	for _, c := range d.Commits {
		t.rows = append(t.rows, []string{"commit", "-", string(c), "-"})
	}
	return writeTable(w, t)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
