---
kind: study
number: 73
title: Web UI performance audit, bundle, routes, memory and hot paths measured on the built app, and the lake read on demand
status: built
date: 2026-12-12
public: true
summary: "ui/app on origin/main: one 1.54 MB entry chunk (374 KB brotli) holds every page, so a phone on Fast 3G paints nothing for 4.1 s, and every non-code page starts a lake-wide fan-out of 45 to 80 API requests whose author lists are 1.6 MB of the 1.7 MB it pulls. Fixes ranked: lake read on demand (built, PR 1), lazy routes and first paint, batched LakeLoad, shared in-flight gateway reads, then an authors count (built in PR 3 with the gateway's existing `limit` and `total`)."
---

Links: owner rule 2026-12-12 (low latency, high throughput, near zero copy, numbers in every change); RFC 0025 (page heads), PRD 0003 (docs), study 0027 (large file windows).

## Method

- Build: fresh clone of origin/main, `pnpm install --frozen-lockfile`, `pnpm build` in `ui/app` (vite 8.4, rolldown). Served the built `dist` with a small static server (a small Node script, not in the repository, brotli level 5 for text, `immutable` cache headers on `/assets`) and `/api` forwarded to `https://demo.ahto.dev/api` with the prefix stripped, as `vite.config.ts` does for dev. `vite preview` did not apply the proxy here, hence the own server.
- Browser: Playwright 1.66 driving Chrome for Testing (chromium-1255), a new context per run, HTTP cache disabled, two runs per route and width, median reported. Mobile: 390x844, DPR 2, CPU 4x (`Emulation.setCPUThrottlingRate`), network latency 562.5 ms, 1.6 Mbit/s down, 750 kbit/s up (`Network.emulateNetworkConditions`, the DevTools "Fast 3G" numbers). Desktop: 1440x900, no throttling. Routes one at a time, never in parallel.
- Bytes: sum of `encodedDataLength` from CDP `Network.loadingFinished` (wire bytes, after compression), split into app (`/assets`, html) and `/api`. Window: load event, network idle, plus 1.5 s.
- FCP, LCP: `PerformanceObserver` (paint, largest-contentful-paint). TBT: sum of (long task duration minus 50 ms) for long tasks starting after FCP. "Content visible": the first moment `document.body.textContent` reaches 90% of its final length (MutationObserver sampled per animation frame, final length taken at the end of the window). It is a proxy, and on pages that poll it can include late fill-in.
- Duplicates: the same method and URL requested more than once inside the window (about 6 to 25 s, so a 10 s poll can add repeats; load-time repeats are called out separately).
- Bundle composition: second build with `--sourcemap` (output outside the clone) and `source-map-explorer --no-border-checks`.
- Memory (mobile profile, two runs): `HeapProfiler.collectGarbage` twice, then `Performance.getMetrics` (JSHeapUsedSize, Nodes, JSEventListeners) after each stage; one document, hash navigation between stages (no reload). Long tasks from the `longtask` observer. React commits counted with a stub `__REACT_DEVTOOLS_GLOBAL_HOOK__.onCommitFiberRoot` (counts commits, no render times in a production build). Allocation: `HeapProfiler.startSampling` (2 KiB interval, including objects freed by minor and major GC), summed `selfSize` over the profile, so a sampled estimate of bytes allocated during the interaction.
- Demo load: the server logged 2,911 `/api` requests to the demo during the whole audit (probe, an identity-encoding first pass that was discarded, the 48 reported runs, the memory runs), plus about 50 more from probes before the log was kept and 8 direct curls. Total about 2,970. The 48 reported runs are 24 mobile and 24 desktop loads.
- Caveats: demo is behind Cloudflare, so latency to it is real but on top of the emulated 562 ms; brotli q5 is a little larger than the edge's. A first pass ran by mistake with `accept-encoding: identity` upstream (11.6 MB on Home); it was dropped and everything below is gzip as served.

## 1. Bundle

`dist/assets`: 119 JS files and one CSS file per chunk set.

| Asset | Raw | gzip -6 | brotli -11 |
|---|---|---|---|
| All JS (119 files) | 3,594,831 | 1,188,089 | n/a |
| All CSS | 158,004 | 26,276 | n/a |
| `index-*.js` (entry, loaded on every route) | 1,543,821 | 465,111 | 373,732 |
| `_virtual_ahto-docs` (every docs page as one JSON string) | 430,408 | 149,382 | 123,798 |
| `canvas` (xyflow, dagre, d3) | 376,389 | 124,216 | 103,995 |
| `code-highlight-parse` (CodeMirror view, state, language) | 307,323 | 98,439 | 85,241 |
| lezer grammars chunk (javascript 78 KB, markdown 36 KB, css 17 KB) | 183,872 | 69,889 | 59,260 |
| `query` (lang-sql, commands) | 95,149 | 32,866 | 29,580 |
| `security` | 62,162 | 16,394 | 14,612 |

Inside the entry (source-map-explorer, minified bytes): app source 1,093 KB, react-dom 207 KB, `@bufbuild/protobuf` 100 KB (descriptor_pb alone 25 KB), lucide-react 40 KB. Largest app files in it: `views/debugger.tsx` 144 KB, `workbench.tsx` 55, `functions.tsx` 48, `lake.tsx` 42, `debug.ts` 34, `code-file.tsx` 34, `lenses.tsx` 32, `city.tsx` 31, `docs-api.tsx` 29, `agent-tap.tsx` 29, `tasks.tsx` 27, `home-panels.tsx` 26, generated `source_pb.ts` 26. `api-catalog.json` (78 KB) is imported by `debug.ts:9` into the entry as well as by `seo.ts`.

Code splitting: only the docs (`main.tsx:16`), the lenses and `LakeRepos` (`workbench.tsx:142-144`), canvas, query, security, the highlighter and the CodeMirror languages are lazy. Every other page is a static import at `app.tsx:19-27` (debugger, functions, networks, home, settings, tasks, lake, code, workbench). The build itself warns `INEFFECTIVE_DYNAMIC_IMPORT` for `lake.tsx` and `lenses.tsx` (also imported statically, so `workbench.tsx:142-144` splits nothing for them). Libraries on routes that do not use them: the debugger, functions, tasks and networks code (about 300 KB minified) ride on the Home load; the docs page pulls the CodeMirror highlighter (95 KB brotli) and the whole docs corpus (140 KB brotli, `_virtual_ahto-docs`) although the same pages exist as static `dist/docs/*.md` and `*.html`; settings and the debugger pull the highlighter too (505 KB JS vs 411 KB). `index.html` is an empty `<div id="root">` with no preload hints, so nothing paints before the entry has been downloaded and run.

## 2. Routes

JS is brotli as served. API KB is wire bytes (gzip). Mobile = 390 px, 4x CPU, Fast 3G; medians of two runs. Times in ms.

### Mobile

| Route | Total KB | JS KB | API KB | API req | Repeated URLs | FCP | LCP | TBT | Content visible |
|---|---|---|---|---|---|---|---|---|---|
| Home `#/home` | 2161 | 411 | 1729 | 56 | 6 | 4156 | 4156 | 1190 | 23272 |
| Lake `#/code` | 2149 | 411 | 1717 | 45 | 3 | 4156 | 4428 | 325 | 5029 |
| Repo tree | 461 | 411 | 28 | 13 | 1 | 4194 | 4194 | 0 | 6005 |
| Blob (README.md) | 733 | 515 | 197 | 23 | 2 | 4158 | 8576 | 0 | 6057 |
| Security overview | 583 | 427 | 134 | 23 | 1 | 4134 | 6162 | 0 | 6806 |
| Functions | 2184 | 411 | 1752 | 80 | 3 | 4150 | 4150 | 330 | 4835 |
| Commits (HEAD) | 467 | 419 | 26 | 13 | 1 | 4174 | 6032 | 0 | 5992 |
| History `#/history` | 2146 | 411 | 1714 | 44 | 3 | 4158 | 4766 | 366 | 15903 |
| Docs `/docs` | 2482 | 659 | 1802 | 45 | 3 | 4172 | 4172 | 350 | 5530 |
| Docs API `/docs/api` | 2401 | 556 | 1801 | 45 | 3 | 1462 | 1462 | 508 | 7683 |
| Settings | 2249 | 505 | 1722 | 46 | 6 | 4232 | 4232 | 332 | 4200 |
| Debugger landing | 2243 | 505 | 1716 | 46 | 6 | 4156 | 4156 | 357 | 4729 |

### Desktop (1440, unthrottled)

| Route | Total KB | API req | FCP | LCP | TBT | Content visible |
|---|---|---|---|---|---|---|
| Home | 2186 | 60 | 338 | 338 | 300 | 3329 |
| Lake | 2154 | 48 | 232 | 342 | 0 | 541 |
| Repo tree | 461 | 13 | 234 | 1574 | 0 | 1867 |
| Blob | 733 | 22 | 230 | 4132 | 0 | 2199 |
| Security overview | 583 | 23 | 250 | 1090 | 0 | 1393 |
| Functions | 2184 | 80 | 250 | 250 | 4 | 413 |
| Commits | 467 | 13 | 236 | 902 | 0 | 884 |
| History | 2142 | 41 | 240 | 356 | 6 | 2087 |
| Docs | 2477 | 42 | 248 | 464 | 4 | 783 |
| Docs API | 2396 | 42 | 70 | 662 | 12 | 644 |
| Settings | 2242 | 42 | 232 | 232 | 0 | 214 |
| Debugger | 2235 | 41 | 218 | 330 | 0 | 315 |

Reading the tables:

- Every mobile route except Docs API has FCP 4.13 to 4.23 s: the page is blank until the 411 KB entry is downloaded (about 2 s of bandwidth at 1.6 Mbit/s plus three round trips of 562 ms) and run under 4x CPU. Docs API paints at 1.46 s because its HTML is pre-rendered by `seo.ts`.
- Home, Lake, Functions, History, Docs, Docs API, Settings and Debugger all pull 1.7 MB of API data: the lake-wide fan-out (below). Repo tree, blob, security and commits do not (13 to 23 requests, 26 to 197 KB).
- Largest API payloads on Home: `source/authors` for torvalds/linux 1,069,753 bytes gzip (7.09 MB raw), rust-lang/rust 248,745 (1.6 MB raw), nodejs/node 121,685, golang/go 79,200, php-src 49,692. These five are 1.57 MB of the 1.73 MB.
- Blob LCP 8.6 s mobile is the README's `light-linux-city.webp` (162 KB through `/api/raw`) and the highlighter chunk. Security overview fetches `/api/arrow/.../stats` (98 KB gzip, 327 KB raw).
- No `Cache-Control` or ETag was seen on the `/api` answers (`cf-cache-status: DYNAMIC`), although the reads are addressed by commit id and cannot change. HTTP cache was disabled in all runs, so repeat-visit cost was not measured; the in-app `once` cache (`source.ts:144`) only lives for the tab.

## 3. Memory, long tasks and renders (mobile profile)

| Stage (one tab, hash navigation) | JS heap MB (run 1 / 2) | DOM nodes | Listeners | Commits in stage | Long tasks (>50 ms) | Longest ms |
|---|---|---|---|---|---|---|
| Load Home | 24.2 / 24.2 | 1242 | 218 | 122 | 6 | 1370 / 1303 |
| Go to tree | 25.2 / 25.2 | 2338 | 340 | 16 / 17 | 0 | 0 |
| Go to blob | 25.8 / 25.8 | 2350 | 353 | 10 | 1 | 56 / 52 |
| Go to Security overview | 26.8 / 26.7 | 1640 | 362 | 10 / 9 | 0 | 0 |
| Back to Home | 27.2 / 27.3 | 1598 / 1680 | 219 / 216 | 13 / 7 | 1 / 2 | n/a |

The heap grows 3.0 to 3.1 MB (+12.6%) over the round trip, a step of about 1 MB per page, while DOM nodes and listeners return to the first Home values (listeners 216 to 219 against 218), so no listener or detached-DOM leak shows; the growth is the kept caches (`kept` in `source.ts`, `lakeCache` in `views/lake.tsx:196`, the home tasks cache) and has no ceiling by design (a second round trip was not taken, to keep demo load low). Long tasks: Home load has 6 and sums to 1.9 to 2.0 s of blocking (longest 1.3 to 1.4 s, the entry's parse and first render plus the fan-out result commits); the other routes are quiet.

| Interaction (repo tree of `src`, mobile) | React commits | Allocated (sampled) | Long tasks | Wall ms |
|---|---|---|---|---|
| Scroll the tree list, 10 wheel steps of 300 px (list scrollHeight 4082 px) | 0 / 0 | 12 / 23 KB | 0 | 1.85 s (incl. 100 ms waits) |
| Open a blob from the tree (click, then network idle) | 11 / 11 | 3.55 / 3.59 MB | 0 | 2.4 s |

Scrolling is free (no React work). Opening a blob allocates 3.5 MB, which is the highlighter parse and the file text; it takes 11 commits, which is fine.

## 4. Findings with file:line

1. Lake fan-out on pages that do not show the lake. `views/lake.tsx:196-213` (`readLake`) lists every repository and, per repository, `loadRepoLake` (`lake-data.ts:124-150`) calls resolve, then activity, authors, files summary and history: 5 requests times 14 demo repositories, plus the repository list, on Home, Lake, Functions, History, Docs, Docs API, Settings and the Debugger (45 to 80 requests, 1.7 MB, 2.2 MB page weight). Measured: 56 requests and 1.73 MB of API on mobile Home.
2. Full author lists to count two numbers. `lake-data.ts:139-143` reads `listAuthors` for each repository and `peopleFrom` (`lake-data.ts:113`) builds a `Person[]`; `views/home-panels.tsx:221-227` uses it only for "active in 90 days" and "N in all". Measured 1.57 MB gzip of the 1.73 MB, and 7.09 MB of JSON parsed in the page for Linux alone (a 4x CPU phone spends most of Home's 1.2 s TBT here, estimated).
3. Duplicate gateway reads. `api.ts:313-316` `getGateway` (healthz, base/info, base/services) is polled every 10 s by `notifications.tsx:68` for the whole session, and `getInfo` is read again by `views/signin.tsx:343`, `views/canvas.tsx:408` and `views/query.tsx:1229` with `useLoad` (`api.ts:364`), which has no cache or in-flight sharing. Measured: base/info x3 even on the repo tree load, x5 and healthz and services x3 on Home within 25 s; steady state 18 requests a minute per open tab. There are also two read-sharing helpers already: `cached` (`views/security-advisories.tsx:57`, 60 s) and `sharedRead`/`once` (`source.ts:144`), so a third would be a duplicate; fold them.
4. One entry for all pages. `app.tsx:19-27` static imports; `debug.ts:9` imports `api-catalog.json` (78 KB). 1.54 MB raw, 374 to 411 KB on the wire for every first paint.
5. Blank first paint. `index.html` has `<div id="root">` and no shell or `modulepreload`; FCP equals entry download plus run: 4.1 s on mobile 3G against 1.46 s for pre-rendered `/docs/api`.
6. Docs ship as one JS string. `vite.config.ts:76-79` returns `export const pages = JSON.stringify(...)` (430 KB raw, 140 KB brotli) although every page is also emitted as `dist/docs/<slug>.md`; `views/docs.tsx:50` imports it, and `views/search.tsx:173` too.
7. Home commits. 122 React commits in the first load (measured) against 7 to 17 for the other pages: each of the 14x5 lake steps notifies `LakeLoad.subscribe` (`lake-data.ts:233-250`, read by `useLakeLoad`, `views/lake.tsx:232`). Batch notifications to one per animation frame.
8. City view per-frame work. `views/city.tsx:425` copies and sorts all buildings (up to 1200, `city.tsx:52`) on every render, and `city.tsx:449` and `:458` call `setView` on every pointer move and wheel, re-rendering `order.map` (`city.tsx:929`, three polygons per building) unmemoized. Estimated 1200 x 4 SVG nodes per drag frame; not measured (needs a repository run on the city lens, kept out to spare the demo).
9. Quadratic append. `views/debugger.tsx:3149` `all = [...all, ...page.map(...)]` per page of run events; cost grows with pages squared (RUN_EVENTS_MAX per page), small today, estimated under 1 ms for a few thousand events.
10. No API caching headers for commit-addressed reads (section 2), so a second visit repeats up to 1.7 MB.
11. Lists: the commit, finding, run and probe lists are paged (50 per page, `debugger.tsx:167`, `security-findings.tsx:57`) with a "more" footer that appends, so the DOM grows with use; nothing over about 500 rows renders by default, except the probe and hit lists asking `page_size: 500` (`debugger.tsx:1512`, `1552`, `1688`) which draw up to 500 rows unwindowed. The file page is windowed (`file-windows.ts`) and its scroll costs 12 to 23 KB, so it is fine.
12. JSON parsed twice. Protobuf-JSON answers go `call<JsonValue>` and then `parse(schema, json)` (`source.ts:147`, `:169`), a tree walk that copies every message; for the 7 MB authors list this is the largest copy on Home. Not measured on its own.
13. `INEFFECTIVE_DYNAMIC_IMPORT` for `lake.tsx` and `lenses.tsx` (the lazy imports at `workbench.tsx:142-144` split nothing).

## 5. Ranked fixes and expected gain

In the order they are taken. Each is its own PR with a before and after of the tables in section 2.

| # | Fix | Expected gain (from the numbers above) |
|---|---|---|
| 1 | Lake read on demand: start the lake fan-out only where the lake is shown (Home, the lake's own pages, Settings' lake pane, Search), not on Functions, History, Docs, Docs API, Debugger or the shell's status bar | -45 to 80 requests and -1.7 MB on those routes (pages become 460 to 750 KB, like the tree). Built, PR 1 |
| 2 | Lazy routes and first paint: split the entry by page (debugger, functions, tasks, networks, settings, city, docs-api lazy); pre-render an app shell (header, rail skeleton) in `index.html` and add `modulepreload` | FCP 4.1 s to about 1.5 s on mobile 3G (matches pre-rendered docs); entry about 411 KB to about 280 KB brotli, another -0.6 s |
| 3 | Batch `LakeLoad` notifications per animation frame | Home commits 122 to about 20; part of the 1.3 s long task |
| 4 | One shared in-flight/TTL read for `getInfo`, `getServices`, `getHealth` (fold `cached` and `sharedRead`/`once` into it); poll only healthz at 10 s or use the `/ws` | -2 to 4 requests on every load; steady state 18 to 6 requests a minute per tab |
| 5 | Authors count: replace per-repository `listAuthors` on the lake with a count (total people, active in 90 days), or cap the list; keep the full list on the people view only. No gateway change was needed: `ListAuthorsRequest` already has `limit` and `ListAuthorsResponse` has `total` (how many authors there are in all, limit or not); built in PR 3 (#1556) with those fields | -1.5 MB (91%) of API bytes on the routes that still read the lake; removes parsing 7 MB JSON for Linux; most of Home TBT |

Later, not ordered:

| Fix | Expected gain |
|---|---|
| Commit-addressed reads (`authors`, `activity`, `files/summary`, `history`, `tree`, `arrow/stats`, `raw/blob`) answer `Cache-Control: public, max-age=31536000, immutable` | Repeat visit and reload: 0 bytes instead of up to 1.7 MB; fixes the duplicate raw fetch of one image (logo.svg x2) |
| Serve docs from the emitted `.md`/`.html` per page instead of the 430 KB corpus; do not load the highlighter on `/docs` until a code block shows | -140 KB brotli on `/docs` and `/docs/api`, 659 KB to about 400 KB JS |
| Parse the protobuf JSON once, or ask for binary on large lists, instead of `JsonValue` then schema copy (`source.ts:147`, `:169`) | Removes the largest copy on Home (the 7 MB authors list) |
| Memoize `order` in `city.tsx:425` and the building layer; `useMemo` plus a `React.memo` per building | Per-frame cost on drag proportional to changed buildings, estimated 5x lower at 1200 buildings. Built, PR 10: script on pan 1,114 to 359 ms, hover 1,078 to 343, zoom 811 to 252 at 1,200 buildings |
| Windowed list for the 500-row probe and hit lists; `push` instead of spread at `debugger.tsx:3149` | Bounded DOM (500 rows to about 40); no quadratic growth. Probe list built, PR 8 (DOM 6,914 to 798 nodes); the hit list is not windowed (see "Follow-up 2026-12-12: a windowed probe list (PR 8)") |
| Cap or evict the source caches and `lakeCache` (heap +3 MB per round trip of three pages) | Bounded heap on long sessions. Measured in PR 6: no leak; the heap levels off. Built: `kept` in `source.ts` gets a cap (1000); `lakeCache` is one slot, the other caches were capped already |

## Decided and built

The audit itself changed no code. Next step for the owner: take the fixes in the order of section 5, as separate PRs each with a before and after of the tables in section 2; re-run the measurements the same way (the scripts are not committed; the method above reproduces them).

Decided 2026-12-12: fix 1 first, because it is the smallest change and removes the most bytes on the most routes. Built in PR 1: `useLake(start = true)` in `views/lake.tsx` starts the read only for a page that shows the lake; the shell's status bar and the lens pickers call `useLake(false)`, show what a page that started the read has read, and start nothing (`idle` is true until then). The cache stays across pages. `test/lake-read-on-demand.test.ts` fails on the old `lake.tsx` and passes on the new one. Fixes 2 to 5 stay open.

Fix 5, the authors count (2026-12-12): built in PR 3 (#1556) with the fields the gateway already had (`limit` on `ListAuthorsRequest`, `total` on `ListAuthorsResponse`); no gateway change was made or is queued. See "Follow-up 2026-12-12: a lighter Home (PR 3)".

Fix 3 (2026-12-12): built in PR 4, see "Follow-up 2026-12-12: batched lake notifications (PR 4)". `LakeLoad` now tells its subscribers at most once per animation frame.

Fix 4 (2026-12-12): built in PR 5, see "Follow-up 2026-12-12: one shared read for gateway info (PR 5)". Gateway info, services and health are one shared read each, and the status poll reads only health.

Parse once (2026-12-12): built in PR 7, see "Follow-up 2026-12-12: parse the JSON once (PR 7)". ListAuthors is read from the JSON as sent, with no schema copy.

Windowed probe list (2026-12-12): built in PR 8, see "Follow-up 2026-12-12: a windowed probe list (PR 8)". The probe list is drawn as a window of its rows; the hit list is not.

Heap over round trips (2026-12-12): measured in PR 6, see "Follow-up 2026-12-12: heap over 20 round trips (PR 6)". Not a leak; `kept` in `source.ts`, the one store with no cap, now holds at most 1000 answers (issue 1584).

## Follow-up 2026-12-12: lake read on demand

Same method as section 2 (mobile profile, medians of runs), served from the built `dist` of origin/main (before) and of the PR 1 branch (after), against the same gateway and repositories.

| Route | Requests before | Requests after | KB before | KB after | FCP before | FCP after | TBT before | TBT after | Heap after GC before | Heap after GC after | Commits before | Commits after |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| Home | 64 | 64 | 209 | 209 | 4748 | 4776 | 0 | 0 | 6.79 | 6.85 | 75 | 72 |
| Lake | 52 | 37 | 113 | 96 | 4760 | 4740 | 0 | 0 | 5.51 | 5.41 | 23 | 23 |
| Repo tree | 36 | 36 | 93 | 93 | 4756 | 4776 | 0 | 0 | 5.06 | 5.06 | 17 | 17 |
| Blob | 36 | 36 | 93 | 93 | 4812 | 4776 | 0 | 0 | 5.04 | 5.04 | 17 | 17 |
| Functions | 87 | 72 | 185 | 169 | 4768 | 4776 | 0 | 0 | 5.74 | 5.63 | 78 | 89 |
| History | 51 | 36 | 110 | 93 | 4768 | 4732 | 0 | 0 | 5.42 | 4.95 | 52 | 16 |
| Docs | 52 | 37 | 760 | 743 | 4788 | 4740 | 0 | 0 | 7.96 | 7.84 | 24 | 23 |
| Docs API | 52 | 37 | 760 | 743 | 1460 | 1480 | 140 | 179 | 8.19 | 8.08 | 23 | 22 |
| Settings | 52 | 37 | 171 | 154 | 4816 | 4816 | 0 | 0 | 6.41 | 6.30 | 19 | 18 |
| Debugger | 70 | 55 | 114 | 97 | 4748 | 4732 | 0 | 0 | 6.16 | 6.05 | 40 | 40 |

Method: the built app, 390x844, 4x CPU slowdown, Fast-3G-like network, median of 3 runs, a local capped gateway with a tiny lake of 3 small repositories, no public demo traffic. Units: requests and KB are API calls to the gateway, FCP and TBT in ms, heap in MB after GC. Home → Functions → Home still showed the lake (3 repositories, "lake in sync") before and after.

Reading it. Every route except Home, Repo tree and Blob sent 15 fewer requests and 17 to 18 KB less (Docs 760 to 743 KB). Home is unchanged because it shows the lake; Repo tree and Blob never started the read. Lake here is the `/code` picker, which lists repositories and does not need the lake numbers, so it no longer reads them. Settings dropped too because its landing pane does not mount the lake pane; opening that pane reads the lake on purpose (`settings.tsx:500`). First contentful paint (about 4.7 s on every route but Docs API) did not move beyond run noise of 50 ms, so this change saves requests and bytes, not first paint; that is the lazy routes follow-up. Slower or higher, stated plainly: Docs API TBT rose from 140 to 179 ms (3 runs, about 40 ms spread, no code path of this change runs there), and Functions React commits rose from 78 to 89. History commits fell from 52 to 16. With a lake of 3 small repositories the saving is 15 requests per route; the audit's 41 to 80 requests and about 2.2 MB came from a larger lake, where the saving is larger.

## Follow-up 2026-12-12: lazy routes and first paint

Finding 4 and 5 of this study (one entry for every page; a blank first paint). Built on the PR 1 branch. `app.tsx` loads Home, Functions, Debugger, Tasks, Networks and Settings with `lazy()` (the same `lazy` the lenses and the docs use) inside a `Suspense` whose fallback is an empty page-colored block; the ⌘K search dialog is lazy in both shells (`views/lake.tsx`, `views/workbench.tsx`), because it pulled the agent picker, the security reads, the lenses and the City view into the entry; `index.html` carries the top bar's wordmark inside `#root`, so the first paint is the frame, and `seo.ts` `withBody` now replaces that shell with a docs page's body. `modulepreload` was not added: the entry is a `<script type="module">` in the head, which the browser already fetches at once, and the only other chunks are loaded by the page that needs them. The workbench and the lake shell stay in the entry: the shell draws with them (`lake.tsx` imports `workbench.tsx`).

Entry chunk (`index-*.js`): raw 1,544,036 to 940,903 bytes, gzip -9 463,520 to 302,088, brotli 373,828 to 251,955.

Same method as the follow-up above (built app, 390x844, 4x CPU, Fast-3G-like network, median of 3, local capped gateway, 3 small repositories). Requests and KB are all requests (app and API), JS KB is the JS wire bytes, times in ms, heap MB after GC.

| Route | Req before | after | KB before | after | JS KB before | after | FCP before | after | LCP before | after | TBT before | after | Heap MB before | after | Commits before | after |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| home | 68 | 80 | 641 | 564 | 411 | 333 | 4776 | 1388 | 4776 | 5352 | 0 | 55 | 6.81 | 6.70 | 73 | 77 |
| lake | 41 | 41 | 529 | 392 | 411 | 275 | 4728 | 1388 | 5004 | 4296 | 0 | 62 | 5.36 | 5.02 | 22 | 23 |
| tree | 40 | 40 | 526 | 390 | 411 | 275 | 4744 | 1384 | 5336 | 4616 | 0 | 56 | 5.06 | 4.70 | 17 | 17 |
| blob | 40 | 40 | 526 | 390 | 411 | 275 | 4752 | 1392 | 5368 | 4648 | 0 | 66 | 5.04 | 4.67 | 17 | 17 |
| functions | 76 | 81 | 601 | 501 | 411 | 311 | 4732 | 1388 | 4732 | 4772 | 0 | 60 | 5.59 | 5.41 | 77 | 80 |
| history | 40 | 40 | 526 | 389 | 411 | 275 | 4732 | 1392 | 5340 | 4628 | 0 | 54 | 4.91 | 4.58 | 16 | 16 |
| docs | 47 | 52 | 1425 | 1309 | 660 | 544 | 4740 | 1396 | 4752 | 4036 | 0 | 59 | 7.79 | 7.51 | 23 | 23 |
| docsapi | 44 | 49 | 1343 | 1228 | 557 | 442 | 1444 | 1456 | 1444 | 1456 | 123 | 96 | 8.04 | 7.76 | 22 | 22 |
| settings | 43 | 48 | 681 | 575 | 505 | 398 | 4772 | 1388 | 4772 | 4780 | 0 | 59 | 6.26 | 6.09 | 18 | 22 |
| debugger | 62 | 63 | 625 | 537 | 506 | 418 | 4728 | 1396 | 4728 | 4904 | 0 | 56 | 6.01 | 5.98 | 40 | 44 |

Reading it. FCP falls from about 4.75 s to 1.39 s on every app route; Docs API was already pre-rendered (1.44 s) and stays. JS on the wire falls 78 to 136 KB per route. Not better: LCP on Home (4776 to 5352) and Functions, Settings and Debugger (flat to +170) because the page's own code now loads after the shell paints, one round trip later; requests rise by 5 on Home and Docs (the page chunks). TBT reads 55 to 66 where it was 0: FCP now comes before the long tasks, and TBT counts only tasks after FCP, so it is the same work counted from an earlier point, not new work. Heap and commits are flat within noise (Settings and Debugger +4 commits for the Suspense step).

Second pass (commit "start the current page's code with the entry"): `app.tsx` keeps each page's `import()` in one table (`LOAD`), `lazy()` reuses it, and the current route's import starts at module evaluation, so the page's chunk downloads while the entry runs and React renders. Final numbers, a fresh run of both builds on all ten routes (median of 3, same method; main is the PR 1 base; entry chunk of the branch: raw 941,201, gzip 302,190, brotli 251,998). Long tasks are counted over the whole load from navigation start (`PerformanceObserver`, `longtask`, `buffered: true`); TBT counts only those after FCP.

| Route | FCP main | branch | LCP main | branch | TBT main | branch | Long-task ms main | branch | Long tasks main | branch |
|---|---|---|---|---|---|---|---|---|---|---|
| home | 4752 | 1396 | 4752 | 5448 | 0 | 72 | 128 | 122 | 1 | 1 |
| lake | 4724 | 1392 | 5000 | 4296 | 0 | 65 | 143 | 115 | 1 | 1 |
| tree | 4756 | 1392 | 5344 | 4640 | 0 | 64 | 128 | 114 | 1 | 1 |
| blob | 4748 | 1396 | 5368 | 4660 | 0 | 74 | 205 | 174 | 2 | 2 |
| functions | 4760 | 1392 | 4760 | 4412 | 0 | 73 | 141 | 123 | 1 | 1 |
| history | 4736 | 1396 | 5332 | 4644 | 0 | 66 | 134 | 116 | 1 | 1 |
| docs | 4740 | 1392 | 4736 | 4020 | 0 | 62 | 143 | 112 | 1 | 1 |
| docsapi | 1464 | 1448 | 1464 | 1448 | 133 | 98 | 233 | 198 | 2 | 2 |
| settings | 4804 | 1388 | 4804 | 4404 | 0 | 66 | 228 | 116 | 2 | 1 |
| debugger | 4736 | 1388 | 4736 | 4324 | 0 | 62 | 136 | 112 | 1 | 1 |

Docs LCP is the median of runs under 10 s: a late LCP candidate (32 to 88 s) appeared in 3 of 6 runs on main and 1 of 3 on the branch.

Reading it. FCP falls from about 4.75 s to about 1.39 s on every app route. Every route but Home has an LCP equal to or 340 to 700 ms better than main. Home regresses: 4752 to 5448 ms (+696). TBT reads 62 to 74 where it was 0 only because FCP now comes before the long tasks; the whole-load long-task time is the same or lower (for example Home 128 to 122 ms in 1 task, Settings 228 to 116 ms), so no work was added.

Home's chunk statically pulls seven more chunks (search, agents, tasks, security advisories, home layout and two icon chunks) and on this 200 KB/s link their bytes and request count set the time. Tried and not kept: (a) a `modulepreload` of Home's chunk and its imports took Home LCP to about 5.0 s but FCP from 1.38 to 2.03 s, because the preloads share the link with the entry; (b) grouping those chunks into one with the build's chunk groups (`rolldownOptions.output.advancedChunks`) made the entry import a 750 KB chunk, since shared dependencies were pulled in, and was reverted unmeasured. None of the seven chunks is Home-only (agents, home layout, search, tasks and the security advisories are also used by Settings, Tasks, Security and the search dialog), so a config-only grouping cannot help. Open: Home's first screen needs fewer chunks, together with the authors count; target Home LCP at or below main's on the same setup.

## Follow-up 2026-12-12: a lighter Home (PR 3)

Also in PR 3: a page whose chunk failed to load (offline, or stale file names after a deploy) could not be retried, because `started` and React.lazy both kept the rejected promise. `ui/app/src/lazy-page.ts` drops the entry and swaps in a fresh lazy on rejection, so the error boundary's Try again imports the chunk again (test in `lazy-routes.test.ts`).

PR 2 fixed first paint everywhere but left Home's LCP behind main's. This follow-up makes Home ask for less and load its lower boxes after the first screen, and measures all three builds side by side.

Result, stated plainly: Home LCP is 4752 ms on main, about 5450 ms on PR 2 and 4364 ms with PR 3. The regression is fixed, and Home is now 388 ms faster than main. Home's FCP stays at 1384 ms (main 4752).

What changed on Home: the lake read asks for one page of authors and the totals instead of every author (commit "ask for a page of authors and the totals"); the boxes below the first screen (`home-panels-more.tsx`) and the width menu load when needed, so Home's chunk no longer pulls search, agents, tasks and the advisories code before first paint (its static imports are now the grip, the home layout and the security charts). The shared helpers `cached` and `abortable` moved to `api.ts`, `ms` to `source.ts` and `lakeContext` to `lake-data.ts`, so no page imports another page for them.

What got worse, against main: Home API 209 to 261 KB and 64 to 75 API requests (all requests 68 to 95). Against PR 2: render commits 88 to 102. These are the lower boxes loading their own reads after the first screen instead of never being part of the first load. Home API is still below PR 2 (322 KB). The authors count needs no gateway change: `readPeople` in `lake-data.ts` asks `ListAuthors` for the top `PEOPLE_SHOWN` with `limit` and takes the repository's `total` from the same answer, plus one more call with `limit` 1 for the active total.

Method: the built app (`pnpm build`, served as static files in front of the gateway), viewport 390x844, 4x CPU throttle, Fast 3G (about 200 KB/s), median of 3 runs, a capped local gateway with 3 to 4 small repositories; never the public demo. Columns are main / PR 2 / PR 3 unless a column says PR 2 / PR 3.

| Route | FCP ms | LCP ms | TBT ms | Long-task ms | API KB | API requests | All requests | JS KB | Heap MB (PR 2 / PR 3) | Commits (PR 2 / PR 3) |
|---|---|---|---|---|---|---|---|---|---|---|
| home | 4752 / 1404 / 1384 | 4752 / 5492 / 4364 | 0 / 126 / 85 | 128 / 326 / 135 | 209 / 322 / 261 | 64 / 68 / 75 | 68 / 84 / 95 | 411 / 333 / 337 | 7.36 / 7.36 | 88 / 102 |
| lake | 4724 / 1384 / 1384 | 5000 / 4296 / 4292 | 0 / 67 / 66 | 143 / 117 / 116 | 96 / 108 / 108 | 37 / 37 / 37 | 41 / 41 / 41 | 411 / 275 / 275 | 5.26 / 5.33 | 23 / 23 |
| tree | 4756 / 1396 / 1376 | 5344 / 4652 / 4604 | 0 / 73 / 61 | 128 / 123 / 111 | 93 / 104 / 104 | 36 / 36 / 36 | 40 / 40 / 40 | 411 / 275 / 275 | 4.95 / 4.95 | 17 / 17 |
| blob | 4748 / 1400 / 1388 | 5368 / 4668 / 4652 | 0 / 77 / 90 | 205 / 177 / 190 | 93 / 104 / 104 | 36 / 36 / 36 | 40 / 40 / 40 | 411 / 275 / 275 | 4.92 / 4.92 | 17 / 17 |
| functions | 4760 / 1396 / 1384 | 4760 / 4408 / 4420 | 0 / 73 / 79 | 141 / 123 / 129 | 169 / 179 / 179 | 72 / 72 / 72 | 76 / 81 / 81 | 411 / 311 / 311 | 5.66 / 5.71 | 78 / 78 |
| history | 4736 / 1392 / 1384 | 5332 / 4656 / 4608 | 0 / 68 / 61 | 134 / 118 / 111 | 93 / 104 / 104 | 36 / 36 / 36 | 40 / 40 / 40 | 411 / 275 / 275 | 4.80 / 4.87 | 16 / 16 |
| docs | 4740 / 1400 / 1388 | 32056 / 4044 / 4020 | 0 / 70 / 70 | 143 / 120 / 120 | 743 / 754 / 754 | 37 / 37 / 37 | 47 / 52 / 52 | 660 / 545 / 545 | 7.86 / 7.92 | 23 / 23 |
| docsapi | 1464 / 1456 / 1468 | 1464 / 1456 / 1468 | 133 / 96 / 133 | 233 / 196 / 233 | 743 / 754 / 754 | 37 / 37 / 37 | 44 / 49 / 49 | 557 / 442 / 443 | 8.12 / 8.19 | 22 / 22 |
| settings | 4804 / 1396 / 1388 | 4804 / 4420 / 4416 | 0 / 78 / 73 | 228 / 128 / 123 | 154 / 165 / 165 | 37 / 37 / 37 | 43 / 48 / 48 | 505 / 398 / 399 | 6.37 / 6.42 | 20 / 20 |
| debugger | 4736 / 1396 / 1388 | 4736 / 4320 / 4332 | 0 / 73 / 82 | 136 / 123 / 132 | 97 / 108 / 108 | 55 / 55 / 55 | 62 / 64 / 64 | 506 / 418 / 419 | 6.28 / 6.33 | 40 / 41 |

Other routes are unchanged within noise (PR 2 and PR 3 differ by under 50 ms of LCP). Docs LCP on main (32056) is a late LCP candidate seen on main and not on the branches.

Not measured: the public demo, a real phone, a larger lake. The numbers are for a lake of 3 to 4 small repositories, so Home's author and total reads are cheaper here than on a large lake.

## Follow-up 2026-12-12: batched lake notifications (PR 4)

Fix 3 of section 5. `LakeLoad` (`lake-data.ts`) told every subscriber after every change, so each repository answer (started, ended, failed, finished) redrew Home and the lake views. It now changes its snapshot at once and tells subscribers once per animation frame (`requestAnimationFrame`, or a 16 ms timer where there is none, as in node tests). Many answers in one frame are one render; the last change is always the one delivered, so the final "done" state is not lost. `test/lake-load.test.ts` has a test that fails on the old code (20 reads inside one frame give 0 calls, then exactly 1 with the last snapshot) and passes on the new.

Same method as section 2: built app as static files, `/api` proxied to a local gateway (GOMEMLIMIT 2 GiB) with a lake of 3 to 4 small repositories, 390x844, 4x CPU, Fast 3G, cache off, median of 3 runs, heap after `HeapProfiler.collectGarbage`, React commits counted through the devtools hook. Each cell is main / this branch.

| Route | FCP | LCP | TBT ms | Long-task ms | API KB | API req | JS KB | Heap MB | Commits |
|---|---|---|---|---|---|---|---|---|---|
| home | 1384 / 1380 | 4376 / 4352 | 79 / 68 | 178 / 118 | 261 / 261 | 75 / 75 | 337 / 337 | 7.29 / 7.33 | 101 / 92 |
| lake | 1384 / 1392 | 4308 / 4300 | 73 / 66 | 123 / 116 | 108 / 108 | 37 / 37 | 275 / 275 | 5.26 / 5.33 | 23 / 23 |
| tree | 1388 / 1392 | 4644 / 4628 | 79 / 57 | 129 / 107 | 104 / 104 | 36 / 36 | 275 / 275 | 4.95 / 4.95 | 17 / 17 |
| blob | 1384 / 1392 | 4640 / 4660 | 84 / 75 | 184 / 175 | 104 / 104 | 36 / 36 | 275 / 275 | 4.93 / 4.92 | 17 / 17 |
| functions | 1392 / 1388 | 4404 / 4400 | 74 / 65 | 124 / 115 | 179 / 179 | 72 / 72 | 311 / 311 | 5.66 / 5.71 | 78 / 78 |
| history | 1388 / 1396 | 4624 / 4636 | 63 / 52 | 113 / 102 | 104 / 104 | 36 / 36 | 275 / 275 | 4.81 / 4.87 | 16 / 16 |
| docs | 1384 / 1384 | 4024 / 4024 | 73 / 57 | 123 / 107 | 754 / 754 | 37 / 37 | 546 / 546 | 7.87 / 7.92 | 23 / 23 |
| docsapi | 1468 / 1440 | 1468 / 1440 | 110 / 91 | 210 / 191 | 754 / 754 | 37 / 37 | 443 / 443 | 8.13 / 8.19 | 22 / 22 |
| settings | 1384 / 1388 | 4424 / 4400 | 80 / 63 | 130 / 113 | 168 / 168 | 37 / 37 | 399 / 399 | 6.38 / 6.43 | 20 / 20 |
| debugger | 1384 / 1388 | 4320 / 4324 | 76 / 65 | 126 / 115 | 108 / 108 | 55 / 55 | 419 / 419 | 6.28 / 6.34 | 40 / 41 |

What got better: Home commits 101 to 92, Home TBT 79 to 68 ms and its long tasks 178 to 118 ms. Most other routes lose 7 to 20 ms of TBT and 7 to 20 ms of long tasks; that is the shared lake read ending in fewer redraws, and part of it is run-to-run noise (3 runs). FCP, LCP, API requests, API KB and JS KB are the same within noise: this change moves no bytes.

What got worse or did not move: the lake reaches the screen up to one frame (16 ms) later than before, by design. Home commits fell by only 9 of 101, not by the dozens the audit hoped for: most of Home's redraws do not come from the lake notifications (its own queries and panels redraw too), so this fix is smaller than its size in section 5 suggested. Heap is 0.04 to 0.07 MB higher on most routes (noise level; it is one heap sample per run). Debugger commits went 40 to 41.

Five round trips Home, Functions, Home (heap in MB after a garbage collection at Home; two series each, listed as home at start, then after each return):

| Build | Series | start | 1 | 2 | 3 | 4 | 5 |
|---|---|---|---|---|---|---|---|
| main | 1 | 7.34 | 7.74 | 7.85 | 7.96 | 8.09 | 8.20 |
| main | 2 | 7.35 | 7.76 | 7.86 | 8.17 | 8.13 | 8.28 |
| branch | 1 | 7.34 | 7.85 | 7.93 | 8.06 | 8.14 | 8.23 |
| branch | 2 | 7.36 | 7.86 | 7.95 | 8.10 | 8.14 | 8.20 |

Total React commits after five round trips: main 877 and 878, branch 799 and 787, so about 9 to 10 percent fewer. The heap grows by about 0.1 MB per round trip on main and on the branch alike, and had not levelled off after five. This change neither adds to that growth nor fixes it. Five round trips on a 3-repository lake cannot prove memory stays bounded; a longer run, and a heap snapshot comparison to find what is kept, are open.

Not measured: the public demo, a real phone, a large lake (where more answers arrive per frame and the gain should be larger).

## Follow-up 2026-12-12: one shared read for gateway info (PR 5)

Fix 4. Before this change, every caller of `getInfo`, `getServices` and `getHealth` made its own request, and the status poll asked for all three every 10 seconds. Now each of the three is one shared read in `api.ts`: callers that ask while a read is in flight get that read, and a settled answer is reused for a while (health 5 s, so every 10 s poll still reaches the network; info 10 min, since it is fixed for the life of the gateway process; services 5 min). A failed read is never kept. When health fails, the gateway may be restarting, so the kept info and services are forgotten and the next poll reads all three again; sign-in and sign-out forget them too (`forgetGateway`). The two caches that did the same job, `cached` in `api.ts` and `sharedRead` in `source.ts`, are now one function: `cached` is `sharedRead` with a 60 s time to live and 120 entries.

Result, stated plainly: every route makes 20 fewer API requests on load (Home 75 to 55, the tree 36 to 16) and moves about 90 KB less (Home 260 to 170 KB, the tree 103 to 13 KB). An idle Home tab makes 16.5 API requests a minute instead of 33.0; the info and services reads (6 a minute each) are gone, and health stays at 6 a minute. FCP, LCP, JS and render commits do not change.

What got worse: TBT is higher on every route, by 2 to 40 ms (Home 68 to 89, Functions 71 to 101, Docs API 96 to 136), and the longest task rises by the same amounts. Nothing in this change runs more script on load, and fewer answers are parsed, so this is most likely run-to-run noise on a 4x throttled CPU with 3 runs; it is not proven either way. Heap is 0.05 to 0.07 MB higher on most routes (the kept answers), which is within noise.

Method: the built app served as static files in front of a capped local gateway with a tiny lake (never the public demo); 390x844, 4x CPU throttle, Fast 3G; median of 3 runs per route; heap after a forced GC. The idle rate counts API requests over 120 s on Home after load. Columns are main / PR 5.

| Route | FCP | LCP | TBT ms | Long-task ms | API KB | API req | JS KB | Heap MB | Commits |
|---|---|---|---|---|---|---|---|---|---|
| home | 1396 / 1384 | 4364 / 4388 | 68 / 89 | 118 / 141 | 260 / 170 | 75 / 55 | 338 / 338 | 7.29 / 7.36 | 101 / 101 |
| lake | 1396 / 1388 | 4312 / 4304 | 62 / 69 | 112 / 119 | 107 / 17 | 37 / 17 | 276 / 276 | 5.27 / 5.34 | 23 / 23 |
| tree | 1400 / 1384 | 4652 / 4608 | 63 / 65 | 113 / 115 | 103 / 13 | 36 / 16 | 276 / 276 | 4.95 / 4.95 | 17 / 16 |
| blob | 1392 / 1384 | 4668 / 4624 | 74 / 80 | 174 / 180 | 103 / 13 | 36 / 16 | 276 / 276 | 4.93 / 4.93 | 17 / 16 |
| functions | 1400 / 1392 | 4436 / 4452 | 71 / 101 | 121 / 201 | 179 / 88 | 72 / 52 | 312 / 312 | 5.66 / 5.72 | 78 / 77 |
| history | 1392 / 1396 | 4656 / 4644 | 65 / 86 | 115 / 136 | 103 / 13 | 36 / 16 | 276 / 276 | 4.81 / 4.88 | 16 / 16 |
| docs | 1392 / 1384 | 4052 / 4060 | 61 / 74 | 111 / 124 | 765 / 674 | 37 / 17 | 547 / 547 | 7.89 / 7.96 | 23 / 23 |
| docsapi | 1464 / 1464 | 1464 / 1464 | 96 / 136 | 196 / 236 | 765 / 674 | 37 / 17 | 445 / 444 | 8.12 / 8.18 | 22 / 22 |
| settings | 1396 / 1388 | 4428 / 4436 | 75 / 79 | 125 / 129 | 167 / 77 | 37 / 17 | 400 / 400 | 6.39 / 6.44 | 20 / 20 |
| debugger | 1392 / 1396 | 4328 / 4352 | 69 / 84 | 119 / 134 | 107 / 17 | 55 / 34 | 420 / 420 | 6.28 / 6.35 | 41 / 41 |

Not measured: the public demo, a real phone, a gateway that restarts while a tab is open (covered by `test/gateway-read.test.ts` and `test/outage.test.ts`, not by a run).

## Follow-up 2026-12-12: heap over 20 round trips (PR 6)

Question (issue 1584): the heap after a forced GC grows about 0.1 MB per Home, Functions, Home round trip (PR 4 and PR 5 follow-ups). A leak, or caches filling to their caps?

Method: the built app on main (b41f0426), 390x844, 4x CPU, a visible tab, a capped local gateway with a tiny lake (never the public demo). Each trip is Home, Functions, Home; the heap is read after a forced GC. Three series of 20 trips, a heap snapshot after trips 2 and 20 in the third. Note: `requestAnimationFrame` is paused in hidden tabs, so lake notifications wait until the tab is visible again; the series was taken in a visible tab.

Heap in MB after trip N (series 1, 2, 3):

| Trip | 1 | 2 | 3 |
|---|---|---|---|
| 0 | 6.45 | 6.63 | 6.47 |
| 1 | 7.26 | 7.29 | 7.28 |
| 2 | 7.46 | 7.48 | 7.47 |
| 5 | 7.67 | 7.69 | 7.68 |
| 10 | 7.95 | 7.87 | 7.85 |
| 15 | 8.04 | 7.96 | 8.01 |
| 20 | 8.10 | 8.02 | 8.03 |

Growth per trip, MB (mean over the span; series 1, 2, 3): trips 1 to 5: 0.103, 0.100, 0.101; trips 5 to 10: 0.055, 0.037, 0.034; trips 10 to 20: 0.015, 0.015, 0.018. The "0.1 MB per trip" was the first five trips only. Two WatchSnapshots streams stay open on every trip (as designed), so no stream piles up.

Snapshot diff, trip 2 to trip 20 (heap 14.29 to 15.18 MB self; retained of GC roots +864 KB), top 10 by retained growth, constructor, count, retained KB:

| # | Constructor | Count | Retained KB | Delta KB |
|---|---|---|---|---|
| 1 | (GC roots) | 1 to 1 | 13956 to 14820 | +864 |
| 2 | system / Code | 1158 to 1429 | 2140 to 2624 | +484 |
| 3 | system / InstructionStream | 1158 to 1429 | 1540 to 1889 | +349 |
| 4 | blink::NetworkResourcesData | 2 to 2 | 50 to 279 | +229 |
| 5 | blink::InspectorNetworkAgent | 2 to 2 | 52 to 281 | +229 |
| 6 | blink HashTable backing (strings) | 7 to 7 | 60 to 287 | +227 |
| 7 | blink::NetworkResourcesData::ResourceData | 146 to 854 | 42 to 247 | +205 |
| 8 | module Context (the bundle's top scope) | 1 to 1 | 362 to 497 | +135 |
| 9 | system / ProtectedFixedArray | 173 to 315 | 120 to 234 | +114 |
| 10 | Object (page data) | 16066 to 16181 | 1882 to 1906 | +25 |

Retainers: the growth is V8's compiled code (Code and InstructionStream, held by the closures of the bundle's top scope: the engine tiers up functions that ran more often), and the DevTools protocol's own network buffer (`NetworkResourcesData`, which the measuring client causes; a page without DevTools open does not have it). Page data is flat: `Object` grows by 115 objects and 25 KB over 18 trips, and no component, promise or array class is among the growers.

Decision: not a leak. The heap levels off (0.015 MB per trip from trip 10), and what grows is compiled code and the measuring tool's buffer, not retained page data. The caches: `lakeCache` is one slot; `cached` and the gateway reads are capped (`max` 120, 60 s TTL; 3 keys); `refs` holds one entry per repository and ref. Only `kept` in `source.ts` (immutable answers and file texts by address) had no cap, so a long session kept everything it opened. It now holds at most 1000 (`KEPT_MAX`, the oldest makes room; an evicted answer is read again). The round trip reads the same addresses each time, so this does not change the numbers above. `test/source.test.ts` covers the cap.

Not proven: a session that opens thousands of different files (the cap is proven by a unit test, not by a long run); the public demo; a real phone.

## Follow-up 2026-12-12: parse the JSON once (PR 7)

The "Parse the protobuf JSON once" row. `listAuthors` answers were parsed twice: `JSON.parse`, then `parse` with the schema, which walks the whole answer again and makes a message per author, and only then turned into the page's own rows (`peopleFrom`). Now `listAuthors` keeps the answer as the gateway sent it (`plain` in `source.ts`), and `peopleFrom` reads the protobuf JSON directly: int64 as a string, timestamps as RFC 3339 (`jsonTimestampMs` in `api.ts`, which gives the same milliseconds the message's `timestampMs` gave), and an unset field absent. Every other answer is still read with `parse`. `test/authors-plain.test.ts` checks that the new reading gives the same people as the schema copy on a tricky answer (int64, a timestamp with a fraction and one with an offset, an unset field, and a field this UI does not know).

Result, stated plainly: on the tiny lake, Home and Functions do not change (their author lists are a few rows; every column is within run-to-run noise). The gain shows on large answers.

Micro-benchmark (node, the parse path alone, median of 5; old is JSON.parse, the schema copy and the people rows; new is JSON.parse and the people rows; both give identical people):

| Authors | Answer | Old ms | New ms | Old alloc MB | New alloc MB |
|---|---|---|---|---|---|
| 1,000 | 0.2 MB | 1.95 | 1.06 | 3.92 | 2.11 |
| 10,000 | 2.1 MB | 20.23 | 9.78 | 38.92 | 21.11 |
| 100,000 | 21.8 MB | 227.79 | 128.01 | 387.05 | 209.72 |

In the browser (the built app, 390x844, 4x CPU, Fast 3G, median of 5 runs, a capped local gateway; never the public demo). `overview10k` is a repository overview whose three authors reads are answered with 10,000 synthetic authors (6.3 MB of API answers), to stand in for a large repository on a lake of small ones:

| Route | TBT ms | Longest task ms | Script ms | Load alloc MB | Heap after GC MB |
|---|---|---|---|---|---|
| home | 106 / 109 | 151 / 148 | 687 / 694 | 4.58 / 4.55 | 7.28 / 7.27 |
| functions | 95 / 89 | 141 / 137 | 305 / 305 | 3.60 / 3.60 | 5.67 / 5.69 |
| overview10k | 408 / 240 | 171 / 147 | 536 / 561 | 18.61 / 14.82 | 21.06 / 17.13 |

Columns are main / PR 7. Script ms is CDP `Performance.getMetrics` ScriptDuration over the load; load alloc is what the sampling heap profiler (2 KB interval, started before navigation) still holds at the end of the load, so it counts memory the load allocated and kept, not every short-lived allocation; heap after GC is `Runtime.getHeapUsage` after `HeapProfiler.collectGarbage`. On `overview10k`, TBT falls by 168 ms and the heap after load by 3.9 MB. Script time does not fall (536 to 561 ms, within the spread of 453 to 637 across runs): the parse is a small part of that page's script, and its saving shows as shorter tasks rather than less total script.

Not measured: a real large repository (the 10,000 authors are synthetic), the public demo, a real phone.

## Follow-up 2026-12-12: a windowed probe list (PR 8)

The "Windowed list for the 500-row probe and hit lists" row, taken for the probe list only. The Debugger's probe list drew every loaded row; at 500 probes that is 6,914 DOM nodes. Now a list of more than 60 rows is drawn as a window: the rows on the screen, 10 more each side, the highlighted row and the open row, with a spacer of the rows' height for the rest, so the scroll bar is the whole list's. A list of 60 or fewer is drawn whole, as before. The `push` instead of spread at the run events (`useRunEvents`) is in the same change.

Why the probe list and not the hit list. Both were measured on main with 500 rows (390x844, 4x CPU, Fast 3G, median of 5, a capped local gateway with the answers faked in the browser; never the public demo). The probe list is the heavier page: script 505 ms against 261, longest task 1,531 against 519, DOM 6,914 nodes against 3,825, heap 11.12 MB against 7.38, 30 commits against 16. The hit list stays whole (a hit row opens as a card of values, and a list of hits is read from the top, not jumped through).

Main against the branch (median of 5; a third run of the same method after the filter box was added; main is the same build in both):

| Case | Metric | main | branch |
|---|---|---|---|
| probes500 | Script ms | 432 | 359 |
| probes500 | Task ms | 1,334 | 888 |
| probes500 | DOM nodes | 6,914 | 804 |
| probes500 | Rows in DOM | 500 | 43 |
| probes500 | Heap MB after GC | 11.10 | 7.02 |
| probes500 | React commits | 31 | 42 |
| probes500 | TBT ms / longest task ms | 74 / 124 | 75 / 125 |
| probes10 | Script ms / DOM nodes / commits | 206 / 381 / 11 | 207 / 387 / 10 |
| hits500 | Script ms / DOM nodes / commits | 234 / 3,825 / 16 | 228 / 3,825 / 16 |

The 10-row list has 6 more DOM nodes than main: the filter box. Earlier runs (before the focus fix below, and before the box), read the same way: script 448 / 350, task 1,394 / 897, heap 11.05 / 6.95. The two runs differ by about 20 ms of script on the same main build, which is the noise to read these by.

What got worse, plainly: React commits rise from 31 to 42 on the 500-row list, because the window moves with the scroll and the rows' mean height is measured after the first draw. Total blocking time and the longest task do not move: the load's long tasks are the first parse and render, not the rows, and the test clicks "Load more" until all 500 rows are in. The gain is in script time, task time, memory and DOM size, and it grows with the list. A 10-row list is unchanged within noise (script 206 against 207 ms). The browser's find in page now sees only the drawn rows; the filter box below searches all of them.

What was folded. The file page already drew a long file as a window (`views/code-file.tsx`). Its scroll watching, `scrollerOf` and the band arithmetic now live in `row-window.ts` (`useBand`, `scrollerOf`), and `code-file.tsx` and the probe table both use them; `bandOf` in `file-windows.ts` takes the band and step as arguments, with the file page's values as the defaults, so the file page draws the same rows as before. One difference: `scrollerOf` now skips an ancestor that has the overflow style but no overflow (a box that only scrolls sideways grows with its rows), and falls back to the page's own scroll.

Keyboard. The probe rows are one tab stop (the highlighted row, a roving `tabindex`). Up and Down move one row, Page Up and Page Down about a screen less one row, Home and End the first and last row; the ends do not wrap. Enter and Space open or close the row's hits. The highlighted row is always drawn, so a key that moves it can focus it. Checked in a browser on the built branch with 500 probes: End focuses row 500 (`aria-rowindex` 501), Page Up lands on row 486, Home on row 1, three Downs on row 4, and Enter opens the row's hits. Before the fix, focus was lost whenever the window moved, because the drawn rows were wrapped in a run-keyed element that remounted them; the rows are now one flat list keyed by probe id.

Screen readers. A windowed table says `aria-rowcount` (501: 500 probes and the header row) and each drawn row its `aria-rowindex` (2 to 501), so a reader says "row 400 of 501" and does not take the drawn rows for the whole list. A table of 60 rows or fewer carries neither, being whole. The spacers are `aria-hidden`.

Find in page and the filter box. The browser's Ctrl/Cmd-F still finds text only in the drawn rows (about 43 of 500); that is how a window works, and the box is the way to search all of them. The probe list now has a text box, "Filter probes", beside the state and service filters. It keeps a probe whose row text has what was typed in it, any case, as a substring: its state (as the pill says it, "Waiting for approval", and as sent, "pending"), `file:line` (the text the row shows), service, build, a log line's message, and the requester and approver. One field is a line, so a match cannot straddle two fields. It runs on the whole loaded list (`probesMatching` in `debug.ts`) before the window is cut, so every match is reachable. It says "12 of 500" while a query is typed (an `aria-live` region), and says "No probe has ... in its row. Escape clears the box." when none match. Escape clears the box. The lit row clamps to the filtered rows, so Up, Down, Page Up, Page Down, Home and End work over what the box left, and `aria-rowcount` follows the filtered list. It filters the rows loaded (the page reads 500 at a time by "Load more"); it does not ask the gateway. Reuse: there was no client-side row filter to reuse for this. `SearchBox` in `debugger.tsx` writes a debounced `q` into the address for tabs whose server takes `q` (probes' does not); `groupMatches` (goroutines) and `matchesQuery` (settings) are the same lowercase-substring idea over their own row types, so the new helper follows `groupMatches`'s shape beside `probeOrder` and does not add a second matcher module. Checked in a browser on the built branch with 500 probes: a probe at row 480 is found by its file name ("1 of 500", drawn, 1 row), "live" gives "250 of 500" with `aria-rowcount` 251, End then Up then Home then Down move over the 250, a query with no match shows the note, and Escape in the box restores all 500 (`aria-rowcount` 501).

Not proven: a real phone, a screen reader's speech (the attributes are checked, not what a reader says), a list of 5,000 probes, the public demo.

Tests: `test/probe-window.test.ts` (the filter: the fields matched, case, an empty or blank query is all, the count, a match far down the list, no match across a field's edge; the window of 500 rows, the lit and open rows far from the screen, whole lists carrying no counts, `aria-rowcount` and `aria-rowindex`, the keys reaching row 500). Node cannot load `.tsx`, so the arithmetic is in `row-window.ts` and the test imports it; the rendered table is checked in the browser as above.


## Follow-up 2026-12-12: the hit list windowed too (PR 9)

The PR 8 section left the hit list whole: its rows were not the heavier page. They still cost, and a probe that kept 500 hits draws 500 rows. The probe's hit table (`HitTable` in `views/debugger.tsx`) now draws a window of its rows by the same rules as the probe list: more than 60 hits are drawn as the rows on the screen, 10 more each side, the highlighted row and the picked hit, with a spacer of the rows' height for the rest; 60 or fewer are drawn whole, as before. The look and the actions are unchanged: a row picks its hit, the trace id is a link, the shown values and watch answers are the same cells.

Measured the same way as PR 8 (390x844, 4x CPU, Fast 3G, median of 5, a capped local gateway with the answers faked in the browser; never the public demo). "main" is the build of main used for PR 8; "#1605" is the probe-list branch this one is built on (now merged):

| Case | Metric | main | #1605 | this branch |
|---|---|---|---|---|
| hits500 | Script ms | 234 | 223 | 211 |
| hits500 | Task ms | 431 | 413 | 360 |
| hits500 | DOM nodes | 3,825 | 3,825 | 411 |
| hits500 | Rows in DOM | 500 | 500 | 12 |
| hits500 | Heap MB after GC | 7.01 | 7.02 | 5.15 |
| hits500 | React commits | 15 | 15 | 15 |
| hits500 | TBT ms / longest task ms | 74 / 124 | 71 / 121 | 71 / 121 |
| hits10 | Script ms / DOM nodes / commits | 193 / 395 / 15 | 192 / 395 / 14 | 198 / 402 / 16 |
| probes500 | Script ms | 430 | 334 | 355 |
| probes500 | Task ms | 1,295 | 837 | 887 |
| probes500 | DOM nodes / heap MB / commits | 6,914 / 10.77 / 31 | 804 / 6.71 / 41 | 804 / 6.71 / 43 |
| probes10 | Script ms / DOM nodes / commits | 200 / 381 / 11 | 206 / 387 / 9 | 201 / 387 / 10 |

What got worse, plainly. The 10-hit list has 7 more DOM nodes than main (the filter box is drawn when a probe has two hits or more) and about 5 ms more script, inside the run to run noise (the two other builds differ by as much on the same page). On probes500 this branch reads 21 ms more script and 50 ms more task than #1605, and 2 more commits, though the probe list's code did not change in behaviour (it now shares the window hook): a second run after #1605 merged (probes500, median of 5, merged main against this branch) read 375 against 361 ms script, 926 against 914 ms task and 41 commits on both, so the difference was run to run spread. The gain on the hit page is memory and DOM size (DOM 3,825 to 411, heap 7.01 to 5.15 MB, task 431 to 360 ms); total blocking time and the longest task do not move, since the load's long tasks are the first parse and render, not the rows. A page with 10 hits is unchanged within noise.

Keyboard. As on the probe list: the hit rows are one tab stop (the highlighted row, a roving `tabindex`), Up and Down move one row, Page Up and Page Down about a screen less one, Home and End the first and last; the ends do not wrap; Enter and Space pick the hit. The highlighted row is always drawn, so a key can focus it. A table of 60 rows or fewer has no tab stops of its own, as before. Checked in a browser on the built branch with 500 hits: End focuses the last of the matching rows, Up and Page Up step back, Home then Down lands on the second row, Enter on it picks that hit (`?hit=41`).

Screen reader. A windowed hit table says `aria-rowcount` (501: 500 hits and the header) and each drawn row its `aria-rowindex`; the spacers are `aria-hidden`; the picked hit is `aria-selected`. A short table carries none of these, being whole.

Find in page and the box. Ctrl/Cmd-F finds only the drawn rows (about a dozen of 500 here). The box above the table, "Filter hits", is the way to search all of them: it keeps a hit whose row text has what was typed, any case, as a substring: the hit's number, its time, its trace id, the values in the columns shown (name and value) or the log line of a logpoint, and the answers of the watches shown. One field a line, so a match cannot cross a field's edge. It filters the whole list before the window is cut, says "110 of 500" in an `aria-live` region while a query is typed, shows "No hit has ... in its row. Escape clears the box." when none match, and Escape clears it. A row keeps its own hit number while filtered, so Enter picks the right hit. Checked in a browser with 500 hits: a hit at row 480 ("zebra-unique") is found and drawn ("1 of 500"), "item-4" gives "110 of 500" with `aria-rowcount` 111, and Escape restores all 500.

What was folded. The probe and hit filters share one matcher, `rowsMatching` in `debug.ts` (`probesMatching` and `hitsMatching` are made of it) and one input, `FilterBox` in `debugger.tsx`; the probe and hit tables share one windowing hook, `useRowList` in `row-window.ts` (the band, the lit row, focus after a key, the mean row height, the keys) and one spacer row, `Gap`. `SearchBox` was not folded in: it writes a debounced `q` into the address for tabs whose server takes it, and a hit list has no such server filter. No other duplicate was found.

Not proven: a real phone, a screen reader's speech, a probe with 5,000 hits, the public demo. Hit rows that wrap (a long log line) are measured by their mean height, so the scroll bar can shift a little as rows are drawn.

Tests: `test/probe-window.test.ts` (the hit filter: the fields matched, case, shown columns only, a row keeping its place, a blank query, a match far down; `rowsMatching`).
## Follow-up 2026-12-12: the city memo (PR 10)

The "Memoize `order` in `city.tsx` and the building layer" row (finding 8), which the study had not measured. Measured now on main first: the cost is real. On a lake of 1,200 files the City draws 1,200 buildings (5,414 DOM nodes at load). Every pan move, wheel step and pointer enter re-rendered the whole board: the sort of all buildings, and three SVG polygons per building, though only the viewBox or one tooltip had changed.

What changed (`views/city.tsx`, and `city-draw.ts` for the geometry). Each building is a memoized `Tower` component. The back-to-front order (`depthOrder`), each building's tone and the set of dimmed buildings are `useMemo` values keyed on what changes them. The hover, pick and open callbacks are stable (`useCallback`, with refs for the board element and the route), so a frame gives every `Tower` the same props except the one or two whose tone changed. The projection (`turnXY`, `project`, `ISO`) moved to `city-draw.ts` as pure functions, so the view and the test share them. No new library. The 2D outline width is passed as `undefined` in 3D, so a zoom leaves 3D towers alone.

Method. Same as PRs 7 and 8: the built app served statically in front of a capped local `ahto serve` (GOMEMLIMIT=2GiB, its own data dir, a 1,200-file repository), Chrome 390x844, 4x CPU, Fast 3G, median of 5, main and branch alternated, never the public demo. Pan is 40 pointer moves with the button down, hover is 40 pointer enters, zoom is wheel steps, select is 10 clicks. Columns are CDP ScriptDuration and task duration over the interaction, React commits over the interaction, and, over the whole run, TBT and the longest task; heap is after a forced GC.

| Interaction | Metric | main | branch |
|---|---|---|---|
| pan (40 moves) | Script ms / task ms | 1,114 / 1,585 | 359 / 789 |
| pan | React commits | 42 | 42 |
| pan | TBT ms / longest task ms (whole run) | 138 / 122 | 146 / 134 |
| pan | Heap MB after GC | 11.90 | 10.52 |
| hover (40 enters) | Script ms / task ms | 1,078 / 1,453 | 343 / 682 |
| hover | React commits | 40 | 40 |
| hover | TBT / longest task | 139 / 122 | 119 / 119 |
| hover | Heap MB | 11.95 | 10.64 |
| zoom | Script ms / task ms | 811 / 1,217 | 252 / 642 |
| zoom | React commits | 31 | 31 |
| zoom | TBT / longest task | 151 / 134 | 115 / 125 |
| zoom | Heap MB | 11.95 | 10.50 |
| select (10 clicks) | Script ms / task ms | 262 / 407 | 103 / 242 |
| select | React commits | 27 | 27 |
| select | TBT / longest task | 126 / 119 | 107 / 116 |
| select | Heap MB | 11.90 | 10.56 |
| load | Script ms (whole run) / TBT / heap MB | 386 / 146 / 11.54 | 355 / 141 / 10.18 |
| Home (no change expected) | Script ms / commits / DOM / heap MB | 2 / 2 / 295 / 5.48 | 7 / 2 / 295 / 5.49 |

In plain words: the time a drag, a hover run or a zoom spends in script falls to about a third (pan 1,114 to 359 ms, hover 1,078 to 343, zoom 811 to 252) and task time to about half. The commit counts do not fall: the City component still renders once per event (it owns the view and the tooltip); what stopped is the 1,200 buildings under it re-rendering. The memo is therefore proven by script time and by the unchanged screenshots, not by fewer commits.

What got worse, plainly: nothing measurable is clearly worse. Pan's TBT and longest task read 8 and 12 ms higher on the branch (138 to 146, 122 to 134), inside the spread between runs (the same main build varies by about 15 ms); the load's longest task (128 to 136) is the same noise. Home's script reads 5 ms higher (2 to 7 ms, no City code runs there). The branch carries a little more code (`city-draw.ts`, the memos), and it holds the memo below.

What the memo holds and when it drops. `order`: one array of references to the buildings (N pointers, sorted). `tones`: a Map of N path to color strings, an estimated 100 KB or less at 1,200 buildings, not measured on its own (the path strings are the ones the buildings already hold; the color text is short). `dimmed`: a Set of at most N paths, empty with no search or owner filter. Each `Tower` fiber keeps its last props (N small objects, the same references). All of it grows linearly with the buildings; the heap after GC on the branch is lower by about 1.4 MB at 1,200 buildings (11.90 to 10.52), because a frame no longer allocates and discards 1,200 trees of elements. `order` is rebuilt when the city or the turn changes; `tones` when the city, the palette, the owner coloring, the last-range or the per-file stats change; `dimmed` when the city, the search text, the owner filter or the per-file stats change. All are dropped when the City view unmounts.

Same pictures. Screenshots of main and the branch (`func.mjs`) were taken for a hover, a select, a search that dims ("pkg1/"), a rotate and the 2D view; the PNG files are byte-identical.

Tests: `test/city-draw.test.ts` (turn by 0 to 4 quarters, the 3D and 2D projection, the depth order, and that the input is not changed). The `Tower` memo is a `React.memo` and is proven by the measured script time and the identical screenshots.

Not measured: a repository above 1,200 files (the layout caps there), a real phone, the public demo.

## Follow-up 2026-12-13: pan and hover once per frame (PR 11)

The City component still rendered once per pointer event after PR 10: a drag of 40 moves was 42 React commits and 40 hover enters were 40 commits, because the component owns the view and the tooltip. Now a pointer move (the pan) and a hover enter or leave only note the latest value, and it is applied once per animation frame. A pointer up, a click, a reset and a tab change apply at once, and a waiting hover is dropped first. The helper is `perFrame` and the `useFrame` hook in `ui/app/src/frame.ts` (the clock is a parameter, so `test/frame.test.ts` runs it by hand; with no clock it uses `requestAnimationFrame`, and a 16 ms timer where that does not exist).

Folded (unification, 2026-12-13). Existing frame code was searched first: `lake-data.ts` (`LakeLoad.set`, PR 4), `api.ts` (`useStream`, the streaming reads), `row-window.ts` and `query.tsx` each hand-rolled "one rAF, latest wins". All four now use `perFrame`, so there is one implementation. The 16 ms timer fallback is in `perFrame` for the callers that ran where there is no `requestAnimationFrame`.

Setup as in PR 10: a capped local gateway with a 1,200-file repository, the built app served statically, 390x844, 4x CPU, Fast 3G for the load only, median of 5 runs, base is the PR 10 branch (`ui-city-memo`), never the public demo. Two ways of pressing the pointer, because they answer different questions:

- `pan`, `hover`: a real mouse through the browser's input path, one event per move with 16 ms (pan) or 30 ms (hover) between them, as in PR 10. A frame is 16 ms, so there is at most one event per frame and nothing to coalesce.
- `pan4`, `hover4`: four pointer events per frame, each in its own task (as a fast mouse or a high-rate pointer sends them), 40 frames, so 160 events. The pointer events are dispatched inside the page; for `hover4` they are a `pointerout` from one building into the next, which is how React derives an enter.

Numbers below are the final run (`m3`, 5 runs each, after the folding and the select fix), the median per metric.

| Scenario | Metric | base (PR 10) | this branch |
|---|---|---|---|
| pan4 (160 moves, 4 per frame) | React commits | 142 | 45 |
| pan4 | Script ms / task ms | 869 / 1,554 | 335 / 699 |
| pan4 | TBT / longest task ms (whole run) | 107 / 122 | 111 / 121 |
| pan4 | Heap MB after GC | 10.51 | 10.48 |
| hover4 (160 enters, 4 per frame) | React commits | 137 | 43 |
| hover4 | Script ms / task ms | 876 / 1,413 | 342 / 611 |
| hover4 | TBT / longest task ms (whole run) | 98 / 117 | 105 / 119 |
| hover4 | Heap MB after GC | 10.79 | 10.61 |
| pan (40 moves, 1 per frame) | React commits | 42 | 42 |
| pan | Script ms / task ms | 358 / 794 | 342 / 762 |
| pan | TBT / longest task ms | 152 / 146 | 155 / 140 |
| pan | Heap MB | 10.53 | 10.53 |
| hover (40 enters, 1 per frame) | React commits | 40 | 40 |
| hover | Script ms / task ms | 355 / 717 | 344 / 694 |
| hover | TBT / longest task ms | 144 / 124 | 141 / 129 |
| hover | Heap MB | 10.64 | 10.63 |
| zoom (30 wheel events) | React commits | 31 | 31 |
| zoom | Script ms / task ms | 242 / 602 | 246 / 631 |
| zoom | TBT / longest task ms | 115 / 122 | 108 / 122 |
| zoom | Heap MB | 10.50 | 10.51 |
| select (10 clicks) | React commits | 27 | 27 |
| select | Script ms / task ms | 108 / 249 | 116 / 273 |
| select | TBT / longest task ms | 134 / 130 | 130 / 130 |
| select | Heap MB | 10.56 | 10.58 |
| Home | Script ms / task ms / commits | 11 / 17 / 1 | 1 / 8 / 1 |
| Home | TBT / longest task ms / DOM / heap MB | 82 / 132 / 295 / 5.39 | 73 / 123 / 295 / 5.38 |

In plain words: with more than one pointer event per frame the City commits about once per frame instead of once per event (pan 142 to 45, hover 137 to 43) and the script time falls to about 40 percent (pan 869 to 335 ms, hover 876 to 342 ms). With the 1 event per frame that the PR 10 scenarios send, nothing changes (42 and 40 commits), because there is nothing to merge; the drop shows only where a pointer sends faster than the screen draws, which a mouse, a trackpad and a pen on a 120 Hz or faster screen do. The commits are one per frame plus a few more (45 and 43 for 40 frames); what those extra ones are was not traced.

The select cost, found and fixed. The first version of this change read 110 to 170 ms of script for 10 clicks. Cause: a click rendered the City twice, once for the pick and once for the hover still waiting for its frame (base batched them: 9 City renders for 10 clicks against 18 on the branch; the Tower memo was fine at 18 renders on both). Fix: `choosePath` flushes the waiting hover first, so the pick and the hover are one batch (9 renders again). After it select reads 108 to 116 ms, with 27 commits on both in every run.

What is still worse, plainly. Select reads 8 ms more script and 24 ms more task (108 to 116, 249 to 273), inside the spread of the runs. The whole-run TBT of `pan4` and `hover4` reads 4 and 7 ms higher (107 to 111, 98 to 105) and the longest task is 1 and 2 ms apart; also inside the spread (about 15 ms, PR 10). Zoom task time reads 29 ms higher (602 to 631), not coalesced by this change and inside the spread. Pan and hover at one event per frame are 11 to 16 ms lower on the branch, which is also noise. Home had read one more commit and 5 ms more script in the earlier run; the final runs read 1 commit on both and equal heap, so that was noise (no City code runs on Home).

Same pictures. `func.mjs` took screenshots of base and branch for a hover, a select, a search that dims ("pkg1/"), a rotate and the 2D view after the folding and the select fix; the PNG files are byte-identical.

Authors count (fix 5, a correction): see the fix table; it was built in PR 3 with `limit` and `total` the gateway already has. On the tiny local lake (one repository, one author) Home asks `ListAuthors` twice for that repository, `limit=8` and the active count with `limit=1`, and each answer is 187 bytes; the saving against asking for every author is in the PR 3 section (209 KB of Home API on the demo lake).

Tests: `ui/app` `node --test test/*.test.ts`: 849 tests, 849 pass, 0 fail (848 before, plus one for the 16 ms timer fallback). `test/frame.test.ts` covers: a burst applies once with the last value on the next frame; `flush` applies at once and leaves nothing for the frame; `cancel` drops it; a leave after an enter wins; the timer fallback. `tsc --noEmit` and `pnpm build` are clean. The City wiring is proven by the commit counts above and the identical screenshots.

Not measured: a real mouse or touch device (the faster rates are sent from the page), a real phone, a repository above 1,200 files, the public demo.

## Follow-up 2026-12-13: the query editor parses once per frame (PR 14)

Found (M12, django, 390x844, 4x CPU, Fast 3G): typing in the query editor cost about a second of script and 81 React commits per burst, because `typed` ran `parseSql` and `setDesign` on every keystroke, and each one re-rendered the whole Query page.

Changed: the editor's own text still updates at once (it is CodeMirror's document). The page hears of the text through the `perFrame`/`useFrame` helper from `frame.ts`, so the parse and the re-render happen at most once per frame, and the latest text wins. Run, the Run button and leaving the editor flush at once, so they always read the current text. `frame.ts` also lets go of the last value after it is applied or cancelled (City's hover frame held one detached SVG element until the next push).

Measured on the built app, the same profile, median of 5 runs, one loop with base and branch interleaved (25 runs each):

| scenario | script ms base / branch | task ms | commits | heap MB |
|--|--|--|--|--|
| query/type (30 ms per key) | 1052 / 527 | 2212 / 1697 | 81 / 20 | 32.1 / 25.2 |
| query/burst (no delay between keys) | 1025 / 337 | 2130 / 1111 | 80 / 5 | 29.8 / 24.3 |
| query/run | 526 / 306 | 1396 / 1158 | 36 / 13 | 21.0 / 23.6 |
| home/scroll (no-change check) | 83 / 77 | 284 / 266 | 14 / 14 | 10.3 / 9.3 |
| city/pan (no-change check) | 377 / 370 | 1092 / 1079 | 58 / 58 | 23.9 / 22.2 |

Total blocking time and the longest task were 0 on both sides for the query scenarios.

In plain words: at 4x CPU a frame takes longer than 30 ms, so even a steady typist has several keys share one frame, and the page parses once for them. Script time and commits roughly halve for typing and drop by two thirds or more for a burst.

What got worse: the heap after query/run is 2.6 MB higher (23.6 against 21.0 MB). Between a key and the builder catching up there is up to one frame in which the builder and the answer show the text before it. Not measured: a fast phone with no CPU throttle, where a frame is 16 ms and fewer keys share one.

A bug found and fixed before any push: in a burst, the editor's value-sync effect set the document back to the lagging `sql` prop, which scrambled the text. It now reads the latest text (`text.current`). Screenshots after a fixed query, base against branch, are visually identical.

Void: an earlier reading ("no gain when typing", 81 commits on both sides) came from a build that still had that bug and from runs where two measure loops overlapped. A timer clock (a 100 ms trailing timer) was tried in code but not measured, so it is not shipped.

## Follow-up 2026-12-13: the people and history lists windowed, the folder listing not (PR D)

Asked: draw the long lists the way the probe and hit lists are (`useRowList`, `useBand`, `FilterBox` from `row-window.ts`): the people table, the history list and the folder listing. Found (django, 3,209 people, 390x844, 4x CPU, Fast 3G): each list at its end held 5,174 to 6,116 DOM nodes.

Changed: `row-list.tsx` now holds `FilterBox`, `Gap` and `ListGap`, folded out of `debugger.tsx` where the probe table carried its own copies; `row-window.ts` takes any scrolling element. The history list uses `useRowList` (the people table did in rounds 1 and 2; see round 3); the people table has a filter box (the first 300 matches are listed, as before). The query editor's `latest` prop is now a stable callback, so its sync effect no longer runs on every render (`test/lists-window.test.ts`).

Round 1 (band of 10 rows each side, step 5) cut the nodes but lost on CPU: in a fling of 600 px per step the band left its drawn rows on every step, so React committed 22 to 116 times against 2 to 17. Cause: the band was recomputed on every scroll frame and the overscan (10 rows, about 400 px) was less than one step. Fix in `useBand`: the band is held while the viewport stays inside it (no state change, no render), and when it leaves, the new band is a screen of rows each side (never under the old 10). Row keys are the commits' and people's own, so React reuses rows.

Round 2, one loop, base and branch interleaved, median of 5. Fling: 30 steps of 600 px (people, tree) or 40 steps of 800 px (commits). Slow: 30 steps of 120 px, 100 ms apart, which reads like a person.

| list, scenario | DOM nodes base / branch | script ms | task ms | React commits | heap MB |
|--|--|--|--|--|--|
| people, fling | 5610 / 2577 | 99 / 167 | 874 / 981 | 3 / 12 | 20.7 / 15.3 |
| people, slow | 5610 / 2644 | 103 / 112 | 838 / 783 | 3 / 8 | 13.5 / 22.3 |
| tree (tests/), fling | 6116 / 3729 | 11 / 82 | 664 / 801 | 3 / 15 | 14.2 / 16.3 |
| tree (tests/), slow | 6116 / 3923 | 11 / 27 | 565 / 600 | 2 / 5 | 14.6 / 19.2 |
| commits, fling | 5174 / 1842 | 431 / 474 | 1303 / 1420 | 16 / 63 | 18.2 / 10.5 |
| commits, slow | 5174 / 1993 | 438 / 333 | 1247 / 981 | 16 / 24 | 18.3 / 14.0 |

Decision. The folder listing loses on script and task in both scenarios (its rows cost 11 ms on base), so it is drawn whole again; the window code is removed from `views/code.tsx`. The history list wins the slow scroll clearly (script -24 percent, task -21 percent, nodes -62 percent, heap -4 MB) and costs +10 percent script and +9 percent task in the fling. The people table ties the slow scroll on script (112 against 103 ms, within run noise) and is 7 percent better on task, with 53 percent fewer nodes; in the fling it costs 68 ms more script and 107 ms more task. Both stay windowed because a person scrolls the slow way and the node count is the lasting gain; the fling cost remains and is stated in the PR.

Found and fixed: a blank row with a span of 4 columns in the people table added a phantom column on a phone, which halved the Person column; the span is now 3.

Round 3 (supersedes the people decision above). Cause found with a CPU profile of the people fling (sampling at 200 us, 4x CPU): on base the scroll costs 3 ms of script; on the round 2 branch it cost 100 ms, of which `getBoundingClientRect` was 55 ms self time. `useRowList`'s measuring effect read the height of every drawn row after every render, a forced layout per render. Fix in `useRowList`: a row's height is read once, when its row first enters the band (a cache by row index, cleared when the list's length or the window's width changes), and the effect runs when the band moves, not on every render; nothing reads layout in the scroll handler. After the fix `getBoundingClientRect` is 10 ms in the same profile; what remains is React and the browser's layout and style for the rows the scroll creates (layout 72 ms and style 32 ms against 0 on base, where all 300 rows were drawn at load).

Heap. The round 2 slow-scroll heap (13.5 against 22.3 MB) was not retained memory. `Performance.getMetrics` `JSHeapUsedSize` counts garbage not yet collected, and a windowed list allocates more short-lived row objects as it moves. After a forced GC (`HeapProfiler.collectGarbage`, now taken in `measure.mjs` as `heapGC`) the branch holds less than base: people slow 12.0 base against 10.1 branch, three runs before the final loop 12, 11.5, 12 against 10.1, 10, 10. No heap snapshot diff was needed to name an owner: nothing grows. Heap in the table below is the one after GC.

One loop, five runs each, base and branch interleaved, 390x844, 4x CPU, Fast 3G for the load, django for people and commits, a faked 500-probe answer for the Debugger lists (as in PR 8 and PR 9). Median. Each cell is base / branch. The people rows describe the window variant that was dropped: what ships draws the people table whole, as main does (main already slices people to 300 rows), so its numbers are main's.

| list, scenario | DOM nodes | script ms | task ms | React commits | heap MB after GC |
|--|--|--|--|--|--|
| people, fling (dropped window variant) | 5610 / 2578 | 96 / 152 | 858 / 926 | 3 / 12 | 11.8 / 10.0 |
| people, slow (dropped window variant) | 5610 / 2645 | 92 / 103 | 803 / 730 | 3 / 9 | 12.0 / 10.1 |
| commits, fling | 5174 / 1843 | 426 / 401 | 1283 / 1248 | 16 / 45 | 11.1 / 8.4 |
| commits, slow | 5174 / 1994 | 447 / 318 | 1254 / 979 | 16 / 25 | 11.0 / 8.5 |
| probe list (500), fling | 804 / 939 | 343 / 250 | 1343 / 1038 | 101 / 46 | 7.0 / 7.1 |
| probe list (500), slow | 804 / 939 | 235 / 173 | 963 / 744 | 68 / 34 | 7.1 / 7.1 |
| hit list (500), fling | 586 / 657 | 115 / 77 | 364 / 266 | 35 / 15 | 5.8 / 5.9 |
| hit list (500), slow | 665 / 841 | 83 / 19 | 245 / 90 | 31 / 3 | 5.8 / 5.8 |

Decision. Kept only where it wins or ties on script, task and heap: the history list (wins everywhere, nodes -64 and -61 percent), and the probe and hit lists, which the shared `useBand` change also reaches: script and task fall (the held band halves the React commits), heap ties, and the drawn nodes rise by 17 percent (probes) and 11 to 26 percent (hits) because the band is now a screen of rows each side, not 10 rows. The people table loses the fling on script (152 against 96 ms) and task (926 against 858 ms) even with the fix: the window moves the cost of drawing 300 rows from load to the scroll, and a fling touches them all. Its window is dropped (all rows drawn, as on main) and the filter box stays: it is the feature, and it works over the whole list. `useRowList` stays for the history, probe and hit lists; no parameter was needed to keep the old tuning for the probe and hit lists, since they did not regress on time.

Screenshots at the top of the people, history, probe and hit lists, base against branch, are byte-identical (390x844).

Not measured: a fast phone with no throttle, touch scrolling.

Round 4 (review of the head 075e0b88). Changed, none of it on the scroll path, so no new measurement: the band, the cache and the draw are as measured in round 3.

- Resize. `useBand`'s measure returned early while the viewport stayed inside the held band, and `useRowList`'s effect ran only when the band moved, so a narrower window (rows wrap, every height changes) never cleared the height cache. The resize handler now drops the held band, and the hook keeps the width in a state (once a frame) that is a dependency of the measuring effect. The cache and hold logic are pure functions now (`holdsBand`, `newHeights`, `syncHeights`, `noteHeight`, `meanHeight`), tested in `test/lists-window.test.ts`: held inside the band, drawn anew on leaving, cleared on a change of length or width.
- Heights are kept by row key (`data-k`, the commit id in the history; the index elsewhere), and an entry noted again with a height more than 1 px different replaces the old one. A row is still read only when it first enters, so a late change (a font that loads, a wrap) is corrected at the next resize or length change, not at once.
- History. The list has the filter box (past 60 commits: subject, author or id, over every loaded commit), rows carry `aria-setsize` and `aria-posinset` when rows are left out, and a row that takes focus stays drawn when the band moves away (the focused row is the lit row). The browser's find in page still sees only the drawn commits; the box is the way to search all.
- The filter. It follows once a frame (`useTyped` in `row-list.tsx`: the box shows each key at once, the list of up to 3,209 rows refilters once per frame), and the one matcher (`rowsMatching`) compares by `nameKey`, as the people merge does: "jose" finds "José". The probe and hit lists use the same hook and matcher.
- The proof table above: the people rows are the dropped variant; the shipped people table is main's.
- Not done: a builder change in `query.tsx` that sets the text to what the page already holds while the editor holds other, not yet heard text writes the same `value`, so the editor's sync effect does not run. It needs a key frame between two builder changes; noted, not tested.

## Follow-up 2026-12-13: people with a limit (PR 13), not built

Asked: pass a limit to `usePeople` where only the top N and the totals are shown, so the 586 KB of authors on go stop gating the board (M12). Found: there is no such place. Every caller shows a count of merged people, and `mergePeople` runs in the browser over the whole list.

Callers of `usePeople` (lenses.tsx at fc775583) and what each needs:

| Caller | Shows | Needs |
|--|--|--|
| Overview KPI (`ppl`) | the number of people, and the table's "N people" | the merged count, every person |
| Overview delta (`pCur`, `pPrev`) | only the two merged counts, as a change | the merged count for two windows |
| Overview People table | the first PEOPLE_ROWS rows | the merged top rows and the merged count |
| OverviewSide (inspector, shown beside the City) | six people, and "N in all" | the merged count, so every person |
| People (`max` 8, the City's file panel uses 4) | the top `max` and "and N more" | the merged count |

Measured with the answer of each repository (the server's `total` against the people left after `mergePeople`, and the first six commit counts of the full list against the first six of a call with `limit` 6):

| repo | rows = total | merged | top 6 full | top 6 with limit |
|--|--|--|--|--|
| flask | 872 | 835 | 977, 827, 133, 88, 62, 60 | 975, 827, 133, 88, 62, 60 |
| redis | 999 | 927 | 5831, 564, 496, 359, 210, 207 | 5831, 557, 496, 359, 206, 184 |
| django | 3,498 | 3,209 | 3453, 2776, 1872, 1730, 1702, 1699 | 3446, 2776, 1872, 1730, 1702, 1698 |
| go | 3,016 | 2,825 | 7529, 4663, 2993, 2881, 2422, 2166 | 7527, 4612, 2993, 2881, 2403, 2065 |

In plain words: a limit would show go as 3,016 people where the page shows 2,825 now, and some top commit counts would be lower, because a person who committed under two names or addresses is two rows on the server and one after the merge, and the second row falls outside the limit. That changes what a person sees, so the change was not made. `readPeople` (Home) already lives with this: it shows the server's total and unmerged rows, and merges across repositories only.

What would make it safe: the server merging (one person per email and name, the same rule as `mergePeople`) and answering the merged total, so the top N and the count are right in one small call; PR 1625 (`active` beside `total`) is the neighbouring change on the same call. Until then the Overview and its inspector keep the full list. Nothing was built or measured here; no code changed.

## Follow-up 2026-12-13: the Overview's tabs (PR 12, item C)

Asked: a click on an Overview tab re-renders only the tab shown; people read once. Measured on the built app (390 x 844, 4x CPU throttle, Fast 3G, django lake, five clicks Activity, Hot spots, People, Security, Overview).

Found. `Overview` (views/lenses.tsx) rebuilt every tab's subtree on every render: the `trends` element, `Areas`, `HotSpots`, the Activity grid, the People table and the Security summary were fresh JSX each render, and the numbers they read (`lines`, `size`, `inScope`, `total`, `mine`, `mineIn(scoped)`, `folders`) were worked out again each time, over all files and all commits. A tab click re-renders `Overview` (the address changes), so each click did all of it. `usePeople` is called three times (the scope's window and the two comparison windows); the three addresses differ, so three reads are needed, and the network answer is already kept by address (`plain`). What repeated was the merge: `mergePeople(peopleFrom(answer))` over 3,209 authors, once per hook instance, and again in the inspector (`OverviewSide`) and the search for the same answer.

Built. Each tab's element is a `useMemo` over its own data, never over `tab`, with the actions it calls (`pickMonth`, `pickYear`, the "all files" link) held in a ref behind stable callbacks. The derived numbers are memoized. `mergedAuthors(answer)` (lake-data.ts) merges once per kept answer (a `WeakMap`); `usePeople` and the search use it. A tab not shown is unmounted, as before.

Tried and dropped: React's `Activity` to keep each visited tab mounted and hidden. Median of 5, base / Activity / memo only:

| scenario | script ms | TBT ms | React commits | task ms | heap after GC MB | DOM nodes |
|--|--|--|--|--|--|--|
| 5 tab clicks | 657 / 719 / 445 | 188 / 62 / 48 | 32 / 34 / 33 | 1448 / 1510 / 1229 | 10.4 / 15.4 / 10.2 | 1897 / 9966 / 1897 |
| 10 clicks (each tab twice) | 1503 / 1003 / 933 | 641 / 57 / 165 | 58 / 66 / 61 | 2728 / 2140 / 2022 | 10.6 / 15.3 / 10.3 | 1897 / 9966 / 1897 |

The shipped build against main, one clean interleaved loop, median of 5:

| scenario | script ms | TBT ms | React commits | task ms | heap after GC MB | DOM nodes |
|--|--|--|--|--|--|--|
| 5 tab clicks | 627 -> 445 | 169 -> 55 | 32 -> 33 | 1401 -> 1241 | 10.4 -> 10.0 | 1897 -> 1897 |
| 10 clicks | 1444 -> 894 | 553 -> 147 | 60 -> 61 | 2573 -> 1952 | 10.6 -> 10.3 | 1897 -> 1897 |
| cold load of the Overview (script, TBT, commits, task) | 245 -> 250 | 116 -> 125 | 22 -> 22 | 444 -> 459 | 10.1 -> 10.6 | 1753 -> 1753 |

The cold load is the same within the run's noise. The CPU profile of the five clicks names what fell: the Overview's own render (`$` in the lenses chunk) went from 91 ms self to 29 ms (one profile of five clicks each; minified React names differ between builds, so the reconciler's rows are not compared one by one, and its main render function stays near 140 ms) because the tab shown is still mounted each click. The commit count did not fall (32 -> 33): a click still commits a few times (the address, the hash listener, the tab's own loads). Screenshots of every tab at 390 and 1280 px, direct and after clicking through all tabs, are byte-identical in 28 of 30 pairs; the two People shots at 390 px differ in 1 and 57 edge pixels (at most 20 of 255 levels, same size).

Keeping tabs mounted did not beat memoizing on script or task time even on a revisit, and it drew five times the nodes and 5 MB more heap, so it was dropped. Row-window.ts: `useRowList`'s effect returned early for a seen key before `noteHeight`, so `noteHeight`'s replace (a height that changed by over 1 px) never ran for a seen row. It now reads the rows that came into the band since the last read (`entered`), so a row that left and came back is read and replaced when it changed; rows that stayed in the band are not read.

Not done: a unit test that renders `Overview` twice and counts the hidden tabs' work needs a DOM; the app has none in its tests (no new dependency was added). The tests cover `mergedAuthors` (one merge per answer), `entered` and `noteHeight`.

Round 2 (2026-12-13, review of PR 1658). Four changes. (1) `useRowList`'s read filter is now `unread(h, prev, i, key)`: a row is read when it entered the band or when its key has no height yet. Before, `entered` alone skipped a re-sort or a filter that kept the length, because the rows at the same indices carried new keys and nothing had entered the band. (2) The tab panels are built by `panelCache` (`overview-panels.ts`), a plain cache of one panel per tab: a panel is built only when its tab is shown and kept while its deps are the same, so a hidden tab's builder does not run (counted in `test/overview-tabs.test.ts`). The `HotSpots` panel is stateless (no filter, sort, expanded row or scroll of its own; `Panel` and `Areas` hold none either, and the page scrolls in the shared outer box), so remounting it between Overview and Hot spots resets nothing a person sees. (3) The click-actions ref is written in an effect, not in render. (4) Fling, scrolling the commits list (six pages loaded) down and back up, same method (390 x 844, 4x CPU, Fast 3G, django lake, one interleaved loop, median of 5), main -> branch: script 506 -> 536 ms, task 1616 -> 1663 ms, layout and style 180 -> 187 ms, React commits 65 -> 66, DOM nodes 1990 -> 1990, heap after GC 8.7 -> 8.7 MB, TBT 0 -> 0. The runs overlap (script 489-545 against 474-572), so the change neither helps nor costs a fling; it is a correctness fix.

## Follow-up 2026-12-14: debug.ts and the generated protobuf load with their routes (#1552)

Issue #1552: `debug.ts` (101 KB of source, with the 78 KB API catalog) and the generated protobuf sat in the entry chunk although #1549 made the pages lazy. The cause was the shell, not the pages: `views/workbench.tsx` (probe list under the tree), `views/code-file.tsx` (the Add probe form and its reads) and `views/code-history.tsx` (`rowsMatching`) imported `debug.ts`; `source.ts` imported `security_pb.ts` (91 KB of source) for six security reads; `selection-bar.ts` and `name-card.ts` imported `functions.ts` and with it `function_pb.ts` and `service_pb.ts` (57 KB); `charts.tsx` imported `LEVEL_TEXT` from `security-data.ts`, which holds the security enums.

What was built, with no new loader pattern (the same `lazy()` and `import()` the pages use):
- `debug-lite.ts` holds what the entry needs of the Debugger: `debuggerAt`, `DebugTab`, `debugOff`, `rowsMatching`, `siteProblem`. `debug.ts` re-exports them, so the Debugger and the tests keep one address.
- `views/repo-probes.tsx` (the repository probe list) and `views/code-probe.tsx` (the probe form) are `lazy()` imports in `workbench.tsx` and `code-file.tsx`. `useProbeBuild` stays a hook in `code-file.tsx` and reads through `import("../debug.ts")` inside its loads, so the module loads with the first probe read on a Go file with the Debugger on.
- `security-source.ts` holds the six security reads that were in `source.ts`; `security-level.ts` holds `Level`, `LEVELS` and `LEVEL_TEXT` (re-exported by `security-data.ts`). Every importer of the security reads is a lazy page.
- `selection-bar.ts` and `name-card.ts` call `import("./functions.ts")` inside the async read that needs it.
- `test/lazy-routes.test.ts` walks the static imports from `main.tsx` (type-only imports and `import()` skipped) and fails if `debug.ts`, `security-source.ts`, `security-data.ts`, `functions.ts`, the two new lazy files or any `security_pb`, `function_pb`, `service_pb` or `debug_pb` module is in the entry.

What had to stay in the entry: `source_pb.ts` (188 KB of source) and its small extension modules (`options_pb`, `http_pb`, `annotations_pb`, `field_behavior_pb`), because `source.ts` parses every repository, tree, history and file answer with its schemas on every route, and `@bufbuild/protobuf` with its descriptor runtime (`descriptor_pb`, 66 KB). Splitting `source_pb.ts` by schema is not possible here: `protoc-gen-es` emits one module per proto file with one file descriptor, so a schema cannot be separated from its file. Not tried: splitting the source proto file itself.

Measured (same machine, built with `vite build`, `vite preview --port 8295`, no API, Chrome 390x844, 4x CPU, 1.6 Mbit/s and 562.5 ms latency as in the method above, cache off, median of 3):

| | before (main) | after |
|---|---|---|
| entry `index-*.js` raw | 959,315 | 779,574 (-179,741, -18.7%) |
| entry gzip -9 | 307,563 | 244,892 (-62,671, -20.4%) |
| `debug-*.js` chunk raw / gzip | in the entry | 116,103 / 37,435 |
| `functions-*.js` (client, new split) raw / gzip | in the entry | 19,269 / 8,081 |
| FCP `#/home`, `#/code`, `#/debugger` (ms) | 1404, 1408, 1404 | 1416, 1424, 1428 |
| wire KB `#/home`, `#/code`, `#/debugger` | 349, 328, 382 | 348, 266, 361 |

Reading it. The entry is 180 KB smaller raw and 63 KB smaller gzipped, and the Code route (repository page) downloads 62 KB less and the Debugger 21 KB less. Mobile FCP does not move (1.40 to 1.43 s both ways): since #1549 the first paint is the wordmark in `index.html` with the entry's CSS, which does not wait for the script, so a smaller script cannot make it earlier; the gain is in bytes and in parse and run time after the first paint. Home ships the same bytes as before (348 against 349 KB) because its own chunk needs the Debugger and security reads. Lighthouse was not used; the Playwright setup is the one of this study.

## Follow-up 2026-12-14: the workbench and the lake shell load with their routes (#1551)

Issue #1551: `views/lake.tsx` was imported statically by the shell and by every page, while `views/workbench.tsx` imported its `LakeRepos` with `import()`; the build said `[INEFFECTIVE_DYNAMIC_IMPORT] src/views/lake.tsx is dynamically imported by src/views/workbench.tsx but also statically imported by ...`, and both files (about 4,900 lines) stayed in the entry. The cause was one file doing two jobs. `workbench.tsx` held the window every page draws in (`Shell`, `TopBar`, `RepoMenu`, `StatusFooter`, `LakeDot`, `RightPanel`, `LeftPanel`, `Kv`, `Sec`, `shortName`, `useWorkbenchKeys`, the lazy `SearchDialog`, `RailItem`, `At`, `NotYet`) and the repository workbench itself; `lake.tsx` held the lake shell (`LakeShell`, `LensAtLake`, jobs, the add dialog) and the Repositories page `LakeRepos`.

What was built, with the lazy-route mechanism the pages already use (`LOAD` and `lazyPage` in `app.tsx`; no new loader):
- `views/shell.tsx` holds the 27 declarations (about 620 lines) that the shell and the pages share, moved as they were. Their dependency closure was computed from the syntax tree: nothing in it needs the rest of `workbench.tsx`, so the move is a cut, not a rewrite. Every importer (the pages, `pages.tsx`, `search.tsx`, `lake.tsx`) now imports those names from `shell.tsx`.
- `views/workbench.tsx` (the repository workbench and `WorkbenchPage`) is `LOAD.code` in `app.tsx`, so it loads when `#/code` opens.
- `views/lake-repos.tsx` holds `LakeRepos` and the 11 declarations only it uses (about 680 lines); `workbench.tsx` imports it with `lazy()`. `lake.tsx` keeps the lake shell and what the pages share (`CARD`, `BTN`, `useLake`, `RepoCard`, `openAdd`, ...), and nothing imports it dynamically any more.
- `test/lazy-routes.test.ts` fails if `views/workbench.tsx` or `views/lake-repos.tsx` is in the entry's static import graph, or if either stops being a lazy import; the walk must still reach `views/shell.tsx` and `views/lake.tsx`.

What stays in the entry: `shell.tsx` and `lake.tsx`, because `LakeShell` is the frame of every route (rail, top bar, status bar, the add-repository dialog, the jobs poll). Moving them out would put the frame behind a chunk load and delay the first paint; `lake.tsx` therefore still reaches `code.tsx` for `useRepos`.

Measured (same machine, `vite build` of origin/main and of the branch, `vite preview --port 8295`, no API, Chrome 390x844, 4x CPU, 1.6 Mbit/s and 562.5 ms latency, cache off, median of 3):

| | before (main) | after |
|---|---|---|
| entry `index-*.js` raw / gzip -9 | 779,354 / 244,857 | 725,143 / 229,092 (-54,211 / -15,765) |
| `workbench-*.js` raw / gzip | in the entry | 41,956 / 14,632 |
| `lake-repos-*.js` raw / gzip | in the entry | 14,082 / 5,067 |
| FCP `#/home`, `#/code`, `#/debugger` (ms) | 1408, 1412, 1416 | 1416, 1416, 1408 |
| wire KB `#/home`, `#/code`, `#/debugger` | 348, 267, 361 | 333, 268, 347 |
| build warnings | `INEFFECTIVE_DYNAMIC_IMPORT` (lake.tsx), chunk size, `MODULE_LEVEL_DIRECTIVE` | chunk size, `MODULE_LEVEL_DIRECTIVE` |

Reading it. The entry is 54 KB smaller raw and 16 KB smaller gzipped; Home downloads 15 KB less and the Debugger 14 KB less. `#/code` is the route that needs the workbench file and the Repositories page, so it downloads the same (267 against 268 KB). Mobile FCP does not move (1.41 s both ways) for the reason given in the follow-up of 2026-12-12: the first paint is the wordmark in `index.html`. Lighthouse was not used; the Playwright setup is the one of this study.
