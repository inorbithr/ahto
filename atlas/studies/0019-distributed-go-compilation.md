---
kind: study
number: 19
title: Distributed Go compilation, first look
status: running
date: 2026-11-26
public: false
summary: "A cold ahto engine build (17.85 s) already runs at its critical path (1.01x), so more machines cannot shorten it; the gain is a shared, verified Go build cache through GOCACHEPROG, which ahto lacks the store and peer fetch to offer. A real code edit takes 3.7 s, half of it the link."
---

## Where this comes from

- The ahto R&D session works in a separate local repository, `ahto-prototypes`. Nothing in it is
  imported by ahto or deployed. Its first study was handed to this session on 2026-11-26.
- This copy keeps the findings, numbers and decisions. Local paths, raw lake query output,
  action graphs and traces stay in the R&D repository. They name local paths and private
  packages and are not to be published.
- The source documents are the R&D report 0001 (distributed Go compilation), proposal 0002
  (a GOCACHEPROG helper backed by a peer's store), the experiment backlog, and experiment 0001
  (build baseline). All are dated 2026-11-26 and are `public: false`.

## What was asked

The R&D charter's first assignment:
- Can ahto help spread Go compilation across machines, using hooks the Go toolchain already has?
- Use ahto itself to read the Go toolchain's source.
- Deliver a report, a ranked backlog of experiments and the smallest experiment that could show
  a measurable gain.
- Do not fork the compiler unless the hooks prove too weak.

## Method

- **ahto as the instrument.** Read-only queries on a local lake of golang/go: 74,815 commits,
  fully parsed. The analysis tree is `release-branch.go1.27` at commit `7c2c79927e4f`
  (2026-11-24, 15,654 files). Tags have no `tree_files` rows, so the tag `go1.27.4` itself could
  not be used (gap 2 below).
  - Package size: `symbols` joined to `tree_files`.
  - Callers of the go command's build cache: `calls.import_path` with `caller_idx` to `symbols.idx`.
  - Churn of each hook file: `path_changes`, overall and over the last 3 years.
- Every claim about a hook was also read in the go1.27.4 source.
- **Baseline (experiment 0001).** An isolated clone of ahto at `2aeba55a68f7`, built 5 times each
  way: cold (fresh `GOCACHE`, output binary deleted), warm, and after a one-comment edit.
  - engine: cgo with DuckDB, `-tags duckdb_arrow`.
  - cli: `CGO_ENABLED=0`.
  - Each build ran with `-debug-actiongraph` and `-debug-trace`. A small script reads each action
    graph for the time per tool, the critical path (the longest path over `Deps`, weighted by
    each action's duration) and the parallelism (work divided by wall time).
  - Machine: Apple M4 Pro, 14 cores, 48 GB, macOS 27.0.1, go1.27.4. **It was shared**: load1 was
    22 to 40 during the runs. The absolute numbers are pessimistic; the ratios hold.

## Found

### 1. The build already runs at its critical path

Engine (cgo), n=5, medians with min and max:

| | Value |
|---|---|
| Cold wall | 17.85 s (16.40 to 24.96) |
| Warm wall | 0.54 s (0.53 to 0.97) |
| One-comment edit | 0.73 s (0.69 to 1.01): 1 compile of 0.18 s, no relink (a best case) |
| Real code edit (supplement, n=5, load1 17 to 38) | 3.73 s (3.10 to 4.30): 5 actions, compile about 0.9 s, link 1.8 s of linker CPU, critical path 3.2 s |
| Total action time, cold | 135.8 s: compile 120.4 s, link 1.5 s CPU, cgo 2.5 s, cc 2.2 s |
| Actions run | 1,050 of 2,046 |
| Critical path | 16.6 s against an action-graph wall of 16.8 s (1.01x) |
| Parallelism | 8.3 on 14 cores |
| Top of the critical path | `goccy/go-json/internal/encoder/vm` 3.1 s, the engine link 3.0 s, `arrow-go/v18/arrow/array` 1.5 s |
| Max RSS | 1.08 GB |
| cli (no cgo), cold and warm | 2.51 s and 0.18 s (its edit rows are a no-op: the cli does not import `src/parse`) |

- Wall time is almost exactly the critical path, so more cores, local or remote, cannot shorten it.
- Only two things can: a cache hit that skips the chain, or shorter links in it (a faster
  compile of one package, or a faster link).
- The edit loop: a comment-only edit does not relink, so its 0.73 s is a best case. A later run
  the same day changed one error string inside `parse.Run`, which is too large to inline. The
  object changes but the export data does not, so one package recompiles and the binary
  relinks. That real dev loop takes 3.73 s, and **the link is about half of it**. The cache does
  not help there; a faster link would (backlog 0009). It is still a smaller cost than a cold
  build (17.85 s; the supplement's cold median was 18.87 s, within the load noise).
- What costs time is a cold cache: a new clone, a new machine, a CI runner, a Go upgrade, or a
  branch switch that touches deep dependencies. Cold is 33 times warm.
- A trap found on the way: a fresh `GOCACHE` is not enough for a cold measurement. When the
  previous binary is still on disk with a matching build ID, the go command skips the link. The
  first 5-run set had no link step and was discarded.

### 2. GOCACHEPROG is the hook to use; no compiler fork

| File (Go source) | Commits in 3 years | Reading |
|---|---|---|
| `cmd/go/internal/cacheprog/cacheprog.go` (protocol types) | 7 in total | Stable. Build on it. |
| `cmd/go/internal/cache/prog.go` (client side) | 11 | Stable. |
| `cmd/go/internal/work/exec.go` (action IDs, `-toolexec` call sites) | 132 | Changes about weekly; use only its flags. |
| `cmd/link/internal/ld/lib.go` | 88 | Busy; do not patch the linker. |
| `cmd/compile/internal/gc/compile.go` (backend queue) | 18 | Fairly stable, but internal. |

- GOCACHEPROG is a JSON-lines protocol that replaces cache storage without touching the compiler.
  Its one protocol change since it landed in 2024-12 dropped `Request.ObjectID` on 2025-02-13.
- The go command calls the cache in 59 places, 33 of them in `work/exec.go`, all through
  `cache.Default()`. So a GOCACHEPROG helper sees all cache traffic, including test results and
  cgo outputs.
- The compiler's SSA backend is the largest part of the toolchain (`cmd/compile/internal/ssa`:
  125 files, 6,293 functions, 337,736 function lines). `-c` already runs it in parallel within
  one package; each package's frontend and the final link stay serial.

### 3. Existing helpers (no need to reinvent)

- tailscale/go-cache-plugin (S3, server mode), platacard/cacheprog (S3, MinIO, HTTP),
  richardartoul/gobuildcache (S3 Express, latency-sensitive, no GC), saracen/gobuildcache (Go CDK),
  vearutop/gocacheprog (local disk plus HTTP). Looked up 2026-11-26.
- Bazel rules_go with the Remote Execution API does full remote execution, but needs hermetic
  toolchains and a move of every Go repository to Bazel.
- They all share a cache through a blob store. None covers a local-first, peer-to-peer team
  without a central server; none checks a body against its OutputID on read; none limits who may
  write.

### 4. Cache poisoning

- The go command trusts whatever the cache returns for an ActionID, and does not re-check a
  GOCACHEPROG `DiskPath`. A broken or malicious writer poisons every reader.
- Rules for any helper: check `sha256(body) == OutputID` before returning `DiskPath`; accept puts
  only from an allow list of writer keys; store ActionID to OutputID signed by its writer; treat
  two trusted writers that disagree on one ActionID as a determinism finding.

### 5. Remote compile and cgo

- `-toolexec` sees every compile, asm, cgo and link call. A remote compile has to ship the
  sources, the import config, every dependency's export data and the exact toolchain, then bring
  the object back before the next package starts. On a build that is one chain of such round
  trips, it only pays on a few long packages on an idle, faster machine.
- cgo needs clang, SDK headers and the C toolchain to match. Keep it local.

## What ahto has and lacks for this (proposals, not changes)

| Gap | Evidence | Needed for |
|---|---|---|
| 1. Parse a snapshot tree without its history | The candidate query in `src/parse/run.go` (line 59) reads `file_versions`; a `--depth 1` crawl parsed 0 blobs (2026-11-26) | any build question on a fresh repo |
| 2. A tree index for tags | `tree_files` has rows for branch heads only; the tag `go1.27.4` has 0 | pinning an analysis to a release |
| 3. A package model (build tags, imports by package) | parse tables are per blob (RFC 0004) | remote compile, speculative compile |
| 4. One content-addressed store | five content-keyed caches exist already; unify them before adding a sixth | the shared cache |
| 5. Peer content fetch | P2P is libp2p membership only, no content fetch, no DHT | the shared cache across peers |
| 6. Remote execution | none, and the gateway has no auth | remote and speculative compile |

## Decided (by the R&D session, 2026-11-26)

- **Continue, in the cache direction. No compiler fork, no Bazel, no remote compile now.**
- Next is R&D experiment 0002: a GOCACHEPROG helper on a second machine that reads from a
  content-addressed store on the first, over local disk plus HTTP on the LAN, with a
  loopback or LAN-only bind and verification on read.
  - Passes if a cold build on machine B, against a store that machine A already filled for that
    commit, takes at most 25% of B's own cold wall time at 2 ms RTT or less, with a
    byte-identical binary.
  - Fails on time, on any OutputID mismatch, or on a different binary.
  - It reads vearutop/gocacheprog and tailscale/go-cache-plugin first and adds only
    verification if one already fits.
- Backlog after it: latency sensitivity (0003), cross-host determinism (0004), a poisoning drill
  (0005), remote compile of the 3 longest packages (0006), `-c` for the long packages (0007),
  speculative compile on push (0008), and a faster link for the engine's dev loop (0009: the
  internal linker against `-linkmode=external`, or a newer system linker for the cgo part, must
  cut the code-edit wall by at least 25% with a binary that behaves the same).
- ahto is not changed until 0002 shows the gain. If it does, the R&D session sends this session an
  RFC for one content-addressed store (folding in the five caches) with peer content fetch over
  the existing libp2p membership, with the helper as its first client.

## In ahto

- Gap 1 (parse a snapshot without its history) is done: commit 3687d35, section below.
- Gap 2 (a tree index for tags) is done behind a setting: commit 223d5a3 plus a fix, section
  below.
- Backlog 0009 (faster link) gave a quick win: `scripts/dev-all.sh` links without DWARF (the
  `go run` tasks already did), section below.
- Gaps 4 and 5 (one content-addressed store, peer content fetch) wait for R&D experiment 0002
  on two real machines. Its loopback run passed, 0003 showed prefetch fixes the delay, and the design is RFC 0013 (sections at the end).

## Follow-up: parse on a shallow snapshot (2026-11-26)

A `--depth 1` crawl parsed 0 blobs: `candidatesQuery` in `src/parse/run.go` read only `file_versions`, which a shallow crawl does not fill. It now also takes the `.go` blobs of `tree_files` (written by Derive for every crawled ref tip) that no `file_versions` row has, so a fully crawled lake gives the same candidates as before. A blob taken from `tree_files` has no scan, so it is never marked generated. Test: `TestRunShallowSnapshot` in `src/parse/run_test.go`.

## Follow-up: tree_files for tags (2026-11-26)

- **Asked.** Gap 2: an analysis pinned to a release tag found no `tree_files` rows, because Derive
  wrote them for selected refs and the head tree only.
- **Built (commit 223d5a3, from the R&D session).** A setting `lake.derive.tag_trees` (off by
  default). When on, Derive also lists the root tree of every tag the crawl did not select,
  when the lake already has the commit it points at (an annotated tag by its peeled id). A
  release tag is usually reachable from a branch, so no fetch is needed. Test:
  `TestTreeFilesOfUnselectedTags` in `src/query/derive_test.go`.
- **Found in review.** A fork's tag can point at a commit the lake has from another
  repository, while the fork's own mirror lacks it: the crawl does not fetch an unselected
  tag. `git ls-tree` then fails with "not a tree object", and that error stopped the whole
  Derive, on every later sync.
- **Fixed.** The roots query carries a third column, true when only an unselected tag asked
  for the root. When `ls-tree` fails on such a root, Derive skips it and goes on; a failure on
  a selected ref or a head tree still stops Derive, as before. Test:
  `TestTagTreesSkipCommitMissingFromMirror` (a fork reset behind its source, with a tag on a
  commit only the source crawl fetched). It fails without the fix and passes with it.

## Follow-up: backlog 0009, a faster link (2026-11-26)

- **Asked.** Backlog 0009: cut the engine's code-edit wall by at least 25% with a binary that
  behaves the same.
- **Measured.** One real code edit in `src/parse`, warm cache, n=3 per flag set, load1 10 to 14,
  engine with `-tags duckdb_arrow`:

  | Link flags | Edit to binary |
  |---|---|
  | default (with DWARF) | 6.50 to 6.94 s |
  | `-w` (no DWARF) | 3.07 to 3.19 s |
  | `-s -w` | 2.87 to 3.53 s |
  | `-linkmode=external` | 6.6 to 8.0 s |
  | `-linkmode=external -w` | 3.1 to 5.3 s |

- **Found.** Writing DWARF is about half the link. The external linker gives no gain. The go
  command already links without DWARF for `go run` (`cmd/go/internal/run/run.go` sets
  `OmitDebug`, which `work/gc.go` turns into `-s -w`) and for `go test` when it does not keep
  the binary (`test/test.go`). So the `mise run` tasks were already on the fast path, and
  `scripts/build.sh` already used `-s -w`. Only a plain `go build` paid the full link:
  `scripts/dev-all.sh` and a developer's own builds.
- **Decided and built.** `scripts/dev-all.sh` builds with `-ldflags=-w`: an edit goes from about
  6.7 s to 3.1 s there, which passes 0009's bar. Commit 7b9a32b first also added `-w` to the
  `go run` tasks; that was a no-op and was taken out again the same day. `-w` is not put in
  `GOFLAGS`, so an IDE or a debugger running under the mise environment keeps its debug info.
  A developer who builds the engine by hand gets the same gain with `go build -ldflags=-w`.

## Experiment 0002 result, loopback (2026-11-26)

- **What ran.** The R&D session built a GOCACHEPROG helper that reads a content-addressed store
  over HTTP, checks `sha256(body) == OutputID` on every get, and treats a mismatch as a miss.
  Both "machines" were one Mac with the store on 127.0.0.1, and the helper injected network
  delay itself. So this does not prove a LAN run.
- **Numbers.** Median cold engine build 23.42 s locally, 4.89 s through a store another build
  had filled: 21% (every pair 17 to 23%). With injected delay per get:

  | Delay | Cold build through the store | Share of local cold |
  |---|---|---|
  | 0 ms | 2.74 s | 12% |
  | 2 ms | 4.08 s | 17% |
  | 10 ms | 9.26 s | 40% |
  | 20 ms | 14.80 s | 63% |

- **Verdict.** The pass bar (at most 25% at 2 ms RTT or less, byte-identical binary) holds: the
  engine binary had the same sha256 in all 25 builds, with 0 verification failures. It fails
  from about 10 ms, because the go command makes about 2,400 gets one after another, so the
  wall grows linearly with delay. Next is prefetching or batched gets (backlog 0003).
- **Found.**
  - About 908 MB is fetched per cold engine build.
  - The go command does not check the `DiskPath` body on a get; the helper has to.
  - The link is never cached, so it is always paid locally (backlog 0009 still matters).
  - 40 cgo lookups missed on the first run on the reading side only. Cause not verified.
  - A tamper drill (10 flipped objects) was caught, treated as misses and rebuilt to the same
    hash.
  - A hash check does not stop a poisoned ActionID to OutputID binding. A real version needs
    an identity per peer and signed bindings (section 4 above).
- **Next.** A real two-machine run, which needs a second machine. Gaps 4 and 5 (one store, peer
  content fetch) are still waiting for that run.

## Experiment 0003 result, loopback (2026-11-26)

- **What ran.** Same setup as 0002 (one Mac, injected delay). It compared per-key gets with one
  round trip per get plus a prefetch from a manifest keyed by commit, platform, toolchain and
  flags.
- **Numbers.** Median cold engine build at 2, 10 and 20 ms: per-key 3.37, 8.93 and 14.72 s
  (4.4 times from 2 to 20 ms); one round trip with a 32-wide prefetch 3.25, 2.79 and 3.51 s
  (1.08 times); 128-wide 3.11, 3.51 and 2.91 s. Same binary sha256 in every build, 0 verify
  failures.
- **Cause.** In-flight lookups are bounded by `-p`, and per-key gets need two round trips each.
- **Not checked.** A real LAN, and prefetch waste when a build drifts from its manifest.
- **Next.** The design is RFC 0013 (`atlas/rfc/0013-one-content-addressed-store-and-peer-fetch.md`).

## RFC 0013 phase 1 on main (2026-11-26)

- **What landed.** The local store `src/cas` and the GOCACHEPROG helper
  (`ahto cas gocacheprog --dir DIR`), as commits c803ef5 to b5e6a7a. The full `mise run ci`
  passed on the rebased branch. Two lint fixes were found in review: gofmt in the helper's
  test, and errcheck on `os.Unsetenv` in `cli/cas_test.go`.
- **What it gives (one run each, core-125b's measurement in RFC 0013).** A cold build with
  the helper took 28.8 s, against 23.0 s plain. With a warm store and an empty GOCACHE it
  took 2.6 s, and the binary was byte-identical. So it helps only where GOCACHE starts empty:
  CI, the server, a fresh clone. On a developer Mac with a warm GOCACHE it adds nothing yet.
- **What is left for build speed, in order.**
  1. Peer fetch, RFC 0013 phases 2 to 5. Without it the store helps only the machine that
     filled it.
  2. Batched gets or a manifest prefetch (backlog 0003). Per-key gets fell apart from 10 ms.
  3. The 25% cold-build overhead of the helper. Measure it again with the in-place decode
     (b5e6a7a) before changing anything.
  4. A real two-machine LAN run, still not done.
