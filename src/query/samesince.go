package query

import (
	"context"
	"reflect"
	"slices"

	"github.com/inorbithr/ahto/src/lake"
)

// newOnly is, for each table that a later step fills for objects a crawl published before it,
// the table and column whose new files must name every object of its new rows. An object that is
// new to the lake belongs to no repository whose snapshot is older; a row for an object the lake
// held before (a late or a repeated parse, a tree listed for a new branch) may be any
// repository's.
var newOnly = []struct{ table, col, object string }{
	{lake.TableParseStatus, "blob_oid", lake.TableBlobs}, // every parsed blob has a row, so it speaks for the other parsing tables
	{lake.TableBlobContents, "blob_oid", lake.TableBlobs},
	{lake.TableTreeFiles, "tree_oid", lake.TableTrees},
	{lake.TablePathChanges, "commit_oid", lake.TableCommits},
	{lake.TableChanges, "commit_oid", lake.TableCommits},
}

// ownRows are the tables a crawl or a parse of one repository adds rows to that say nothing new
// about another one, given newOnly: git objects, which are written once, rows with a repo_id, and
// the parse of blobs. A new file in any other table (the advisories, a function's table, the
// repository list) may matter to every repository.
var ownRows = append([]string{
	lake.TableCrawlRuns, lake.TableSnapshots, lake.TableRefs, lake.TableRefUpdates, lake.TableRepoCommits,
	lake.TableCommits, lake.TableCommitParents, lake.TableTags, lake.TableTrees, lake.TableTreeEntries,
	lake.TableBlobs, lake.TableBlobContents, lake.TableChanges, lake.TableFileVersions,
	lake.TableTreeFiles, lake.TablePathChanges,
}, lake.TableParseStatus, lake.TableSymbols, lake.TableImports, lake.TableSymbolRefs, lake.TableCalls, lake.TableComments, lake.TableSyntaxNodes)

// maxNewFiles is how many new files of one table SameSince looks into. Past it the caller starts
// over from the current manifest, which costs one round of cold answers.
const maxNewFiles = 256

// SameRepo is whether a repository is at the same snapshot in both manifests of one lake.
func SameRepo(a, b lake.Manifest, id string) bool {
	x, ok := a.Repos[id]
	y, still := b.Repos[id]
	return ok && still && a.LakeID == b.LakeID && a.SchemaVersion == b.SchemaVersion && reflect.DeepEqual(x, y)
}

// SameSince is whether the lake has only grown since base by objects base did not hold and by
// what is known of those: then every repository that SameRepo finds unchanged answers every
// question at a commit as it did at base. It is false when it cannot tell: a file is gone (a
// repeated parse, files put together), a table that is not of one repository changed, or the
// engine reads several lakes. It reads the new files' id columns only.
func (e *Engine) SameSince(ctx context.Context, base lake.Manifest) (bool, error) {
	if len(e.others) > 0 || base.LakeID != e.m.LakeID || base.SchemaVersion != e.m.SchemaVersion || base.Seq > e.m.Seq {
		return false, nil
	}
	added := map[string][]string{}
	tables := map[string]struct{}{}
	for t := range base.Tables {
		tables[t] = struct{}{}
	}
	for t := range e.m.Tables {
		tables[t] = struct{}{}
	}
	for t := range tables {
		old, held := base.Files(t), map[string]struct{}{}
		for _, f := range old {
			held[f] = struct{}{}
		}
		kept := 0
		for _, f := range e.m.Files(t) {
			if _, ok := held[f]; ok {
				kept++
			} else {
				added[t] = append(added[t], f)
			}
		}
		if kept != len(old) || len(added[t]) > maxNewFiles || len(added[t]) > 0 && !slices.Contains(ownRows, t) {
			return false, nil
		}
	}
	for _, n := range newOnly {
		if len(added[n.table]) == 0 {
			continue
		}
		if len(added[n.object]) == 0 {
			return false, nil
		}
		var other bool
		if err := e.Each(ctx, `SELECT EXISTS (SELECT 1 FROM `+readParquet(e.dir, added[n.table], false)+` x
  WHERE x.`+n.col+` NOT IN (SELECT `+n.col+` FROM `+readParquet(e.dir, added[n.object], false)+`))`, nil, func(row []any) error {
			other = row[0].(bool)
			return nil
		}); err != nil || other {
			return false, err
		}
	}
	return true, nil
}
