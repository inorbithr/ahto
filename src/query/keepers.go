package query

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

// maxKeptRows is the most rows KeepTables keeps of one table: about a gigabyte of Swift source
// has that many symbols. A tree with more is read from the lake as before.
const maxKeptRows = 1 << 20

// keptFiles is the kept table of the head's files in the order of their paths, which FindQuery reads.
const (
	keptFiles    = "head_paths"
	maxKeptFiles = 1 << 17
)

// KeepTable is a table that follows from the files of a head alone, so that every question about
// the head reads the same rows. SQL is its query; it can name the tables before it, and the files of
// the head (path, kind, mode, oid) as f. Max is the most rows it is kept with, 0 for maxKeptRows. One
// with the name of a table of the lake is read in its place.
type KeepTable struct {
	Table, SQL string
	Max        int
}

// KeepSet is tables that belong together; Exts is the file extensions that make a tree need them, none
// for every tree.
type KeepSet struct {
	Exts   []string
	Tables []KeepTable
}

// keptTables is what an engine keeps, by nearKey. It holds one set a repository's head at most, and
// goes with the engine: a new manifest builds them again.
type keptTables struct {
	mu   sync.RWMutex
	of   map[string][]HeadTable
	turn sync.Mutex // held by the one that builds
}

// KeepTables builds the tables of sets for r's head, which HeadTables then answers with the narrowed
// ones. A set without a file in its extensions, or with a table over maxKeptRows, is left out.
func (r *Repo) KeepTables(ctx context.Context, sets ...KeepSet) error {
	head, err := r.Head(ctx, "commit")
	if err != nil {
		return err
	}
	k, key := &r.e.kept, r.nearKey(head)
	k.turn.Lock()
	defer k.turn.Unlock()
	k.mu.RLock()
	_, ok := k.of[key]
	k.mu.RUnlock()
	if ok {
		return nil
	}
	tree, err := r.commitTree(ctx, head)
	if err != nil {
		return err
	}
	from, args, err := r.filesIn(ctx, tree)
	if err != nil || len(args) != 1 { // more args: neither derived nor in a mirror
		return err
	}
	// The files as constants: a CREATE TABLE takes no parameters.
	arg := fmt.Sprint(args[0])
	if s, ok := args[0].(string); ok {
		arg = duckdb.QuoteText(s)
	}
	f := "f AS (SELECT path, kind, mode, oid FROM " + strings.Replace(from, "?", arg, 1) + ")"
	with := []string{f}
	for _, t := range r.HeadTables(head) {
		with = append(with, t.Table+" AS NOT MATERIALIZED (SELECT * FROM "+t.From+" t)")
	}
	var made []HeadTable
	sets = append([]KeepSet{{Tables: []KeepTable{{Table: keptFiles, SQL: "SELECT path, kind, mode, oid FROM f ORDER BY path", Max: maxKeptFiles}}}}, sets...)
	for _, set := range sets {
		of, err := r.keepSet(ctx, with, set)
		if err != nil {
			r.dropKept(ctx, made)
			return err
		}
		made = append(made, of...)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	of := maps.Clone(k.of) // a reader may hold the old one
	if of == nil {
		of = map[string][]HeadTable{}
	}
	of[key] = made
	k.of = of
	return nil
}

func (r *Repo) dropKept(ctx context.Context, made []HeadTable) {
	for _, t := range made {
		_, _ = r.e.db.ExecContext(context.WithoutCancel(ctx), "DROP TABLE IF EXISTS "+t.From)
	}
}

// keepSet builds the tables of one set; with is the parts their queries can name, the files first.
func (r *Repo) keepSet(ctx context.Context, with []string, set KeepSet) (made []HeadTable, err error) {
	if len(set.Exts) > 0 {
		res, err := r.e.SQL(ctx, "WITH "+with[0]+" SELECT count(*) FROM f WHERE lower(regexp_extract(path, '\\.[^./]+$')) IN ("+quotedList(set.Exts)+")")
		if err != nil || res.Rows[0][0].(int64) == 0 {
			return nil, err
		}
	}
	with = slices.Clone(with)
	for _, t := range set.Tables {
		most := cmp.Or(t.Max, maxKeptRows)
		name := fmt.Sprintf("kept_%s_%d", t.Table, r.e.listSeq.Add(1))
		sql := fmt.Sprintf("WITH %s\nSELECT * FROM (%s) LIMIT %d", strings.Join(with, ",\n"), t.SQL, most+1)
		made = append(made, HeadTable{t.Table, name})
		if _, err := r.e.db.ExecContext(ctx, "CREATE TABLE "+name+" AS "+sql); err != nil {
			r.dropKept(ctx, made)
			return nil, fmt.Errorf("query: keep %s: %w", t.Table, err)
		}
		res, err := r.e.SQL(ctx, "SELECT count(*) FROM "+name)
		if err != nil || res.Rows[0][0].(int64) > int64(most) {
			r.dropKept(ctx, made)
			return nil, err
		}
		with = slices.DeleteFunc(with, func(c string) bool { return strings.HasPrefix(c, t.Table+" AS ") })
		with = append(with, t.Table+" AS NOT MATERIALIZED (SELECT * FROM "+name+")")
	}
	return made, nil
}

func (k *keptTables) at(key string) []HeadTable {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.of[key]
}
