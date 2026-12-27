---
kind: rfc
number: 20
title: A native task tree in every ahto node
status: accepted
date: 2026-11-29
public: false
summary: "Every ahto node keeps one task tree (projects, epics, tasks, any depth) in a DuckDB file that `ahto serve` holds, or `ahto task` opens while no process does. A write is an op in an append-only, hashed and signed log; the tables are the log applied in (hlc, peer_id) order, so peers can merge later by exchanging ops. Guards refuse a write that breaks a rule unless it gives a force_reason, a stale expected_version answers ABORTED with the current row, and the TaskService reaches REST, gRPC and MCP through the existing gateway. Chunk 1 builds the store and the service on one node; chunk 2 the plan by date, the longest chain, what is late and the `ahto task` command; the UI, P2P and Connect come later."
---

## Design

### What a task is

A task is a node of one tree. A root is a project, its children are epics, and below them
tasks nest to any depth. The tree has no fixed levels: "project" and "epic" are only what a
root and its children are usually called.

A task has a title, a body, a state, a size and an estimate in hours, a start and a due day,
labels, an assignee, acceptance criteria, evidence, a pull request, and an optional link to a
repository the lake indexes (`repository_id`). Its place among its siblings is a fractional
rank, a base-62 string compared as bytes, so a move or an insert writes one row.

The states are `backlog`, `ready`, `doing`, `review`, `done` and `dropped`. A task also has
links to other tasks: `depends_on`, `relates` and `duplicates`. Comments are ops on the task.

### The store

One DuckDB file per node, `tasks/tasks.duckdb` in ahto's data folder (`tasks.path`). Three
tables, made by the goose migration `migrations/duckdb/00002_tasks.sql`:

- `task_ops`: the log. Append-only. `op_id` is the hex SHA-256 of the op's fields (peer, seq,
  hlc, task, kind and body), `sig` is the ed25519 signature of `op_id` by the node's p2p key.
- `tasks`: one row per task, with a `deleted` tombstone and a `version`, the hlc of the last
  op that changed the row.
- `task_links`: the links.

The tables are a view of the log: applying every op in (hlc, peer_id, seq) order gives the
same tables on any node. A write applies its op at once; an import adds the ops it lacks and
applies the whole log again.

### Ops and clocks

An op is one of `create`, `set`, `move`, `state`, `link`, `unlink`, `comment` and `delete`.
Its body is compact JSON with the fields it changes and, when a guard was skipped, the
`force_reason` and the guards it skipped.

The clock is a hybrid logical clock: milliseconds and a counter, written `%015d-%05d` so it
sorts as text. A node observes the clocks of the ops it imports, so its next op sorts after
them.

The peer id is the node's p2p peer id when p2p is on and its key is there; then every op is
signed. Without p2p, the peer id is a random id the store keeps, and `sig` is empty.

### Guards

A write that would break a rule is refused with FAILED_PRECONDITION. The status carries a
`Refusal` detail that names the guard, says why, lists the tasks involved and says whether a
`force_reason` may skip it.

| Guard | Refuses | Forceable |
|---|---|---|
| `dependencies_done` | `doing` while a `depends_on` task is not done or dropped | yes |
| `open_children` | `done` while a child is open | yes |
| `evidence` | `done` with neither evidence nor a pull request | yes |
| `reason` | `dropped`, or leaving `done`, without a reason | yes |
| `move_cycle` | a move under the task's own subtree | no |
| `dependency_cycle` | a `depends_on` link that closes a loop, or a self link | no |
| `missing` | a parent, task or link target that is not there | no |
| `state` | adding a task already `done` or `dropped` | no |
| `parent_closed` | adding an open task under a `done` or `dropped` parent, or moving one there (a done or dropped task may move under a closed parent) | no |

The forced op keeps the reason and the guards it skipped, so the history says who forced what.
The structural guards keep the tree a tree and are never skipped.

### Compare and swap

Every write takes an optional `expected_version`. When it is set and the row's version is
another, the write answers ABORTED with a `Conflict` detail that carries the current task. A
write without it is a blind write. Link and comment ops do not change the version, so adding a
comment does not make another editor's update fail.

### Reads

- `GetTree` walks a subtree with `WITH RECURSIVE`, ordered by rank at each level, to a depth.
- `GetTask` answers the task, its path from the root (`WITH RECURSIVE` upwards), its links and
  its rollup.
- A rollup counts the subtree below a task, not the task itself: total, done, dropped, hours
  and the latest due day. Removed tasks are left out; dropped tasks count only as dropped.
- `ListNext` answers the tasks to start next: `ready`, with every `depends_on` task done or
  dropped, ordered by due day (undated last), then by rank.
- `ListTasks` filters by state, label, assignee, repository and parent; `ListHistory` answers
  the ops of a task or a subtree, newest first, filtered by kind. Both page with the one paging
  rule (ADR 0004).
- `WatchTasks` streams new ops as they are written or imported.

### Export and import

`Export` answers the whole log in the format `ahto.task.v1`. `Import` takes only that format.
It checks every op first (its fields, its hash, a body the tables take) and refuses the whole
import when one is changed, then adds the ops it lacks. Importing an export twice adds nothing;
an op written on the copy flows back with the next import. Import is how two nodes merge until
P2P does it.

A node numbers its own ops. `Import` does not prove who wrote an op, so an op that only names this node moves no
number: the node goes on above the highest op that its own key signed, at the next number that no op of its name has.
When none of the 32 highest is signed by it, or the node has no key, it steps over the numbers from 1 on (10 ms for
50,000 ops). `Export` leaves artifact ops out, and they share the
numbers. So after a node starts again from its own backup, a number that only a lost artifact op had can be given
again. The head of a scoped chain is its last op by the clock reading, not by the number.

### Surfaces

The TaskService (`proto/ahto/task/v1/task.proto`) is a local backend of the gateway, so it is
on REST under `/v1/tasks`, on gRPC and as MCP tools with no further code. Each method's MCP
hints (read only, destructive, idempotent) come from the proto option `(ahto.base.v1.tool)`;
a method without it gets the hints from its verb, as before.

In public mode every call is refused: the tree is the owner's own.

### Merging between peers (chunk 4)

The merge rule is in ADR 0014: each field is last-writer-wins by (hlc, peer_id), and a move
that would make a cycle on a node is skipped there, as in the move operation for replicated
trees by Kleppmann et al. (2021). Because the tables are the log applied in one order, two
nodes with the same ops have the same tree.

## Chunk 1 (2026-11-29)

### Asked (2026-11-29)

Build the task tree into ahto natively, in Go: a TaskService on one node with the proto, the
service, a DuckDB file store, guards, compare-and-swap, an op-log history, and MCP hints from a
proto option. Three tables, `task_ops` append-only with a hashed `op_id` and a `sig`, signed
with the p2p key when there is one. Subtree, path and rollups with `WITH RECURSIVE`. A refusal
is FAILED_PRECONDITION naming the guard; `force_reason` skips it and is kept. A stale
`expected_version` answers ABORTED with the current row. `ListNext` answers ready tasks whose
dependencies are done, by due day and rank. The store file is
`~/.local/share/ahto/tasks/tasks.duckdb`, opened by `ahto serve` only. The rpcs: ListTasks,
GetTask, GetTree, AddTask, UpdateTask, MoveTask, SetState, AddLink, RemoveLink, AddComment,
RemoveTask, ListHistory, ListNext, WatchTasks, Export and Import. Not in this chunk: the CLI,
the UI, P2P and Connect.

### Found (code read 2026-11-29)

- **Paging.** The one paging rule (ADR 0004) lived in `src/source/page.go`, private to the
  source service. The task lists need the same rule.
- **The data folder.** `src/lake/lakedir` and `src/p2p/settings.go` each worked out
  `$XDG_DATA_HOME/ahto` or `~/.local/share/ahto` with their own code.
- **A changed signal.** `src/function/service.go` and `src/syncer/jobs.go` each had the same
  "close a channel and make a new one" notifier for their watch streams.
- **MCP hints.** `src/protocol/mcp.go` worked out read only, destructive and idempotent from
  the method name only. A task `Import` reads as a write, `UpdateTask` would have read as
  destructive, and there was no way for a proto to say otherwise.
- **DuckDB.** The DuckDB adapter (`src/adapters/duckdb`) opens a file and runs the goose
  migrations of `migrations/duckdb`. Its appender is fast but not transactional, and a JSON
  column takes a `json.RawMessage`, not a string.
- **The p2p key.** `p2p.LoadKey` loads the node's ed25519 key and its peer id; the key is there
  only once p2p is set up.
- **REST routing.** `src/protocol/http.go` served the first rpc in table order whose template
  matched the path. `GET /v1/tasks/tree` matched `GetTask` (`/v1/tasks/{id}`) first and
  answered `404 no task "tree"`. The same would hit any service with a literal route next to a
  `{id}` route.
- **Speed.** A tree of 10 projects, 100 epics and 10,000 tasks (10,110 rows), measured on the
  development machine with `go test -run TestLargeTree -v ./src/task`:

  | Read | Time |
  |---|---|
  | Import of 10,110 ops (append and apply) | 128-140 ms |
  | `GetTree` of one project (1,011 tasks with rollups) | about 19 ms |
  | `GetTree` of the whole tree with rollups | about 47 ms |
  | `GetTask` with path and rollup | about 17 ms |

  The whole tree is the one the test holds to 300 ms.

### Decided

1. **Native, in Go** (ADR 0014): ahto's own model, proto and store; nothing is imported from
   another tool, and `Import` reads only what `Export` writes.
2. **The tables are the log applied.** A write is one op; the tables follow from the ops in
   (hlc, peer_id, seq) order. This is what lets chunk 4 merge peers by exchanging ops.
3. **One store per node** in the data folder, with an optional `repository_id` per task, not
   one store per repository (ADR 0014).
4. **Only `ahto serve` serves the store**, read-write. Any other command's gateway, and a
   serve whose store does not open because another process holds the file, serves the
   TaskService closed: every call answers UNAVAILABLE and says why. `ahto task` (chunk 2)
   opens the store itself while no process holds it, and calls the gateway when one does.
5. **Guards in Go, cycles in SQL.** The four state guards may be forced; the structural ones
   (`move_cycle`, `dependency_cycle`, `missing`, `state`) may not.
6. **Links and comments do not bump the version**, so CAS guards the task's own fields only.
7. **Rollups are summed in Go** over the rows of one `WITH RECURSIVE` walk, so one read
   answers the tree and every node's rollup.
8. **Import is crash-safe by a marker**: because the appender is not transactional, Import
   sets a rebuild marker in `schema_info` before it appends and clears it after the tables are applied again;
   `Open` finishes a rebuild it finds marked.
9. **Signing now, checking later**: ops are signed when the p2p key is there; checking the
   signatures of imported ops comes with P2P in chunk 4.
10. **REST serves the most specific route**: when several templates match a path, the one with
    the most literal segments wins (`/v1/tasks/tree` before `/v1/tasks/{id}`); a tie goes to
    the first in the table, as before.
11. **MCP hints from a proto option**: `(ahto.base.v1.tool)` in
    `proto/ahto/base/v1/options.proto` sets read only, destructive and idempotent per method;
    without it the verb rule stays.

### Built (2026-11-29)

- `proto/ahto/task/v1/task.proto`: the TaskService, its messages, the `Refusal` and `Conflict`
  details, the REST routes and the tool hints.
- `proto/ahto/base/v1/options.proto`: the `ToolHints` option (extension 51000), read by
  `src/protocol/mcp.go`.
- `migrations/duckdb/00002_tasks.sql`: `task_ops`, `tasks` and `task_links`; the peer id and the rebuild marker live in the existing `schema_info`.
- `src/task`: the store (`store.go`), ids, ranks and clocks (`ids.go`), writes and their ops
  (`write.go`), guards (`guards.go`), reads (`query.go`), export and import (`export.go`),
  proto conversion (`convert.go`), settings (`settings.go`) and the gRPC server
  (`service.go`).
- `cli/settings.go`: the `tasks` settings and `taskService`, which opens the store for
  `ahto serve` only and registers one `protocol.Local`.
- Shared packages, each folding two or more copies:
  - `src/internal/paging`: the paging helper, moved from `src/source/page.go`.
  - `src/internal/datadir`: ahto's data folder, used by `lakedir`, `p2p` and `task`.
  - `src/internal/broadcast`: the changed signal, used by `function`, `syncer` and `task`.
- `src/protocol/transcode/template.go` and `src/protocol/http.go`: the most specific route.
- Tests:
  - `src/task/store_test.go`: guards and forcing, cycles, 16 concurrent writers on one
    version (one wins, the rest ABORTED), the 10k tree and its timing, export and import
    round trip with tampered and foreign exports refused, ListNext order, paging, Watch,
    history filters, and the closed and public server.
  - `src/task/gateway_test.go`: the service through a real gateway over REST, including
    `/v1/tasks/tree` (which failed before the routing fix) and a guard refusal.
  - `src/protocol/mcpbrief_test.go`: the tool hints from the option, and an unknown option.

## Chunk 2 (2026-11-29)

### Asked (2026-11-29)

Three planning reads in the TaskService, and the `ahto task` command.

- **Plan by date**: fit the open tasks under a root into the days before their due day, by
  their hours, at a given number of hours a day, dependencies first. For each day, what is
  planned; and what cannot fit.
- **The longest chain**: the longest chain of dependencies, by hours.
- **What is late**: open tasks past their due day, and tasks whose plan ends after it.
- The same guards and paging as the other reads, and read-only MCP hints.
- **`ahto task`**: list, tree, get, add, update, move, state, ready, rollup, plan, chain,
  late, export and import, using the output helpers of `cli/output.go`. It reaches the running
  gateway, or opens the store itself when no process holds it. Export and import use only the
  format of `src/task/export.go`.

### Found (code read 2026-11-29)

- **No command called a gateway.** Every command that needs a store opens it in its own
  process: `cli/function.go:241` opens the lake for `ahto function`. `cli/settings.go:144`
  opened the task store for `ahto serve` only, and `taskService` built the p2p signing options
  inline.
- **Two in-process gRPC pipes.** `src/protocol/registry.go:167` and
  `src/agent/service_test.go:35` each built a bufconn listener, a server and a client
  connection with their own code.
- **A refusal reached clients as "rpc error: ...".** The store's write helper
  (`src/task/store.go:547`) joined a guard's status with the rollback's nil error. The joined
  error still carried the code, but its message became the whole status string, so REST, gRPC
  and MCP showed `rpc error: code = FailedPrecondition desc = ...` as the message.
- **`plain(nil)` was an error.** `cli/function.go:160` turned a status into its message and
  answered an error with an empty message for a nil one. Its callers only passed errors, so it
  had not shown.
- **An empty cell.** `src/records/records.go:114` (`records.Dash`) already prints "-" for an
  empty value.
- **The open test.** The SQL test `state NOT IN ('done', 'dropped')` is written four times
  (`src/task/query.go:163`, `:369`, `src/task/write.go:213`, `:223`); the plan needs the same
  test in Go.
- **Cycles.** `AddLink` refuses a `depends_on` loop with a `WITH RECURSIVE` walk
  (`src/task/write.go:297`), so a loop can only come from an import of ops written before the
  guard or merged from two peers. The plan must still not hang on one.
- **DuckDB locks per process.** A second open of a held file from another process fails; a
  second open from the same process succeeds. A test cannot hold the store against the CLI in
  one process.
- **`src/internal` is closed to `cli/`.** The `cli` package sits outside `src/`, so Go refuses
  its imports of `src/internal/...`.
- **Speed.** A plan of the 10,000-task tree of `TestLargeTree` (15,000 hours at
  8 hours a day) answers in about 29 ms on the development machine and ends on 2032-01-18.

### Decided

1. **One plan behind three reads** (`src/task/plan.go`). `PlanTasks`, `GetChain` and
   `ListLate` each read the open tasks under the root (every open task when no root is given)
   once and work from the same graph.
2. **What a task waits on.** A task waits on its open `depends_on` tasks under the same root
   and on its open children: a parent ends after its children. A dependency outside the root
   is left out of the order.
3. **What comes first.** Of the tasks whose waits are over, the one due soonest goes first;
   undated ones last; then tree order. A task's due day is the soonest of its own and of every
   task waiting on it, so a dependency of an urgent task is urgent too. No task is placed
   before its `start_on`.
4. **Days.** A day holds `hours_per_day` hours, 8 when not given, at most 24. A task's hours
   fill the days one after another and may split across days. A task without hours takes no
   time and ends on the day it is reached. A parent without hours of its own is a milestone: it
   takes no day and ends with its last child. Every day is a working day.
5. **What does not fit is a miss**, with a reason: `overdue` (its due day is before the plan
   starts), `after_due` (the plan ends it after its due day), `dependency_cycle` (it is in a
   loop of dependencies, or waits on one; it is not planned) and `beyond_horizon` (it would end
   more than 3,660 days after the plan starts; it is not planned). A task that ends on its due
   day is on time.
6. **Paging.** `PlanTasks` pages by day. The counts and the last day come on every page, the
   misses on the first page only, so a caller reading every page sees each miss once.
   `GetChain` pages the chain; `ListLate` pages the late tasks.
7. **The longest chain** is the one with the most hours; between two with the same hours, the
   one with fewer tasks. Tasks in a dependency loop are answered in `cycle_ids` and left out.
8. **The CLI talks to a TaskServiceClient** in both cases, so every command has one code path:
   - When the store opens (no process holds it), `ahto task` opens it in its own process, as
     `ahto function` opens the lake, and serves `task.NewServer` over an in-process gRPC pipe.
     This needs no running gateway and writes with the same signing options as `ahto serve`.
   - When it does not open (usually because `ahto serve` holds it), it calls the gateway's gRPC
     at `protocol.listen`, with an unspecified host (`0.0.0.0`, `::`, or none) called on
     `127.0.0.1`; over TLS when `protocol.tls.cert_file` is set, trusting that certificate.
     When the gateway does not answer either, the error gives both reasons.
   - `--gateway host:port` calls a gateway without trying the store.
   Calling the gateway first was the other choice. It would make every command wait on a
   dial when no serve runs, which is the common case for a one-off command; opening first
   costs one failed open when serve runs.
9. **Errors are messages.** A command prints a service error as its message alone, never
   `rpc error: ...`; the store's write helper keeps a refusal the status it is.
10. **Output.** Tables, csv, json and jsonl through `cli/output.go`; json is the gateway's
    REST json (proto names, enums by name). `plan` and `chain` print a summary line to stderr
    in table form.

### Built (2026-11-29)

- `proto/ahto/task/v1/task.proto`: `PlanTasks` (`GET /v1/tasks/plan`), `GetChain`
  (`GET /v1/tasks/chain`) and `ListLate` (`GET /v1/tasks/late`), each `NO_SIDE_EFFECTS` and
  read only as a tool; `PlanDay`, `PlanItem` and `Miss`.
- `src/task/plan.go`: the plan (order by Kahn's rule, placement from a heap), the chain and the
  late list; `src/task/service.go`: the three rpcs.
- `cli/task.go`: `ahto task` with `list`, `tree`, `get`, `add`, `update`, `move`, `state`,
  `link`, `ready`, `rollup`, `plan`, `chain`, `late`, `export` and `import`; `cli/cli.go`
  lists it.
- `src/inproc`: the in-process gRPC pipe, folding the two bufconn copies; used by the
  registry, the agent test and `ahto task`.
- `cli/settings.go`: `taskOptions`, the signing options of `ahto serve` and `ahto task`.
- Fixes: `src/task/store.go` keeps a refusal's status whole; `cli/function.go` `plain(nil)` is
  nil.
- Tests:
  - `src/task/plan_test.go`: six table cases (dependencies and due days, no estimate, a day
    overflowing past the due day, a dependency loop, overdue with a parent and a start day, past
    the horizon), each checked through the plan, the late list and the chain; and the guards,
    the paging and the defaults of the three reads.
  - `src/task/store_test.go`: the 10,000-task plan, held to 500 ms (not under the race
    detector).
  - `cli/task_test.go`: every subcommand against a store the command opens, export into a
    second store, plain errors; the same commands through a running gateway when the store does
    not open, `--gateway`, and the error when neither answers.
  - `src/protocol/mcpbrief_test.go`: the three tools are read only.

### Not done

- No calendar: weekends and holidays are working days, and there is one worker. Assignees do
  not split the plan into tracks.
- A dependency on a task outside the root does not hold back the plan of that root.
- Over TLS the CLI trusts only `protocol.tls.cert_file`, not the system roots.
- The UI (chunk 3): the board, the plan view and the order inside a column are built ("Chunk 3,
  the board in `ui/app`" and "Chunk 3, the plan view and column order" below). Adding or
  editing a task from the board is not.

## Chunk 3, first pass: a board prototype (2026-11-30)

### Asked (2026-11-30)

The owner asked for the task tree in the UI as a kanban board, built with the UI ahto already has,
and shown first as a hosted page they can open. The board was discussed with the task service but
not built.

### Found (code read 2026-11-30)

- `ui/app` is React 19 with Tailwind 4. Its tokens come from the InOrbit UI frame
  (`src/frame/tokens.css`): the neutral scale, `--success`, `--warning`, `--destructive`, the six
  `--tone-*` colours and `--brand-amber`. Dark mode is the `dark` class on `html`.
- `ui/app/src/parts.tsx` holds the shared pieces a board needs: the outline and primary buttons,
  `Pill`, `Dot`, `Seg`, `Facts`, `Avatar`, `InspectorHead`, `KeyHint`, `Note` and the `FIELD` and
  `PICKED` class strings. The current page template is `LakeShell` (`ui/app/src/views/lake.tsx`)
  with `TopBar` and `StatusFooter` (`ui/app/src/views/workbench.tsx`): a top bar with the lake
  switch, search, bell and menu; a left rail of pages with hover tips; a scope panel; the main
  column; an inspector on the right; and a status bar.
- The UI has no task client yet. `TaskService` reaches the gateway over REST, gRPC and MCP
  (chunk 1), so the UI can call it like the other services once its client is generated.
- `--label`, `--accept` and `--evidence` on `ahto task` split a value at every comma, because
  urfave/cli v3 `StringSliceFlag` splits by default. `--accept "a, b"` stores two criteria.
  Fixed the same day; see "The comma fix" below.

### Decided

- **A board is the first view of chunk 3**, next to the tree and the plan this RFC names. The
  three read the same `ListTasks` answer; the board groups it by state.
- **Six columns, one per `State`**, in enum order, each with its count and its hours.
- **Scope follows `ahto task list [parent]`**: the board shows the children of one task, the
  root by default. A card with subtasks shows a rollup bar; clicking it opens its subtasks as a
  board, with the path as a breadcrumb. A switch shows the whole subtree instead, each card
  naming its parent.
- **A move is `SetState`** and runs the same guards. A refused move opens a dialog that names
  each guard from the `Refusal` detail and asks only for what clears it: evidence or a pull
  request for `evidence`, a reason for `reason`, and a force reason for any of them. A forced
  move lists the guards it skipped in the task's history.
- **Moves by drag, by the state switch in the inspector, and by keyboard** (Alt with the left
  or right arrow moves a focused card one column).
- **The board is a `LakeShell` page**: Tasks is a rail entry, the scope panel holds the task
  tree and the tasks waiting to start, and the status bar gives the counts.
- **The inspector** is `InspectorHead` and `Facts`: the path, the state switch, size, hours, dates,
  assignee, repository, pull request, subtree rollup, acceptance, evidence, notes, links (needs,
  needed by, relates, duplicates), subtasks and history.
- **Developer mode** adds the task id and version to each card.
- **The rail badge** on Tasks (and the bell) counts the ready tasks whose dependencies are done, as `ListNext` does.

### Built (2026-11-30)

- A design prototype as one hosted page, shown to the owner. The first version used the older
  header and centre nav of `app.tsx`; the owner asked for the current template, so the second
  version (2026-11-30) is laid out as `LakeShell`, with the class strings of `lake.tsx`,
  `workbench.tsx` and `parts.tsx` as they are, in light and dark. Below 1280px, where the
  inspector column is hidden, the picked task shows under the board.
- Its data is a snapshot of one node's task store (33 tasks) taken with `ahto task get -o json`,
  checked for private paths, names, emails and hosts before use.
- The guards run in the page with the rules of the Guards table. Each move prints the
  `ahto task state` line that makes it on a node, with a copy button. The page writes to no node.
- The comma split was logged as a task in the same store and fixed in its own PR; see "The
  comma fix" below.

### The comma fix (built 2026-11-30)

- **Found.** urfave/cli v3.14.0 reads `DisableSliceFlagSeparator` from the command that owns
  the flag (`setMultiValueParsingConfig`, command.go). Setting it on the root alone changes
  nothing: the test still stored `--label web,api` as two labels.
- **Decided.** Every command keeps commas. `cli.New` walks the whole command tree once
  (`keepCommas`) and sets the flag on each command, so a command added later is covered too.
  A slice flag takes one value per use, and each one says "repeat for more". `--state` on
  `ahto task list` still takes `doing,review`: a state name holds no comma, so `parseStates`
  splits it itself. Nothing in the repository passed a comma list to another slice flag
  (`--config`, `--branch`, `--tag`, `--ref`, `--commit`, `--repo`, `--kind`, `--role`, `--to`).
- **Built.** `cli/cli.go` (`keepCommas`), `cli/task.go` (`parseStates`).
  `TestTaskCommandKeepsCommas` in `cli/task_test.go` adds a task with `--label web,api
  --label p1` and `--accept "builds, and tests pass"`, closes it with `--evidence "CI green,
  run 7"`, reads it back as JSON, filters with `--state "ready, done"` and `--state
  backlog,doing`, and walks `New` to check every command. It failed before the fix with
  labels `["web" "api" "p1"]`.

### Not done in this pass

- Order inside a column (`MoveTask` with a rank) and adding or editing a task from the board.
  Order is built later, see "Chunk 3, the plan view and column order".
- The tree and the plan views. The plan view is built later; the "Whole subtree" mode is the
  tree view.

## Chunk 3, the board in `ui/app` (built 2026-11-30)

- **Built** in PR 147, recorded in full as chunk 81 of `atlas/prd/0002-ahto-ui-code-browser.md`.
  `#/tasks/<id>` shows a task's children, or its whole subtree, as six state columns with
  label filters and an inspector. The rail item sits after Debugger and is hidden on a public
  server.
- `ui/app/src/tasks.ts` is the client over `/v1/tasks`, `/next`, `/history`, `/{id}/state`
  and the `/v1/tasks/watch` stream. It reads a refusal or a conflict out of the error details,
  names what a move needs before it is sent, and computes rollups, columns and due tones.
  `ui/app/src/views/tasks.tsx` is the page.
- A move goes through `SetState`, so the server's guards decide; a refused move opens a dialog
  that names the guard and the tasks behind it, and the card stays where it was.
- The page follows `WatchTasks`, so a move from the CLI, an agent or another tab shows in
  about 0.2 s with no reload. This replaces the snapshot of the first pass.
- Proof (PR 147, 2026-11-30): 7 helper tests in `ui/app/test/tasks.test.ts`; headless Chrome
  against a gateway with a seeded tree of five tasks, at 1440, 1280 and 390 px wide, light and
  dark; a refused Ready to Doing move with an open dependency and an allowed Backlog to Ready
  move; two `ahto task state` moves from the CLI seen on the open page.
- Not built in this pass: order inside a column, adding or editing a task from the board, and
  the plan view. Order and the plan view are built in the next section.

## Chunk 3, the plan view and column order (built 2026-12-03)

### Asked (issue 296)

Build the plan view and the order inside a column in `ui/app/src/views/tasks.tsx`, reusing the
board and the "Whole subtree" mode. No parallel tree component. Keep API parity.

### Found

- The backend is complete: `PlanTasks` (`GET /v1/tasks/plan`) pages by day and puts the misses
  on the first page, and `MoveTask` takes `parent_id` with `before_id` or `after_id` and an
  optional `expected_version`. No proto, store or Go change was needed.
- The "Whole subtree" mode is already the flat tree view, so no separate tree component was
  built. A rank orders siblings only, so a card moves next to a sibling of the same parent.
- No duplicates were found. The new client code sits beside the existing calls in
  `ui/app/src/tasks.ts`.

### Decided

- One `#layout` switch (Board or Plan) on the same page. The plan reads every page of days and
  keeps the first page's misses and the last page's totals.
- Order is set by a drop on a card or by Alt+Up and Alt+Down on a focused card. Both call
  `MoveTask`, show the new order at once, and fall back to the server's order on a refusal or
  a conflict. The page follows `WatchTasks`, so the order shows in other tabs.

### Built

- `planTasks`, `missText`, `reorderArgs`, `siblingBeside`, `reordered` and `moveTask` in
  `ui/app/src/tasks.ts`; a `PlanView` and the drop and nudge handling in
  `ui/app/src/views/tasks.tsx`.
- Two tests in `ui/app/test/tasks.test.ts`: the plan paging and miss words, and the move
  arguments for a drop and a nudge. Both failed before the change.
- Live check on a local gateway with a four-task tree: the board order Design, Build, Test,
  Ship became Design, Test, Build, Ship after Alt+Up, then Test, Build, Ship, Design after a
  drop, unchanged after a reload, and the plan view followed it.

## Next chunks

3. **The UI**: the board, the plan view and the order inside a column are built. Left: adding
   and editing a task from the board.
4. **P2P**: exchange ops between the peers of a network, check their signatures, and apply the
   merge rule of ADR 0014.
5. **Connect**: the same service over Connect, when the gateway gets it.

## Not done

- Signatures of imported ops are not checked yet (chunk 4).
- `serve --stdio` next to a running serve gets UNAVAILABLE, because the running serve holds the
  file; `ahto mcp-tools` lists the task tools from a closed server.
- The peer id changes when p2p is turned on; ops written before keep the old one.
- Import takes compact JSON bodies only, the form Export writes.
- While Import applies the log again, a read may see the tables empty for a moment.
- `WatchTasks` follows the log by row order, so a stream started during an import may see its
  ops in log order rather than clock order.
  A resume (`after_hlc`) also sends the ops that reached the node after that op, whatever their clock
  says, so a change that arrives late is not lost (study 0147; Diagram: art-d62f7ce79c2373cab943).
- `GetTask` answers a removed task with `deleted` set; lists and trees leave it out.
- `ListNext` lists a ready parent as well as its children.
- The migration runs on every DuckDB adapter, not only the task store; the tables are small and
  empty there.

## Answers (2026-12-02)

Found by an MCP retest of main on 2026-12-02 (issues 300 and 302), decided and built in one PR.

- **`ListNext` and the backlog.** The RFC says `ListNext` answers ready tasks, so that stays:
  a new task is `backlog` until someone sets it ready. `PlanTasks` counts every open task
  (not `done`, not `dropped`, not removed). The two reads keep their meanings; the gap is
  closed by saying so. When no task is ready and open tasks are in backlog, `ListNext` answers
  a `hint` with how many and how to make one ready. The closed states are one list, `closedStates` in
  `src/task/plan.go`; the SQL list `closed` and `isClosed` derive from it, and the plan, the chain,
  the add guard and `ListNext` use them. The rules that treat `done` and `dropped` differently
  (evidence, reason, the rollup) name each state on purpose.
- **Empty fields.** Every MCP answer leaves out the fields that hold nothing: `null`, an empty
  string, an empty list and an empty object (a bare task over MCP went from 521 B to 104 B; a
  test caps it at 150 B). A `0` and a `false` stay, so a count of 0 still reads 0 (study 0031
  G11); an earlier cut that dropped them hid `truncated` and `next_start_line` from a line-paged
  `get_file`. There is one rule, `prune` in `src/protocol/mcpsize.go`, which every MCP answer
  goes through. REST, gRPC-gateway and the other surfaces keep writing every field, because
  dropping them there changes their shape. `transcode.MarshalOptions` is the one set of JSON
  options; its sparse form is used where the output is stored or exported.
- **A plan miss** names its task by `id`, `title` and `hours` and gives `due_on` beside it (`hours`
  was added 2026-12-07, issue 1159); the rest is read with `GetTask`.
- **Error details** use the proto field names (`task_ids`, `parent_id`) on every surface, like the
  body; `FromError` is the one place details are encoded. This changes the REST details, which
  were camelCase.

## One flag for every gateway client (2026-12-07, issue 1140)

- **Asked.** `ahto task` had no `--listen`, so a gateway on another port than `protocol.listen`
  (`ahto serve --listen 127.0.0.1:8088` with no settings file) was reachable only through
  `AHTO_PROTOCOL_LISTEN`. `mcp-headers` took `--listen`, the gRPC clients took `--gateway`.
- **Found.** Two flags and five copies of "settings to dial address" (`withGateway`,
  `withTasks`, `gatewayBase`, `mcp-headers`, `mcp-proxy`), each with its own default and
  wildcard-host rule.
- **Decided.** One flag, `--listen`, with `--gateway` kept as its alias (`gatewayFlag`), and one
  resolver, `gatewayTarget` (`--listen`, else `protocol.listen`, else the default, wildcard host
  on 127.0.0.1). Naming a gateway with either spelling skips the local store or lake, as
  `--gateway` did.
- **Built.** `task`, `agent`, `decide`, `agent tap`, `query` (with `--remote`), `self-review`,
  `p2p status`, `p2p guardian`, `p2p members`, `node`, `ui`, `mcp-headers` and `mcp-proxy` take
  the flag. `mcp-proxy` is new to it. A test dials `task tree --listen` against a settings file
  that names another address.

## MCP schema and answer details (2026-12-07, issue 1159)

Found 2026-12-07 on image d33a14f2 by calling the task tools over MCP.

- **Asked.** (1) `task_get_tree` listed `id` as required though empty means every project. (2) Results
  seemed to have no `structuredContent` although tools declare an `outputSchema`. (3) A miss in
  `task_list_late` and `task_plan_tasks` showed `"hours":0` for a 4 hour task. (4) A done parent
  took a new open child. (5) Chain, next, late and plan answered `{}` with no hint when nothing is open.
- **Found.** (1) `GetTreeRequest.id` carried `field_behavior = REQUIRED`; the MCP schema is derived
  from it. (2) `structuredResult` (src/protocol/mcp.go) is the one path for every tool, and it
  already sends `structuredContent` in the full view and in `?tools=schema`; the brief view lists no
  `outputSchema` on purpose and sends text only. No per-tool code exists, so nothing was added: see
  the PR for the smoke that shows each view. (3) `plan.miss` built the task from id and title only,
  and `prune` leaves a 0 in. (4) Only the `done` transition checked open children. (5) Only
  `ListNext` had a `hint`, set only when tasks sat in backlog.
- **Decided.** (1) Drop REQUIRED on `id` (regenerated). (3) Put `hours` in the miss task, the plan
  already has the row. (4) Refuse, with a new `parent_closed` guard in the shape of the others
  (`Refusal`, `FAILED_PRECONDITION`, task id of the parent); not forceable, because `AddTask`
  has no `force_reason`, and the way out is one `SetState` that reopens the parent with a reason.
  No documented flow adds under a done parent (every test and the import path keep working). A dropped
  parent is refused too: it is closed work as well. MoveTask is checked too (2026-12-07, issue #1160): the same
  `openParent` guard runs when an open task moves under a closed parent, so there is one rule, not two.
  `MoveTaskRequest` has no `force_reason`, like `AddTask`, so the guard is not forceable; a reorder
  under the same parent is not a new placement and passes, and a done or dropped task may move under a
  closed parent. The test sits next to the AddTask one in `TestGuards`. (5) `ListNext` sets its `hint` when nothing is open; `GetChain`,
  `ListLate` and `PlanTasks` get the same `hint` field with one shared text (`allDoneHint`).
- **Built.** `src/task` (guard, miss hours, hint), `proto/ahto/task/v1/task.proto` and the generated
  SDK, tests in `src/task/store_test.go`.

## Task get shows every set field in text (2026-12-07, issue 1158)

- **Asked.** `ahto task get` text output had no pr, acceptance or evidence rows, so a person on the
  CLI could not see why a task is done. MCP and `-o json` showed them.
- **Found.** The text rows were a hand-written list of nine fields; the json answer is the Task
  message itself.
- **Decided.** Read the rest from the message instead of listing them again: every set field of
  `Task` that the table does not print already (`taskShown`) gets a row, in field order.
- **Built.** `addTaskFields` in `cli/task.go`; a test in `cli/task_test.go` checks pr, acceptance
  and evidence in the text answer.

## Continued in RFC 0049 (2026-12-11)

Chunk 4 (P2P) is taken up in RFC 0049, phase 2: signed operation sync between peers, the merge rule of ADR 0014 with a warning on overwrite, and a TLA+ model.

## Folder scope (2026-12-14, tracking task 01M9RVNY644C17MBMKC74FZH2G)

- **Asked (owner, 2026-12-14).** Make ahto tasks a tool agents can rely on, so they stop
  forgetting open work. Chunk 1 is folder scope; a brief call and stale marking are chunk 2,
  not built here.
- **Found.** An agent working in `~/company/croai`, which is not a git repository, called
  `task_list_tasks` with no arguments. It got 94 open tasks from every project (ahto, Ahto
  Term, croai) in tree order; the croai ones were past the first page of 50, and the agent told
  the owner nothing was open there. Projects are root tasks, and the only ways to scope a list
  were `parent_id` (needs the id), `label` (needs a convention) and `repository_id` (there is
  none for a folder that is not a repository). Code read on 2026-12-14 at `bbd4dd46`: labels
  flow proto `Task.labels` and `AddTaskRequest.labels`, the op `body` (`src/task/store.go`),
  `setFields` in `apply`, the `tasks.labels` column, `scanRow`/`values` and `row.proto`; export
  and import carry the op log, so a new op field travels with them.
- **Decided.** A task gets `repeated string folders`: the absolute folders it is about, usually
  set on a project's root. It is set on `AddTask` and `UpdateTask` (mask path `folders`) along
  the same path as labels: one more op body field, one more column (migration
  `00021_task_folders.sql`). Paths are stored cleaned (`filepath.Clean`, no trailing slash,
  repeats dropped); a relative or empty path is `INVALID_ARGUMENT`. `ListTasksRequest.folder`
  and `ListNextRequest.folder` pick the live task whose `folders` hold the longest path equal
  to the folder or a folder above it, by whole segments (`/x/croai` holds `/x/croai/presenter`,
  not `/x/croaix`), so a sub-project bound to a subfolder wins over its parent. The listing is
  that task's subtree with the task itself, then the other filters as before; `depth` counts
  levels under it. `folder` with `parent_id` (or `roots`) is `INVALID_ARGUMENT`, as `roots`
  with `parent_id` is. When no task is bound, the answer is empty and a new
  `ListTasksResponse.hint` (and the existing `ListNextResponse.hint`) says no project is bound
  and how to bind one: `UpdateTask` on the root with `folders`, or `AddTask` with `folders`.
  Folders are not limited to roots: binding is by data, and the longest match makes nested
  bindings useful. An older node ignores the unknown op field, so it keeps the task but not the
  binding until it is upgraded.
- **Built.** `src/task/folder.go` (`cleanFolder`, `cleanFolders`, `boundFolder`, one
  `folderScope` helper shared by `ListTasks` and `ListNext`, and the hint); the `subtree`
  query in `src/task/query.go` gained a mode that starts at the task itself (`selfTreeArgs`)
  instead of a second query. The MCP tools take their descriptions from the proto comments,
  so the `ListTasks` comment now tells an agent to pass its working folder first and every
  new field is in the tools' input schemas. The CLI gained `--folder` on `task list`,
  `task ready`, `task add` and `task update` (made absolute against the working folder) and
  prints a hint to stderr. Docs: `docs/gateway.md` (folder scope), `docs/mcp.md`,
  `docs/commands.md`. The duplicate `list` helper in `row.values` was folded into the
  package one in `write.go`. Test: `TestFolderScope` in `src/task/folder_test.go` (two bound
  projects with children, a nested binding, `/x/croaix` with its hint, the refusals,
  `ListNext` scoped the same, and folders surviving export and import).
- **Built (2026-12-19, merged onto main 4d0af163).** The branch was merged with main: the
  migration is now `00021_task_folders.sql` (main took 00020 for `run_task_parent`), and
  `Task.folders` is field 24 (main took 23 for `assignee_kind`); the other new fields are
  `AddTaskRequest.folders` 17, `ListTasksRequest.folder` 11, `ListTasksResponse.hint` 4,
  `ListNextRequest.folder` 7. `BenchmarkListTasksFolder` in `src/task/folder_test.go` lists one
  project of five (200 tasks each): main's `parent_id` list 4.37 ms, 144010 B, 2058 allocs per
  op; on this branch the same list 4.48 ms, 152330 B, 2220 allocs (the extra `folders` column
  scanned per row), and the folder list 4.69 ms, 152392 B, 2227 allocs, so finding the bound
  project costs about 7 allocs. RFC 0020 on main had been cut to its last section by #1680;
  this change restores the full text from `bbd4dd46` and keeps the RFC 0056 amendment at the end.

## Amended by RFC 0056 (2026-12-14)

The merge rule is unchanged. Chunk 4 is cut into the steps of RFC 0056: only trees marked as shared
travel; what is signed gains `network`, `tree` and `prev_hash` (op hash v3); a `run` op kind carries
run summaries; the signature, the signer's right at that time and the clock are checked on import
and on sync.

## Short task answers (2026-12-23)

Diagram: art-8f409db720f2121f4a15

- **Asked.** Lists, trees and writes of tasks take a short form. Measured on 2026-12-23: by
  11:00 `task_list_tasks` and `task_get_tree` had brought agents 0.84 million tokens, twelve
  times all code answers of that day.
- **Found.** Every list, tree and write answers whole tasks: body, acceptance, evidence,
  version, authors and times. The CLI's text lists are already short (id, state, hours, due,
  title); only `--json` prints whole tasks. The source tools' `_truncated` and `next_skip` and
  the `max_bytes` cut bound an answer but do not make a task smaller, and the row batching of
  `src/protocol/mcprows.go` only shortens repeated field names. No short form existed.
  `mcpDefaults` in `src/protocol/mcp.go` could already set a request default for MCP calls.
- **Decided.**
  - One enum, `TaskView` (`TASK_VIEW_SHORT`, `TASK_VIEW_WHOLE`), as field `view` on every
    request whose answer holds more than one task or follows a write: `ListTasks`, `GetTree`,
    `ListNext`, `ListLate`, `GetChain`, `PlanTasks`, `AddTask`, `UpdateTask`, `MoveTask`,
    `SetState`, `CreateTaskIssue`. `GetTask` stays whole. `AddLink`, `RemoveLink`,
    `AddComment`, `RemoveTask` and `SyncIssues` answer no task.
  - A short task is `id`, `parent_id`, `title`, `state`, `due_on`, `assignee` and `waits_for`
    (new field: the open tasks it depends on, the same guard `ListNext` uses). The answer says
    `short: true` and leaves unset fields out. A removed task (`include_deleted`) keeps
    `deleted: true`, so it does not look like one to start.
  - A write of one task also keeps its `version`, the `expected_version` of the next write;
    lists, trees and next go without.
  - A write that has happened never reads as failed because of its short form: `waits_for` is
    asked for with a context the caller's leaving does not end (2 s at most), and if that
    fails the node logs it and answers without the field. Such an answer then looks like that
    of a task that waits for nothing; `ListNext` and `GetTask` still tell. A read's error
    stays an error.
  - Unspecified stays whole for the API, so Ahto Term and the web UI do not change. An MCP call
    that leaves `view` unset asks for short when the connection's tool list shows the tool, as
    an agent's does (`?tools=core+task`, `all`). A call of a tool the list does not show answers
    whole: Ahto Term reads tasks on `?tools=core` and needs body, version, evidence and pr, and
    copies already installed send no `view`. The client's name was not used (checked 2026-12-23):
    stateless HTTP answers a `tools/call` with no `clientInfo` from `initialize` (go-sdk 1.9.1),
    and `User-Agent` is whatever each harness, or `ahto mcp-proxy --client`, puts there. An
    agent on a bare `/mcp` (the default list is `core`, without the task tools) gets whole, which
    costs tokens and breaks nothing. A connection that lists them by `?tools=all` or by the
    node's `default_tools` gets short, whatever program it is; no program of ours reads tasks
    that way (searched 2026-12-23: web and CLI use REST and gRPC, Mobile has no MCP client). An
    explicit `view` always wins (`TestShortOnlyWhereTheToolIsListed`). The rule reads the request's shape, not a list of
    tools: a `view` enum with a `_SHORT` value. Another service joins with the same field and one
    line in `shortKeeps` (`src/protocol/short.go`).
  - The gateway cuts the answer, after the never_share filter has judged the whole task (the
    filter reads fields the short form drops) and before a keyed answer is stored, so a replay
    is short too. `waits_for` is a list of task ids the filter judges like `task_ids`, so a
    barred blocker is not named.
  - The store does not read `body`, `acceptance` or `evidence` for a short list, tree, next or
    chain, and does not read a plan's text at all.
- **Built.** `src/protocol/short.go`, `src/task/short.go`, the rule in `mcpDefaults` and `hiddenCall`, sparse
  marshaling of short answers in `transcode.ToJSON`. `TestEveryTaskAnswerHasAShortForm` fails
  when a new task rpc answers tasks without `view` and `short`.
- **Measured.** 50 tasks with bodies of 1 to 3 kB and 5 criteria, over MCP (tokens = bytes/4):

  | Tool | Whole | Short |
  |---|---|---|
  | `task_list_tasks` | 131,602 B | 8,815 B (2,203 tokens) |
  | `task_get_tree` | 135,182 B | 9,806 B (2,451 tokens) |
  | `task_list_next` | 51,669 B | 3,494 B |
  | `task_update_task` | 3,714 B | 284 B |
  | `task_get_chain` | 2,693 B | 188 B |
  | `task_plan_tasks` | 6,788 B | 6,313 B (mostly days and items) |

- **Missed.** The aim was under 2,000 tokens for 50 tasks. A task costs about 107 bytes plus its
  title, so the aim holds up to titles of about 45 characters; these have 55. Two ways are open
  and neither is built: answer rows and columns over MCP, and drop the empty rollup of a leaf
  from a short tree.
- **Hot path.** Task list and tree reads, 50 tasks, 6 runs each on a 16-core Linux host. The
  whole form is not slower than main: list 12.0 to 12.8 ms and 2806 allocs/op (main 12.3 to
  13.0 ms, 2806 to 2817), tree 11.6 to 12.1 ms and 2967 (main 11.8 to 12.5 ms, 2968). Short
  against whole on the branch: list 163 KB/op against 290 and 2008 allocs against 2807, tree
  178 KB against 303 and 2271 against 2969, but 1 to 2 ms slower for the query behind
  `waits_for`. In the profiles both forms spend most CPU in DuckDB; the short list drops the
  string copies of the bodies (26 MB of 117 in the whole list's allocation profile).
