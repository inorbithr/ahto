---
kind: study
number: 13
title: The History page read as a dense table
status: done
date: 2026-11-25
public: false
summary: "A file's History page was one dense table of 8-character ids, with an empty card while it loaded; it now groups commits by month, with avatars, dividers and a loading skeleton."
---

## The question

On 2026-11-25 the owner opened a file's history on the demo (`#/code/github.com%2Fnodejs%2Fnode/commits/HEAD/src/aliased_buffer.h`) and said it "is broken fully and looks awfull". The "broken" part was a stale chunk after a deploy, fixed in Study 0011 (chunk 65). This study covers the look and the wait.

## What we believed

We thought the history might be missing or out of order in the lake.

## Method

- Took screenshots of the page against the demo API through a local Vite (:8095) at 1440 and 390 px, dark and light, before the change (`HistoryView` in `ui/app/src/views/code-history.tsx`, main bb5138c):
  - **while loading:** one card with the words "Reading the history…" and nothing else, for several seconds;
  - **loaded:** 33 rows. Each row was a 13 px line: an 8-character id first, then the subject, the author (hidden on phones) and a date in a 20-wide column. There were no dividers and no grouping.
- Read how the page loads: `commitOf` and `resolve` run in parallel, then `listHistory`. That is two requests in sequence, each a few seconds from this Mac to the demo.
- Read the order of the answer. ListHistory follows the commit graph, so dates mostly descend but not strictly: a 2019-04-21 commit came before rows from 2020.

## Result

- The data was complete and correct. The page was hard to read:
  - the id came first and drew the eye;
  - nothing separated the rows;
  - nothing showed where one period ended and the next began;
  - the loading state was an empty box.

## What it means

- `monthRuns(rows, at)` in `ui/app/src/format.ts` groups rows into runs of one month, in the order given. A row that is out of date order starts a new run, so no row moves away from where the graph puts it.
- The list is one bordered box:
  - each month is a muted band with its row count;
  - each row has the author's `Avatar` (parts.tsx), the subject as the main line, and "author · when" under it;
  - the id is a small mono pill on the right;
  - rows have dividers and 10 px of vertical padding.
- On phones the subject wraps to two lines and the id pill is hidden. The subject still links to the commit.
- While loading, the page shows skeleton rows of the same shape, so it does not jump when the history arrives.
- The two requests stay in sequence, because ListHistory needs the commit that the ref resolves to.
