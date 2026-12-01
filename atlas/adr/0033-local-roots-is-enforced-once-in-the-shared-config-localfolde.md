---
kind: adr
number: 33
title: local_roots is enforced once in the shared config.LocalFolder resolver
status: accepted
date: 2026-12-01
public: false
summary: "The local_roots allow-list is enforced in the single shared resolver config.LocalFolder, which every local-folder call already uses, so the lake boundary cannot be skipped by reaching another surface."
---

The `local_roots` allow-list (RFC 0038) is enforced in the single shared resolver
`config.LocalFolder`, which every local-folder call already funnels through, so the boundary
cannot be skipped by reaching another surface.

## Context

Red-team finding #2 (study 0036): a local-folder write — `source_add_repository`,
`function_add`, the folder picker `source_list_folders` — can reach any path the gateway's
user can read, escaping the lake. RFC 0038 adds `protocol.local_roots` to cap this. The
question this ADR settles is *where* the cap is enforced.

ahto already had the shape that makes a single enforcement point possible: all three call
sites turned a client path into an absolute folder through one function, `config.LocalFolder`
(`src/config/folder.go`). The risk, flagged for a different control in finding #3, is a check
scattered across callers where a future author forgets one.

## Decision

Thread the roots through `config.LocalFolder(raw string, roots []string)` and perform the
containment check there, not at the call sites. The three callers —
`source.Server.ListFolders`, `function.Server.readFolder`, `syncer.Syncer.Add` — pass the
roots they hold; a new local-folder caller cannot reach the filesystem without going through
this resolver, so it inherits the check for free. Roots are stored in `Syncer` (shared by
`source` and `syncer`) and in `function.Server` as `atomic.Pointer[[]string]`, set at startup
from `cfg.Protocol.LocalRoots` by `cli/settings.go` immediately after the `AllowLocalFolders`
lines. Symlinks are resolved on both sides and containment is by path segment. Empty roots
allow any absolute path, preserving current behaviour.

## Consequences

- **Easier:** one place to read, test and reason about the lake boundary; a new surface or
  tool that indexes a local folder is bounded automatically. `TestLocalFolderRoots` tests the
  resolver directly, so the core behaviour has one authoritative test.
- **Harder:** the resolver's signature changed (`LocalFolder(raw)` → `LocalFolder(raw,
  roots)`), touching every call site in one commit — acceptable, and the compiler enforces
  that no caller is missed. Each surface that owns local-folder state (`Syncer`,
  `function.Server`) carries its own copy of the roots, set from the same config, rather than a
  single global — consistent with how `AllowLocalFolders` is already stored per surface.

## Status log

- 2026-12-01: opened with `iohr atlas new`.
- 2026-12-01: accepted; implemented in `src/config/folder.go` with wiring in
  `src/syncer/jobs.go`, `src/function/service.go`, `src/source/source.go`,
  `src/source/folders.go` and `cli/settings.go`. Decision recorded in RFC 0038.
