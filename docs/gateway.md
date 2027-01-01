# The gateway

`ahto serve` is a local gateway that serves the lake and your gRPC services on one port, as MCP tools, REST routes and more. Point it at one or more gRPC backends and
it serves every rpc on one port as an MCP tool, a REST route, a JSON-RPC method, a GraphQL
field, a WebSocket call, an MQTT topic and a gRPC method, with an OpenAPI document for the
routes. There is no sign-in unless the node is in its network's authority group
(`p2p.networks[].authority.member`): then calls need a session
([when sign-in applies](identity.md#when-it-applies)), and `ahto ui` prints a one-time code
that signs the browser in. See also [security](security.md#how-ahto-keeps-itself-safe).

With no configuration there are fifteen backends, all inside the process, and 186 rpcs (`/readyz`
lists them). `base` has six rpcs (`Ping`, `GetInfo`, `ListServices`, `CheckUpdate`, `WatchStatus`
and `Watch`; see `proto/ahto/base/v1/base.proto`), enough to try every surface. Turning
[sign-in](identity.md) on adds a sixteenth backend, the identity service (`cli/settings.go`). The
debugger's rpcs (`debug.*`) have no sign-in, so a public gateway, or one that allows remote
callers (`protocol.allow_remote`), denies them: they leave the catalog and `GetInfo` lists them
in `denied_rpcs`. `history` keeps what your agent programs sent and got back, is off by default,
and answers only callers on this machine
([RFC 0053](../atlas/rfc/0053-inspector-history-kept-locally-in-one-store.md)). `source` reads the lake: see
[The source service](#the-source-service). The catalog is the same on every surface, so
`/llms.txt` always lists what your build has.

## Surfaces

Every surface serves the same catalog of rpcs, on the same port.

| Surface | Path | What it is |
|---|---|---|
| `mcp` | `/mcp` | One MCP tool per rpc, named `<backend>_<method>` (streamable HTTP); see [the MCP server](mcp.md) |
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

`ahto serve` opens its port at once. While the heads of the repositories load after a start
(the default branch head and its history, a minute or two for a lake with large
repositories), `/healthz` answers 200, the agent card, OpenAPI, settings and the repositories
that are loaded answer as usual, `/readyz` answers 503 with the reason in the `source`
backend's `error` (`loading: reading the heads of the repositories (3 of 7)`), and a call that names a
repository still loading answers 503 Unavailable with `Retry-After` (gRPC: `Unavailable`,
"still reading ... ask again in a minute"). With sign-in on (an authority member), `/readyz` also answers 503 in the `identity` backend until the network has its genesis entry, since owner sign-in fails before it. `/readyz` answers 200 once every head is in, so a
proxy, a probe or `scripts/wait-ready.sh` (default wait 300 s) that waits on it never sends a
first request to a cold repository. A call that reads every repository (a search or a path or symbol
lookup with no `repo`, `SyncVersions`) answers Unavailable too until all are loaded, and the repository
board lists a loading repository without stats. `--warm-wait 2m` (`AHTO_WARM_WAIT`) keeps the old behaviour instead: the
port stays closed up to that long.

### Health and failed builds

`/healthz?verbose` (and `GetInfo`, which `ahto serve --status` and the web app read) adds the
start time and the restart record, and a record of the background builds since the process
started, so a failing search index or warm-up is visible without the log:

| Field | Meaning |
|---|---|
| `index_builds[]` | one entry per kind of build and, for the search and code indexes, per repository: `kind` (`search_index`, `code_index`, `warm_heads`, `warm_chain`, `warm_head_reach`, `warm_rust`, `warm_head_files`, `warm_head_uses`, `warm_authors`, `warm_search_indexes`), `name` (the repository's display name, empty for a warm-up of all), `failures_since_start`, `consecutive_failures`, `last_ok`, `last_failure` (RFC 3339 UTC, empty when never) and `last_outcome` |
| `last_outcome` | `ok`, `spill_cap` (the spill cap `lake.limits.spill_max` was hit), `memory` (out of memory) or `other` |
| `spill_cap_hits_since_start`, `spill_cap_hits_last_hour` | builds that hit the spill cap |

The record holds names, counts, times and the outcome only, never an error text, a path or a
size; the error stays in the log. The repository `name` goes only to a caller who may list
repositories, as `ListRepositories` decides it: with sign-in on, an anonymous caller of
`/healthz?verbose` (and anyone without a network-wide read grant) gets entries with the kind,
counts, times and outcome and no `name`, and `GetInfo` already needs a session there; with
sign-in off, and on a public gateway, which lists repositories to everyone, the names show as
before. It is bounded (512
entries) and starts empty at every start. `GetInfo` carries the same as `builds`,
`spill_cap_hits` and `spill_cap_hits_last_hour`. A search that finds no index falls back to
SQL and still answers, so a failed build shows only here and in the log.

`scripts/health-probe.sh [url]` applies the alert rules to a gateway: `/healthz` or `/readyz`
not 200 twice a minute apart (a refused or hung connection, or a 503 whose backend error starts with `loading:`, is a gateway still loading its heads: the probe waits for it up to 150 s of wall time, `AHTO_PROBE_STARTUP`, each request limited to `AHTO_PROBE_MAXTIME` seconds, before it fails; any other 503 is never forgiven); a listen address such as `:8080` or `[::]:8080` is probed on loopback, and a unix socket (`unix:/path`, `/path`) with `curl --unix-socket`; a build with 2 or more consecutive failures, or failing with no
success for 15 minutes; 3 or more spill cap hits in an hour, or 1 with a build failing now; and
a warning when the start time changes twice in an hour or `restarts_recent` is 3 or more. The
Ansible role installs it and runs it every 5 minutes (`ahto-health-probe.timer`) and `ahto-failed@` alerts on a
failure (`AHTO_ALERT_WEBHOOK`, `scripts/unit-failed.sh`); an outside monitor can run the same
script against the public URL.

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
A write (any method but `GET`, `HEAD` and `OPTIONS`, the JSON-RPC and MCP posts included) that is authenticated by the session cookie takes the same rule: its `Origin` is the host it was sent to (or `X-Forwarded-Host`), or with no `Origin` its `Sec-Fetch-Site` is `same-origin` or `none`; otherwise 403 with the reason `foreign_origin`. A session in the `ahto-session` header (it wins over a cookie sent with it) and the write token are unaffected. A WebSocket upgrade (`/ws`, `/mqtt`) that carries the session cookie takes the origin rule too, with `allow_remote` on or off, as the connection it opens makes writes. So does a GET to an rpc its proto declares a write (`read_only: false`, such as the phone link's `WatchLink`): the verb does not exempt it. A default port counts as the same with or without it (`Origin` `https://h` and `Host` `h:443`), host names compare in lower case, and an IPv6 host in brackets is one host. A passkey ceremony is taken from the gateway's own loopback origin only.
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
publish only to `rpc/<name>`. An answer goes only to the connection that asked, when it has
subscribed to the topic of the answer. No client hears the requests or the answers of another, a
last will is not sent, and a session ends with its connection: subscribe again after a
reconnect. This is a request and reply surface, not a message bus.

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

MCP is its own page: [the MCP server](mcp.md) says what it is, how to connect each coding agent, what every tool does, and how its lists, scopes and cut answers work. In short, every rpc is a tool named `<backend>_<method>`, served at `/mcp` (streamable HTTP), at `/sse` and over stdio with `ahto serve --stdio`.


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
| `ListAuthors` | `GET /v1/source/authors` | `repo`, `commit`, `path` (empty is the whole repository), `since`, `until`, `limit` (the most authors to answer; 0 is every author), `active_since` (RFC 3339; `active` in the answer counts the authors with a commit at or after it) | yes |
| `GetUpkeep` | `GET /v1/source/upkeep` | `repo`, `commit`, `path`, `as_of` (RFC 3339; empty is now) | no |
| `GetBlame` | `GET /v1/source/blame` | `repo`, `commit`, `path` (a file) | yes |
| `RunQuery` | `POST /v1/source/query` | `sql` (one `SELECT` or `WITH`), `limit` (rows, default 1,000, at most 100,000), `timeout` (default 10 s, at most 60 s) | no |
| `WatchSnapshots` | `GET /v1/source/snapshots/watch` | | no; a stream of published snapshots |
| `GetPulls` | `GET /v1/source/pulls` | `repo`, `numbers` (at most 50) | no; what GitHub says now ([setting](configuration.md#pull-request-states)) |
| `WatchPulls` | `GET /v1/source/pulls/watch` | `repo`, `numbers` (at most 50) | no; a stream of pull request states as they change |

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

A refused write answers `403` `permission_denied` for four different causes. Each carries an
`ErrorInfo` (domain `ahto`) in `details[0]` with its own `reason`, on REST, gRPC, Connect and
in the text of an MCP tool error (the same JSON body). A program tests the reason, never the
message; a `permission_denied` with no reason, such as a read refused to a member, is none of these.

- `folder_on_remote`: adding a folder (a path on the server's disk), listing folders
  (`ListFolders`) or adding a function from a folder, while the gateway accepts remote clients
  (`protocol.allow_remote`). Give a Git URL (or upload or fetch the function).
- `remote_write`: a write without the gateway's write token on a gateway that accepts remote
  callers (`protocol.allow_remote`) with sign-in off, whatever its listen address and wherever
  the caller is (ADR 0071). Turn sign-in on, or set `protocol.write_token` and send it.
- `write_token_required`: a write without the gateway's write token (`Ahto-Write` header) on a
  loopback gateway that has one. `ahto write-token` prints it.
- `write_token_invalid`: a write that sent a write token which is not the gateway's (the
  `Ahto-Write` header, or the `/ws` auth frame), on a gateway that has one, with or without
  `protocol.allow_remote`. No token sent keeps `write_token_required` (or `remote_write`). The
  message never repeats the token that was sent. A client that sends wrong tokens too often is
  refused with `resource_exhausted` and when to retry (see below); a correct token is never limited.

`GetInfo` also says which build answers: `channel`, `installed_by`, `build_origin`, `signer`, `api_level` and `capabilities` (the same values as `ahto version -o json`, with the range rule a client applies: [commands](commands.md#ahto-version)).

`api_level` is one integer, 1 today, raised by one only when behavior a client can see changes (a field removed or re-meant, a call changed); a new call, field or capability never raises it. `capabilities` is sorted and says what this gateway has on: the names the binary registers (`version-fields`, `upgrade`) and what its settings switch on, as it is at the call: `identity` (sign-in is served), `identity.sign_in.google` and `identity.sign_in.github` (that provider can sign people in now: its secret is mounted and the network's rules enable it; read on every call), `p2p.phone` (`p2p.phone.enabled` with `p2p.enabled`), `p2p.phone.agents` and `p2p.phone.terminals` (their own switches), `p2p.phone.may_type` (with the terminals: a shared tab may say whether the phone can type into it). A client uses a feature only when its name is in the list and ignores names it does not know. The rule is ADR 0082.

`GetInfo.keeps_request_record` is true when the gateway keeps its idempotency record on disk (see "Idempotency keys"), so a client may send a keyed write again after a lost connection.

`GetInfo.writes_need_token` is true when every change needs the write token: `protocol.allow_remote`
is on, sign-in is off and a write token is set. The gateway does not give its web app the token
there, so a client reads this field to ask the person for it before it offers a change. It is
the same condition the write check uses (`Gateway.WritesNeedToken`).

`GetSyntax` is the syntax tree of a source file in any [parsed language](parsing.md#languages)
(`go/parser` for Go, tree-sitter for the rest), one node per syntax node in preorder: its kind, its parent's index (`-1` for the root), depth, byte offsets and name.
It reads `syntax_nodes` when the parse stage stored the blob's nodes (`stored` is true),
else parses the file now; the two answers are the same node for node. A file over
`lake.parse.max_bytes`, or with more than 300,000 nodes, is refused with `FailedPrecondition`. The gateway reads or parses one tree
at a time and keeps trees that are not large; a call that gets no turn in 30 seconds is
answered `ResourceExhausted`. A file with syntax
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
A file over 1 GB is not read whole: `/raw`, the text in `GetFile` and `read_blob` refuse it and name its size. Its
entry, size and history are answered as for any other file; read its bytes from a clone with git.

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
  `total` counts every author, `limit` or not, and with `active_since` `active` counts those
  with a change at or after it, in the same call: a page that shows both numbers asks for
  `limit=8&active_since=...` and lists eight authors, not all of them. For the whole history
  of the default branch's head the call reads the kept list and walks no commits.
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
| `ListTasks` | `GET /v1/tasks` | tasks by folder, parent, depth, state, label, repository or assignee, paged; `folder` lists the project bound to that folder with its subtree, or answers a `hint` saying how to bind one |
| `GetTask` | `GET /v1/tasks/{id}` | one task with its path from the root, its links and its rollup |
| `GetTree` | `GET /v1/tasks/tree` | a subtree in rank order, to a depth, with each node's rollup |
| `AddTask` | `POST /v1/tasks` | a task under a parent, or a project; after or before a sibling |
| `UpdateTask` | `PATCH /v1/tasks/{id}` | the fields in `update_mask` |
| `MoveTask` | `POST /v1/tasks/{id}/move` | to another parent or place among siblings |
| `SetState` | `POST /v1/tasks/{id}/state` | the state, with evidence, a pull request or a reason |
| `CreateTaskIssue` | `POST /v1/tasks/{id}/issue` | files a GitHub issue for a task on request and links it; `AddTask` does the same with `issue_create` |
| `SyncIssues` | `POST /v1/tasks/sync-issues` | one pass of the issue sync: linked tasks and their GitHub issues kept in step |
| `AddLink`, `RemoveLink` | `POST /v1/tasks/{from_id}/links`, `.../links/remove` | `depends_on`, `relates`, `duplicates` |
| `AddComment` | `POST /v1/tasks/{task_id}/comments` | a comment, kept in the history |
| `RemoveTask` | `DELETE /v1/tasks/{id}` | a tombstone on the task and its subtree |
| `ListHistory` | `GET /v1/tasks/history` | the ops of a task or a subtree, newest first, paged |
| `ListNext` | `GET /v1/tasks/next` | ready tasks whose dependencies are done, by due day then rank; with none ready but tasks in backlog it answers a `hint` saying how many, since `PlanTasks` counts backlog tasks as open; `folder` scopes it as in `ListTasks` |
| `PlanTasks` | `GET /v1/tasks/plan` | the open tasks under a root fitted into days, and what does not fit, paged by day |
| `GetChain` | `GET /v1/tasks/chain` | the longest chain of open tasks by hours, each waiting on the one before |
| `ListLate` | `GET /v1/tasks/late` | open tasks past their due day, or planned to end after it, paged |
| `WatchTasks` | `GET /v1/tasks/watch` | a stream of new ops |
| `Export`, `Import` | `GET /v1/tasks/export`, `POST /v1/tasks/import` | the op log in the `ahto.task.v1` format; `lessons_withheld` says how many private lessons of roles are not in it, and a backup sets `include_private` (admin grant). Import checks the signature of every event that forgets a role's notes, and of every forgotten note; `left_out` says how many of those it did not take because no valid signature proves them, or because they are another node's notes. They never refuse the rest |
| `ClaimRole` | `POST /v1/roles/claim` | take a role of a project (the answer holds the lease token, once), or renew the lease with the token (120 s; renew at least every 30 s); refused with who holds it while another session's lease is live; an optional `parent` (`project/name`, must exist, no cycle, kept from the first claim) hangs the role under another |
| `ReleaseRole` | `POST /v1/roles/release` | give a role up (the holder only, with its token) |
| `TakeOverRole` | `POST /v1/roles/takeover` | the owner takes a role from a live holder, with a reason that the log keeps (admin grant) |
| `NoteRole` | `POST /v1/roles/notes` | one short line of the role's handoff log, from its holder with its token; secrets are masked; a log takes at most 20,000 lines, whoever holds the role, and then a note is refused with `role_full` |
| `ForgetRoleNotes` | `POST /v1/roles/forget` | forget every note of a role with a key, all kinds and versions, for good: the holder with its token, or the owner with `include_private` (admin grant). The answer says how many went, by kind; the words leave the store's file at the gateway's next start, and until then `GetRole` says since when they wait (`forgotten_in_file_since`). Backups and exports keep theirs |
| `GetRole` | `GET /v1/roles` | the holder, the lease and the log folded, for the next holder; a read-only caller sees the holder's name, the epoch and the lease times only; `children` lists the roles under it (holder, lease state, last note time), every descendant with `subtree=true`; with the holder's `token` the answer has the role's lessons (send it with `POST /v1/roles/read`, so it stands in no URL) |

A role is the seat of a long-running agent session in a project: one holder at a time, kept
with a lease, and a handoff log it writes for the next holder (RFC 0056, "A role with one
holder, a lease and a handoff log"). Its events are comment ops in the same log, so they export,
import and sync with the tasks; the role itself is no task and no list counts it. The same calls
are `ahto task role show|claim|release|takeover|note` and the MCP tools `task_get_role`,
`task_claim_role`, `task_release_role`, `task_take_over_role` and `task_note_role`.

**Lessons.** An entry of kind `lesson` is a rule for the role's later sessions: what to do (`text`, at
most 160 characters), when (`when`: the start of a session, a file glob, a command, a tool, a repeated
error) and its proof (`refs`). With the owner's sentence in `said` and the message it stands in as an
`ask` or `history` reference it is `active`; without, it needs a `test`, `commit` or `pr` reference and
stays `proposed`. A lesson is private to its role: only the holder's lease token opens it in `GetRole`,
and a new holder gets it with the claim. Every other answer (`GetRole`, `ListHistory`, `WatchTasks`,
`Export`) leaves lessons out and counts them in `lessons_withheld`; `include_private` answers them to
the admin grant, or with sign-in off on a gateway with `protocol.allow_remote`, to the write token. ahto keeps lessons and gives none by itself: the agent's client does
([RFC 0068](../atlas/rfc/0068-lessons-in-the-role-record.md)). `ClaimRole` answers `entry_kinds`, the
kinds this ahto takes, for a client that keeps its own copy of the log.

States are `backlog`, `ready`, `doing`, `review`, `done` and `dropped`. A rollup counts the
subtree below a task, not the task itself: total, done, dropped, hours and the latest due day.

**Folder scope.** A task's `folders` are the absolute folders it is about, usually set on a
project as its working folders (`AddTask` with `folders`, or `UpdateTask` with the mask path
`folders`). They are stored cleaned, without a trailing slash; a relative path is
`INVALID_ARGUMENT`. `ListTasks` and `ListNext` with `folder` find the task whose `folders` hold
the longest path that is the folder or a folder above it, by whole path segments (`/a/b` holds
`/a/b/c`, not `/a/bc`), and list that task and its subtree. `folder` takes no `parent_id` or
`roots`. When no task is bound, the answer is empty and its `hint` says how to bind one. An agent
passes its working folder first, so another project's open work never hides its own.

**Guards.** A write that breaks a rule answers `FAILED_PRECONDITION` with a `Refusal` detail
naming the guard: `dependencies_done` (doing while a dependency is open), `open_children`
(done while a child is open), `evidence` (done with no evidence and no pull request) and
`reason` (dropped, or leaving done, without one). These four are skipped by a
`force_reason`, which the op keeps with the guards it skipped. `move_cycle`,
`dependency_cycle`, `missing`, `state` and `parent_closed` (an open task added or moved under a done or dropped parent) keep the tree whole and cannot be forced. Over REST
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
again, so importing twice adds nothing. An import does not prove who wrote an entry: import only
files you trust.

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
  write_token: ""               # required in the Ahto-Write header on every write with sign-in off.
                                # Empty: minted once (256 bits) and kept under the data dir; `ahto write-token`
                                # prints it. One you set should be 32 characters or more; a
                                # shorter one is logged as a warning at start, not refused
  trusted_proxies: ""           # off. Socket addresses (IP or CIDR, comma separated) of a proxy in
                                # front of the gateway: what arrives from them is never a local
                                # caller. It opens no write; see "Writes on a gateway open to the
                                # network". AHTO_PROTOCOL_TRUSTED_PROXIES
  sign_in_peers: ""             # off. Socket addresses (IP or CIDR, comma separated) of a container
                                # bridge: a request from them with a loopback Host and no forwarding
                                # header may use /signin/begin and /signin/callback only. Give the
                                # one gateway address (172.17.0.1); a range is refused. Needs allow_remote. AHTO_PROTOCOL_SIGN_IN_PEERS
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
    # File text comes from source GetFile (with /raw and explain_symbol's section=code, which
    # are refused with it), GetSyntax and Search.
    allow: ["base.*", "orders.*"]
    deny: ["orders.OrderService.Purge"]

  streams:                      # how much of a stream MCP, JSON-RPC and GraphQL collect
    max_items: 100              # and at most 32 MB, for all calls of a batch together; GraphQL 8 MB, 50 calls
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
    tester: {requests: {per_second: 200, burst: 2000}, calls: {per_second: 200, burst: 2000}}  # off unless set: a signed-in read-only person, per person and never per address
    global: {per_second: 1000, burst: 2000}     # rpc calls of all clients together
    streams: 8                                  # open long-lived streams (Watch* and Run, see Rate limits) one person (or one client) holds at once
    wrong_token: {per_second: 0.083, burst: 5}  # wrong write tokens, per client
    idempotency: {ttl: 24h, key_ttl: 168h, max_bytes: 67108864, max_keys: 1000000, settle_window: 30s}
```

Keep the TLS key outside the repository; the config holds only its path.

### Writes on a gateway open to the network

With `protocol.allow_remote` on and sign-in off, every write (a call that is not read-only) needs
the gateway's write token, `protocol.write_token`, in the `Ahto-Write` header (on `/ws`, in the
auth frame). This holds whatever the listen address is and wherever the caller is: a loopback
listen address behind a proxy on the same machine, a caller on this machine, and a proxy named in
`protocol.trusted_proxies` all need the token. A loopback socket cannot tell a local program from a
proxy that forwards every visitor, and the gateway cannot see whether a proxy checked who its
callers are. A write without the token fails with `PermissionDenied`, reason `remote_write`, and
says how to fix it: turn sign-in on, or set `protocol.write_token` and send it. It holds on REST,
gRPC, MCP, WebSocket and MQTT. A call with `include_private` (a role's lessons) needs the token too,
with the same reason. Other reads, a signed-in gateway and a gateway without `allow_remote` are
as before. With no `protocol.write_token` set, `ahto serve` mints one at the first start and keeps
it at 0600 under the data dir, as for a loopback gateway; `ahto write-token` prints it (in a
container, `docker exec <name> ahto write-token`). The web app the gateway serves is not handed
the token, so it asks for it: a refused write opens a small prompt with a password field (the
refusal's words, "Use token", Cancel), and Settings > Security has a row "Write token for this
browser tab" with the same field, "Held for this tab" or "None held", and "Forget". The token is
kept for that tab only (tab memory and `sessionStorage`), so a reload keeps it, a new tab does not
have it and closing the tab forgets it. It is sent only in the `Ahto-Write` header (the `/ws` auth
frame for the socket) and is never shown, put in an address, `localStorage`, a log or the bug-report
text. A token the gateway refuses is forgotten at once. The page does not repeat a refused write: enter
the token, then repeat the change. The field is not offered on a public gateway.
`function.Test` is read-only (it keeps nothing) but runs the module the caller sends, so on
such a gateway it needs the token too; a public gateway refuses it either way.

A program that builds the gateway without the CLI (`protocol.New`) and gives it no write token
does not start while it lists a write rpc: the start fails and names the open rpcs and the fixes
(set `protocol.write_token`, turn sign-in on, or deny every write rpc in `protocol.rpcs.deny`). A
built-in `function.Call` counts as a read.

Which caller is on this machine (`Caller.Loopback`, which a backend reads as `ahto-loopback`:
the settings service and a local agent run) comes from the socket. The `Host` and `Origin`
headers can only take it away, never give it. A request that carries `Forwarded`, any
`X-Forwarded-*` header, `X-Real-IP` or `CF-Connecting-IP` came through a proxy and is not on this
machine. A gateway behind any proxy, on this machine or not, must set `protocol.allow_remote`:
without it such a request is refused. With `allow_remote` a request whose socket address is in
`protocol.trusted_proxies` is not on this machine either, and a loopback socket counts only when
the request also carries the write token (the `ahto` command on this machine reads it from the
data dir and sends it), because a proxy on this host that adds no forwarding header connects
from loopback too. Listing `127.0.0.1` in `protocol.trusted_proxies` takes locality from every
program on this machine as well, the `ahto` command included, so an agent run on this machine
from the command line is then refused; a proxy that adds a forwarding header needs no entry.
Identity's lease check and the redeeming of an `ahto ui` one-time code look at the socket alone
(a loopback socket with no forwarding header, not a listed proxy). See
[ADR 0071](../atlas/adr/0071-a-gateway-open-to-the-network-with-sign-in-off-refuses-writes-from-other-machines.md).

### Rate limits

Each limit is a token bucket. A client may make `burst` requests or calls at once, and
then `per_second` more each second. `off: true` turns a limit off. A client over its limit
gets:

- 429 with `Retry-After` and `too many requests` (or `too many calls`) over HTTP,
- a `resource_exhausted` error over JSON-RPC, GraphQL, WebSocket, MQTT and MCP.

A signed-in person who may only read (a tester, [identity](identity.md#give-a-tester-a-key)) can be
counted by person and never by address, at `protocol.limits.tester` (`requests` and `calls`). It is off
until the gateway sets any of it; a field left out of a set tester is ten times the client's, and it is off
when the client's is off. `global` still caps their calls with everyone else's. A revoked, ended or
unknown session is limited as a visitor. WebSocket calls take the tester rate and ask again for each call;
MQTT calls stay at the client rate.

`protocol.limits.tester_proxy` (`header`, default `X-Ahto-Tester`, and `secret_file`) is the temporary
[tester link](identity.md#temporary-tester-link-demo): a request whose socket peer is this machine and whose header
equals the secret in `secret_file` (32 characters or more, read once at start, compared in constant time, never
logged or echoed) takes the tester rates, counted per client address so one tester cannot use up another's. Any
other request, from any peer, with a wrong or no header keeps the tier it had. Setting `secret_file` turns the tester
tier on, for everyone on that gateway: a signed-in tester (`Options.Tester`) gets the tester rates too, as intended. Unset, nothing changes.

Wrong write tokens have their own limit (`protocol.limits.wrong_token`, 5 at once, then one
every 12 seconds, per client). The token is compared first, in constant time: a correct token
is never limited, takes nothing from this budget and is not delayed, so clients behind one
address cannot lock each other out, and nobody can lock an operator out on purpose. Only a
wrong token takes from the budget; when it is empty a wrong token is refused with
`resource_exhausted`, `too many wrong write tokens` and the seconds to wait (`Retry-After` on
REST and gRPC). A wrong token is never logged or echoed.

What this limit does and does not do: it slows the noise of wrong tokens and keeps their
refusals to a trickle in the logs. It does not cap guesses. Every request still gets a right or
wrong answer (a correct token passes at once), so a client that rotates addresses, or that you
do not limit, can keep guessing. The protection against guessing is the length of the token and
the per-request limits. The token `ahto serve` mints is 32 random bytes, 256 bits, written as 64
hex characters. A token you set yourself (`protocol.write_token` or `AHTO_WRITE_TOKEN`) is only
as strong as you make it: use 32 characters or more of random text. At start the gateway logs a
warning when a configured token is shorter than 32 characters. It does not refuse it, so no
running install breaks; the warning never shows the token.

A client is the address that connects. When that address is loopback, as behind a reverse
proxy on the same host, the client is the first of `CF-Connecting-IP`, `X-Real-IP` and the
last `X-Forwarded-For` hop. An IPv6 client is its /64. A call from this machine with none
of those headers is never limited, so the web app and `ahto` commands on your own machine
are not slowed.

`streams` counts only long-lived streams: the rpcs that set `(ahto.options.v1.long_lived)` in their
proto. They are `Run`, `WatchRun` and `Dispatch` (agent), `Watch` and `WatchStatus` (base),
`WatchSnapshots`, `WatchSyncJobs` and `WatchPulls` (source), `WatchRuns` (function), `WatchPeers` (p2p),
`WatchTasks` (task) and `WatchAgentTraffic` (debug). A stream that ends by itself, such as
`StreamQuery`, `StreamHistory` or `StreamFindings`, is not counted: a page opens many of those
at once, and the call limit bounds them. A test fails when a stream named `Watch*`, `Follow*` or
`Tail*` does not set the option, so a new long-lived rpc cannot slip past the limit.

Behind a proxy, the proxy must set or overwrite `CF-Connecting-IP`, `X-Real-IP` and
`X-Forwarded-For` (not pass the visitor's own values through). The gateway reads them only when
the connecting socket is loopback, whatever `protocol.trusted_proxies` says, and trusts them
as given. If the proxy leaves a visitor's header in place, that visitor can rotate addresses to
get a fresh wrong-token budget each time, or name another client's address and spend that
client's budget. A correct token is never affected by any of this. A proxy on another machine
is the client: its address is the one the gateway sees, so all its visitors share one budget.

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

- The same key and the same request again within `ttl` return the first answer, also after the gateway restarted. Over REST and gRPC the answer carries `Idempotency-Replayed: true`.
- The same key with another request answers 400.
- The same key while the first call still runs answers 409 (`aborted`). Retry it later.
- A call the service refused before it acted (`invalid_argument`, `not_found`, `permission_denied`, `failed_precondition`, `unauthenticated`, `resource_exhausted`, or any answer with a retry delay) keeps nothing, so a retry runs it again. A call that ended in any other way (a deadline, a caller who left, `unavailable`, `internal`, `unknown`) may have applied its change: its key stays used until `key_ttl`, and a repeat gets `failed_precondition` with reason `operation_outcome_unknown` and is not run again. Read the state; if the change is missing, repeat it with a new key.
- A key belongs to the client and the signed-in person that sent it, so two clients never share one. With sign-in off the scope also holds a keyed hash of the write token the call sent (`Ahto-Write`), so two callers behind one address with different tokens do not see each other's answers. Callers behind one address with the same token still share keys; turn sign-in on to separate them.
- A key covers one call. A JSON-RPC batch makes several, so the second call under the key is refused.
- A bad key in a WebSocket or MQTT call is refused with `invalid_argument`. A WebSocket call that names a binary `format` takes no key.
- The kept answer is the same body. An answer over JSON-RPC, GraphQL, MCP, WebSocket or MQTT has no replay marker.

#### The CLI sends keys

The `ahto` commands that call a gateway over gRPC send a key on every write (every rpc the gateway does not mark read-only, the same table it uses to decide which calls are keyed) and none on a read. The key is 128 random bits made once per call, never derived from the request. A keyed write is tried up to 3 times in all, about 250 ms then 500 ms apart (each pause is cut by a random share of up to half, so clients that failed together do not come back together), with the same key. The gateway's own "still reading, ask again" answer (`Unavailable` with a retry delay) is always tried again. Any other `Unavailable` (a dropped or reset connection, a proxy's 502, 503 or 504) is tried again only when the gateway says it keeps the request record on disk: `GetInfo.keeps_request_record`, true for `ahto serve`, which the client asks once, at its first keyed write on a connection. Then a repeat of a write the gateway already took gets the first answer (`replayed`), or `operation_outcome_unknown` rather than a second run, also across a restart. Run it again with the same key and the answer is the first one for 24 hours (`ttl`); the key itself is remembered for 7 days (`key_ttl`); both are settable (`protocol.limits.idempotency`, below), and past `ttl` a repeat is `answer_expired`, not a second run. **An older gateway** (from before the stored record), a gateway that keeps the record in memory only (any gateway but `ahto serve`, and `ahto light`), and one that does not answer `GetInfo` do not say it, so the client does not send such a write again: a reset followed by a restart of that gateway would apply it twice. The call ends at once with `Unavailable` and the message `the gateway did not answer; the change may or may not have been applied (Idempotency-Key <key>)`; the `ahto` command adds `To be safe, run it again with --idempotency-key <key> (if the gateway restarted, check the result first)` and exits non-zero, and against such a gateway the same key is answered again only while it has not restarted. The answer to `keeps_request_record` is cached per connection, so a gateway rolled back to an older build, or whose data folder is replaced, behind a live client keeps the wider retry until the client redials. The same words and code (`Unavailable`, also when the three tries run out against a gateway that keeps the record) reach a Go SDK caller; the key is in the error's `ErrorInfo` detail (`clientidem.OutcomeKey`). A refusal (`PermissionDenied`, `InvalidArgument`, `FailedPrecondition`, `AlreadyExists`, `Unauthenticated`, `ResourceExhausted`) and `Aborted` are final. Streams carry no key and are not tried again. `--idempotency-key` or `AHTO_IDEMPOTENCY_KEY` sets the key for a script. A command that makes several keyed writes sends the key you gave on the first and, on the nth (n from 2), the hex SHA-256 of `<key>/<n>`, so no write is refused as a reused key and running the same command again replays every write. The ordinal counts the writes in the order the command makes them. The Go SDK, [`sdk/go/client`](../sdk/go/client), is the same code: it sends the key, retries (3 tries, the same rule) and reads `replayed` the same way, and takes a key of the caller's own (`client.NewCall`). The TypeScript SDK, [`sdk/ts/client`](../sdk/ts/client), follows the same rules over any Connect transport (`idempotent(transport)`, `newCall`), and reads which calls are keyed from a table generated from the gateway's own rule (`sdk/ts/client/keyed.gen.ts`).

When the gateway answers again the CLI prints `already applied; showing the first result` on stderr and adds `"replayed": true` to `-o json` output; a key still running says `the same request is still running; try again shortly`, and a key used for another request says `this key was used for a different request; use a new key`. Neither the key nor the write token is logged or printed, also with `--log-level debug`.

Reads and streams ignore the key, and so do the sign-in service and calls that carry a secret: no row is ever written for them.

Of `ClaimRole`, `TakeOverRole`, `ReleaseRole` and `NoteRole` the gateway keeps the key and not the answer, because a role's record is private to the role. A repeat gets `failed_precondition` with reason `answer_expired`, which means that the first call was applied: a note is written, and nothing is written twice. Who lost the answer of a claim waits until the lease lapses (at most 120 s) and claims again with a new key. Answers an older ahto kept for these calls are cleared when the gateway starts, and every record file from before is written anew once, also one that shows no such answer now, because one that aged out can have left its bytes. None stay in it. That one start can take some seconds longer (6 s for a full record); a new file is not written anew. If it fails, on a full disk say, the gateway starts all the same, logs a warning and tries again at the next start.

#### The record survives a restart

The record is a table in a DuckDB file of its own, `protocol/requests.duckdb` in the data folder (`protocol.limits.idempotency.path` moves it). Only `ahto serve` keeps the file; any other gateway keeps the record in memory, and so does `ahto light`, which has no DuckDB: there a restart loses the record (the same rules run over the in-memory table). A program that embeds the gateway gives it a table with `protocol.Options.Records` (`record.NewMemory` or the stored `record/duck`). The record is local: it is never exported, never sent to a peer and never in a backup. The scope of a key is the client address, the signed-in person (or, with sign-in off, a keyed hash of the write token the call sent) and the key, hashed together. A rotated write token is a new scope: a key sent again with the new token runs as new. Callers that send no token (loopback, sign-in off) share one scope, and callers on loopback with no signed-in person share one caller bucket (`max_keys_per_caller`), because their client address is the same. The scope holds the client address, so a signed-in person who retries from another address has a new scope and the retry runs as new. The key that hashes the token (HMAC) is kept in the same database file as the scope hashes (table `request_meta`), so anyone who can read that file can test a guessed token against the scopes: a configured write token must be long and random (at least 128 bits), never a short word. Keep the data folder private to the gateway's user. A row is written `pending` before the call runs and `done` only after the call succeeded, so a row is `done` only if the change happened.

If the gateway stops after the change and before the row is settled, the next process finds a `pending` row from an older start. A repeat of that key then gets:

- `aborted` (try again shortly) during `settle_window` after the start (30 s);
- after it, `failed_precondition` with reason `operation_outcome_unknown`: nothing can say whether the change happened. Read the state; if the change is missing, repeat it with a new key. The same key keeps this answer until `key_ttl`, so a blind retry cannot apply twice.

`ttl` (24 h) is how long the first answer is kept; `key_ttl` (7 days) how long the key is remembered after that. After `ttl` a repeat gets `failed_precondition` with reason `answer_expired`: the call was applied, its answer is gone, and it is not run again. Both accept `forever`. `ttl` must not be longer than `key_ttl`: a key forgotten while its answer is kept would let the call run twice, so the gateway refuses to start with such settings. `max_bytes` caps the kept answers, oldest first; their keys stay. An answer larger than a sixteenth of it is not kept (a repeat is `answer_expired`). The record holds at most `max_keys` keys (default 1,000,000). A row costs about 340 bytes on disk (measured 341 at 50,000 rows, 2026-12-11), so a million keys is about 340 MB (`max_keys: 10000000` is about 3.4 GB), plus up to `max_bytes` of answers. No key inside `key_ttl` is ever evicted to make room, because it is what stops a second apply: when the record is full of such keys, a call with a new key is refused with `resource_exhausted` until some age out (rows past `key_ttl` are removed hourly and, at most once a minute, when the record is full). With `key_ttl: forever` no key ever ages out, so once the record holds `max_keys` keys every keyed write with a new key (the CLI sends one on every write) is refused with `resource_exhausted` until you raise `max_keys` in the settings file and restart the gateway, or set `key_ttl` to a duration; the refusal says the record never clears and names `max_keys`, and the gateway logs a warning at start for `key_ttl: forever`. One caller cannot fill the record: each caller (the signed-in person, else the client address) may hold `max_keys_per_caller` keys (default a quarter of `max_keys`); a caller over its share is refused with `resource_exhausted` and other callers are not affected. When the record passes 80 percent of `max_keys` the gateway logs one warning (`request record: over 80 percent of ...max_keys`), and `RecordStats` reports it. A call the gateway lost track of (a deadline, `internal`) keeps its row until `key_ttl` like any other, and after a restart a repeat of it is `operation_outcome_unknown`. Upgrading adds the table to the data folder and starts with an empty record; a downgraded binary ignores it.

## Extend the gateway from Go

The repository root holds no `main` package, so the module can be imported. A
program extends the gateway through `protocol.Options`:

```go
g, err := protocol.New(ctx, settings, protocol.Options{
    // A gRPC service served from inside the process, with no port.
    Local: []protocol.Local{{Name: "orders", Desc: &ordersv1.OrderService_ServiceDesc, Impl: &orders.Service{}}},
    // A surface of your own. A built-in name replaces that surface.
    Surfaces: []protocol.Surface{protocol.NewInvokingSurface("hello", "/hello", func(g *protocol.Gateway) http.Handler {
        return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
            rpc, _ := g.Lookup("orders.ListOrders")
            req, _ := protocol.Decode(rpc, nil)
            out, _ := g.Call(r.Context(), "hello", rpc, req)
            _, _ = w.Write(out)
        })
    })},
})
```

A surface that does not call an rpc through `Gateway.Call` or `Invoke` says which rpc each of
its routes reads, with `protocol.NewRoutedSurface(name, path, route, handler)`: with sign-in on
the gateway authorizes that rpc for the request before the handler runs, as it does for REST,
and the handler serves the request it was authorized for (`protocol.Authorized`).
`NewInvokingSurface` marks a handler whose every call goes through `Call` or `Invoke`, and
`NewPublicSurface` one that answers the same to everyone. A surface made with `NewSurface`
declares nothing, so it is not served (403) while sign-in is on.

A service with its own settings embeds the base `config.Config` in its struct and loads it
with `config.Load`, so it gets the same layers.

