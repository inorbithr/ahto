---
kind: adr
number: 41
title: A file answer is kept across manifests by snapshot and logins
status: accepted
date: 2026-12-02
public: true
summary: "get_file answers are also kept in Server.kept under lake, repo, snapshot, author_logins fingerprint, public flag, commit and path, so a new manifest does not make every file cold again."
---

## Context

Issue #348: the first `source_get_file` after a manifest read the owners and co-changes again (about 44 ms on the
bench repo), and a busy gateway installs a manifest about every 2 s. The per-state cache (`cached()`) dies with the
state. A key of (repo, commit, path) is not enough: owners read the `.mailmap` at the repository's snapshot head and
profiles read `author_logins`, which a sync changes without a new snapshot.

## Decision

`Server.file` also stores its answer in `Server.kept`, the existing byte-bounded cross-manifest cache, under lake
id, repo id, snapshot, a hash of the `author_logins` file paths (`loginsOf`, from the same helper as `feedsOf`),
the public flag, the resolved commit and the path. `keptEntries` is 1024 (was 256). No new cache type or budget
share. A past-end `start_line` is refused from the entry, before owners and co-changes, and is not cached.

## Consequences

A manifest that leaves the repository's snapshot and logins files alone reads no file again. A re-crawl or a login
sync changes the key, so nothing stale is served. The answer sits in two caches while its state lives, sharing one
pointer. The entries phase (stats and chain build) of a cold state is still paid by calls that miss.
