---
kind: adr
number: 30
title: A built-in runs across several repositories in one call
status: accepted
date: 2026-12-01
public: false
summary: "CallRequest takes repositories: the built-in runs at the head of each, four at a time and at most 50, and answers one table with a repository column first."
---

## Context

Study 0037: SQL over one lake already joins repositories, but a built-in answered one
repository a call, so a comparison cost one tool call per repository.

## Decision

- `CallRequest.repositories` (field 7). Given it, the built-in runs once per repository
  at its head, and the answer is one table: a `repository` column first, holding the
  text given, then the built-in's own columns.
- It is a built-in feature only: a wasm function, a built-in that takes no repository, or
  a request that also sets `repository` or `commit_oid` is refused with a plain message.
- At most 50 repositories, four at a time. Names are trimmed and given once, in the order
  given. The answer is cut at the built-in row limit, and a log line says so.
- Each repository's run is recorded and cached as a single call is; the summary run is
  not recorded again. It is cached only when every repository's run was.
- An error names its repository: `missing: no repository missing`.
- `ahto function call --repos a,b` sends it; MCP's `function_call` has the field from the
  descriptor.

## Consequences

- One call instead of one per repository, at the same cost per repository.
- A built-in must never name a column `repository`; `TestNoBuiltinNamesRepository`
  keeps it so.
- Built-ins with different columns per repository are refused rather than padded.

## Status log

- 2026-12-02: a built-in that reads every repository unless one is named (`repo_summary`, `shared_authors`) is flagged `OptionalRepository`, not `NoRepository`, so `repositories` runs it per repository; see RFC 0009, correction of that date.
- 2026-12-01: written and accepted with the PR that builds it.
