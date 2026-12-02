---
kind: study
number: 47
title: ListAuthors text, name_source and mailmap in the author counts
status: done
date: 2026-12-02
public: false
summary: "ListAuthors walks the full history, so its text now says so. name_source answers COMMIT for a committed name instead of UNSPECIFIED. The per-folder and per-file author counts map identities through the repository's .mailmap, as ListAuthors does."
---

## What was asked

Issues 303 and 278: one description of ListAuthors that matches the code, `name_source` set
for every author, and author counts that count two emails the `.mailmap` joins once.

## What was found (2026-12-02)

- `Repo.owners` (`src/query/graph.go`) counts every commit reachable from the head that
  changes the path, merges left out, as `git log --no-merges --full-history`. The `since`
  text was right and the method text ("first-parent") was wrong.
- `NameFrom` is empty for a committed name and `nameSources` has no entry for it, so it
  answered UNSPECIFIED. No existing value fits: COMMITTER means "committed by <committer>".
- `authorKey` was `coalesce(author_email, author_name)`, used by the folder counts
  (`Repo.stats`) and the file counts (`StatsQuery`). Owners applied the `.mailmap`; these did not.

## What was decided

- Fix the text, not the behaviour: the full history is what the UI and the `since` text rely on.
- Append `NAME_SOURCE_COMMIT = 6`; UNSPECIFIED now means not set. Nothing is renumbered.
- `query.AuthorKeySQL` is the one key builder (email, else name; an empty email counts as
  none). `Repo.authorKey` wraps it: each (name, email) the `.mailmap` changes becomes a
  row of a `VALUES (name, email, key)` relation, read once per repository from the
  commits of that repository (`repo_commits`), and the key looks it up in a scalar
  subquery that DuckDB plans as one hash join. A repository without a mapping keeps the
  plain key. The first draft used a MAP literal and `element_at` per row; it costs rows
  times entries.
- A NULL email and an empty one are one author: the relation holds one row for them (a MAP
  with the key twice is an error in DuckDB).

## Measured (2026-12-02, 5M rows, Apple M4 Pro, `BenchmarkMailmapKey`)

| Mailmap entries | MAP and element_at | VALUES join |
|---|---|---|
| 100 | 135 ms | 93 ms |
| 2000 | 2091 ms | 136 ms |
| 10000 | 9155 ms | 430 ms |

## What was built

`src/query/people.go` (`AuthorKeySQL`, `authorKey`, `mappedKeys`, `mappedValues`),
`src/query/browse.go`, `src/query/find.go` (the activity column is now `author_key`),
`src/query/history.go`, `src/query/workbench.go`, `src/source/workbench.go`, the proto and
its generated code, `docs/gateway.md`, `atlas/rfc/0005-code-browser-api.md`. Tests:
`TestListAuthorsMailmapAndFallbacks`, `TestMailmapCountsOneAuthor`,
`TestMappedValuesNullAndEmptyEmail`, `TestMappedKeysOnlyOwnRepository` (in
`src/query/authorkey_test.go`); benchmark `BenchmarkMailmapKey` in
`src/query/authorkey_bench_test.go`.

## Decision: the people read is limited to this repository's commits

The read of (name, email) pairs behind the mailmap relation filters on `repo_commits`.
The lake holds the commits of every repository, so without the filter a name that only
another repository uses would get a row in this repository's relation, and a repository
with no mapped author would still pay for a relation. With the filter, a repository whose
commits use no address the map changes keeps the plain key.
`TestMappedKeysOnlyOwnRepository` proves it.
