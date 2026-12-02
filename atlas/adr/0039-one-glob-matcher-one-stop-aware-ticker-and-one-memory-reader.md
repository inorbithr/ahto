---
kind: adr
number: 39
title: One glob matcher, one stop-aware ticker and one memory reader
status: accepted
date: 2026-12-02
public: false
summary: "repoglob is the only caller of path.Match, tick.Until is the one ticker loop that also waits on a stop channel, and perf.GoMemory is the one runtime/metrics memory reader that nodestats calls."
---

## Context

Issues 279 and 297 (found 2026-12-02) listed loops that earlier work had left in place.
Eight places called path.Match on their own: crawl ref globs, function manifest paths, rpc
policy globs and p2p grant scopes, besides repoglob. Six places hand-rolled "tick until
a stop channel closes": the identity mirror, the agent run lease renewal, the two dispatch
watchers, the sandbox disk cap and the authority group. nodestats and perf both read
runtime/metrics.

## Decision

- `repoglob.Match` and `repoglob.Syntax` are the only callers of path.Match. `Syntax` checks
  a glob without the host/path rules of `Valid`, because ref names, file paths and rpc names
  are not repository keys. Each caller keeps its own rule (the ref prefix in crawl, the
  base-name rule in function manifests). None of the callers documents `**`, and path.Match
  has none, so documented behaviour is unchanged. The one difference: `Match` answers false
  for an empty name, where path.Match("*", "") is true. No ref, blob path or rpc name is
  empty, and protocol policy already refused an empty name.
- `tick.Until(ctx, every, stop, fn)` is `tick.Every` plus a stop channel and an early end
  when fn returns false. `Every` calls it. The first call is one interval after the start,
  as in each old loop.
- `perf.GoMemory` reads the total and live heap bytes through the same sampler as the spans.
  `nodestats.memory` calls it. It reads six samples instead of two; none stops the world.

## Not folded

Other tickers with their own select (p2p expire with a kick channel, syncer watchFolders
with a changed channel, base WatchStatus, the firecracker host idle timer, cgroup2
WaitEmpty, firecracker client and p2p dht polls) wait on more than a stop channel or a
context, so they stay.
