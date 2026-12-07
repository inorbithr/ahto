package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/perf"
	"github.com/inorbithr/ahto/src/records"
)

// RepoCommand returns the "repo" command group: list, show and rm (atlas/rfc/0004, CLI).
func RepoCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "repo",
		Usage:    "list, show and remove the repositories in the lake",
		Category: "Look after the lake",
		Commands: []*ucli.Command{
			{
				Name: "list", Usage: "list the repositories in the lake",
				Flags: []ucli.Flag{
					&ucli.BoolFlag{Name: "all", Usage: "removed repositories too"},
					outputFlag(),
				},
				Action: repoList,
			},
			{
				Name: "show", Usage: "show a repository's remotes, refs and last runs", Description: "The refs are those of the last snapshot.",
				ArgsUsage: "<repo>", Flags: []ucli.Flag{outputFlag()}, Action: repoShow,
			},
			{
				Name: "rm", Usage: "remove a repository; its objects stay in the lake until a gc",
				ArgsUsage: "<repo>", Flags: []ucli.Flag{outputFlag()}, Action: repoRm,
			},
		},
	}
}

// openLake opens the lake of the command's settings.
func openLake(ctx context.Context, mode lake.Mode) (*lake.Lake, error) {
	defer perf.Span(ctx, "lake.open")()
	cfg, _ := config.FromContext[Settings](ctx)
	return lake.Open(ctx, cfg.Lake, mode)
}

// readLakes opens for reading every lake of the command's settings: lake.dir, then the
// lake locations (lake.OpenAll). Every command that reads reads them all, as the server
// does (atlas/rfc/0004, Reading several lakes).
func readLakes(ctx context.Context) ([]*lake.Lake, error) {
	defer perf.Span(ctx, "lake.open")()
	cfg, _ := config.FromContext[Settings](ctx)
	return lake.OpenAll(ctx, cfg.Lake)
}

// closeLakes closes every lake of ls.
func closeLakes(ls []*lake.Lake) {
	for _, l := range ls {
		_ = l.Close()
	}
}

// repoDoc is a repository as JSON.
type repoDoc struct {
	RepoID       string `json:"repo_id"`
	Name         string `json:"name"`
	IdentityKey  string `json:"identity_key"`
	ObjectFormat string `json:"object_format"`
	CreatedRun   string `json:"created_run"`
	RemovedRun   string `json:"removed_run,omitempty"`
	LastSnapshot string `json:"last_snapshot,omitempty"`
	Remotes      int    `json:"remotes"`
}

func docOfRepo(c *crawl.Catalog, m lake.Manifest, r lake.RepositoryRow) repoDoc {
	d := repoDoc{RepoID: r.RepoID, Name: r.DisplayName, IdentityKey: r.IdentityKey, ObjectFormat: r.ObjectFormat,
		CreatedRun: r.CreatedRun, LastSnapshot: m.Repos[r.RepoID].LastSnapshot, Remotes: len(c.Remotes(r.RepoID))}
	if r.RemovedRun != nil {
		d.RemovedRun = *r.RemovedRun
	}
	return d
}

func repoList(ctx context.Context, cmd *ucli.Command) error {
	ls, err := readLakes(ctx)
	if err != nil {
		return err
	}
	defer closeLakes(ls)
	c, err := crawl.LoadCatalog(ls...)
	if err != nil {
		return err
	}
	docs := []repoDoc{}
	t := table{Header: []string{"REPOSITORY", "ID", "IDENTITY", "FORMAT", "REMOTES", "SNAPSHOT", "REMOVED"}}
	for _, r := range c.Repos() {
		if r.RemovedRun != nil && !cmd.Bool("all") {
			continue
		}
		d := docOfRepo(c, ls[c.Lake(r.RepoID)].Current(), r)
		docs = append(docs, d)
		t.Rows = append(t.Rows, []string{d.Name, d.RepoID, d.IdentityKey, d.ObjectFormat, fmt.Sprint(d.Remotes), records.Dash(short(d.LastSnapshot)), records.Dash(short(d.RemovedRun))})
	}
	return printRecords(cmd, docs, nil, t)
}

// repoShowDoc is repo show as JSON.
type repoShowDoc struct {
	repoDoc
	RemoteURLs []string           `json:"remote_urls"`
	Refs       []lake.RefRow      `json:"refs"`
	Runs       []lake.CrawlRunRow `json:"runs"`
}

// lastRuns is how many crawl runs repo show prints.
const lastRuns = 5

func repoShow(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New("repo show needs one repository: an id or a name from `ahto repo list`")
	}
	ls, err := readLakes(ctx)
	if err != nil {
		return err
	}
	defer closeLakes(ls)
	c, err := crawl.LoadCatalog(ls...)
	if err != nil {
		return err
	}
	r, err := c.Find(cmd.Args().First())
	if err != nil {
		return err
	}
	l := ls[c.Lake(r.RepoID)] // the lake that owns it holds its refs and runs
	d := repoShowDoc{repoDoc: docOfRepo(c, l.Current(), r), RemoteURLs: []string{}, Refs: []lake.RefRow{}, Runs: []lake.CrawlRunRow{}}
	for _, rm := range c.Remotes(r.RepoID) {
		d.RemoteURLs = append(d.RemoteURLs, rm.URL)
	}
	if d.LastSnapshot != "" {
		refs, err := lake.ReadTable[lake.RefRow](l, lake.TableRefs)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			if ref.SnapshotID == d.LastSnapshot {
				d.Refs = append(d.Refs, ref)
			}
		}
	}
	runs, err := lake.ReadTable[lake.CrawlRunRow](l, lake.TableCrawlRuns)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.RepoID == r.RepoID {
			d.Runs = append(d.Runs, run)
		}
	}
	slices.SortFunc(d.Runs, func(a, b lake.CrawlRunRow) int { return int(b.ManifestSeq - a.ManifestSeq) })
	d.Runs = d.Runs[:min(len(d.Runs), lastRuns)]

	t := table{Header: []string{"KIND", "NAME", "OID", "SELECTED"}}
	for _, ref := range d.Refs {
		t.Rows = append(t.Rows, []string{"ref", refName(ref), ref.TargetOID, fmt.Sprint(ref.Selected)})
	}
	if cmd.String("output") != "text" {
		return printRecords(cmd, d.Refs, d, t)
	}
	w := cmd.Root().Writer
	removed := d.RemovedRun
	if removed == "" {
		removed = "no"
	}
	info := table{Header: []string{"repository", d.Name}, Rows: [][]string{
		{"id", d.RepoID},
		{"identity key", d.IdentityKey},
		{"object format", d.ObjectFormat},
		{"last snapshot", records.Dash(d.LastSnapshot)},
		{"removed", removed},
	}}
	for _, u := range d.RemoteURLs {
		info.Rows = append(info.Rows, []string{"remote", u})
	}
	if err := writeTable(w, info); err != nil {
		return err
	}
	if len(d.Refs) > 0 {
		_, _ = io.WriteString(w, "\n")
		if err := writeTable(w, t); err != nil {
			return err
		}
	}
	if len(d.Runs) > 0 {
		_, _ = io.WriteString(w, "\n")
		rt := table{Header: []string{"RUN", "FINISHED", "STATUS", "COMMITS", "TREES", "BLOBS", "TAGS"}}
		for _, run := range d.Runs {
			rt.Rows = append(rt.Rows, []string{run.RunID, time.UnixMicro(run.FinishedTS).UTC().Format(time.RFC3339), run.Status,
				fmt.Sprint(run.NewCommits), fmt.Sprint(run.NewTrees), fmt.Sprint(run.NewBlobs), fmt.Sprint(run.NewTags)})
		}
		return writeTable(w, rt)
	}
	return nil
}

func repoRm(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 {
		return errors.New("repo rm needs one repository: an id or a name from `ahto repo list`")
	}
	l, err := openLake(ctx, lake.Write)
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	r, err := crawl.Remove(ctx, l, cmd.Args().First())
	if err != nil {
		return err
	}
	c, err := crawl.LoadCatalog(l)
	if err != nil {
		return err
	}
	d := docOfRepo(c, l.Current(), r)
	t := table{Header: []string{"REPOSITORY", "ID", "REMOVED"}, Rows: [][]string{{d.Name, d.RepoID, d.RemovedRun}}}
	return printRecords(cmd, []repoDoc{d}, d, t)
}

// refName is a ref's name, or its raw bytes quoted when they are not UTF-8.
func refName(r lake.RefRow) string {
	if r.Name != nil {
		return *r.Name
	}
	return fmt.Sprintf("%q", r.NameRaw)
}
