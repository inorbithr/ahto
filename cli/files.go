package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/filelist"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/perf"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/records"
)

// repoFlag is --repo on the commands that read one repository.
func repoFlag() ucli.Flag {
	return &ucli.StringFlag{Name: "repo", Usage: "the repository, an id or a name from `ahto repo list`; optional when the lake has one"}
}

// FilesCommand returns the "files" command: the files of a tree in the lake, like
// `git ls-tree -r` (atlas/rfc/0004, CLI).
func FilesCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "files",
		Usage:       "list the files at a ref or an object id",
		Description: "With neither, the files at the default branch.",
		Category:    "Ask the lake",
		ArgsUsage:   "[path-prefix]",
		Flags: []ucli.Flag{repoFlag(), &ucli.StringFlag{
			Name: "at", Usage: "HEAD, a ref of the last snapshot (main, refs/tags/v1) or a commit, tag or tree id; default HEAD, the remote's default branch, or the one crawled tip when that branch was not crawled",
		}, outputFlag()},
		Action: files,
	}
}

// HistoryCommand returns the "history" command: the commits of the first-parent history
// of the default branch, or of --at, that change a path, newest first, like
// `git log --no-renames --first-parent <rev> -- <path>`.
func HistoryCommand() *ucli.Command {
	return &ucli.Command{
		Name:        "history",
		Usage:       "list the commits that change a path",
		Description: "The first-parent commits of the default branch, or of --at.",
		Category:    "Ask the lake",
		ArgsUsage:   "<path>",
		Flags: []ucli.Flag{repoFlag(), &ucli.StringFlag{
			Name: "at", Usage: "HEAD, a ref of the last snapshot or a commit or tag id to walk from; default as for files",
		}, outputFlag()},
		Action: history,
	}
}

// scope is a repository and its last snapshot, opened for reading.
type scope struct {
	lakes  []*lake.Lake // lake.dir first, then the lake locations (readLakes)
	engine *query.Engine
	repo   *query.Repo
}

func (s *scope) close() {
	if s.engine != nil {
		_ = s.engine.Close()
	}
	closeLakes(s.lakes)
}

// openScope opens every lake and one query engine over them for --repo, or for the only
// repository that is not removed.
func openScope(ctx context.Context, cmd *ucli.Command) (*scope, error) {
	ls, err := readLakes(ctx)
	if err != nil {
		return nil, err
	}
	s := &scope{lakes: ls}
	endCat := perf.Span(ctx, "catalog")
	c, err := crawl.LoadCatalog(ls...)
	endCat()
	if err != nil {
		s.close()
		return nil, err
	}
	row, err := c.Select(cmd.String("repo"), "--repo")
	if err != nil {
		s.close()
		return nil, err
	}
	if s.engine, err = query.OpenLakes(ctx, ls); err != nil {
		s.close()
		return nil, err
	}
	if s.repo, err = s.engine.Repo(row); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

// at resolves --at to an object of kind to, as query.Repo.At does.
func (s *scope) at(ctx context.Context, at, to string) (git.OID, error) {
	o, err := s.repo.At(ctx, at, to)
	if err != nil {
		return "", fmt.Errorf("--at: %w", err)
	}
	return o, nil
}

// blob reads one object of the repository's mirror by its id.
func (s *scope) blob(ctx context.Context, oid string) ([]byte, error) {
	return s.blobUpTo(ctx, git.OID(oid), 0)
}

// blobUpTo is blob for a reader that takes at most most bytes: a larger one is a *git.TooLargeError and is not read.
func (s *scope) blobUpTo(ctx context.Context, oid git.OID, most int64) ([]byte, error) {
	dir, err := s.engine.MirrorDir(s.repo.Row.RepoID)
	if err != nil {
		return nil, err
	}
	runner, err := git.NewRunner(s.lakes[0].Settings().Git, git.Target{})
	if err != nil {
		return nil, err
	}
	st, err := runner.OpenStream(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = st.Close() }()
	return st.Blob(ctx, oid, most)
}

// stamp is what the listing was read from: every lake's id and published manifest. With
// several lakes it never equals the stamp the front binary reads from lake.dir alone, so
// the front leaves the call to cli.
func (s *scope) stamp(version string) filelist.Stamp {
	ids, names := make([]string, len(s.lakes)), make([]string, len(s.lakes))
	for i, l := range s.lakes {
		ids[i], names[i] = l.ID(), l.CurrentName()
	}
	return filelist.Stamp{Version: version, LakeID: strings.Join(ids, "+"), Manifest: strings.Join(names, " ")}
}

// files lists the whole tree, saves the listing in the lake's cache for the `ahto` front
// binary (entrypoint/main.go), then prints the files under the prefix. The front answers
// the next call for the same --repo and --at from that cache while the lake publishes no
// new manifest (atlas/studies/0008).
func files(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() > 1 {
		return errors.New("files takes at most one path prefix")
	}
	s, err := openScope(ctx, cmd)
	if err != nil {
		return err
	}
	defer s.close()
	endAt := perf.Span(ctx, "at")
	tree, err := s.at(ctx, cmd.String("at"), "tree")
	endAt()
	if err != nil {
		return err
	}
	endFiles := perf.Span(ctx, "files")
	fs, err := s.repo.Files(ctx, tree, "")
	endFiles()
	if err != nil {
		return err
	}
	endSave := perf.Span(ctx, "cache.save")
	_ = filelist.Save(s.lakes[0].Dir(), s.stamp(cmd.Root().Version), filelist.Key(cmd.String("repo"), cmd.String("at")), fs) // best effort
	endSave()
	defer perf.Span(ctx, "print")()
	return filelist.Write(cmd.Root().Writer, cmd.String("output"), filelist.Filter(fs, cmd.Args().First()))
}

type historyDoc struct {
	Commit   string  `json:"commit"`
	AuthorTS *int64  `json:"author_ts"`
	Author   *string `json:"author"`
	Subject  *string `json:"subject"`
}

func history(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 1 || strings.Trim(cmd.Args().First(), "/") == "" {
		return errors.New("history takes one path: a file or a directory")
	}
	s, err := openScope(ctx, cmd)
	if err != nil {
		return err
	}
	defer s.close()
	head, err := s.at(ctx, cmd.String("at"), "commit")
	if err != nil {
		return err
	}
	commits, _, err := s.repo.History(ctx, head, cmd.Args().First(), "", 0, query.Range{}, false)
	if err != nil {
		return err
	}
	docs := make([]historyDoc, 0, len(commits))
	t := table{Header: []string{"COMMIT", "DATE", "AUTHOR", "SUBJECT"}}
	for _, c := range commits {
		d := historyDoc{Commit: c.Commit, AuthorTS: c.AuthorTS, Author: c.Author, Subject: c.Subject}
		docs = append(docs, d)
		date := "-"
		if d.AuthorTS != nil {
			date = time.Unix(*d.AuthorTS, 0).UTC().Format(time.RFC3339)
		}
		t.Rows = append(t.Rows, []string{d.Commit, date, records.Dash(deref(d.Author)), deref(d.Subject)})
	}
	return printRecords(cmd, docs, nil, t)
}

// optText is a nullable VARCHAR cell as a pointer.
func optText(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
