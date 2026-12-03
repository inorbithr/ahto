---
kind: adr
number: 56
title: A file read with a commit and no repository reads that commit's repository
status: accepted
date: 2026-12-03
public: true
summary: "source_get_file with a commit and no repository found the file through repoAt, then looked the repository up again by its empty name to read the text and answered not_found in a lake of several. GetFile now names the repository the commit picked before any read."
---

## Context

`source_get_file` takes `repo` and `commit`, and both are optional. With a commit and no
repository, `st.repoAt` asks the lake which repository holds that commit; when exactly one
does, it answers that one. The tree step of `GetFile` used it and found the entry.

The text steps did not. A ranged read (`start_line`, `end_line`), the manifest counts and
the gate each read the blob through `s.blob(ctx, repo, oid)`, which looks the repository up
by the name in the request. That name was still empty, and in a lake with more than one
repository the lookup answers `NotFound`: "the lake has N repositories; name one with repo".
So the same call found the file and then said it was not found.

The History bench met it on golang/go: a model that copied a commit id from an earlier
answer and left `repo` out got `not_found` for `src/strings/builder.go`, then read the file
again with the repository named. One extra call each time.

## Decision

- `GetFile`, before any read, names the repository: when the request has a commit and no
  repository, `Server.repoOf` resolves it with `repoAt` and sets `req.Repo` to that
  repository's id on a copy of the request. Every step after it, tree and text, reads the
  same repository.
- A request with no repository and no commit is unchanged: in a lake of several
  repositories it still answers `NotFound` and asks for one.
- A commit held by two repositories is unchanged: `repoAt` answers its own error, and the
  request keeps its empty name.

## Consequences

- One `repoAt` lookup more for a request that names a commit and no repository. It is the
  lookup the tree step already made.
- The fix is in `GetFile` only. `GetRev`, the built-ins (`function.go`) and `cachedTraced`
  already passed the repository `repoAt` picked.
- A read with a path and neither a repository nor a commit is not resolved by the path. That
  would need a rule for a path that several repositories hold, and is left open (study 0009).
