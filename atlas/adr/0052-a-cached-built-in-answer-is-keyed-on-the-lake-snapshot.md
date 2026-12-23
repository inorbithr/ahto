---
kind: adr
number: 52
title: A cached built-in answer is keyed on the lake snapshot
status: accepted
date: 2026-12-03
public: true
summary: "Every lake built-in's Version is the lake snapshot (every lake's id and manifest sequence), plus what else it reads (the advisory files). A parse or a read model written after a first answer, at the same commit, makes a new snapshot, so the old answer is not served again."
---

## Context

`function_call` caches a Pure built-in's answer by name, repository, full commit id, args
and `b.Version()` (`cacheKey` in `src/function/builtin.go`, 4096 entries). The commit id
was meant to make the answer true forever: the rows of a commit do not change.

They do. A parse writes `symbols`, `calls` and `imports` for blobs of a commit that was
crawled before, a parser upgrade (ADR 0047, ADR 0051) rewrites them, and `query.Derive`
writes read models later. In each case the commit id is the same, and the cached answer is
the one from before.

Found on tokio `d64421a1`: after the Rust re-parse of ADR 0051, `explain_symbol
consume_budget` on a running gateway kept answering no caller, `cached: true` in 0 ms. The
same call with an argument changed answered the 14 callers. `explain_symbol` and
`explain_change` had `Version: feedsVersion` (the advisory files only), and 15 other lake
built-ins had no Version, so nothing in their key moved with the lake.

## Decision

- `Server.lake` (`src/source/builtins.go`), which every lake built-in goes through, sets
  `Version` to `atVersion` (every lake's id and manifest sequence, the value `refresh`
  already compares). A built-in that sets its own Version keeps it, joined after the
  snapshot: `explain_symbol` and `explain_change` are keyed on the snapshot and the
  advisory files.
- `hot_files` and `changes_since` drop their own `Version: s.atVersion`, now set in one
  place.
- Test `TestAnswerVersionMovesWithTheLake` checks every Pure built-in: each has a Version
  and each moves with a parse at the same commit. It fails on the old code (17 built-ins)
  and passes now.

## Consequences

- A sync or a parse of any repository in the lake starts every repository's cached answers
  over, since the snapshot is lake-wide. The cache is a per-gateway memory map; the first
  call after a write pays the query once.
- An answer is never older than the lake the gateway has opened. A built-in added later is
  covered without setting a Version, and the test fails if one escapes `lake`.

## Amendment, 2026-12-23: the snapshot of the repository, not of the lake

Diagram: art-3102248284a3f4f2558a (artifacts/diagrams/kept-answers-per-repository.json)

ADR 0096 replaces the first consequence: a crawl of one repository no longer starts the answers of the
others over. `atVersion` is now `repoVersion`.
