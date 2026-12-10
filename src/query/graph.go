package query

import (
	"cmp"
	"context"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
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
// The graph is the engine's, shared by every Repo of the same repository and snapshot, and a
// kept copy of it on disk stands in for the lake read (graphcache.go).
func (r *Repo) graphLocked(ctx context.Context) (*graph, error) {
	if r.g != nil {
		return r.g, nil
	}
	g, err := r.e.graphOf(ctx, r)
	if err != nil {
		return nil, err
	}
	r.g = g
	return g, nil
}

// loadGraph reads the repository's commit graph from the lake.
func (r *Repo) loadGraph(ctx context.Context) (*graph, error) {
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

// people is a repository's commit authors as columns over its graph's ids, loaded once
// with the first count of authors. Counting the authors of a head is then a loop over
// ints, never a stream of rows: on linux (1.3 million commits, 34 thousand authors)
// streaming the rows took about 3.2 s per head, measured on the demo on 2026-11-27.
// Linux takes about 18 MB.
type people struct {
	// who is each commit's index in authors; -1 for a merge or a commit the lake has no
	// commits row of, which are never counted.
	who []int32
	// at is each commit's author time in Unix seconds; hasAt is false when it is NULL.
	at    []int64
	hasAt []bool
	// authors is each distinct name and email as the commits carry them, blank as NULL.
	authors [][2]*string
}

// peopleLocked returns the authors of g's commits, loading them on first use. r.mu is held.
func (r *Repo) peopleLocked(ctx context.Context, g *graph) (*people, error) {
	if r.p != nil && r.pg == g {
		return r.p, nil
	}
	p := &people{who: make([]int32, len(g.oids)), at: make([]int64, len(g.oids)), hasAt: make([]bool, len(g.oids))}
	for i := range p.who {
		p.who[i] = -1
	}
	index := map[[2]string]int32{}
	err := r.e.Each(ctx, `SELECT c.commit_oid, c.author_ts, c.author_name, c.author_email FROM commits c
WHERE c.commit_oid IN (SELECT commit_oid FROM repo_commits WHERE repo_id = ?)`, []any{r.Row.RepoID}, func(row []any) error {
		id, ok := g.ids[row[0].(string)]
		if !ok || p.who[id] >= 0 || g.more[id] != nil {
			return nil // a commit in several lake files is the same commit; a merge is no one's own
		}
		name, email := nonBlank(text(row[2])), nonBlank(text(row[3]))
		k := [2]string{deref(name), deref(email)}
		i, ok := index[k]
		if !ok {
			i = int32(len(p.authors))
			index[k] = i
			p.authors = append(p.authors, [2]*string{name, email})
		}
		p.who[id] = i
		p.at[id], p.hasAt[id] = row[1].(int64)
		return nil
	})
	if err != nil {
		return nil, err
	}
	r.p, r.pg = p, g
	return p, nil
}

// changing is the commits of s that change path, as a bitset over g's ids. The derived
// path_changes, sorted by path, is read when the lake has it.
func (r *Repo) changing(ctx context.Context, g *graph, s *reached, path string) ([]uint64, error) {
	changes := lake.TableChanges
	if r.e.derived {
		changes = lake.TablePathChanges // sorted by path
	}
	cond, args := pathFilter("path", path)
	touched := make([]uint64, len(s.bits))
	err := r.e.Each(ctx, `SELECT DISTINCT commit_oid FROM `+changes+` WHERE `+cond, args, func(row []any) error {
		if id, ok := g.ids[row[0].(string)]; ok {
			touched[id>>6] |= 1 << (id & 63)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i := range touched {
		touched[i] &= s.bits[i]
	}
	return touched, nil
}

// MinPlausibleTS is 1971-01-01 UTC, in Unix seconds. A commit whose author time is before it
// carries a clock that was never set (git's own zero date, or one second after it), not a
// date: it still counts as a change, but it is no author's first or last change. The UI holds
// the same floor (plausibleMs in ui/app/src/format.ts).
const MinPlausibleTS int64 = 365 * 24 * 3600

// Plausible reports whether the author time ts (Unix seconds) is a date a commit can have: at or
// after MinPlausibleTS. Every Go place that shows a first or last change time asks this.
func Plausible(ts int64) bool { return ts >= MinPlausibleTS }

// PlausibleSQL is the SQL of Plausible for the column col, for a FILTER (WHERE ...) clause.
func PlausibleSQL(col string) string { return col + " >= " + strconv.FormatInt(MinPlausibleTS, 10) }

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
	r.mu.Lock()
	p, err := r.peopleLocked(ctx, g)
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	// in is the commits to count: every reached one at the root, else the reached ones
	// that change path, which is all SQL is asked for.
	in := s.bits
	if !isRoot(path) {
		if in, err = r.changing(ctx, g, s, path); err != nil {
			return nil, err
		}
	}
	since, until := ceilUnix(rg.Since), ceilUnix(rg.Until)
	type tally struct {
		n, first, last int64
		timed          bool  // a commit at or after MinPlausibleTS set first and last
		sample         int32 // a commit of the author, for nameless
	}
	counts := make([]tally, len(p.authors))
	for w, word := range in {
		for word != 0 {
			id := int32(w<<6 | bits.TrailingZeros64(word))
			word &= word - 1
			a := p.who[id]
			if a < 0 {
				continue
			}
			ts := p.at[id]
			if !p.hasAt[id] && (!rg.Since.IsZero() || !rg.Until.IsZero()) {
				continue // SQL's comparison with NULL keeps nothing
			}
			if (!rg.Since.IsZero() && ts < since) || (!rg.Until.IsZero() && ts >= until) {
				continue
			}
			c := &counts[a]
			if c.n == 0 {
				c.sample = id
			}
			c.n++
			if !p.hasAt[id] || !Plausible(ts) {
				continue // counted, but a clock that was never set is no first or last change
			}
			if !c.timed {
				c.first, c.last, c.timed = ts, ts, true
			}
			c.first, c.last = min(c.first, ts), max(c.last, ts)
		}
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
	for i, c := range counts {
		if c.n == 0 {
			continue
		}
		name, email := p.authors[i][0], p.authors[i][1]
		raw := deref(email)
		from := ""
		if n, e, ok := mm.Map(deref(name), raw); ok {
			name, email, from = nonBlank(&n), nonBlank(&e), NameMailmap
		}
		key := "e" // one email, or one name when the email is empty
		switch {
		case email != nil:
			key += *email
		case name != nil:
			key = "n" + *name
		}
		a := by[key]
		if a == nil {
			a = &Owner{Name: name, Email: email}
			by[key] = a
		}
		a.Commits += c.n
		if c.timed {
			if a.First == nil {
				first, last := c.first, c.last
				a.First, a.Last = &first, &last
			} else {
				*a.First, *a.Last = min(*a.First, c.first), max(*a.Last, c.last)
			}
		}
		a.Name, a.Email = minText(a.Name, name), minText(a.Email, email)
		if from != "" {
			a.NameFrom = from
		}
		a.Account.add(lg.Of(raw)) // the email the commit carries, which GitHub was asked about
		if a.Name == nil && sample[key] == "" {
			sample[key] = g.oids[c.sample]
		}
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
