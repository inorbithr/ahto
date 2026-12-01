---
kind: study
number: 15
title: The gateway burned CPU on syncs that changed nothing
status: done
date: 2026-11-25
public: false
summary: "A development gateway used about 285% CPU and its engine about 211% because every scheduled sync, even one that found nothing, published a manifest and the gateway re-read every repository's stats and re-warmed every security analysis on each one; answers are now kept across manifests by snapshot, commit and advisory files, which took a measured 117% CPU down to 29%, and Redis would not have helped."
---

## The question

Asked (owner, 2026-11-25, with an Activity Monitor screenshot: the development gateway at
285% CPU, its DuckDB engine at 211%): "it should as well cpu profile this is not good".
Then: "in general, can you do a research if for example redis would help somewhere?"

So two questions: where does the CPU go when nobody is using the site, and would a shared
cache such as Redis help anywhere in ahto.

## What we believed

An idle gateway should cost close to nothing: the lake only changes when a sync finds a new
commit, and the answers of GetTree, GetFile and the other commit-addressed calls are cached
for as long as a manifest lives.

## Method

- A development gateway on the Mac, `dist/ahto --env development --pprof-listen
  127.0.0.1:6061 serve --listen 127.0.0.1:8090`, over the development lake with 5
  repositories on a scheduled sync. A second gateway from `scripts/dev-all.sh` (port 9090)
  read the same lake at the same time.
- `go tool pprof` on `/debug/pprof/profile?seconds=N`: 30 seconds before the change, 60
  seconds after it, both with no browser open.
- The gateway log: one line per new manifest, and the stats and warm-up lines it caused.

## Result

What the code did (read 2026-11-25):

- `src/crawl/crawl.go`, step 4: every scheduled sync publishes a new manifest, also when its
  status is `unchanged`. With 5 repositories on intervals of 4 to 30 seconds, the lake gets a
  new manifest every few seconds.
- `src/source/source.go`: the gateway polls for a new manifest, opens it into a new state and
  swaps it in, then runs `warm` in the background.
- Per-state caches died with the state. On every manifest the gateway:
  - re-read the commit stats of every repository for the current month (`repoStats`, a
    DuckDB read; about 7 seconds over the 5 repositories);
  - re-ran the security analysis and the code scan of every repository (`warm`), although
    neither the commit nor the advisory files had changed.

Profile before (2026-11-25, 30.08 s wall): 35.21 s of CPU samples, **117% of one core**.
`warm` 14.3%, `repoStats` 13.6%, most of the rest inside DuckDB on their behalf.

Profile after (2026-11-25, 60.17 s wall): 17.55 s of samples, **29% of one core**. 10 new
manifests arrived in the window; after the first warm-up none of them caused a stats read or
a warm-up. What is left:

- `syncer.LastRuns` reading the `crawl_runs` parquet file: 19.8%, inside the manifest
  refresh and open (13.8% together).
- The syncer's own crawls: 9.1%.

## What was built

- `Server.kept` (`src/source/cache.go`, `keptEntries = 256`): one LRU on the server that
  outlives manifests. It replaces the code-scan cache (`codes`, 64 entries) and the
  per-state `stats` map. Keys say exactly what an answer depends on:
  - `security.code` by repository and commit;
  - `security.analysis` by repository, commit and the advisory files;
  - `stats` by repository, snapshot and month;
  - `warm` by repository, snapshot and advisory files (a repository already warmed for this
    snapshot is skipped).
- `feedsOf` (`src/source/posture.go`): a short hash of the file paths of the `advisor*`,
  `kev` and `epss` tables of a manifest. A sync that only adds commits keeps it; a new
  advisory, KEV or EPSS file changes it, so the analysis runs again. The first version keyed
  the analysis by commit only and `TestSecurityRoutes` caught it: advisories that arrived in a
  later manifest were never matched (grade A instead of F).
- The LRU gained `getOrAdd` (one lock, so two requests for the same stats share one entry)
  and `del` (a failed stats read is dropped, so the next request tries again).
- Tests: `TestFeedsOf` (a new commits file keeps the key; a new `advisory_versions`, `kev`
  or `epss` file changes it) and the LRU test covers `getOrAdd` and `del`.
- Added 2026-11-27: an unchanged sync now skips the Refresh step. `syncer.Fresh`
  (`src/syncer/syncer.go`) is true when the crawl found nothing new and the read models
  match the lake. Before this, a scheduled sync of golang/go re-ran derive, link and parse
  every 300 s (an MCP play on 2026-11-27). `TestJobs` checks that a sync with nothing new runs
  neither derive nor parse. See RFC 0004, "Heavy MCP play fixes (2026-11-27)".
- Fixed 2026-12-01: `warm` read stats on a state it did not hold.
  - The symptom: a development gateway logged
    `source: repository stats error="sql: database is closed"` right after each
    "serving a new manifest". Scheduled syncs published manifests about a second apart.
  - The cause: the stats loop of `warm` checked `st.gone` and then read without taking a
    user on `st`. When a newer manifest arrived during the read, `swap` retired `st` and
    closed its engine. The analysis and code-scan loop was already safe: `analyse` and
    `codeScan` acquire the current state themselves.
  - The fix: `Server.hold` (`src/source/source.go`) takes a user on a state only while it is
    still current, under the same lock `swap` uses. `warm` holds `st` around each stats read
    and stops once `hold` says a newer manifest replaced it.
  - The proof: `TestWarmHoldsState` holds a state, publishes a newer manifest, and reads
    the held engine. The test fails without the hold, with "sql: database is closed".

## Redis

Would Redis help somewhere? Not today. Reasons:

- ahto ships as one binary, with native packages planned. One gateway serves one lake on
  one host, and the answers it keeps are in its own memory. Redis would add a second process
  to install, run and secure, and a network hop to every cache read that is a map lookup now.
- The CPU above was recomputation, not slow cache reads. The fix was keeping answers by what
  they depend on; Redis would have kept the same wrong keys.
- Browsers and a CDN already cache the commit-addressed REST answers (`immutable` and an ETag,
  `src/source/cache.go`).
- Licence: Redis moved from BSD to RSALv2 and SSPLv1 in March 2024 and added AGPLv3 as a
  third option with Redis 8 in May 2025 (Redis blog posts of 2024-03-20 and 2025-05-01).
  Valkey, the Linux Foundation fork, stays BSD-3-Clause. Either would be fine as a separate
  server, but neither earns its place here.

Where it could matter later: several gateway replicas over one lake, so that one warm-up
serves all of them. Even then a shared file next to the lake, or Postgres (already an
adapter kind), fits ahto better than a new service.

## What it means

- An idle development gateway costs about a quarter of a core instead of more than one.
- Not built yet:
  - **Skip the manifest on an unchanged sync**, or keep `LastRuns` and the catalogue in the
    state when their table files did not change. Every unchanged sync still writes a
    `crawl_runs` row, so the second needs the first. This is the 19.8% that is left.
  - **Keep code scans and stats across restarts**, by commit, in the lake or a file beside
    it. A deploy today re-warms every repository; on the demo that includes rust-lang/rust.
  - **Watch the manifest file** (fsnotify) instead of polling it.
- Two gateways on one development lake double the work; `scripts/dev-all.sh` and a hand-run
  gateway should not both run for long.
