# Querying

Every table of the lake is a view in DuckDB, so any question about a repository is a SQL
query. This page lists the query commands, the macros that save the common joins, the
commands that answer without SQL and the tables.

## The query commands

```sh
ahto query tables                            # every table with its files, rows and bytes
ahto query schema commits                    # the columns of a table, with what each one means
ahto query sql "describe commits"            # the columns of a table, as DuckDB sees them
ahto query sql "select author_name, count(*) as commits
                from commits group by 1 order by 2 desc limit 10"
ahto query sql -o csv "select commit_oid, message from commits" > commits.csv
ahto query file report.sql                   # run every statement of a file, print the last result
ahto query explain "select ..."              # the plan of a query, with rows and time per step
ahto query export --format parquet --out authors.parquet "select ..."   # json, csv, parquet or arrow
```

`ahto query schema` with no table prints every table and column with its description, the lake's tables first and then the derived `fn_` tables, in the order `query tables`, the workbench schema and Flight SQL `GetTables` use.

The derived columns carry the descriptions of the function's manifest, as in the workbench. With no lake yet, `ahto query schema` still prints the lake's own tables (no error, nothing is opened); the derived tables need a lake.

## Macros

Four macros save the joins most questions need:

| Macro | Gives | Columns |
|---|---|---|
| `files_at(tree_oid)` | the files under a root tree, as `git ls-tree -r` | `path`, `mode`, `kind`, `oid` |
| `head_tree(repo)` | the root tree of the default branch in the last crawl (one value); `repo` as in `commits_of` | |
| `head_files(repo)` | the files of `head_tree(repo)`, from `tree_files` when it has every head | `path`, `mode`, `kind`, `oid` |
| `commits_of(repo)` | the commits a repository reaches, every crawled branch's; `repo` is an id, or a name such as `owner/name` when it is a literal | the columns of `commits` |
| `commits_of(repo, 'head')` | the commits the default branch of the last crawl reaches, what `git log` lists at `HEAD`; `commits_of(NULL, 'head')` is every repository's, so group on `repo_id` | `repo_id` and the columns of `commits` |

<a id="repository-names"></a>
A repository has three names, and every table and surface agrees on them: its id (`repo_id`, a
UUID, the only key in the other tables), its name (`repositories.display_name`, such as
`github.com/golang/go`, or the folder name of a local repository; the `name` of
`source_list_repositories` and the REPOSITORY column of `ahto repo list`) and its identity key
(`repositories.identity_key`, what `ahto crawl` prints). Every `repo` argument, `--repo`, `commits_of`,
`head_tree` and `head_files` takes any of them, and the end of a name (`golang/go`) when it is unique. In SQL,
to go from a name to the tables: `repo_id IN (SELECT repo_id FROM repositories WHERE display_name
LIKE '%/go')`.

A name that is more than one repository's is an invalid argument; name one by its id. So is a name or an
id written as a literal that is no repository of the lake. A name
that is not a literal (a column, a subquery) must be an id.

`kind` is `file`, `exec`, `symlink`, `gitlink` or `other`; `oid` is the blob, or the commit
of a gitlink; `path` is NULL when it is not valid UTF-8. For example:

```sh
ahto query sql "select path from head_files((select repo_id from repositories limit 1))
                where path like '%.go' order by path"
```

SQL sent to the gateway (the SQL workbench, functions, Arrow) refuses `files_at` and
`WITH RECURSIVE`: DuckDB does not hold a recursive walk to the memory limit, and one old
Linux tree took more than 5 GB in 5 seconds. Use `head_files`, or the files API at a
commit, which walks one level per query. The local `ahto query` commands still run them.

## Without SQL

```sh
ahto files                        # the files on the default branch: path, mode, object id, language
ahto files --at v1.2.0 cmd/       # under cmd/ at a tag, branch or full commit or tree id
ahto history README.md            # the commits that changed a file or directory, newest first
ahto inspect HEAD                 # one commit, tree, blob or tag, like git cat-file -p
ahto inspect --ast HEAD:main.go   # the syntax tree of a source file
```

`history` follows first parents, like `git log --first-parent --no-renames -- <path>`.
The `history` and `owner` sections of the `explain_symbol` tool also go on at the path a file had before a commit moved
it without an edit; a file that was edited in the same commit starts there.
`files` and `history` pick the only repository in the lake, or take `--repo`.

Every command prints a table by default; `-o json`, `-o jsonl` and `-o csv` give machine
output.

## Functions

`ahto function list` shows the functions over the lake: built-ins such as `hot_files`,
`lone_maintainer`, `largest_functions`, `todo_comments`, `top_imports`, `releases`,
`commit_heatmap` (commits by weekday and hour, on the author's clock or UTC),
`repo_summary` (one row per listed repository: commits, authors, first and last time,
head and its subject), `shared_authors` (people who committed to two or more listed
repositories, with the repositories and their commits; `repository` keeps those who
touched that one; a fork shares its parent's commits, so it counts as a second
repository; one person is one author email, or the name when the email is empty, and
no `.mailmap` is applied across repositories) and `security_fix_commits`, and the WebAssembly functions in the
lake's `functions` folder.
The agent built-ins answer one question in one call: `explain_symbol` gives a symbol's
definition and doc, callers, callees, references, tests and the CVE or GHSA fix commits among
the commits that changed its file (`security`); `name` takes up to 8 names, each answered
under its own `symbol` row, and `section` asks for history, owners, the files that change
with its file (`co_change`), the lines of its definitions (`code`) or a type's members
(`member`; `all` is every section but those two); `impact` gives what a change reaches: a diff or `paths`
from the commit, a symbol (`name`, such as `Server.Close`) or a file or folder (`path`). With `signatures=yes`, each `symbol` row of `impact` also has `signature` (the declaration as written up to its body, such as `func (s *Server) Open(ctx context.Context, name string) (*Engine, error)`; when the file text is not in the lake, the name and the parameters and results only), `exported` (visible outside its file or package by the language's rule: Go upper-case, TypeScript and JavaScript `export`); the other rows, and every row without `signatures=yes`, leave the two empty. The language is the path's extension.
`relevant_tests` takes the same inputs (and `reaches=yes`, which fills a `reaches` column with the changed files each test is linked to) and gives the tests to run, each with its
command: `go test`, `pytest`, `cargo test` (with `--manifest-path` of the nearest Cargo.toml when the crate is not at the root) or `cd <package> && npx vitest run` or `npx jest` for a JS or TS test file (only when a config or package.json shows the runner, else empty; an `it()` or `test()` whose title is plain words adds `-t '<title>'`). For Java and Kotlin it gives `gradle test --tests '*.Class[.method]'` or `mvn test -Dtest=Class[#method]`, for C# `dotnet test --filter 'FullyQualifiedName~Class[.method]'`, and for C and C++ `ctest -R <file>`, each from the folder of the nearest build file (build.gradle, pom.xml, a .csproj, CMakeLists.txt); a name that is not plain words adds no filter, and a path that is not plain gives no command. A Rust `#[test]` in a `mod tests` inside `src` counts as a test, and a `use foo::add` in `tests/*.rs` reaches `add` in another crate's `src`. A relative JS or TS import (`./a`, `../lib/a.js`) links a test to what it imports. A Swift `@Test` function, in any file, counts as a test, as does a `test...` method of an `XCTestCase` in a test file; Swift rows give no command. A Dart `test()` or `testWidgets()` call counts as a test, and a `package:` or relative import (with its `export`s and `part`s, and `as` and `show`) links a test to what it imports; Dart rows give no command. A bare Swift call or type name (`add(1)`, `Circle(radius: 1)`) reaches a top-level definition anywhere in the same Swift Package Manager module (`Sources/<Module>/`), and from that module's tests (`Tests/<Module>Tests/`); outside that layout only the same folder is linked. Visibility is not read, so a `fileprivate` name can match from another file. Lakes made before this need a re-parse of Rust, JS and TS files for the new rows; Swift files are parsed by the first `ahto parse` or crawl of a version that reads Swift; the same holds for Dart. `ahto check affected` runs them for the working tree's change
([checks](checks.md#run-the-tests-a-change-reaches)). `explain_change` says why code is as it is: a symbol's definition, and
for a symbol or a path the commits that changed it and who owns it; for a diff, the same
for every symbol and file the diff touches. An unknown name or path gives one `not_found` row, not an empty
answer. These are cached per full commit id, so a second call for the same commit is
answered from memory;
`commit_diff` gives the diff a commit makes against its first parent (one row: `commit`, `patch`,
`truncated`), as `git diff-tree -p` prints it; `path` keeps the changes under a path and
`max_bytes` (default 1 MiB, at most 3 MiB, so the answer fits the gateway's 4 MiB message) cuts it at a whole line. `ahto show` prints it. To search diffs: the
commits that changed a path are `history`, `changes_since` with `path` or the `path_changes`
table, and the commits that added or removed an exact text are `introduced_by`; with `match=regex` its `text` is a regular expression (RE2, at most 1000 bytes, not empty-matching) and it lists the commits that change how many times it matches in a file, as `git log -S --pickaxe-regex`. An invalid pattern is `invalid_argument`.
`changes_since` takes `rev` (a branch, tag, commit id or a short id) and gives the
commits after it that are reachable from the head, newest first, merges left out: commit,
time, author (no email), subject, body, the files and the paths. `path` keeps the commits
that touched a path, `limit` caps the rows (default 50). An unknown `rev` is an error that
names it. `hot_files` takes a rev as `since` too; a number or an RFC 3339 time is still a
time, so a digit-only value is read as Unix seconds, not as a short id. The history
section of `explain_symbol` and `explain_change` and the `body` column of `symbol_history`
carry the commit message after its first line, emails hidden, cut at 2 KiB (300
characters in the sections) and ending in `…` when cut;
`explain_symbol` is also cached per advisory sync, so a sync never leaves its `security`
section stale. A call's run record is written behind the
answer, at most 100 ms later, and `ahto serve` writes what is left when it stops.
`ahto function call <name> [key=value...]` runs one and prints its rows:

```sh
ahto function list --category quality
ahto function call hot_files path=src/ limit=20
```

A wasm function is a folder with a `function.yaml` and its module; `examples/functions`
has one that counts TODO and FIXME per blob. A column in `output.columns` is its type
(`todos: int32`) or a type with a description, which `ahto query schema fn_<name>` shows:
`todos: { type: int32, description: TODO comments in the blob }`. A folder without a
`function.yaml` is refused with `no function.yaml in <folder>`. `ahto function new <name>` writes a new one that
builds without an ahto checkout, and `ahto function test <folder>` runs it once without adding
it, keeping a run or filling the cache (`run` is another name for `call`):

```sh
ahto function new line_count && cd line_count && go mod tidy && go test ./...
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o line_count.wasm .
ahto function test . --rows 'SELECT DISTINCT blob_oid FROM file_versions LIMIT 10'
```

Over the gateway the same try is `function_test`, and `function_add` also takes a module by
URL (`fetch`: the manifest, an https `module_url` and its `module_sha256`), so a remote client
does not send the module in base64. The design is in
[the functions design document](../atlas/rfc/0007-functions-over-the-lake.md).

## Agent runs

`ahto serve` keeps a run table of every agent run it dispatched or ran
([agents](agents.md)). A network admin of that gateway reads it with SQL as three views,
through the gateway's query calls: `source_run_query` and `source_stream_query` over MCP,
or `POST /v1/source/query` and `GET /v1/source/query/stream`. The run table is not in the
lake, so a gateway that only dispatches agents and has crawled nothing answers these views
too (any other table is missing there). `ahto query sql` reads the lake files on this
machine, so it does not see them unless you send the statement to the gateway with
`--gateway` or `--remote` ([below](#query-a-running-gateway)).

| View | One row per |
|---|---|
| `runs` | run: agent, model, provider, repository, peer, state, times, exit code, error, and its `input_tokens`, `output_tokens`, `cached_tokens`, `cost_usd`, `turns`, `tool_calls` and `failed_tool_calls` |
| `run_events` | event of a run: a state change, a line of the agent's output, a tool call |
| `decisions` | call of the decide service: caller, provider, model, a hash of the question names, a keyed hash of the state (never the state), the answers as JSON, `calibrated`, the `outcomes` later recorded and `outcome_at`, `latency_ms` and whether any answer abstained ([configuration](configuration.md#decisions)) |
| `run_changes` | run, with what it changed: the files, the commands it ran, the hosts its sandbox reached or was refused, the base commit and the SHA-256 of its diff |

After `ahto agent run claude --on linux-1 --provider firecracker <repo> "<task>"`, one
query lists what each run changed:

```sql
SELECT run_id, state, peer, provider, base_commit, diff_sha256, files, commands, hosts
FROM run_changes ORDER BY created_at DESC LIMIT 10
```

```text
01M8QBPTSDQPMEB2Y91CWF2QGM finished linux firecracker 0123456789abcdef0123456789abcdef01234567 3dc6a6b0c2093bf9ee77c97d7702eefc19255c6186659c14d69a594d62c3df33 [key.txt main.go] [echo [secret] > key.txt go test ./...] [api.anthropic.com]
```

Every text in the run table was cleaned when it was written: secrets and credentials
masked (`[secret]`), logins dropped from URLs, control characters removed. A query answer
also hides email addresses. Anyone else, a gateway without a run table and a public
gateway are refused with `PERMISSION_DENIED` (HTTP 403). The Arrow query route and the SQL
of a function never read the run views.

Two built-in functions answer the common questions in a few rows, so an agent does not
read every event: `run_summary` (one row per run with its model, tokens and cost, filtered by `state` and `since`) and
`run_changes` (one run's fields, files, commands and hosts, each list cut at `limit` with
a row that says how many were left out). A network admin reads every run. Anyone else
who is signed in reads only the runs they started: each run keeps `started_by`, the person the
gateway signed in, and these two built-ins add `started_by = ?` for them. Another
person's `run_id` answers exactly the `not_found` row of an id that does not exist, and
with no `run_id` `run_changes` answers the caller's latest run. A run with no `started_by`
(made with identity off, or before the column) is an admin's only, and the SQL views
above stay admin-only. They take no repository, and run on the gateway: the MCP tool `function_call`, or
`POST /v1/functions/{name}/call` with the arguments, such as
`{"args": {"run_id": "01M8QBPTSDQPMEB2Y91CWF2QGM", "limit": "20"}}` for `run_changes`.
`ahto function call` runs functions over this machine's lake, where there is no run
table, so it refuses these two.

The design is [RFC 0033](../atlas/rfc/0033-agent-runs-in-sql.md).

## The tables

| Table | One row per |
|---|---|
| `repositories`, `remotes` | repository, and each URL it was crawled from |
| `crawl_runs`, `snapshots` | crawl, and each distinct state of a repository's refs |
| `refs`, `ref_updates` | ref in a snapshot, and each time a ref moved |
| `commits`, `commit_parents` | commit (author, committer, dates, message), and each parent link |
| `repo_commits` | commit a repository reaches |
| `tags` | annotated tag |
| `trees`, `tree_entries` | directory, and each file or directory in it |
| `blobs` | file content (size and line count; the bytes stay in the mirror) |
| `blob_contents` | text of a file that is valid UTF-8, has no NUL byte and is at most 1 MiB |
| `changes` | file a commit added, changed or deleted, against its first parent |
| `file_versions` | file at a version: language and vendor, generated, test and docs flags |
| `submodules`, `languages` | submodule in `.gitmodules`, and each known language |
| `tree_files` | file under the root tree of a crawled ref tip (a read model) |
| `path_changes` | row of `changes`, sorted by path, with its author, subject and blob facts (a read model) |

The read models are derived from the tables above, so the code browser reads one table for
a tree or a history. A crawl brings them up to date after it publishes, and
`ahto storage derive` does the same on its own.

The parsing tables (symbols, imports, calls and the syntax trees) are in
[parsing](parsing.md), and the advisory tables in [security](security.md).

## Query a running gateway

`ahto query sql` and `ahto query file` read the lake files on this machine. Add
`--gateway host:port`, or `--remote` for the gateway at `protocol.listen`, and the
statement goes to that gateway's `RunQuery` call instead, the one `source_run_query` and
`POST /v1/source/query` use:

```sh
ahto query sql --remote -o csv "select run_id, state, cost_usd from runs order by created_at desc limit 5"
```

The gateway signs the caller in and authorizes the call as it does any other, so you see
only what your role allows: a caller without rights gets the gateway's own refusal, and the
run views answer a network admin only. The output formats are the same as for a local
read, and so are the values, with two differences: a BLOB prints as base64, not as a quoted
string, and the gateway hides every email address.
The gateway takes one `SELECT` or `WITH` statement (so `query file` with several
statements is refused), at most `--limit` rows (1000 by default, 100000 at most) and runs
for at most `--timeout` (10 seconds by default, 60 at most); an answer cut at the limit
says so on stderr. `--limit` and `--timeout` are refused without `--gateway` or
`--remote`, and a negative value is refused too.

The gateway runs each such query in a process of its own with an operating-system cap on
its time and memory (see [Configuration](configuration.md#public-mode)), so a query that
runs away ends itself with a clear error and the gateway stays up.

The gateway's answer names the DuckDB type of each column (`types`, as `GetSchema` names
them), and the command prints each value by its type as a local read does: a BIGINT of
1234567890123456 and a sum of integers (HUGEINT) print whole, a DOUBLE of 1e15 prints
`1e+15`. A gateway of an earlier release sends no types; then a whole number below 1e15
prints as an integer, and a larger one as a float.

## The query service

`ahto query-service` serves the same SQL over [Arrow Flight SQL](https://arrow.apache.org/docs/format/FlightSql.html),
so a Flight SQL client (the ADBC drivers, JDBC, the Arrow clients of Go, Python and Rust)
reads the lake over the network. It is the DuckDB service of the lighter build planned in
atlas/prd/0011 (item 4); the full `ahto` binary has it today.

```sh
export AHTO_QUERY_SERVICE_TOKEN=$(openssl rand -hex 32)
ahto query-service                      # 127.0.0.1:8815, the lake of lake.dir
```

A client sends `authorization: Bearer <token>` and runs one `SELECT` or `WITH`
statement. It is the engine of `ahto query` and of the gateway's `RunQuery`: the statement
must be read-only, the engine is locked down, email addresses are hidden, and the answer is
cut at `--rows` (1000 by default, 100000 at most) and ends after 10 seconds. It is one SQL
path, not a second one. At most `lake.limits.query_running` statements run at once; the
next one is refused with `RESOURCE_EXHAUSTED`. The service reads the lake and never
writes it, so it can run beside a crawl or a gateway on the same lake; a new manifest is
picked up within a second, as the gateway does.

A generic Flight SQL tool can browse the lake. The service answers `GetCatalogs` (one catalog,
`ahto`), `GetDbSchemas` (one schema, `main`), `GetTableTypes` (`TABLE`) and `GetTables`: a
table for each table of the lake and each derived table of the engine, the list
`source_get_schema` shows. `GetTables` takes the catalog, schema and table name patterns (SQL
`LIKE`, `%` and `_`) and the table types, and with `include_schema` gives the Arrow schema
of each table. These calls hold no statement and no query slot, except `include_schema`,
which plans `SELECT *` of each table in a query worker and takes one slot while it does. `SqlInfo` reports the server name, version and read-only flag; the key calls answer an empty
set, as the lake declares no keys. The XDBC type list names the DuckDB types of the lake
(VARCHAR, BLOB, BIGINT, INTEGER, SMALLINT, BOOLEAN, DOUBLE, TIMESTAMP) and filters by `data_type`.

| Option | What it does |
|---|---|
| `--listen` (`AHTO_QUERY_SERVICE_LISTEN`) | address to bind, `127.0.0.1:8815` by default |
| `--token-file`, `AHTO_QUERY_SERVICE_TOKEN` | the bearer token. Any address that is not loopback is refused without one |
| `--tls-cert`, `--tls-key` | PEM files; the listener is then TLS. Without them it is plain gRPC: reach it inside a private network or put a TLS proxy in front |
| `--rows` | rows one query returns at most |
| `--check` | ask a running service on `--listen` whether it is up (the container health check) |

The gRPC health service answers without the token. Errors use the gateway's gRPC codes
(a refused statement is `INVALID_ARGUMENT`, a missing table `NOT_FOUND`, a wrong token
`UNAUTHENTICATED`).

Each statement runs in a worker process of the same binary, as the gateway's client SQL
does (`src/source/isolate.go`): an operating-system cap on CPU time and, on Linux, memory,
DuckDB's `memory_limit` from `lake.limits.query_memory` (cut with `stage_memory` to half of the host's memory when they are over) shared by the worker slots, and the
statement's timeout. A statement past a cap ends its own worker alone: the answer is
`DEADLINE_EXCEEDED` ("ran past its timeout") or `RESOURCE_EXHAUSTED` (the memory cap), and the
next statement is answered. The workers share `lake.limits.query_wait` for a free slot with
the gateway's. A worker stays warm between statements with the lake open (a one-row
statement takes a few milliseconds), reopens the lake when a new crawl publishes, and is
replaced when it hits a cap, crashes, has answered 256 statements or waits five minutes (see
study 0052). Each statement checks the lake's current manifest (two small files per lake),
not the gateway's cached position, so a statement right after a crawl reads the new rows.
A warm worker that dies before it sends its first frame is replaced and the statement runs
once more on a new process; one that dies after its first frame returns the error.
Still give the container a memory limit and a token.

A statement planned and never fetched is kept for a minute and holds one query slot. One
client address may leave at most one slot fewer than the service has (3 of 4) parked; the
next plan from it is refused with `RESOURCE_EXHAUSTED`, and other addresses still get a
slot. A token on a non-loopback listener with no TLS is sent in clear text; the service
logs a warning at startup. An unexpected engine error reaches a client as a fixed message,
with the cause in the service log.

### The image

`deploy/docker/Dockerfile.query-service` builds the image on top of the ahto image, with the
same binary and the same non-root user, for amd64 and arm64 wherever the base is:

```sh
mise run docker:build-query-service
docker run --rm -p 127.0.0.1:8815:8815 -v ahto-data:/data:ro \
  -e AHTO_QUERY_SERVICE_TOKEN=... ahto-query-service:dev
```

It listens on every address of the container, so it needs the token. The Helm chart has an
optional second Deployment for it (`queryService.enabled`, with a token Secret); see
`deploy/helm/ahto/README.md`.
