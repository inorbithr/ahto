---
kind: adr
number: 54
title: A mirror has a commit-graph with changed-path filters
status: accepted
date: 2026-12-03
public: true
summary: "The crawl writes the commit-graph of the mirror with --changed-paths, and the first git blame of a mirror that has none writes it. git blame then skips the commits that did not change the file: 1.8 s to 0.5 s on golang/go."
---

## Context

`source_get_blame` runs `git blame --porcelain` on the mirror and caches the answer in
memory. The first call of src/net/http/server.go on golang/go (70000 commits) took 1.8 s;
the file is 4500 lines. git blame walks the history commit by commit and diffs the file
against each parent. The mirror had no commit-graph, so every commit was read from a pack
(67 to 200 packs) and every one was diffed. Copy and move detection (-M, -C) is off
already, and `--incremental` is no faster (3.0 s against 3.2 s on the same file).

## Decision

- `git.Runner.WriteCommitGraph` runs `git commit-graph write --reachable --changed-paths
  --split`. The Bloom filters of the changed paths let blame and `git log -- path` skip a
  commit that cannot have changed the path. `--split` adds only the new commits on a later sync.
- The crawl calls it after it keeps the tips (`src/crawl/crawl.go`). A failure does not fail a sync.
- `Runner.Blame` calls `EnsureCommitGraph`, which writes the graph once when a mirror
  crawled before this change has none. That first blame pays the write (about 4 s on
  golang/go); a failed write is not tried again.

Not chosen: `--incremental` (no gain), a persistent blame cache on (repo, commit, path)
(a repeat is already 1 ms from the memory cache; a new commit changes the key), a reused
git process (blame is one process per call; the time is the history walk).

## Consequences

A cold blame is 3 times faster on a large history. The graph is 5 MB on golang/go and
git keeps it current for the commits it knows; a commit missing from it is walked as before.
