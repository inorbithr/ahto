package source

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
)

// repoVersion is the last manifest at which what the lake says of one repository changed, and
// its position (lake.Position), which names it.
type repoVersion struct {
	m    lake.Manifest
	at   string
	repo string // query.Repo.Version there
}

// repoVersion names the lake snapshot at which the answers about repo last changed. Every lake
// built-in's answer is cached per version as well as per commit (lake), so a ref that moved with
// a crawl or rows that a parse rewrote are read again, and a crawl of another repository keeps
// the answers. For a name the catalog does not find it is the snapshot the lake is at.
func (s *Server) repoVersion(repo string) string {
	st := s.peek()
	if st == nil {
		return ""
	}
	if st.catalog != nil {
		if row, err := st.catalog.Select(repo, "repo"); err == nil {
			return st.version(row.RepoID)
		}
	}
	return st.at
}

// comingVersion names the commit that a sync is bringing in for repo, "" for none: an answer from before
// it does not say that it is from an old commit (unreadHint).
func (s *Server) comingVersion(repo string) string {
	st := s.peek()
	if st == nil || st.catalog == nil {
		return ""
	}
	row, err := st.catalog.Select(repo, "repo")
	if err != nil {
		return ""
	}
	r := st.repos[row.RepoID]
	if r == nil {
		return ""
	}
	return string(r.Bringing())
}

// version names the lake snapshot at which the answers about the repository with this id last
// changed: st's own where none is known.
func (st *state) version(id string) string {
	if v, ok := st.since[id]; ok {
		return v.at
	}
	return st.at
}

// keepVersions fills st.since: a repository keeps the version it had in prev when nothing the
// lake holds of it changed since (query.SameRepo, Engine.SameSince), and then also its head uses
// index. When that cannot be told it starts a new version, and its next index starts from the
// last one (query.Repo.KeepUses).
func (s *Server) keepVersions(ctx context.Context, st, prev *state, ms []lake.Manifest) {
	st.since = map[string]repoVersion{}
	if len(ms) != 1 {
		return
	}
	same := map[int64]bool{} // by the sequence of the version's manifest
	for id, r := range st.repos {
		st.since[id] = repoVersion{ms[0], st.at, r.Version()}
		if prev == nil {
			continue
		}
		v, ok := prev.since[id]
		if !ok || v.repo != r.Version() || !query.SameRepo(v.m, ms[0], id) {
			r.KeepUses(prev.repos[id], false)
			continue
		}
		keep, known := same[v.m.Seq]
		if !known {
			var err error
			if keep, err = st.engine.SameSince(ctx, v.m); err != nil {
				s.logger.Warn().Err(err).Msg("source: the kept answers start over")
			}
			same[v.m.Seq] = keep
		}
		if keep {
			st.since[id] = v
		}
		r.KeepUses(prev.repos[id], keep)
	}
}

// changesSince is changes_since (RFC 0042): what changed since a commit, tag or branch,
// in one call.
func (s *Server) changesSince() function.Builtin {
	return s.lake(function.Builtin{
		Name: "changes_since", Title: "Changes since a commit or tag", Category: function.CategoryHistory, Pure: true,
		Description: "What changed since a commit, tag or branch, in one answer: the commits reachable from the commit and not from rev, merges left out, as git log --no-merges rev..HEAD lists them, " +
			"newest first. Each row is a commit with its author (emails hidden), time, subject, body (the message after the subject, cut at 2048 characters, a cut body ends with …) and the files it changed. " +
			"Ask it \"what changed since v1.4\" instead of reading git log. An unknown rev is an error that names it. With path, only the commits that change a file at or under it, and only those files; limit keeps the newest rows.",
		Tags: []string{"agent", "history", "release", "changelog", "log", "since"},
		Params: []function.Param{
			{Name: "rev", Type: function.ParamString, Required: true, Description: "a commit id (full or at least 4 hex digits), a tag or a branch of the last snapshot"},
			pathParam, limitParam(50)},
		Columns: []function.Col{{Name: "commit_oid", Type: function.Text, Description: "the commit's full id"}, {Name: "time", Type: function.Int, Description: "author time, Unix seconds"},
			authorCol, {Name: "subject", Type: function.Text, Description: "the commit's subject line"},
			{Name: "body", Type: function.Text, Description: "the message after the subject line, trimmed; empty when there is none"},
			{Name: "files", Type: function.Int, Description: "how many files the commit changed (under path, when given)"},
			{Name: "paths", Type: function.Text, Description: "the first 20 of those files, comma separated"}},
	}, func(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
		not, err := r.At(ctx, call.Args["rev"], "commit")
		if err != nil {
			return query.Named{}, err
		}
		return r.SinceQuery(ctx, c, not, call.Args["path"], call.Int("limit"))
	})
}

// maxPatchBytes is how much of a diff commit_diff answers unless max_bytes says more.
const maxPatchBytes = 1 << 20

// maxPatchCap is the most max_bytes allows: the gateway's loopback takes a message of at
// most protocol.MaxBodyBytes, and the row around the patch (names, the commit id, the run
// record) takes the rest, so a patch of up to this still gets through every surface.
const maxPatchCap = protocol.MaxBodyBytes - 1<<20

// commitDiff is commit_diff: the diff of the commit against its first parent, read from the
// repository's mirror with git.
func (s *Server) commitDiff(ctx context.Context, r *query.Repo, c git.OID, call function.BuiltinCall) (query.Named, error) {
	st := s.peek()
	if st == nil {
		return query.Named{}, errors.New("source: the lake is not open")
	}
	dir, err := st.engine.MirrorDir(r.Row.RepoID)
	if err != nil {
		return query.Named{}, err
	}
	commit, err := r.Commit(ctx, c)
	if err != nil {
		return query.Named{}, err
	}
	var parent git.OID
	if len(commit.Parents) > 0 {
		parent = git.OID(commit.Parents[0])
	}
	patch, truncated, err := s.runner.Patch(ctx, dir, c, parent, call.Args["path"], call.Int("max_bytes"))
	if err != nil {
		if ctx.Err() != nil {
			return query.Named{}, ctx.Err()
		}
		// The git error names the mirror's directory: the log has it, the client not.
		s.logger.Warn().Err(err).Str("repo", r.Row.RepoID).Msg("source: git diff-tree failed")
		return query.Named{}, status.Errorf(codes.Internal, "git diff of %s failed on the mirror", c)
	}
	return query.Named{SQL: `SELECT ? AS commit, ? AS patch, ? AS truncated`, Args: []any{string(c), patch, truncated}, Release: func() {}}, nil
}
