---
kind: rfc
number: 2
title: Protocol gateway and base protos
status: draft
date: 2026-11-23
public: false
summary: "ahto serve is a local gateway with no authentication: every rpc of every registered gRPC backend is an MCP tool and a REST route, built from proto descriptors; proto/ holds the base protos."
---

# Protocol gateway and base protos

## What was asked

Owner, 2026-11-23: "we need protocol and base protos fully implemented into this system. One
thing tho, this should not use authentication. Idea is that you locally start and connect mcp
to your whatever needed". The message pointed at two crates of a private Rust codebase: a
protocol gateway and its generated proto code. The same day: "always make sure that we use
latest up to date packages from go".

## What was found (read 2026-11-23)

- The Rust gateway is 19,203 lines. It has eight surfaces (REST, MCP, WebSocket, multiplexed
  WebSocket, MQTT, GraphQL, gRPC passthrough, server-sent events) over one core: it reads proto
  descriptors, binds a request to a message and forwards it over gRPC to a backend.
- Its protos are 42 packages with 816 rpcs; 693 carry a `google.api.http` rule and 16 are
  streaming. They are private. Nothing in that codebase is called "base protos" and no shared
  base package exists.
- Much of the gateway keys on a verified caller: principal, scopes, the MCP guard and OAuth
  metadata, metering, stream leases, client version policy. The backends authorize on a
  header the gateway signs.
- Go libraries, latest on proxy.golang.org on 2026-11-23: `google.golang.org/protobuf`
  v1.36.12, `google.golang.org/grpc` v1.85.0, `github.com/modelcontextprotocol/go-sdk` v1.8.0,
  `google.golang.org/genproto/googleapis/api` v0.0.0-20261118221215-c8830f628b3f; buf 1.75.0,
  protoc-gen-go 1.36.12, protoc-gen-go-grpc 1.6.2.

## What was decided, and why

1. **"Base protos" is the proto foundation of this repo**: a `proto/` tree with buf, the three
   `google/api` files (from googleapis, Apache-2.0), Go code generation, an embedded
   descriptor set, and one new package, `ahto.base.v1`. The private packages are not copied:
   this repo is public. This reading is an assumption; the question could not be put to the
   owner at the time.
2. **Two surfaces now: MCP and REST with server-sent events.** They cover the stated use
   (start locally, connect an MCP client). The others sit on the same core and are not built.
3. **No authentication, and nothing that depends on a caller.** No token is read; no identity
   header is sent to a backend. Principal, scopes, the MCP guard, metering, leases and client
   policy are left out. The existing Rust services expect the signed header, so they are not
   a target of this gateway.
4. **Local by default.** `listen` defaults to `127.0.0.1:8080`. A non-loopback address fails
   validation unless `allow_remote` is true. Without it, a request whose `Host` or `Origin`
   is not loopback gets 403: a page on another site can otherwise reach a loopback server
   through the browser (DNS rebinding, cross-site requests). This is not access control.
5. **Descriptors drive everything.** A backend is described by gRPC reflection (default), a
   descriptor set file, or the embedded set. No Go code is generated per backend.
6. **One call path.** REST and MCP both go through `Gateway.Invoke`, which writes one log line
   per call: surface, backend, rpc, tool, code, items, duration. Arguments and answers are
   never logged.
7. **The official MCP Go SDK** serves `/mcp` (streamable HTTP, stateless, JSON answers), so
   the protocol version handling is not ours.
8. **Dependencies stay at the latest release.** Every direct module is checked against the
   proxy before a commit.

## What was built

- `proto/`: `buf.yaml`, `buf.gen.yaml`, `google/api/{http,annotations,httpbody}.proto`,
  `ahto/base/v1/base.proto` (`BaseService`: `Ping`, `GetInfo`, `ListServices`, `Watch`).
- `src/pb/`: generated Go, `descriptor.binpb` (embedded), `Files()` and `ParseFiles()`.
- `src/base/`: `BaseService` in the process, registered as backend `base` on an in-memory
  connection, so the gateway works with no config.
- `src/protocol/transcode/`: path templates, request binding (path, query, body), JSON Schema
  per message, the rpc table.
- `src/protocol/`: `Settings` (`protocol:` config section), the backend registry, `Invoke`,
  the REST router with `/healthz` and `/readyz`, the MCP server, `Problem` errors, `Serve`.
- `cli/`: `Settings` (the base config plus `protocol`), commands `serve` and `mcp-tools`.
- mise: tools buf, protoc-gen-go, protoc-gen-go-grpc; tasks `proto`, `proto:lint`,
  `proto:check` (regenerates and fails if `src/pb` changed); `check` runs the last two.

Behaviour worth knowing:

- A tool is `<backend>_<method in snake case>`. Its description is the proto comment, its
  input schema comes from the request message, and a GET route marks it read-only. Config can
  override title, description and hints, and allow or deny tools by glob.
- An rpc without a `google.api.http` rule is still an MCP tool; it has no REST route.
- A server stream over MCP is collected into `{items, truncated, reason}` up to
  `max_stream_items` (default 100) or `stream_timeout` (default 10 s).
- A failed tool call is a tool result with `isError` and a `Problem` body, not a protocol error.
- JSON uses proto field names. All integer kinds map to JSON Schema `integer`.
- Two backends can serve the same REST path; the first registered one answers it. MCP tools
  are told apart by the backend prefix.

## Proof (2026-11-23, macOS arm64, Go 1.27.4)

- `mise run ci` exits 0: format, tidy, module verify, buf lint, proto check, vet,
  golangci-lint (0 issues), tests with the race detector, govulncheck (no vulnerabilities),
  gitleaks, build.
- Tests: REST unary, errors (400, 403, 404, 405) and SSE; MCP through the SDK client (list,
  call, overrides, deny, stream collection, both limits); a second backend read through gRPC
  reflection, one from the embedded set and one that is down (`/readyz` 503); settings
  validation; `mcp-tools`; `serve` refusing `0.0.0.0` without `allow_remote`. The gateway
  tests passed 30 times in a row with the race detector.
- By hand: `ahto serve`, then `claude mcp add --transport http` and `claude mcp list`
  reported the server connected, with no credentials.
- `go list -m -u` shows no direct dependency behind. 16 modules in the wider module graph
  (pulled by grpc and others, not in `go.mod`, not built into the binary) have newer releases.

## Not built, and limits

- WebSocket, multiplexed WebSocket, MQTT, GraphQL, gRPC passthrough. (OpenAPI and JSON-RPC
  were added later the same day; see "Addition: rpc catalog".)
- TLS to backends or on the listener; any authentication or per-caller limit.
- Client-streaming and bidirectional rpcs are skipped.
- Reflection v1 only. A backend's descriptors are read once; a backend that changes its
  protos needs a gateway restart. A backend that was down at start is retried on later
  requests.
- A connection that was never used counts as ready until its first call.
- No CI workflow. Not run on Linux. A tool call from inside a Claude Code session was not
  made; only the connection was checked.

## Addition: rpc catalog, policy, surfaces, in-process services, JSON-RPC, OpenAPI (2026-11-23)

### What was asked

The owner asked whether the protocol supports "API, REST-API, JSON-RPC and stuff like that
so it can be easily extended by other services", then "plan the RPCS better please", then
"Build it" for the six-part plan below.

### What was found (read 2026-11-23)

- REST and MCP each walked the rpc table themselves; MCP had its own stream collection and
  its own allow and deny lists; REST had none. There was no name for an rpc other than the
  MCP tool name, and no way for a program to add a surface or a service without a port.
- JSON-RPC 2.0 (jsonrpc.org/specification): error codes -32700, -32600, -32601, -32602,
  -32603; -32000 to -32099 are for the server; a call with no `id` is a notification; a
  batch is an array and an empty one is an invalid request.
- OpenRPC 1.3.2 (spec.open-rpc.org) names `rpc.discover` as the method that returns the
  document. OpenAPI 3.1.0 (spec.openapis.org) takes JSON Schema 2020-12, which is what
  `transcode.Schema` already writes.

### What was decided, and why

1. **One catalog.** An rpc is `<backend>.<Service>.<Method>`. `<backend>.<Method>` works
   when it is unique in the catalog, and the MCP tool name works too. `Gateway.Rpcs` lists,
   `Gateway.Lookup` finds by any of the three. Two rpcs with the same canonical name stop
   the load.
2. **One call path.** `Gateway.Call(ctx, surface, rpc, message)` answers JSON; a server
   stream is collected into `{items, truncated, reason}` under `protocol.streams`.
   `Decode` is separate so a surface can tell bad input from a failed call. REST unary, MCP
   and JSON-RPC use it; REST streams keep `Invoke` because they send events as they come.
3. **Policy for every surface.** `protocol.rpcs.allow` and `.deny` are globs over any of the
   three names. A refused rpc is removed from the catalog, so it is a 404 on REST, absent
   from MCP, -32601 on JSON-RPC and absent from both documents. `protocol.mcp.allow` and
   `.deny` stay and narrow MCP only. `protocol.streams` (100 items, 10 s) is the limit;
   `mcp.max_stream_items` and `mcp.stream_timeout` override it for MCP when set.
4. **Surfaces are a plug-in point.** `Surface` is a name, a default path and a handler.
   The four built-in ones are made the same way a program's own are (`Options.Surfaces`; the
   same name replaces a built-in one). `protocol.surfaces.<name>.enabled` and `.path` turn
   one off or move it. A path ending in "/" takes everything below it.
5. **In-process services.** `Options.Local` takes a gRPC `ServiceDesc`, its implementation
   and a name. All of them share one in-memory listener. `base` is now registered this way,
   so there is one code path. A local name cannot repeat or equal a configured backend.
6. **JSON-RPC at `/rpc`.** POST only. Single calls, batches of up to 50 run in order,
   notifications (204 when nothing is to be answered). `params` is an object or absent.
   A failed call is -32000 with the `Problem` in `data`. `rpc.discover` returns OpenRPC.
7. **OpenAPI at `/openapi.json`.** One operation per `google.api.http` route, with the REST
   mount path as prefix; path variables, query parameters for top-level scalar fields the
   path and body do not fill, the request body, the answer (`text/event-stream` for a
   stream) and the `Problem` as the default response.

### What was built

- `src/protocol/catalog.go` (`Rpcs`, `Lookup`, `Decode`, `Call`, `Collected`), `surface.go`
  (`Surface`, `NewSurface`, `Surfaces`), `jsonrpc.go` (handler, `OpenRPC`), `openapi.go`
  (`OpenAPI`, handler).
- `config.go`: `Policy`, `Streams`, `SurfaceSettings` and their validation. `registry.go`:
  `Options.Local`, `Options.Surfaces`, the name table, policy at load. `transcode/rpc.go`:
  `Name` and `Short`.
- Folded: the MCP allow and deny matcher is now `Policy.Allows`; the MCP stream collector is
  now `Call`; the base service's own registration is now the `Local` path. `http.go` mounts
  surfaces instead of naming them.
- No new module. `go list -m -u` on 2026-11-23 shows no direct dependency behind.

### Proof (2026-11-23, macOS arm64, Go 1.27.4)

- `mise run check` exits 0.
- The earlier tests pass. One line in them changed: the type `collected` is now the exported
  `Collected`.
- New tests (`src/protocol/catalog_test.go`): the three names and the name clashes of local
  services; `protocol.rpcs` on REST, MCP, JSON-RPC and the OpenAPI document, with an
  MCP-only deny on top; stream limits with the MCP override; a custom surface, a disabled
  one and a moved one; a second in-process service on REST, MCP, JSON-RPC and OpenAPI;
  JSON-RPC single, batch, notification, each error code, a stream, `rpc.discover`, the
  loopback guard; the OpenAPI document lists every route once.
- By hand: `ahto serve`, then `curl` of `/rpc` (a call and `rpc.discover`) and
  `/openapi.json` answered.

### Not built, and limits

- WebSocket, MQTT, GraphQL, gRPC passthrough, TLS, authentication: still out.
- The OpenAPI and OpenRPC documents were not run through an external validator; the tests
  check their structure only. Nested message fields are not listed as query parameters.
- A batch runs its calls one after the other. JSON-RPC has no streaming; a stream is
  collected.
- A local service's proto comments reach the tool descriptions only when `Local.Files`
  carries source info; the default (the Go registry) has none.
- `cli` does not yet have a flag or command that adds a `Local` or a `Surface`; that is for
  programs that import the module.

## Addition: WebSocket, GraphQL, MQTT, gRPC passthrough, TLS, CI, validation (2026-11-23)

### What was asked

The owner asked (2026-11-23) to finish everything the last report listed as not done,
without questions, and to commit and push straight to `main` because this is a prototype.
The list: the untested catalog cases, nested query parameters, TLS, WebSocket, gRPC
passthrough, GraphQL, MQTT, a CI workflow and validation of the generated documents.
Authentication stays out, as ruled before.

### What was found (read 2026-11-23)

- Go 1.27 `net/http` serves HTTP/2 without TLS through `http.Protocols`
  (`SetUnencryptedHTTP2`), so gRPC and HTTP/1 share one plaintext port with no extra module.
- `grpc.UnknownServiceHandler` lets a `grpc.Server` with no registered service take every
  method, and `grpc.Server.ServeHTTP` runs it under `net/http`.
- `github.com/coder/websocket` v1.8.15, `github.com/graphql-go/graphql` v0.8.1 and
  `github.com/mochi-mqtt/server/v2` v2.7.9 are the latest releases on proxy.golang.org.
- mochi-mqtt: an `OnPublish` hook that returns `packets.CodeSuccessIgnore` acks the publish
  and hands it to no subscriber; a broker can take a connection made elsewhere with
  `EstablishConnection`; an inline client publishes without the ACL check.
- govulncheck flagged GO-2026-6278 in `github.com/gorilla/websocket` v1.5.0, which
  mochi-mqtt requires. v1.5.3 fixes it.
- One in-process `grpc.Server` takes a gRPC service name once; a second registration ends
  the process (`log.Fatal` inside grpc-go).
- `github.com/pb33f/libopenapi-validator` v0.16.5 (with `libopenapi` v0.44.0) checks a document against the OpenAPI 3.1
  schema from Go.

### What was decided, and why

- All surfaces stay on one port. A request with HTTP/2 and content type `application/grpc`
  goes to the gRPC surface; everything else goes to the router. One address is simpler for a
  local tool than one port per protocol.
- gRPC passthrough finds the method in the catalog, so `protocol.rpcs` holds there too. An
  unknown or denied method answers `Unimplemented`, the same as a server that does not have it.
- WebSocket frames are JSON with a client-chosen id, so many calls share a connection.
  Streams are sent as they come and are not cut by `protocol.streams`; `cancel` ends one.
- GraphQL: rpcs whose first binding is GET are queries, the rest are mutations. Field names
  are the tool names, which are already unique and valid GraphQL names. Types are built from
  the descriptors; no subscriptions, because a stream already has SSE and WebSocket.
- MQTT is a request and reply surface, not a message bus: clients write only `rpc/<name>`,
  requests are not fanned out, retained messages are off. It runs over WebSocket on the same
  port; a raw TCP listener would be a second port.
- TLS is two file paths. Both or neither; one alone fails validation.
- A second local service with the same gRPC service name is refused with an error when the
  gateway is built, instead of ending the process.
- The OpenAPI document is validated in the test suite, not by a one-time manual run, so the
  check repeats on every gate. The Node validator (Redocly) was not run: the session was not
  allowed to run `npx`.
- `gorilla/websocket` is raised to v1.5.3 as an indirect requirement.
- CI runs `mise run ci`, the same gates as on a laptop, with actions pinned to commits and
  `contents: read`.

### What was built

- `src/protocol/ws.go`, `grpc.go`, `graphql.go`, `mqtt.go`; `server.go` (h2c, TLS);
  `config.go` (`protocol.tls`, the new surface names); `surface.go` (mounting, replacement by
  name); `openapi.go` (dotted query parameters for nested messages); `registry.go` (the
  method table of the gRPC surface, the duplicate service check).
- `src/protocol/surfaces_test.go`; `.github/workflows/ci.yml`; README section.

### Proof (2026-11-23, macOS arm64, Go 1.27.4)

- `mise run check` exits 0: 0 lint issues, govulncheck finds nothing, all 7 packages pass
  with `-race`. The protocol package passed 15 shuffled runs in a row.
- Every direct module is at its latest release (`go list -m -u all`, 2026-11-23).
- `surfaces_test.go` covers: WebSocket unary, stream, duplicate id, cancel, unknown rpc,
  missing id; gRPC over h2c and over TLS with the generated client (unary, stream, a denied
  rpc, an unknown method), REST on the same port, HTTPS, the surface turned off, a
  certificate without a key; GraphQL query, mutation, nested input, stream, introspection,
  error code, a mutation asked as a query, GET refused; MQTT 5 connect, reply topic and
  correlation data, default topics, error, unknown rpc, stream with data and end, the stream
  limit, a refused write, requests not fanned out; nested query parameters in the document
  and on the wire; a replaced built-in surface; duplicate local services; the OpenAPI
  document against the 3.1 schema, with a broken document refused.
- By hand: `ahto serve`, then `/openapi.json`, `/graphql` and `/rpc` answered.

### Not built, and limits

- Authentication: out, by the owner's ruling.
- gRPC: no reflection service on the gateway port, request metadata and response headers and
  trailers are not forwarded, no client or bidirectional streams (the catalog holds unary
  and server-stream rpcs).
- GraphQL: no subscriptions; 64-bit integers are strings, as in protobuf JSON.
- MQTT: WebSocket only, no raw TCP port; MQTT 3.1.1 clients were not tested, only MQTT 5.
- The OpenRPC document has no schema validation. Redocly was not run.
- Two name clashes in the catalog (same canonical name, same short name) need two services
  in one backend, which a test `Local` cannot give; they have no test.
- The CI workflow has not run yet on GitHub; its first run is the push of this commit.
- `cli` still has no flag that adds a `Local` or a `Surface`.

## Note: gnet is set aside for now, kept as a later option (2026-11-23)

### What was asked

The owner asked (2026-11-23) why `github.com/gorilla/websocket` is in the module list and
why the gateway does not use `github.com/panjf2000/gnet/v2`. After the answer the owner
ruled: do not use gnet for now, and record that we may want it later.

### What was found (read 2026-11-23)

- gorilla/websocket is not imported by ahto's own code. The root package of
  `github.com/mochi-mqtt/server/v2` imports its `listeners` package, which imports gorilla
  for its own WebSocket listener (`go mod why github.com/gorilla/websocket`). ahto's
  WebSocket code uses `github.com/coder/websocket`. Removing gorilla means replacing
  mochi-mqtt.
- gnet v2.10.0 is the latest release on proxy.golang.org. Its README says: it works on the
  transport layer (TCP, UDP, Unix sockets) on an event loop over epoll and kqueue; the
  application protocol (HTTP, WebSocket, RPC) is for the user to implement; TLS is an open
  item on its roadmap; its model and the model of Go `net` "can't be reconciled"; the
  Windows build is for development only.
- Every surface of the gateway is a `net/http` handler: the MCP SDK, grpc-go through
  `ServeHTTP` over HTTP/2, coder/websocket, REST, SSE, JSON-RPC, GraphQL.

### What was decided, and why

- gnet is not used now. It would mean our own HTTP/1, HTTP/2, TLS and WebSocket code and
  the loss of the MCP SDK and the grpc-go server path. What it gives, less memory and more
  throughput at very many connections, is not a need of a gateway started on loopback.
- gnet stays an option. Look at it again when one of these is true:
  - the gateway gets a raw TCP or UDP port of its own protocol (MQTT on TCP 1883 without
    WebSocket, or a binary protocol), where no `net/http` handler is involved;
  - the gateway must hold a very large number of mostly idle connections and a measurement
    shows the goroutine per connection of `net` is the cost;
  - gnet ships TLS, or the port in question does not need it.
- A gnet listener would be one more `Surface` on its own port, next to the `net/http`
  server, calling the same `Invoke`. It would not replace the server.
- gorilla/websocket stays as an indirect requirement of mochi-mqtt. Writing our own MQTT
  request and reply handling to drop it is not done and not ruled on.

### What was built

Nothing; this note only.

## Note: README rewritten (2026-11-23)

The owner said (2026-11-23) the main `README.md` was awful. Found: it opened with the
project template text, listed files before saying what ahto is, and the gateway section was
one long run of paragraphs. Decided: same facts, new order. It now opens with what ahto is,
then a quick start, the surface table, one short section per surface, configuration, use as
a module, security, development and a layout table. Checked on 2026-11-23 against the code
and a running gateway: the REST stream example, the MQTT topics and the stream limits.

## Addition: WatchStatus, the gateway status as a stream (2026-11-25)

Asked (ahto-ui, 2026-11-25 07:44): the last thing on a timer in the UI is the gateway
status, `notifications.tsx` reading `base/info` and `base/services` every 10 s. They asked
for a watch that sends the whole status first and then each change.

Found: `GetInfo` is fixed for the life of the process. What changes is
`Gateway.Backends()` (`src/protocol/registry.go`): a backend's readiness comes from its
descriptors and its gRPC connection state. A table rebuild can also change it. No single
event says "the status changed".

Decided: a new rpc on BaseService, `WatchStatus` (`GET /v1/base/status/watch`, tool
`base_watch_status`). Each message is the whole status: `info` (the GetInfoResponse) and
`backends` (what ListServices answers). It is a few hundred bytes, so a diff would cost
more than it saves. The service builds the status in the process once a second
(`Service.StatusEvery`, default `DefaultStatusEvery`) and sends only when it differs from
the last one sent (`proto.Equal`). So a client gets a push within a second and makes no
HTTP request of its own. The stream never ends; MCP, JSON-RPC and GraphQL get what
`protocol.streams` collects, as with every other watch. It shows exactly what GetInfo and
ListServices show, so public mode is unchanged.

Built: `proto/ahto/base/v1/base.proto` (rpc, `WatchStatusRequest`, `WatchStatusResponse`),
`src/base/base.go` (`WatchStatus`), `src/base/status_test.go`.

Proof: `TestWatchStatus` sends info and backends first, then nothing for 30 ms while
nothing changes. When a backend fails it sends the whole status again with that backend not
ready, and it ends with no error when the caller goes away (run with `-race`). The MCP tool
list test in `src/protocol/protocol_test.go` now lists `base_watch_status`.

## Addition: local on GetInfo, and no listen address in public mode (2026-11-25)

Asked (ahto-ui, 2026-11-25 09:27): the demo's status bar said "This Mac · 127.0.0.1:8080"
from `base/info`'s `listen`. On a server that is wrong, and it shows an address inside the
server. They asked whether info can say if the gateway is local.

Found: `public` was already on GetInfoResponse (field 13). It is true on the demo, but it
does not answer the question on its own: a gateway with `allow_remote` on a LAN is not
public, and it is not on the viewer's machine either.

Decided and built (`proto/ahto/base/v1/base.proto`, `src/base/base.go`):
- `bool local = 14`: true when the gateway listens on a loopback address (127.0.0.0/8, ::1
  or localhost), `allow_remote` is off, and public mode is off. Only then may a client say
  "this machine" and show where it listens; otherwise it is a server.
- In public mode `listen` is empty. The address is inside the server, and the owner's rule
  is that nothing private shows on the site.

WatchStatus carries the same GetInfoResponse, so it gets both changes.

Proof: `TestGetInfoBuildAndRuntime` (`src/base/base_test.go`) checks `local` for
localhost, ::1, an empty host, 0.0.0.0, loopback with allow_remote, and loopback in public
mode, and checks that public mode leaves `listen` empty. The local gateway on 8090 answers
`local: true`; the demo (db1b6b0, 2026-11-25) answers `public: true`, `local: false` and an
empty `listen`.

## Addition: denied_rpcs on GetInfo (2026-11-25)

Asked (ahto-ui, 2026-11-25 20:01, for the owner's ask that adding a repository is off on
the demo): a field on GetInfoResponse that lists what `protocol.rpcs.deny` refuses, so the
UI can hide or disable the controls that call those rpcs instead of showing a button that
fails.

Found: the gateway already decides this per rpc in `src/protocol/registry.go` when it
builds its table (the `Policy` globs match the canonical, short and tool names), but it
kept no list of what it refused. Nothing a client could read said what was denied.

Decided and built:
- `repeated string denied_rpcs = 15` on GetInfoResponse (`proto/ahto/base/v1/base.proto`):
  full proto names such as `ahto.source.v1.SourceService.AddRepository`, sorted, empty when
  nothing is denied. Full names, not tool names, because they are the same on every surface.
- The table keeps the denied names as it builds (`registry.go`), sorted once;
  `Gateway.Denied()` reads them from the current table, so a reload changes the answer.
  `base.Service.Denied` is a func, like `Surfaces`, called on every GetInfo.
- Only `protocol.rpcs` counts. `protocol.mcp` allow and deny narrow MCP alone, and the rpc
  still answers on REST and gRPC, so it is not listed.
- WatchStatus carries GetInfoResponse, so a stream sees the list too.

Not built here: the UI's TypeScript for base. `ui/app/buf.gen.yaml` generates source,
function and security only; ahto-ui adds base there and runs `mise run ui:proto`.

Proof: `TestPolicy` (`src/protocol/catalog_test.go`) denies `base_list_*` and `base.Watch*`
through `protocol.rpcs` and `base_ping` through `protocol.mcp`, and checks that
`/v1/base/info` answers exactly ListServices, Watch and WatchStatus, sorted, without Ping.
`mise run ci` passed on 2026-11-25.

## Addition: parsed_languages on GetInfo (2026-11-29)

Asked (ahto-ui, 2026-11-29 10:25 UTC): the canvas resolves non-Go calls by name per
language family, and to do that the UI kept `CODE_EXT` in `ui/app/src/code-graph.ts`, a copy
of the extension list in `src/parse/languages.go`. The ask: GetInfo serves the parsed
languages and their extensions, so the UI reads them and the copy goes away.

Found: `src/parse/languages.go` already holds the one list (the `extensions` map from file
extension to go-enry language name), `Languages()` (Go first, then the tree-sitter
languages of this build), `ParserOf(lang)` and `Extensions()`. Nothing outside the binary
could read them. A build without cgo parses Go only, so the answer depends on the build and
a client cannot hard-code it.

Decided and built:
- `repeated ParsedLanguage parsed_languages = 16` on GetInfoResponse, with
  `message ParsedLanguage { string name = 1; string parser = 2; repeated string extensions = 3; }`
  (`proto/ahto/base/v1/base.proto`). `name` is the go-enry name that `file_versions.language`
  holds ("Go", "C++", "TSX"); `parser` is what `parse_status.parser` holds; `extensions` are
  lower case with the dot (".rs"), sorted. Go comes first.
- `parse.ExtensionsOf(lang)` is new; `Extensions()` now folds onto it, so there is one walk
  over the map.
- The list is fixed for the life of the process, so `base.Service.Parsed` is a slice, not a
  func; `protocol.Options.Parsed` carries it in and `cli` fills it from `parse.Languages()`
  (`parsedLanguages` in `cli/parse.go`).
- It is in public mode too: it says what the build parses, nothing about the machine.

Not built here: the UI side. ahto-ui reads `parsed_languages` from `/api/v1/base/info` and
drops `CODE_EXT`. A client that matches by extension puts the dot back on its own list or
strips it from this one.

Proof: `TestParsedLanguages` (`cli/parse_test.go`) checks Go first with its parser, that
every language has a parser and extensions, that each extension appears once and maps back
through `LanguageOf`, and that the lists together are `Extensions()`.
`TestGetInfoBuildAndRuntime` (`src/base/base_test.go`) checks the field reaches the answer.
`go test -tags=duckdb_arrow` of `src/base`, `src/parse`, `src/protocol` and `cli`, and
`buf lint`, passed on 2026-11-29.

## Addition: MCP over stdio and over HTTP with SSE (2026-11-26)

### What was asked

An MCP stdio transport that reuses the gateway's tool catalog and handlers, with no second
MCP implementation, and a decision on the legacy HTTP+SSE transport of the 2024-11-05
specification: build it if small, else record why not. Tests over in-process pipes that fail
before and pass after: initialize, tools/list and one tools/call, over stdio and over SSE if
built. The gateway and command docs cover the transports and give a stdio client config.

### What was found (read 2026-11-26)

- `src/protocol/mcp.go`: `buildMCP` made a new `mcp.Server` for every table, and the
  streamable HTTP surface at `/mcp` is stateless, so no session outlived a request. A
  session that stays open (stdio, SSE) would have kept the tools of the table it started on.
- `cli/settings.go`: `ServeCommand` builds the gateway with `gateway()` and serves it on a
  port with `protocol.Serve`; P2P starts there too.
- github.com/modelcontextprotocol/go-sdk v1.8.0 (the latest on the Go proxy, already in
  go.mod) ships both transports: `mcp.IOTransport` (one JSON-RPC message per line over a
  reader and a writer) for `Server.Run`, and `mcp.NewSSEHandler` with `SSEOptions`
  (`DisableLocalhostProtection`, `MaxRequestBodyBytes`). `Server.AddTool` and `RemoveTools`
  send `notifications/tools/list_changed` to open sessions.
- `protocol.Settings.Validate` refuses a listen address beyond loopback without
  `allow_remote`, and `protocol.New` calls it.
- The source intelligence RFC (0004) said a separate stdio MCP server was not planned. This
  addition supersedes that line at the owner's ask; it is still the one server, not a
  separate one.

### What was decided, and why

- One `mcp.Server` per gateway, made on the first table and kept; each new table adds its
  tools and removes the ones that are gone. Streamable HTTP, SSE and stdio all serve that one
  server, so there is one tool table, one handler per rpc (`g.call`, which goes through
  `g.Call` with its allow and deny lists, timeouts and log line) and open sessions see a
  backend that loads later. A receiving middleware calls `refreshSoon` on every message,
  because a long session passes the HTTP guard once (SSE) or never (stdio).
- stdio is `ahto serve --stdio`, not a new top-level command: it is the same gateway with a
  different transport, and the command list in `cli/cli.go` belongs to other work. It binds
  no port and starts no P2P node, serves one session and returns when stdin closes. Logs go
  to stderr, so stdout carries only JSON-RPC. The client is the process that started ahto,
  so it gets loopback rights: `--stdio` sets the listen address to the default loopback one
  and `allow_remote` off, which also keeps a config that listens on 0.0.0.0 valid for it.
- SSE is built, because the SDK's handler does the work and the change is a few lines. It is
  its own surface, `mcp_sse` at `/sse`, so `protocol.surfaces` can turn it off or move it,
  and it sits behind the same guard as every surface. The body limit is `MaxBodyBytes`, as
  on REST. Clients that speak only the 2024-11-05 transport (some editors and older SDKs)
  can then connect without a proxy.

### What was built

- `src/protocol/mcp.go`: the persistent server and middleware in `buildMCP`, `sseHandler`,
  and `Gateway.ServeMCP(ctx, in, out)` over `mcp.IOTransport` (EOF is a clean end).
- `src/protocol/registry.go`: the gateway keeps the server; `surface.go`: `SurfaceMCPSSE`
  and its surface; `http.go`, `config.go`, `discovery.go`: the route list, package doc and
  discovery text name `/sse`.
- `cli/settings.go`: the `--stdio` flag on `serve` and the loopback rights in `gateway()`.
- Docs: `docs/gateway.md` (a transports table, stdio behaviour and a client config),
  `docs/commands.md` (`serve --stdio`). Internal document numbers were taken out of the prose
  of `docs/*.md` and replaced with what the document is.

### Proof (2026-11-26, macOS arm64, Go 1.27.4)

- `TestMCPStdio` (`src/protocol/protocol_test.go`): an SDK client over in-process pipes to
  `ServeMCP` runs initialize, tools/list and a tools/call of the reflection service.
- `TestMCPSSE`: the same with the SDK's `SSEClientTransport` against `/sse`, mounted at a path
  `protocol.surfaces` moved it to, so the path follows the config; a foreign Origin is refused.
- `TestMCPToolsChange`: an open stdio session gets `notifications/tools/list_changed` and the
  new tool when a backend's table changes.
- `TestSurfaces` (`catalog_test.go`) lists `mcp_sse=/sse`.
- `TestServeStdio` (`cli/cli_test.go`): `ahto serve --stdio` over pipes, with a config that
  listens on 0.0.0.0 with `allow_remote`, answers initialize as server `ahto` and exits
  cleanly when stdin closes. Against the previous `cli/settings.go` it fails with "flag
  provided but not defined: -stdio"; the protocol tests did not compile or found no `/sse`
  before the change.
- `go test -race -count=1 ./src/protocol/... ./cli/...` passed (protocol 3.7s, transcode
  1.4s, cli 32.1s); `golangci-lint run ./src/protocol/... ./cli/...` reported 0 issues.

### Not built, and limits

- No `ahto mcp` command of its own; `serve --stdio` covers it.
- No authentication on any transport; stdio is only as safe as the process that starts ahto.
- stdio starts no P2P node and serves one session per process.
- SSE sessions last as long as their stream; nothing resumes a dropped one.

## Addition: the web app built into ahto serve (2026-11-28)

### What was asked

An installed ahto had no web app: the released binary served the gateway alone, and the web
app ran only from the checkout with `mise run dev:all`. Asked: build `ui/app/dist` in the
release job and embed it, have `ahto serve` answer it at `/` with the API also below `/api`
(the prefix the web app and the demo's proxy already use), add `--no-ui`, and have the README
and getting started say "ahto serve, then open http://127.0.0.1:8080". Public mode stays as
it is.

### What was found (read 2026-11-28)

- `src/protocol/http.go`: `Router` registers `/healthz`, `/readyz` and every surface on one
  mux; REST is the catch-all at `/`, and every proto REST route starts with `/v1`.
- `ForwardedPrefix` already reads and checks `X-Forwarded-Prefix`, and the pages for agents
  and `/openapi.json` put it in front of their paths. The demo's proxy sends `/api`.
- The web app (`ui/app`) calls the gateway at `/api`, routes its pages with `/docs/<slug>`
  and the URL hash, and its build holds `index.html`, hashed files under `assets/`,
  `docs/*.md`, `llms.txt` and `favicon.svg`. `/llms.txt` is also a gateway path.
- `.github/workflows/release.yml` built one binary per target with `scripts/build.sh` and
  installed only Go; no job built the web app. `mise.toml` has `ui:setup` and `ui:build`.
- `scripts/deploy.sh` leaves `/ui` out of what it copies to the demo server and serves the
  web app from Caddy, so the demo binary is built without it.

### What was decided, and why

- `src/webui` embeds `dist` (`//go:embed all:dist`), and `FS` returns it only when it holds
  `index.html`; git keeps only `dist/.keep`. `scripts/build.sh` copies `ui/app/dist` in when
  it holds a build and empties it otherwise, so a plain `go build` and a build without a web
  app still work and serve the gateway alone.
- `protocol.Options.UI` carries the web app; the gateway stays a library that knows nothing
  of `ui/app`. With it, `withUI` (`src/protocol/ui.go`) wraps the router:
  - a path below `/api` goes to the gateway without the prefix, with `/api` added to
    `X-Forwarded-Prefix` after any prefix a proxy sent, so the agent pages name `/api` paths
    and a proxy that mounts ahto under `/ahto` gets `/ahto/api`;
  - the gateway's own paths win at the root (a mux pattern other than the REST catch-all, or
    a path whose first segment starts a REST route), so `/mcp`, `/healthz`, `/llms.txt`,
    `/openapi.json` and a mistyped `/v1` path answer as they did;
  - any other `GET` or `HEAD` gets the file, or `index.html` for a client that takes HTML; a
    missing file under `assets/` or a missing `.md` stays a JSON 404, so a broken build
    fails loudly instead of answering HTML for a script;
  - gRPC and every other method go to the gateway unchanged.
- Caching matches the demo's Caddy: `assets/` is immutable for a year, the rest is
  `no-cache`, `.md` is `text/markdown`, and every file has `nosniff`.
- `ahto serve` on a port passes the web app; `--no-ui`, `--stdio` and `mcp-tools` do not.
  Without it nothing changes: `/` is the JSON 404 and `/api` is not a prefix.
- The release workflow builds the web app once (job `web-app`: mise installs pnpm and node,
  then `pnpm install --frozen-lockfile` and `pnpm build`) and uploads it as the artifact
  `web-app`, a name the publish job's `ahto-*` pattern does not take. Every target job
  downloads it into `ui/app/dist` before `scripts/build.sh`, and after the build checks that
  the binary holds the entry chunk's name, so a release without the web app fails.
- Both release jobs install their tools with mise-action's `cache: false`: on PR #64 zizmor
  flagged the new `web-app` job for cache poisoning (2026-11-29), since a poisoned cache
  entry would end up in the published binaries. A release installs pnpm, node and Go fresh.
- Public mode is unchanged. The demo keeps serving the web app from Caddy, since its proxy
  already sends `/api`.

### What was built

- `src/webui/webui.go`, `src/webui/dist/.keep`, and `.gitignore` lines that keep only the
  placeholder.
- `src/protocol/ui.go` (`APIPrefix`, `withUI`, `stripAPI`, `owns`, `serveUI`, `uiFile`) and
  `ui_test.go`; `Options.UI` in `registry.go`; `Router` ends in `guard(withUI(...))`.
- `cli/settings.go`: `webApp(cmd)` and the `--no-ui` flag of `serve`.
- `scripts/build.sh`: the embed step. `.github/workflows/release.yml`: the `web-app` job, the
  download and the embed check.
- Docs: the README quick start, getting started, the "The web app" section of the gateway
  page, and the `serve` row of the commands page.

### Proof (2026-11-28, macOS arm64, Go 1.27.4)

- `go test -tags=duckdb_arrow` passes for `cli`, `src/protocol` and `transcode`. `TestWebApp`
  covers the index, an app route as HTML, a hashed asset with its cache header and
  `nosniff`, a `.md` as `text/markdown`, missing assets, `.md` files and `/v1` paths as JSON
  404s, `/api/healthz`, `/api/v1/base/ping`, `/api/llms.txt` with `/api` paths and with
  `/ahto/api` behind a proxy prefix, the gateway's own `/llms.txt` at the root, and POST `/`
  not reaching the app. `TestNoWebApp` covers the build without one. `TestHelp` passes.
- `golangci-lint` on the changed packages and `actionlint` on the release workflow: no issues.
- zizmor 1.31.1 (`--offline`) on the release workflow: two high cache-poisoning findings
  before `cache: false`, none after (2026-11-29).
- A binary built by `scripts/build.sh` with a built `ui/app/dist`, run with `serve --listen`
  on a spare port over an empty lake, answered `/` and `/docs/getting-started` as HTML,
  `/assets/index-*.js` with the one-year cache, `/healthz`, `/api/healthz`, `/v1/base/ping`,
  `/api/v1/base/ping` and an MCP `initialize` at `/api/mcp` with 200, and `/assets/nope.js`
  and `/v1/nothing` with JSON 404s. With `--no-ui`, `/` and `/api/healthz` were JSON 404s and
  `/healthz` was 200.
- The release check holds: the embedding binary contains its entry chunk's name, and a
  binary built without the web app does not.

### Not built, and limits

- The release job is proved by `actionlint` and the local build, not by a tagged release;
  the first tag after this lands is its real run.
- A binary built in the checkout embeds whatever `ui/app/dist` holds, which may be older
  than the source. Run `mise run ui:build` first when it matters.
- The demo is not changed: it is still built without the web app, and Caddy serves it.
- The web app's own `llms.txt` is shadowed at the root by the gateway's page of that name.

## Addition: MCP lists the reads by default (2026-12-01)

### What was asked

A security pass on 2026-12-01 asked that the MCP server be read-only by default, with the
tools that write turned on by the person who runs the gateway.

### What was found (read 2026-12-01)

- `buildMCP` (`src/protocol/mcp.go`) listed every rpc that `protocol.rpcs` and
  `protocol.mcp` allow and deny, reads and writes alike: `source_add_repository`,
  `source_sync_repository`, `settings_update_settings`, `function_add`, `agent_run`,
  `agent_dispatch` and the task writes. A session calls only the tools it was listed, so a
  tool that is not listed cannot be called over MCP.
- An agent on MCP reads text it did not write: code, commit messages, issues, answers from
  other tools. Text made to steer it could add a repository (a local folder included), change
  a setting or start an agent run through the gateway.
- `ReadOnly(rpc)` already tells a read from a write: the `(ahto.base.v1.tool)` hint, else a
  GET binding, else `idempotency_level = NO_SIDE_EFFECTS`. `protocol.mcp.tools.<name>.read_only`
  overrides it for the MCP hint.
- `AGENTS.md` and the `ahto-mcp` skill tell agents to call `function_list`, then
  `function_call`; `function_call` is a write (it runs a function over the lake).
- Peers dispatch to each other over gRPC (`dialPeer`, `src/agent/dispatch.go`), not MCP.

### What was decided, and why

- MCP lists a write only when `protocol.mcp.writes` names it, with globs as `allow` takes
  them (the tool name, the short name or the full name). Unset is `[function_call]`, so the
  documented agent workflow keeps working; `["*"]` is the old behaviour, `[]` lists no write.
- The read-only test is the tool's hint after the `tools` override, so a person can say a
  tool reads and have it listed, or say a read writes and have it held back.
- Only MCP changes. REST, JSON-RPC, GraphQL, WebSocket, MQTT, gRPC and the web app still
  serve every allowed rpc, and peer dispatch is unchanged.

### What was built

- `MCP.Writes`, `DefaultMCPWrites` and `listsWrite` in `src/protocol/config.go`; the check in
  `buildMCP`.
- `src/protocol/mcpwrites_test.go`; the tests that call the echo write over MCP opt in with
  `writes: [echo_*]`; `cli` `TestProtocolSection` checks the default list and runs the full
  list with `writes: ["*"]`.
- Docs: the MCP section and the configuration example of the gateway page, the agents page,
  and the `ahto-mcp` skill.

### Proof (2026-12-01, macOS arm64, Go 1.27.4)

- `TestMCPWrites`: unset, `[]`, a glob for other tools and a denied tool leave `echo_say`
  unlisted and a call to it fails; its tool name, its short name, `*` and a `read_only: true`
  override list it and the call works; REST answers in every case. A `read_only: false`
  override on `base_ping` hides it while `base_get_info` stays.
- `TestProtocolSection`: the default list has `function_call` and `source_run_query` and has
  no `source_add_repository`, `settings_update_settings` or `agent_run`.
- `go test -tags=duckdb_arrow` passes for `src/protocol`, `src/source`, `src/agent`,
  `src/task`, `src/debug`, `src/function` and `cli`; `golangci-lint` reports no issues.

### Changed for callers

- An MCP client that added repositories, synced, changed settings, ran agents or wrote tasks
  needs `protocol.mcp.writes` naming those tools, or uses REST or the web app.

## Addition: a loopback gateway answers only its own pages (2026-12-01)

### Asked

A security pass on 2026-12-01 asked whether the loopback guard (decision 4) keeps other
pages on this machine out.

### Found

- `src/protocol/http.go` accepted a request when its address and `Host` were loopback and its
  `Origin` was empty or any loopback origin (`LoopbackOrigin`), whatever the port. The test
  table said so on purpose: `Origin: http://localhost:3000` answered 200.
- A browser counts every port of `localhost` as the same site, so a `SameSite` session cookie
  goes with a request from a page on another loopback port. With identity on, a page that
  another program serves on this machine (a dev server, a tool's local UI) could call the
  gateway as the signed-in person. The gateway sets no CORS headers, so the page cannot read
  the answer, but a POST that changes something still runs.
- The gateway's own pages come from its own port: `ahto serve` serves the web app at `/` and
  the API below `/api` (the addition of 2026-11-28). The only page on another port is the
  UI's Vite dev server (`mise run dev:all`, `mise run ui:dev`, 127.0.0.1:8081), whose proxy
  rewrites `Host` but forwards the browser's `Origin`.
- The demo runs with `protocol.allow_remote: true` behind its proxy, which turns the guard off,
  so it is not affected.
- An environment variable cannot set a list (`AHTO_PROTOCOL_ORIGINS` fails to load), so a
  script that needs to add an origin uses a config file.

### Decided

- A loopback gateway accepts an `Origin` only when it is a loopback origin on the port the
  request came to (`Host`'s port; the scheme's port when the origin names none), or when
  `protocol.origins` lists it. No `Origin` (curl, MCP clients, the CLI) passes as before.
- `protocol.origins` now means "the web origins the gateway accepts besides its own": on
  loopback a page on another port, with `allow_remote` the passkey origins as before.
  `LoopbackOrigin` stays for the caller's origin (`principal.go`) and for passkeys
  (`src/identity/webauthn.go`).
- `scripts/dev-all.sh` writes a config file that lists the dev server's origin
  (`http://127.0.0.1:<AHTO_UI_PORT>` and `http://localhost:<AHTO_UI_PORT>`) and passes it with
  `--config` after the paths `AHTO_CONFIG` names, so `mise run dev:all` works as before. With
  `mise run ui:dev` against a gateway started by hand, its config lists the origin
  (docs/development.md).
- Not done: the dev server's proxy could rewrite `Origin` to the gateway's own, which would
  need no config. That is a change in `ui/app/vite.config.ts`, left to the UI's owners.

### Built

- `src/protocol/http.go`: `ownOrigin` and `originPort`; the guard calls `ownOrigin`.
- `src/protocol/config.go`: the `Origins` comment.
- `src/protocol/protocol_test.go`: `localhost:3000` now answers 403, and `TestOrigin` checks
  the gateway's own origin by `127.0.0.1`, `localhost` and `[::1]`, a listed origin, another
  loopback port, a loopback origin with no port, a foreign host on the same port and `null`.
- `scripts/dev-all.sh`, docs/gateway.md, docs/security.md and docs/development.md.

### Proof

- `go test -tags=duckdb_arrow` passes for `src/protocol`, `src/identity` and `cli`.
- `scripts/dev-all.sh --listen 127.0.0.1:18480` with `AHTO_UI_PORT=18481` and its own data
  directory: `/api/v1/base/info` through the dev server with the dev server's `Origin`
  answered 200; straight to the gateway, its own origin 200, `Origin: http://localhost:3000`
  403, and no `Origin` 200.

### Changed for callers

- A page on another loopback port that called the gateway from a browser gets 403 until
  `protocol.origins` lists its origin.
