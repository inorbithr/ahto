---
kind: study
number: 16
title: The Query and City lenses loaded slowly on big repositories
status: done
date: 2026-11-26
public: false
summary: "On torvalds/linux the Query lens waited 2.1 s for the whole lake before asking for its schema, and the City read 23.7 MB of file stats over the WebSocket; the shell now reads only the repository list, the City reads the engine's Arrow stats, and the Query schema is back at 0.9 s and the City's script time fell from 1.7 s to 0.4 s."
---

## The question

On 2026-11-26 the owner said: "loading sql designer is slow slow and as well loading the city if you look with kernel go or something else and try to load this pages they are slow slow". Why do the Query lens and the City lens load slowly on big repositories (torvalds/linux, golang/go), and what makes them fast?

## What we believed

We thought the engine's answers were slow: the SQL schema for the Query, and the file stats for the City.

## Method

- A headless Chrome profiler (CDP) loaded each page cold on a local Vite (:8095) against the demo API. It recorded every HTTP and WebSocket request with start time, duration and bytes, plus script time and heap. It can also switch the route halfway, in the same page, to measure a repository switch.
- Pages: `#/code/github.com%2Ftorvalds%2Flinux/query/HEAD/`, `…/city/HEAD/`, and the same for golang/go. Before on main d03145e, after on this change. Each was run at least twice; the numbers below are from one representative run.
- Read the loaders: `app.tsx` (the shell), `lake.tsx`, `source.ts` `fileRows`, `city.tsx` `layoutCity`, `workbench.tsx` (the commit for the current place), and `useLoad` in `api.ts`.
- Asked the engine directly for `GET /api/arrow/v1/<repo>/stats?commit=…&path=…` and compared it with the ListFileStats JSON for golang/go `lib/time` (same files, same values).

## Result

The engine was not the slow part. Three things in the UI were.

1. **The shell read the whole lake on every page.** `app.tsx` called the full lake loader just to learn whether the lake was empty. On Linux that was 45 requests (every repository's totals) before the Query asked for its schema at 2.1 s.
2. **The City read file stats as JSON over the WebSocket.** Linux is 97,398 files: 23.7 MB in 4.7 s, then 1.7 s of script to parse and lay it out, and an 88 MB heap. The engine already serves the same rows as an Arrow stream, about 40% smaller and parsed without JSON.
3. **A repository switch asked the new repository for the old commit.** `useLoad` keeps the last answer while a new key loads, so for one render every lens asked golang/go for Linux's commit: about 6 requests that 404, and about 300 ms lost.

| Page | Before | After |
|---|---|---|
| Linux Query | 45 requests; schema asked at 2.1 s; script 357 ms | 20 requests; schema asked at 0.70 s, back at 0.91 s; first chart back at 1.46 s; script 201 ms |
| Go Query | not measured | schema back at 0.93 s |
| Linux City | stats 23.7 MB in 4.7 s (WebSocket JSON); script 1.7 s; heap 88 MB | Arrow stats 14.66 MB in 3.7–4.3 s; script 0.36–0.40 s; heap 53–82 MB; 20–22 requests |
| Go City | not measured | Arrow stats 2.5 MB in 2.4 s; script 0.27 s |
| Linux → Go switch | about 6 requests 404 | none; every request after the switch names Go's commit |

The Linux City also showed a layout fault: its Districts list ran the file and line counts together ("38,19926,838,880"), because the number columns were 32 px and 48 px wide.

The Arrow answer is not compressed on the way. 14.65 MB of Linux stats would be about 3.0 MB with gzip and about 2.3 MB with zstd, so the largest remaining cost is in the engine's response, not in the UI.

## What it means

- The shell reads only the repository list (`useRepos`, one shared ListRepositories) to decide whether the lake is empty.
- `fileRows` asks for Arrow stats first. If Arrow is not served (a 404, an unknown route, or an HTML fallback), it falls back to the WebSocket stream, then ListFileStats, then the tree walk, and does not ask Arrow again for `SEARCH_RETRY_MS`. A stream cut before its end marker is an error and is not cached.
- `layoutCity` groups files and finds the maximum without spreading 97,398 values into `Math.max`.
- The workbench uses a commit only for the repository and ref it was resolved for.
- The District counts have room for Linux's largest numbers.
- Asked of the engine (the ahto agent): compress `/arrow/v1/` answers (gzip or zstd), and consider WebSocket permessage-deflate for the streams that remain. The code shell still loads authors (1 MB on Linux) and the history stream (1.7 MB) on every lens; they run in parallel and block nothing, so they stay as they are.
