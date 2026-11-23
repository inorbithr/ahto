# ahto

A new project, made with `iohr project init`.

It is written in Go 1.27 or newer (`--lang go`).

## What is here

- `entrypoint/main.go`: the `ahto` command; it hands the arguments to `cli`. The repository
  root holds no `main` package, so `github.com/0x19/ahto` can be imported as a module.
- `cli/`: the command line (urfave/cli v3): global flags, config and logger wiring, commands.
- `src/config/`: settings per environment, loaded in layers (defaults, YAML files, variables,
  flags). A service embeds the base `Config` in its own struct and loads it the same way.
- `mise.toml`, `mise.lock`, `scripts/`: pinned tools, tasks and the build.
- `src/logger/`: zerolog setup; code logs through `github.com/rs/zerolog/log`.
- `inorbit.toml`: the project record InOrbit Desktop reads (name, template, kind, when).
- `.inorbit/space`: the link to an InOrbit space, so every session in this folder records to the
  same place. Committed. It is empty until you link it.

## Run

```sh
go run ./entrypoint config                                   # print the settings in effect
go run ./entrypoint --env production --log-level debug config
AHTO_ENV=staging go run ./entrypoint --config configs config # a directory: base.yaml, staging.yaml, local.yaml
go run ./entrypoint -c configs -c services/a config          # layers, the later one wins
```

Settings come from, later wins: the defaults of the environment, the config files, `AHTO_*`
variables (`log.level` is `AHTO_LOG_LEVEL`), flags.

Environments: development (default), test, staging, production. The design is in
`atlas/rfc/0001-how-ahto-is-built.md`.

## Gateway: MCP, REST, JSON-RPC, WebSocket, GraphQL, MQTT, gRPC and OpenAPI, no authentication

```sh
mise run dev          # start it: 127.0.0.1:8080, debug logs; flags after --, e.g. -- --listen 127.0.0.1:9090
mise run mcp:add      # in a second terminal: register it in Claude Code as "ahto"
mise run mcp:tools    # print the tool table as JSON, serve nothing
mise run serve        # start it with the settings as they are (config files, AHTO_* variables)
```

Without mise: `go run ./entrypoint serve`.

`serve` reads every rpc of every registered gRPC backend into one catalog and serves it on
eight surfaces, all on one port:

| Surface | Path | What it is |
|---|---|---|
| `mcp` | `/mcp` | one MCP tool per rpc, named `<backend>_<method>` (streamable HTTP) |
| `rest` | `/` | the `google.api.http` routes; a server stream is server-sent events |
| `jsonrpc` | `/rpc` | JSON-RPC 2.0; `rpc.discover` answers an OpenRPC document |
| `openapi` | `/openapi.json` | the OpenAPI 3.1 document of the REST routes |
| `ws` | `/ws` | WebSocket, JSON frames; many calls on one connection, streams as they come |
| `graphql` | `/graphql` | GraphQL over POST; GET rpcs are queries, the rest are mutations |
| `mqtt` | `/mqtt` | MQTT 3.1.1 and 5 over WebSocket; publish to `rpc/<name>`, read the reply topic |
| `grpc` | any path | gRPC on the same port (HTTP/2, content type `application/grpc`) |

`/healthz` says the process is up, `/readyz` lists the backends. With no config there is one
backend, `base`, which runs in the process (`proto/ahto/base/v1/base.proto`: `Ping`,
`GetInfo`, `ListServices`, `Watch`).

An rpc has one canonical name, `<backend>.<Service>.<Method>` (`base.BaseService.Ping`). The
short form `<backend>.<Method>` (`base.Ping`) works when it is unique, and so does the tool
name (`base_ping`). The allow and deny lists match any of the three.

```sh
curl 127.0.0.1:8080/v1/base/ping
curl 127.0.0.1:8080/rpc -d '{"jsonrpc":"2.0","id":1,"method":"base.Ping","params":{"message":"hi"}}'
curl 127.0.0.1:8080/rpc -d '{"jsonrpc":"2.0","id":1,"method":"rpc.discover"}'
curl 127.0.0.1:8080/openapi.json
```

JSON-RPC takes one call or a batch of up to 50; a call with no `id` is a notification and
gets no answer. `params` is the request message as an object. Errors: -32700 not JSON,
-32600 not a call, -32601 unknown method, -32602 bad params, -32000 the call failed (the
problem is in `data`). A server stream answers as `{items, truncated, reason}`.

WebSocket: send `{"type":"call","id":"1","rpc":"base.Watch","body":{"count":3}}`; the
answers are `{"type":"data","id":"1","body":{...}}` frames, then one `end` or one `error`.
`{"type":"cancel","id":"1"}` stops a call. One connection holds up to 64 open calls.

GraphQL: a field has the tool name of its rpc and the request fields as arguments. A server
stream answers as `{items, truncated, reason}`. A failure is a GraphQL error with the
problem code in `extensions.code`. There are no subscriptions.

```sh
curl 127.0.0.1:8080/graphql -H 'content-type: application/json' \
  -d '{"query":"{ base_ping(message: \"hi\") { message } }"}'
```

MQTT: connect a client to `ws://127.0.0.1:8080/mqtt` and publish the request message as JSON
to `rpc/<name>` (`rpc/base.Ping`). The answer goes to the response topic of the request
(MQTT 5), or to `rpc/<name>/reply`, with the correlation data of the request and a user
property `status`: `ok`, or for a stream `data` then `end`, or `error`. Without a response
topic a stream ends on `rpc/<name>/end` and a failure goes to `rpc/<name>/error`. A client
may subscribe to anything and publish only to `rpc/<name>`; a request is never handed to
other subscribers. The broker is not a general message bus.

gRPC: a gRPC client calls the gateway's port as if it were the backend
(`grpcurl -plaintext -d '{"message":"hi"}' -proto proto/ahto/base/v1/base.proto -import-path proto 127.0.0.1:8080 ahto.base.v1.BaseService/Ping`).
The surface does not serve gRPC reflection and does not forward request metadata.

TLS: set `protocol.tls.cert_file` and `protocol.tls.key_file` (both or neither) and every
surface is served over TLS. Without them the port is plaintext, with HTTP/2 (h2c) for gRPC.

```yaml
protocol:
  listen: 127.0.0.1:8080
  tls: {cert_file: "", key_file: ""}   # both set: every surface over TLS
  services:
    orders:
      address: 127.0.0.1:50051
      descriptors: reflection   # default; or "embedded", or a path to a descriptor set
      timeout: 30s
  rpcs:                         # every surface; a denied rpc does not exist anywhere
    allow: ["base.*", "orders.*"]
    deny: ["orders.OrderService.Purge"]
  streams:                      # how much of a stream MCP and JSON-RPC collect
    max_items: 100
    timeout: 10s
  surfaces:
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

A Go program that uses ahto as a module extends the gateway through `protocol.Options`:

```go
g, err := protocol.New(ctx, settings, protocol.Options{
    // A gRPC service served from inside the process, with no port.
    Local: []protocol.Local{{Name: "orders", Desc: &ordersv1.OrderService_ServiceDesc, Impl: &orders.Service{}}},
    // A surface of its own, next to the built-in ones; a built-in name replaces that surface.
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

There is no authentication: no token is read and none is sent to a backend. The gateway is
for one person's machine. It refuses to start on a non-loopback address, and it answers 403
to a request whose `Host` or `Origin` is not loopback, unless `protocol.allow_remote` is
true. That check stops a web page from reaching the gateway through the browser; it is not
access control. Do not set `allow_remote` on a network you do not trust.

Protos live in `proto/` (buf). `mise run proto` writes `src/pb/`; add a package by adding a
file under `proto/`. The design is in `atlas/rfc/0002-protocol-gateway-and-base-protos.md`.

## Tools and tasks

[mise](https://mise.jdx.dev) installs the tools at the versions in `mise.toml` and runs the tasks.

```sh
mise install        # go, golangci-lint, govulncheck, gitleaks
mise tasks          # list the tasks
mise run test       # tests with the race detector
mise run check      # format, tidy, vet, lint, tests, vulnerabilities, secrets
mise run build      # dist/ahto
mise run release    # dist/ahto-<os>-<arch> for linux and darwin, with SHA256SUMS
```
