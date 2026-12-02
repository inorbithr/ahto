---
kind: study
number: 34
title: Dependency train dry run on ahto
status: done
date: 2026-12-01
public: false
summary: "Chunk 2 of RFC 0027 measured on a clone of ahto main (0f3b329, 2026-12-01). ahto deps apply --dry-run took the 4 updates past their cooldown, held 3 majors, and applied and checked each update alone and then the batch, in 27 minutes. The two that applied, go-sdk v1.9.0 and pnpm 12.23.0, passed every check. The two npm updates did not apply because of two bugs, both fixed in the same pull request, after which a rerun built a green train of three (go-sdk, pnpm and @xyflow/react) in 9 minutes: the applier looked for package.json when the planner names only the lockfile, and the pnpm parser called typescript 5.4.5 a direct dependency only because typescript 7.0.2 is one, which would have planned a downgrade. Applying takes about 30 seconds. The checks take 6 to 10 minutes, almost all in go test, because a go.mod or mise.toml change touches every Go check."
---

## The question

Chunk 2 of RFC 0027 adds `ahto deps apply --dry-run`. It builds the update train in a scratch
export, applies each update with the ecosystem's own tool, runs the checks whose inputs
changed, and splits a failing batch in halves. Three questions:

1. Does it apply real updates on ahto itself, with no install script and no token?
2. How long does one update take, split into applying and checking, and which checks run?
3. Does its list agree with `go list -m -u all`, `pnpm outdated` and `mise outdated`?

## What we believed

- Applying would be seconds, and checking would be most of the time.
- Selecting checks by inputs would save a lot for npm and actions updates, and little for Go,
  because `go.mod` is an input of every Go check.
- The chunk 1 list would match the native tools, except where the cooldown holds a version
  back.

## Method

- A fresh clone of ahto main at `0f3b329` (2026-12-01), crawled into a scratch lake with its
  own `XDG_DATA_HOME`. Then `ahto deps sync`, `ahto deps outdated --pending`, and
  `ahto deps apply --dry-run --each -o json`, timed with `time -l`.
- `--each` tries every update alone before the batch, so each update gets its own apply time
  and check time. The checks are `ci/checks.json`, run by `ahto check` with as many jobs as
  CPU cores.
- On the same clone: `go list -m -u all` (direct modules), `pnpm outdated` in `ui/app`,
  `mise outdated` and `mise outdated --bump`.
- One run of each, on a laptop with other work on it. The times are a rough guide, not a
  benchmark.

## Result

### The plan (2026-12-01)

- `deps sync` took 10.3 seconds for the Go proxy, npm, `git ls-remote` and `mise ls-remote`.
- `deps outdated` listed 7 updates now and 19 with `--pending`. The 12 pending ones clear their
  cooldown between 2026-12-01 and 2026-12-08, for example `@types/node` 26.6.7, `vite` 8.4.0,
  `github/codeql-action` v4.39.5 and `jdx/mise-action` v5.4.0.
- The train had 4 candidates: `modelcontextprotocol/go-sdk` v1.8.0 to v1.9.0, `pnpm` 12.9.1 to
  12.23.0, `@xyflow/react` 13.0.2 to 13.0.3 and `typescript` 5.4.5 to 5.9.3.
- 3 majors were held as their own items: `go-libp2p` to `v6.0.23+incompatible`, `node` 24 to
  26, and `typescript` to 7.0.2.

### Each update alone

| Update | Apply | Checks | Checks run | Result |
|---|---|---|---|---|
| Go go-sdk v1.8.0 to v1.9.0 | 40.3 s | 603.4 s | 14 of 18 (no proto or ui) | pass |
| mise pnpm 12.9.1 to 12.23.0 | 30.5 s | 503.8 s | all 18 | pass |
| npm @xyflow/react 13.0.2 to 13.0.3 | 0.03 s | none | none | did not apply (bug 1) |
| npm typescript 5.4.5 to 5.9.3 | 0.04 s | none | none | did not apply (bug 1), and should not have been planned (bug 2) |

- In the go-sdk trial, `test` took 602.9 s, `test:plain` 356.7 s, `vuln` 192.8 s, `lint`
  121.2 s, `test:noir` 124.9 s, `build` 93.3 s, `vet` 87.3 s, `secrets` 57.6 s and
  `mod:verify` 48.5 s. The checks run in parallel, so the trial took as long as `test`.
- The pnpm trial ran every check, because `mise.toml` is an input of every check, including
  `ui` (123.7 s) and `docs:public` (4.1 s).
- The batch of all four took 26.8 s to apply and 393.4 s to check, and passed. The final train
  (go-sdk and pnpm) then checked in 0.4 s, all from the check cache.
- The whole run took 1,632 seconds (27 minutes), with a peak resident size of 5.0 GB, almost
  all of it in `go test -race`.
- The export had a commit per update with only the expected files changed. No `node_modules`
  folder was created and no install script ran. The checks ran with `CI=true` and without
  `GITHUB_TOKEN` (the tests prove that part).

### The two bugs, fixed in the same pull request

1. **The npm folder.** The planner names an npm update by its lockfile
   (`ui/app/pnpm-lock.yaml`). The applier looked for a `package.json` path, found none, and fell
   back to the repository root, which has no lockfile. It now takes the folder of either file.
   Run by hand in that folder, `pnpm update --lockfile-only --ignore-scripts
   @xyflow/react@13.0.3` changed one line in `package.json` and 18 in `pnpm-lock.yaml`, in
   0.15 s, with no install.
2. **A transitive version called direct.** `ui/app` names `typescript` 7.0.2. The lockfile
   also has `typescript` 5.4.5, only as a peer of `@typescript/vfs`. The pnpm parser marked
   both as direct because it compared names only, so the planner proposed 5.4.5 to 5.9.3 and
   held a "major" 5.4.5 to 7.0.2. `pnpm update typescript@5.9.3` in `ui/app` would have moved
   the project's own `typescript` from 7.0.2 down to 5.9.3. The parser now compares the
   version each project resolves too. After the fix, both typescript lines are gone from the
   plan and `@xyflow/react` remains.

### After the fixes

The same clone and lake, rebuilt, recrawled and run again without `--each`:

- The plan now has 3 updates in the train and 2 held majors (`go-libp2p` and `node`). Both
  `typescript` lines are gone.
- One batch trial of go-sdk, pnpm and `@xyflow/react`: 29.1 s to apply, 513.8 s to check, every
  check passed. No breakers.
- The whole run took 545 seconds (9 minutes), with a peak resident size of 4.7 GB. `test` took
  513.4 s, `test:plain` 285.8 s, `vuln` 116.1 s and `ui` 96.8 s.

### Against the native tools (2026-12-01)

- **Go.** `go list -m -u` on the direct modules (5.8 s) listed go-sdk v1.9.0, libopenapi
  v0.45.2 and a newer pseudo-version of `genproto/googleapis/api`. ahto agrees on go-sdk. It
  holds libopenapi at v0.45.0 until 2026-12-06 by the cooldown, and v0.45.2 is newer still and
  younger. It skips pseudo-versions on purpose. `go list` does not report the libp2p
  `+incompatible` tag, and ahto should not either: that is a planner finding (below).
- **npm.** `pnpm outdated` in `ui/app` listed 9 packages. All 9 are in ahto's list: 8 still in
  their cooldown and `@xyflow/react`. The `typescript` 5.4.5 line was the parser bug above.
- **mise.** `mise outdated` listed node 24 to 24.23.0, a refresh inside the `24` prefix.
  `mise outdated --bump` listed pnpm 12.9.1 to 12.23.0 and node 24 to 26. ahto matches the
  `--bump` view. The in-prefix refresh is what `mise lock` records, so ahto does not list it as
  an update.

## What it means

- Applying is cheap: 30 to 40 seconds for a Go or mise update, under a second for npm. The
  checks are the cost: 6 to 10 minutes on this laptop, set by `go test -race`.
- Selecting checks by inputs saves little for Go and nothing for mise, because `go.mod` and
  `mise.toml` are inputs of every Go check. It saves the most for npm (only `ui` and `secrets`
  read `ui/app`) and actions (only `secrets`). Splitting a failing batch in halves costs one
  full check run per step, so a red batch of N updates costs about log2(N) more runs.
- `--each` doubles the run to measure each update. The train itself does not need it: the
  batch passed, and the cache made the final check free.
- Two planner findings for chunk 1, both from this run:
  - The pnpm direct-version bug (fixed here).
  - `go-libp2p` is planned as a major to `v6.0.23+incompatible`. That tag is an old
    pre-modules release, not a successor of the module ahto uses. The Go reader should skip
    `+incompatible` versions when the module in use has a `go.mod`. Fixed on 2026-12-02 in
    `planWant` (src/depwatch/plan.go): a Go dependency not already on a `+incompatible`
    version never plans one. `TestPlanIncompatible` covers it (issue 290).
- Chunk 3 (the GitHub App writer and the rolling pull request) can take the train as it is.
  The dry run already gives it the commits, the breakers and the held majors.
