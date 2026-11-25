---
kind: study
number: 10
title: Upkeep judged at today during Play
status: done
date: 2026-11-25
public: false
summary: "While Play replayed a repository's history, upkeep cut the months at the frame but judged them at today, so every past frame read Not maintained; it is now judged at the frame."
---

## The question

The owner asked on 2026-11-25, with a screenshot. While Play replayed golang/go's history, the code Overview said "Not maintained" for frames where the project was clearly active: "it should say that it's maintained". Why?

## What we believed

We guessed the upkeep rule (PRD 0002, the Upkeep pill) was too strict for old, sparse years.

## Method

- Read `useMonths` in `ui/app/src/views/workbench.tsx` and the Upkeep code in `ui/app/src/views/lenses.tsx`.
- Followed how a Play frame reaches them.
- Replayed golang/go from 1972 to 2009-06 in the preview on :8095, against demo.ahto.dev, before and after the fix.

## Result

The rule was fine. The moment it was measured from was wrong:

- During Play, the months were cut at the frame's end.
- But they were still judged at `Date.now()`.
- So a 2008 frame counted every month from 2008 to today as idle.
- Every past frame therefore read as idle since then.

The fix:

- `monthsAsOf(buckets, now, play)` in `ui/app/src/workbench-data.ts` returns two things: the months up to the frame, and the moment to judge them at. That moment is the frame's start while Play runs, and now otherwise.
- `useMonths` passes it on as `asOf`.
- The Overview pill and the inspector's Upkeep judge at `asOf`.

What stays at the real now:

- The time bar.
- Security's summary.
- Folder upkeep.

Evidence:

- `test/upkeep-play.test.ts` has 4 cases:
  - a 2012 frame reads Maintained, with 0 months idle;
  - a year frame counts its whole year;
  - a frame after a long quiet spell still reads Not maintained;
  - with no Play, upkeep is judged now.
- The preview replay: 30 of 30 frames read Maintained. 2008-03 showed 0 months idle and 45 commits in the last 12 months. No page errors.
- tsc passes. 248/248 UI tests pass on #5 merged with main.

## What it means

Any view that a Play frame drives must take its "now" from the frame, not from the clock. New time-based judgements should take `asOf` from `monthsAsOf`. Shipped in PR #5. Recorded in PRD 0002, chunk 62.
