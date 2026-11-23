# ahto

ahto is a local gateway for gRPC services. Point it at one or more gRPC backends and it
serves every rpc on one port as an MCP tool, a REST route, a JSON-RPC method, a GraphQL
field, a WebSocket call, an MQTT topic and a gRPC method, with an OpenAPI document for the
routes.

It is made for one person's machine: start it, connect an MCP client or `curl`, and call
your services. There is no authentication (see [Security](#security)).

Status: a prototype. Names, paths and settings can change.

## Contents

- [Quick start](#quick-start)
- [Surfaces](#surfaces)
- [Calling an rpc](#calling-an-rpc)
- [Configuration](#configuration)
- [Adapters](#adapters)
- [Use ahto as a Go module](#use-ahto-as-a-go-module)
- [Security](#security)
- [Development](#development)
- [Repository layout](#repository-layout)

## Quick start

You need [mise](https://mise.jdx.dev); it installs Go and the other tools at the versions in
`mise.toml`.

```sh
mise install
mise run dev                          # the gateway on 127.0.0.1:8080, debug logs
curl 127.0.0.1:8080/v1/base/ping      # in a second terminal
```

Connect an MCP client to `http://127.0.0.1:8080/mcp`. For Claude Code, `mise run mcp:add`
registers it under the name `ahto`.

Without mise: `go run ./entrypoint serve` (Go 1.27 or newer).

With no configuration there is one backend, `base`, which runs inside the process. It has
four rpcs (`Ping`, `GetInfo`, `ListServices`, `Watch`; see `proto/ahto/base/v1/base.proto`),
enough to try every surface. To add your own services, see [Configuration](#configuration).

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

## Configuration

Settings come from four places; a later one wins:

1. the defaults of the environment (`development`, `test`, `staging`, `production`);
2. YAML files (`--config`, repeatable; a directory is read as `base.yaml`,
   `<environment>.yaml`, `local.yaml`);
3. `AHTO_*` variables (`log.level` is `AHTO_LOG_LEVEL`);
4. flags.

```sh
go run ./entrypoint config                                    # print the settings in effect
go run ./entrypoint --env production --log-level debug config
AHTO_ENV=staging go run ./entrypoint --config configs config
go run ./entrypoint -c configs -c services/a config           # layers, the later one wins
```

The gateway's section:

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

## Adapters

`src/adapters/` holds the storage adapters a service built on ahto can use. The `ahto`
command opens the ones in its `adapters` config section only for `ahto migrate`
([Migrations](#migrations)).

| Kind | Package | What it opens | Library |
|---|---|---|---|
| `postgres` | `src/adapters/postgres` | a PostgreSQL server | pgx v5 |
| `clickhouse` | `src/adapters/clickhouse` | a ClickHouse server, native or HTTP protocol | clickhouse-go v2 |
| `duckdb` | `src/adapters/duckdb` | a DuckDB file, or a database in memory (needs cgo) | duckdb-go v2 |
| `parquet` | `src/adapters/parquet` | a directory of Parquet files | parquet-go |

The three databases give a `*sql.DB` with the same pool settings. The Parquet store has
typed `parquet.Write` and `parquet.Read`, and DuckDB can query the files it writes with
`read_parquet`.

`duckdb.DB` adds what DuckDB has beyond `database/sql`:

```go
db, err := duckdb.Open(ctx, cfg.DuckDB)
n, err := db.Append(ctx, "", "events", rows)       // bulk insert through the appender
n, err = db.ExportParquet(ctx, "SELECT * FROM events", "out/events.parquet",
    duckdb.ParquetOptions{Compression: "zstd"})    // or PartitionBy for a Hive directory
n, err = db.ImportParquet(ctx, "", "events_copy", "out/*.parquet")
err = db.Attach(ctx, duckdb.Attachment{Name: "other", Path: "other.duckdb", ReadOnly: true})
```

Also `Appender` (row by row, with `Flush`), `Detach`, `LoadExtension`, `CreateSecret`,
`Extensions`, `Databases`, `Version` and `Checkpoint`.

Functions written in Go are given at open, so the `init` statements can use them, or
registered later with `db.Register`; DuckDB keeps them for the whole database, so every
connection of the pool sees them:

```go
double := duckdb.Scalar1("double", func(ctx context.Context, x int64) (int64, error) {
    return 2 * x, nil
})                                                // Scalar0 to Scalar3; Volatile, NullsIn
db, err := duckdb.OpenWith(ctx, cfg.DuckDB, duckdb.Options{Functions: []duckdb.Function{double}})
err = db.Register(ctx, duckdb.Table("numbers", duckdb.TableSpec{
    Columns: []duckdb.Column{{Name: "n", Type: driver.TYPE_BIGINT}},
    Args:    []duckdb.Column{{Type: driver.TYPE_BIGINT}},
    Rows:    rows,                                // returns an iter.Seq2[[]any, error]
}))
info, err := db.Profile(ctx, "SELECT sum(n) FROM numbers(1000)") // the tree of operators
```

`ScalarRaw` and `TableRaw` take the driver's own function types, and
`Options.ReplacementScan` (or `db.ReplacementScan`) maps an unknown table name to a table
function.

With `-tags=duckdb_arrow` the DuckDB adapter also speaks Arrow: `db.QueryArrow` returns an
`array.RecordReader`, `db.ImportArrow` writes one into a table, and `db.Arrow` gives the
driver's Arrow interface on one connection. `src/adapters/arrow` (pure Go, no tag) writes and
reads the Arrow IPC stream (`arrow.WriteIPC`, `arrow.ReadIPC`). Without the tag the Arrow
methods return `duckdb.ErrArrowNotBuilt`; `mise run test:arrow` runs the tests of the tagged
build. `scripts/build.sh` builds without the tag.

A service uses them in one of two ways. With a fixed field per store:

```go
type Settings struct {
    config.Config `yaml:",inline"`
    Postgres postgres.Settings `yaml:"postgres"`
}

db, err := postgres.Open(ctx, cfg.Postgres)
```

Or with a named set, so the config decides how many there are and of which kind:

```go
import (
    "github.com/0x19/ahto/src/adapters"
    _ "github.com/0x19/ahto/src/adapters/clickhouse" // an import registers the kind
    "github.com/0x19/ahto/src/adapters/postgres"
)

type Settings struct {
    config.Config `yaml:",inline"`
    Adapters adapters.Settings `yaml:"adapters"`
}

set, err := cfg.Adapters.Open(ctx)        // opens and pings every one; closes all on a failure
defer set.Close()
db, err := adapters.As[*postgres.DB](set, "main")
```

```yaml
adapters:
  main:
    kind: postgres
    host: 127.0.0.1
    port: 5432
    database: ahto
    user: ahto
    password: {env: AHTO_POSTGRES_PASSWORD}   # or {file: /run/secrets/pg}
    sslmode: disable
    pool: {max_open: 20, max_idle: 5}
  events:
    kind: clickhouse
    addresses: ["127.0.0.1:9000"]
    protocol: native                          # or http
    database: ahto
    user: ahto
    password: {env: AHTO_CLICKHOUSE_PASSWORD}
    compression: lz4
  local:
    kind: duckdb
    path: data/ahto.duckdb                    # empty: in memory
    threads: 4
    memory_limit: 2GB
    temp_directory: data/tmp
    options: {preserve_insertion_order: "false"}   # any other DuckDB option
    extensions:                               # loaded at open, in order
      - {name: httpfs, install: true}         # install downloads it once
    secrets:                                  # made at open, kept in memory only
      - name: lake
        type: s3
        params: {region: eu-central-1, scope: "s3://my-bucket"}
        secret_params:
          key_id: {env: LAKE_KEY_ID}
          secret: {env: LAKE_SECRET}
    attach:                                   # other databases, read as name.schema.table
      - {name: archive, path: data/archive.duckdb, read_only: true}
    init:                                     # run on every new connection
      - USE archive
  lake:
    kind: parquet
    dir: data/lake
    compression: zstd
```

- A later config layer merges into an entry by name and key, so `production.yaml` can change
  only `host`. A different `kind` under the same name replaces the entry.
- An unknown key or an unknown kind fails the load.
- A password is never written in the config: it names an environment variable or a file.
- Entries of the `adapters` section have no `AHTO_*` variables of their own; use a layer file.
- A new kind is one call, `adapters.Register("mykind", open)`, from your own package. Its
  settings type has `SetDefaults()` and `Validate()`.

### Migrations

Schema migrations are SQL files in `migrations/<kind>/`, embedded in the binary and run by
[goose](https://github.com/pressly/goose) v3. Each file has a `-- +goose Up` and a
`-- +goose Down` part and a sequential name, `00001_schema_info.sql`. A kind with no
directory (Parquet) has nothing to migrate: `up` and `status` return without an error.

```yaml
adapters:
  main:
    kind: postgres
    # ...
    migrations:
      auto: true                      # run up when the adapter opens (default false)
      table: ahto_schema_migrations   # the record table (the default)
```

```sh
ahto migrate status [adapter ...]     # every migration of each adapter, applied or pending
ahto migrate up [adapter ...]         # apply what is pending; all adapters when none is named
ahto migrate down <adapter>           # roll back the latest one of one adapter
ahto migrate create <kind> <name>     # write migrations/<kind>/0000N_<name>.sql in the source tree
```

From Go, `set.Migrator(name)` gives the same `Up`, `Down`, `Status` and `Version`, and
`adapters.NewMigrator` works on a database opened with a typed field.

- Two runners never apply one migration twice. PostgreSQL takes a session advisory lock
  (`pg_try_advisory_lock`, the id from the table name). ClickHouse and DuckDB lock inside the
  process only, so run their migrations from one deploy step, not from every replica.
- ClickHouse runs each file without a transaction, since it has none; write its statements
  with `IF [NOT] EXISTS` so a file that stopped halfway can run again. `migrate create
  clickhouse` adds `-- +goose NO TRANSACTION` for you.
- An adapter with `auto: true` runs `up` whenever it opens, also when `ahto migrate status`
  or `down` opens it.
- A new file needs a rebuild: the binary carries the migrations it was built with. A new kind
  adds its directory to the `go:embed` line in `migrations/migrations.go`.

### Local servers

`compose.yaml` starts PostgreSQL 19.0 and ClickHouse 26.9 for work on this machine, both on
127.0.0.1 only. DuckDB and Parquet are files and need no server.

```sh
mise run compose:up        # makes .env with random passwords when missing, waits until healthy
mise run test:adapters     # the adapter tests against both servers
mise run compose:down      # stop; compose:reset also deletes the data
```

Ports and passwords are in `.env` (not in git; `.env.example` lists the keys).

## Use ahto as a Go module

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

## Security

There is no authentication. No token is read and none is sent to a backend.

- The gateway refuses to start on a non-loopback address unless `protocol.allow_remote` is
  true.
- A request whose `Host` or `Origin` is not loopback gets 403, unless `allow_remote` is true.
  This stops a web page from reaching the gateway through your browser. It is not access
  control.
- Do not set `allow_remote` on a network you do not trust.

To report a vulnerability, see `SECURITY.md`.

## Development

```sh
mise tasks            # list every task
mise run test         # tests with the race detector
mise run check        # format, tidy, protos, vet, lint, tests, vulnerabilities, secrets
mise run ci           # check, then the build; the same thing the CI workflow runs
mise run proto        # regenerate src/pb/ from proto/
mise run compose:up   # local PostgreSQL and ClickHouse (see Adapters)
mise run test:adapters  # adapter tests against them
mise run build        # dist/ahto
mise run release      # dist/ahto-<os>-<arch> for linux and darwin, with SHA256SUMS
```

The build uses cgo (`CGO_ENABLED=1`), for DuckDB and the native code to come, so it needs a
C compiler. A target that is not this machine needs a C cross-compiler in `CC`, for example
`CC="zig cc -target x86_64-linux-gnu" scripts/build.sh linux/amd64`; without one the script
stops with that hint.

Protos live in `proto/` (buf). To add a package, add a file under `proto/` and run
`mise run proto`.

## Repository layout

| Path | What is there |
|---|---|
| `entrypoint/` | `main.go` of the `ahto` command |
| `cli/` | The command line (urfave/cli v3): flags, config and logger wiring, commands |
| `src/protocol/` | The gateway: catalog, surfaces, transcoding |
| `src/base/` | The built-in `base` service |
| `src/adapters/` | Storage adapters: PostgreSQL, ClickHouse, DuckDB, Parquet |
| `migrations/` | Schema migrations per adapter kind, embedded in the binary |
| `src/config/` | Settings per environment, loaded in layers |
| `src/logger/` | zerolog setup |
| `src/pb/` | Generated Go code and the embedded descriptor set |
| `proto/` | Proto sources and buf configuration |
| `scripts/`, `mise.toml` | Build script, pinned tools and tasks |
| `compose.yaml` | Local PostgreSQL and ClickHouse |
| `atlas/` | Design documents: what was asked, found, decided and built |

The design of the gateway is in `atlas/rfc/0002-protocol-gateway-and-base-protos.md`, the
adapters are in `atlas/rfc/0003-storage-adapters.md`, and how the project is built is in
`atlas/rfc/0001-how-ahto-is-built.md`.
