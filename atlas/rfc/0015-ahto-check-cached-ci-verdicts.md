---
kind: rfc
number: 15
title: "ahto check: cached CI verdicts, warm caches and a CI image"
status: accepted
date: 2026-11-26
public: false
summary: "`ahto check` keys each CI check on the git index entries of the files it reads plus its command, tools and salt, stores passes in the local content-addressed store, and CI restores those verdicts, Go's caches only when a check that runs needs them, and later a prebuilt image with warm caches."
---

## Asked

Owner, 2026-11-26: CI takes about 10 minutes, which is still too slow. Build the `ahto check`
that study 0018 proposed, add more layers of cache (Go caches, a Docker base image, cache
whatever can be cached), and use ahto itself to speed CI up.

## Found (CI run of 2026-11-26, 10 min 16 s)

| Step | Time |
|---|---|
| Restore the Go cache (about 1 GB) | 2 min 10 s |
| `mise run ci` | 6 min 15 s |
| Save the Go cache | 1 min 8 s |

Inside `mise run ci`: test 361 s, test:plain 271 s, lint 99 s, test:noir 97 s, vuln 67 s,
mod:verify 64 s, running side by side. Study 0018 found that 82% of package checks over the
last 60 main commits had unchanged inputs, and that every test reran because the test tasks
passed `-count=1` and `-shuffle=on`, which turn Go's test cache off.

## Decided

1. **`ahto check` (src/check).** `ci/checks.json` lists each check: a name, the command
   (`mise run <task>`), the inputs as git pathspecs (named groups such as `@go` reuse a
   list), the caches it needs (`go`, `lint`), an optional `after` order and an optional
   salt (`daily` for vuln, whose database changes without a commit; `commit` for the
   secrets scan, which reads the history).
2. **The key** is the SHA-256 of the check's definition, the platform and the salt, then
   `git ls-files -s` over its inputs: blob ids straight from the index, so a key costs
   milliseconds and needs no file reads. Tool versions are in the key through `mise.toml`
   and `mise.lock`, which are inputs of every Go check.
3. **Only passes are stored**, in the content-addressed store of RFC 0013 (`src/cas`,
   default `.cache/ahto-check`, 64 MiB cap). A check whose inputs have uncommitted or
   untracked changes runs and stores nothing, so a local verdict never covers code that
   is not committed.
4. **The front answers it.** `ahto check` is dispatched in `entrypoint/main.go` before
   anything else. The front links only the standard library and small ahto packages, so
   CI builds it in about 4 s with no module download and no cgo (measured with an empty
   module cache and `GOPROXY=off`). `ahto check` in the engine (cli/check.go) is the same
   code.
   Since 2026-11-26 ahto is one binary and this is `entrypoint/check` (atlas/adr/0008).
5. **Go's test cache works again.** `-count=1` and `-shuffle=on` left `test`, `test:plain`
   and `test:noir`; `test:fresh` keeps them for a run that must not use the cache. Go keys
   a file a test opens by its size and mtime, and a fresh checkout gives every file the
   checkout time, so `ahto check mtime` sets each tracked file to its last commit's time
   first.
6. **CI (.github/workflows/ci.yml):** restore the verdicts (key `ahto-check-<sha>`, newest
   by prefix), build the front, `check mtime`, `check plan` (writes `need_go` and
   `need_lint` to the step outputs), restore Go's caches only when a check that runs needs
   them, `ahto check run`, save both caches even when a check fails. The release build
   (`scripts/build.sh`) is the check `build`, so it is cached too. Pull request caches
   are scoped to their branch by GitHub, so a PR never writes a verdict main reads.
7. **CI image (ci/Dockerfile, .github/workflows/ci-image.yml):** Ubuntu 24.04 by digest,
   mise and every tool of mise.toml, and Go's module, build and lint caches warmed at the
   commit it was built from, pushed to the repository's GitHub container registry on
   changes to tools or modules and weekly. A job in it saves only the cache entries the
   image lacks (`ci/cache-delta.sh`), so the per-run save is small. ci.yml moves into the
   image once the first image is published; until then it runs on the plain runner.
   The first image was published on 2026-11-26 (run 45870816688, 40 min, from 17:48 to
   18:28 UTC), and ci.yml moved into it the same day: `container:` with `packages: read`,
   no mise-action, no `~/go` cache and no warm `go build` step. The cache delta lives in
   `/opt/ci/stage`, keyed by `go.sum`, `mise.toml` and the commit, restored and saved by
   the image's own `/opt/ci/cache-delta.sh`.

## Proof (2026-11-26, on the Mac, a clone of main plus this change)

| Run | What changed | Result | Time |
|---|---|---|---|
| 1 | Go and CI files since the last verdicts | 3 cached, 13 passed, 0 failed | 4 min 51 s |
| 2 | nothing | 16 cached, 0 passed, 0 failed | 0.36 s |

- **Run 1:** `check mtime` set the times of 741 files in 0.63 s. The time is almost all
  `src/source`: 272 s under `test` and 231 s under `test:plain`, run side by side. The
  next largest is `cli` at 52 s.
- **What a run skips:** a docs or UI commit runs no Go check at all, because their inputs
  are not in `@go`. Before this change, every push took 10 minutes.
- **Two failures in an earlier trial were the machine:**
  - The `src/source` git fixtures failed while the Mac's disk was filling up. Both tests
    pass when run side by side.
  - gitleaks flagged the verdict files themselves, because a verdict's `key` field is a
    SHA-256. `.gitleaks.toml` now skips the gitignored `.cache/`.

**On GitHub (2026-11-26):**

- **First run (1aaf049):** 0 cached, 16 passed, `ahto check run` 7 min 5 s, 12 min 14 s in
  all, slower than before because nothing was cached yet.
- **A docs-only commit (0a2e905):** 3 cached, 13 passed, 7 min 23 s in all. 13 checks reran
  because the commit also changed `.gitignore`, which was an input of `@go`. `@go` now leaves
  out the root `.gitignore`, `.gitleaks.toml`, `.dockerignore` and `.env.example`: no Go
  check reads them (the secrets check, whose input is `.`, still covers them).

**The CI image, built locally on arm64:**

- **Size:** 9.43 GB unpacked, 1.93 GB compressed. Inside it: Go's build cache 3.7 GB,
  modules 2.2 GB, mise tools 449 MB.
- **Build time:** about 18 minutes cold, mostly warming the caches.
- **Speed:** `mise run ci` from a clean clone inside it passed in 358 s with no cache
  download. The plain runner spent 2 min 10 s restoring caches and 1 min 8 s saving them
  around its 6 min 15 s run.
- **Delta:** the run left 1.2 GB of Go cache to save. It is that large because the image
  did not yet hold the race test builds; `--continue-on-error` in the warm step fixes that
  on the next build.
- `ci/cache-delta.sh` was tested with macOS and GNU tools.

## Runner disk (2026-11-27)

**Asked:** why does every `check` job fail since 22:24Z, and how can it be made lighter?

**Found:**
- From 22:24Z every `check` run failed: main at 54b60fc, PR #35 twice, #44 and the
  Dependabot branches. Each died in `ahto-check run`, and the runner could not write its
  own log: `System.IO.IOException: No space left on device` in the runner's `_diag`
  folder, so GitHub kept no step log. The last pass was 22:05Z, on #39's branch.
- None of the workflow, the image or the cache caused it. `ci.yml` had not changed. The
  image was the 19:36Z build and the earlier passes ran on it. The restored Go delta was
  52 to 91 MB.
- The disk was simply full:
  - The image is 9.43 GB unpacked (above). Its build of 19:36Z printed a Go build cache of
    5.1 GB, modules of 2.2 GB, mise tools of 465 MB and a lint cache of 55 MB.
  - On top of that, #37 to #39 changed most Go packages, so the run rebuilt them. Three
    race test sets (test, test:plain, test:noir), vet and lint ran at once.
  - The race test binaries of one tag set measured 1.8 GB on the Mac (41 packages,
    largest `cli` 204 MB, `entrypoint` 180 MB, `src/source` 165 MB). Go deletes each test
    binary after its run, so the peak is the binaries in flight plus the new cache
    entries.
- Of the 2.2 GB of modules, libduckdb for five platforms is about 1.1 GB, extracted plus
  zips. A linux job needs only linux-amd64.

**Decided:**
- The job makes room instead of trimming the checks. The runner's preinstalled Android
  SDK, .NET, GHC and tool cache serve no check, so `ci.yml` mounts them into the container
  and its first step deletes them in the background. Then the checks start at once. The
  job's last step prints `df` for `/__w` even when a gate fails, to show how close a run
  comes to the end of the disk.
- The other platforms' libduckdb stays in the image. `go mod tidy -diff` (tidy:check)
  reads every platform's imports, so deleting those modules would make it download them
  again. It would save about 0.9 GB, much less than the runner's own SDKs.
- `-ldflags=-s -w` on the tests was measured too: 165 MB to 130 MB for `src/source`. It is
  not taken, because it changes the test build keys and the cache in the image for a small
  gain.

**Proof:** the run of the disk fix (2026-11-27) passed. Its `df` step showed 3.9 GB free on
`/__w` when the job started and 25 GB at the end, once the runner's SDKs were deleted.

## CI time (2026-11-28)

**Asked:** why does a check run take about ten minutes?

**Found:**
- Runs took 10 min 16 s (2026-11-26), 9 min 51 s (the disk fix) and 9 min 33 s (#35, where
  15 of 16 checks ran again because most Go packages had changed).
- Nearly all of that time is three test packages. Under `test` (race): `src/source` 206.8 s,
  `src/function` 253.6 s, `src/function/derive` 80.7 s. Under `test:plain`: `src/source`
  again, 294.6 s. `test:noir` covers `src/parse` only, so `src/source` ran twice, not three
  times.
- `test:plain` reran every `src/source` test without the `duckdb_arrow` tag, but only six of
  them answer differently without it: they read `duckdb.ArrowBuilt` or call `checkArrow` or
  `checkArrowEncodings` (`TestAgentTools`, `TestFindActivityMatchGit`, `TestFunctionSQL`,
  `TestFunctionResolve`, `TestStreamTimeLapse`, `TestWorkbenchMatchGit`).
- On the Mac (2026-11-28), `src/source` without the tag took 225.6 s whole and 91.7 s for
  those six. The slowest tests: `TestStreamTimeLapse` 68.4 s, `TestFunctions` 27.8 s,
  `TestTreeHistoryMatchGit` 24.5 s, `TestFindActivityMatchGit` 24.2 s, `TestStreams` 10.0 s.
- `src/function` on the Mac (race, 2026-11-28): 101.8 s, `src/function/derive` 31.9 s. The
  slowest: the two `TestRun` (30.1 s and 16.3 s), `TestRunsOutlastRestart` 28.8 s,
  `TestFetch` 19.9 s, `TestTryLeavesNothing` 13.0 s. These run once, under `test`.
- CI has no node, so nothing in CI builds the UI. #35 added a line to
  `docs/development.md` that names the private repository outside a private block. The
  UI's docs build (`stripPrivate` in `ui/app/src/docs-data.ts`) refuses such a line, so the
  UI build on main broke after the merge and CI stayed green.
- The repository became public on 2026-11-28. GitHub gives public repositories a larger
  standard Linux runner than private ones, so the next runs should be faster with no
  change. Not measured yet.

**Decided:**
- `test:plain` runs all of `src/adapters` and only those six `src/source` tests. A new
  `src/source` test that depends on the tag goes in the list in `mise.toml`.
- A new check, `docs:public` (`scripts/docs-public.sh`, awk only), fails on such a line.
  Its pattern is the same as `NEVER_PUBLIC` in `docs-data.ts`. The `docs/development.md`
  line is now in a private block.

**Proof:** `scripts/docs-public.sh` exits 1 on main (`docs/development.md:54`) and 0 with
the fix. `mise run ci` passes on the Mac.

## The UI in CI (2026-11-28)

**Asked:** the UI session, 2026-11-28: Dependabot's xyflow 13 bump (#43) went green and left
main's UI build broken (`canvas.tsx` used names xyflow 13 removed). A UI typecheck and build
in `ci/checks.json` would have caught it.

**Found:**

- `ci/checks.json` had no UI check, and `ci/Dockerfile` set `MISE_DISABLE_TOOLS=node,pnpm`,
  so the image had neither tool. The `check` run of #43 (2026-11-28, run 46123579285)
  passed without ever typechecking or building `ui/app`.
- `mise.toml` already had `ui:setup` (`pnpm install --frozen-lockfile`), `ui:build`
  (`tsc --noEmit && vite build`) and `ui:check` (typecheck and tests), but no task ran
  them in a gate.
- The UI build reads `README.md` and `docs/` (the web app's docs), so those are inputs too.
- `ci-image.yml` rebuilds the image on a push to main that touches `ci/Dockerfile`,
  `mise.toml` or `mise.lock`.

**Decided:**

- One task, `ui:ci`: `ui:setup`, then `pnpm build` (which typechecks) and `pnpm test`.
  It is in `[tasks.check]` too, so `mise run ci` on a laptop runs what CI runs.
- A `ui` check in `ci/checks.json` with inputs `ui/app`, `README.md`, `docs`, `mise.toml`
  and `mise.lock`: a Go-only change keeps its cached verdict.
- The check runs `MISE_DISABLE_TOOLS= mise run ui:ci`, so it works on the image built
  before this change (mise installs node and pnpm on demand) and on the next one.
- The image no longer disables node and pnpm, so they come pinned from `mise.lock`.
- It lands after #50 (the xyflow 13 fix), or its own `check` would fail on main's UI.

**Built:** `mise.toml` (`ui:ci`, and in `check`), `ci/checks.json` (`ui`), `ci/Dockerfile`
(node and pnpm kept).

**Proof:** `mise run ui:ci` passes on main with #50 merged: frozen install, typecheck,
build and 308 of 308 tests.

## The secrets scan reads HEAD's history (2026-11-30)

**Found:** the `secrets` check of three open pull requests failed on 2026-11-30 with one
finding that none of their commits held. CI checks out with `fetch-depth: 0`, which
fetches every branch, and `gitleaks git` runs `git log --all` unless told otherwise. So
each pull request's check scanned every other open branch too. One branch had the public
sample WebSocket key of RFC 6455 (section 1.3) in a test, which the `generic-api-key`
rule matches, and every other pull request failed on it. It also broke the cache key:
the check's salt is `commit` (HEAD), but what it read changed whenever another branch
moved.

**Decided:** the history scan reads the commits HEAD reaches
(`gitleaks git --log-opts=HEAD`). A pull request's check scans its own history and
main's; main's check scans all of main. Each branch is still scanned by its own check,
and the working tree scan (`gitleaks dir`) is unchanged.

**Built:** `mise.toml` task `secrets`.

**Proof:** on main, 397 commits scanned, no leaks. On the branch that holds the sample
key, its own scan still finds both commits, so a finding still fails the branch it is in.
Source: gitleaks 8.30.1 `git` command, whose default log options include `--all`.

## The Go delta filled the cache storage (2026-12-01)

**Asked:** the owner, 2026-12-01: the repository's Actions caches were at 10.13 GB of the
10 GB limit, 147 entries, and needed fixing.

**Found** (`gh cache list`, 2026-12-01 18:20Z): every CI run that needed Go saved a new
`go-delta-<go.sum hash>-<commit>` entry of about 190 MB, pull requests included. 43
entries (7.2 GB) were saved under `refs/pull/N/merge`, which only that pull request can
read, so after its merge they were dead weight. 23 entries (3.6 GB) were main's. At the
limit GitHub evicts the least recently used entries, which can be main's, and those are
the ones every run restores from. The verdict caches (`ahto-check-<commit>`, 81 entries,
31 MB) are small enough to leave.

**Decided:**
- Only a push to main stages and saves the Go delta. A pull request restores main's
  newest entry by prefix (a pull request may read its base branch's caches) and saves
  none. The cost: a pull request that rebuilds many packages rebuilds them again on its
  next push instead of reusing its own delta; it still starts from main's.
- A `prune-cache` job runs after the check on every push to main (also when the check
  failed, since the save runs then too). It keeps main's three newest Go deltas and deletes
  every other `go-delta-` entry. It is the only job with `actions: write`. Three, so a run
  that started before the newest save still finds the entry it restored.
- The existing pull request entries and the older main ones were deleted by hand on
  2026-12-01, the same rule as the job.

**Built:** `.github/workflows/ci.yml` (the two save steps and the job `prune-cache`).
actionlint and zizmor 1.31.1 report nothing.

**To check:** after a day of merges the total stays near 3 x 190 MB plus the verdicts,
and a pull request run logs a cache restore from a `go-delta-` key saved on main.

## Not built yet

- The pnpm store is not warmed in the image, so the `ui` check downloads the UI's packages
  on each run whose inputs changed.

- Faster `src/source` and `src/function` tests. `TestStreamTimeLapse` alone is 68 s, and
  it runs under both `test` and `test:plain`.
- Proof of the job in the image: built 2026-11-26 and checked with actionlint, but no run
  on GitHub yet (it runs on the next push). The module cache is not in the delta: a run
  after a `go.sum` change downloads the new modules until the image is rebuilt, which that
  change triggers.
- Two duplicates found on the way:
  - `scripts/deploy.sh` repeated the two `go build` lines of `scripts/build.sh`. Folded
    2026-11-26: it runs `scripts/build.sh` (atlas/adr/0008).
  - ci.yml's warm `go build` step overlapped the image's warm-up. Removed 2026-11-26 with
    the move into the image.
- Per-package keys inside a check (study 0018's 82% figure is per package; today a Go
  change reruns the whole `test` task, though Go's restored test cache skips the
  unchanged packages inside it).
- `ahto cas gocacheprog` (RFC 0013) as Go's cache in CI, and sharing verdicts between
  members over P2P.

## Update 2026-12-03: merge-markers check

- Asked: fail the gate when a tracked file holds a leftover git merge marker. The merge of
  #478 left a `|||||||` line in a PRD and nothing caught it; #503 removed it by hand.
- Found: no script scanned tracked files for this. `scripts/docs-public.sh` reads only
  README.md and docs/*.md for one pattern; `scripts/public-safety.sh` reads the live sites.
  No file in the repository holds a marker on purpose, so the allow-list is empty.
- Decided: one new script, `scripts/merge-markers.sh`, run by the `merge-markers` task, in
  the `check` gate and in ci/checks.json (inputs `.`, salt `commit`, like `secrets`). It
  matches `<<<<<<< `, `||||||| ` and `>>>>>>> ` at line start with `git grep -I`. The
  `=======` line is skipped because Markdown and RST use it as an underline.
- Fail closed, built and tested 2026-12-03: a `git grep` error (exit 2 or 128, for example
  a corrupt index) makes the script exit 2 instead of 0. A bare marker, a CRLF line end
  and a last line with no newline also match. Tested in a scratch repo (see PR 507).

## Update 2026-12-07: parallel checks and dist/ahto (text file busy)

- Asked: main went red on 2026-12-07 (commit 211d93e1, job check-full):
  `ingest-gate:probe | writeprobe_test.go:224: fork/exec /__w/ahto/ahto/dist/ahto: text file busy`.
- Found: `ahto check run` starts the missed checks as separate processes at once. Three of them
  build dist/ahto: the `build` check (`scripts/build.sh`) and the `write-gate:probe` and
  `ingest-gate:probe` checks, whose mise tasks have `depends = ["build"]` (`rekey:live` too, but no
  gate runs it). Each `mise run` builds on its own, so up to three `scripts/build.sh` write the
  same dist/ahto while a probe execs it. `go build -o` writes an existing target in place (it
  only renames when its work dir is on the same filesystem, which CI's /tmp is not), so the
  write opens dist/ahto while another process executes it: ETXTBSY. Reproduced on a Linux build server
  with two parallel builds and four exec loops: the old script fails ("open dist/ahto-light:
  text file busy" and exec of a half-written file) within 15 rounds.
- Decided: `scripts/build.sh` builds each target to `<target>.tmp.<pid>` in the same directory
  (static, cgo and light branches) and renames it over the target with `mv -f`. A rename swaps
  the directory entry, so a running exec keeps the old inode and no writer ever has the target
  open. Packing and the checksums read the target after the rename. A trap removes the temporary
  file when a build fails.
- Not done, and why: building once for all checks. `needs` in ci/checks.json names caches for
  `plan`, not other checks, and `after` only orders starts: it would make the probes wait for the
  `build` check, but each probe's `mise run` still runs its `depends = ["build"]`, so it rebuilds
  anyway (a Go cache hit, but still a write). Dropping `depends` would break `mise run
  ingest-gate:probe` on a clean checkout. The atomic rename makes the repeated builds harmless.
- Built: the rename in `scripts/build.sh`, `scripts/build-race-test.sh` (the `build:race:test`
  task and check: rounds of two parallel light builds with a different stamped key each, four exec
  loops, the Go work dir on another filesystem when /dev/shm exists; fails on "text file busy").
  Proof on a Linux build server: old script FAIL, new script ok; `mise run ingest-gate:probe` and
  `write-gate:probe` pass together.
- Other writers: `scripts/dev-all.sh` builds to a fixed `$TMPDIR/ahto-dev-gateway` (one dev
  session at a time; not run by any gate), the rest (`build:light`, `rekey-live.sh`,
  `sandbox-image.sh`) build into private temporary directories.

## Update 2026-12-07: parallel checks and src/webui/dist (issue 1163)

- Asked: `check-full` failed at random on unchanged code. `build:race:test` failed with "a build or
  an exec hit ETXTBSY or failed" after the rename fix above, and `vet` failed with
  `src/webui/webui.go:28:2: open src/webui/dist/<file>: no such file or directory` for many files.
- Found: both come from one step in `scripts/build.sh`. Every run emptied `src/webui/dist`
  (`find ... -exec rm -rf`) and copied `ui/app/dist` back (`cp -R`). The `build`, `write-gate:probe`
  and `ingest-gate:probe` checks run it, and `build:race:test` runs it 30 times. So a reader
  (`go vet`, `go build`, which embed `all:dist`: list the files, then open each) saw files vanish,
  and two parallel copies failed against each other (`cp: cannot create directory
  'src/webui/dist/./assets': File exists`), which the race test reported under its generic
  ETXTBSY message. The message hid the cause: the test only grepped for busy, fail and error.
  The binary renames of the update above were sound and stay. The `go vet` run itself writes
  nothing; it is a victim.
- Decided: one function, `sync_webui` in `scripts/lib/webui-sync.sh`, used by `scripts/build.sh`
  and by the test. It never empties the directory: it copies the app to a staging directory
  beside `src/webui/dist`, renames each file into place only when it differs (a reader sees the
  old or the new file), and removes a file the new build no longer has last. Without a built app
  it still clears the directory as before. Not chosen: an `after` order in `ci/checks.json` (it
  orders starts, not ends, and `build` itself is a writer), a lock (readers do not take it), a
  retry in the reader (hides the race, forbidden by the issue). Known limit: a build whose asset
  names changed removes the old names, so a reader that listed them just before can still miss
  one; that happens only when `ui/app/dist` changed between two builds in one checkout, never in
  a fresh CI checkout.
- Built: `sync_webui`; `scripts/build-race-test.sh` gets a first part that runs two parallel
  copies on scratch directories for N rounds with three list-and-open reader loops and then
  checks stale-file removal, and its failure output also greps "cannot" and "no such". The
  second part (ETXTBSY loops) is unchanged.
- Proof (Linux build server, 48 cores, 2026-12-07): the old copy under the new test failed 10 of
  10 runs ("cp: cannot create directory", "reader: ./assets/...vanished"); with the fix the same test passed 10 of
  10 runs (the old copy under the final test failed 5 of 5). A loop that ran `build:race:test`, `scripts/build.sh` and `go vet
  ./src/webui` together with a built app in `ui/app/dist` failed `build:race:test` in 5 of 8
  iterations and `build.sh` once on main.
- Review addition (same day): the `ui` check (`mise run ui:ci`, `pnpm build`) builds `ui/app/dist`
  inside check-full, and Vite empties that directory first. A `build.sh` that started then found no
  `index.html` and, in the first version, wiped `src/webui/dist` under a running `go vet`: the
  likely source of the vet failure that the loop could not reproduce. `sync_webui` now leaves the
  embed directory alone when there is no built app; `mise run clean` empties it. The test removes
  the app before each round and runs `sync_webui` against it with the readers going. Known limit:
  `cp` can still fail or copy a half-written app if it starts while Vite is writing; that fails
  or embeds a partial app in a check binary only, never in a release (fresh checkout, the UI built
  first).

## Update 2026-12-08: TestBuildWithWrapper and the VCS stamp (issue 1168)

- Asked: `TestBuildWithWrapper` (`src/debug/rewrite/toolexec`) failed at random in the `test`
  check, twice on 2026-12-07, with only `--- FAIL` in the log. A rerun passed.
- Found (CI run 47935186760, 2026-12-07): the failing assertion was "second build compiled
  again". Exactly one package was compiled again, the app's `main` package; every dependency
  came from the cache. The go tool puts the main package's build info, including
  `vcs.modified` from `git status --porcelain`, into that package's compile cache key
  (`buildActionID` in cmd/go). The test builds the app several times against the repository
  checkout, and parallel checks write files in the same checkout while `check-full` runs (the
  web app sync of 1163, `dist/ahto` of 1132). When `git status` flipped between the first and
  the last build, the key changed and `main` compiled again. The commit differs on every CI
  run, so no earlier build had the new key cached.
- Why the log said little: a failed cache check printed the whole `-x` log, thousands of
  lines, and the run helpers printed no command or exit code.
- Decided: the test's go builds use `-buildvcs=false`. The test checks that the wrapper keeps
  cache keys stable; the VCS stamp is not what it tests. No retry. Every failed command now
  reports its command line, directory, exit code and combined output (`mustRun`), and a failed
  cache check lists only the compile lines.
- Proof (Linux build server, 2026-12-07, `go test -race -count=1 -run TestBuildWithWrapper`
  in a loop, GOFLAGS as in `mise.toml`, a new empty commit before each run so the main package
  has no cached key, and a neighbour that creates and removes an untracked file in the checkout
  every 0.7 s): main failed 39 of 50 runs, all "second build compiled again"; the same loop
  with the fix failed 0 of 50. Without the neighbour, main passed 50 of 50: the race needs a
  writer in the checkout. Loops with no new commit per run did not reproduce it (the cache
  already held both variants), nor did four loops with a parallel `go build ./...` on another
  GOCACHE.

## Update 2026-12-23: gate files need the owner's yes

Diagram: art-1a378fef76c28609b96d (artifacts/diagrams/gate-files-need-the-owners-yes.json)

- Asked: a change to the files that decide what CI checks should be seen by an owner before it
  merges. The owner chose "a check from main's copy that turns red" (2026-12-22).
- Found (2026-12-22): of the last 150 merged pull requests, 30 changed a gate file (24 `scripts/`,
  10 `.github/`, 10 a mise file, 8 `ci/`, 2 the lint rules; one can count twice). Without
  `scripts/` it is 18.
- Decided: a second workflow, `gate-files.yml`, on `pull_request_target`, which GitHub reads from
  `main`. It checks out only `scripts` and `.github` of `main`, holds a token that can only read,
  and never fetches or runs the pull request's code. `scripts/gate-files.sh` reads the list of
  changed paths, old names of moved files included.
  - No gate file changed: it passes.
  - A gate file changed: it is red until a login that `CODEOWNERS` names for `/.github/` writes a
    comment with the line `gate: yes <full head commit>`. A new commit needs a new yes, and an
    edited comment does not count. Then the failed job is run again
    (`gh run rerun <run> --failed`).
  - It cannot tell (the list is cut, the head moved, the base is not `main`, a tool fails, GitHub
    does not answer): it is red. The list is made against the pull request's base, so the check
    also runs again when the base is changed.
- Gate files: `.github/`, `ci/`, `scripts/`, `entrypoint/check/`, `src/check/`, every mise file,
  `.tool-versions`, and the linters' rules: `.golangci.*`, `.gitleaks*`, `buf*.yaml`,
  `.ansible-lint`, `.yamllint`, `.tflint.hcl`. `scripts/` stays in although it is the largest group, because
  the checks run those scripts.
- Limit: `ui/app/package.json` and `ui/app/tsconfig*.json` stay outside for now, although the
  UI's own checks read them (4 of the last 200 commits under `ui/app` changed one).
- Not chosen: "Require review from Code Owners". The owner's own pull requests would wait for a
  second person, and there is none.
- Next: signed answers (ADR 0091) can replace the comment once a merge uses them. Making
  `gate-files` a required check is a setting the owner decides on after the check has been seen to
  hold one pull request and pass another.
- zizmor refuses every `pull_request_target` (dangerous-triggers), because such a workflow often runs
  the pull request's code with a token that can write. This one has a read-only token, checks out
  only `main` and passes the pull request's number and commit through the environment, so that one
  line carries `# zizmor: ignore[dangerous-triggers]` with the reason. The rule stays on for every
  other workflow.
- Proof (2026-12-23): `scripts/gate-files-test.sh` runs the script against a fake `gh`: held and
  opened, an old commit, an edited comment, a moved file, a cut list, a base other than `main`, a
  failing `jq` or `grep` (red, never a pass), and the lint rule files. Against
  GitHub, read only: #1994 and #1975 are held (they change `mise.toml` and scripts, `mise.toml`
  and `ci/Dockerfile`), #1993 and #1992 pass. The workflow itself first runs after it is on `main`.

## Update 2026-12-23: a test script without its tools is red (issue 2001)

Diagram: art-2a921d0057923f6e341b (artifacts/diagrams/test-scripts-fail-when-a-tool-is-missing.json)

- Found (2026-12-22, in a `check-full` log): `health:probe:test` was green in CI after 93 ms and had
  tested nothing. The CI image has no `jq`, and the script then said "skipped" and ended with 0.
- Why it was not seen: three scripts (`health-probe-test.sh`, `apt-probe-test.sh`,
  `demo-header-check-test.sh`) meant to fail in CI and to skip on a developer's machine, and told the
  two apart by the variable `CI`. `ahto check` gives every check a cleaned environment, so `CI` is
  never set there. That is on purpose: a check must not depend on who started it.
- Decided: a missing tool is a failure everywhere, with the tool's name in the message. The task
  `health:probe:test` brings its own `jq` 1.8.2, as `gate-files:test` does.
- Not chosen: passing `CI` to the checks. It would make a verdict depend on the machine, and one Go
  test (`src/protocol/writeprobe_test.go`) fails on purpose when `CI` is set and no binary is given.
- Looked at and left as they are: `tap-test.sh` (`brew style` runs only where Homebrew is) and
  `scratch-run-test.sh` (one case needs an environment scan the system may not offer). Both say so in the log
  and still run the rest of their cases.
  `deploy-check.sh` goes on without `tflint`, but its task pins it, so CI always has it.
- `gate-files-test.sh` now looks for `edited` inside the brackets of the trigger list. Before, the
  comment on the same line was enough to pass.

## Update 2026-12-23: the gate-files check runs, and was seen to pass, hold and release

Diagram: art-1a378fef76c28609b96d (artifacts/diagrams/gate-files-need-the-owners-yes.json)

- Found: every run of `gate-files.yml` on `main` ended as `startup_failure`, with no job and no log.
  GitHub blocks `pull_request_target` in a public repository until an Actions policy allows it.
- Decided by the owner (2026-12-23): one policy that allows this event for this one workflow file.
  Nothing else changed: the repository's token can still only read by default.
- Proof, on GitHub:
  - passes: #2009 changes no gate file (run 51219972891);
  - holds: #2005 changes six gate files; run 51220556956 failed and named them and the commit;
  - releases: after the owner's yes to that commit the same run passed on its second attempt.
- Known limit: the check sees a GitHub account, not a person. It stops outsiders and mistakes. It
  does not stop a program that writes with a code owner's account. Signed answers (ADR 0091) are
  what can prove a person.
- Required since 2026-12-23, by the owner's decision: `gate-files` stands next to `check` in the
  rules of `main`. Proof: #2011 changed one comment line in `.github/ISSUE_TEMPLATE/config.yml`. With
  every other check green, GitHub reported `BLOCKED` before the owner's yes and `CLEAN` after it
  (run 51227647620, attempts 1 and 2). It was closed without merging.

## 2026-12-29: the tests of the task store run beside each other

Diagram: none (tests only, nothing between parts changed)

- Asked: the Windows build stopped a pull request that did not touch `src/task`. `go test` ends a
  package after 10 minutes, and `src/task` was at 603 s and still going. Its other runs of that day
  took 324 to 383 s; this machine was about half as fast (`src/lake` 9.2 s against 4.1 to 4.6 s).
- Found: 2 of the 164 tests said `t.Parallel()`. Nearly every one opens a store of its own and waits
  for the disk. A longer limit would only have hidden that.
- Built: 138 of the 151 tests that take 20 ms or more run in parallel. Alone stay the two that set the
  environment or the global log, the one that holds a tree of 10,000 tasks to a time limit, and ten that
  sleep a moment and then trust that a watcher has read its place. The lease tokens the helpers remember
  are kept per test: they were kept per session label, and most tests use the same labels.
- Measured on an Apple M4 Pro with other work on it, whole package: 65 s before; 57 s with two at once,
  31 s with four.
- On Windows that alone was not enough: 311 s in the pull request's own run. A run with each test's time, on
  a branch that is not merged, showed that all tests are slow, not one: each makes a new store, and that
  runs every migration, which waits for the disk each time. So a test now starts from a copy of an empty
  store that is made once in a run (`newPath`). `TestNewPathIsANewStore` holds that a copy has the schema
  `Open` makes and that two copies are two nodes.

  | src/task on `windows-2025`, 4 cores | test files on C: (as today) | on D: |
  |---|---|---|
  | before | 429 s | 250 s |
  | in parallel | 306 s | 187 s |
  | in parallel, from a copy | 96 s | 100 s |

  One run of each. With the copy the disk makes no difference any more, so the workflow stays as it is.
