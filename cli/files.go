package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/0x19/ahto/src/crawl"
	"github.com/0x19/ahto/src/git"
	"github.com/0x19/ahto/src/lake"
	"github.com/0x19/ahto/src/query"
)

// repoFlag is --repo on the commands that read one repository.
func repoFlag() ucli.Flag {
	return &ucli.StringFlag{Name: "repo", Usage: "the repository, an id or a name from `ahto repo list`; optional when the lake has one"}
}

// FilesCommand returns the "files" command: the files of a tree in the lake, like
// `git ls-tree -r` (atlas/rfc/0004, CLI).
func FilesCommand() *ucli.Command {
	return &ucli.Command{
		Name:      "files",
		Usage:     "the files at the default branch, a ref or an object id",
		ArgsUsage: "[path-prefix]",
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
		Name:      "history",
		Usage:     "the first-parent commits of the default branch, or of --at, that change a path",
		ArgsUsage: "<path>",
		Flags: []ucli.Flag{repoFlag(), &ucli.StringFlag{
			Name: "at", Usage: "HEAD, a ref of the last snapshot or a commit or tag id to walk from; default as for files",
		}, outputFlag()},
		Action: history,
	}
}

// scope is a repository and its last snapshot, opened for reading.
type scope struct {
	lake     *lake.Lake
	engine   *query.Engine
	repo     lake.RepositoryRow
	snapshot string
}

func (s *scope) close() {
	if s.engine != nil {
		_ = s.engine.Close()
	}
	_ = s.lake.Close()
}

// openScope opens the lake and the query engine for --repo, or for the only repository
// that is not removed.
func openScope(ctx context.Context, cmd *ucli.Command) (*scope, error) {
	l, err := openLake(ctx, lake.Read)
	if err != nil {
		return nil, err
	}
	s := &scope{lake: l}
	c, err := crawl.LoadCatalog(l)
	if err != nil {
		s.close()
		return nil, err
	}
	if name := cmd.String("repo"); name != "" {
		s.repo, err = c.Find(name)
	} else {
		var live []lake.RepositoryRow
		for _, r := range c.Repos() {
			if r.RemovedRun == nil {
				live = append(live, r)
			}
		}
		if len(live) == 1 {
			s.repo = live[0]
		} else {
			err = fmt.Errorf("the lake has %d repositories; name one with --repo", len(live))
		}
	}
	if err != nil {
		s.close()
		return nil, err
	}
	s.snapshot = l.Current().Repos[s.repo.RepoID].LastSnapshot
	if s.snapshot == "" {
		s.close()
		return nil, fmt.Errorf("%s has no snapshot yet; crawl it first", s.repo.DisplayName)
	}
	if s.engine, err = query.Open(ctx, l); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

// errNotInLake is the error of peel for an object the lake does not have.
var errNotInLake = errors.New("is not in the lake")

// ref returns the object id a ref of the last snapshot points at, peeled when peeled is
// true: name is a full ref name or a branch or tag name.
func (s *scope) ref(ctx context.Context, name string, peeled bool) (git.OID, bool, error) {
	col := "target_oid"
	if peeled {
		col = "coalesce(peeled_oid, target_oid)"
	}
	for _, full := range []string{name, "refs/heads/" + name, "refs/tags/" + name} {
		res, err := s.engine.SQL(ctx, "SELECT "+col+" FROM refs WHERE snapshot_id = ? AND name = ?", s.snapshot, full)
		if err != nil {
			return "", false, err
		}
		if len(res.Rows) > 0 {
			return git.OID(res.Rows[0][0].(string)), true, nil
		}
	}
	return "", false, nil
}

// peel follows a tag to what it points at and a commit to its tree until it reaches an
// object of kind to, "commit" or "tree".
func (s *scope) peel(ctx context.Context, o git.OID, to string) (git.OID, error) {
	for range 16 {
		res, err := s.engine.SQL(ctx, `SELECT 'commit', tree_oid FROM commits WHERE commit_oid = $1
UNION ALL SELECT 'tag', target_oid FROM tags WHERE tag_oid = $1
UNION ALL SELECT 'tree', tree_oid FROM trees WHERE tree_oid = $1 LIMIT 1`, string(o))
		if err != nil {
			return "", err
		}
		if len(res.Rows) == 0 {
			return "", fmt.Errorf("object %s %w", o, errNotInLake)
		}
		switch kind := res.Rows[0][0].(string); kind {
		case to:
			return o, nil
		case "tree":
			return "", fmt.Errorf("object %s is a tree, not a %s", o, to)
		}
		o = git.OID(res.Rows[0][1].(string))
	}
	return "", fmt.Errorf("object %s: more than 16 tags to peel", o)
}

// at resolves --at to an object of kind to ("commit" or "tree"): empty and HEAD are the
// snapshot's default branch, else a ref of the last snapshot, else a full object id. A
// ref the snapshot records but the crawl did not select is refused with what to do.
func (s *scope) at(ctx context.Context, at, to string) (git.OID, error) {
	if at == "" || at == "HEAD" {
		return s.head(ctx, to)
	}
	o, ok, err := s.ref(ctx, at, true)
	if err != nil {
		return "", err
	}
	if !ok {
		if _, _, perr := git.ParseOID(at); perr != nil {
			return "", fmt.Errorf("--at %q is not a ref of the last snapshot of %s nor a full object id", at, s.repo.DisplayName)
		}
		return s.peel(ctx, git.OID(strings.ToLower(at)), to)
	}
	p, err := s.peel(ctx, o, to)
	if errors.Is(err, errNotInLake) {
		return "", fmt.Errorf("%s of %s points at %s, which was not crawled; crawl it (--branch, --tag, --all-branches) or pass --at a crawled ref or commit id", at, s.repo.DisplayName, o)
	}
	return p, err
}

// head is the snapshot's default branch peeled to to. The snapshot records every ref the
// remote advertised, crawled or not (atlas/rfc/0004, Phase 2, slice B): when the default
// branch was not crawled, as after crawl --commit <id> --baseline none, head is the one
// tip the lake crawled for the repository, and it fails when there are none or several.
func (s *scope) head(ctx context.Context, to string) (git.OID, error) {
	res, err := s.engine.SQL(ctx, "SELECT head_target FROM snapshots WHERE snapshot_id = ?", s.snapshot)
	if err != nil {
		return "", err
	}
	branch := "(none)"
	if len(res.Rows) > 0 && res.Rows[0][0] != nil {
		branch = res.Rows[0][0].(string)
		o, ok, err := s.ref(ctx, branch, true)
		if err != nil {
			return "", err
		}
		if ok {
			p, err := s.peel(ctx, o, to)
			if !errors.Is(err, errNotInLake) {
				return p, err
			}
		}
	}
	tips, err := s.crawledTips(ctx)
	if err != nil {
		return "", err
	}
	if len(tips) == 1 {
		return s.peel(ctx, tips[0], to)
	}
	return "", fmt.Errorf("the default branch %s of %s was not crawled and the lake has %d crawled tips for it; pass --at a crawled ref or commit id", branch, s.repo.DisplayName, len(tips))
}

// crawledTips are the tips the lake has for the repository: the refs the last snapshot
// selected and the tips whose whole history was crawled, that the lake has commits for.
func (s *scope) crawledTips(ctx context.Context) ([]git.OID, error) {
	tips := slices.Clone(s.lake.Current().Repos[s.repo.RepoID].CompleteTips)
	res, err := s.engine.SQL(ctx, "SELECT fetched_oid FROM refs WHERE snapshot_id = ? AND selected AND fetched_oid IS NOT NULL", s.snapshot)
	if err != nil {
		return nil, err
	}
	for _, r := range res.Rows {
		tips = append(tips, r[0].(string))
	}
	slices.Sort(tips)
	var out []git.OID
	for _, t := range slices.Compact(tips) {
		c, err := s.peel(ctx, git.OID(t), "commit")
		if errors.Is(err, errNotInLake) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

// pathFilter is the SQL condition that col is path or under it, with its two arguments.
func pathFilter(col, path string) (string, []any) {
	path = strings.TrimSuffix(path, "/")
	if path == "" {
		return "true", nil
	}
	return fmt.Sprintf("(%s = ? OR starts_with(%s, ?))", col, col), []any{path, path + "/"}
}

type fileDoc struct {
	Path     *string `json:"path"`
	Mode     string  `json:"mode"`
	Kind     string  `json:"kind"`
	OID      string  `json:"oid"`
	Language *string `json:"language"`
}

func files(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() > 1 {
		return errors.New("files takes at most one path prefix")
	}
	s, err := openScope(ctx, cmd)
	if err != nil {
		return err
	}
	defer s.close()
	tree, err := s.at(ctx, cmd.String("at"), "tree")
	if err != nil {
		return err
	}
	cond, args := pathFilter("f.path", cmd.Args().First())
	res, err := s.engine.SQL(ctx, `SELECT f.path, f.mode, f.kind, f.oid, v.language
FROM files_at(?) f LEFT JOIN file_versions v ON v.path = f.path AND v.blob_oid = f.oid AND v.mode = f.mode
WHERE `+cond+` ORDER BY f.path`, append([]any{string(tree)}, args...)...)
	if err != nil {
		return err
	}
	docs := make([]fileDoc, 0, len(res.Rows))
	t := table{header: []string{"PATH", "MODE", "KIND", "OID", "LANGUAGE"}}
	for _, r := range res.Rows {
		d := fileDoc{Path: optText(r[0]), Mode: r[1].(string), Kind: r[2].(string), OID: r[3].(string), Language: optText(r[4])}
		docs = append(docs, d)
		t.rows = append(t.rows, []string{cell(r[0]), d.Mode, d.Kind, d.OID, dash(cell(r[4]))})
	}
	return printRecords(cmd, docs, nil, t)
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
	// The first-parent chain from the head, as far as the lake has parents.
	res, err := s.engine.SQL(ctx, `SELECT p.commit_oid, p.parent_oid FROM commit_parents p
JOIN repo_commits rc ON rc.commit_oid = p.commit_oid WHERE rc.repo_id = ? AND p.idx = 0`, s.repo.RepoID)
	if err != nil {
		return err
	}
	first := make(map[string]string, len(res.Rows))
	for _, r := range res.Rows {
		first[r[0].(string)] = r[1].(string)
	}
	var chain []string
	for o, ok := string(head), true; ok && len(chain) <= len(first); o, ok = first[o] {
		chain = append(chain, o)
	}
	// The commits of the chain that change the path, with their author and subject.
	cond, args := pathFilter("path", cmd.Args().First())
	res, err = s.engine.SQL(ctx, `SELECT c.commit_oid, c.author_ts, c.author_name, split_part(c.message, chr(10), 1)
FROM commits_of(?) c WHERE c.commit_oid IN (SELECT commit_oid FROM changes WHERE `+cond+`)`,
		append([]any{s.repo.RepoID}, args...)...)
	if err != nil {
		return err
	}
	byID := make(map[string]historyDoc, len(res.Rows))
	for _, r := range res.Rows {
		d := historyDoc{Commit: r[0].(string), Author: optText(r[2]), Subject: optText(r[3])}
		if ts, ok := r[1].(int64); ok {
			d.AuthorTS = &ts
		}
		byID[d.Commit] = d
	}
	docs := []historyDoc{}
	t := table{header: []string{"COMMIT", "DATE", "AUTHOR", "SUBJECT"}}
	for _, o := range chain {
		d, ok := byID[o]
		if !ok {
			continue
		}
		docs = append(docs, d)
		date := "-"
		if d.AuthorTS != nil {
			date = time.Unix(*d.AuthorTS, 0).UTC().Format(time.RFC3339)
		}
		t.rows = append(t.rows, []string{d.Commit, date, dash(deref(d.Author)), deref(d.Subject)})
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
