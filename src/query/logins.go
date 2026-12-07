package query

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/lake"
)

// Account is the GitHub account of an author as author_logins holds it: Login when
// GitHub links one of the author's emails to an account, Unlinked when GitHub was asked
// and links none. The zero value is not asked yet (or no token).
type Account struct {
	Login    string
	Unlinked bool
}

// add folds b into a: a login wins over no login, and an unlinked answer over none.
func (a *Account) add(b Account) {
	switch {
	case a.Login != "":
	case b.Login != "":
		*a = b
	case b.Unlinked:
		a.Unlinked = true
	}
}

// Logins maps an author email (trimmed, lowercase) to its GitHub login, "" when GitHub
// links it to no account. nil holds nothing.
type Logins map[string]string

// Of is the account of email.
func (g Logins) Of(email string) Account {
	login, ok := g[loginKey(email)]
	if !ok {
		return Account{}
	}
	return Account{Login: login, Unlinked: login == ""}
}

func loginKey(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// Logins is the author_logins of the repository, read once per Repo.
func (r *Repo) Logins(ctx context.Context) (Logins, error) {
	r.lgMu.Lock()
	defer r.lgMu.Unlock()
	if r.lgRead {
		return r.lg, nil
	}
	g := Logins{}
	err := r.e.Each(ctx, `SELECT author_email, coalesce(login, '') FROM author_logins WHERE repo_id = ?`,
		[]any{r.Row.RepoID}, func(row []any) error {
			g[row[0].(string)] = row[1].(string)
			return nil
		})
	if err != nil {
		return nil, err
	}
	r.lg, r.lgRead = g, true
	return g, nil
}

// LoginFunc asks the forge for the login of each commit of oids in the repository named
// name (host/path): "" for a commit whose author has no account; a commit it does not
// know is left out. forge.Client.CommitLogins is one.
type LoginFunc func(ctx context.Context, name string, oids []string) (map[string]string, error)

// Resolved is what ResolveLogins wrote for one repository.
type Resolved struct {
	Repo string `json:"repo"`
	// Asked is the author emails asked about; Linked those with an account; Unlinked
	// those with none.
	Asked    int `json:"asked"`
	Linked   int `json:"linked"`
	Unlinked int `json:"unlinked"`
}

// ResolveLogins asks f, for each repository in the lake, the account of every
// author email author_logins does not hold yet, with the latest commit of each email,
// and appends the answers to author_logins. A noreply address names its login itself
// and is not asked. A failure of f keeps the answers it gave and stops.
func ResolveLogins(ctx context.Context, l *lake.Lake, f LoginFunc) ([]Resolved, error) {
	e, err := open(ctx, l, true, "", l.Settings().Limits.MaintenanceMemory(lake.HostMemory()))
	if err != nil {
		return nil, err
	}
	type repo struct{ id, name string }
	var repos []repo
	// Every repository: f answers nothing for one its forge does not hold.
	err = e.Each(ctx, `SELECT repo_id, display_name FROM repositories ORDER BY display_name`,
		nil, func(row []any) error {
			repos = append(repos, repo{row[0].(string), row[1].(string)})
			return nil
		})
	type ask struct{ email, oid string }
	todo := map[string][]ask{}
	for _, rp := range repos {
		if err != nil {
			break
		}
		err = e.Each(ctx, `SELECT lower(trim(c.author_email)) AS k, arg_max(c.commit_oid, c.author_ts) FROM commits c
WHERE c.commit_oid IN (SELECT commit_oid FROM repo_commits WHERE repo_id = ?)
  AND trim(coalesce(c.author_email, '')) <> '' AND c.author_email NOT LIKE '%@users.noreply.%'
  AND lower(trim(c.author_email)) NOT IN (SELECT author_email FROM author_logins WHERE repo_id = ?)
GROUP BY k ORDER BY k`, []any{rp.id, rp.id}, func(row []any) error {
			todo[rp.id] = append(todo[rp.id], ask{row[0].(string), row[1].(string)})
			return nil
		})
	}
	_ = e.Close()
	if err != nil {
		return nil, err
	}
	out := []Resolved{}
	for _, rp := range repos {
		asks := todo[rp.id]
		if len(asks) == 0 {
			continue
		}
		oids := make([]string, len(asks))
		for i, a := range asks {
			oids[i] = a.oid
		}
		got, ferr := f(ctx, rp.name, oids)
		res := Resolved{Repo: rp.name}
		now := time.Now().UnixMicro()
		var rows []lake.AuthorLoginRow
		for _, a := range asks {
			login, ok := got[a.oid]
			if !ok {
				continue
			}
			row := lake.AuthorLoginRow{RepoID: rp.id, AuthorEmail: a.email, CommitOID: a.oid, ResolvedAt: now}
			if login != "" {
				row.Login = &login
				res.Linked++
			} else {
				res.Unlinked++
			}
			rows = append(rows, row)
		}
		res.Asked = len(rows)
		if err := appendLogins(ctx, l, rows); err != nil {
			return out, err
		}
		if len(rows) > 0 {
			out = append(out, res)
		}
		if ferr != nil {
			return out, fmt.Errorf("query: asking %s for logins: %w", rp.name, ferr)
		}
	}
	return out, nil
}

// appendLogins publishes rows to author_logins.
func appendLogins(ctx context.Context, l *lake.Lake, rows []lake.AuthorLoginRow) error {
	if len(rows) == 0 {
		return nil
	}
	slices.SortFunc(rows, func(a, b lake.AuthorLoginRow) int { return strings.Compare(a.AuthorEmail, b.AuthorEmail) })
	r, err := l.Begin(ctx)
	if err != nil {
		return err
	}
	w := lake.NewTableWriter[lake.AuthorLoginRow](l, r, lake.TableAuthorLogins)
	if _, err := w.Write(rows...); err != nil {
		w.Abort()
		return errors.Join(err, r.Abort())
	}
	if err := w.Close(); err != nil {
		return errors.Join(err, r.Abort())
	}
	return r.Publish(ctx, lake.ManifestChange{})
}
