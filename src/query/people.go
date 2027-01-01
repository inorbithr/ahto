package query

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// Where an Owner's name came from when it is not the name the commits carry
// (Owner.NameFrom). Empty is the committed name, which NameCommitted names.
const (
	// NameCommitted is the name the commits carry, as committed.
	NameCommitted = ""
	// NameMailmap is the proper name the repository's .mailmap gives the commit's name or
	// email.
	NameMailmap = "mailmap"
	// NameSignedOffBy is the first Signed-off-by trailer of a commit with no author name.
	NameSignedOffBy = "signed-off-by"
	// NameEmail is the local part of a role or bot address (roleAccounts), such as
	// "changelog" for changelog@php.net. A person's address is never shown this way.
	NameEmail = "email"
	// NameCommitter is "committed by <committer>": the commit names no author, only the
	// person who committed it.
	NameCommitter = "committer"
	// NameUnknown is "unknown author": the commit names neither.
	NameUnknown = "unknown"
)

// roleAccounts are the local parts of addresses that belong to a role or a robot, not a
// person, so the local part may stand in for a missing author name.
var roleAccounts = []string{"admin", "automation", "bot", "build", "buildbot", "changelog", "ci", "cvs",
	"git", "mirror", "no-reply", "noreply", "release", "releases", "root", "svn", "sync"}

// RoleAccount is the local part of email when it is a role or bot address
// (roleAccounts), empty otherwise.
func RoleAccount(email string) string {
	local, _, ok := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	if ok && slices.Contains(roleAccounts, local) {
		return local
	}
	return ""
}

// mailmap is the repository's .mailmap at the last snapshot's HEAD (its default branch),
// read with git from the mirror once per Repo. nil when there is no mirror, no HEAD or no .mailmap.
func (r *Repo) mailmap(ctx context.Context) (*git.Mailmap, error) {
	r.mmMu.Lock()
	defer r.mmMu.Unlock()
	if r.mmRead {
		return r.mm, nil
	}
	mm, err := r.readMailmap(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err() // try again on the next request
		}
		mm = nil // a mirror git cannot read maps nothing
	}
	r.mm, r.mmRead = mm, true
	return mm, nil
}

// maxMailmap is the largest .mailmap that is read. The one of the Linux kernel has 0.1 MB.
const maxMailmap = 4 << 20

func (r *Repo) readMailmap(ctx context.Context) (*git.Mailmap, error) {
	head, err := r.Head(ctx, "commit")
	if err != nil {
		if errors.Is(err, ErrNotInLake) {
			return nil, nil // no default branch crawled
		}
		return nil, err
	}
	dir, ok, err := r.mirror()
	if err != nil || !ok {
		return nil, err
	}
	// The mirror keeps no HEAD of its own, so the blob is named by the snapshot's head.
	if _, err := r.e.git.Run(ctx, dir, nil, "cat-file", "-e", string(head)+":.mailmap"); err != nil {
		return nil, nil //nolint:nilerr // no .mailmap at HEAD
	}
	b, over, err := r.e.git.RunCapped(ctx, dir, maxMailmap, "cat-file", "blob", string(head)+":.mailmap")
	if err != nil {
		return nil, err
	}
	if over {
		return nil, nil // maps nothing, as one git cannot read
	}
	return git.ParseMailmap(b), nil
}

// nameless fills the names of the owners that have none (at their index in out) from a
// sample commit of each, so that no author shows as a blank: the first Signed-off-by
// trailer, then the local part of a role address, then "committed by <committer>", then
// "unknown author".
func (r *Repo) nameless(ctx context.Context, out []Owner, sample map[int]string) error {
	if len(sample) == 0 {
		return nil
	}
	oids := make([]any, 0, len(sample))
	marks := make([]string, 0, len(sample))
	for _, oid := range sample {
		oids = append(oids, oid)
		marks = append(marks, "?")
	}
	type found struct{ message, committer string }
	by := map[string]found{}
	err := r.e.Each(ctx, `SELECT commit_oid, coalesce(message, ''), coalesce(committer_name, '') FROM commits
WHERE commit_oid IN (`+strings.Join(marks, ", ")+`)`, oids, func(row []any) error {
		by[row[0].(string)] = found{row[1].(string), row[2].(string)}
		return nil
	})
	if err != nil {
		return err
	}
	for i, oid := range sample {
		f := by[oid]
		name, from := git.SignedOffBy(f.message), NameSignedOffBy
		if name == "" {
			name, from = RoleAccount(deref(out[i].Email)), NameEmail
		}
		if name == "" && strings.TrimSpace(f.committer) != "" {
			name, from = "committed by "+strings.TrimSpace(f.committer), NameCommitter
		}
		if name == "" {
			name, from = "unknown author", NameUnknown
		}
		out[i].Name, out[i].NameFrom = &name, from
	}
	return nil
}

// add counts b into o: commits summed, the earliest first and the latest last change. It
// writes through o's First and Last, so they must be o's own.
func (o *Owner) add(b Owner) {
	o.Commits += b.Commits
	if b.First != nil {
		if o.First == nil {
			o.First = new(*b.First)
		} else if *b.First < *o.First {
			*o.First = *b.First
		}
	}
	if b.Last != nil {
		if o.Last == nil {
			o.Last = new(*b.Last)
		} else if *b.Last > *o.Last {
			*o.Last = *b.Last
		}
	}
}

// AuthorKeySQL is the SQL that tells one author from another in a row of commits or
// path_changes aliased alias, as the counts of authors do: the email, or the name when the
// email is NULL or empty. It does not apply the .mailmap; Repo.authorKey builds on it.
func AuthorKeySQL(alias string) string {
	p := ""
	if alias != "" {
		p = alias + "."
	}
	return "coalesce(nullif(" + p + "author_email, ''), " + p + "author_name)"
}

// authorKey is AuthorKeySQL after the repository's .mailmap has mapped the commit's name
// and email, so two addresses the map joins count as one person (as Authors counts them).
// The map is a VALUES relation the key looks up in a scalar subquery, which DuckDB plans as
// one hash join however many entries the map has.
func (r *Repo) authorKey(ctx context.Context, alias string) (string, error) {
	raw := AuthorKeySQL(alias)
	m, err := r.mappedKeys(ctx)
	if err != nil || m == "" {
		return raw, err
	}
	p := ""
	if alias != "" {
		p = alias + "."
	}
	return "coalesce((SELECT m.k FROM " + m + " WHERE m.n = coalesce(" + p + "author_name, '') AND m.e = coalesce(" +
		p + "author_email, '')), " + raw + ")", nil
}

// mappedKeys is a SQL relation "(VALUES (name, email, key), ...) m(n, e, k)" with a row for
// each distinct author (a NULL email is the empty one) the .mailmap changes, k being the key
// of the mapped person (the mapped email, else the mapped name). It is empty when the map
// changes no author. It is read once per Repo, and only for the commits of this repository.
func (r *Repo) mappedKeys(ctx context.Context) (string, error) {
	mm, err := r.mailmap(ctx)
	if err != nil || mm.Len() == 0 {
		return "", err
	}
	r.mmMu.Lock()
	defer r.mmMu.Unlock()
	if r.akRead {
		return r.ak, nil
	}
	res, err := r.e.SQL(ctx, `SELECT DISTINCT author_name, author_email FROM commits
WHERE commit_oid IN (SELECT commit_oid FROM repo_commits WHERE repo_id = ?)`, r.Row.RepoID)
	if err != nil {
		return "", err
	}
	r.ak = mappedValues(mm, res.Rows)
	r.akRead = true
	return r.ak, nil
}

// mappedValues is the relation mappedKeys describes, for the rows (author_name,
// author_email) of the repository's commits; empty when the map changes none of them.
func mappedValues(mm *git.Mailmap, authors [][]any) string {
	lit := func(s string) string {
		return "'" + strings.ReplaceAll(strings.ReplaceAll(s, "\x00", ""), "'", "''") + "'"
	}
	var rows []string
	seen := map[[2]string]bool{}
	for _, row := range authors {
		name, _ := row[0].(string)
		email, _ := row[1].(string)
		if seen[[2]string{name, email}] {
			continue // NULL and empty are one row: a second would double the join
		}
		seen[[2]string{name, email}] = true
		n, e, ok := mm.Map(name, email)
		if !ok {
			continue
		}
		key := n
		if strings.TrimSpace(e) != "" {
			key = e
		}
		own := name
		if email != "" {
			own = email
		}
		if key == "" || key == own {
			continue // the same key as the commit's own
		}
		rows = append(rows, "("+lit(name)+", "+lit(email)+", "+lit(key)+")")
	}
	if len(rows) == 0 {
		return ""
	}
	return "(VALUES " + strings.Join(rows, ", ") + ") m(n, e, k)"
}
