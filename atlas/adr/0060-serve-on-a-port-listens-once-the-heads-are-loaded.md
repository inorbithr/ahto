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

### 2026-12-10: the head load after a restart keeps what does not change (#1427, refs #1422)

Asked: on the public demo (seven repositories, the Linux kernel among them) `heads ready`
took 122,868 ms and 129,412 ms after the restarts of 2026-12-09, and a repository whose
head is still loading answers "still reading" for that time. The load rebuilt on every start
what the lake already holds, and logged no time per step.

Found (code read 2026-12-10):

- Per repository the load builds the commit graph from `repo_commits` joined to
  `commit_parents` (`Repo.graphLocked`), the first-parent chain from it (`WarmChain`),
  `head_reach` (a walk of the same graph) and the Rust rows. Nothing was kept across a
  restart; `Engine.InheritHeads` keeps `head_reach` only from one lake state to the next
  inside a running process.
- The graph was read from the lake twice per repository: `WarmChain` used the state's `Repo`,
  and the `head_reach` walk (`revOids`) made a second `Repo` with its own empty graph.
- The chain, `head_reach` and Rust steps ran one repository after another (`WarmEach`), and
  `head_reach` held the engine's lock through each walk.

Decided and built:

- One info line per repository and step, `source: head load step`, with `step` (`graph`,
  `graph_kept`, `graph_save`, `chain`, `head_reach`, `rust`), `repository` (the display name,
  no path) and `took` in milliseconds, plus one `resolve_heads` line. `query.WarmObserver`
  carries it from the engine to the server's logger.
- The commit graph is the one thing kept: one file per repository in `<lake>/warm/`, named by
  a hash of the repository id, written after the first build and replaced when the
  repository's last snapshot moves. A snapshot id names the refs and commits (a crawl that
  finds no change keeps the last snapshot), so the same id means the same graph. The file
  holds a magic, a format version (`graphFileVersion`), the lake schema version, the
  repository id, the snapshot id, the object ids, first parents, merge parents and a CRC32.
  A file that is missing, short, damaged, or of another format, schema, repository or
  snapshot is ignored and rebuilt, and the lake's `warm/` folder is not touched by lake
  recovery. A lake opened read-only keeps no file and pays the build as before. The chain and
  the `head_reach` walk are in-memory work on the graph and are rebuilt from it; the
  `head_reach` rows are a table of the engine's in-memory database, so they are appended
  again on each start. This reused the in-process snapshot-keyed pattern of
  `headKept` (heads.go) and the shared engine, not a new cache layer; there is no other
  on-disk cache of derived state in `src/source` or `src/query`.
- The engine holds one graph per repository and snapshot (`graphOf`), shared by every
  `Repo`: the double read is gone.
- `WarmEachN` bounds parallel warm-up (the old `WarmEach` wrapper is gone; `warmEach` is the
  one call the chain, `head_reach` and Rust steps make). Review of #1431 (2026-12-10) found
  the first memory estimate too low: per commit the graph holds an object id string (about 64
  bytes allocated), a map entry (about 50 bytes with growth) and the slice slots, about 150
  bytes, so 200 to 250 MB for the 1.5 million commits of Linux, and the `head_reach` rows were
  built as a `[][]any` of every commit (about 150 MB more). Now the rows are streamed into the
  appender, reading a graph from the lake is one at a time (`Engine.graphBuild`, as the load
  was serial before, #1174), and what runs at once is the kept files read back, the chain, the
  walk and the Rust rows, at most `min(2, authorWarmers())` repositories, until a measurement
  on the demo's host exists. The heavy slot is not taken (it holds one job and the security
  warm already runs beside the head load). `query_memory` bounds the DuckDB read only.
- A graph file of another snapshot, lake schema or repository is rebuilt, and temporary
  files a crash left (over an hour old) are removed at the first graph.

Measured on the Mac, the ahto repository alone (1,220 commits), a gateway with query 2GB and
search 512MiB limits, `heads ready` `took`, median of 3: first start (no kept file) 257 ms,
second start (kept file) 287 ms, the spread of each (215 to 284 ms, 251 to 374 ms) covers the
difference. The graph step itself went from 11.3 ms (first) to 0.14 ms (kept); the chain step
24 to 31 ms, `head_reach` 11 to 65 ms and the Rust step 123 to 215 ms were the same
before and after, so on a repository this small the load is not the graph. The demo's large
repositories are not measured, and no number here is a claim about them. A synthetic graph of
1.3 million commits (the size of the Linux history) writes in 200 ms, reads back in 278 ms and
takes 31 MB; what the lake read costs at that size is for the next demo restart's step lines
to say (the timing lines exist for that).

Not done: the Rust rows are derived from parsed tables on each start and are the largest step
on the ahto repository; keeping them is a follow-up once the demo's step lines show their
cost. Files of removed repositories stay in `warm/` until a prune is added.

Tests: `TestGraphKeptAcrossRestart` (second start reads every graph from its file, a moved
snapshot rebuilds only its repository, damaged, truncated, empty, old-version and
newer-version files are ignored and rewritten), `TestWarmEachNBound`, `TestGraphColdPathOneAtATime` (reads from the lake do not overlap; crash leftovers removed).

### 2026-12-10: the Rust rows are kept too, and the files of removed repositories go (#1429, #1430, refs #1427)

Asked: keep the Rust rows across a restart (on the ahto repository the Rust step took 123 to
215 ms, more than graph, chain and head_reach together), and remove the kept graph files of
repositories no longer in the lake.

Found (code read 2026-12-10): the Rust step (`WarmRust`, `Repo.rustAll`, `rustHiddenFor`)
derives, for the head tree, the rows of `rustHiddenSQL` (hidden files, re-exports, inline
modules, items private to their module). They depend only on the tree's `tree_files` and on
the parse of its `.rs` files, and `rustHiddenFor` answers "ready" only when every `.rs` file
is parsed, so they are fixed once ready. The same `graph-*.bin` write, read and tmp cleanup
were needed for them, so a second copy was not written.

Decided and built:

- One shared helper, `src/query/keptfile.go`: `keptKind` (name prefix, magic, format
  version), `writeKept` (header with lake schema, repository and snapshot, body, CRC32, a
  temporary file and a rename), `readKept` (checks all of it, returns a reader at the body),
  `removeKeptTmp` (crash leftovers over an hour old, every kind) and the field reader. The
  graph file keeps its layout byte for byte, so files of #1431 stay valid.
- `rust-<hash>.bin` (`rustKind`, `AHRR`): the head tree id and the (path, item) rows. `WarmRust`
  reads it first; a hit fills the repository's row cache and skips the derive (`rust_kept`
  step); a miss derives, and when the tree is ready writes the file (`rust_save`). A moved
  snapshot, another tree, another schema or format, or a damaged file derives again and
  rewrites the file.
- `Engine.PruneKept(keep)` runs after the Rust warm-up (`source.warmHeads`): it removes
  `graph-` and `rust-` files whose hash is that of no repository that is in a manifest and not
  removed, nor in the repositories the server holds. It lists the warm folder and touches only
  regular files named `<kind>-<16 hex>.bin`; a symbolic link, a folder and any other name stay.

Measured on the Mac, the ahto repository alone (a gateway with query 2GB and search 512MiB,
its own data folder), the Rust step, median of 3: first start (no kept file) 104 ms (87, 104,
153), second start (kept file) 0.07 ms (0.07, 0.06, 0.14). The graph step went from 9.8 ms to
0.12 ms. The demo's large repositories are not measured, and no number here is a claim about
them.

Tests: `TestRustRowsKeptAcrossRestart` (second start reads the file and does not derive; a
moved snapshot derives again; flipped, truncated, empty, old-version, other-schema and foreign
files derive and rewrite), `TestPruneKeptRemovesOnlyRemovedRepositories` (files of a removed
repository and of an unknown hash go; a present repository's files, a link and its target, a
folder and foreign names stay), and the graph tests of #1427 on the shared helper.
