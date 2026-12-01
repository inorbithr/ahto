---
kind: adr
number: 24
title: One owner per repository across lakes, chosen by identity key
status: accepted
date: 2026-12-01
public: false
summary: "When ahto reads several lakes (lake.dir and the lake locations), each repository is owned by the first lake where it is live. A later lake's repository with the same identity key is hidden, so a repository crawled into two lakes under two ids shows once. The rule is lake.OwnersOf, used by both the catalog and the query engine."
---

## Context

Read commands open every lake: `lake.dir` first, then each lake location in settings
order (atlas/rfc/0004, "Reading several lakes"). Each lake mints its own repository ids
(UUIDv7), so the same repository crawled into two lakes has two ids. Merged by id alone,
it shows twice: the catalog calls its name ambiguous, counts across repositories are
wrong, and a join across repositories counts it twice. The catalog (`crawl`) and the
query engine (`query`) both need the answer, and neither may import the other.

## Decision

One rule, `lake.OwnersOf`, in the `lake` package:

- A repository is owned by the first lake where it is not removed.
- A later lake's live repository whose identity key an earlier lake already owns is owned
  by no lake and hidden.
- Two live repositories of one lake with the same key (`--as new`) are both owned.
- A repository removed in every lake has no owner and is hidden, as one lake hides it.

`crawl.LoadCatalog` and `query.OpenLakes` both call it. The engine keeps a repository's
rows from its owner only, keeps a git object's rows from the first lake that has it, and
reads the mirror from the owner's lake.

## Consequences

- A repository shows once however many lakes crawled it, and a join across lakes counts
  each repository once.
- Moving a repository to another lake is: crawl it there, then remove it from the first
  lake; until then the first lake keeps answering for it.
- Derived `fn_` tables are read from every lake, so a repository in two lakes may have
  its derived rows twice until one lake drops it.
- Writes stay per lake: `crawl`, `parse`, `repo rm`, `bench` and storage upkeep write one
  lake. Syncing into a location is not built.
