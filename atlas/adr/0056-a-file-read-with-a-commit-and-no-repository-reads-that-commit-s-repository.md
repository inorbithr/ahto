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
- A read with a path and neither a repository nor a commit was not resolved by the path at
  first; the amendment below resolves it.

## Amendment: a path with no repository (2026-12-03)

### Context

With neither a repository nor a commit (or with `HEAD`), `source_get_file` answered
`not_found` in a lake of several repositories: "the lake has N repositories; name one with
repo". On the History bench a third of the model's reads left the repository out, and each
one cost a second call with it named.

### Decision

- `Server.repoOf` also resolves a path: with no repository and no commit (or `HEAD`), it
  asks which repositories' default branch heads have a file or directory at the path
  (`Engine.HoldersOfPath`). One answers: the read takes it. Several answer: the read
  answers `InvalidArgument`, "PATH is in N repositories (NAMES); name one with repo". None
  answer: the read keeps the old `NotFound`.
- A lake of one repository reads it, as before, without the lookup.
- `HoldersOfPath` resolves every head side by side (8 at a time), then walks every head's
  tree at once, one query per part of the path (the shape of `dirsOf`). A `Repo.Lookup`
  per repository run side by side measured slower (221 ms against 116 ms on golang/go,
  `src/strings/builder.go`). Resolving the heads one after another cost 300 ms of the
  first call on a ten-repository lake (issue #644); eight at a time costs 80 ms. A
  recursive walk and a chained join per part were both measured and are slower (study
  0009).
- The answer is kept per path for the life of the gateway's state (`state.holders`); a
  write to the lake makes a new state, so the cache never outlives the heads it read.

### Consequences

- A read that left the repository out answers at once instead of costing a second call.
- The first such read of a path costs the walk (about 110 to 150 ms on a lake of ten
  repositories (was 350 to 380 ms before #644)); a repeat read of the same path costs under 1 ms.
- A path that several repositories hold still needs `repo`, and the error names them.
- `ListHistory` and `GetBlame` do not resolve a path yet (study 0009).
