---
kind: rfc
number: 20
title: A native task tree in every ahto node
status: accepted
date: 2026-11-29
public: false
summary: "Every ahto node keeps one task tree (projects, epics, tasks, any depth) in a DuckDB file that only `ahto serve` opens. A write is an op in an append-only, hashed and signed log; the tables are the log applied in (hlc, peer_id) order, so peers can merge later by exchanging ops. Guards refuse a write that breaks a rule unless it gives a force_reason, a stale expected_version answers ABORTED with the current row, and the TaskService reaches REST, gRPC and MCP through the existing gateway. Chunk 1 builds the store and the service on one node; the CLI, the UI, P2P and Connect come later."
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
4. **Only `ahto serve` opens the store**, read-write. Any other command, and a serve whose store
   does not open because another process holds the file, serves the TaskService closed: every
   call answers UNAVAILABLE and says why.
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

## Next chunks

2. **Planning**: plan by date (fit the open tasks into the days before their due day by hours),
   the longest chain of dependencies, and what is late.
3. **The CLI and the UI**: `ahto task` commands over the same service, and a tree view in the
   workbench.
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
- `GetTask` answers a removed task with `deleted` set; lists and trees leave it out.
- `ListNext` lists a ready parent as well as its children.
- The migration runs on every DuckDB adapter, not only the task store; the tables are small and
  empty there.
