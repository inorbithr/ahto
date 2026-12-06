# The gateway

`ahto serve` is a local gateway that serves the lake and your gRPC services on one port, as MCP tools, REST routes and more. Point it at one or more gRPC backends and
it serves every rpc on one port as an MCP tool, a REST route, a JSON-RPC method, a GraphQL
field, a WebSocket call, an MQTT topic and a gRPC method, with an OpenAPI document for the
routes. There is no sign-in unless the node is in its network's authority group
(`p2p.networks[].authority.member`, RFC 0014): then calls need a session
([when sign-in applies](identity.md#when-it-applies)), and `ahto ui` prints a one-time code
that signs the browser in. See also [security](security.md#how-ahto-keeps-itself-safe).

With no configuration there are eleven backends, all inside the process, and 120 rpcs (`/readyz`
lists them). `base` has six rpcs (`Ping`, `GetInfo`, `ListServices`, `CheckUpdate`, `WatchStatus`
and `Watch`; see `proto/ahto/base/v1/base.proto`), enough to try every surface. Turning
[sign-in](identity.md) on adds a twelfth backend, the identity service (`cli/settings.go`). The
debugger's rpcs (`debug.*`) have no sign-in, so a public gateway, or one that allows remote
callers (`protocol.allow_remote`), denies them: they leave the catalog and `GetInfo` lists them
in `denied_rpcs`. `source` reads the lake: see
[The source service](#the-source-service). The catalog is the same on every surface, so
`/llms.txt` always lists what your build has.

## Surfaces

Every surface serves the same catalog of rpcs, on the same port.

| Surface | Path | What it is |
|---|---|---|
| `mcp` | `/mcp` | One MCP tool per rpc, named `<backend>_<method>` (streamable HTTP) |
| `mcp_sse` | `/sse` | The same tools over HTTP with server-sent events, for older MCP clients |
| `rest` | `/` | The `google.api.http` routes; a server stream is server-sent events |
| `jsonrpc` | `/rpc` | JSON-RPC 2.0; `rpc.discover` answers an OpenRPC document |
| `openapi` | `/openapi.json` | The OpenAPI 3.1 document of the REST routes |
| `ws` | `/ws` | WebSocket with JSON frames; many calls on one connection |
| `graphql` | `/graphql` | GraphQL over POST |
| `mqtt` | `/mqtt` | MQTT 3.1.1 and 5 over WebSocket; request and reply topics |
| `llms` | `/llms.txt` | A short Markdown guide for agents: the surfaces, examples, one line per call |
| `llms-full` | `/llms-full.txt` | The same with each call's comment and fields; `?backend=` keeps one backend |
| `agent` | `/agent` | The same guide as an HTML page with no JavaScript |
| `grpc` | any path | gRPC on the same port (HTTP/2, plaintext or TLS) |

Two more paths: `/healthz` says the process is up, and `/readyz` lists the backends.

### The web app

The released binary has the web app (`ui/app`) built in, and `ahto serve` answers it on the
same port: open `http://127.0.0.1:8080`. Every path above is then also below `/api`, which
is where the web app calls: `/api/mcp`, `/api/v1/base/ping`, `/api/llms.txt`. A request
below `/api` is served without it and with `/api` in `X-Forwarded-Prefix`, after any prefix
a proxy in front sent, so the pages for agents name the right paths.

The gateway's own paths win at the root: `/mcp`, `/healthz`, `/llms.txt`, `/openapi.json`
and the REST routes (`/v1/...`) answer as they do without the web app, and a mistyped
`/v1` path is still a JSON 404. Any other `GET` or `HEAD` gets the web app's file, or its
`index.html` for a client that takes HTML. Files under `/assets/` are cached for a year
(their names change with each build); the rest is checked on every load. gRPC is unchanged.

`ahto serve --no-ui` leaves the web app out, and so does `serve --stdio`. A binary built
without `ui/app/dist` (`scripts/build.sh` embeds it when it is there) serves the gateway
alone.

### Pages for agents

`/llms.txt`, `/llms-full.txt` and `/agent` are built on each request from the live catalog,
so a denied rpc is on none of them and a moved surface shows its new path. Behind a proxy
that mounts the gateway under a path, send that path in `X-Forwarded-Prefix` (for example
`/api`): these pages put it in front of every path, and `/openapi.json` names it in
`servers`. A prefix that is not one to four plain path segments is ignored.

```sh
curl 127.0.0.1:8080/llms.txt
curl '127.0.0.1:8080/llms-full.txt?backend=base'
```

Each surface can be turned off or moved to another path in the configuration.

## Calling an rpc

An rpc has three names, and every surface and every allow or deny list takes any of them:

| Form | Example | Note |
|---|---|---|
| Canonical | `base.BaseService.Ping` | `<backend>.<Service>.<Method>`, always unique |
| Short | `base.Ping` | `<backend>.<Method>`, when it is unique |
| Tool | `base_ping` | The MCP tool name and the GraphQL field name |

### REST

```sh
curl 127.0.0.1:8080/v1/base/ping
curl -N 127.0.0.1:8080/v1/base/watch -d '{"count":3}'   # a stream: server-sent events
curl 127.0.0.1:8080/openapi.json
```

Fields of nested messages are query parameters with dots: `?filter.page.size=5`.

A list that pages takes `page_size` and `page_token` and answers `next_page_token`, empty on the
last page. Pass the token back as you got it, with the same repository, filters and sort: a token is
tied to the request that made it, and one sent with another request is refused as `invalid_argument`
"page_token is not one this server gave". Only `page_size` may change between pages.

When two routes match one path, the one with more literal segments is served:
`GET /v1/tasks/tree` is `GetTree`, not `GetTask` with the id `tree`. A tie goes to the rpc
listed first.

### JSON-RPC

```sh
curl 127.0.0.1:8080/rpc -d '{"jsonrpc":"2.0","id":1,"method":"base.Ping","params":{"message":"hi"}}'
curl 127.0.0.1:8080/rpc -d '{"jsonrpc":"2.0","id":1,"method":"rpc.discover"}'
```

- `params` is the request message as an object.
- One call or a batch of up to 50. A call with no `id` is a notification and gets no answer.
- A server stream answers as `{items, truncated, reason}`.
- Errors: -32700 not JSON, -32600 not a call, -32601 unknown method, -32602 bad params,
  -32000 the call failed (the problem is in `data`).

### GraphQL

```sh
curl 127.0.0.1:8080/graphql -H 'content-type: application/json' \
  -d '{"query":"{ base_ping(message: \"hi\") { message } }"}'
```

- An rpc whose route is a GET is a query; every other rpc is a mutation.
- The arguments are the fields of the request message.
- A server stream answers as `{items, truncated, reason}`. There are no subscriptions.
- A failure is a GraphQL error with the problem code in `extensions.code`.
- POST only; a GET is answered with 405.

### WebSocket

Connect to `ws://127.0.0.1:8080/ws` and send JSON text frames.

```json
{"type":"call","id":"1","rpc":"base.Watch","body":{"count":3}}
```

The gateway answers each call with zero or more `data` frames, then one `end` or one `error`:

```json
{"type":"data","id":"1","body":{"sequence":1}}
{"type":"end","id":"1"}
```

`{"type":"cancel","id":"1"}` stops a call. The `id` is yours to choose. One connection holds
up to 64 open calls, and a stream is sent in full as it comes.

On a loopback gateway with sign-in off, a write needs the gateway's write token. A browser cannot set
the `Ahto-Write` header on a WebSocket upgrade, so send the token as the first frame,
`{"type":"auth","token":"<token>"}`; a client that can set the header on the upgrade needs no frame. A WebSocket upgrade (`/ws`, `/mqtt`) is taken with no `Origin` (a program) or the gateway's own origin; a page on another port, even on loopback, gets 403, as it cannot read an HTTP answer either.
Without a valid token a write is refused as over HTTP; reads never need it.

A write may carry `"idempotency_key":"7f6c2e"` in its call frame, so a retry has one effect
([idempotency keys](#idempotency-keys)).

### MQTT

Connect an MQTT client to `ws://127.0.0.1:8080/mqtt` and publish the request message as JSON
to `rpc/<name>`, for example `rpc/base.Ping`.

| Case | Where the answer goes | User property `status` |
|---|---|---|
| The request has a response topic (MQTT 5) | that topic | `ok`, or `data` then `end`, or `error` |
| Unary, no response topic | `rpc/<name>/reply` | `ok` |
| Stream, no response topic | `rpc/<name>/reply`, then `rpc/<name>/end` | `data`, then `end` |
| Failure, no response topic | `rpc/<name>/error` | `error` |

The correlation data of the request is echoed. A client may subscribe to anything and may
publish only to `rpc/<name>`. A request is never handed to other subscribers: this is a
request and reply surface, not a message bus.

A write may carry the user property `Idempotency-Key`, so a retry has one effect
([idempotency keys](#idempotency-keys)). User properties need MQTT 5; MQTT 3 has none, so
it cannot carry a key.

### gRPC

A gRPC client calls the gateway's port as if it were the backend:

```sh
grpcurl -plaintext -proto proto/ahto/base/v1/base.proto -import-path proto \
  -d '{"message":"hi"}' 127.0.0.1:8080 ahto.base.v1.BaseService/Ping
```

The gateway does not serve gRPC reflection and does not forward request metadata. A method
that is unknown or denied answers `Unimplemented`.

### MCP

```sh
ahto setup           # register the gateway as "ahto" with every coding agent found, with its write token, and install its skill
mise run mcp:add      # the same from this checkout
mise run mcp:tools    # print the tool table as JSON, serve nothing
```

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

By default `/mcp` and stdio list the core tools: the 15 an agent answering questions about
code and history calls (`source_list_repositories`, `source_run_query`,
`source_list_history`, `source_list_authors`, `source_get_blame`, `source_get_file`,
`source_get_file_summary`, `source_get_commit`, `source_find_files`, `source_search`,
`function_call`, and the four built-ins `explain_symbol`, `explain_change`, `impact` and
`relevant_tests`, which are tools of their own), each with its title, the first
sentence of its description and the names and types of its fields, and `describe_tools`.
The four built-ins are read-only tools that take `repository`, `commit`, `name`, `path`,
`paths`, `diff`, `section` and `limit` as top-level arguments and call the same built-in as
`function_call` with that name. A call of a built-in needs no write token on a loopback
gateway that has one; a call of a function you added with `function add` still does.
The full list of every tool is about 60 KB, which every session would read before its first
call. `describe_tools` with `names` gives those tools in full (schema and description), and
with no names it answers the name of every tool the gateway serves. Every tool that
`protocol.mcp.allow` and `deny` keep can be called by name on every list, listed or not; a
tool `deny` drops is unknown everywhere.

`/mcp?tools=all` lists every tool, `/mcp?tools=full` every tool in full and
`/mcp?tools=brief` every tool briefly. `protocol.mcp.default_tools: all` makes the bare
`/mcp` and stdio list every tool, as before the core default; `core` (or unset) keeps the
core list. `protocol.mcp.brief: false` makes every list full unless it says `brief`.
`/mcp?tools=core` names the core list explicitly. It combines with `schema` (the brief
list's output schemas) and with groups, which narrow it: `?tools=core,source` lists the core
tools of the `source` group.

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

Two resources let a client attach context by URI. `ahto://schema` is the schema of every
lake table (what `source_get_schema` answers), and the template
`ahto://{repo}/{commit}/{+path}` is the text of one file: `repo` is the repository id,
`commit` an id, branch or tag, or `HEAD` or `-` for the default branch head. Each is read
through its tool, so it is listed only while `protocol.mcp` lists that tool. A file over
`source_get_file`'s caps answers its first part, and `_meta` says `truncated` and
`next_start_line` for `source_get_file` to read on; a binary file has no text and `_meta`
says `binary` and `raw_url`. `source_get_file` with `match` (a regular expression) answers
only the lines that match, numbered as `grep -n` prints them, and like a read of a range it
answers no owners or co-changes. Tool answers are JSON text; in the full list (`?tools=full`) and in the brief list of `?tools=schema` every tool also has an `outputSchema`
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

The server's `instructions` say which tool to call when: `source_list_repositories` first, since
the other tools take its repository id; `source_run_query` after `source_get_schema` for counts
and rankings; `function_call` with `explain_symbol` for one symbol; `source_get_file` with lines
to read code. Three prompts start common tasks, and most clients show them as slash commands:

| Prompt | Arguments | What it asks the agent to do |
|---|---|---|
| `ahto_start` | none | list the repositories, with the order of calls above |
| `ahto_explain` | `symbol` (required), `repo` | explain a symbol: `explain_symbol`, then its definition with `source_get_file` |
| `ahto_review` | `commit` (default the head), `repo` | review a commit: `source_get_commit`, the `impact` function, `source_get_review` |

There is one MCP server with one tool table, reachable three ways:

| Transport | How | For |
|---|---|---|
| Streamable HTTP | `/mcp` on the gateway's port | most clients; each request stands alone |
| HTTP with server-sent events | `GET /sse` opens the stream, which names the URL to POST to | clients that only speak the older (2024-11-05) transport |
| stdio | `ahto serve --stdio` | clients that start the server themselves |

The two HTTP transports pass the same local-only check as every other surface, and either
can be turned off or moved under `protocol.surfaces`.

On 127.0.0.1 with no sign-in, a tool that writes (`function_call`, `task_add_task` and the
like) also needs the gateway's write token in the `Ahto-Write` header, so a web page in your
browser cannot write to ahto behind your back. The same goes for a write over REST, JSON-RPC,
GraphQL, WebSocket and MQTT (a call over MQTT carries the caller of the WebSocket upgrade
request, so send the header when you connect). Reads need nothing. `ahto write-token` prints
the token: it mints it on first use and keeps it beside the lake. `ahto setup` registers
the header for every agent it finds, and the by-hand form for Claude Code is in
[Register by hand](#register-by-hand) ([Set up coding agents](#set-up-coding-agents)). A write without the
token is refused with a message that says the same. A session that stays open (stdio or
SSE) is told with `notifications/tools/list_changed` when a backend that was down comes up
and its tools appear.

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
the machine (ADR 0012, RFC 0019). The files are committed:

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

### Set up coding agents

Outside this repository an agent needs the server registered and the skill installed once.
`ahto setup` does both for every agent it finds on the machine, and leaves alone what is
already there:

| Agent | Found by | MCP server | Skill |
|---|---|---|---|
| Claude Code | `claude` on PATH | `claude mcp add --scope user` | `~/.claude/skills/ahto-mcp` |
| Codex | `codex` on PATH | `[mcp_servers.ahto]` in `~/.codex/config.toml` | `~/.agents/skills/ahto-mcp` |
| Grok Build | `grok` on PATH | `grok mcp add` | `~/.grok/skills/ahto-mcp` |
| Gemini CLI | `gemini` on PATH | `gemini mcp add --scope user` | `~/.agents/skills/ahto-mcp` |
| Cursor | `~/.cursor` | `mcpServers.ahto` in `~/.cursor/mcp.json` | `~/.cursor/skills/ahto-mcp` |
| VS Code | `code` on PATH | `code --add-mcp` | `~/.agents/skills/ahto-mcp` |

```sh
ahto setup --dry-run              # say what it would do, change nothing
ahto setup                        # every agent found
ahto setup --agent cursor         # one agent; repeat the flag for more
ahto setup --mcp-url http://127.0.0.1:9090/mcp
ahto setup --tap                  # also send Claude Code's and Codex's model calls through the agent tap
ahto setup --identity on --helper-prefix "docker exec ahto"   # identity on, gateway in a container
```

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

#### When the gateway has identity on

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

`--agent-role member` (the default) gives the agents a credential of their own: a device key
in `agent-key` (0600, in the data folder), admitted as a member the first time the helper or
proxy runs (the node key signs in, invites a member, and the new key joins). Its session is
kept in `mcp-session-member`. A member reads and cannot write or invite, so a coding agent
cannot change the network. If an owner removes the credential, it is not admitted again; delete
`agent-key` to make a new one. `--agent-role owner` signs in with the node key as before, with
the owner's rights, which whoever can run the helper then has too.

For a gateway in a container, the key and config are inside it, so the helper must run there:

```sh
cd <the project>                  # a local-scope entry belongs to the folder you ran it in
ahto setup --agent claude --mcp-url http://127.0.0.1:8088/mcp --helper-prefix "docker exec ahto"
```

writes `docker exec ahto ahto mcp-headers` as the helper. Without `--helper-prefix` the helper
is this binary with `--listen` set to the host and port of `--mcp-url`.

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

## The source service

`ahto serve` also serves the lake (`--lake` or `lake.dir`) as `ahto.source.v1.SourceService`
(`proto/ahto/source/v1/source.proto`), for a code browser and for agents. It
holds one DuckDB engine, opened read-only and locked down, checks the lake's
manifest every second and swaps to a new engine when a crawl or `storage gc` publishes;
calls in flight finish on the old engine. With no lake the calls answer `Unavailable`
until one appears.

| Rpc | REST | Takes | Cached |
|---|---|---|---|
| `ListRepositories` | `GET /v1/source/repositories` | | no |
| `Resolve` | `GET /v1/source/resolve` | `repo`, `rev` (branch, tag, `HEAD` or id; empty is the default branch), `path` | no |
| `GetTree` | `GET /v1/source/tree` | `repo`, `commit`, `path` | yes |
| `GetFile` | `GET /v1/source/file` | `repo`, `commit`, `path` | yes |
| `GetSyntax` | `GET /v1/source/syntax` | `repo`, `commit`, `path` (a file in any language ahto parses; another file is `FailedPrecondition`) | yes, by blob as well |
| `ListHistory` | `GET /v1/source/history` | `repo`, `commit`, `path`, `page_token`, `limit` (default 50, at most 1,000) | yes |
| `GetCommit` | `GET /v1/source/commit` | `repo`, `commit` | yes |
| `FindFiles` | `GET /v1/source/files/find` | `repo`, `commit`, `text` (a part of the path, any case; empty is every file), `exclude` (a part no path may hold, any case; empty drops none), `limit` (default 50, at most 1,000) | yes |
| `GetActivity` | `GET /v1/source/activity` | `repo`, `commit`, `path` (empty is the whole repository), `bucket` (`hour`, `day`, `week`, `month` or `year`; empty is `month`) | yes |
| `ListFileStats` | `GET /v1/source/files/stats` | `repo`, `commit`, `path` (a folder or a file; empty is every file), `limit` (default 50, at most 1,000) | yes |
| `ListAuthors` | `GET /v1/source/authors` | `repo`, `commit`, `path` (empty is the whole repository) | yes |
| `GetUpkeep` | `GET /v1/source/upkeep` | `repo`, `commit`, `path`, `as_of` (RFC 3339; empty is now) | no |
| `GetBlame` | `GET /v1/source/blame` | `repo`, `commit`, `path` (a file) | yes |
| `RunQuery` | `POST /v1/source/query` | `sql` (one `SELECT` or `WITH`), `limit` (rows, default 1,000, at most 100,000), `timeout` (default 10 s, at most 60 s) | no |
| `WatchSnapshots` | `GET /v1/source/snapshots/watch` | | no; a stream of published snapshots |

`repo` is the repository's id or name. `commit` must be a full commit id: resolve a branch
or tag with `Resolve` first. An answer named by a commit id never changes, so the REST
answers of the cached rpcs carry `Cache-Control: public, max-age=31536000, immutable` and
an `ETag`, and a request with that `If-None-Match` gets `304`. Errors carry no cache
headers.

```sh
curl '127.0.0.1:8080/v1/source/resolve?repo=github.com/golang/example&rev=master&path=hello'
curl '127.0.0.1:8080/v1/source/tree?repo=github.com/golang/example&commit=<id>&path=hello'
```

#### A repository or a path that is not there

Both answer `404` `not_found`, and the error body says which one failed in `details[0]`, an
`ErrorInfo` whose `reason` is a value a program can test:

```json
{"code":"not_found","message":"path \"nope/x\" is not in the tree of <commit>",
 "details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"path_not_found",
             "domain":"ahto","metadata":{"path":"nope/x","commit":"<commit>"}}]}
```

- `repository_not_found`: no repository, or none with a snapshot, has the `repo` asked for
  (`metadata.repo`). The message starts with `repository` or says `no repository`.
- `path_not_found`: the repository is there, the path is not. The message names the whole
  path asked for, not its first missing segment.

A call over one snapshot refuses a path that is not in that snapshot, the same way on every
route: `GetTree`, `GetFile`, `ListFileStats` (and its stream and Arrow `stats`), and the MCP
tools that read file stats (`hot_files`, `stale_files`, `largest_files` and the others over
the same query). A call over history keeps answering for a path that was deleted, because it has history:
`ListHistory`, `GetActivity` (and the Arrow `activity` route and MCP `activity` tool) and the
history stream answer `path_not_found` only when no commit of the repository ever changed the
path, a typo. A path that exists but has no rows in the window (a `since` that matches
nothing) answers `200` with empty rows. `ListAuthors` and `GetUpkeep` answer `path_not_found`
when the path is not in the snapshot and no commit of the repository ever changed it.

A name that matches more than one repository, or a short commit id that matches more than one
commit, answers `400` `invalid_argument` with an `ErrorInfo` reason `ambiguous`, not
`not_found`. `metadata.candidates` lists the ids to choose from (up to two commit ids).

`GetSyntax` is the syntax tree of a source file in any [parsed language](parsing.md#languages)
(`go/parser` for Go, tree-sitter for the rest), one node per syntax node in preorder: its kind, its parent's index (`-1` for the root), depth, byte offsets and name.
It reads `syntax_nodes` when the parse stage stored the blob's nodes (`stored` is true),
else parses the file now; the two answers are the same node for node. A file with syntax
errors still has a tree, with `status` `syntax_error` and the first error.

The bytes of a file are not in `GetFile`; its `raw_url` points at the raw surface:

```sh
curl '127.0.0.1:8080/raw/v1/<repo>/blob/<blob id>?path=hello/hello.go'
curl -H 'Range: bytes=0-99' '127.0.0.1:8080/raw/v1/<repo>/blob/<blob id>'   # 206
```

`/raw` takes `GET` and `HEAD`, answers ranges, and sends the immutable headers with the
blob id as the `ETag`. `path` only picks the content type. Images, audio, video, PDF, Wasm,
zip and gzip go out as their type; every other blob is `text/plain` when it is UTF-8, else
`application/octet-stream`, so HTML and SVG in a repository never run as a page on the
gateway's origin (`nosniff` and a `sandbox` content security policy as well). Each
repository has one held `git cat-file` process, so its blobs are read one at a time.

`FindFiles` gives the first `limit` files and `total`, the count of every match.
`GetActivity` counts, per bucket of author time in UTC (`hour`, `day`, `week` from
Monday, `month` or `year`), the first-parent commits from `commit` that change `path` and
their distinct authors (people the `.mailmap` joins count once), as
`git log --first-parent --no-renames -- <path>` lists them. Both take a commit id so their answers never change. `GetActivity` and `ListHistory`
take an optional window of author time, `since` and `until` (RFC 3339 timestamps,
half-open: `since` counts, `until` does not), so a zoomed chart asks only for what it shows:

```sh
curl '127.0.0.1:8080/v1/source/activity?commit=<id>&bucket=hour&since=2026-11-01T00:00:00Z&until=2026-11-08T00:00:00Z'
```

The Arrow surface streams the full answer of either one as an Arrow IPC stream
(`application/vnd.apache.arrow.stream`), with no JSON to parse and no page limit:

```sh
curl -o files.arrow '127.0.0.1:8080/arrow/v1/<repo>/files?commit=<id>&text=_test.go'
curl -o activity.arrow '127.0.0.1:8080/arrow/v1/<repo>/activity?commit=<id>&path=src&bucket=week'
```

`files` has the columns `path`, `kind`, `mode` and `oid`; `activity` has `start` (the
bucket's first second, Unix seconds), `commits` and `authors`, and takes `since` and
`until` as RFC 3339 or Unix seconds. The `<repo>` is escaped as
in `/raw`. The surface takes `GET` and `HEAD` and sends the same immutable headers and
`ETag` as the cached rpcs. It runs the same named query as the rpc, so both give the same
rows. A binary built without `-tags=duckdb_arrow` answers `501`; `scripts/build.sh` and the
mise tasks build with the tag.

### The workbench rpcs

The developer workbench boards of the web app read five more rpcs:

- `ListFileStats` lists the files of `commit` under `path`, by path, each with its kind,
  size, lines, language, and the first-parent commits that change it (`commits`, distinct
  `authors`, `last_commit` and `last_time`), the first `limit` of them and `total`. It is
  the data of the code city.
- `ListAuthors` lists the authors of the commits in the full history reachable from
  `commit` (not only the first-parent chain, merges left out) that change `path`, by
  email: name, email, commits, and the author time of their first and last change, the
  most commits first. `name_source` says where the name came from: `COMMIT` (as
  committed), `MAILMAP`, `SIGNED_OFF_BY`, `EMAIL`, `COMMITTER` or `UNKNOWN`.
  MCP answers leave out `COMMIT` to stay small; an absent `name_source` there means
  `COMMIT`.
  `authors` in `ListFileStats` and `GetTree` counts a person once when the repository's
  `.mailmap` joins several emails.
- `GetUpkeep` says whether `path` is still kept up, from the same authors: the last
  change, the whole calendar months since then (`months_idle`), the authors whose last
  change is in the twelve months before `as_of`, and how many authors changed it in all.
  Its answer moves with `as_of`, so it carries no cache headers.
- `GetBlame` runs `git blame --porcelain` on the repository's mirror: `hunks` (a run of
  lines one commit last changed: `commit`, the `path` and `original_line` there, `line`
  and `lines` in the file) and `commits` (author, email, author time, subject, whether it
  is the `boundary`, and the `previous` commit and path). It follows renames, as git does.
- `RunQuery` runs one read-only `SELECT` or `WITH` over the lake's views and gives
  `columns`, `rows` as JSON values (a time in RFC 3339, bytes in base64, an integer
  beyond 2^53 as a string) and `truncated` when more rows were there. Anything else
  (several statements, a write, a file read such as `read_text`) is `InvalidArgument`; a
  query past its timeout is `DeadlineExceeded`. It is never cached, and neither the
  service nor the gateway logs the SQL.

```sh
curl '127.0.0.1:8080/v1/source/files/stats?repo=<repo>&commit=<id>&path=src'
curl '127.0.0.1:8080/v1/source/upkeep?repo=<repo>&commit=<id>&path=src&as_of=2026-11-23T00:00:00Z'
curl -X POST 127.0.0.1:8080/v1/source/query -d '{"sql":"SELECT count(*) FROM commits","limit":10,"timeout":"5s"}'
```

The Arrow surface has two more routes. `stats` is the full `ListFileStats` (columns
`path`, `kind`, `size`, `lines`, `language`, `commits`, `authors`, `last_commit`,
`last_time`), with the immutable headers. `query` is `RunQuery` as Arrow: the SQL as `sql`
in a `GET`, or as the body of a `POST` (at most 1 MiB), with `limit` and `timeout` (such
as `5s`) as query parameters; it answers `Cache-Control: no-store` and no `ETag`.

```sh
curl -o city.arrow '127.0.0.1:8080/arrow/v1/<repo>/stats?commit=<id>'
curl -o rows.arrow --data-binary 'SELECT * FROM commits' '127.0.0.1:8080/arrow/v1/<repo>/query?limit=50000'
```

### ahto-light

A build with the tag `ahto_light` (`CGO_ENABLED=0 go build -tags ahto_light ./entrypoint`)
has no cgo and no DuckDB. It reaches the lake through a running `ahto query-service`
(Arrow Flight SQL) and answers `ahto query sql`, `ahto query file` and `ahto serve`. Its
gateway offers `source_run_query` (and `source_stream_query` where the surface exposes it),
the Arrow route `/arrow/v1/<repo>/query`, and the typed calls the service answers as Flight
actions: `source_get_blame`, `source_get_schema`, `source_list_repositories`,
`source_list_refs` and `source_resolve`. They run the full build's engine code in the service,
read-only, behind the same token. Nothing else of the source service. Point it at the
service with `--service` (or `AHTO_QUERY_SERVICE_ADDR`), `--token-file` (or
`AHTO_QUERY_SERVICE_TOKEN`), and `--tls` with `--ca`.

It is an option for advanced users and never the default: every statement is a network
round trip to the service, and the commands that need the lake in process (crawl, blame,
files and so on) are in the full build only.

`AHTO_LIGHT=1 scripts/build.sh linux/amd64 darwin/arm64 windows/amd64` builds light archives
(`ahto-light-<os>-<arch>`, static, no C compiler needed) and `dist/SHA256SUMS-light`. The light
binary is about a fifth of the size of the full one and starts in a few milliseconds. `mise run
build:light` (part of `mise run ci`) keeps DuckDB out of it.

## The task service

The task service (`proto/ahto/task/v1/task.proto`, backend `task`) keeps the node's task
tree: projects at the root, epics under them, and tasks to any depth. The design is in
[RFC 0020](../atlas/rfc/0020-native-task-tree.md) and
[ADR 0014](../atlas/adr/0014-tasks-are-native-one-store-per-node-merged-per-field.md).

The tree lives in one DuckDB file, `tasks.path` (by default `tasks/tasks.duckdb` in ahto's
data folder). `ahto serve` opens it and holds it while it runs. In the gateway of any other
command, or when another process holds the file, every task rpc answers `UNAVAILABLE` and says
why. [`ahto task`](commands.md#agents-and-peers) opens the file itself while no process holds it, and
calls this gateway's gRPC when `ahto serve` does. In public mode every task rpc
answers `PERMISSION_DENIED`: the tree is the owner's own.

| Rpc | REST | What it does |
|---|---|---|
| `ListTasks` | `GET /v1/tasks` | tasks by parent, depth, state, label, repository or assignee, paged |
| `GetTask` | `GET /v1/tasks/{id}` | one task with its path from the root, its links and its rollup |
| `GetTree` | `GET /v1/tasks/tree` | a subtree in rank order, to a depth, with each node's rollup |
| `AddTask` | `POST /v1/tasks` | a task under a parent, or a project; after or before a sibling |
| `UpdateTask` | `PATCH /v1/tasks/{id}` | the fields in `update_mask` |
| `MoveTask` | `POST /v1/tasks/{id}/move` | to another parent or place among siblings |
| `SetState` | `POST /v1/tasks/{id}/state` | the state, with evidence, a pull request or a reason |
| `AddLink`, `RemoveLink` | `POST /v1/tasks/{from_id}/links`, `.../links/remove` | `depends_on`, `relates`, `duplicates` |
| `AddComment` | `POST /v1/tasks/{task_id}/comments` | a comment, kept in the history |
| `RemoveTask` | `DELETE /v1/tasks/{id}` | a tombstone on the task and its subtree |
| `ListHistory` | `GET /v1/tasks/history` | the ops of a task or a subtree, newest first, paged |
| `ListNext` | `GET /v1/tasks/next` | ready tasks whose dependencies are done, by due day then rank; with none ready but tasks in backlog it answers a `hint` saying how many, since `PlanTasks` counts backlog tasks as open |
| `PlanTasks` | `GET /v1/tasks/plan` | the open tasks under a root fitted into days, and what does not fit, paged by day |
| `GetChain` | `GET /v1/tasks/chain` | the longest chain of open tasks by hours, each waiting on the one before |
| `ListLate` | `GET /v1/tasks/late` | open tasks past their due day, or planned to end after it, paged |
| `WatchTasks` | `GET /v1/tasks/watch` | a stream of new ops |
| `Export`, `Import` | `GET /v1/tasks/export`, `POST /v1/tasks/import` | the whole op log in the `ahto.task.v1` format |

States are `backlog`, `ready`, `doing`, `review`, `done` and `dropped`. A rollup counts the
subtree below a task, not the task itself: total, done, dropped, hours and the latest due day.

**Guards.** A write that breaks a rule answers `FAILED_PRECONDITION` with a `Refusal` detail
naming the guard: `dependencies_done` (doing while a dependency is open), `open_children`
(done while a child is open), `evidence` (done with no evidence and no pull request) and
`reason` (dropped, or leaving done, without one). These four are skipped by a
`force_reason`, which the op keeps with the guards it skipped. `move_cycle`,
`dependency_cycle`, `missing` and `state` keep the tree whole and cannot be forced. Over REST
a refusal is HTTP 400, and its `details` name their fields in snake_case (`task_ids`) like the body
of every answer. Until 2026-12-02 the REST details used camelCase (`taskIds`); a client that read those keys must read
the snake_case ones. This holds for the `Conflict` detail too: its `current` task has `due_on`,
`created_at` and the other fields in snake_case (they were `dueOn`, `createdAt`).

**Versions.** Every task has a `version`. Pass it as `expected_version` on a write: when the
task changed since, the write answers `ABORTED` with a `Conflict` detail that holds the task
as it is now. Without `expected_version` the write is blind. Links and comments do not change
the version.

**Planning.** `PlanTasks` fits the open tasks under `root_id` (every open task without one)
into days from `start_on` (today without it), `hours_per_day` hours a day (8 without it, at
most 24). A task waits on its open `depends_on` tasks and its open children; of the tasks whose
waits are over, the one due soonest goes first, undated ones last. A dependency of a task is as
urgent as the task. A task's hours may split across days; a task without hours takes no time,
and a parent without hours of its own takes no day and ends with its last child. Every day is a
working day. What does not fit is a `Miss` with a reason: `overdue` (due before the plan
starts), `after_due` (the plan ends it after its due day), `dependency_cycle` or
`beyond_horizon` (it would end more than 3,660 days out). The misses come on the first page. A miss names its task by `id` and `title` only, with its `due_on` beside it; `GetTask` reads the rest.
`ahto task plan` prints a miss as one row with `-` for its hours, since a miss carries no hours.
`GetChain` answers the chain with the most hours (fewer tasks between equals) and the ids of any
dependency loop; `ListLate` answers the `overdue` and `after_due` misses.

**In the UI.** The tasks page (`#/tasks/<id>`) has a Board and a Plan switch. Plan shows the days
and the misses from `PlanTasks`, reading every page. On the board a card moves among its
siblings by a drop on another card or by Alt+Up and Alt+Down; each calls `MoveTask` with
`before_id` or `after_id`, and the order stays after a reload.

**History.** Every write is an op in an append-only log: its `op_id` is the SHA-256 of its
fields, and with p2p on and its key there, `sig` is the node's ed25519 signature. `Import`
refuses an export with a changed op, adds only the ops the store lacks, and works the tree out
again, so importing twice adds nothing.

```sh
curl -X POST 127.0.0.1:8080/v1/tasks -d '{"title":"ahto","state":"STATE_READY"}'
curl -X POST 127.0.0.1:8080/v1/tasks -d '{"parent_id":"<id>","title":"write the docs","state":"STATE_READY","due_on":"2026-12-15"}'
curl '127.0.0.1:8080/v1/tasks/tree?id=<id>&depth=2'
curl 127.0.0.1:8080/v1/tasks/next
curl '127.0.0.1:8080/v1/tasks/plan?root_id=<id>&hours_per_day=6&start_on=2026-12-01'
curl '127.0.0.1:8080/v1/tasks/chain?root_id=<id>'
curl '127.0.0.1:8080/v1/tasks/late?root_id=<id>'
curl -X POST 127.0.0.1:8080/v1/tasks/<id>/state -d '{"state":"STATE_DONE","pr":"<pull request url>"}'
curl -o tasks.json 127.0.0.1:8080/v1/tasks/export
curl -X POST 127.0.0.1:8080/v1/tasks/import --data-binary @tasks.json   # on another node
```

## Configuration

The settings layers are described in [configuration](configuration.md). The gateway's section:

```yaml
protocol:
  listen: 127.0.0.1:8080
  allow_remote: false           # true: accept a non-loopback address and remote callers
  admin_listen: ""              # loopback host:port, P2PService only, for allow_remote with no sign-in;
                                # "" or off: none. The container image sets 127.0.0.1:8081
  origins: []                   # web origins passkeys are used from besides loopback ones,
                                # e.g. https://ahto.example.com (scheme://host[:port])

  tls:                          # both set: every surface over TLS; both empty: plaintext
    cert_file: ""
    key_file: ""

  services:                     # the gRPC backends
    orders:
      address: 127.0.0.1:50051
      descriptors: reflection   # default; or "embedded", or a path to a descriptor set
      timeout: 30s

  rpcs:                         # every surface; a denied rpc does not exist anywhere
    allow: ["base.*", "orders.*"]
    deny: ["orders.OrderService.Purge"]

  streams:                      # how much of a stream MCP, JSON-RPC and GraphQL collect
    max_items: 100
    timeout: 10s

  surfaces:                     # turn one off, or move it
    openapi: {enabled: false}
    mqtt: {enabled: false}
    grpc: {enabled: false}
    rest: {path: /api/}

  mcp:
    deny: ["orders_delete_*"]   # MCP only, on top of protocol.rpcs
    max_stream_items: 20        # overrides protocol.streams for MCP
    tools:
      orders_get_order: {title: Get an order, read_only: true}

  limits:                       # per client; the defaults are on
    requests: {per_second: 20, burst: 200}      # HTTP requests, any surface
    calls: {per_second: 20, burst: 200}         # rpc calls, so a batch or a socket counts each one
    global: {per_second: 1000, burst: 2000}     # rpc calls of all clients together
    idempotency: {ttl: 24h, max_bytes: 67108864}
```

Keep the TLS key outside the repository; the config holds only its path.

### Rate limits

Each limit is a token bucket. A client may make `burst` requests or calls at once, and
then `per_second` more each second. `off: true` turns a limit off. A client over its limit
gets:

- 429 with `Retry-After` and `too many requests` (or `too many calls`) over HTTP,
- a `resource_exhausted` error over JSON-RPC, GraphQL, WebSocket, MQTT and MCP.

A client is the address that connects. When that address is loopback, as behind a reverse
proxy on the same host, the client is the first of `CF-Connecting-IP`, `X-Real-IP` and the
last `X-Forwarded-For` hop. An IPv6 client is its /64. A call from this machine with none
of those headers is never limited, so the web app and `ahto` commands on your own machine
are not slowed.

### Idempotency keys

A write sent over REST, JSON-RPC, GraphQL, gRPC or MCP with an `Idempotency-Key` header
(1 to 255 printable ASCII characters) runs once:

```sh
curl 127.0.0.1:8080/v1/tasks -H 'Idempotency-Key: 7f6c2e' -d '{"title":"Ship it"}'
```

On WebSocket the key is the `idempotency_key` field of the call frame, and on MQTT it is the
`Idempotency-Key` user property of the request (MQTT 5 only, as MQTT 3 has no user
properties; the name is matched without case). Each call of a connection has its own key;
a key in the upgrade request names none, and a key with a binary `format` is refused
(`invalid_argument`). Both use the same store, key rules, limits and
expiry as the header. The store is shared by HTTP, WebSocket and MQTT: the same client and
person with an identical method and body replay the same answer on any surface.

```json
{"type":"call","id":"1","rpc":"task.AddTask","idempotency_key":"7f6c2e","body":{"title":"Ship it"}}
```

- The same key and the same request again within `ttl` return the first answer. Over REST and gRPC the answer carries `Idempotency-Replayed: true`.
- The same key with another request answers 400.
- The same key while the first call still runs answers 409 (`aborted`). Retry it later.
- A call that fails keeps nothing, so a retry runs it again.
- A key belongs to the client and the signed-in person that sent it, so two clients never share one.
- A key covers one call. A JSON-RPC batch makes several, so the second call under the key is refused.
- A bad key in a WebSocket or MQTT call is refused with `invalid_argument`. A WebSocket call that names a binary `format` takes no key.
- The kept answer is the same body. A WebSocket or MQTT answer has no replay marker.

Reads and streams ignore the key. A read changes nothing. The answers kept use at most `max_bytes`. An
answer larger than a sixteenth of it is not kept, and the oldest go first.

## Extend the gateway from Go

The repository root holds no `main` package, so the module can be imported. A
program extends the gateway through `protocol.Options`:

```go
g, err := protocol.New(ctx, settings, protocol.Options{
    // A gRPC service served from inside the process, with no port.
    Local: []protocol.Local{{Name: "orders", Desc: &ordersv1.OrderService_ServiceDesc, Impl: &orders.Service{}}},
    // A surface of your own. A built-in name replaces that surface.
    Surfaces: []protocol.Surface{protocol.NewSurface("hello", "/hello", func(g *protocol.Gateway) http.Handler {
        return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
            rpc, _ := g.Lookup("orders.ListOrders")
            req, _ := protocol.Decode(rpc, nil)
            out, _ := g.Call(r.Context(), "hello", rpc, req)
            _, _ = w.Write(out)
        })
    })},
})
```

A service with its own settings embeds the base `config.Config` in its struct and loads it
with `config.Load`, so it gets the same layers.

