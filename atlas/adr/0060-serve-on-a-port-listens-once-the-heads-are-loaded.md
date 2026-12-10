---
kind: adr
number: 60
title: ahto serve on a port listens once the heads are loaded
status: accepted
date: 2026-12-04
public: true
summary: "ahto serve on a port listened as soon as the manifest loaded, so the first calls shared the machine with the whole warm-up and the first explain_symbol took 9.4 s. It now listens once the heads of the first manifest are loaded (each repository's head, default branch chain, head_reach and Rust rows), capped by --warm-wait. Waiting for the whole warm-up was measured and rejected: the port opened after 23 s."
---

## Context

`Server.Start` loads the manifest and warms in two parts. `warmHeads` resolves each
repository's head and loads its default branch chain, `head_reach` and the Rust rows.
`warm` runs the security scans and builds the code and search indexes. Both ran after
`ahto serve` had opened its port, so the first calls ran beside all of it.

Measured on a laptop with a lake of 10 repositories, first calls on the ahto repository
after a restart (RFC 0043, Status log 2026-12-04):

| | Listen at once | Listen after the whole warm-up | Listen after the heads |
|---|---|---|---|
| Port opens after start | at once | 23.4 s | 2.5 to 2.6 s |
| First explain_symbol | 9,415 ms | 3,195 ms | 6,328 to 6,466 ms |
| Last of five first answers after start | | 31.1 s | 19.5 to 25.5 s |

Repeat calls answered in 1 to 5 ms in every setup.

## Decision

- `source.Server.Warmed()` returns a channel that closes when `warmHeads` of the first
  manifest ends, at once when there is no lake, and on `Close`. It logs
  `source: heads ready` with the time it took.
- `ahto serve` on a port waits for it before it listens, for at most `--warm-wait`
  (`AHTO_WARM_WAIT`, default 2m). `0` listens at once. When the cap passes it logs a
  warning and listens anyway. A stop during the wait exits cleanly.
- `ahto serve --stdio` does not wait: the agent that started it is already waiting on it.
- The security scans and the code and search indexes keep warming after the port opens.
  Later manifests warm beside the calls, as before.

## Consequences

- A client that connects in the first seconds after a restart is refused until the heads
  are loaded, so health checks and agents need to retry for a few seconds.
- Every answer that reads the default branch head has it once the port opens. The first
  calls are slower than after the whole warm-up because they run beside the scans and
  index builds; the answers still arrive 6 to 12 s sooner.
- Running the rest of the warm-up at a lower share of the machine while calls run is left
  open (RFC 0043 follow-up).
- A repository whose head does not resolve (its default branch points at a commit the lake
  does not have and it has more than one crawled tip) does not stop the warm-up (added
  2026-12-04). `Engine.WarmHeads` used to return at the first such repository, so every
  repository sorted after it, and the Rust rows, were left to the first calls, and the
  rows inherited from the previous lake version stayed in memory. It now walks every
  repository, returns their errors together and drops the inherited rows; `warmHeads` logs
  the error as a warning and goes on to the Rust rows.
  `TestWarmHeadsFailingRepoDoesNotStopOthers` fails on the old code and passes on the new.

## Status log

- 2026-12-10: `warmHeads` logs one info line per repository and step (`source: head load step`: `step` is
  `resolve_heads`, `chain`, `head_reach` or `rust`, plus `repository` and `took`) and one `source: head load steps`
  line per start with the total and the per-step sums. They measure where the demo's restart time goes before any
  cache is built (#1427, #1422). No behaviour change; the graph load is inside `chain` and `head_reach`.
- 2026-12-10: the `rust` step also logs `rust_lock_wait`, `rust_count` and `rust_derive` per repository (and their sums in
  the summary line), and a tree with no `.rs` file no longer reads `parse_status` (Study 0007, "Why the Rust head-load step
  cost 38 to 48 s", #1427, #1429).
- 2026-12-10: the demo's first restart with these lines showed two defects, both fixed. (1) The summary's `took`
  (127403 ms) equalled the rust step's sum while `heads ready` said 145219 ms: `warmHeads` reuses `start` per
  phase, so the total ran from the rust phase; it now runs from the start of the head load (`loadStart`,
  `src/source/source.go`). (2) One `head_reach` line named a repository by its id: `Engine.revOids` opens the
  repository with `DisplayName: id`, and `Engine.Repo` stored that over the real name in `names`
  (`src/query/browse.go`); it now keeps a real name, and a repository no call has named is logged as
  `(unnamed repository)`, never an id. `TestHeadLoadStepsLogged` asserts total >= sum of steps and that no
  line names an id (#1427).
- 2026-12-10: the Rust rows are kept across a restart (#1429, refs #1441, Study 0007). Asked: the demo's restart on
  main eba14560 (which has the lines above) loaded the heads in 128.8 s, of which the Rust step was 112.6 s
  (`rust_lock_wait` 0.005 ms, `rust_count` 1.1 s, `rust_derive` 111.4 s); per repository linux 42.4 s, ahto 38.1 s,
  node 31.6 s, the repositories without a `.rs` file 50 to 280 ms. So the cost is `rust_derive` on a head that did
  not change. Found (code read 2026-12-10): the rows of `rustHiddenSQL` (hidden files, re-exports, inline modules,
  items private to their module) depend only on the head tree's `tree_files` and on the parse of its `.rs` files,
  and `rustHiddenFor` answers "ready" only when every `.rs` file is parsed, so they are fixed once ready. Decided
  and built: `rust-<hash>.bin` in `<lake>/warm/`, one file per repository (`src/query/keptfile.go`: magic,
  format version `rustFileVersion`, lake schema version, repository id, snapshot id, the tree id and the (path,
  item) rows, CRC32, written through a temporary file and a rename). `WarmRust` reads it first; a hit fills the
  repository's row cache and skips the derive (`rust_kept` step, and `rust_lock_wait`, `rust_count` and
  `rust_derive` are 0); a miss derives, and when the tree is ready writes the file (`rust_save`). A moved snapshot
  or head tree, another schema or format version (a code change raises `rustFileVersion`), or a file that is
  missing, short, damaged or of another repository is ignored and derived again, never served half. A lake opened
  read-only keeps no file. `Engine.PruneKept` removes the files of repositories the lake no longer holds after
  the Rust warm-up (#1430); it touches only regular files named `rust-<16 hex>.bin`. This is the part of #1431
  (the commit graph snapshot, closed as superseded: chain and head_reach were 17 s of the 145 s on the demo) that
  the Rust rows need: the shared kept-file helper; the graph file, the shared graph and the parallel warm-up are
  not carried. Measured on the Mac (2026-12-10), the ahto repository alone, a gateway with query 2GB and search
  512MiB limits and its own data folder, the `source: head load steps` line (times in ms): first start (no kept
  file) `rust=69.65 rust_count=10.28 rust_derive=58.94 rust_lock_wait=0.0024`; second start (kept file)
  `rust=0.25 rust_count=0 rust_derive=0 rust_lock_wait=0`. One run each; the demo's large repositories are not
  measured here, and the demo number to expect is the Rust step (112.6 s) going to the time to read the kept files,
  to be confirmed by the next demo restart's lines. Tests: `TestRustRowsKeptAcrossRestart` (the second start reads
  the file and does not derive and the rows are equal; a moved snapshot derives again; flipped, truncated, empty,
  old-version, other-schema and foreign files derive and are rewritten), `TestPruneKeptRemovesOnlyRemovedRepositories`.
