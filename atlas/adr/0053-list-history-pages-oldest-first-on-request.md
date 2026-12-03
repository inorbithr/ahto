---
kind: adr
number: 53
title: ListHistory pages oldest first on request, and the MCP instructions name explain_symbol's sections
status: accepted
date: 2026-12-03
public: true
summary: "ListHistoryRequest gets oldest_first: the commits that touch a path, oldest first, paged towards the head. The commit that added a file is then one row. The MCP instructions point at oldest_first, at explain_symbol's section argument and at the RFC 3339 form hot_files' since and until take."
---

## Context

`source_list_history` lists the commits that touch a path newest first, along the
first-parent chain. The commit that added a file is the last of them, so an agent asked
"which commit added this file" had to page to the end of the history or write SQL. On the
History bench (study 0009) that question on tokio's `tokio/src/sync/watch.rs` cost ahto
alone about $0.046 a run against about $0.024 for files and git, where `git log --reverse`
answers it in one line.

ADR 0050 gave `explain_symbol` a `section` list, but the MCP instructions did not say so,
and a model asking where a symbol is defined or how often it is called still got every
section. `hot_files` refused `since=2020-01-01` (it takes RFC 3339) and the instructions did
not say which form.

## Decision

- `ListHistoryRequest.oldest_first` (field 9): the same commits, oldest first.
  `next_page_token` then pages towards the head. Default false, unchanged.
- `query.Repo.History` takes `oldest`. The chain's positions grow from the head towards the
  root, so oldest first is `pos DESC`. Paging oldest first keeps the rows below the token's
  position (`o.pos < ?`); newest first keeps the rows above it, as before. The same
  `touchingIn` query feeds both, so the two orders hold the same commits.
- The other callers (`streams.go`, `repositories.go`, `cli/files.go`) keep newest first.
- The MCP instructions say: the commit that added a file is the first of
  `source_list_history` with `path`, `oldest_first` and `page_size` 1; `explain_symbol`'s
  `args.section` asks only the parts a question needs (`section=definition` for where,
  `section=caller,test` for a call count); `hot_files`' `since` and `until` are RFC 3339.

## Consequences

- "Which commit added this file" is one call of about 300 bytes. Newest first, the first
  page for `watch.rs` is 11,653 bytes and its last commit is not the oldest when the history
  is longer than the page.
- The Go SDK and the descriptor are regenerated. The Python, Rust and TypeScript SDKs pick
  up the field on their next generation (`mise run proto:sdk`).
- Tested in `TestTreeHistoryMatchGit`: for every path, oldest first paged three at a time
  equals `git log --reverse`.
- Whether a model uses the hints is measured by the History bench, not promised here.
