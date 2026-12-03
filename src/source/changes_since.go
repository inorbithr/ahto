package source

import (
	"context"

	"github.com/inorbithr/ahto/src/function"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/query"
)

// atVersion names the snapshot the lake is at (every lake's id and manifest sequence).
// Every lake built-in's answer is cached per snapshot as well as per commit (lake), so a
// ref that moved with a crawl or rows that a parse rewrote are read again.
func (s *Server) atVersion() string {
	if st := s.peek(); st != nil {
		return st.at
	}
	return ""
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
