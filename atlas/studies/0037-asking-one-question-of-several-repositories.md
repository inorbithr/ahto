---
kind: study
number: 37
title: Asking one question of several repositories
status: accepted
date: 2026-12-01
public: false
summary: "SQL over one lake already joins every repository in it; built-in functions answered one repository at a time, and a lake cannot yet read another lake's tables. The study records what was checked and which gap is closed first."
---

# Asking one question of several repositories

## Question

An agent wants one answer across several repositories: the largest files of each, the
authors two projects share, a dependency used in all of them. What does ahto do today,
and where does that stop?

## What was checked (2026-12-01, origin/main 5a8bb38)

- **SQL over one lake.** Every table has `repo_id`, and the views (`latest_files`,
  `commits`, `file_versions` and the rest) hold every repository the lake has. A join of
  two repositories is one `source_run_query`. Nothing to build.
- **Built-in functions.** `CallRequest` named one `repository` and one `commit_oid`. To
  compare five repositories an agent made five calls and joined the answers itself, five
  tool calls of tokens in and out.
- **Several lakes.** `src/query/query.go` `open()` opens the lake it is given. The
  settings already list more lake locations (RFC 0004, "Lake locations"), and that RFC
  marks reading several of them at once as not built.

## Findings

1. Within one lake the gap is in built-ins only, and it is generic: every built-in that
   takes a repository has the same shape, so one field on `CallRequest` covers all of
   them, through gRPC, REST, MCP and the CLI at once. No built-in names a column
   `repository`, so that name is free for the column the answer adds (a test keeps it
   so).
2. The cache keeps working: each repository's run is the same call it was before, at its
   head commit, so it is cached by (function, commit, args) as before.
3. Several lakes need the views to read the union of lake files, with tables that are
   the same in two lakes (commits, trees, blobs) kept once. That is its own change.

## Decision

Close the built-in gap first (ADR 0030), then the several-lakes views (RFC 0004).
