# The gateway

`ahto serve` is a local gateway for gRPC services. Point it at one or more gRPC backends and
it serves every rpc on one port as an MCP tool, a REST route, a JSON-RPC method, a GraphQL
field, a WebSocket call, an MQTT topic and a gRPC method, with an OpenAPI document for the
routes. There is no authentication; see the Security section of the [README](../README.md#security).

With no configuration there are two backends, both inside the process. `base` has four rpcs
(`Ping`, `GetInfo`, `ListServices`, `Watch`; see `proto/ahto/base/v1/base.proto`), enough to
try every surface. `source` reads the lake: see [The source service](#the-source-service).

## Surfaces

Every surface serves the same catalog of rpcs, on the same port.

| Surface | Path | What it is |
|---|---|---|
| `mcp` | `/mcp` | One MCP tool per rpc, named `<backend>_<method>` (streamable HTTP) |
| `rest` | `/` | The `google.api.http` routes; a server stream is server-sent events |
| `jsonrpc` | `/rpc` | JSON-RPC 2.0; `rpc.discover` answers an OpenRPC document |
| `openapi` | `/openapi.json` | The OpenAPI 3.1 document of the REST routes |
| `ws` | `/ws` | WebSocket with JSON frames; many calls on one connection |
| `graphql` | `/graphql` | GraphQL over POST |
| `mqtt` | `/mqtt` | MQTT 3.1.1 and 5 over WebSocket; request and reply topics |
| `grpc` | any path | gRPC on the same port (HTTP/2, plaintext or TLS) |

Two more paths: `/healthz` says the process is up, and `/readyz` lists the backends.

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
mise run mcp:add      # register the running gateway in Claude Code as "ahto"
mise run mcp:tools    # print the tool table as JSON, serve nothing
```

Each rpc is one tool. Its description is the comment of the rpc in the proto file, and its
input schema is built from the request message. A server stream is collected into one
answer, up to the limits in `protocol.streams` or `protocol.mcp`.

## The source service

`ahto serve` also serves the lake (`--lake` or `lake.dir`) as `ahto.source.v1.SourceService`
(`proto/ahto/source/v1/source.proto`, RFC 0005), for a code browser and for agents. It
holds one DuckDB engine, opened read-only and locked down (RFC 0004), checks the lake's
manifest every second and swaps to a new engine when a crawl or `storage gc` publishes;
calls in flight finish on the old engine. With no lake the calls answer `Unavailable`
until one appears.

| Rpc | REST | Takes | Cached |
|---|---|---|---|
| `ListRepositories` | `GET /v1/source/repositories` | | no |
| `Resolve` | `GET /v1/source/resolve` | `repo`, `rev` (branch, tag, `HEAD` or id; empty is the default branch), `path` | no |
| `GetTree` | `GET /v1/source/tree` | `repo`, `commit`, `path` | yes |
| `GetFile` | `GET /v1/source/file` | `repo`, `commit`, `path` | yes |
| `GetSyntax` | `GET /v1/source/syntax` | `repo`, `commit`, `path` (a `.go` file; another file is `FailedPrecondition`) | yes, by blob as well |
| `ListHistory` | `GET /v1/source/history` | `repo`, `commit`, `path`, `page_token`, `limit` (default 50, at most 1,000) | yes |
| `GetCommit` | `GET /v1/source/commit` | `repo`, `commit` | yes |
| `FindFiles` | `GET /v1/source/files/find` | `repo`, `commit`, `text` (a part of the path, any case; empty is every file), `limit` (default 50, at most 1,000) | yes |
| `GetActivity` | `GET /v1/source/activity` | `repo`, `commit`, `path` (empty is the whole repository), `bucket` (`day`, `week`, `month` or `year`; empty is `month`) | yes |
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

`GetSyntax` is the syntax tree of a Go file from `go/parser`, one node per `go/ast` node in
preorder: its kind, its parent's index (`-1` for the root), depth, byte offsets and name.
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
`GetActivity` counts, per bucket of author time in UTC (weeks start on Monday), the
first-parent commits from `commit` that change `path` and their distinct author emails,
as `git log --first-parent --no-renames -- <path>` lists them. Both take a commit id so
their answers never change.

The Arrow surface streams the full answer of either one as an Arrow IPC stream
(`application/vnd.apache.arrow.stream`), with no JSON to parse and no page limit:

```sh
curl -o files.arrow '127.0.0.1:8080/arrow/v1/<repo>/files?commit=<id>&text=_test.go'
curl -o activity.arrow '127.0.0.1:8080/arrow/v1/<repo>/activity?commit=<id>&path=src&bucket=week'
```

`files` has the columns `path`, `kind`, `mode` and `oid`; `activity` has `start` (the
bucket's first second, Unix seconds), `commits` and `authors`. The `<repo>` is escaped as
in `/raw`. The surface takes `GET` and `HEAD` and sends the same immutable headers and
`ETag` as the cached rpcs. It runs the same named query as the rpc, so both give the same
rows. A binary built without `-tags=duckdb_arrow` answers `501`; `scripts/build.sh` and the
mise tasks build with the tag.

## Configuration

The settings layers are described in the [README](../README.md#configuration). The gateway's section:

```yaml
protocol:
  listen: 127.0.0.1:8080
  allow_remote: false           # true: accept a non-loopback address and remote callers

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
```

Keep the TLS key outside the repository; the config holds only its path.

## Extend the gateway from Go

The repository root holds no `main` package, so `github.com/0x19/ahto` can be imported. A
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

