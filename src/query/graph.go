package query

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// maxReach is how many reach sets a repository keeps, one per head.
const maxReach = 8

// graph is a repository's commit graph as the lake has it, each commit an int32 id. The
// first-parent chains (chain) and the commits reachable from a head (reach) are walked
// here, so neither asks DuckDB once per step. Linux's 1.5 million commits take about
// 100 MB.
type graph struct {
	ids  map[string]int32
	oids []string
	// first is each commit's first parent, -1 for none or one the lake does not have.
	first []int32
	// more is the other parents of the merges; a commit in it is a merge.
	more map[int32][]int32
}

// reached is a set of commit ids, one bit per id, and the head it was walked from.
type reached struct {
	head string
	bits []uint64
}

func (s *reached) has(id int32) bool { return s.bits[id>>6]&(1<<(id&63)) != 0 }

// graphLocked returns the repository's commit graph, loading it on first use. r.mu is held.
func (r *Repo) graphLocked(ctx context.Context) (*graph, error) {
	if r.g != nil {
		return r.g, nil
	}
	g := &graph{ids: map[string]int32{}, more: map[int32][]int32{}}
	intern := func(o string) int32 {
		if id, ok := g.ids[o]; ok {
			return id
		}
		id := int32(len(g.oids))
		g.ids[o] = id
		g.oids = append(g.oids, o)
		g.first = append(g.first, -1)
		return id
	}
	// The same commit may be in several snapshots and lake files; adding a parent twice
	// changes nothing.
	err := r.e.Each(ctx, `SELECT rc.commit_oid, p.parent_oid, p.idx = 0
FROM repo_commits rc LEFT JOIN commit_parents p ON p.commit_oid = rc.commit_oid
WHERE rc.repo_id = ?`, []any{r.Row.RepoID}, func(row []any) error {
		id := intern(row[0].(string))
		parent, ok := row[1].(string)
		if !ok {
			return nil
		}
		pid := intern(parent)
		if row[2].(bool) {
			g.first[id] = pid
		} else if !slices.Contains(g.more[id], pid) {
			g.more[id] = append(g.more[id], pid)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	r.g = g
	return g, nil
}

// reach is the set of commits reachable from head, head included, as git log head walks
// them, or nil when the lake does not have head. The last maxReach sets are kept.
func (r *Repo) reach(ctx context.Context, head git.OID) (*graph, *reached, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, err := r.graphLocked(ctx)
	if err != nil {
		return nil, nil, err
	}
	for i, s := range r.reached {
		if s.head == string(head) {
			r.reached = append(slices.Delete(r.reached, i, i+1), s) // newest last
			return g, s, nil
		}
	}
	start, ok := g.ids[string(head)]
	if !ok {
		return g, nil, nil
	}
	s := &reached{head: string(head), bits: make([]uint64, (len(g.oids)+63)/64)}
	stack := []int32{start}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if id < 0 || s.has(id) {
			continue
		}
		s.bits[id>>6] |= 1 << (id & 63)
		stack = append(stack, g.first[id])
		stack = append(stack, g.more[id]...)
	}
	r.reached = append(r.reached, s)
	if len(r.reached) > maxReach {
		r.reached = slices.Delete(r.reached, 0, 1)
	}
	return g, s, nil
}

// owners is the authors of the commits reachable from head that change path (a file or
// a directory; every commit when empty) with an author time in rg, merges left out, as
// git log --no-merges --full-history counts them: the most commits first, the first limit
// of them (all when 0). An author is one email, or one name when the email is empty.
// File, Authors and Upkeep count them here. A merge's change against its first parent
// repeats its side branch's commits, so it is never an author's own.
func (r *Repo) owners(ctx context.Context, head git.OID, path string, limit int, rg Range) ([]Owner, error) {
	g, s, err := r.reach(ctx, head)
	if err != nil || s == nil {
		return []Owner{}, err
	}
	var q string
	var args []any
	switch {
	case isRoot(path):
		in, inArgs := rg.cond("c.author_ts")
		q = `SELECT c.commit_oid, c.author_ts, c.author_name, c.author_email FROM commits c
WHERE c.commit_oid IN (SELECT commit_oid FROM repo_commits WHERE repo_id = ?)` + in
		args = append([]any{r.Row.RepoID}, inArgs...)
	case r.e.derived:
		cond, condArgs := pathFilter("p.path", path)
		in, inArgs := rg.cond("p.author_ts")
		q = `SELECT p.commit_oid, p.author_ts, p.author_name, p.author_email FROM path_changes p WHERE ` + cond + in
		args = append(condArgs, inArgs...)
	default:
		cond, condArgs := pathFilter("path", path)
		in, inArgs := rg.cond("c.author_ts")
		q = `SELECT c.commit_oid, c.author_ts, c.author_name, c.author_email FROM commits c
WHERE c.commit_oid IN (SELECT commit_oid FROM changes WHERE ` + cond + `)` + in
		args = append(condArgs, inArgs...)
	}
	mm, err := r.mailmap(ctx)
	if err != nil {
		return nil, err
	}
	lg, err := r.Logins(ctx)
	if err != nil {
		return nil, err
	}
	by := map[string]*Owner{}
	sample := map[string]string{} // a commit of each author with no name yet, for nameless
	type person struct {
		name, email string
		ok          bool
		acct        Account
	}
	mapped := map[[2]string]person{} // mm.Map and the account of each name and email, once
	seen := make([]uint64, len(s.bits))
	err = r.e.Each(ctx, q, args, func(row []any) error {
		id, ok := g.ids[row[0].(string)]
		if !ok || !s.has(id) || seen[id>>6]&(1<<(id&63)) != 0 || g.more[id] != nil {
			return nil
		}
		seen[id>>6] |= 1 << (id & 63)
		name, email := nonBlank(text(row[2])), nonBlank(text(row[3]))
		from := ""
		k := [2]string{deref(name), deref(email)}
		m, done := mapped[k]
		if !done {
			m.name, m.email, m.ok = mm.Map(k[0], k[1])
			m.acct = lg.Of(k[1]) // the email the commit carries, which GitHub was asked about
			mapped[k] = m
		}
		if m.ok {
			name, email, from = nonBlank(&m.name), nonBlank(&m.email), NameMailmap
		}
		key := "e" // one email, or one name when the email is empty
		switch {
		case email != nil:
			key += *email
		case name != nil:
			key = "n" + *name
		}
		ts, _ := row[1].(int64)
		a := by[key]
		if a == nil {
			first, last := ts, ts
			a = &Owner{Name: name, Email: email, First: &first, Last: &last}
			by[key] = a
		}
		a.Commits++
		*a.First, *a.Last = min(*a.First, ts), max(*a.Last, ts)
		a.Name, a.Email = minText(a.Name, name), minText(a.Email, email)
		if from != "" {
			a.NameFrom = from
		}
		a.Account.add(m.acct)
		if a.Name == nil && sample[key] == "" {
			sample[key] = row[0].(string)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]Owner, 0, len(by))
	fill := map[int]string{}
	for key, a := range by {
		if a.Name == nil {
			fill[len(out)] = sample[key]
		}
		out = append(out, *a)
	}
	if err := r.nameless(ctx, out, fill); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b Owner) int {
		return cmp.Or(cmp.Compare(b.Commits, a.Commits), cmpText(a.Name, b.Name), cmpText(a.Email, b.Email))
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// minText is the smaller of a and b as SQL's min counts it: a NULL is skipped.
func minText(a, b *string) *string {
	if a == nil || (b != nil && *b < *a) {
		return b
	}
	return a
}

// nonBlank is s, or nil when s holds only white space: git lets a commit carry an empty
// author name or email, and a blank one must not win minText over a real one or key all
// the blank emails together as one person.
func nonBlank(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	return s
}

// cmpText orders as SQL's ORDER BY does by default in DuckDB: NULL last.
func cmpText(a, b *string) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(*a, *b)
}
