# The MCP server

ahto's MCP server lets a coding agent ask your git repositories questions instead of running `git log` and `grep` over and over. The agent calls a tool such as `source_get_blame` or `explain_symbol`, and ahto answers from the [lake](lake.md), where every repository is already read and parsed.

It is part of the [gateway](gateway.md): `ahto serve` starts it with everything else, on the same port.

## How it works

```mermaid
sequenceDiagram
    participant A as Coding agent
    participant G as Gateway
    participant L as Lake
    A->>G: MCP tool call
    G->>L: read the lake
    L-->>G: rows
    G-->>A: the answer
```

- **The gateway** listens on `127.0.0.1:8080` and speaks MCP at `/mcp`. Each rpc of each backend is one tool, named `<backend>_<method>`. A few built-in functions are tools of their own (`explain_symbol`, `impact` and more).
- **The lake** (commits, files, symbols, calls and authors) is where the answers come from. `ahto crawl` (or `source_add_repository`) puts a repository in it; the tools read from it and never touch the working copy.
- **The tools** group by their first word: `source`, `function`, `security`, `task`, `artifact`, `debug`, `agent`, `settings`, `deps`, `base`, `p2p` and `decide`.
- **The default list is short.** A bare `/mcp` lists 16 core tools plus `describe_tools`, so a session starts small. `describe_tools` gives any other tool in full. See [Choose a list](#choose-a-list).

## Connect an agent

Start the gateway, then register it once:

```sh
ahto serve     # the gateway: http://127.0.0.1:8080
ahto setup     # register it as "ahto" with every coding agent it finds, and install the skill
```

`ahto setup` finds Claude Code, Codex, Grok Build, Gemini CLI, Antigravity, Cursor and VS Code, registers the server with each one, with its write token, and installs the `ahto-mcp` skill, which tells the agent which tool to call when. It leaves what is already there alone. `ahto setup --dry-run` says what it would do. Run it again after an upgrade.

The endpoint is `http://127.0.0.1:8080/mcp` (streamable HTTP). Check that the gateway is up with `curl -s 127.0.0.1:8080/healthz`.

To see the tools without an agent, run `ahto mcp-tools`, which prints the tool table as JSON and serves nothing.

| Agent | Found by | MCP server | Skill |
|---|---|---|---|
| Claude Code | `claude` on PATH | `claude mcp add --scope user` | `~/.claude/skills/ahto-mcp` |
| Codex | `codex` on PATH | `[mcp_servers.ahto]` in `~/.codex/config.toml` | `~/.agents/skills/ahto-mcp` |
| Grok Build | `grok` on PATH | `grok mcp add` | `~/.grok/skills/ahto-mcp` |
| Gemini CLI | `gemini` on PATH | `gemini mcp add --scope user` | `~/.agents/skills/ahto-mcp` |
| Cursor | `~/.cursor` | `mcpServers.ahto` in `~/.cursor/mcp.json` | `~/.cursor/skills/ahto-mcp` |
| VS Code | `code` on PATH | `code --add-mcp` | `~/.agents/skills/ahto-mcp` |

[More about `ahto setup`](#more-about-ahto-setup) has its flags, and what to do when the gateway has [sign-in on](#when-the-gateway-has-sign-in-on).

Other clients take the URL and the `Ahto-Write` header in their own syntax: see [Register by hand](#register-by-hand), or run `ahto serve --stdio` for a client that starts the server itself ([stdio](#transports)).

## The tools

A tool's name starts with its group.

| Group | What it does | Example arguments |
|---|---|---|
| `source` | Reads the lake: repositories, history, blame, files, search, commits, authors and SQL over every table. Also adds and syncs repositories. | `source_list_history` with `{"repo": "<id>", "path": "src/main.go", "limit": 10}` |
| `function` | Calls built-in and added functions: `explain_symbol`, `impact`, `relevant_tests`, `explain_change`, `hot_files`, `symbol_history`, `similar_code` and more. | `explain_symbol` with `{"repository": "<id>", "name": "Server.Close"}` |
| `security` | Advisories, dependency findings and a safety status per repository and commit (the API's `grade` field carries it). | `security_get_posture` with `{"repo": "<id>"}` |
| `task` | A task tree kept in the lake: add, move, link, plan and export tasks. | `task_list_tasks` with `{"folder": "<your working folder>"}` |
| `artifact` | Pictures, images, code and sites with their versions and comments, on the same signed log as tasks: create, version, comment, resolve, retitle, remove and read. See [artifacts](artifacts.md). | `artifact_list_artifacts` with `{"project": "<task id>"}` |
| `agent` | Runs and lists the agents that ahto can start. Off by default; see [agents](agents.md). | `agent_list_agents` with `{}` |
| `debug` | Crashes, traces, logs and probes of the debugger. See [the debugger](debugger.md). | `debug_list_crashes` with `{}` |
| `settings` | Lists and changes the gateway's settings. | `settings_list_settings` with `{}` |
| `deps` | The dependency updates ahto would propose. | `deps_list_outdated` with `{"repo": "<id>"}` |
| `base` | The gateway itself: version, services, update check, status. | `base_get_info` with `{}` |
| `p2p` | Networks of your own machines. See [networking](networking.md). | `p2p_list_networks` with `{}` |
| `decide` | Answers a set of questions about a state in one call. | `decide_decide` with `{"questions": {...}}` |
| `monitor` | HTTP, TCP and gRPC health checks the gateway runs on a timer, with their up and down history. | `monitor_list_monitors` with `{}` |

Every call goes to the server as `tools/call` with the tool's `name` and its `arguments`. Pass the repository id that `source_list_repositories` gives. The `source_*` and `security_*` tools take it as `repo`; the built-ins take `repository`; either name works for any tool.

## The core tools

These 16 are what a bare `/mcp` lists. Agents answering questions about code and history call these and almost nothing else.

| Tool | What it does |
|---|---|
| `source_list_repositories` | The repositories in the lake, with their ids. Call this first. |
| `source_run_query` | One read-only SQL `SELECT` over the lake's tables (`source_get_schema` lists them). |
| `source_list_history` | Commits that changed a file or a folder. |
| `source_list_authors` | Who changed a file or a folder. |
| `source_get_blame` | Which commit last changed each line of a file. |
| `source_get_file` | One file at a commit, or a line range, or the lines that match a pattern. |
| `source_get_file_summary` | A file's symbols, owners and co-changes, without its text. |
| `source_get_commit` | One commit: message, author and the files it changed. |
| `source_find_files` | Files whose path holds a text. |
| `source_search` | Files, symbols, commits, people and lines of code that hold every word of a text; `a\|b` is either, `path` narrows to a file or folder. |
| `function_call` | Calls a function by name: a built-in or one you added. |
| `explain_symbol` | Up to 8 symbols at once: definition, callers, callees, tests; code, commits and owners by `section`. |
| `explain_change` | Why the code is as it is: what a diff or paths change, with commits and owners. |
| `impact` | What a diff, paths or a symbol reach: callers, dependents and tests. With `signatures=yes` each changed symbol carries its `signature` (cut at 300 bytes) and `exported` flag; by default both are empty, which keeps the call fast. |
| `relevant_tests` | The tests to run for a change, with the command for each. |
| `hot_files` | The most changed files over the last N commits or a time range. |

## Cut answers

Every tool takes `max_bytes` (49152 by default). An answer that does not fit says `_truncated`, with `next_skip`. Call the tool again with `skip` set to `next_skip` to read the next part. A file read that is cut says `next_start_line` instead.

```json
{"name": "source_list_history", "arguments": {"repo": "<id>", "path": "src", "skip": 40}}
```

A client that ignores `_truncated` reads a short list as a whole one, so read it. The details, for lists beside the cut one, are in [How answers are cut](#how-answers-are-cut).

## Public mode

A gateway other people reach runs with `public: true` (see [configuration](configuration.md#public-mode)). In that mode:

- calls that write or reach outside are refused or left out of the tool list;
- the debugger's rpcs (`debug_*`) are denied, the agent service refuses, and settings cannot be saved;
- a client's SQL runs with a time limit and a cap on queries at once, and an error says only its kind;
- email addresses are hidden from query answers (they are hidden in every mode).

`GetInfo` (`base_get_info`) says `public`. A gateway with remote callers allowed (`protocol.allow_remote`) denies the debugger the same way.

## Reference

The rest of this page is the detail: how a tool is made, the lists a client can ask for, the transports, the write token, and signing in.

### How a tool is made

Each rpc is one tool. Its description is the comment of the rpc in the proto file, and its
input schema is built from the request message. A server stream is collected into one
answer, up to the limits in `protocol.streams` or `protocol.mcp`.

An MCP answer leaves out every field that holds nothing (`null`, an empty string, an empty
list or an empty object), for every service. A `0` and a `false` stay, so a count of 0 still
reads 0. A missing string or list is empty. REST, gRPC and the CLI keep every field.

A tool's hints (read only, destructive, idempotent) follow from the rpc: one served by
`GET` or marked `NO_SIDE_EFFECTS` reads, one marked `IDEMPOTENT` is idempotent, and a write
destroys unless its name starts with `Add` or `Sync`. An rpc can set them itself with the
option `(ahto.base.v1.tool)` from `proto/ahto/base/v1/options.proto`, as the task service
does for `UpdateTask` (a write that destroys nothing) and `Import` (idempotent).

### The default list

By default `/mcp` and stdio list the 16 [core tools](#the-core-tools), each with its title, the first sentence of its description and the names and types of its fields, and `describe_tools`. The five built-ins `explain_symbol`, `explain_change`, `impact`, `relevant_tests` and `hot_files` are tools of their own: read-only tools that take `repository`, `commit`, `name`, `path`, `paths`, `diff`, `section`, `last`, `since`, `until` and `limit` as top-level arguments and call the same built-in as `function_call` with that name. A call of a built-in needs no write token on a loopback gateway that has one; a call of a function you added with `function add` still does.
The full list of every tool is about 60 KB, which every session would read before its first call. `describe_tools` with `names` gives those tools in full (schema and description), and with no names it answers the name of every tool the gateway serves. Every tool that `protocol.mcp.allow` and `deny` keep answers when it is called by name on every list, listed or not, and a tool `deny` drops is unknown everywhere. A client that offers the model only the tools the list shows (Claude Code is one) cannot call a tool the list leaves out, whatever `describe_tools` says of it: for that client an unlisted tool does not exist. List the group you need with `/mcp?tools=core+task` (see [Choose a list](#choose-a-list)).

### Choose a list

`/mcp?tools=all` lists every tool, `/mcp?tools=full` every tool in full and
`/mcp?tools=brief` every tool briefly. `protocol.mcp.default_tools: all` makes the bare
`/mcp` and stdio list every tool, as before the core default; `core` (or unset) keeps the
core list. `protocol.mcp.brief: false` makes every list full unless it says `brief`.
`/mcp?tools=core` names the core list explicitly. It combines with `schema` (the brief
list's output schemas) and with groups, which narrow it: `?tools=core,source` lists the core
tools of the `source` group.

A plus adds: `/mcp?tools=core+task` lists the core tools, `describe_tools` and every tool of
the `task` group on one connection, so one `ahto` entry in Claude Code reaches `source_search`
and `task_set_state`. Several groups are `core+task+debug`. A comma still narrows, as above, so
`core,task` is the core tools that are in the `task` group, which is none: a list of one tool.
Write the plus as `+` or `%2B`; `core+`, `+task`, `core++task` and a keyword after a plus
(`core+full`) are refused with 400. Without `core` a plus is a comma, so `source+task` is
`source,task`. `protocol.mcp.default_tools` takes the same value (`core+task`), which is how
the stdio server (`ahto mcp`) lists a group, since stdio has no query. `ahto setup --tools
core+task` writes the address with `?tools=core+task` for each agent, and `ahto mcp-proxy
--url 'http://127.0.0.1:8080/mcp?tools=core+task'` forwards it as written.

`/mcp?repo=<repository>` scopes a client to one repository: on `tools/call`, a tool whose
input has a `repo` or `repository` argument gets the scope when the call leaves that
argument out or empty. The scope is a repository id or a name as `source_list_repositories`
gives it (`owner/name`); an argument the call gives wins over it. It names one repository,
so a comma is refused with 400, as is a value longer than 200 bytes. It combines with
`tools`, `/mcp?tools=core&repo=golang/go`, and each scope is its own list in the 64 the
gateway keeps. A repository the lake does not have answers `not_found` on the call, as the
same argument would.

`/mcp?repo=<repository>&pin=1` makes the scope a limit, not a default: the connection is a
read-only window on that one repository, for a caller the gateway cannot scope by a grant,
such as an agent in a sandbox on a gateway with identity off. What the pin covers:

- **Tools:** a call that names another repository is refused with `invalid_argument`. The
  name, id and identity key of one repository are the same repository, so a view pinned by
  name accepts the id and the reverse; the call reaches the tool with the repository as the
  view wrote it. A call naming `repositories` (several) is refused.
- **Tools that read across the lake** (no repository argument: `source_list_repositories`,
  `source_run_query`, `source_get_schema`, `task_*`) are refused.
- **Writes** (`source_remove_repository`, `source_sync_repository`,
  `source_set_sync_schedule`, `source_add_repository`) are refused: a pinned connection only
  reads.
- **Functions:** `function_call` is refused, because a wasm function may query the whole lake;
  the direct built-ins (`explain_symbol`, `explain_change`, `impact`, `relevant_tests`,
  `hot_files`) work on the pinned repository.
- **Resources:** `ahto://{repo}/{commit}/{path}` serves only the pinned repository (another
  answers not found); `ahto://schema` is not offered.

`describe_tools` still works. `pin=1` without `repo` is refused with 400, as is any `pin`
value but `1`, `true`, `0` or `false`.

A dispatched run in a sandbox reaches this pinned view only when the run asks
(`ahto agent run --on <peer> --mcp`) and the peer allows (`agents.claude.sandbox_mcp: true`;
see [agents.md](agents.md)). Off by default; a run that asks of a peer that does not allow is refused.

A tool's name starts with its group.

| Group | What it does | Example arguments |
|---|---|---|
| `source` | Reads the lake: repositories, history, blame, files, search, commits, authors and SQL over every table. Also adds and syncs repositories. | `source_list_history` with `{"repo": "<id>", "path": "src/main.go", "limit": 10}` |
| `function` | Calls built-in and added functions: `explain_symbol`, `impact`, `relevant_tests`, `explain_change`, `hot_files`, `symbol_history`, `similar_code` and more. | `explain_symbol` with `{"repository": "<id>", "name": "Server.Close"}` |
| `security` | Advisories, dependency findings and a safety status per repository and commit (the API's `grade` field carries it). | `security_get_posture` with `{"repo": "<id>"}` |
| `task` | A task tree kept in the lake: add, move, link, plan and export tasks. | `task_list_tasks` with `{"folder": "<your working folder>"}` |
| `artifact` | Pictures, images, code and sites with their versions and comments, on the same signed log as tasks: create, version, comment, resolve, retitle, remove and read. See [artifacts](artifacts.md). | `artifact_list_artifacts` with `{"project": "<task id>"}` |
| `agent` | Runs and lists the agents that ahto can start. Off by default; see [agents](agents.md). | `agent_list_agents` with `{}` |
| `debug` | Crashes, traces, logs and probes of the debugger. See [the debugger](debugger.md). | `debug_list_crashes` with `{}` |
| `settings` | Lists and changes the gateway's settings. | `settings_list_settings` with `{}` |
| `deps` | The dependency updates ahto would propose. | `deps_list_outdated` with `{"repo": "<id>"}` |
| `base` | The gateway itself: version, services, update check, status. | `base_get_info` with `{}` |
| `p2p` | Networks of your own machines. See [networking](networking.md). | `p2p_list_networks` with `{}` |
| `decide` | Answers a set of questions about a state in one call. | `decide_decide` with `{"questions": {...}}` |

Every call goes to the server as `tools/call` with the tool's `name` and its `arguments`. Pass the repository id that `source_list_repositories` gives. The `source_*` and `security_*` tools take it as `repo`; the built-ins take `repository`; either name works for any tool.

## The core tools

These 16 are what a bare `/mcp` lists. Agents answering questions about code and history call these and almost nothing else.

| Tool | What it does |
|---|---|
| `source_list_repositories` | The repositories in the lake, with their ids. Call this first. |
| `source_run_query` | One read-only SQL `SELECT` over the lake's tables (`source_get_schema` lists them). |
| `source_list_history` | Commits that changed a file or a folder. |
| `source_list_authors` | Who changed a file or a folder. |
| `source_get_blame` | Which commit last changed each line of a file. |
| `source_get_file` | One file at a commit, or a line range, or the lines that match a pattern. |
| `source_get_file_summary` | A file's symbols, owners and co-changes, without its text. |
| `source_get_commit` | One commit: message, author and the files it changed. |
| `source_find_files` | Files whose path holds a text. |
| `source_search` | Files, symbols, commits, people and lines of code that hold every word of a text; `a\|b` is either, `path` narrows to a file or folder. |
| `function_call` | Calls a function by name: a built-in or one you added. |
| `explain_symbol` | Up to 8 symbols at once: definition, callers, callees, tests; code, commits and owners by `section`. |
| `explain_change` | Why the code is as it is: what a diff or paths change, with commits and owners. |
| `impact` | What a diff, paths or a symbol reach: callers, dependents and tests. With `signatures=yes` each changed symbol carries its `signature` (cut at 300 bytes) and `exported` flag; by default both are empty, which keeps the call fast. |
| `relevant_tests` | The tests to run for a change, with the command for each. |
| `hot_files` | The most changed files over the last N commits or a time range. |

## Cut answers

Every tool takes `max_bytes` (49152 by default). An answer that does not fit says `_truncated`, with `next_skip`. Call the tool again with `skip` set to `next_skip` to read the next part. A file read that is cut says `next_start_line` instead.

```json
{"name": "source_list_history", "arguments": {"repo": "<id>", "path": "src", "skip": 40}}
```

A client that ignores `_truncated` reads a short list as a whole one, so read it. The details, for lists beside the cut one, are in [How answers are cut](#how-answers-are-cut).

## Public mode

A gateway other people reach runs with `public: true` (see [configuration](configuration.md#public-mode)). In that mode:

- calls that write or reach outside are refused or left out of the tool list;
- the debugger's rpcs (`debug_*`) are denied, the agent service refuses, and settings cannot be saved;
- a client's SQL runs with a time limit and a cap on queries at once, and an error says only its kind;
- email addresses are hidden from query answers (they are hidden in every mode).

`GetInfo` (`base_get_info`) says `public`. A gateway with remote callers allowed (`protocol.allow_remote`) denies the debugger the same way.

## Reference

The rest of this page is the detail: how a tool is made, the lists a client can ask for, the transports, the write token, and signing in.

### How a tool is made

Each rpc is one tool. Its description is the comment of the rpc in the proto file, and its
input schema is built from the request message. A server stream is collected into one
answer, up to the limits in `protocol.streams` or `protocol.mcp`.

An MCP answer leaves out every field that holds nothing (`null`, an empty string, an empty
list or an empty object), for every service. A `0` and a `false` stay, so a count of 0 still
reads 0. A missing string or list is empty. REST, gRPC and the CLI keep every field.

A tool's hints (read only, destructive, idempotent) follow from the rpc: one served by
`GET` or marked `NO_SIDE_EFFECTS` reads, one marked `IDEMPOTENT` is idempotent, and a write
destroys unless its name starts with `Add` or `Sync`. An rpc can set them itself with the
option `(ahto.base.v1.tool)` from `proto/ahto/base/v1/options.proto`, as the task service
does for `UpdateTask` (a write that destroys nothing) and `Import` (idempotent).

### The default list

By default `/mcp` and stdio list the 16 [core tools](#the-core-tools), each with its title, the first sentence of its description and the names and types of its fields, and `describe_tools`. The five built-ins `explain_symbol`, `explain_change`, `impact`, `relevant_tests` and `hot_files` are tools of their own: read-only tools that take `repository`, `commit`, `name`, `path`, `paths`, `diff`, `section`, `last`, `since`, `until` and `limit` as top-level arguments and call the same built-in as `function_call` with that name. A call of a built-in needs no write token on a loopback gateway that has one; a call of a function you added with `function add` still does.
The full list of every tool is about 60 KB, which every session would read before its first call. `describe_tools` with `names` gives those tools in full (schema and description), and with no names it answers the name of every tool the gateway serves. Every tool that `protocol.mcp.allow` and `deny` keep answers when it is called by name on every list, listed or not, and a tool `deny` drops is unknown everywhere. A client that offers the model only the tools the list shows (Claude Code is one) cannot call a tool the list leaves out, whatever `describe_tools` says of it: for that client an unlisted tool does not exist. List the group you need with `/mcp?tools=core+task` (see [Choose a list](#choose-a-list)).

### Choose a list

`/mcp?tools=all` lists every tool, `/mcp?tools=full` every tool in full and
`/mcp?tools=brief` every tool briefly. `protocol.mcp.default_tools: all` makes the bare
`/mcp` and stdio list every tool, as before the core default; `core` (or unset) keeps the
core list. `protocol.mcp.brief: false` makes every list full unless it says `brief`.
`/mcp?tools=core` names the core list explicitly. It combines with `schema` (the brief
list's output schemas) and with groups, which narrow it: `?tools=core,source` lists the core
tools of the `source` group.

A plus adds: `/mcp?tools=core+task` lists the core tools, `describe_tools` and every tool of
the `task` group on one connection, so one `ahto` entry in Claude Code reaches `source_search`
and `task_set_state`. Several groups are `core+task+debug`. A comma still narrows, as above, so
`core,task` is the core tools that are in the `task` group, which is none: a list of one tool.
Write the plus as `+` or `%2B`; `core+`, `+task`, `core++task` and a keyword after a plus
(`core+full`) are refused with 400. Without `core` a plus is a comma, so `source+task` is
`source,task`. `protocol.mcp.default_tools` takes the same value (`core+task`), which is how
the stdio server (`ahto mcp`) lists a group, since stdio has no query. `ahto setup --tools
core+task` writes the address with `?tools=core+task` for each agent, and `ahto mcp-proxy
--url 'http://127.0.0.1:8080/mcp?tools=core+task'` forwards it as written.

`/mcp?repo=<repository>` scopes a client to one repository: on `tools/call`, a tool whose
input has a `repo` or `repository` argument gets the scope when the call leaves that
argument out or empty. The scope is a repository id or a name as `source_list_repositories`
gives it (`owner/name`); an argument the call gives wins over it. It names one repository,
so a comma is refused with 400, as is a value longer than 200 bytes. It combines with
`tools`, `/mcp?tools=core&repo=golang/go`, and each scope is its own list in the 64 the
gateway keeps. A repository the lake does not have answers `not_found` on the call, as the
same argument would.

A tool's name starts with its group, the part before the first `_`: `source`, `function`,
`security`, `task`, `debug`, `agent`, `base`, `settings`, `deps`. A client that needs only
some groups names them in the same parameter, `/mcp?tools=source,function` (or
`/mcp?tools=full,source`), and lists only those tools, so its model reads a shorter list.
The resources follow the `source` tools. A group no tool has lists nothing, and a word that
is not `all`, `brief`, `full`, `core`, `schema` or a group name (lower case letters and
digits) is refused with 400. The gateway keeps one MCP server per list asked for, up to 64,
and updates each when a backend loads.

### Resources

Two resources let a client attach context by URI. `ahto://schema` is the schema of every
lake table (what `source_get_schema` answers), and the template
`ahto://{repo}/{commit}/{+path}` is the text of one file: `repo` is the repository id,
`commit` an id, branch or tag, or `HEAD` or `-` for the default branch head. Each is read
through its tool, so it is listed only while `protocol.mcp` lists that tool. A file over
`source_get_file`'s caps answers its first part, and `_meta` says `truncated` and
`next_start_line` for `source_get_file` to read on; a binary file has no text and `_meta`
says `binary` and `raw_url`. `source_get_file` with `match` (a regular expression) answers
only the lines that match, numbered as `grep -n` prints them, and like a read of a range it
answers no owners or co-changes.

### How answers are cut

Tool answers are JSON text; in the full list (`?tools=full`) and in the brief list of `?tools=schema` every tool also has an `outputSchema`
and sends the answer as `structuredContent` beside the text; the brief default sends text only (its schemas would take it from 64.7 KB to 180 KB and double every answer), and `describe_tools` gives any tool's schema.
Each answer fits `max_bytes` or says `_truncated`, and the input schema and description say the fields.
`function_call` and `function_test` answer their rows as `source_run_query` does, `columns`
and then `rows` as lists of values, where REST and gRPC keep the column layout of `Batch`;
an integer is a JSON number up to 2^53 and a string beyond, and a null is null. Their
`run` keeps the id, and the status when it failed; `function_get_run` gives the whole run.
A cut answer drops whole rows and says how many in `_truncated`.
The cap finds the largest list at the top of an answer or one object down, so `task_export`
(`export.ops`) is cut like the rest and `_truncated.field` says `export.ops`. Read on with `skip`
set to `next_skip`, as for every tool. One item larger than the cap is still returned, alone, so
`next_skip` always moves on; that answer is over the cap. When the other lists of an answer
(the facets of `function_list`, or a list beside the cut one in the same object) would take more
than half the cap, they are cut from their end too, largest first. `_truncated.also` names each
with its total and how many came back, and `hint` says what that means. Those lists have no
`skip`: they come with the first page only, and a page after it leaves a cut list out instead of
repeating the same prefix. The rest of a cut list cannot be paged, and narrower filters show a
different, smaller set (the facets are computed again), not the remainder. `_truncated.also` is
the only sign that a side list was cut: a client that ignores `_truncated` sees an empty list
(`[]`) on a later page. A list that stays whole is kept on every page, and the `columns` of a
`rows` answer are never cut.

### Prompts

The server's `instructions` say which tool to call when: `source_list_repositories` first, since
the other tools take its repository id; `source_run_query` after `source_get_schema` for counts
and rankings; `function_call` with `explain_symbol` for one symbol; `source_get_file` with lines
to read code. Three prompts start common tasks, and most clients show them as slash commands:

| Prompt | Arguments | What it asks the agent to do |
|---|---|---|
| `ahto_start` | none | list the repositories, with the order of calls above |
| `ahto_explain` | `symbol` (required), `repo` | explain a symbol: `explain_symbol` with every section and the code |
| `ahto_review` | `commit` (default the head), `repo` | review a commit: `source_get_commit`, the `impact` function, `source_get_review` |

### Transports

There is one MCP server with one tool table, reachable three ways:

| Transport | How | For |
|---|---|---|
| Streamable HTTP | `/mcp` on the gateway's port | most clients; each request stands alone |
| HTTP with server-sent events | `GET /sse` opens the stream, which names the URL to POST to | clients that only speak the older (2024-11-05) transport |
| stdio | `ahto serve --stdio` | clients that start the server themselves |

The two HTTP transports pass the same local-only check as every other surface, and either
can be turned off or moved under `protocol.surfaces`.

### The write token

On 127.0.0.1 with no sign-in, a tool that writes (`function_call`, `task_add_task` and the
like) also needs the gateway's write token in the `Ahto-Write` header, so a web page in your
browser cannot write to ahto behind your back. The same goes for a write over REST, JSON-RPC,
GraphQL, WebSocket and MQTT (a call over MQTT carries the caller of the WebSocket upgrade
request, so send the header when you connect). Reads need nothing. `ahto write-token` prints
the token: it mints it on first use and keeps it beside the lake. `ahto setup` registers
the header for every agent it finds, and the by-hand form for Claude Code is in
[Register by hand](#register-by-hand). A write without the
token is refused with a message that says the same. A session that stays open (stdio or
SSE) is told with `notifications/tools/list_changed` when a backend that was down comes up
and its tools appear.

### stdio

With `--stdio`, ahto reads one JSON-RPC message per line from stdin and writes its answers
to stdout, and nothing else; logs go to stderr. It binds no port and does not start the
peer-to-peer node. The client is the process that started it, so it has the rights of a
loopback client even when `protocol.allow_remote` is set. It exits when stdin closes. A
client config that starts it:

```json
{
  "mcpServers": {
    "ahto": {
      "command": "ahto",
      "args": ["serve", "--stdio"]
    }
  }
}
```

Add `"--config", "/path/to/ahto.yaml"` before `"serve"` to use a config file other than the
default one.

### Agents in this repository

An agent opened in this repository knows ahto and reaches the gateway with nothing set up on
the machine. The files are committed:

| File | Read by | What it holds |
|---|---|---|
| `AGENTS.md` | Codex, Cursor, Copilot, Gemini, Zed, opencode, Amp, Junie and most others | what ahto is, which tool when, how to test and commit |
| `CLAUDE.md` | Claude Code | `@AGENTS.md`, so both read one text |
| `.mcp.json` | Claude Code, VS Code Copilot, Grok | the server `ahto` at `${AHTO_MCP_URL:-http://127.0.0.1:8080/mcp}` |
| `.claude/settings.json` | Claude Code | turns `ahto` on and allows its read-only tools with no prompt |
| `skills/ahto-mcp/` | the `ahto` binary | the skill: the order of calls, cut answers, what not to call; embedded, served and installed from here |
| `.claude/skills/ahto-mcp` | Claude Code, Cline, opencode, Amp, Goose | a link to `skills/ahto-mcp` |
| `.agents/skills/ahto-mcp` | Codex, Gemini, Cursor, VS Code, Zed, Amp, Goose | a link to `skills/ahto-mcp` |

Claude Code asks once whether to trust the folder; after that the server and the read-only
tools work. The tools that change state (adding, removing or syncing a repository, adding a
function, changing settings, running an agent) still ask each time. Set `AHTO_MCP_URL` when
the gateway runs on another port. Personal settings go in `.claude/settings.local.json`,
which git ignores, as it ignores every other file in `.claude/`.

### More about ahto setup

Outside this repository an agent needs the server registered and the skill installed once.
`ahto setup` does both for every agent it finds on the machine, and leaves alone what is
already there. The table above says where each goes.

```sh
ahto setup --dry-run              # say what it would do; change nothing, sign in nowhere
ahto setup                        # every agent found
ahto setup --agent cursor         # one agent; repeat the flag for more
ahto setup --mcp-url http://127.0.0.1:9090/mcp
ahto setup --tools core+task      # one entry lists the core tools and the task group (?tools=core+task)
ahto setup --tap                  # also send Claude Code's and Codex's model calls through the agent tap
ahto setup --identity on --helper-prefix "docker exec ahto"   # identity on, gateway in a container
ahto setup --skills=false         # register the server, copy no skill
ahto setup --remove               # take back what setup wrote; --agent and --dry-run work here too
ahto setup --remove --skills=false   # only the server; the skills and the tap's addresses stay
```

`--remove` takes out the `ahto` server of each agent, the tap's addresses and the skill files, and
leaves everything else in those files. With `--skills=false` it takes out the servers only: the skills and the tap's addresses stay. A config file that setup itself made stays, empty. Setup keeps the hashes of what it writes in
`~/.config/ahto/setup.json` (no token, no text), so an entry or a skill file that was changed since is
left, and the output names it. A version up to 0.2.18 kept no such record: what it wrote is taken out
when an entry has exactly the form setup writes and a skill file is one of those releases'. With
`--agent`, a skill folder that another agent with an `ahto` server reads stays. A key that setup had
admitted for the agents stays too; an admin takes its credential back ([identity](identity.md)).

`--tools` writes `?tools=` on the address (`ahto setup --tools core+task`), so an agent that
calls only listed tools, Claude Code among them, reaches the task tools through the one `ahto`
entry; see [Choose a list](#choose-a-list). An `ahto` entry already at the same gateway, with
no `?tools=` or another, is updated in place (Claude Code's removed and added again in its
scope, a Codex, Grok, Cursor, Gemini CLI or VS Code `mcp-proxy` entry rewritten, an `http`
entry replaced by the proxy), never added a second time; one at another gateway is left.
Run without `--tools`, setup leaves an entry's list as it is.

Each server gets the `Ahto-Write` header with the write token; the token is never printed,
and the files that hold it are written 0600. An agent that already has a server named `ahto`
keeps it as it is, except Claude Code's: that one is replaced, in its own scope, when it points
at `--mcp-url` and lacks working auth (see below). A skill folder
that is a link (to a checkout, say) is left as it is. `scripts/get.sh --setup` runs
`ahto setup` after the install, and `--claude` runs it for Claude Code only. Run `ahto setup`
again after an upgrade to bring the skill up to date. Without `--mcp-url` the address is
`protocol.listen`, `http://127.0.0.1:8080/mcp` by default.

`--tap` also points Claude Code and Codex at the [agent tap](debugger.md#agent-traffic) in their
user config, so every run of them shows in it while `ahto serve` runs; `--tap=false` takes
that out again. See the agent tap for what it writes and what it leaves alone.

#### When the gateway has sign-in on

With identity on (`authority.member: true`, see [identity](identity.md)) every call needs a
session, and the write token is ignored, so a fixed header is not enough. `ahto setup`
asks the gateway at `--mcp-url` whether it wants a sign-in (`--identity auto`, or say `on` or
`off`). With identity on, Claude Code gets a `headersHelper`: the command
`ahto mcp-headers`, which Claude Code runs on each connection. It signs in with this node's
key and prints `{"ahto-session": "..."}`; it keeps the session in `mcp-session` beside the
write token (0600) and reuses it while the gateway still holds it. Claude Code runs a
`headersHelper` only in a workspace where you accepted the trust dialog once. Codex, Cursor,
VS Code, Gemini CLI and Grok Build cannot run a command for their headers, so they get
`ahto mcp-proxy` instead: an MCP server on stdio that forwards every message to the gateway's
`/mcp` with the same headers (Codex and Grok in `config.toml`, Cursor and Gemini in their JSON,
VS Code through `code --add-mcp`). An old plain HTTP entry at the gateway is replaced by it;
one that points elsewhere is left alone.

`ahto mcp-proxy` stays connected through a gateway restart, so an agent tab or an app that runs
it as its MCP command does not have to be restarted. When the gateway refuses its session (401,
403, 404, or the unauthenticated tool result) it signs in again and repeats the call once; when
that sign-in fails, the session it has stays in use for the next call. When
the gateway does not answer, a call waits up to 20 seconds with a growing pause, then gets one
error that says what is down, since when and that the proxy keeps trying (a tool call that may
already have reached the gateway is not repeated). Started while the gateway is down, it
answers `initialize` itself, answers `tools/list` from the last list it saw (kept in the data
folder, without any header) and sends `notifications/tools/list_changed` when the tools differ
once the gateway is back. Flags: `--url` (keeps `?tools=`), `--headers-helper '<cmd>'` (a
command that prints the headers as JSON, run at start and on every sign-in again, without a
shell, for a gateway in a container: `--headers-helper 'docker exec -u ahto ahto ahto
mcp-headers --listen 127.0.0.1:8088'`), `--client <label>` (the User-Agent, shown in the
gateway's call log), and `--status-file <path>` (`{url, state, since, why, last_ok, pid,
client}`, state `up`, `down` or `signing-in`, rewritten on each change and removed at exit).
The proxy handles one message at a time, so a call that waits for a gateway that is down
also holds up the messages behind it (a ping, a cancel) for up to 20 seconds. A call answered
502 is not repeated, as it may have run.
Headers stay in memory: never in an argument, a file, stderr or a log.
A machine that cannot sign in (the gateway runs in a container and this host has no network
key) is told so: `ahto mcp-headers` and `ahto mcp-proxy` ask the gateway whether it wants a
sign-in and, when it does, fail with the command to run (`ahto setup --identity on
--helper-prefix "docker exec <container>"`) instead of sending a write token the gateway ignores;
the proxy prints that on stderr at start, and `ahto setup` signs in once before it writes an
entry and writes none when that fails. Grok Build installed as its app (`Grok Build.app`, no
`grok` command) keeps its data in `~/.cursor`, so setup serves it through the Cursor entry and
skill folder.

`--agent-role member` (the default) gives the agents a credential of their own: a device key
in `agent-key` (0600, in the data folder), admitted as a member the first time the helper or
proxy runs (the node key signs in, invites a member, and the new key joins). Its session is
kept in `mcp-session-member`. A member reads and cannot write or invite, so a coding agent
cannot change the network. If an owner removes the credential, it is not admitted again; delete
`agent-key` to make a new one. `--agent-role owner` signs in with the node key as before, with
the owner's rights, which whoever can run the helper then has too.

An agent that must move tasks does not need `owner`: `--agent-role tasks` gives it a credential
holding `read` and `tasks.write` (see [Grants](identity.md#grants)). The task writes then pass,
everything else a member cannot do is still refused, and each task write is noted in the audit
journal. With sign-in on, the tool list leaves out the task writes an agent may not call, and lists the task writes it holds the grant for: a `tasks` credential sees `task_add_task` in `tools/list` on the bare `/mcp` as well as on `?tools=core+task`, and a `member` credential does not.

| `--agent-role` | Grants | Credential key | Session file |
|---|---|---|---|
| `member` (default; `read` is an alias) | `read` | `agent-key` | `mcp-session-member` |
| `tasks` | `read`, `tasks.write` | `agent-key-tasks` | `mcp-session-tasks` |
| `source` | `read`, `source.write` | `agent-key-source` | `mcp-session-source` |
| `network` | `read`, `network.read` | `agent-key-network` | `mcp-session-network` |
| `phone` | `read`, `phone.link` | `agent-key-phone` | `mcp-session-phone` |
| a list, such as `read,tasks.write` | exactly those (a list equal to a preset is that preset) | `agent-key-` and a short hash of the list | `mcp-session-` and the same hash |
| `owner` | `network.admin`, with the node's key | none | `mcp-session` |

`network.admin` is not allowed in a list: that is `owner`. Each preset has a key and a
session of its own, so a `member` agent and a `tasks` agent on one machine never share
rights. Setup writes `--member` for `member` and `--grants tasks` (or the list) for the rest
into the helper and the proxy; `ahto mcp-headers` and `ahto mcp-proxy` take `--grants` too
(`--member` is `--grants member`). The credential is admitted by an invite for its grants
the first time the helper runs. Raising a credential later is a grant by an admin.

For a gateway in a container, the key and config are inside it, so the helper must run there:

```sh
ahto setup --agent claude --mcp-url http://127.0.0.1:8088/mcp --helper-prefix "docker exec ahto"
```

writes `docker exec ahto ahto mcp-headers --listen 127.0.0.1:8088` as the helper: the host and
port of `--mcp-url`, so it dials the port the gateway was started on, not the container's
`protocol.listen`. Without `--helper-prefix` the helper is this binary with the same `--listen`.
With `--helper-prefix` and no `--mcp-url`, setup reads `protocol.listen` where the prefix runs
(`<prefix> ahto config`, as the gateway's user) and uses that address, not this host's own listen
port; it stops with the way out (`--mcp-url`) when it cannot read it.
Before it keeps an existing Claude Code entry's headers helper, setup runs that helper once and
sends one `tools/list` with its headers. A helper the gateway refuses (it fails, or the answer is
unauthenticated, "sign in first": a revoked key) is replaced by a helper for the agent credential of
`--agent-role`, after that new helper has passed the same call; a helper that works is kept as before,
and a run with `--agent-role owner` never writes the node's key for an agent.
`ahto doctor` lists every way this machine signs in (the command line, a container's ahto, each Claude
Code entry that points at ahto, each `ahto mcp-proxy` relay) with the fingerprint of its key and whether
the log has it live or revoked, and prints the `ahto setup` line for a path that is revoked or uses the
gateway's own node key.
`ahto mcp-proxy` for the other agents gets the same `--url`. A `--mcp-url` with no port means
the scheme's port (80 for http, 443 for https). Run `ahto setup` again to repair an entry an older version wrote with no `--listen`, or another
one: the helper is replaced in its scope. Only the exact shape setup writes is touched:
`<prefix> ahto mcp-headers` (or this binary's path), then an optional `--listen` (also as
`--listen=...`), then an optional `--member` or `--grants X`, and nothing else. A helper of your own, one with
another prefix (such as `ssh box ahto mcp-headers`) or one with more flags is kept, and setup
says so. The role is never changed: a helper whose `--member` or `--grants` differs from the `--agent-role` of
this run is kept, and setup says what differs; remove the entry to change the role.

`ahto setup` writes the Claude Code entry at user scope, like the skill and the other agents'
entries: one gateway per machine, in every project. With `--agent-role owner` that puts a helper
with the owner's rights in every project that has no `ahto` entry of its own. To keep it to one
folder, add it by hand at local scope from that folder (see below) with the same
`headersHelper`; an entry that already exists in the local or user scope is replaced in that
scope, and `ahto setup` leaves one in another scope alone.

#### Register by hand

Where `ahto setup` does not fit, register the gateway yourself. For Claude Code, give the
name and the URL first and `--header` last: `--header` takes any number of values, so
anything after it is read as another header and the command fails with `missing required
argument 'name'`.

```sh
claude mcp add --scope local --transport http ahto http://127.0.0.1:8080/mcp \
  --header "Ahto-Write: $(ahto write-token)"
```

`ahto` must be on `PATH` for `$(ahto write-token)`; with a path that does not exist the shell
substitutes nothing and Claude Code stores an empty header, so a write is refused. Check
with `ahto write-token` first. Other clients take the same header in their own syntax
(`Ahto-Write: <token>`).

- The token is a secret for this machine, and it is in the clear in two places.
  `claude mcp add` prints the header in full when it succeeds, and Claude Code keeps it in
  `~/.claude.json`. Do not paste the output or that file anywhere. The token guards only the
  loopback gateway against web pages.
- To get a new token, remove the file `write-token` beside the lake (by default
  `~/.local/share/ahto/write-token`), restart `ahto serve`, then register each client
  again with the new `ahto write-token`: `claude mcp remove --scope local ahto`, then the
  `add` above. `ahto setup` leaves an existing `ahto` entry as it is, so remove it there
  first. A token set by `protocol.write_token` or `AHTO_WRITE_TOKEN` is changed where it is
  set instead. A first `ahto serve` that mints the token also prints it in an info line on
  its log (stderr); `ahto write-token` mints it without logging it.
- Claude Code uses the most specific entry named `ahto`: local scope, then project, then
  user. A project `.mcp.json` entry without the header, like the one in this repository when
  `AHTO_WRITE_TOKEN` is not exported, is overridden by a local-scope add. In this
  repository either export `AHTO_WRITE_TOKEN="$(ahto write-token)"` before starting Claude
  Code, or add the server at local scope as above.
- `claude mcp remove --scope local ahto` answering `No MCP server named ahto in local
  scope` means there was nothing to remove.
- After adding, run `/mcp` in the session to reconnect. A server that was down when the
  session started shows as failed until it is reconnected, so start `ahto serve` first.

The skill also travels over MCP. The gateway serves the extension
`io.modelcontextprotocol/skills` (SEP-2640): `skills/list` names each skill and its files,
`skills/get` returns one, and each file is the resource `skill://ahto-mcp/SKILL.md`, so
`resources/read` works for a client that does not know the extension. A client can load the
skill from the gateway it already talks to, with nothing installed.
