---
kind: study
number: 140
title: Private artifacts follow the same reader rule on every read
status: built
date: 2026-12-21
public: true
summary: "WatchArtifacts applied the role-view rule to private artifacts; the other artifact reads did not. Every read now takes the same flag from the same check."
---

# What was asked

Make every artifact read apply the rule `WatchArtifacts` already has for private artifacts (PRD 0001, RFC 0066, ADR 0094).

Diagram: art-4a28465cea049839260d

# What was found

- `src/task/artifact_service.go` (2026-12-21): `WatchArtifacts` passed `a.s.fullRoles(ctx)` into the store, which streams node-local ops only then. `GetArtifact`, `ListArtifacts`, `ListVersions`, `ListComments`, `ListArtifactOps` and `GetBlob` passed nothing, so a caller with the `read` grant but without an unscoped `tasks.write` could read private artifacts there.
- In the watch the rule is per op: an op is sent when it is on the network chain (`network <> ''`), which includes the op that made an artifact private.

# What was decided

One rule, in one place: each store read takes `private bool`, the caller's right to see private artifacts, set from `Server.fullRoles`. Artifact and children reads share one helper (`Store.readable`). A caller without it gets `NOT_FOUND` for a private artifact (as for an unknown id), no private artifacts in `ListArtifacts`, only network-chain ops in `ListArtifactOps` (the watch's rule, so the shared history before an artifact was made private stays), and `NOT_FOUND` for a blob that only private artifacts name; a blob a shared artifact also names stays readable.

# What was built

`src/task/artifact_store.go`, `artifact_blobs.go`, `artifact_service.go`, `artifact_blob_service.go`; test `TestArtifactReadsPrivateByCaller`; `docs/artifacts.md`; RFC 0066.

# What stays unproven

Only the in-process service with a fake role view ran; no live gateway with a read-only credential.
