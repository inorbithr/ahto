---
kind: study
number: 22
title: Clickable checks, root links, README images and history order on golang/go
status: done
date: 2026-11-27
public: false
summary: "On golang/go and ahto, measured 2026-11-27 on a private and the public demo gateway: the five checks open their evidence, the Explorer and breadcrumb lead back to the root, repository and outside README images draw (SVG waits on the gateway), and the history order was already right, newest first, apart from one commit that first-parent history leaves out."
---

## The question

Four reports from the owner on 2026-11-27 (RFC 0018):

1. Can each Security check open its evidence?
2. Is there a way back to the whole repository from any file or folder?
3. Can README images be drawn without the page contacting a third party by itself?
4. Is the history really sorted wrong?

## What we believed

- For 1 to 3, these were gaps in the UI.
- For 4, a bug in the order.

## Method

- **The build.** The working tree of ui/app on 2026-11-27, served by Vite against two gateways:
  - :8081 is the owner's private gateway.
  - :8095 is the public demo API at demo.ahto.dev/api.
- **The pages.** A headless Chrome over CDP drove `#/code/github.com/golang/go/...`: `overview`, `tree/HEAD`, `tree/HEAD/src/fmt`, `security/HEAD` and `commits/HEAD`. It also opened ahto's own README on :8081.
  - Dark theme, at 1280 px (:8081) and 390 px (:8095).
  - Each check reads the DOM (hrefs, `aria-current`, `naturalWidth`, `referrerPolicy`, `scrollWidth`) and takes a screenshot.
- **History.** The rows of the README's history were compared with GitHub's commit list for the same file. The parents of the commits that differ were read with `gh api repos/golang/go/commits/<sha>`. b83d7f72 (2018-02-12 20:05) is a merge, with parents 20e228f2 and 74b56022. d814c2be (2018-02-08) has the single parent 104445e3.
- **Tests.** `npx tsc --noEmit` and `npm test` in ui/app.

## Result

- **Checks.** The safety level card has 5 rows, each an `<a data-check>` (both gateways):
  - Known vulnerabilities and Code lead to Findings.
  - Advisory feeds leads to Sources.
  - Maintenance and Ownership lead to Maintenance.
- **Way back.**
  - **Explorer.** The `[data-tree-root]` row leads to `tree/HEAD`. It has `aria-current="page"` at the root and none inside `src/fmt`.
  - **Breadcrumb.** The first preview showed the Security breadcrumb root leading to `overview/HEAD`. The cause: `LENS_VIEW` was keyed "Security posture", but the frame is called "Security". After the fix, it leads to `#/code/github.com/golang/go/security/HEAD` on both gateways.
- **Images.**
  - **ahto's own README.** Its webp and png load from `/api/raw/v1/.../blob/<oid>`, with naturalWidth 2000 and 1600. They are lazy, so the check scrolls to them first.
  - **golang/go's Gopher image.** It is an outside image. Before a click, it shows "Show image from golang.org". After a click it is an `img.md-img` with `referrerPolicy="no-referrer"`, drawn 244 px wide at 390 px. The demo sends no CSP that blocks it.
  - **SVG from the repository.** It shows its alt text. `/raw` sends SVG as `text/plain` with `nosniff`, because `served` in `src/source/raw.go` lists no SVG type. This was asked of the ahto session on 2026-11-27.
- **History order.**
  - **The order is right.** The rows are newest first and match GitHub's order. Three rows in a row read 2018-02-12 because three commits landed that day. With the minute shown, they read 20:13, 20:09 and 20:05.
  - **One difference from GitHub.** d814c2be is listed on GitHub but not by ahto. `ListHistory` follows first parents, and d814c2be reached the line only through the second parent of merge b83d7f72. Passed to the ahto session as information.
  - **The Explorer's "42".** It is the line count of the open file, not a commit count.
- **Layout.** `scrollWidth` was 390 at 390 px on every page, and there were no page errors.
- **One transient 502.** It came on the demo's first folder-level grade, for `src/fmt`. A retry graded fine on both gateways; it came from the cold load.
- **Tests.** tsc is clean, and `npm test` passed 305 with 0 failing.

## Fifth report: months that repeat (2026-11-27, 18:04)

- **The report.** "november october november this is fucking confusing". On `commits/HEAD` of golang/go, the month headers read November 2026 · 4, October 2026 · 1, then November 2026 · 4 again. Inside the first group, the rows read 39 h ago, 2026-11-24, 21 h ago and 22 h ago.
- **Method.** `gh api 'repos/golang/go/commits?per_page=15'` gives each commit's author date and committer date.
- **Found.**
  - Committer dates fall steadily, newest first: 8b3939d3 at 2026-11-27 10:09, then 880f3ba4 at 2026-11-26 19:58, and so on down to 92a9936e at 2026-11-25 22:49.
  - Author dates jump around. 880f3ba4 was authored 2026-11-24, 3eee9748 on 2026-10-27, a9a41697 on 2026-10-07 and f9d574dc on 2026-04-30. Each of them landed on 2026-11-25 or 2026-11-26.
  - golang/go reviews on Gerrit, so a change keeps its author date and lands days or months later.
- **Cause.**
  - The history rows come in first-parent order, which follows the time each commit landed.
  - The list grouped and dated the rows by author time, so 3eee9748 opened an October group between two November groups.
  - `CommitSummary` (proto/ahto/source/v1) carries only `author_time`. The lake already stores `committer_ts` (src/lake/schema.go).
  - The date-range scan in `historyPages` (ui/app/src/source.ts) also stops at the first page whose last row's author time is before the range, so an old author date can end the scan early.
- **Asked.** On 2026-11-27 the ahto session was asked to add `commit_time` to `CommitSummary` and fill it in every listing.
- **Built (2026-11-27).**
  - Engine: `CommitSummary.commit_time = 6`, filled from `commits.committer_ts` in ListHistory and StreamHistory (src/query/browse.go, src/source/service.go). The date-range filter stays on author time. GetTree's last change does not carry it.
  - The Go test `TestHistoryCommitTime` (src/source/history_time_test.go) builds a repository whose author times are out of order. It fails before the change and passes after it, over REST and over the stream, with and without derived history, at the root and on one file.
  - UI: `landedMs(c)` in ui/app/src/source.ts is the commit time, or the author time when a gateway does not send one. History's month groups, busy days and row dates use it, and so do the lake's latest changes, the Overview's "Lately" list, the commit header in the workbench, and `historyPages`' early stop. When the two times differ by a minute or more, hovering a row's date shows "Landed … · written …".
- **Preview proof (2026-11-27).**
  - Setup: the engine was built from the branch and served on a copy of the local lake. Vite on :8097 pointed at it.
  - golang/go `commits/HEAD`, dark, at 1280 and 390 px: one group, "November 2026 · 50"; the Inspector's "Lately" reads Nov 27, Nov 27, Nov 27, Nov 26, Nov 26; the page is 390 px wide at 390; no console errors.
  - :8081 and :8095 run engines without `commit_time`. They load with no errors and still show today's split months until their engines are updated.

## Sixth report: history speed on linux and the other repositories (2026-11-27, evening)

- **The report.** "history read is really slow can you look into performances and speed up loading of the history on linux and and rest of the repos".
- **Method.** `curl -w %{time_total}` against the demo API (`https://demo.ahto.dev/api/v1/source/...`), and headless Chrome on Vite :8095 pointed at the demo API, dark, 1280 and 390 px. Every number below was measured on 2026-11-27.
- **The History tab (REST, first page of 50).**

  | Repository | Root | README.md |
  |---|---|---|
  | torvalds/linux | 0.80 s | none (linux has no README.md) |
  | golang/go | 0.74 s | 0.42 s |
  | nodejs/node | 0.96 s | 0.42 s |
  | rust-lang/rust | 1.44 s | 0.36 s |
  | php/php-src | 1.17 s | 0.41 s |

  - Pages 2 to 10 took 0.69–0.90 s at the root of linux and of rust. linux `MAINTAINERS` pages 1 to 5 took 0.35–0.42 s.
  - In the browser, the first rows showed in 1.43 s (linux), 1.62 s (rust) and 1.44 s (node), app boot included. "Load 50 more" took 0.83 s, 0.62 s and 0.83 s. No console errors and no sideways scroll.
- **The slow part was the workbench's time bar.**
  - It found each stop by reading the whole history of the path. On linux root that is 77,748 commits: a bar click took 198 s. On linux `MAINTAINERS` it took 4.46 s.
  - The activity bars took 0.22–0.43 s on linux (root, `MAINTAINERS`, `drivers`; month and year scale; the stream too), and they already say which buckets hold commits.
  - One `history/stream` window on linux root took 0.83 s for a month (2018-06, 280 commits), 3.18 s for 2018 (2,439 commits) and 3.98 s for 2025 (2,833 commits). The engine streams about 400–700 commits a second.
- **Built (2026-11-27, ADR 0044).** Each stop is read from its own bucket window, cached by URL. The stops' starts come from the activity bars. A file's diff base is the previous bucket's stop. Play prefetches the next stop.
- **Preview proof (2026-11-27).**
  - On :8095 (the demo API): a linux root bar click lands in 1.11 s, golang/go in 0.84 s, linux at 390 px in 0.84 s, and linux `MAINTAINERS` in 0.42–0.82 s.
  - Play on linux `MAINTAINERS`: every request took 0.41 s or less. A step takes 2.45–4.77 s, which is the 1.5 s pacing plus about 0.58 s of long tasks and reading both sides of an 800 KB file. That is by design.
  - City Play on linux root runs as the in-place timelapse ("Playing 1× · 2018-12"). Its slowest reads are City reads, not history: `authors?commit=` took 4.35 s and the arrow `stats` 3.35 s.
  - On :8097 (a local gateway on a copy of the lake): the golang/go "2018-06 · 304 commits · 99 authors" bar lands in 0.22 s on f5921d48f1f9, which the gateway's stream confirms (304 commits, newest f5921d48f1f9 at 2018-06-30T23:29:41Z).
- **For the engine.** No ahto engine session was running on 2026-11-27, so these asks are recorded here:
  1. Let `ActivityBucket` (GetActivity and StreamActivity) carry each bucket's newest commit (its id and author time). The time bar would then need no history read at all, and year stops on linux would drop from 3–4 s to the activity read's 0.2–0.4 s. Another way: let StreamHistory order by author time and take a limit.
  2. The City's `authors` and `stats` reads at one linux commit take 3–4 s.

## Seventh report: the engine's half of the speed (2026-11-27, night)

- **The report.** The owner, quoting the sixth report's two engine asks: "yeah I need this fixed". Later: "can we use redis or mdbx or something to help out with this issue?"
- **Method.** `curl -w '%{time_total} %{time_starttransfer}'` against the demo API with `Accept-Encoding: gzip`, as a browser sends it. Cold means a commit read for the first time.
- **Found on the demo (2026-11-27).**

  | Read on torvalds/linux | Cold total | Cold first byte | Warm first byte | Body (gzip) |
  |---|---|---|---|---|
  | `authors?commit=` | 3.54–3.99 s | 3.18–3.27 s | 0.39–0.41 s | 6.07 MB (0.90 MB), 34,358 authors |
  | arrow `stats` | 1.70 s | 1.29–1.30 s | 1.04 s | 12.9 MB (3.09 MB), 97k files |

  - Root authors: `owners()` in `src/query/graph.go` streamed every commit row of the repository (about 1.3 M on linux) to Go and kept the reachable ones row by row.
  - Arrow `stats` still waited 1.04 s warm, because nothing kept the answer on the server.
  - `ListAuthorsRequest` had no limit, so the City got all 34,358 authors.
- **Asked.** The ahto session was sent four asks: bucket commits on `ActivityBucket`, a faster root `owners()` with a `limit` on ListAuthors, a server cache for the Arrow stats, and an edge cache rule for immutable `/api` answers.
- **Redis or MDBX: no.** The answer the server lacked is one Arrow buffer per commit, made and read by the one gateway process. An in-process cache keyed by commit keeps it with no network hop, no new service to run on the demo, and nothing to keep in sync: a commit's answer never changes. MDBX would be a second store next to the lake for data the lake already holds. The ahto session agreed.
- **Built by the engine (PR #39, merged 2026-11-27).**
  - `ActivityBucket` carries `commit`, `author_time` and `first_commit`: the bucket's newest commit, its time, and its oldest commit.
  - ListAuthors takes `limit` and answers `total`. Authors and owners read a columnar copy.
  - Arrow answers are kept in the gateway (16 entries, 32 MiB).
- **Built in the UI.**
  - `bucketStop(start, bucket)` in `workbench-data.ts` makes a stop from the bucket's own commit, time and first commit.
  - `stopIn` in `views/workbench.tsx` uses that stop first, so a bar click, a Play step and a City rebuild read no history. On a gateway without bucket commits it falls back to the window read of ADR 0044.
  - The City's authors come from the Arrow stats' owners, not from ListAuthors. `usePeople` keeps the full ListAuthors read with no `limit`: it merges identities into people, and `total` counts the raw identities, so a limit would cut people the lists show.
- **Proof (2026-11-27, Vite :8097 on a local gateway built from PR #39 with `-tags=duckdb_arrow`, on a copy of the lake, golang/go).**
  - City year-bar clicks land in 0.03–0.08 s with 0 history reads. The commit each click lands on is the bucket's `commit`.
  - File view at 390 px: a click lands in 0.17–0.23 s, and the stop needs no history read.
  - City Play at year scale steps one year about every 2 s (1972, 1988, 2008, 2009, 2010, 2011) with 0 history reads and no console errors.
  - Arrow `stats`: 0.51 s cold, 0.001 s warm. The full authors read: 0.54 s.
  - `npx tsc --noEmit` is clean and `npm test` passes 308 of 308.
- **On the demo's gateway (2026-11-27, 23:55).** The ahto session deployed PR #39 to the demo. torvalds/linux's year activity now carries a `commit` on all 22 bars and takes 0.65 s. This UI on Vite :8095, against the demo's API, at 1280 px, dark:
  - City year-bar clicks on linux (2010, 2016, 2022) land in 0.03–0.04 s with 0 history reads. Before: 3–4 s.
  - City Play at year scale steps one year about every 2 s (2005, 2006, 2007) with 0 history reads and no console errors. The first frame takes about 8 s, because it waits for the first frame of the time-lapse stream (corrected 2026-11-28; it is not the stats).
  - Linux Arrow `stats` at a commit nobody had read: 2.3–3.4 s (first byte 2.0–2.8 s, 3–10 MB). Read again: 0.59–0.97 s, with the first byte at 0.27–0.29 s; the rest is download. Before: 3–4 s.
  - Linux `authors` at a commit nobody had read: 0.77–1.59 s. Read again: 0.43–0.81 s. Before: 3–4 s.
  - Left: a commit's first Arrow `stats` read still takes 2–3 s, because the engine builds the answer then.
- **On the live demo (2026-11-28, about 07:45 UTC).** The ahto session deployed main at `e956e04` (PR #44) to demo.ahto.dev. The same headless-Chrome plans against https://demo.ahto.dev, torvalds/linux, 1280 px, dark:
  - City year-bar clicks (2010, 2016, 2022) land in 0.00–0.01 s with 0 history reads, with no console errors and no sideways scroll. Before: 3–4 s.
  - The city then builds from the files at that commit: `files/find` took 2.01–2.44 s and `authors` 1.57–1.78 s at commits nobody had read.
  - City Play at year scale shows "Reading the history… 0" for about 8 s, then steps one year every 2 s (2005, 2006, 2007) with 0 history reads.
  - That first wait is the time-lapse stream, not the stats. `timelapse/stream` for linux at year scale over SSE: first byte at 5.59 s and 13.3 s in all the first time, then 0.26 s and 5.0 s read again; 83 MB and 375 frames each time.
  - Left on the engine's side: the time-lapse stream's first frame on linux takes about 5.6 s when no one has read it, and a commit's first stats read takes 2–3 s.

## What it means

- Reports 1 to 3 were UI gaps and are fixed.
- Report 4 was not a sorting bug. Same-day rows now show the minute, so their order reads as one.
- Report 5 was a dating bug: rows came in the order commits landed but were dated by when they were written. Every list is now dated by when the commit landed, so each month shows once. The live servers need the new engine before they show it.
- Report 6: the History tab was already under 1.7 s on every demo repository. The slow part was the time bar, which read a path's whole history for each click. It now reads one bucket, so a linux click lands in about a second instead of 198 s.
- Report 7: the engine now sends each bucket's newest commit and keeps the Arrow answers, so a bar click reads no history and a warm City reads its stats in a millisecond. No Redis or MDBX: an in-process cache is enough for answers that never change.
- These are the gateway's to change, not the UI's:
  - SVG on `/raw`.
  - Whether the history should list commits that only side branches hold.
