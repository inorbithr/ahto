---
kind: study
number: 57
title: "The Security section on big repositories: a sort that failed with no message, five feeds called failed"
status: built
date: 2026-12-07
public: true
summary: "Reading the Security section on the public demo's torvalds/linux and golang/go, every tab at 1440 and 390 px in both themes, found that a failed or slow findings read left the old table in place with no message, that unchanged feeds were counted as failed, and a few labels that said more than their data."
---

Links: PRD 0002 chunk 102, RFC 0009 (security service and function catalogue), ADR 0004 (every list takes page_size and page_token).

## The question

On the demo, switching the Findings view or sort to "Newest" or "Package" on `torvalds/linux` was reported to get
stuck and never show results. Is the cause the client, a slow or failing call, a missing state, or a call never
sent? And what else in the Security section says something its data does not?

## What we believed

A query too slow at Linux's size, or a request that is never sent.

## Method

Headless Chrome against the public demo, with the network and the console recorded, on 2026-12-07. The calls were
also made with curl and timed. The same pages were read at 1440 and 390 px, light and dark, for `torvalds/linux` and
`golang/go`, and every control was driven (sorts, kinds, severity, switches, search, load more, deep links). A local
gateway (private, then `AHTO_PUBLIC=true`) on a lake with `golang/example` and the Go, KEV and EPSS feeds synced
twice (the second sync leaves two feeds `unchanged`) proved the fixes. The built UI was also run against the demo's
read-only API through the dev server's proxy.

## Result

- The calls are sent and answered. With Newest and with Package, for the graded kinds, every kind, each single
  kind, an ecosystem, and `severity_min`, the demo answered 200 in 0.2 to 0.5 s (the first dangerous-calls read
  after a start took 2.7 s). The page showed "5 of 5 shown" after each click. The cause is not a slow query.
- The client hid a failure. `useRead` kept the last answer to show it dimmed while a new question loads, and the
  tabs showed an error only when there was no last answer. A read that failed or never answered after a table was
  shown left the old table, dimmed, with no message and no way to retry. With the Newest read answered 502 (a
  fault injected in the browser), the old build still said "5 of 5 shown" and nothing else.
- Newest listed the oldest first. The proto says `FINDING_ORDER_PUBLISHED` is "Oldest published first: left open the
  longest", and the API returned 2026-08-10 before 2026-10-23 with undated findings first. The label and its hint
  said newest. (The Advisories tab's Newest is `ORDER_PUBLISHED`, last published first, and is right.)
- During the work the demo's `started_at` moved eight times in 20 minutes and some page loads got 502 and 503.
  The Linux Findings count also went from 5 to 3 in that time (a newer build was deployed), so some restarts were a
  redeploy; a restart under the load of a Linux page was not proven and is left as a follow-up.
- Bug 2: `GetSources` answers `ok`, `unchanged` (HTTP 304, fetched fine) or `failed`. The demo had five feeds
  `unchanged` with an empty error, and the Sources tab said "5 failed their last sync", coloured them red, and the
  Overview said "Advisory data: 5 of 8 feeds failed" and held the level at "Needs attention". The same `!== "ok"`
  rule was in `feedsCheck` (Overview and Home) and in the table.
- GetUpkeep's `active_authors[].commits` are each person's commits in all: on golang/go their sum is 42,124 while
  the last year holds 3,940. The page called it "share of 42,124 commits, 12 months", "Bus factor, 12 mo" and "made
  N% of this year's changes".
- `PyYAML==6.*` in the kernel's requirements was read as version `6.` (the API said so), a wildcard that is not a
  version.
- Dependencies' "Most findings" labels were all "golang.org/x/mod@0…" (the same package at five versions, cut by a
  9 rem column). The Sources table wrapped "12.6 MB" and "0.9 s" onto two lines. "0 months ago" was shown for this
  month.

## What it means

- A read that fails after a table was shown now says so, with Try again, and a slow one says "Reading…" in the
  panel's header (Findings, Dependencies, Advisories).
- One rule, `feedFailed`, says whether a feed failed; every place uses it.
- Newest on findings is relabelled Oldest, as the API defines it.
- The upkeep wording says what the number is.
- Not fixed here (see PRD 0002 chunk 102): the Dependencies tab counts five flawed Go dependencies that are all in
  generator folders and set aside, while the Overview says none; the demo's restarts under a Linux page load.

## 2026-12-10: the findings table overlapped its action cell (issue 1409)

Cause: `GRID.td` sets `whitespace-nowrap` and `cn` does not merge Tailwind classes, so a `whitespace-normal` on the `td` loses. In `CodeFindingRow` the kind line under the file path had no `whitespace-normal` of its own and the action text was one line, so at 390 px (and at 1280 px with both side panels open) the Where text ran into the action cell. Measured on the demo's data with a script that compares cell boxes and text ranges: 51 of 51 rows overlapped before, none after. The fix is a span-level `whitespace-normal` on both, the pattern the neighbouring spans use. PRD 0002 chunk 124.
