---
kind: study
number: 18
title: CI speed and ahto check
status: running
date: 2026-11-26
public: false
summary: "A CI run on ahto takes about 10 minutes because the Go cache is frozen and every test reruns, while 82% of package checks over the last 60 main commits had unchanged inputs and could reuse a stored verdict."
---

## The question

Two questions:
- Why does ahto's GitHub CI take about 10 minutes per PR?
- Can ahto itself skip the checks whose inputs did not change, on GitHub as well as on a laptop?

Both are the owner's, asked on 2026-11-26.

## What we believed

- That most PRs touch a small part of the tree.
- That CI reruns everything anyway.
- I also first believed that the cache saved only when a run passed. That was wrong; see Result.

## Method

1. **The workflow.** I read `.github/workflows/ci.yml` (one job, `check`) and the `ci` tasks in `mise.toml`.
2. **Per-task times.** I took them from the log of the main run at 09:24 UTC on 2026-11-26.
3. **The skippable share.** For each of the last 60 first-parent commits on main, I took every one of the 45 Go packages and compared a key against the same key on the parent commit. The key is:
   - the git tree id of the package's folder;
   - the tree ids of the folders of every in-module package it imports, transitively, test imports included;
   - the blob ids of `go.sum` and `mise.toml`.

   The import graph is today's, from `go list`. The script is `skipcount.py` in the session scratchpad. It runs only `git ls-tree` and `git rev-parse`.

## Result

**Where the time goes:**

| Task | Time |
|---|---|
| vet | about 8 min |
| test | about 10 min |
| lint | about 10 min |
| vuln | about 1.5 min |
| mod:verify | about 1 min |

The slowest test packages are cli (80.6 s), src/adapters/parquet (24.8 s) and src/advisory (7.1 s).

**Why it is slow:**

- **The cache is frozen.** The save step runs only when the restore was not an exact hit. The key is `go.sum` plus `mise.toml`, so the cache stays as first written (2026-11-25, about 977 MB), and every change to Go code is compiled cold.
- **Tests always rerun.** `-count=1` turns off Go's test result cache. `-race` rebuilds everything, the cgo DuckDB included, and the warm-up `go build` doesn't use `-race`.
- **A red main makes every PR red.** On 2026-11-26 main failed one errcheck in `src/git/catfile.go`. The ahto agent fixed it in 783d55b.

**What could be skipped:**

- 2218 of 2700 package checks (82%) had the same key as on the parent commit.
- In 31 of the 60 commits, every package could have been skipped.
- In 6 commits, none could, because `go.sum` or `mise.toml` changed.

## What it means

Proposed design, not built yet. The Go and CI files belong to the ahto agent.

1. **`ahto check`** computes the key for each check: the task definition, the tool versions, and the tree ids of the folders the check reads. Git already has those ids, so computing a key costs milliseconds and needs nothing installed.
2. **Matching keys are skipped.** When a key matches a stored verdict, the check is skipped and the verdict reused. Only the changed packages run, through the same `go test` and `golangci-lint` commands as today.
3. **On GitHub,** the verdicts are a small file stored as an Actions cache entry:
   - key `ahto-check-<sha>`, with restore-keys `ahto-check-`;
   - runs on main write it;
   - PR runs restore main's entry, check only what differs, and never write a shared verdict.
4. **Hidden inputs** (files and env vars a test reads at run time) come from Go's own test-cache record. If a check's inputs are unknown, it runs.
5. **Cheap fixes until then:**
   - save the Go cache under a key that changes per run, with restore-keys falling back to the last one;
   - drop `-count=1` where tests do not depend on outside state.

Open questions:
- How much of lint's 10 minutes can be cut per package?
- Whether `-race` should run on main only.

Next steps:
- Write an RFC with the ahto agent.
- Measure one PR with the cheap fixes.

## src/function took 160 s of the test job (fixed 2026-12-01)

- **Asked** (owner, 2026-12-01): why CI's test job reports
  `ok github.com/inorbithr/ahto/src/function 159.907s`.
- **Found** (2026-12-01, Apple M4 Pro, go1.27.4, wazero v1.12.0):
  - `go test -race ./src/function/` took 127 s wall, 101 s in the package. Without `-race`,
    the six slow tests took 8.8 s together.
  - A CPU profile of `TestRunsOutlastRestart` under `-race` put about 10.5 s in wazero's
    `CompileModule`, 5.6 s of it in register allocation. Compiling the guest modules is the
    cost, and `-race` makes it about ten times slower.
  - Every test built its own `Runtime` or `Server` with no `CompileDir`, so every server used
    wazero's in-memory compilation cache and compiled the same module again.
    `functiontest.Module` already shares the built `.wasm` per package, but not the compiled
    code. The tests also ran one after another.
- **Decided:** two changes together, in the tests only.
  1. One on-disk compilation cache for the package, made in `TestMain` and passed as
     `Options.CompileDir` or `ServerOptions.CompileDir` (the field the CLI already uses), so a
     module compiles once for the whole package. `TestCloseDuringCompile` keeps a cache of its
     own, since it needs a compile in flight.
  2. `t.Parallel()` on the six slow tests (`TestRun`, `TestPublicCall`,
     `TestRunsOutlastRestart`, `TestTryLeavesNothing`, `TestFetch`, `TestScaffold`). Each
     uses its own temporary directory and server.
- **Built:** `src/function/function_test.go` (`compileDir`, `TestMain`),
  `builtin_test.go` and `try_test.go`.
- **Proof** (2026-12-01): `go test -race -count=1 ./src/function/` 29.7 s wall, 26.6 s in the
  package, down from 127 s and 101 s; `-count=2 -shuffle=on` over `./src/function/...` passes;
  `go vet` and `golangci-lint` report nothing.
- **Not done:** `TestRun` is now the longest at about 24 s. It compiles modules of its own
  that no other test shares. `src/function/derive` takes about 67 s under `-race` for the
  same reason and could take the same cache.

## src/source, 2026-12-04

- **Asked** (owner, 2026-12-04): `go test ./src/source` took about 139 s on an idle laptop and
  over 280 s when two agents ran it at once. Make it much faster with test changes only.
- **Found** (2026-12-04, a laptop shared with other agents, Apple M4 Pro, go1.27.4):
  - Before, one run took 409 s in the package at a load average of 13 to 17
    (`scripts/test-slowest.sh`, `go test -json`, `-count=1`). Nothing in the package called
    `t.Parallel()`.
  - The cost is process spawning, not compute. A CPU profile of `TestGetReviewNone` showed
    0.56 s of CPU in 4 s of wall time. Every test rebuilt its fixture: `gittest.Init` plus
    `gittest.Commit` per commit (write, add, commit, rev-parse is four git processes), then a
    crawl and a DuckDB derive. Four fixture builders (`fixture`, `activityFixture`,
    `searchFixture`, `agentFixture`) each ran once per test that used them.
  - The git-oracle tests (`TestStreamTimeLapse`, `TestTreeHistoryMatchGit`,
    `TestFindActivityMatchGit`) run git per commit, path and bucket, on a base and a derived
    lake. `TestStreamTimeLapse` asked the same (path, bucket) git question six times per
    subtest.
  - No tool listed the slowest tests (RFC 0015 quotes such a list without a source), so
    `scripts/test-slowest.sh` and the mise task `test:slowest` were added. They rank tests and
    subtests by Elapsed from `go test -json`, keep the JSON for comparison, and print the load.
- **Decided:** tests only, three changes.
  1. Each fixture history is built once per package (`sharedRepo` in `main_test.go`, template
     in a directory made by `TestMain`) and every test gets its own file copy, so a test that
     commits still owns its repository.
  2. `TestStreamTimeLapse` memoizes its git oracle per (path, bucket).
  3. `t.Parallel()` on every top-level test that has its own temporary directory and touches no
     global, and on the two lake subtests of `TestFindActivityMatchGit`. Left serial, with the
     reason: `isolate_test.go` (package globals `workers` and `workerCaps`, `t.Setenv`),
     `TestStreamTimeLapse` (globals `lapsePart`, `lapseFirst`), the tests that call
     `osvFeed` (it replaces the global `advisory.Feeds`; found when `TestSecurityVEX` and
     `TestCommitFindings` failed in the first parallel run), `limits_test.go`, `flight_test.go`,
     `firstread_lake_test.go`, `headindex_race_test.go`, `slowcall_test.go`,
     `function_test.go`, `TestEngineSwap` and `TestWarmHoldsState` (timing or caps). The
     `base` and `derived` subtests of `TestTreeHistoryMatchGit` stay serial: both commit to one
     repository.
- **Built:** `src/source/main_test.go` (`sharedRepo`, `TestMain`), the four fixture wrappers in
  `source_test.go`, `find_test.go`, `search_test.go`, `agenttools_test.go`, the memo in
  `streams_test.go`, `t.Parallel()` in 35 test files, `scripts/test-slowest.sh`, `mise.toml`.
- **Proof** (package time, `-count=1`):

  | Run | Package time | Load average at start |
  |---|---|---|
  | Before | 409 s | 13.3 17.5 16.2 |
  | Shared fixtures only | 246 s | 10.3 14.8 15.5 |
  | After, busy laptop | 196 s | 53.7 43.1 28.9 |
  | After, quieter laptop | 129 s | 8.1 25.0 30.1 |

  Top tests (top level), before to after (quieter run; parallel tests include the time they
  wait for a free slot, so their Elapsed overstates the work):

  | Test | Before | After |
  |---|---|---|
  | TestStreamTimeLapse | 61.8 s | 12.6 s (busy run) |
  | TestTreeHistoryMatchGit | 23.0 s | 62.6 s (waits; subtests 31 s and 20 s) |
  | TestFindActivityMatchGit | 19.7 s | 11.6 s (busy run) |
  | TestEngineSwap | 15.7 s | 3.8 s (busy run) |
  | TestWarmHoldsState | 15.1 s | 2.4 s (busy run) |
  | TestSlowSourceCallLogQuiet | 13.2 s | 2.8 s (busy run) |
  | TestRawAndCacheHeaders | 10.6 s | 21.9 s (busy run, parallel wait) |
  | TestStreams | 9.3 s | 21.1 s (parallel wait) |
  | TestGetFileSurvivesANewManifest | 9.3 s | under 10 s, off the list |
  | TestSyncRoutes | 9.1 s | 13.7 s (parallel wait) |

  `-count=3 -shuffle=on` over the package passes (425 s for three runs, load falling from 75
  to 9). `gofmt -l` and `go vet -tags=duckdb_arrow ./src/source` report nothing. CI does not run
  `src/source` under `-race` in `ci/checks.json`, so it was not run.
- **Not done:** the load changed between runs, so only the package time is a fair comparison;
  per-test numbers move with load. `TestTreeHistoryMatchGit` is the longest left, since its
  git-oracle loop is serial per lake. Tests that build a small repository inline still pay for
  git processes. The four lake setups (`crawlInto`, `parsedLake`, `serveLake`,
  `isolateFixture`) repeat the same settings lines and were not folded.

## A docs-only pull request waited for main's verdicts, 2026-12-04

- **Asked** (owner, 2026-12-04): a pull request that only changes docs (README.md) should get a
  green required `check` in a few minutes, not about 10.
- **Found** (PR #688, README.md only, job 145058363742, 2026-12-04):
  - Container init took 1m38s (pull of `ghcr.io/inorbithr/ahto/ci:main`, about 9.4 GB).
  - `ahto check plan` said "20 of 23 checks would run; caches needed: go lint". Only `mod:verify`,
    `apt:probe:test` and `release:test` came from cache. `ahto check run` took 7m50s.
  - Cause: a pull request tests `refs/pull/N/merge`, which was main at 041288fd plus the README.
    Main had just merged #678 (Go, proto and sdk changes) and its own run was still going, so
    no verdict existed for those input hashes. The pull request redid main's work: every `@go`
    check, proto, ui, docs:public, merge-markers and secrets.
  - The required check is the context `check` (ruleset 28261707). A job skipped through its
    `if:` still counts as success for it.
  - `ui` really reads README.md and docs/: `ui/app/vite.config.ts` and `src/docs-data.ts` cut
    them into the /docs pages at build time and the tests assert on them. So `ui` stays an
    input-changed check for a README edit. `docs:public` is an awk script (no tools), `secrets`
    needs gitleaks and `ui` needs node and pnpm, both in the CI image only.
- **Decided:**
  1. On a `pull_request` event, a check whose inputs are byte-identical between the base side
     of the merge (`HEAD^1`, the base branch tip) and `HEAD` did not change in this pull
     request, so main's own run owns it and the pull request skips it ("unchanged from base;
     main's CI owns it"). Same pathspecs as the key (`git diff --name-only HEAD^1 HEAD -- specs`),
     so there is one definition of a check's inputs.
  2. Checks with `salt: commit` (`merge-markers`, `secrets`) always run, since they read the
     history. Checks whose inputs changed run.
  3. Fail safe: the skip is on only when HEAD has exactly two parents and both resolve
     (`Repo.PullRequestBase`). A plain commit, a shallow fetch or an unreadable parent runs
     every check as before, with a line on stderr. The checkout is `fetch-depth: 0` so both
     parents are present.
  3a. The skip is also off for the whole run when the pull request changes how checks run:
     anything under `ci/`, `.github/workflows`, `src/check` or `entrypoint/check` differs
     between `HEAD^1` and `HEAD` (`Repo.SkipBase`). The `go` group excludes `ci/` and
     `.github`, so equal inputs alone would have skipped every Go check for an edit to
     `ci/checks.json`, `ci/Dockerfile`, `ci/cache-delta.sh` or the workflow. A git error in that
     comparison also turns the skip off, with a line on stderr saying why. Only the
     `pull_request` event gets a base.
  4. A push to main sets no base: every check runs and saves its verdict as before. Main stays
     the gate. A skipped check stores nothing.
  5. No workflow change. `GITHUB_EVENT_NAME` is already set in the job, and `need_go` is false
     when every Go check is skipped, so the Go cache restore steps skip too.
  6. The 9.4 GB pull is not skipped. A light plan job that gates `check` on ubuntu-latest could
     skip the image only when no input of `ui`, `secrets` and `docs:public` changed, but a
     README edit changes `ui` and `docs:public`, which is the case that matters. Written up as
     a follow-up: a smaller image for the docs path. Done differently in #691 (last section): the
     four checks run on the runner with mise.
- **Built:** `Repo.Base`, `Repo.PullRequestBase`, `State.Skip` in `src/check/check.go`, the
  "skipped" outcome in `src/check/run.go`, the event switch in `src/check/main.go`, tests in
  `src/check/pullrequest_test.go` (unchanged inputs skipped, changed inputs run, a salted check
  runs, a plain commit and a shallow merge run everything).
- **Proof:** a local merge commit of main plus a README line, `ahto check plan` with
  `GITHUB_EVENT_NAME=pull_request`: 4 of 23 would run (docs:public, merge-markers, ui, secrets),
  caches needed: none; before, 23 of 23 with go and lint. Live timings are in the pull request.
- **Duplicates seen:** `Repo.Change` (src/check/affected.go) also reads the changed files
  against a merge base. It is for `ahto check affected` and reads the working tree, so it was not
  folded in; the new skip asks git per check, with that check's own pathspecs.
- **Note:** the `ahto-ci` skill is not tracked in this repository (it lives in local
  skill folders), so it is not part of this change.
- **Limits (review of the pull request, 2026-12-04):**
  - The skip trusts main. It does not read a verdict: it says "the inputs did not change, so
    main's run owns this check". Main's run can be cancelled (cancel-in-progress) or red, and
    then nothing proved that check for the base. The required `check` on main stays the gate.
    A verdict lookup would not add safety: a stored pass for an unchanged key is already an
    ordinary cache hit and needs no skip, and a missing one is the case the skip exists for.
  - `vuln` has `salt: daily` and is skipped on unchanged inputs. A new advisory surfaces on
    main's daily run, not on a pull request that does not touch the dependencies.
  - A Go test can read a file outside the `go` group, which excludes `ui`, `.claude`, docs and
    dotfiles, so a pull request that edits only that file would skip the Go checks. Found by
    review: `src/protocol/apicatalog_test.go` reads `ui/app/src/api-catalog.json`, and
    `skills/skills_test.go` reads `.claude/skills` and `.agents/skills`. A git pathspec cannot
    re-include a path an exclude removed, so the check `test:outside` runs those two tests with
    those files as inputs. Every other test and `go:embed` was grepped: they read paths inside
    the group (`scripts/`, `examples/`, `migrations/`, `sdk/`). Rule: a Go test that reads
    outside the group needs its file listed in `test:outside` (a test in
    `src/check/pullrequest_test.go` checks the file list).

## A docs-only pull request still pulled the 9.4 GB image, 2026-12-04 (issue #691)

- **Asked** (issue #691): a README edit should finish `check` in under 2 minutes. The image pull
  was 83 s of a 2m47s job (job 145067441563). Option 1 was a small second image, option 2 was
  running `ui` and `secrets` on the runner with setup actions.
- **Found:**
  - Option 2 needs no second image to build, host or keep warm. `jdx/mise-action` (already
    pinned in release.yml, sandbox.yml and windows.yml) installs `go node pnpm gitleaks` from
    mise.toml and mise.lock, so the versions are the image's.
  - Measured on a throwaway README-only pull request (run 47353251854, 2026-12-04): job `plan`
    1m35s in all (checkout 2 s, mise install 6 s, build of `ahto-check` 5 s, `ahto check run` 75 s,
    of which gitleaks 4 s and the UI install, build and tests the rest), then the `check`
    aggregate 4 s. About 1m41s from start to a green `check`, against 2m47s before. The small
    image was not built: its pull would add to the same 75 s, and the runner path already meets
    the target.
  - A required status that is skipped counts as passed, so a docs job with another name would
    not gate the pull request. The job that ran has to be, or feed, the context `check`.
  - This pull request's own run takes the image path: it edits `.github/workflows`, which turns
    the base skip off (decision 3a), so more than the four docs checks miss. The timing run was
    a second pull request whose base is this branch, with a one-line README change, closed
    unmerged.
- **Decided:**
  1. New job `plan` on ubuntu-latest, no image, on `pull_request` only. It builds `ahto-check`
     (the same tool and ci/checks.json) and runs `plan`. When every missed check is one of
     `docs:public`, `merge-markers`, `ui`, `secrets`, it runs them there with `ahto-check run`
     and saves the verdicts like the image job.
  2. The image job is renamed `check-full`, with `needs: plan` and
     `if: needs.plan.outputs.docs_only != 'true'`. Its steps are unchanged. A push to main
     skips the plan steps (empty output), so main runs the full path as before.
  3. A new job `check` (the required context) aggregates: it fails when `plan` or `check-full`
     failed or was cancelled. `prune-cache` now needs `check-full`, the job that saves caches.
  4. mise auto-install is off (`MISE_TASK_RUN_AUTO_INSTALL`, `MISE_EXEC_AUTO_INSTALL`), so the
     docs path downloads only the four named tools.
  5. Fail safe: if `plan` errors, `check` is red. A code pull request waits for `plan` (a few
     seconds of checkout and build) before the image job starts; measured in the pull request.
- **Built:** `.github/workflows/ci.yml` (jobs `plan`, `check-full`, `check`). No Go change.
- **Duplicates seen:** the four check names are listed in the workflow as the docs allowlist and
  in ci/checks.json. A `docs` flag on a check in checks.json would hold it once; left as a
  follow-up so the full path and the plan tool stay untouched here.
- **Not done:** `mise-action` `cache: true` for node and pnpm; the `ahto-ci` skill is not
  tracked in this repository, so its timings are not here.

## `ahto check run` overloaded a developer Mac, 2026-12-04

**Asked.** The owner reported that an ahto task "runs go and kills my machine" and asked for a fix.

**Found (2026-12-04, on a 14-CPU, 48 GB Mac).**
- The one-minute load average reached about 327 while several agent sessions worked in ahto checkouts. The busy processes were `go` builds, vets, lints and tests started by `ahto check run`.
- `-j` defaulted to `runtime.NumCPU()`, so 14 checks ran at once. Each check is a Go command that uses every CPU on its own (GOMAXPROCS and the build's `-p` both default to the CPU count). One run therefore asked for about 14 x 14 threads of work, and two or three sessions running checks at the same time multiplied that.
- `ahto check affected` and `ahto deps apply` had the same default.
- `mise run check` adds its own parallelism on top, because it starts its dependency tasks in parallel. That is not changed here.

**Decided.** CI keeps every CPU, since the runner exists for the checks. Off CI (the `CI` variable empty), a run shares the machine:
- `-j` defaults to a quarter of the CPUs, at least one.
- Each check gets `GOMAXPROCS` equal to the CPUs divided by `-j`, at least two, unless the environment already sets it.
- On macOS the process drops to nice 10, and the checks inherit that. On Linux, Go's `setpriority` applies to one thread, so nothing changes there.

An explicit `-j` still wins for the job count.

**Built.** `src/check/load.go` adds `DefaultJobs` and `Repo.ShareMachine`. The priority code is in `priority_darwin.go` and `priority_other.go`. `Repo.environ` appends `GOMAXPROCS` when `Repo.Procs` is set. All three commands use them. Tests are in `src/check/load_test.go`.

**Not proven live.** Nobody has yet measured the load average of a full local `ahto check run` before and after the change on the same tree.

### Follow-up, 2026-12-04: mise's own jobs off CI (issue #736)

**Asked.** Cap mise's parallel jobs for `mise run check` off CI the way `DefaultJobs()` caps `ahto check run`, and measure the load before and after.

**Found.** mise's `jobs` setting is 8 here (its default) and `check` starts 19 dependency tasks under it, each a Go or pnpm command that uses every CPU. `[settings] jobs` in `mise.toml` is a plain integer: a template in it is refused, and it applies in CI too. mise has no per-task jobs setting. `mise run -j N` and `MISE_JOBS` work, and a `mise run -j 2` called from a task keeps two tasks at a time (checked with a four-task toy file).

**Decided.** `check` is now a thin task and the old dependency list is `check:all`. Off CI, `check` runs `mise run -j "$(go run ./entrypoint/check jobs)" check:all`, where `ahto check jobs` prints `DefaultJobs()` (a quarter of the CPUs, at least one: 3 on 14 CPUs), so there is one source for the number. In CI, or when `MISE_JOBS` is set, it runs `mise run check:all` with mise's own setting, so CI is unchanged. `ci` and `release` still depend on `check`. The CI workflows run each task through `ahto-check`, not `mise run check`, and `.github/` is untouched.

**Built.** `mise.toml` (`check`, `check:all`), `ahto check jobs` in `src/check/main.go`, `TestJobsCommand` in `src/check/load_test.go`.

**Not proven live.** The load average of a full local `mise run check` before and after was not measured: the Mac sat at a load average of 50 to 87 from other sessions on 2026-12-04, so a before and after run on it would say nothing.

### Measured, 2026-12-05 (issue #748)

**Asked.** The load of `mise run check` before and after the jobs cap of #749, without waiting for a quiet machine.

**Method.** The shared build host was never quiet (load 8 to 75 from other work), so wall time and load average are not the main numbers. Each run is one process tree started with `setsid` under `/usr/bin/time -v`, and a sampler reads `ps` once a second for that session:

- CPU time (user plus sys) of the whole tree, and the largest single process (peak RSS).
- Peak and mean of the running processes (state R) in the tree, peak processes and peak threads. The running count is the load the jobs cap limits; other people's jobs are not in it.
- The host's one-minute load average beside each run (it includes other work, so it is context only).

Both trees are the same commit (main at 7bb7b9d1, with the #824 fix). The "before" arm runs `mise run check:all` (the old `check`, mise's jobs of 8). The "after" arm runs `mise run check`. A third arm runs `mise run -j 3 check:all`, the number the cap gives on a 14-CPU Mac. Each run starts from an empty GOCACHE of its own; the UI install was warmed before. Runs were interleaved in this order: before, after, before, after, jobs 3, before, jobs 3, on a 48-CPU Linux host with mise 2026.12.3 (the host's 2026.9.3 rejects the lockfile). All seven runs passed.

| run | arm | jobs | CPU s | mean running | peak running | peak procs | peak threads | peak tree RSS | host load before |
|---|---|---|---|---|---|---|---|---|---|
| 1 | before | 8 | 8758 | 12.4 | 184 | 550 | 12052 | 18.1 GB | 24 |
| 2 | after | 12 | 8612 | 11.9 | 172 | 553 | 12533 | 16.4 GB | 31 |
| 3 | before | 8 | 8714 | 10.9 | 150 | 457 | 11230 | 15.9 GB | 22 |
| 4 | after | 12 | 8520 | 11.6 | 162 | 518 | 13083 | 15.7 GB | 26 |
| 5 | jobs 3 | 3 | 6694 | 4.1 | 65 | 204 | 11775 | 11.0 GB | 15 |
| 6 | before | 8 | 8613 | 10.5 | 160 | 532 | 10430 | 17.4 GB | 22 |
| 7 | jobs 3 | 3 | 6818 | 4.5 | 72 | 230 | 13846 | 11.0 GB | 21 |

The wall times were 409 to 455 s in every arm (runs 1 to 7: 445, 453, 455, 418, 409, 429 and 424 s); they are not a result, the host was shared.

**Found.**

- On this host the cap did nothing. `ahto check jobs` prints `cpus/4`, which is 12 on 48 CPUs and above mise's default of 8. The "after" arm ran 12 tasks at once, the "before" arm 8, and the trees look the same: mean running 11.6 to 11.9 against 10.5 to 12.4, CPU time within 2%.
- With the jobs at 3 (what a 14-CPU Mac gets), the mean running count drops to about 4 (a 60% cut), peak running processes to 65 to 72 from 150 to 184, peak processes to 204 to 230 from 457 to 553, and the CPU time by about 22% (6700 to 6800 s against 8600 to 8800 s). Peak tree RSS falls by a third. Fewer tasks at once also means fewer duplicated builds started in parallel, which is likely where the CPU time goes. Wall time did not rise.
- Peak threads stay near 10000 to 14000 in every arm, so the thread count is driven by the Go test binaries, not by the number of mise tasks. The cap limits tasks, not the threads inside one.

**Decided.** The cap is correct for a laptop and wrong above 32 CPUs, where it exceeds mise's own default. No code change in this change; filed as #886: off CI, never allow more than mise's default of 8. The study's earlier "not proven live" lines are settled by this table for a 48-CPU host. A 14-CPU Mac itself was not run (it was never quiet either); the jobs 3 arm stands in for it, because the cap only sets mise's `-j`.

**Built.** Nothing in code. This section only.

**Not proven live.** The real cap on a 14-CPU Mac; the host load average (shared, so not comparable); CI (unchanged by the cap).

### Follow-up, 2026-12-05: the cap never exceeds mise's default of 8 (issue #886)

**Asked.** Off CI, `mise run check` must never allow more tasks than mise's own default of 8. Keep one source for the number.

**Found.** Study #748 (measured the same day) showed `DefaultJobs()` returning cpus/4, which is 12 on 48 CPUs: above mise's 8, so the cap was a no-op there. The cap only helps hosts with fewer than 32 CPUs.

**Decided.** One constant, `maxLocalJobs = 8`, inside `defaultJobs` in `src/check/load.go`. Off CI the answer is `min(8, max(1, cpus/4))`. In CI it is still the CPU count. `ahto check jobs`, the `check` wrapper in `mise.toml` and `ahto check run` all read `DefaultJobs()`, so no second function exists. The `mise.toml` comment says "at most 8 like mise".

**Built.** `maxLocalJobs` in `src/check/load.go`; table cases for 32, 48 and 128 CPUs (all 8) and CI on 48 CPUs (48) in `TestDefaultJobs`; the `mise.toml` comment.

**Measured (a shared build host, 48 CPUs, always loaded, same method as #748).** One `setsid` tree under `/usr/bin/time -v` with a 1 s `ps` sampler, empty GOCACHE per run, same commit in two trees. Order: new, old, new, jobs 3.

| arm | jobs | CPU s | mean running | peak running | peak procs | peak tree RSS |
|---|---|---|---|---|---|---|
| new `check` (this fix) | 8 | 8589, 8581 | 10.0, 10.4 | 131, 133 | 422, 428 | 14.9 to 15.2 GB |
| old `check` (check:all) | 8 | 8807 | 11.1 | 156 | 475 | 17.3 GB |
| `-j 3` (14-CPU Mac cap) | 3 | 7076 | 3.8 | 53 | 182 | 11.1 GB |

The new `check` prints 8 on this host, the same as mise's default, and sits at or just below the old arm (mean running 10.0 to 10.4 against 11.1; the #748 old arm ranged 10.5 to 12.4, so this is inside the noise). The cap is no longer above mise's default. It cannot go lower on a big host, because 8 is the default. The first acceptance idea, a mean running count at or below the Mac-sized run's, is not reachable with 8 tasks: 3 jobs run about 4. The jobs 3 run exited 1 on one test, `TestDirectMatchesBufconn/deadline_expires` (the error text differs under load; issue #892), unrelated to the cap.

**Not proven live.** A real 14-CPU Mac run (the jobs 3 arm stands in). One old run and one jobs 3 run only; the host load average beside each run (20 to 37) is context, not a result.

## The docs-only list lives in ci/checks.json, 2026-12-04 (#717)

**Asked.** The plan job of ci.yml listed the checks that run without the CI image (docs:public, merge-markers, ui, secrets) in a shell `case`, a second copy of what ci/checks.json already names.

**Found.** `ahto check plan` already wrote `misses=` to the step outputs; the workflow then looped over them. No other code held the list.

**Decided.** A `no_image` flag on a check in ci/checks.json. `Plan.DocsOnly` is true when every missed check has it, and `ahto check plan` writes `docs_only=` next to `misses=`. The workflow reads that output and the `docs` step is gone. A run with nothing missed is docs-only, as before.

**Built.** `Check.NoImage` and `Plan.DocsOnly` in src/check, the flag on the four checks, a unit test (`TestPlanDocsOnly`), docs/checks.md, and the ci.yml plan job (the `docs` step removed, outputs read from `plan`).

**Not proven live.** The workflow change runs for the first time on the PR's own CI.

## TestKeyFixtures hung on the real advisory feeds, 2026-12-04 (#824)

**Asked.** `TestKeyFixtures` crawled its fixtures, called POST `/v1/security/sync` and ran to the go test timeout (9m50s seen on a Linux test host).

**Found.** A goroutine dump at `-timeout 3m` (host load 8 to 23) shows the sync handler in `advisory.Sync`, inside `httpcache.Fetch` / `download`, reading an HTTP response body. No lock, no channel, no deadlock: the test had no `osvFeed`, so `advisory.Feeds` was the real list (Go, crates.io, PyPI, Maven, npm 222 MB, Linux, KEV, EPSS) and the sync downloaded it from the internet. The five other tests that sync call `osvFeed` or set their own feeds. The same test passed once on 9f3825a only because the download then finished in time or was cached.

**Decided.** The cause is a missing fake feed, not a lock. `TestKeyFixtures` now serves a local OSV feed with `osvFeed`. `TestMain` in src/source also points `advisory.Feeds` at a refused local port, so a test that syncs without its own feed fails per feed in milliseconds and never waits on the network. `osvFeed` and the other tests restore and replace the list as before.

**Built.** `src/source/codescan_test.go` (`osvFeed` in `TestKeyFixtures`), `src/source/main_test.go` (the default feed guard).

**Proof.** On a Linux test host, uncached: 0.43 s, 0.44 s and 0.52 s in three runs (load 14.4, 12.4 and 11.6); the whole `./src/source` package passes in 95 s (load 11 to 14). With the guard alone and no `osvFeed`, the test finishes in 0.44 s instead of hanging.

**Not proven live.** CI was not run before the PR; the test never touched the network on a host with it off, so offline CI runs behave as the guard does.

## One fake advisory feed helper in src/source tests, 2026-12-04 (#826, #824)

**Asked.** #826: `osvFeed` and `TestSecurityRoutes` each built a fake feed server and saved and restored `advisory.Feeds` by hand. #824 was reported with it as a second test issue.

**Found.** #824 was already fixed and merged in #825 (see the section above); nothing is left to do there, so this PR only `Refs` it. The duplicate was exactly the two copies named in #826. Other fake feeds in `src/advisory` (`advisory_test.go`, `real_test.go`) serve the advisory package's own parser tests from a different package and are not reachable from `src/source` tests (test helpers do not cross packages), so they stay.

**Decided.** One helper, `serveFeeds(t, ...fakeFeed)` in `src/source/findings_test.go`: it serves any number of feeds (OSV zip, KEV JSON) from one server, swaps `advisory.Feeds`, restores it on cleanup and returns the server URL. `osvZip` builds a zip body. `osvFeed` stays as a one-line wrapper so its five callers do not change.

**Built.** `findings_test.go` (helpers), `security_test.go` (`TestSecurityRoutes` uses `serveFeeds`). Test-only, no query or MCP path touched, so no bench or MCP smoke.

## 2026-12-08: TestMCPStructuredContent refused a SELECT 1 on main

Asked: main was red (run 48160835455, f060997e) with `resource_exhausted ... lake.limits.query_memory`
from source_run_query in TestMCPStructuredContent. The run before it (1ca41387) passed.
Found: the test failed once in the last 40 runs (the other red run, 48153423435, was merge-markers).
The two merged PRs in between do not touch queries. The worker cap is derived from the host's total
memory, not its free memory (src/source/isolate.go workerCaps): query_memory (50%) divided by
lake.limits.query_running (default 4), times 1.5 plus 1 GiB, is the RSS a worker may reach. The worker
reads RUSAGE_SELF Maxrss, a high-water mark, so a worker started from a test binary that has run
many parallel engines may begin near that cap (the cause is likely, not reproduced: the Mac has no Linux Maxrss).
Decided: the test sets one worker slot for its three-file lake, so the cap is four times larger. No
production default changed, no retry or skip.
Built: one line of settings in src/source/mcpstructured_test.go.
Follow-up to consider: a worker's RSS cap could count growth over the Maxrss it started with.

Follow-up done in #1299, below.

## A query worker's memory cap counted what it started with, 2026-12-08 (#1299)

**Asked.** #1299: the worker's memory check compared its Maxrss (a high-water mark) with its cap (`workerCaps` in `src/source/isolate.go`: `query_memory / query_running * 1.5 + 1 GiB`, from the host's total memory). A worker that started high was refused even `SELECT 1` with resource_exhausted (main CI run 48160835455). PR #1298 worked around it in a test by giving it one slot.

**Found.** `capWatch` in `src/source/isolate_unix.go` read `ru.Maxrss` and stopped the statement at `rss >= c.RSS`, and `end` retired the worker at half of the cap by the same number. Maxrss never falls, so whatever the worker had before the statement (its Go heap, a warm worker's earlier statements) counted against the cap of the next one. On a small host with many slots the cap is only a little over 1 GiB.

**Decided.** The cap limits what a statement adds. `begin` takes a baseline of the resident memory; the watch and `end` compare the growth over it (`grown`). Where the system tells the current resident memory (Linux, `/proc/self/statm`, `currentRSS`) that is used, so memory a worker gave back is not counted twice; elsewhere (macOS) the Maxrss peak is the fallback, and its baseline is the peak at the start, so growth past the old peak is still counted. Cap semantics for runaway queries are unchanged: growth of `c.RSS` stops the statement.

**Built.** `src/source/isolate_unix.go` (`usage`, `grown`, `capWatch.base`), `isolate_linux.go` and `isolate_notlinux.go` (`currentRSS`), test `isolate_rss_test.go` (`TestCapWatchCountsGrowthOverBaseline`: baseline of three times the cap, a tiny statement must not be stopped, growth past the cap must be). Failing first: with the old `isolate_unix.go` the test fails with the watch firing five times in 0.5 s. Package changed: `src/source` only (query path: bench and MCP smoke are the coordinator's gate).

**Duplicates seen.** Six tests (`isolate_test.go`, `isolate_warm_test.go`) swap `workerCaps` with the same save, set, restore lines; `capCPU` in `isolate_test.go` is the one helper for the CPU-only case. Not folded here.

With a per-statement baseline, total worker memory is bounded by RLIMIT_AS (1.5n + 4 GiB) and the 256-statement limit, not by retained RSS.

## Tests on the shared build server (owner rule, 2026-12-09)

**Asked.** On 2026-12-08 and 2026-12-09 a memory proof run (#1209) on the shared build server grew to about 204 GB against a 25 GB estimate and filled its disk to 99%, and review gates started short scratch gateways there without an approval. The owner set the rule below on 2026-12-09.

**Rule.** A short scratch test may start on the build server without a new ask only when all of these hold:

- at most 15 minutes;
- at most 2 GB of disk and 4 GB of memory;
- a loopback port only;
- its own scratch folder;
- a small repository;
- killed, and its folder deleted, at the end;
- nothing already running on the host is touched (not the installed binary, not a running gateway, no install step in a checkout);
- the run is reported to the coordinator (what ran, when, and for how long), not named in public text.

2026-12-09 (owner): public text never names the build server or any private host; write 'a Linux test host' or leave it out.

Anything longer or bigger, detached, downloading, or that installs or stops something needs an approved ask that states a disk budget, and the job enforces that budget itself (it stops when its own folder passes the budget or the host's free space falls under a floor). A passed size estimate is a stop signal, and a long job keeps a disk watch.

## build:race:test failed on another task's build in dist/ (#1378, 2026-12-09)

What failed: on PR #1371 (head bffc9168, run 48336572258, 2026-12-09 about 15:30 UTC) `check-full` failed only in `build:race:test` with `FAIL: temporary file left in dist/` (scripts/build-race-test.sh). The PR did not touch the build.

Why: `ahto check` runs tasks in parallel. In the same run, `build`, `ingest-gate:probe` and `write-gate:probe` each ran `scripts/build.sh` into the shared `dist/` (the log shows their `building dist/ahto` lines around the failure). The race test ended with `ls dist/*.tmp.*` and saw a temporary file from one of those in-flight builds, so it failed on another task's work, not on a leak of its own.

Fix (PR #1379): `scripts/build.sh` takes an optional `AHTO_DIST=<dir>` (default `dist`, unchanged for every other caller). `build:race:test` builds, runs its exec loops and checks for leftover `*.tmp.*` files only in its own scratch directory, so a parallel task cannot trip it. The script proves its own check on every run: quiet on an empty directory, failing on a planted `.tmp.` file. `mise.toml` and `ci/checks.json` are unchanged.

### scratch-run.sh: exit 75 is tested and the kill cause comes from the kernel (2026-12-10, #1442)

**Asked.** Two follow-ups from the reviews of #1440 and #1426. The exit 75 path of `scripts/scratch-run.sh` (no kernel memory limit holds and `--mem-watch-only` not given) had no test, and the summary named a memory kill from exit status 137 instead of from the kernel.

**Found.** On a system that is not Linux the script never probes, so the decision could only be tested on a Linux host with every probe failing. A systemd scope loses its cgroup with its last process, so `memory.events` cannot be read after the command ends from outside the scope.

**Decided.** `SCRATCH_RUN_NO_KERNEL_LIMIT=1` (a test hook, like `SCRATCH_RUN_NO_SYSTEMD`) makes every probe fail on any system; the test then proves exit 75, that the command did not start, and that `--mem-watch-only` lets the same run through. On the cgroup v2 path the script reads `memory.events` of its own cgroup after the command and its processes are stopped. On the systemd path a small wrapper inside the scope runs the command as its child and reads `memory.events` before the scope goes. `oom_kill` above 0 gives `cap=memory`; a stderr line says `kernel memory.events oom_kill=<n>`. Status 137 stands in only when the count cannot be read. The summary line format is unchanged.

**Built.** `scripts/scratch-run.sh`, `scripts/scratch-run-test.sh` (the nolimit, watchonly and nooom cases, and an `oom_kill >= 1` assertion on the two kernel paths, which the CI cgroup and systemd jobs of `.github/workflows/scratch-run.yml` run through `SCRATCH_EXPECT_MEM`), `docs/development.md`. Also `scripts/gate-test.sh` (see ADR 0008). Not run on a Linux host: the two kernel paths are proven only by those CI jobs.

### Main red on f520c50f: go test's 10-minute default and a 30-minute job with no margin (2026-12-11)

**Asked.** Main run 48683139188 (#1477, Go 1.27.5 and x/net v0.65.0) was red: `check-full` was cancelled at its 30-minute limit (00:37:11 to 01:09:07Z) and `check` failed. The log shows `panic: test timed out after 10m0s` and `FAIL cli 600.713s`.

**Found.** It was not a cache miss. Both runs used the same runner image (ubuntu-26.04 20261129.15.1), the same plan (36 tasks run), the same `go test -race ./...`, and both restored the `ahto-check` and `go-delta` caches. The same packages were 2 to 4 times slower on main than in #1477's own PR run 48672421440: cli 600.7s (killed) against 321.9s, debug/rewrite 456.8s against 142.3s, function 419.1s against 114.3s, p2p 100.8s against 56.8s, protocol 35.4s against 18.0s. On main the heavy race tasks (test, test:noir, test:plain, build:race:test, vuln, ui, vet, lint) all started within the first minutes; in the PR run ui, the gates and vet ran first and `go test -race ./...` started 12 minutes in. That is CPU contention from task order, not a slower test. The PR run itself took 28m34s of the 30m limit.

**Decided.** Every `go test -race` task in `mise.toml` gets an explicit `-timeout 20m`: 3.7 times the 321.9s the cli package took in the PR run, and twice the default that killed it under contention. The `check-full` job limit goes from 30 to 40 minutes because the measured total (28m34s) leaves no margin and a contended run needs more. A real hang still fails, at 20 minutes.

**Built.** `mise.toml` (test, test:full, test:plain, test:noir, the coverage task) and `.github/workflows/ci.yml` (`check-full` `timeout-minutes: 40`).

### deploy:ansible recursed through the mise uv shim (2026-12-17, issue #1803)

**Asked.** `mise run deploy:ansible` pins `uv = "0.13.12"` in `mise.toml`. On a machine where that uv could not be installed (its install failed the release attestation check on 2026-12-17), mise fell through to the next `uv` on PATH inside the task, which is its own shim. The shim runs `mise`, which runs the shim again: processes until the per-user limit, and every new command on the machine failed. A plain `mise exec pipx:ansible-core@... --` took the same path through `uv tool install`.

**Found.** `ansible_check` in `scripts/deploy-check.sh` only tested `command -v`, which accepts a shim, so nothing stopped the loop. The only installed uv on the affected machine was 0.12.23.

**Decided.** The script resolves uv, yamllint, ansible-lint, ansible-playbook and ansible-galaxy to real binaries outside every mise shims directory before it runs anything (`resolve_tool`, `ansible_guard`), exits 1 naming the missing tool, and drops the shims directories from PATH for its children. The task pins uv 0.12.23, the version that installs with the attestation check on.

**Built.** `scripts/deploy-check.sh` (`ansible-guard` subcommand), `scripts/deploy-check-test.sh` (fake recursing shims first on PATH; refused in well under 5 s with no shim run; real binaries behind the shims pass; one missing tool and a link to mise are refused), `mise.toml` (`deploy:check:test`, uv pin), `ci/checks.json`.

**Unproven.** A real `mise run deploy:ansible` was not run on purpose (it is the loop); whether uv 0.12.23 installs on a clean CI runner with attestation checks on is shown only by the CI run.

### uv's attestation check failed in mise, not in uv (2026-12-22, issue #1810)

Diagram: art-0e2de328a84fb84e9db8 (artifacts/diagrams/uv-attestation-mise.json)

**Asked.** On 2026-12-17 uv 0.13.12 failed the release attestation check in `mise install`, and the pin went back to 0.12.23. Find out whether mise's verifier or uv's provenance is at fault, and move the pin up only to a version that verifies on a clean runner with the check on.

**Found** (all on 2026-12-22, macOS arm64 unless named).

- uv's provenance is good. `gh attestation verify --repo astral-sh/uv` (gh 2.106.1) passed for 0.12.23, 0.13.12, 0.13.17 and 0.14.0, each for macOS arm64 and Linux x64: 8 of 8, signed by uv's own `release.yml`.
- The fault is in the Homebrew build of mise before 2026.12.2. It uses the system TLS library, which stops at TLS 1.2, and `tuf-repo-cdn.sigstore.dev`, where the sigstore trust root comes from, now refuses TLS 1.2. The root does not load, so no attestation can be checked. Source: [jdx/mise #16409](https://github.com/jdx/mise/issues/16409) (opened 2026-12-02), fixed by [#16410](https://github.com/jdx/mise/pull/16410) in mise 2026.12.2.
- The uv version made no difference. In empty data folders with the check on:

| mise | uv 0.12.23 | uv 0.13.12 | uv 0.14.0 |
|---|---|---|---|
| Homebrew 2026.9.12 | fails | fails | not run |
| Homebrew 2026.12.15 | installs | installs | not run |
| official 2026.12.15 | not run | installs | installs |

So the 0.12.23 pin protected nobody: it worked only where that uv was already installed. CI has two versions of mise: the shared action installs 2026.12.9, and the CI image, where the full check runs, had 2026.11.14. The fault is in the macOS build only, so both install uv there.

**Decided.** The check stays on. `min_version` gets a soft minimum of 2026.12.2, which warns; the hard minimum stays 2026.9.0, because a hard stop would block every task on a machine whose other tools install fine. uv moves to 0.13.12, the version first wanted: three weeks old, and tried with both builds of the fixed mise. This corrects the 2026-12-17 section above, which took 0.12.23 for the version that installs.

**Built.** `mise.toml` (soft minimum, uv pin, both comments), RFC 0001, `CONTRIBUTING.md`, and `ci/Dockerfile`: the CI image goes from mise 2026.11.14 to 2026.12.9, the action's version, because the first CI run of this change printed the new warning 63 times. mise 2026.9.12 reads the new form and prints "mise version 2026.12.2 is recommended, but you are using 2026.9.12". Clean-runner proof: CI's `deploy:ansible` check installed uv 0.13.12, though its log does not say that the attestation was checked. A clean Ubuntu 26.04 container (arm64) with mise 2026.12.9 does say it: "verify GitHub artifact attestations", then "verification succeeded overall despite 1 failed attestation method(s)" (one of them named another signer workflow), exit 0, and no version warning.

**Not covered.** CI keeps printing the warning until `ci-image` has built the new image, which it does when `ci/Dockerfile` changes on main. A Mac with the older Homebrew mise cannot install the new pin until `brew upgrade mise`; there `deploy:ansible` stops and names the missing tool.

### Path-only gitleaks allowlists hid every rule in a file (2026-12-17, issue #1823)

**Asked.** `.gitleaks.toml` had three path-only allowlist entries (`.env`, `.cache/`, the Settings key fixture). Check what they hide and shrink it.

**Found.** With gitleaks 8.30.1 (the version `mise.toml` pins), a global `[[allowlists]]` entry that names a path hides every rule's findings in that file, in both `gitleaks git` and `gitleaks dir`, even with `condition = "AND"`. The history scan uses the same config, so the old `.env` comment ("the scan of the git history still covers it") was wrong: a force-added `.env` or `.cache/` file, or a real secret pasted into the tracked fixture, passed `mise run secrets`. An entry with `targetRules`, `regexTarget = "line"`, an exact `regexes` pattern and no path suppresses only that finding.

**Decided.** `.env` and `.cache/` stay path entries (they are gitignored, untracked local files) but `scripts/secrets-tracked.sh`, the first step of `mise run secrets`, fails when `git ls-files` lists `.env`, any `.env.*` except `.env.example`, or anything under `.cache/`. The fixture entry loses its path and becomes `targetRules = ["generic-api-key"]` plus a line regex for `"key": "<dotted.setting.name>"` (lowercase, digits, underscores, dots), which matches all 205 key lines of the fixture.

**Built.** `.gitleaks.toml`, `scripts/secrets-tracked.sh`, the `secrets` task in `mise.toml`.

**Proof (scratch repos, deleted).** A random AWS-style key planted in the fixture's `locked_reason` value and as a `"key"` value is reported by `gitleaks dir` and `gitleaks git`; the unmodified fixture is not. In a scratch repo the script exits 0 with `.env.example` and `docs/.env.md` tracked, and exits 1 naming `.env`, `.env.local` and `.cache/v.json` once they are force-added; 0 again after `git rm --cached`. `gitleaks dir` and `gitleaks git --log-opts=HEAD` on the branch report no leaks.

**Unproven.** The CI `secrets` job itself (it runs the same task); a `.env.*` pattern for nested directories (only the repo root and `.cache/` are checked, as the allowlist paths are root-anchored).

### The full check had no margin left at 40 minutes (2027-01-01)

**Asked.** A run of `check-full` was cancelled at its 40-minute limit on a pull request that changes Go code (run 53123928308, 2027-01-01). Its checks alone had taken 37 min 17 s.

**Found.** Runs of `check-full` from 2026-12-30 to 2027-01-01 that had to run the Go checks again and passed took 18 to 38 minutes, by GitHub's own start and end times: 32, 34, 36 and 38 minutes on four pull requests. The same checks are up to twice as slow on a busy runner. So a run without any fault can be cut off, and a cancelled run keeps no verdict of a check that was still running.

**Decided.** The job limit goes from 40 to 60 minutes: one and a half times the longest run that passed. It is a net for a job that hangs. A test that hangs still ends at the 20 minutes of `go test -timeout`. A higher limit does not make the check faster; that stays open.

**Built.** `.github/workflows/ci.yml` (`check-full` `timeout-minutes: 60`). Diagram: none, one value changes.

### Two packages met go test's 20 minutes (2027-01-02, issue #2186)

**Asked.** Main's `check-full` on 58f07c844 was red because `cli` ran for 1,202 s and `go test` stops a package after 20 minutes. The day after, a pull request's run was green with `cli` at 1,172 s. Find a repair that lasts.

**Found.** The 27 runs of `check-full` of 1 and 2 January that ran the two slowest packages:

| Package | Shortest | Middle | Longest | Over 1,000 s |
|---|---|---|---|---|
| `cli` | 525 s | 753 s | 1,202 s (stopped) | 4 |
| `src/outside` | 531 s | 665 s | 1,199.9 s | 1 |

Both were at the limit in the same run, and that commit's code had passed in its pull request. So this is not one slow package. `cli` took 322 s in the run the 20 minutes were chosen from on 11 December. Its six slowest tests, which are being shortened, are a fifth of its time on a Mac: without them 1,172 s would still be about 930 s.

**Decided.** The task `test` gives a package 30 minutes: one and a half times the run that was stopped, as the job's 60 minutes were chosen. The price:

- A test that hangs is stopped 10 minutes later. In the run with `cli` at 1,172 s the last long package, `src/source`, began by minute 27 of the job, so a hang there would end by minute 57, close under the job's 60.
- Go counts the limit into the key of its test cache, so every package runs again once: in the pull request, and on main if its cache is not taken over. The runs with 71 to 73 of 119 packages run anew took 26 to 36 minutes for all checks. A run of all 119 was not among them.
- A change of `mise.toml` on main builds the CI image again.

Not chosen: `cli` in two parts, because `src/outside` keeps its risk and both parts share the same four processors. Two jobs on GitHub would add processors, and is a piece of work of its own. Raising the limit inside the tests of `cli` would go around the guard on `mise.toml`.

The other tasks keep their 20 minutes. `test:fresh` and `test:cover` also run `cli` whole, but no job on GitHub runs them: there only the task `test` does. The next one to watch is `test:noir`: `src/parse` takes up to 812 s there.

This makes nothing faster. `test` and `test:noir` compete for the same processors; shortening the check stays open.

**Built.** `mise.toml` (task `test`, `-timeout 30m`). Diagram: none, one value changes.

**Measured after it.** The pull request's `check-full` (run 53250885856) ran all 119 packages anew: 36 of 60 minutes for the job, `cli` in 978 s.

### The CI image was cut off at 60 minutes, twice in a row (2027-01-02)

**Asked.** `ci-image` on main's f73804d1 ended as cancelled. Find out why, and whether the checks suffer.

**Found.** GitHub stopped the job at its limit of 60 minutes. The run before it, on 58f07c844 (1 January), ended the same way. The image is built with empty Go caches, so its last layer compiles and tests everything:

| Run | Commit | The job took | Result |
|---|---|---|---|
| 52287234172, 28 December | 733e71ab4 | 34 min | built |
| 53154380942, 1 January | 2252a5139 | 54 min | built |
| 53167385648, 1 January | 58f07c844 | 60 min | stopped while the tests ran |
| 53281930989, 2 January | f73804d1c | 60 min | stopped in the last build, every check had ended |

Nothing hung. In the newest run `check:all` ended after 57 minutes, and the image still had to be built and pushed, which took 4 minutes in the run of 54.

The image in use stays the one of 2252a5139. The checks still pass with it: `check-full` on f73804d1 is green. But it gets older with every stop, so a run compiles more by itself. The weekly build of Monday would meet the same limit.

**Decided.** The job's limit goes from 60 to 90 minutes: one and a half times the run that was stopped, as for `check-full` and for the task `test`. It is a net for a job that hangs. The price: a hanging build ends 30 minutes later. No pull request waits for this job.

Not chosen: to run the job again as it is, because it would end close to the limit once more. To leave the tests out of the image would make the build much shorter, but then the image has no test results, and how much longer the checks would take is not measured. That stays open.

Seen on the way, not changed here: in the newest run `golangci-lint` stopped at its own time limit inside the image, so the lint cache of such an image may not be complete.

**Built.** `.github/workflows/ci-image.yml` (`timeout-minutes: 90`). Diagram: none, one value changes.
