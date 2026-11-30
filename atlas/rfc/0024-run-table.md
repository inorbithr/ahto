---
kind: rfc
number: 24
title: A durable run table for agent runs
status: accepted
date: 2026-11-30
public: false
summary: "Package src/runs keeps one row per agent run in a DuckDB file of its own: task, agent, base commit, peer, state, a time per step, exit code and error, lease and the seq of the newest event. A run moves only along one transition table (queued, assigned, running, finished, failed, lost), each move a compare and set on the state it is in, and each move adds its event with the next seq in the same transaction. Assigned and running runs hold a lease the peer renews; Expire(now) marks lost the runs whose lease ran out, and Reconcile compares the runs the table gives a peer with the run ids the peer reports alive. Local only: no surface, no network, no scheduler yet."
---

## Design

### What a run is

A run is one go of an agent at one piece of work. Its row says what the run is (an optional
task id, the agent's name, the base commit), where it is (the state and the peer that holds
it), when each step happened, how it ended (exit code and error text), how long its holder
may stay silent (the lease) and the seq of its newest event.

The id is a ULID, the same kind of id the task tree uses, so runs list in the order they
were made.

### States and the transition table

| State | Meaning | Final |
|---|---|---|
| `queued` | waiting for a peer | no |
| `assigned` | handed to a peer, which has not started it | no |
| `running` | the peer runs it | no |
| `finished` | it ended well | yes |
| `failed` | it ended with an error | yes |
| `lost` | its lease ran out, or its peer no longer runs it | yes |

The moves a run may make are one table in `src/runs/state.go`:

| From | To | When |
|---|---|---|
| `queued` | `assigned` | a peer takes it (`Assign`) |
| `assigned` | `queued` | the peer refuses it (`Refuse`) |
| `assigned` | `running` | the peer starts it (`Start`) |
| `assigned` | `lost` | the lease ran out before it started (`Expire`, `Lose`) |
| `running` | `finished` | it ended well (`Finish`) |
| `running` | `failed` | it ended with an error (`Fail`) |
| `running` | `lost` | the lease ran out, or the peer does not run it (`Expire`, `Lose`) |

Every other pair is refused, and nothing leaves a final state. `Allowed(from, to)` reads the
table; nothing else decides.

### Compare and set

Every move is `Store.Transition(ctx, id, Change)`. The named calls (`Assign`, `Refuse`,
`Start`, `Finish`, `Fail`, `Lose`) fill a `Change` and call it.

Inside one transaction, under the store's write lock, the store reads the row and refuses
the move when:

- `Change.From` is set and the row is in another state (`ReasonStale`);
- the table does not allow the move (`ReasonNotAllowed`);
- `Change.Peer` is set and another peer holds the run (`ReasonOtherPeer`);
- the move is a start and the lease has run out (`ReasonExpired`).

It then updates with `UPDATE runs SET ... WHERE id = ? AND state = ? AND peer = ?`, on the
state and peer it read, and takes the new seq from `RETURNING last_seq`. When no row
matches, the move is refused as stale. A refusal is a `*TransitionError` with the run id,
the state the row is in, the state asked for and the reason; `errors.Is(err, ErrRefused)`
matches it. A refused move rolls the transaction back, so the row and its log are as they
were. An unknown id is `ErrNotFound`.

A finish, a failure or a refusal is taken while the run is still assigned or running, even
when its lease has run out: the peer did the work, and the reconciler has not marked it lost
yet. A start after the lease ran out is refused, because the run is already due to be lost.

### Events and seq

`run_events` is append-only, keyed by (run id, seq). Each run counts its own seq: the first
event (made with the run, `-> queued`) is 1, and each event after it is one more. The row
keeps the newest seq in `last_seq`. Every write that adds an event bumps `last_seq` with
`UPDATE ... SET last_seq = last_seq + 1 ... RETURNING last_seq` and inserts the event with
that seq in the same transaction, so seqs have no gaps, never repeat and never go back.

A transition writes an event of kind `state` with its from and to states, the peer and the
reason. `AddEvent(id, kind, text)` adds any other kind (a log line, a note), to any run,
final ones too. `Renew` adds no event.

`Events(id, after, limit)` reads the events with a seq above `after`, in seq order: a reader
that has read up to seq N asks for the events after N. The page is 100 by default and at
most 1000. `Changed()` gives a channel that closes at the next write, the same signal the
task store uses, so a watcher waits on it and reads on.

### Leases

An assigned run holds a lease from the moment it is assigned (`Assign` needs a lease). A
start may renew it. The peer calls `Renew(id, peer, lease)` to move it to `now + lease`.
Renew is refused when the run is not assigned or running (`ReasonNoLease`), another peer
holds it (`ReasonOtherPeer`), or the lease has already run out (`ReasonExpired`): a lease
that ran out is not brought back, the run waits for the reconciler. A run that leaves the
live states drops its lease.

### Reconcile

The store starts no goroutine. The reconciler is two calls the node makes from its own
ticker, and a test makes with the time it wants:

- `Expire(ctx, now)` finds the assigned and running runs whose lease ended at or before
  `now` and moves each to `lost`, with the error and event text `lease expired at <time>`,
  `ended_at` and the event time set to `now`. Each move is the same compare and set as any
  other, with `AND lease_until <= now` added, so a run renewed or moved between the read
  and the update is left alone. It returns the runs it marked lost.
- `Reconcile(claimed, alive, asOf)` is a pure function. `claimed` are the runs the table
  gives a peer, `alive` the run ids the peer says it runs. It reports `Missing`: claimed
  runs that are assigned or running, were assigned at or before `asOf`, and are not alive;
  and `Orphans`: alive ids that no claimed run has, sorted and without repeats. A run
  assigned after `asOf` may not have reached the peer yet, so it is not judged.
  `Store.ReconcilePeer(ctx, peer, alive, asOf)` lists the peer's live runs and calls it.
  It only reports; the caller decides whether to `Lose` a missing run or stop an orphan.

### Storage

One DuckDB file per node, `runs/runs.duckdb` in ahto's data folder (`Settings.Path`), with
two tables made by the goose migration `migrations/duckdb/00004_runs.sql`: `runs` and
`run_events`. `Open` makes the folder, opens the file with the DuckDB adapter and brings the
schema up with the migrator, as the task store does. Writes go one at a time through a lock
and a transaction; reads run beside them. DuckDB holds the file for one process.

Times are kept in UTC and cut to microseconds, which is what DuckDB keeps, so a row read
back equals the row written. The clock is `Options.Now`, `time.Now` when nil.

## Chunk 1 (2026-11-30)

### Asked (2026-11-30)

A durable record of agent runs, local only: no network, no VM, no scheduler. A row per run
with id, optional task id, agent, base commit, peer, state, a time per transition, exit
code and error, lease expiry and a per-run event seq that only grows. States queued,
assigned, running, finished, failed and lost, with the allowed moves in one table in code;
every move a compare and set on the current state, a refusal a typed error. Events
append-only with seq = previous + 1 in the same transaction as the change; a reader asks for
the events after seq N. Leases the peer renews; a reconciler pass that is a plain function of
"now" and marks expired runs lost with why; an alive-set check that reports rows a peer
should run but does not, and runs a peer has that no row gives it. Reuse what exists: the
task, records, lake, function and agent packages, the closest store's SQL engine and
migration style, the task store's ids, clock and logging. Report every duplicate.

### Found (code read 2026-11-30)

- **Run-like records.** `src/function/runs.go` keeps a function's calls as a JSON file per
  function, the last `MaxRuns` only, with a per-function number as id and a status of `ok`
  or `failed`. It has no states between, no leases and no peers. `src/syncer/jobs.go` keeps
  sync jobs in memory (queued, running, done, failed) with uuid v7 ids. `src/lake/run.go`
  names a crawl run with a uuid. `src/p2p/authority/lease.go` is a lease on the network
  authority, kept in a replicated log, not a lease on a piece of work. `src/agent` runs an
  agent and returns its output; it records nothing. `src/records` is the lake's output
  tables. None is a durable per-run state machine with leases.
- **The task store** (`src/task`, RFC 0020) is the closest store: a DuckDB file per node,
  opened with the DuckDB adapter, goose migrations in `migrations/duckdb`, ULID ids, an
  injected `Now`, writes serialised by a lock, and a `broadcast.Signal` for watchers. Its
  writes are ops in a replicated, signed log merged by hybrid clock, last writer wins. Its
  task states move freely, guarded by rules that may be forced.
- **Ids.** The task store made its ULIDs with a private `newID` in `src/task/ids.go`. Other
  stores use `uuid.NewV7` (`src/lake/run.go`, `src/lake/layout.go`, `src/crawl/identity.go`,
  `src/syncer/jobs.go`).
- **Logging.** The task store logs nothing itself; its callers log. The run store follows.
- **Migrations.** Main has `00001_schema_info.sql`, `00002_tasks.sql` and
  `00003_debug.sql`. Every DuckDB adapter runs all of them.
- **A reserved word.** DuckDB refuses a column named `at` without quotes, so the event time
  is `happened_at`.

### Decided

1. **A store of its own, not the task log.** A run needs one writer to decide each move,
   now, by compare and set. The task store's log merges writes from many peers later and
   keeps the newest; two peers could both "start" one run and both win. A run table is
   local and authoritative instead.
2. **Not the function run log.** It is a bounded JSON history of finished calls with no
   states, leases or peers; growing it into this would change every caller. It stays as it
   is, and is listed below as a near duplicate.
3. **Same engine and style as the task store**: DuckDB through `src/adapters/duckdb`, a goose
   migration, `Settings` with a default in the data folder, `Options.Now`, a write lock with
   a transaction, and `broadcast.Signal`.
4. **One id maker.** The ULID maker moves from `src/task/ids.go` to `src/internal/ulid`;
   the task store and the run store both call `ulid.New`.
5. **One transition table** in `state.go`; the store reads it and holds no rule of its own
   about which moves exist.
6. **The seq lives on the row** (`last_seq`) and is bumped by the same `UPDATE ... RETURNING`
   that moves the state, so the seq and the move cannot come apart.
7. **A lease that ran out stays out.** Renew and start refuse it; finish and fail still take
   it, so finished work is not thrown away.
8. **No goroutine.** `Expire` and `Reconcile` are calls; the ticker belongs to whoever wires
   the store in.
9. **No surface yet.** No proto, gRPC, REST, MCP or CLI: none was asked for beyond what is
   trivial, and the first caller (the scheduler) will shape it.

### Built (2026-11-30)

- `src/runs/state.go`: the states, the transition table, `Allowed`, `ErrNotFound`,
  `ErrRefused`, `TransitionError` and its reasons.
- `src/runs/store.go`: `Settings`, `Options`, `Open`, `Create`, `Get`, `List`,
  `Transition` and the named moves, `Renew`, `AddEvent`, `Events`, `Changed`.
- `src/runs/reconcile.go`: `Expire`, `Reconcile`, `ReconcilePeer`, `Report`.
- `migrations/duckdb/00004_runs.sql`: `runs` and `run_events`.
- `src/internal/ulid`: the ULID maker, moved from `src/task/ids.go`; `src/task` uses it.
- `cli/cli_test.go`: the migrate test expects the new migration.
- Tests in `src/runs/store_test.go`:
  - every one of the 36 (from, to) pairs: the allowed seven succeed with the next seq and
    a `state` event; the rest are refused by the table and leave the row and its log as
    they were;
  - the fields each move sets, and the event log of a run that is refused once and fails;
  - refusals: another peer, a stale state, an unknown id, a renew of a final run, a start
    and a renew after the lease ran out;
  - 16 goroutines assign one queued run: exactly one wins, the rest are refused, seq is 2;
  - 8 writers add 160 events while renewals and a start run beside them: seqs 1 to 163
    with no gap, and the row's seq is the last;
  - events after N in pages, and the changed signal;
  - `Expire` with an injected clock: nothing before the first lease ends; at the second
    deadline exactly the two runs whose lease ended (one assigned, one running, one of them
    ending exactly then) are lost with an event; queued, longer and finished runs are
    untouched; a second pass finds nothing;
  - `Reconcile` reports missing and orphan runs, skips runs too new to judge and final
    runs, and `ReconcilePeer` does the same against the store;
  - close and reopen: the row, the events and the seq carry on.
- Commands: `go test -race ./src/runs ./src/task ./src/internal/ulid`, `mise run lint`,
  `mise run test`.

### Duplicates found

Folded in this change:

- The ULID maker (`src/task/ids.go`) into `src/internal/ulid`.

Left, for a later change:

- **Ids**: ULIDs (`src/internal/ulid`) and uuid v7 (`src/lake/run.go`,
  `src/lake/layout.go`, `src/crawl/identity.go`, `src/syncer/jobs.go`) both make
  time-ordered ids.
- **Run and job states**: the sync jobs in `src/syncer/jobs.go` (queued, running, done,
  failed, in memory) and the function run status in `src/function/runs.go` (ok, failed)
  are smaller run tables. Each could become a client of `src/runs` once it has a surface.
- **Event logs with a seq**: the task op log (seq per peer), the function run log (number
  per function), the p2p authority log and the identity journal each count their own
  entries. They differ in what they promise (replicated, signed, bounded), so they stay.
- Known before and not touched here: three bounded buffers (the agent's `tail`,
  `logBuffer` in `src/function/host.go`, `limitedBuffer` in `src/git/runner.go`), two
  atomic file writes outside `internal/atomicfile` (`src/cas`, `src/p2p/members.go`), and
  git run outside `git.Runner` in `src/check`.

### Not done

- No surface: no proto, no gRPC, REST, MCP or CLI, and the store is not opened by
  `ahto serve` or set in the config file.
- No ticker calls `Expire` or `ReconcilePeer`; no scheduler assigns runs.
- A queued run cannot be cancelled: the table has no `queued -> lost` or a `cancelled` state.
- Peers are names the caller gives; nothing checks them against the p2p members.
- Old runs and events are kept forever; there is no retention.
- The migration runs on every DuckDB adapter, not only the run store, as the task and debug
  migrations do.
