---
kind: study
number: 154
title: A client query filled the disk with temporary files
status: built
date: 2026-12-23
public: false
summary: "One SQL query could write gigabytes of temporary files and not end. Most of it came from head_files, which walked the tree at query time. head_files now reads the finished file list, and one client query has a spill limit of its own, lake.limits.query_spill (2GB)."
---

# What was asked

Diagram: art-8043f02ce07068b837f2 (artifacts/diagrams/one-client-query-its-process-and-its-limits-beside-index-bui.json)

A client's SQL query filled the disk with temporary files. Find why, and stop it.

# What was found

Read on main at `3f7fb71e4` and measured on 2026-12-23.

- `head_files(repo)` was `SELECT * FROM files_at(head_tree(repo))` (`src/query/query.go:192-193`): a recursive walk of the tree entries at query time, although the derive step already writes every head tree's file list to `tree_files`.
- A client query had no spill limit of its own. Its process (`src/source/isolate.go:631` sets its other caps) got `spill_max` as every engine does (`src/lake/settings.go:396`, `SpillLimit`): 32GB or a quarter of the free disk.
- golang/go, 16,822 files, a count over `head_files`: 2.9 s and 3.7 GB of memory.
- Four questions on `head_files` on a lab store (375 MB, 4 threads, six at a time, 18:56 UTC, idle machine): `LIMIT 2` took 24 s and ended out of memory, a count 23 s, the join with `symbols` 21 s and out of memory, the join with `calls` 21 s and out of memory. They wrote 1.2 to 3.0 GB of temporary files.
- 16 real statements through a served gateway on a lab store wrote 9,073 MB, the temporary folder reached 1,722 MB and 8 of the 16 timed out.
- For the size of a limit: 26 real questions that ended well each wrote 0 MB of temporary files. Four large sensible ones need 723, 1,084, 1,293 and 1,356 MB. `symbols` joined with `calls` over a whole lake fails with or without a limit (out of memory at 4.7 GB).

# What was decided

- `head_files` reads `tree_files` and a small table, `head_walk`. Before a statement runs, only the heads of the repositories it names that `tree_files` does not have yet (crawled, not derived) are walked into `head_walk`, once per engine, so no answer is short and a ready repository keeps the short plan while another one waits. A statement that does not name its repository as a literal looks at every repository and walks only the missing ones.
- `lake.limits.query_spill` (default 2GB, `"0"` for none) limits the temporary files of one client query that runs in a process of its own. It only lowers `spill_max`. Index builds and ahto's own questions keep `spill_max`. Four queries at once (`query_running`) can write at most 4 x 2 GB.
- At 2GB, the 26 questions and the four large ones are not refused by it.

# What was built

- `src/query/query.go`, `src/query/heads.go`: the `head_files` macro over `tree_files` and `head_walk`, filled for the named repositories only.
- `src/lake/settings.go`, `src/source/isolate.go`: the limit, set in the query's process, and its refusal.
- Tests: `TestHeadFilesReadsNoTreeEntries` (same rows as `git ls-tree` and `files_at`), `TestQuerySpill`, `TestQueryWorkerSpillCap`.
- Rule: atlas/rfc/0004, "Client SQL". Pointer: atlas/adr/0067.

The same measurements after the change:

- golang/go count: 0.14 s and 0.15 GB, the same md5 over all rows.
- The last form, with `head_walk`, on the same golang/go lake (7.9 GB with its other files), three new processes each: `SELECT 1` 0.05 s; a statement that needs the macros 0.09 to 0.13 s; `count(*)` over `head_files` 0.11 to 0.13 s, over `tree_files` directly 0.12 to 0.13 s. So the look for missing heads costs a new process about 0.02 s at most.
- Found in review: a call of `head_files` or `commits_of` with its name in quotes, or with a comment inside, was not recognised, so nothing was filled for it and it answered no rows and no error (`commits_of` before this change too). Quotes and comments are part of the pattern now, and a call it still does not know looks at every repository (`otherCalls` in `src/query/heads.go`, `TestCallSpellings`).
- Measured after the first push: the look for missing heads, one statement with `NOT EXISTS`, took each `head_files` question to a peak of about 435 MB on a lake with 2.8 million rows in `tree_files` (190 MB before it), since the join built a table over every row's tree id. Now it reads the heads of the named repositories first (about 180 MB) and asks `tree_files` for those ids by value (about 155 MB).
- `head_walk` holds paths as the lake has them, so client SQL reads it only through `head_files`, masked like `tree_files` (`src/query/shadow.go`), and is refused when it names the table; `TestShadowEveryView` checks both.
- The four questions: 0.8 s, 0.7 s, 1.4 s and 2.1 s, no temporary files, all rows equal to `git ls-tree`.
- The 16 statements: 127 MB written, the temporary folder at most 1 MB, none timed out.

# Known limits

- The walk is left for a repository that waits for its list, and for a statement that does not name a repository as a literal while one waits. On a gateway in daily use 1 of 197 samples in 15 minutes had such a repository, with 7 crawls in that time.
- The refusal names `query_spill`, and `spill_max` or a quarter of the free disk where that is less; raising `query_spill` does not help in the second case.
- A much larger lake, or less memory, needs more than 2GB for the same questions.
- Where a query runs in the calling process (no process of its own), `query_spill` does not apply.

# 2026-12-24: head_files by name, and a refused join with file text

Diagram: art-1652936523e941c20295 (artifacts/diagrams/head-files-and-head-tree-by-repository-name.json)

## Asked

`SELECT count(*) FROM head_files('github.com/golang/go')` answered 0 rows and no error: head_files and head_tree took a repository id only, while commits_of takes an id or a name. Separately, a statement that reads the text of `go.mod` through a join of the head's files with blob_contents was refused for memory, for repositories of any size.

## Decided and built

- head_files and head_tree take a name as commits_of does: `headWalk` resolves the literal arguments into `repo_arg` before the statement runs. An ambiguous name is refused. A name or id ahto does not know, or a removed repository, answers no rows.
- head_tree reads the crawl runs under their id and, joined to `repo_arg`, under each name asked for, then filters by the argument. head_files has one `tree_oid = head_tree(repo)` filter over tree_files and head_walk, so the subquery stands once and no common-table step is planned.
- A name that is a column or an expression is not resolved, as with commits_of.

## Measured

A lab lake of golang/example, golang/tools and golang/go (depth 1), the same sitting, main 16a5f990f against this change, median of 7 fresh processes, EXPLAIN ANALYZE. By id:

| statement | main ms | new ms | scans | files read | peak RSS MB |
| --- | --- | --- | --- | --- | --- |
| head_files of go, LIMIT 2 | 8.9 | 6.0 | 9 to 5 | 27 to 15 | 138 to 135 |
| count of head_files, go | 9.3 | 5.9 | 9 to 5 | 27 to 15 | |
| count of head_files, tools | 8.3 | 5.6 | 9 to 5 | 27 to 15 | |
| head_files of go joined to symbols | 12.5 | 10.6 | 10 to 6 | 41 to 29 | |
| head_tree by id | 5.1 | 5.2 | 4 to 4 | 12 to 12 | |

By name (main answered 0 rows) the times are 5.6 to 5.9 ms with the same scans and files as by id. The rows by id are the same on both, and the rows by name are the same as by id.

### head_tree of a column, with many repositories

The first form of this change filtered `repo_id IN (SELECT repo UNION ALL SELECT ... FROM repo_arg)`. Of a column that is a correlated filter DuckDB cannot turn into a hash join, so it costs repositories times crawl runs. Three repositories in the lab showed 2 ms; review measured it with more. The union form built here keeps the hash joins. `SELECT head_tree(repo_id)` over n repositories, 100,000 crawl runs, generated tables in memory, 4 threads on a Linux server, median of 7, in ms:

| repositories | main | filter with IN | the union built here |
| --- | --- | --- | --- |
| 11 | 13.5 | 75.1 | 14.9 |
| 100 | 13.0 | 759.5 | 14.4 |
| 5,000 | 13.8 | not run | 14.8 |
| 11, with 16,500 crawl runs | 5.6 | 19.0 | 7.2 |
| a literal id | 5.3 | 5.2 | 4.8 |

`TestHeadFilesByName` reads the plan and fails on a cross product, which the IN form has and the union form has not, and on a nested loop or blockwise join. The table above this section was measured with the first form; for a literal the two cost the same.

## The refused join

The statement joins `f`, the head's files filtered to `path = 'go.mod'`, to blob_contents for the text. The lake has no distinct counts, so DuckDB guesses how much the filters on commit, kind and path keep, and its estimate of `f` grows with all of tree_files (every root of every repository and tag), although the result is one row. When that estimate passes the row count of blob_contents, it builds the hash table on blob_contents: the text of every blob in the lake, and the masked copy the client view makes of it, is held in memory. count(*) reads no text, and a literal blob id has no join.

Reproduced with 1.27 million tree_files rows against 18,319 blobs (128.7 MB of text): the statement needs 340 MB and fails at a 150 MiB cap. `threads=1`, `preserve_insertion_order=false` and both together do not change this, so no engine setting is changed. The statement shape does: with the path filter and `LIMIT 1` inside the subquery it runs at a 100 MiB cap, 113 MB peak, 26 to 30 ms against 157 ms:

```sql
WITH f AS (SELECT tf.oid FROM commits c JOIN tree_files tf ON tf.tree_oid = c.tree_oid
  WHERE c.commit_oid = '<head>' AND tf.kind IN ('file','exec') AND tf.path = 'go.mod' LIMIT 1)
SELECT b.text FROM f JOIN blob_contents b ON b.blob_oid = f.oid LIMIT 1
```

The canvas sent that statement. Since 2026-12-24 it reads go.mod through the file call instead (study 0026), so nothing in ahto sends it now; the shape above is for queries people write.

## An unknown repository is an error (2026-12-24)

Diagram: art-2a3840e7f46f0bd56e36 (artifacts/diagrams/an-unknown-repository-name-is-an-error.json)

Asked: `head_files('<name>')` on a gateway from before the change above answered no rows and no error, so an agent took
a wrong name for an empty repository. A name with a typing mistake did the same after it.

Decided: `commits_of`, `head_tree` and `head_files` answer a literal name or id that is no repository of the lake with an
invalid argument that says so and names the two places that list them (`crawl.UnknownRepo`, the text `--repo` and the
tools already gave). A removed repository gets the same text, whether it is asked for by name or by id: the answer
does not tell that it was there once. The forms for every repository skip the removed ones, as before.

What changes for a caller: a statement that relied on no rows for an unknown name now fails. A column or subquery as
the argument still gives no rows for an id the lake does not have.

Cost: one more look into a map per literal argument. Tests: `TestHeadCommits`, `TestHeadFilesByName`,
`TestRemovedRepositoryIsUnknown`, `TestWarmHeadsChangedRefsOnly`.
