---
kind: adr
number: 42
title: One glob matcher, one stop-aware ticker and one memory reader
status: accepted
date: 2026-12-02
public: false
summary: "repoglob is the only caller of path.Match, tick.Until is the one ticker loop that also waits on a stop channel, and perf.GoMemory is the one runtime/metrics memory reader that nodestats calls."
---

> Renumbered 2026-12-03: this ADR was 0039, a number three ADRs took at once (issue 409). The MCP tool schemas ADR keeps 0039 because an open PR touches it. This one is now 0042.

## Context

Issues 279 and 297 (found 2026-12-02) listed loops that earlier work had left in place.
Seven calls in four files used path.Match on their own, besides repoglob: crawl ref globs
(2), function manifest paths (2), rpc policy globs in protocol (2) and p2p grant scopes (1). Six places hand-rolled "tick until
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
  as in each old loop. A tick that was queued when stop closed does not call fn.
- `perf.GoMemory` reads the total and live heap bytes through the same sampler as the spans.
  `nodestats.memory` calls it. It reads six samples instead of two; none stops the world.

## Not folded

Other tickers with their own select (p2p expire with a kick channel, syncer watchFolders
with a changed channel, base WatchStatus, the firecracker host idle timer, cgroup2
WaitEmpty, firecracker client and p2p dht polls) wait on more than a stop channel or a
context, so they stay.

Four more loops have the same ticker shape and stay, each for its own reason:

- `cli/progress.go` `crawlView.tick` waits on a stop channel only. `cli` cannot import
  `src/internal/tick`, because Go's internal rule limits it to packages under `src/`. Moving
  the package out of `internal` would make a loop helper public API for one caller, so the
  small loop stays where it is.
- `cli/p2p_guardian.go` `waitRecovery` opens the gateway session and polls it before it waits
  on the ticker, so the first call is not one interval after the start.
- `sdk/go/probe/probe.go` `Agent.poll` calls `Refresh` before the first tick, and it lives in
  the sdk tree, which does not import `src/internal`.
- `sdk/go/probe/probe.go` `Agent.export` batches log records from a queue, and also waits on a flush channel and the queue, so it waits on more than a stop channel. It lives in the sdk tree too.

## Update 2026-12-03: one context-aware sleep

`tick.Sleep(ctx, d)` waits d or until ctx ends and returns `ctx.Err()` when ctx ended first.
`nodestats` used its own copy of the same select; it now calls `tick.Sleep`. `cli/p2p_members.go`
`rekeyLand` (the one-second wait after a rekey lands, issue #556) cannot import
`src/internal/tick` because `cli` is outside `src/` and Go's internal rule blocks the import, so it keeps a
six-line copy of the same select. The other waits that already select on `ctx.Done`
and `time.After` (`base.WatchStatus`, `firecracker` egress poll, `syncer` lock poll) return
gRPC status errors or do more than wait, so they stay.
