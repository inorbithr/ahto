---
kind: rfc
number: 24
title: A durable run table for agent runs
status: accepted
date: 2026-11-30
public: false
summary: "Package src/runs keeps one row per agent run in a DuckDB file of its own: task, agent, base commit, peer, state, a time per step, exit code and error, lease and the seq of the newest event. A run moves only along one transition table (queued, assigned, running, finished, failed, lost), each move a compare and set on the state it is in, and each move adds its event with the next seq in the same transaction. Assigned and running runs hold a lease the peer renews; Expire(now) marks lost the runs whose lease ran out, and Reconcile compares the runs the table gives a peer with the run ids the peer reports alive. Chunk 2 wires it into ahto serve: every agent run and ask is a row with its events, a restart marks the runs it left lost, a ticker expires leases, ended runs are pruned after runs.keep, and ListRuns, GetRun and ListRunEvents read it through the agent service, admins only. Secrets are masked before they are written, and the file lives in a private folder outside the lake. No network and no scheduler yet."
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

## Chunk 2: wired into ahto serve (2026-11-30)

### Asked (2026-11-30)

Every agent run ahto starts is a row in the run table with its events, and the table is
wired into the server. `ahto serve` opens it, closes it on shutdown and runs an expire ticker
whose interval comes from the config. The agent service's `Run` and `Ask` (MCP `agent_run`
and `agent_ask`) create a row and move it queued, assigned to the local peer, running, then
finished or failed with exit code and error. They append events: the start, each tool call
or command the driver reports, the patch summary when a workspace patch comes back, and the
end. A crash or a restart leaves no run stuck running. Runs and their events can be listed
and read through the public API (proto, SDKs, MCP, REST) with the same permissions as
`agent_run`. Runs and run events join the SQL query surface if it fits DuckDB stores; if it
does not, this RFC says why.

### Found (code read 2026-11-30)

- **How serve wires a store.** `cli/settings.go` builds the gateway. `taskService` and
  `debugService` open their DuckDB file only when the command is `serve`, and on failure
  serve the service closed with `UNAVAILABLE` and the reason. The debug store runs its
  hourly `PruneEvery` from a context the shutdown cancels. That is the pattern followed here.
- **The node's peer id.** The task store keeps one in its file (`task.Store.PeerID`): the
  p2p peer id when the node has a key, else `local-` and a random hex it made once. No other
  id names the node outside p2p.
- **The agent path.** `src/agent/service.go` has one `start` behind `Run` and `Ask`. A driver
  sends `Event`s on a channel: `tool_call`, `tool_result`, `usage`, `error` and a final
  `done`. Chat agents (`grok`, `mistral`, `ollama`) report each tool call; the `claude` and
  `codex` CLIs report theirs through their stream parsers. No event carried the exit code of
  a CLI agent: `process.go` built an error from it and dropped the number.
- **The workspace.** `src/workspace` makes a worktree and hands back a patch, but nothing in
  `src/agent` or `cli` calls it (RFC 0023 says no command or API uses it yet). No agent run
  returns a patch today.
- **The SQL query surface.** `src/query` opens an in-memory DuckDB with views over the
  lake's Parquet files, chosen by the lake manifest (`src/query/query.go`, `readParquet`).
  `Engine.LockDown` (`src/query/browse.go`) then limits it to the lake directory, turns
  off external access and locks the configuration. `RunQuery` and `StreamQuery` belong to
  the source service and answer in public mode and to remote callers. The task, debug and
  run stores are DuckDB files outside the lake; none of them is in it.

### Decided

1. **Wire like the task and debug stores.** `runTable` in `cli/settings.go` opens the table
   in `ahto serve` only. Any other command that builds the gateway (`ahto mcp`, a stdio
   gateway) keeps no table: it runs agents without recording them, and the three run rpcs
   answer `UNAVAILABLE` "this server keeps no run table; ahto serve opens it". Blocking
   agents there would break `ahto mcp`, which cannot hold the file while serve does.
2. **A table that does not open blocks runs in serve.** `Run` and `Ask` answer
   `UNAVAILABLE` with the reason rather than run an agent nothing records.
3. **The peer is the task store's id**, else the p2p peer id, else `local`. It is stable
   across restarts, which the start reconcile needs.
4. **Reconcile at start with `LoseMissing`.** The process holds no runs yet, so every run
   still assigned or running is lost with "ahto restarted: the run was not running any
   more", whatever its peer (Review fixes, 6).
5. **The ticker is `Store.ExpireEvery`**, a loop over `Expire` at the store's clock, so a
   test drives it with an injected clock. Its interval is `runs.expire_every` (30s by
   default, at least 100ms); the lease is `runs.lease` (2m, at least 3s). Shutdown cancels
   it and waits for it before the file closes.
6. **The recorder sits on the channel.** `follow` forwards every event unchanged and writes
   the ones worth keeping. It renews the lease every third of it while the agent runs, and
   ends the row before it closes the channel it returns, so a caller that read to the end
   sees the run final. It reads the driver's channel to its end even after the caller left,
   so the agent never blocks and the row still ends. Writes use a context that outlives the
   call. A failed write is logged and does not stop the run.
7. **Event kinds reuse the agent's own** (`tool_call`, `tool_result`, `usage`) and add
   `prompt` and `answer`; the state changes are the table's `state` events. Event text is
   clipped at `runs.MaxText` (8 KiB) so a large tool output does not grow the file without
   bound.
8. **Exit code.** `Event.ExitCode` is set on the `done` event of a CLI agent. A run finishes
   with it (0 for a chat agent) or fails with it, or with `-1` (`runs.NoExitCode`) when there
   is none. A run the driver refused to start goes from assigned to failed, a move the
   transition table now allows.
9. **Same permissions as `agent_run`.** `ListRuns`, `GetRun` and `ListRunEvents` are
   agent service rpcs and use its `refuse`: `PERMISSION_DENIED` in public mode and with
   `protocol.allow_remote`. Like `Run` and `Ask`, only an admin may call them (Review
   fixes, 1). They get REST routes (`GET /v1/agents/runs`, `/{id}`,
   `/{id}/events`) and the MCP tools `agent_list_runs`, `agent_get_run` and
   `agent_list_run_events` from the gateway, like every rpc.
10. **Not in the SQL query surface.** It does not fit, for three reasons. The surface is a
    locked engine over the lake's Parquet files, chosen by the manifest, with access outside
    the lake directory turned off on purpose (RFC 0004, Safety). Opening the run file there
    would undo that lock. The run file is held read-write by serve, and DuckDB lets one
    process hold a file that is written. And `RunQuery` answers in public mode and to remote
    callers, while runs are owner-only like `agent_run`: putting them there would leak them.
    Run events become SQL when the table is exported to the lake as Parquet, or when the
    agent service gets its own owner-only query rpc. Both are later work (milestone item 6).
11. **No patch summary.** No agent run returns a workspace patch yet (Found). The event
    kind is added with the workspace wiring.

### Built (2026-11-30)

- `src/runs`: `Settings.Lease` and `Settings.ExpireEvery` with defaults and checks,
  `Filter.Newest`, `Filter.After` and `Filter.Limit` for pages, event text clipped at
  `MaxText`, `NoExitCode`, the assigned to failed move, `ExpireEvery` and `LoseMissing`.
  `Open` reads only the path.
- `src/internal/words`: `Clip`, which cuts text at a rune boundary and marks the cut.
- `src/agent`: `Event.ExitCode`; `exitCode` in `process.go`; `Runs` and `Server.SetRuns`;
  the recorder in `runs.go` (`begin`, `refused`, `follow`); `ListRuns`, `GetRun` and
  `ListRunEvents`. `Run` and `Ask` answers carry `run_id`.
- `proto/ahto/agent/v1/agent.proto`: the three rpcs, `Run`, `RunEvent`, their requests
  and responses, `RunResponse.run_id`, `AskResponse.run_id` and `Event.exit_code`. The Go,
  Python, Rust and TypeScript SDKs and the API catalog are regenerated
  (`mise run proto`, `mise run proto:sdk`).
- `cli/settings.go`: `Settings.Runs` (`runs:` in the config); `taskService` also answers
  the node's peer id; `runTable` opens the table, marks lost what the last process left,
  starts the ticker, hands the table to the agent service and closes both on shutdown.
- Docs: `docs/configuration.md` (Runs) and `docs/agents.md` (the run calls, Runs).
- Tests:
  - `src/runs/serve_test.go`: `ExpireEvery` with an injected clock marks lost only after
    the lease ends and stops with its context; `LoseMissing` loses the peer's assigned and
    running runs, not the alive one, another peer's or a finished one; pages; clipped text;
    assigned to failed.
  - `src/agent/runs_test.go`: a chat agent's run through `Ask` and `Run` is recorded with
    the events `state:queued, state:assigned, state:running, prompt, tool_call, tool_result,
    usage, answer, state:finished`; a failed ask fails its row with exit code -1; a disabled
    agent fails its row; `ListRuns` pages and filters; bad arguments and a missing run;
    public and remote callers are refused all three rpcs; a table that is down blocks runs;
    no table runs agents unrecorded; a reader that leaves still ends the row.
  - `src/agent/cli_test.go`: the fake CLI's done event has exit code 0, and 1 when it
    crashes.
  - `cli/runs_test.go`: `ahto serve` in process with a fake `ollama` chat server. A run left
    running in the file before start is lost, another peer's run is untouched; an ask over
    REST returns a `run_id`; `GET /v1/agents/runs/{id}` shows it finished on this peer with
    exit code 0; its events read back in order over REST; the list filters by state, newest
    first; a missing run is 404; a remote caller is refused; after shutdown the file opens
    again. Outside serve the run calls answer 503.
  - `cli/cli_test.go`: the MCP tool list has the three new tools.

### Duplicates found

- `clip` in `cli/security.go` and `clip` in `src/forge/forge.go` cut text like
  `words.Clip`, each with its own marker and limit. Left: their callers rely on their exact
  output.
- Ticker loops: `debug.Store.PruneEvery`, `base` `WatchStatus`, the syncer's tick, the
  identity mirror and `p2p` enforce each run a `time.Ticker` until their context ends, as
  `runs.Store.ExpireEvery` does. The debug and run loops now share `tick.Every` (Review
  fixes); the others are listed there.
- Event kinds: the run log reuses the agent's `EventToolCall`, `EventToolResult` and
  `EventUsage` names rather than a second set.
- The duplicates listed in Chunk 1 stand.

### Not done

- Runs are not in the SQL query surface (Decided, 10).
- No patch summary event: no agent run returns a workspace patch yet (Decided, 11).
- Only the agent service records runs. Function calls and sync jobs keep their own records.

### Review fixes (2026-11-30)

A review of the draft PR on 2026-11-30 found seven holes. Each is fixed in the PR with a
test that fails before the fix and passes after.

1. **Members could read every run.** `ListRuns`, `GetRun` and `ListRunEvents` are
   `GET` with no side effects, so `protocol.ReadOnly` is true and `Authorize` let any member
   call them, while `Run` and `Ask` need an admin. A member could read every prompt and
   tool result. Fixed: `adminOnly` in `src/identity/authorize.go` makes the whole
   `ahto.agent.v1.AgentService` admin only, reads included, and keeps it out of the public
   read rule. Test: `TestAuthorize` (a member is denied the three reads and `Run`, an admin
   is allowed; `Ask` too).
2. **Secrets were kept verbatim, forever.** The prompt, tool input and output and the error
   went into the file as they came. Fixed in two parts:
   - `clean` in `src/runs/store.go` masks secrets before every write of event text and of
     the run's error: `secscan.Redact` (new; it reuses the secret scan's rules and writes
     `[secret]`), then `git.Redact` (passwords and query strings in URLs). Test:
     `TestSecretsAreRedacted`, `TestRedact`.
   - Retention: `runs.keep` (30 days by default, at least 1h). `Store.Prune` deletes the
     runs that ended before then with their events, at start and every hour
     (`Store.PruneEvery`). Queued and live runs stay. Test: `TestPrune`,
     `TestKeepIsValidated`.
3. **The file was 0644.** `MkdirAll` never tightens a folder that exists. A first fix
   chmodded the file and its write-ahead log to 0600, but a test on 2026-11-30 showed that
   DuckDB deletes the log at each checkpoint and makes it again with the umask's mode, so a
   chmod on it does not hold. The folder is what keeps it private. Fixed:
   `datadir.Private` makes a missing folder 0700 and refuses one another user owns or that
   group or others can open (mode bits 077); the file is chmodded 0600 too. This is
   stricter than refusing only a writable folder, for the reason above. Test:
   `TestStoreIsPrivate` (0755 and 0777 folders refused, the file and folder have no other
   access), `TestPrivate`.
4. **A run file in the lake was readable.** `Engine.LockDown` in `src/query/browse.go` lets
   the query engine read under `lake.dir`, and `RunQuery` answers in public mode. Fixed:
   `runs.Settings.Outside` refuses a `runs.path` inside `lake.dir`, symbolic links
   followed (`datadir.Within`), and the config check calls it. Test:
   `TestRunsPathOutsideLake`, `TestWithin`.
5. **The error column had no cap.** Fixed: the error goes through the same `clean`, so it
   is clipped with `words.Clip` to fit `MaxText`. `AddEvent` no longer clips twice: only
   `insertEvent` cleans. Test: `TestEventTextIsCapped` (now also a long error).
6. **The start reconcile missed runs under an old peer id.** The peer id falls back to
   `local` when the task store is held, so a run assigned under the other id stayed
   running until its lease ended. The file lock makes `ahto serve` the only writer of the
   table, so every live run at start died with the last process, whatever its peer.
   Fixed: `runTable` calls `LoseMissing` with no peer, which now means every peer
   (Decided 4 is replaced by this). Test: `TestLoseMissing` (no peer loses another peer's
   run), `TestServeRecordsRuns` (a run assigned to `local` is lost at start).
7. **Two ends could go missing.**
   - When `Assign` failed, the row stayed queued for ever. Fixed: `begin` moves it from
     queued to failed with "not assigned: ..." (a move the transition table now allows).
     Test: `TestRunsAssignFails`.
   - After a sleep or a clock jump longer than the lease, a live run is marked lost and its
     finish was only logged. Lost stays final: another reader may already have acted on
     it, and a run that comes back from lost would break the rule that nothing leaves a
     final state. Fixed: the end it would have reached is kept as a `late_finish` event on
     the lost run ("finished after it was marked lost, exit 0"). Test:
     `TestRunsLateFinish`.

Folded while fixing them:

- **One store open.** The task, debug and run stores each had their own copy of "make the
  folder, open the file, explain a lock conflict, migrate". They now call
  `duckdb.OpenStore` (`src/adapters/duckdb/store.go`), which also makes the run folder
  private.
- **One ticker loop.** `tick.Every` (`src/internal/tick`) is the loop behind the debug
  store's `PruneEvery` and the run table's `ExpireEvery` and `PruneEvery`, rather than a
  third copy.
- **One time stamp.** `protocol.Stamp` (a time as a Timestamp, nil for the zero time)
  replaces `ts` in `src/agent/runs.go` and `stamp` in `src/source/sync.go`; the identity
  service's `stamp` calls it after it cuts the time to the second.

### Merge with main (2026-11-30)

Main gained the Firecracker sandbox (#140) while this PR was open. Merging it found these
overlaps:

- **Two `words.Clip`.** Both sides added `words.Clip` to `src/internal/words`. This branch
  cut to at most `max` bytes with "…" counted inside. Main's cuts to `n` bytes and adds
  "...", and the sandbox's errors use it. Kept main's, with its test. `clean` in
  `src/runs/store.go` now clips to `MaxText` less the 3 bytes of "...", so a stored text
  stays within `MaxText`. `TestEventTextIsCapped` checks the length and the marker.
- **The stderr tail.** Main moved the agent's stderr `tail` to `src/internal/tail`
  (`tail.Buffer`). Kept that; this branch's `exitCode` stays in `src/agent/process.go`
  and `em.finish` still gets the exit code.
- **Generated files.** `sdk/go/descriptor.binpb`, the Go, Rust and TypeScript SDKs and
  `ui/app/src/api-catalog.json` were made again with `mise run proto` and
  `mise run proto:sdk`, not merged by hand. Main added no rpc, so the catalog holds 122
  methods.

Duplicates found and left:

- New ticker loops from main in `src/syncer/watch.go`, `src/internal/cgroup2/cgroup2.go`
  and `src/sandbox/firecracker/client.go`. The last two poll until a deadline, which
  `tick.Every` does not do.
- Main's jailer checks each folder on a path for group or other write
  (`src/sandbox/firecracker/jail_linux.go`). It checks a root-owned path for the jailer,
  not a private folder of the user, so `datadir.Private` does not fit it.

- Hand-written ticker loops in `src/identity/mirror.go`, `src/source/source.go`,
  `src/p2p/authority/group.go`, `src/syncer/jobs.go`, `src/p2p/node.go`, `src/base/base.go`,
  `cli/p2p_guardian.go` and `cli/progress.go` could use `tick.Every`. They are outside this
  change.
- Two other permission checks: the vsock folder check (`checkDir` in
  `src/vsock/forward.go`, on an open file descriptor) and the
  0o077 check on the p2p key in `src/p2p/key.go`. Each checks something else; not folded.

## The Debugger reads the run table (UI, 2026-11-30)

PRD 0005 chunk 4. The full record (asked, found, built, verified) is in that PRD's status
log; this section keeps what it learned about this table.

- **No change to the table or the API.** The page reads `ListRuns`, `GetRun` and
  `ListRunEvents` over REST as they are, admins only.
- **What the page relies on:**
  - `-1` is `NoExitCode`, an end with no exit status. A finished ask over HTTP reads 0, and
    a failed one reads -1.
  - The seq starts at 1 and adds one per event, so the page reads from `after_seq` and
    marks a gap if one shows.
  - The lease is renewed every third of its length, so a lease already past means the peer
    stopped answering and the run is about to be marked lost.
- **Checked live (2026-11-30)** on a scratch gateway, with ollama pointed at a fake model:
  - A run left running by a `kill -9` read back lost after the restart, with "ahto
    restarted: the run was not running any more" and a last event of running to lost.
  - A graceful restart during a run gave failed with "context canceled", not lost, because
    the shutdown cancels the run's context first.
  - The events of a finished ask were queued, assigned, running, prompt, usage, answer and
    finished. A failed one (model 500) had queued, assigned, running, prompt and failed.
- **Duplicates found:** `listRuns` in `ui/app/src/functions.ts` shares the name. It reads
  something else, in another module that the Debugger does not import, so both keep their
  names. The Debugger's failure card is one `Failed` with a `read` function for each
  service (`readFailure`, `runFailure`), not a second card.

