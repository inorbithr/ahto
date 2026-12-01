---
kind: rfc
number: 33
title: Agent runs and their changes, queryable with SQL and as functions
status: draft
date: 2026-11-30
public: false
summary: "The run table already lives in DuckDB (runs.duckdb, RFC 0024), outside the lake on purpose. Nothing is copied into the lake. The query engine gets three admin-only views over the live run store (runs, run_events, run_changes) and two built-in functions (run_changes, run_summary). The patch summary of a run is stored as a row of a new run_patches table when the patch event lands, so one SQL query on the caller's gateway lists per run the changed files, the commands, the hosts and the commit and diff hash. Every text is cleaned (printable, secret scan, URL logins) before it is stored. A caller that is not a network admin gets permission denied."
---

## What was asked

The last step of the first milestone. After

```
ahto agent run claude --on <peer> --provider firecracker <repo> "<task>"
```

one SQL query on the caller's gateway must list, per run, the changed files, the commands
run, the hosts contacted and the final commit or diff hash. The query must go through the
existing query path (`source_run_query` and the query service), not a new endpoint.

The ask also named:

1. Tables or views for runs and run events, with a `run_changes` view: run id, peer,
   provider, agent, repository, commit, files changed, commands, hosts, state, start and
   end times.
2. A write path where rows land as they happen.
3. One documented SQL example that answers the milestone question.
4. Redaction: anything stored must be free of credentials and tokens, in any encoding.
5. Permissions: the run tables are admin only, like `AgentService` since #137.
6. The query scope rules of `src/query/scope.go` apply to the new tables.

A second part asked for bounded built-in functions over the same data, in the existing
"agent tools" pattern (`src/source/agenttools.go` and `function.Builtin`): `run_changes`
and `run_summary`. The aim is that an agent asks a function for exactly what it needs
instead of sending a long SQL text and reading back every event.

This PR is based on `main` at 066275b (2026-11-30), which has #151 (agent dispatch, RFC
0030) and #159 (query time bound, rate limits and idempotency keys, RFC 0032).

## What was found

All of this was read in the code of `main` at 066275b on 2026-11-30.

### The run store is already DuckDB, and it is private on purpose

- `src/runs/store.go` keeps the run table in its own DuckDB file, `runs.duckdb`, mode 0600,
  outside `lake.dir`. Only `ahto serve` opens it (`cli/settings.go`, `runTable`).
- Its schema is `migrations/duckdb/00004_runs.sql` (`runs`, `run_events`) and `00005`.
- Every event is written as it happens: `Store.AddEvent` inserts the event and bumps
  `runs.last_seq` in one transaction under the store's write lock.
- Each event text passes `clean()`: it is clipped, `secscan.Redact` hides secrets,
  `git.Redact` hides URL logins, and it is clipped again to `MaxText` (8 KiB).
- At run end the recorder in `src/agent/runs.go` writes one `patch` event whose text is
  `PatchText(patch)`: the files, commands, hosts, base commit and diff hash as plain text.
  The structured `agent.Patch` (`src/agent/agent.go`) is not stored anywhere else.

### The lake is readable by every member, and in public mode by anyone

- The lake (`src/lake`) holds crawl output as Parquet. `lake.Run` (`src/lake/run.go`) is a
  crawl transaction under `runs/`. It is not an agent run; the names only overlap.
- `SourceService.RunQuery` is read-only and not admin-only in
  `src/identity/authorize.go`. Members call it, and in public mode so does anyone.
- So copying run rows into lake Parquet would hand them to every caller who can query.
  Scope rules (`src/query/scope.go`) narrow repositories, not tables, so they would not
  stop that.

### How a query reaches DuckDB

- `src/query/query.go` opens one in-memory DuckDB with a replacement scan over a `views`
  map: a bare table name in a query becomes the SQL of a view. Table functions (`file_role`)
  are registered through the `functions` list.
- `src/query/workbench.go` runs every client query through `limited`: read-only check,
  `DESCRIBE`, masked columns, then a row cap. `Select`, `SelectEach` and `SelectArrow` all
  use it.
- `src/adapters/duckdb/functions.go` already has table functions in Go (`duckdb.Table`)
  that bind with the query's context and stream rows lazily.
- #159 added `admitQuery`, a time and concurrency bound for a public query.

### Built-in functions

- `src/function/builtin.go`: a `Builtin` has a name, params, columns and a run function.
  `check` refuses a call with no repository (`"%s needs a repository"`).
- `src/source/agenttools.go`: the agent tools (`explain_symbol`, `symbol_history`,
  `similar_code`, `impact`) share one section layout (`section, path, line, name, detail`),
  `sectionLimit` and `cut`, which keeps the first rows of each section and adds a `more` row.

## What was decided, and why

### Views over the live store, not copies in the lake

The run store is already DuckDB and already has the rows. Copying them into the lake would
widen who can read them (see above) and add a second copy to keep in sync. So nothing is
written to the lake. The query engine reads the live run store through three views:

| View | What it is |
| --- | --- |
| `runs` | one row per run, the columns of the `runs` table |
| `run_events` | one row per event: run id, seq, kind, text, time |
| `run_changes` | one row per run, with the patch summary columns |

The views are table functions in Go registered with the query engine, and the bare names
resolve through the existing replacement scan. Each one checks, when DuckDB binds it,
that the query's context carries the run store. Only an admitted admin query carries it.

### What is stored

- `runs` gains `provider` and `repo` (migration 00006). The caller's gateway sets them from
  the dispatch request; the peer sets them from the run it took. The repository URL is
  cleaned (a login in it is refused by `checkDispatch` already, and `git.Redact` hides one
  anyway).
- A new table `run_patches` holds the patch summary of a run: `files`, `commands`,
  `hosts`, `refused_hosts` (lists), `base_commit`, `diff_sha256`, `diff_truncated`,
  `lists_cut`. It is written in the same transaction as the `patch` event, at run end. The
  patch is only known at run end, so this is the existing pattern; every other event still
  lands as it happens.
- The diff itself is not stored. Its hash is.
- `agent.Patch` now embeds `runs.Patch`, so there is one patch summary type.

### Write path: as it happens

Runs and events already land as they happen; nothing changes there. The patch row lands
with the patch event at run end. A view reads the store live, so a query sees a running
run, its events so far, and its patch row once it ends.

### Retention

The views add no retention of their own. `runs.Prune` deletes a run's events and its row
after `agent.runs.keep`; it now deletes the `run_patches` row too.

### Redaction

Every text that reaches the store, from the caller or the peer, goes through `clean()`.
This PR adds `words.Printable` to `clean()`, so control characters from a peer are gone
before they are stored, not only when printed. Each item of the patch lists is cleaned on
its own. The query output then also passes the existing masked columns of `limited`, which
hide an email address in text as `[email hidden]`; an email column reads as its salted
hash (ADR 0028). The built-ins and agent tools mask their text
with the same `query.HideEmailsSQL`, so every answer writes `[email hidden]`. This is one
placeholder since 2026-12-01; before, the agent tools wrote `<email>`. A login in a
repository URL shows as `***` (`git.Redact`).

The `running` event text names the run's work directory. It is a host path, but it stays
in the private run store, which only an admin can read. It is not new.

### Permissions

- The run views and functions are admin only. "Admin" is the same rule as
  `AgentService` since #137: a fresh session whose credential holds the network-wide admin
  role (`Store.Recheck`), and never in public mode (`agent.Refuse`).
- The check runs in the query service, before the query is planned: only then is the run
  store put in the query's context. A view used without it fails with permission denied,
  whatever the SQL around it (a CTE, a join, `query_table`, a direct call of the table
  function).
- Scope rules narrow repositories; the run views name no lake repository, so a scoped
  credential (which is never network-wide admin) cannot read them at all.
- The check is asked once per query, when DuckDB first binds a run view (`query.WithRuns`).
  A query that names no run view never asks. A refusal is `query.ErrDenied`, built by
  `query.Refusal`, and keeps the reason, so REST answers 403 and gRPC `PermissionDenied`.
- Only three paths attach the check: `RunQuery`, `StreamQuery` and the run built-ins (by
  `function_call`, `ahto function call` or the function Arrow stream). The Arrow SQL route
  (`/arrow/v1/<repo>/query`) and the SQL of a stored function never attach it, so they
  cannot read a run view, even for an admin.
- The time bound and rate limits of RFC 0032 apply unchanged: `RunQuery`, `StreamQuery`
  and the run built-ins all pass `admitQuery`.

### Queries become functions

An agent that wants the changes of a run can send SQL over `run_events` and read every
event back, or call a function that returns exactly the summary, bounded per section.

- `run_changes(run_id, limit)`: sections `files`, `commands`, `hosts` and `commit`. Each
  section keeps at most `limit` rows, and a cut ends with a `more` row that says how many
  were left out. Without `run_id` it shows the latest run.
- `run_summary(state, since, limit)`: one row per run with state, peer, provider, agent,
  repository, commit, times, and the counts of files, commands and hosts.

Both follow the agent tools exactly: the same section columns, `sectionLimit`, `cut` and
`limitParam`. They are admin only (the same check as the views), they are not cached, and
they work through `function_call` on MCP and `ahto function call`. They name no
repository, so `function.Builtin` gains one flag, `NoRepository`, which makes `check`
accept a call without one. No other built-in sets it, so nothing else changes.

The `commit` section holds the fields of the run. Its rows have a rank of 0 or less, and
`cut` now always keeps such rows and does not count them, so a small `limit` never hides
the run's state or diff hash. No other built-in has such rows, so their answers are the
same.

Measured on 2026-12-01 by `TestRunBuiltins` (`src/source/runs_test.go`), for one run with
206 events, 12 files, 3 commands and 3 hosts. Bytes are the JSON body of the answer;
tokens are a rough estimate, bytes divided by 4.

| What the agent reads | Bytes | About tokens |
| --- | ---: | ---: |
| `SELECT * FROM run_events WHERE run_id = ...` (206 rows) | 38151 | 9500 |
| `SELECT * FROM run_changes WHERE run_id = ...` (1 row) | 813 | 200 |
| `run_changes(run_id)` built-in, default limit | 2327 | 580 |

The built-in answers about 6% of the raw events. The view is smaller still, but its lists
have no bound and the agent has to know the SQL. The built-in is bounded per section,
says what it left out, and takes two arguments. The test fails if the built-in answer
is a tenth of the events or more.

As the system grows, a heavy query that agents send often should become a built-in in
the same way: a short description in `function_list`, a few arguments, and a bounded,
sectioned answer. The agent then sends less and reads exactly what it needs.

## What was built

- Migration `00006_run_patches.sql`: `runs.provider`, `runs.repo`, the table
  `run_patches`.
- `src/runs`: `Patch`, `AddPatch` (patch event and row in one transaction), `Views` and
  `Store.Rows`; `clean()` gains `words.Printable`; `Prune` deletes the patch row.
- `src/agent`: `Patch` embeds `runs.Patch`; the recorder writes the patch with
  `AddPatch`; dispatch stores provider and repository.
- `src/query/runs.go`: the run views as `duckdb.Table` functions, `WithRuns`, `Admit`,
  `RunSource`, `ErrDenied` and `Refusal`.
- `src/source/runs.go`: `Server.SetRuns`, the gate for `RunQuery` and `StreamQuery`, and
  the built-ins `run_changes` and `run_summary`, registered with the agent tools.
- `src/source/agenttools.go`: `sectionCols` shared, and the `cut` change above.
- `src/function/builtin.go`: the field `Builtin.NoRepository` and one condition in
  `check`. Nothing else in `src/function` changed.
- `cli/settings.go`: `ahto serve` hands its run table and the admin check to the source
  service.
- Docs: `docs/querying.md` ("Agent runs"), `docs/agents.md`.

## Proof

| Test | What it proves |
| --- | --- |
| `TestDispatchThenQuery` (`src/agent`) | the milestone: a run dispatched to a fake peer, then one SQL query lists its files, commands, hosts and diff hash; the peer's credential is in no view and no run table file, in any encoding |
| `TestRunViews`, `TestRunViewsDenied` (`src/query`) | the views join and are masked; without the gate or with a refusal, eight SQL shapes (CTE, join, `query_table`, a direct call) fail with `ErrDenied` |
| `TestRunTablePermissions` (`src/source`) | a non-admin, a public gateway, no run table and no check are refused by `RunQuery` (403), `StreamQuery` and both built-ins; the Arrow SQL route and function SQL are refused even for an admin |
| `TestRunBuiltins` (`src/source`) | the sections, the `more` row, the latest run, `not_found`, the `state` and `since` filters, `function_list` and a `Call` with no repository, the bytes above, and a fake key absent from every answer and from the file |
| `TestPatchWritePathAndViews`, `TestPatchIsCleaned`, `TestPrunePatches` (`src/runs`) | the patch row lands with the patch event, is cleaned per item and is pruned with its run |

The milestone query and its answer (from `TestDispatchThenQuery`):

```sql
SELECT run_id, state, peer, provider, base_commit, diff_sha256, files, commands, hosts
FROM run_changes ORDER BY created_at DESC LIMIT 10
```

```
<run id> finished linux firecracker <base commit> <sha256 of the diff> [key.txt main.go] [echo [secret] > key.txt go test ./...] [api.anthropic.com]
```

## Folded duplicates (2026-12-01)

A cleanup after this RFC folded code that existed twice into one implementation. Each
fold is its own commit. None changes what a query returns, except the email placeholder
and the two clip fixes below.

- Limits. `sectionLimit` in `src/source/agenttools.go` is now `limitParam` with a cap
  of 500 rows per section, not a second copy of the parameter.
- Email masking. The source package had its own `masked` and email pattern, which wrote
  `<email>`. It now calls `query.HideEmailsSQL`, the helper behind the workbench's
  masked columns. Every answer writes `query.HiddenEmail` (`[email hidden]`), and the
  pattern is the broader one the workbench already used.
- Email pattern fix. The broader pattern also took the redacted login of a repository
  URL for an address: `https://***@example.com/r.git` became `https:[email hidden]`,
  and the repository's host and path were lost. CI caught it in `TestRunBuiltins`. Only
  excluding `/` from the domain is not enough, because the local part then matches
  `//***` and the host is still eaten. The pattern now excludes `/` from both parts and
  needs one character other than `*` in the local part, so `***` is never an address.
  A first version needed an ASCII letter, digit or `_` there instead, which let an
  all non-ASCII local part such as `名前@example.jp` through; that is hidden again.
  `a.b@example.com` and `git@github.com` are still hidden, and a real login such as
  `https://user@example.com/r.git` still is too, with its scheme and path kept. The UI
  mask in `ui/app/src/query-data.ts` changed the same way. `TestHideEmails` (Go and
  SQL) and the `maskRows` UI test hold the same cases and failed before the fix.
- Test helpers. `querytest.Engine` (`src/query/querytest`) opens a read-only query
  engine over a fresh lake. The query and agent tests both use it. The source tests call
  built-ins through one `callBuiltin`, which holds the lookup, defaults and row loop.
- Tickers. The source poll and the sync scheduler tick run on `tick.Every`.
- Atomic writes. The audit mirror's watermark and the cgroup test events are written
  with `atomicfile`, not a fixed temp file and a rename.
- Process groups. `src/internal/procgroup` (`Own`, `Signal`, `CancelWith`) replaces the
  hand-written `Setpgid` and `Kill(-pid)` code in `src/agent`, `src/git` and the
  sandbox guest.
- Clipping. The sandboxed run's command list, forge message bodies and depwatch tool
  errors cut text by bytes and could split a UTF-8 rune. They now use `words.Clip`,
  which cuts at a rune boundary. A command list with invalid UTF-8 cannot be sent as a
  protobuf string, so this one is a fix, with a test that failed before.
- `epochSQL` and `unixTime` were listed as a pair but are not duplicates: one is a SQL
  expression, the other converts a Go integer to a protobuf timestamp. Both stay.

## A gateway with no lake (2026-12-01)

The run views are outside the lake, but the gateway first answered them only from the lake
engine, so a gateway that dispatches agents and has crawled nothing refused every run
query. Now, with no lake, `src/source` opens `query.OpenRuns`: an engine with the run views
alone, locked down with no readable folder, under the same admin check. The live run from a
second machine is in RFC 0030, "Live milestone from a second machine (2026-12-01)".

## Not done

- `ahto query sql` reads the local lake files, not the gateway, so it does not see the run
  views. They are read through `source_run_query`, `source_stream_query` or
  `POST /v1/source/query`. A CLI command that sends SQL to the gateway is separate work.
  `ahto function call run_changes` runs over the local lake too, so it refuses the two run
  built-ins; they are called on the gateway (`function_call`,
  `POST /v1/functions/{name}/call`).
- The MCP server instructions do not name `run_changes` and `run_summary` yet; they are
  listed by `function_list` like every built-in.

## Sources

- `main` at 066275b, read on 2026-11-30: `src/runs`, `src/agent`, `src/lake`,
  `src/query`, `src/source`, `src/function`, `src/identity`, `migrations/duckdb`.
- RFC 0024 (run table), RFC 0030 (agent dispatch), RFC 0032 (query time bound), all
  2026-11.
- DuckDB `ALTER TABLE ... ADD COLUMN` refuses a column with a constraint other than a
  default, so the new columns have defaults and no `NOT NULL` (DuckDB documentation,
  "ALTER TABLE", read 2026-11-30).
- The fold of 2026-12-01 read `main` at 0f3b329 on 2026-12-01.
