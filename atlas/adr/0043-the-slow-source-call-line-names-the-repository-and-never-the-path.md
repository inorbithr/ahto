---
kind: adr
number: 43
title: The slow source call line names the repository and never the path
status: accepted
date: 2026-12-02
public: true
summary: "A source call slower than lake.limits.slow_call (250 ms) logs one line with repo id, manifest seq, cache hit and phase times. It holds no path, query or content."
---

> Renumbered 2026-12-03: this ADR was 0039, a number three ADRs took at once (issue 409). The MCP tool schemas ADR keeps 0039 because an open PR touches it. This one is now 0043.

## Context

Issue #348: a first `source_get_file` took 0.8 to 1.2 s on a live gateway and 15 to 86 ms alone. The `call` line
has no repository and no phases, so the cause cannot be read. A path or a query can be a customer's data.

## Decision

`cached()` times each call; one Info line `slow source call` is written when it takes `lake.limits.slow_call` or
longer (default 250 ms, negative is off). It carries `method`, `repo` (RepoID), `manifest_seq`, `cache_hit`,
`total_ms`, `acquire_ms` and, for `GetFile`, `lookup_ms`, `entries_ms`, `owners_ms`, `cochanges_ms`, `blob_ms`.
It never carries the path, a query, a pattern, a header, a token or content. Phase times come from an optional
`*query.FileTimings`, not a global.

## Consequences

The repository id and snapshot tell which lake and whether a fresh manifest (an empty cache) was involved. A slow
call on an unknown path cannot be tied to the file; that is the price of keeping paths out of logs.
