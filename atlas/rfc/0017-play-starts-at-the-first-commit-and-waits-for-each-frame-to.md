---
kind: rfc
number: 17
title: Play starts at the first commit and waits for each frame to be drawn
status: accepted
date: 2026-11-27
public: false
summary: "The time bar's Play starts at the repository's first commit with the marker there at once, shows the next frame only after the page has read and painted this one, and goes on from a pause."
---

## Problem

The owner, 2026-11-27, on golang/go's code overview at 79b2cf9:

- "when started initially it does not move things to ABSOLUTE BEGINNING and yellow": the first Play
  started after the commit the page was at, and the yellow marker stayed there until the first frame
  had loaded.
- "it comes to an end in the graph but actual page still loads things so it's not really precise": the
  marker moved on a fixed timer, so on a large repository it ran ahead of the cards and charts.
- During the check, Pause and then Play went back to the start: the time bar unmounted while the paused
  ref resolved, and lost the pause, the scale and where Play had begun.

## Proposal

Everything is in `ui/app/src/views/workbench.tsx` (`TimeBar`, `useActivity`, the workbench's time slot).

- **Start.** Play starts from the first bucket that has commits, or the selected range's first, unless it
  is pressed again where it was paused. A `cue` state puts the marker and the bars' window on that bucket
  at once, before its frame is read.
- **Pacing.** Each frame waits for `readsSettled` (every tracked read in flight has finished, capped at
  `PLAY_DRAW_CAP_MS`) and then for `painted` (two animation frames, or half a second in a hidden tab).
  Only then does the speed's step time start.
- **Resume.** A pause records where it stopped (`pausedAt`); Play there sets `resume` and goes on from the
  next commit. Anywhere else it starts from the beginning again.
- **The bar stays mounted** while another ref of the same repository resolves (`timeRepo`, keyed by
  repository). While there is no commit, `useActivity` asks for nothing and keeps the last buckets. Its
  pending load rejects on abort, so it never holds `readsSettled` open.

## Alternatives considered

- **Start after the current commit, as before.** Rejected: the owner asked for the absolute beginning.
- **A longer fixed step on large repositories.** Rejected: it would still be wrong on a slow network and
  slow on a fast one. Waiting for the reads is exact.
- **Leaving the time bar unmounted between refs** and storing its state outside. Rejected: that adds more
  state than keeping the one component alive.

## Trade-offs

- On a slow gateway a frame takes as long as its reads, so Play is slower there. That is what the owner
  asked for: Play follows what has loaded.
- A tracked read that never ends would stall Play up to `PLAY_DRAW_CAP_MS` per frame. The cap bounds it.

## Open questions

None.

## Decision

Built as proposed, 2026-11-27. Proven in Study 0021.

## Status log

- 2026-11-27: opened, built and accepted the same day.
- 2026-11-27: each stop is now read from its own bucket window, so Play and bar clicks on torvalds/linux take about a second instead of reading 77,748 commits (ADR 0044, PRD 0002 chunk 74).
- 2026-11-27: a Play step takes its stop from the bucket's own commit when the gateway sends one, so it reads no history (PRD 0002 chunk 75).
