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
- `Repo.authorKey` maps each (name, email) the `.mailmap` changes to the mapped email, else
  the mapped name, in a constant SQL map read once per repository. A repository without a
  mapping keeps the old expression.

## What was built

`src/query/people.go` (`authorKey`, `mappedKeys`), `src/query/browse.go`,
`src/query/workbench.go`, `src/source/workbench.go`, the proto and its generated code,
`docs/gateway.md`. Tests: `TestListAuthorsMailmapAndFallbacks`, `TestMailmapCountsOneAuthor`.
