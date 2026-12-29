package query

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
)

// Repaired is what RepairIdents fixed.
type Repaired struct {
	// Commits and Tags count the rows whose author, committer or tagger it decoded.
	Commits int64 `json:"commits"`
	Tags    int64 `json:"tags"`
	// Tables are the tables it rewrote.
	Tables []Rewritten `json:"tables"`
}

// identFix is one person of a row that RepairIdents decodes: the row's key and its decoded
// parts (git.Ident.Decoded).
type identFix struct {
	oid string
	id  git.Ident
}

// RepairIdents decodes the people a crawl before 2026-11-27 kept only as raw bytes: an
// author, committer or tagger line whose name or email was not UTF-8 (Latin-1 Linux
// history, say) had a NULL name, email and time. It decodes each such line as a crawl now
// does (git.Ident.Decoded, by the commit's encoding header, else ISO-8859-1), rewrites
// commits, tags and path_changes (which copies the author) with the parts filled in and
// the raw bytes kept, and publishes them. A lake with nothing to repair is not touched; a
// second run finds nothing. The lake must be open for writing.
func RepairIdents(ctx context.Context, l *lake.Lake) (Repaired, error) {
	var out Repaired
	m := l.Current()
	if len(m.Files(lake.TableCommits)) == 0 && len(m.Files(lake.TableTags)) == 0 {
		return out, nil
	}
	mt, err := begin(ctx, l)
	if err != nil {
		return out, err
	}
	var replace []string
	err = func() error {
		authors, committers, err := mt.identFixes(ctx, `SELECT commit_oid, coalesce(encoding, ''), author_raw, committer_raw,
  author_name IS NULL AND author_raw IS NOT NULL, committer_name IS NULL AND committer_raw IS NOT NULL
FROM commits WHERE (author_name IS NULL AND author_raw IS NOT NULL) OR (committer_name IS NULL AND committer_raw IS NOT NULL)`)
		if err != nil {
			return err
		}
		taggers, _, err := mt.identFixes(ctx, `SELECT tag_oid, '', tagger_raw, NULL::BLOB, true, false
FROM tags WHERE tagger_name IS NULL AND tagger_raw IS NOT NULL`)
		if err != nil {
			return err
		}
		out.Commits = int64(len(union(authors, committers)))
		out.Tags = int64(len(taggers))
		if len(authors)+len(committers) > 0 {
			cols := append(fixColumns("a", "author"), fixColumns("m", "committer")...)
			q := fmt.Sprintf(`WITH a AS (%s), m AS (%s)
SELECT t.* EXCLUDE (filename, file_row_number) REPLACE (%s)
FROM %s AS t LEFT JOIN a ON a.fix_oid = t.commit_oid LEFT JOIN m ON m.fix_oid = t.commit_oid
ORDER BY %s, t.filename, t.file_row_number`, fixValues(authors), fixValues(committers), strings.Join(cols, ", "),
				readParquet(mt.e.dir, m.Files(lake.TableCommits), true), sortKeys[lake.TableCommits])
			if err := mt.replace(ctx, lake.TableCommits, q, m.Rows(lake.TableCommits)); err != nil {
				return err
			}
			replace = append(replace, lake.TableCommits)
			if files := m.Files(lake.TablePathChanges); len(files) > 0 && len(authors) > 0 {
				q := fmt.Sprintf(`WITH a AS (%s)
SELECT t.* EXCLUDE (filename, file_row_number) REPLACE (
  coalesce(a.fix_name, t.author_name) AS author_name, coalesce(a.fix_email, t.author_email) AS author_email,
  coalesce(a.fix_ts, t.author_ts) AS author_ts)
FROM %s AS t LEFT JOIN a ON a.fix_oid = t.commit_oid
ORDER BY %s, t.filename, t.file_row_number`, fixValues(authors), readParquet(mt.e.dir, files, true), sortKeys[lake.TablePathChanges])
				if err := mt.replace(ctx, lake.TablePathChanges, q, m.Rows(lake.TablePathChanges)); err != nil {
					return err
				}
				replace = append(replace, lake.TablePathChanges)
			}
		}
		if len(taggers) > 0 {
			q := fmt.Sprintf(`WITH a AS (%s)
SELECT t.* EXCLUDE (filename, file_row_number) REPLACE (%s)
FROM %s AS t LEFT JOIN a ON a.fix_oid = t.tag_oid
ORDER BY %s, t.filename, t.file_row_number`, fixValues(taggers), strings.Join(fixColumns("a", "tagger"), ", "),
				readParquet(mt.e.dir, m.Files(lake.TableTags), true), sortKeys[lake.TableTags])
			if err := mt.replace(ctx, lake.TableTags, q, m.Rows(lake.TableTags)); err != nil {
				return err
			}
			replace = append(replace, lake.TableTags)
		}
		return nil
	}()
	if err == nil && len(replace) == 0 {
		return out, errors.Join(mt.e.Close(), mt.r.Abort()) // nothing to repair
	}
	if err := mt.finish(ctx, lake.ManifestChange{Replace: replace}, err); err != nil {
		return Repaired{}, err
	}
	mt.e.dropAnswers() // they hold the names as they were
	after := l.Current()
	for _, t := range replace {
		out.Tables = append(out.Tables, result(m, after, t))
	}
	return out, nil
}

// replace stages q as the new files of table t and checks it kept all rows rows.
func (mt *maintenance) replace(ctx context.Context, t, q string, rows int64) error {
	n, err := mt.export(ctx, t, "repair-"+t, q, CompactFileBytes)
	if err != nil {
		return err
	}
	if n != rows {
		return fmt.Errorf("query: repairing %s wrote %d rows, the manifest has %d", t, n, rows)
	}
	return nil
}

// identFixes runs q, whose rows are a key, the encoding header, two raw lines and whether
// each needs decoding, and returns the decoded people of each kind. A line that still has
// no usual shape is left as it is.
func (mt *maintenance) identFixes(ctx context.Context, q string) (first, second []identFix, err error) {
	rows, err := mt.e.db.QueryContext(ctx, q)
	if err != nil {
		return nil, nil, fmt.Errorf("query: finding raw idents: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var oid, charset string
		var a, b []byte
		var needA, needB bool
		if err := rows.Scan(&oid, &charset, &a, &b, &needA, &needB); err != nil {
			return nil, nil, err
		}
		if id, _ := git.ParseIdent(a).Decoded(charset); needA && id.OK {
			first = append(first, identFix{oid, id})
		}
		if id, _ := git.ParseIdent(b).Decoded(charset); needB && id.OK {
			second = append(second, identFix{oid, id})
		}
	}
	return first, second, rows.Err()
}

// fixValues is a SELECT of fixes with the columns fix_oid, fix_name, fix_email, fix_ts and
// fix_tz; no rows when fixes is empty.
func fixValues(fixes []identFix) string {
	const empty = `SELECT NULL::VARCHAR AS fix_oid, NULL::VARCHAR AS fix_name, NULL::VARCHAR AS fix_email,
  NULL::BIGINT AS fix_ts, NULL::SMALLINT AS fix_tz WHERE false`
	if len(fixes) == 0 {
		return empty
	}
	vals := make([]string, len(fixes))
	for i, f := range fixes {
		vals[i] = fmt.Sprintf("(%s, %s, %s, %s, %s)", duckdb.QuoteText(f.oid), duckdb.QuoteText(f.id.Name),
			duckdb.QuoteText(f.id.Email), strconv.FormatInt(f.id.TS, 10), strconv.Itoa(int(f.id.TZ)))
	}
	return `SELECT fix_oid, fix_name, fix_email, fix_ts::BIGINT AS fix_ts, fix_tz::SMALLINT AS fix_tz
FROM (VALUES ` + strings.Join(vals, ", ") + `) AS v(fix_oid, fix_name, fix_email, fix_ts, fix_tz)`
}

// fixColumns are the REPLACE items that fill person's columns from the fixes aliased a.
func fixColumns(a, person string) []string {
	var out []string
	for _, c := range []string{"name", "email", "ts", "tz"} {
		out = append(out, fmt.Sprintf("coalesce(%s.fix_%s, t.%s_%s) AS %s_%s", a, c, person, c, person, c))
	}
	return out
}

func union(a, b []identFix) map[string]bool {
	seen := make(map[string]bool, len(a)+len(b))
	for _, f := range append(a, b...) {
		seen[f.oid] = true
	}
	return seen
}
