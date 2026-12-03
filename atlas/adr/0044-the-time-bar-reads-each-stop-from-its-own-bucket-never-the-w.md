---
kind: adr
number: 44
title: The time bar reads each stop from its own bucket, never the whole history
status: accepted
date: 2026-11-27
public: false
summary: "A time-bar stop (a bar click, a Play step, a City rebuild) reads the history of its own bucket window only, takes the bucket starts from the activity bars, and diffs a file against the previous bucket's stop, so a click on torvalds/linux lands in about a second instead of 198 s."
---

## Context

- The owner (2026-11-27): "history read is really slow can you look into performances and speed up
  loading of the history on linux and and rest of the repos".
- Before this change, the workbench's time bar found each stop (the newest commit in a bucket) by
  reading the whole history of the path and grouping it in the browser.
  - On torvalds/linux at the root, that read was 77,748 commits and a bar click took 198 s.
  - On linux `MAINTAINERS`, it took 4.46 s.
- The activity bars (`GetActivity`) already say which buckets have commits, so the browser knows
  each bucket's start without any history read.
- `history/stream` with `since` and `until` returns only one window. Measured on the demo
  (2026-11-27, linux root): one month took 0.83 s (280 commits), and one year took 3.18–3.98 s
  (2,439–2,833 commits).

## Decision

- A stop is read from its own bucket window: `historyBetween(repo, tip, path, start, start + scale)`,
  cached by URL. The newest commit in that window is the stop.
- The list of stops comes from the activity bars (`stopStarts`): the starts of the non-empty
  buckets, sorted.
- On a file, the diff base is the previous bucket's stop. When no earlier bucket exists, the base is
  `<first commit>^`.
- Play prefetches the next stop while the current one shows.

## Consequences

- A bar click costs one window read, not the whole history. Measured on linux: 1.11 s at the root,
  0.82 s on `MAINTAINERS`, and 0.84 s at 390 px. golang/go lands in 0.84 s.
- Year-scale stops on very large repositories still take 3–4 s, because the engine streams about
  400–700 commits a second. The fix for that belongs to the engine: the activity bucket can carry
  its newest commit (id and author time), so the time bar needs no history read at all. That ask is
  recorded in study 0022's sixth report.
- The diff base is the previous bucket's stop, not the parent of the bucket's first commit. That is
  what the bar shows (one bucket against the one before it), and it needs no extra read.

## Status log

- 2026-11-27: opened, built and accepted the same day (PRD 0002 chunk 74, RFC 0017).
- 2026-11-27: the engine's bucket commit landed (PR #39). When a bucket carries its commit, the stop is taken from it and no window is read; the window read stays for older gateways (PRD 0002 chunk 75, Study 0022 seventh report).
- 2026-12-03: renumbered from 0013 to 0044. ADR 0013 was already taken by "Community and security files follow the SDK before ahto goes public" (both were written on 2026-11-27); this one was the later of the two. The decision and text are unchanged; links to it now say ADR 0044.
