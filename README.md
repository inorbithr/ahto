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

## Gateway: MCP and REST, no authentication

```sh
mise run dev          # start it: 127.0.0.1:8080, debug logs; flags after --, e.g. -- --listen 127.0.0.1:9090
mise run mcp:add      # in a second terminal: register it in Claude Code as "ahto"
mise run mcp:tools    # print the tool table as JSON, serve nothing
mise run serve        # start it with the settings as they are (config files, AHTO_* variables)
```

Without mise: `go run ./entrypoint serve`.

`serve` turns every rpc of every registered gRPC backend into an MCP tool named
`<backend>_<method>` at `/mcp` (streamable HTTP), and serves the `google.api.http` routes of
the same rpcs as REST; a server stream is server-sent events. `/healthz` says the process is
up, `/readyz` lists the backends. With no config there is one backend, `base`, which runs in
the process (`proto/ahto/base/v1/base.proto`: `Ping`, `GetInfo`, `ListServices`, `Watch`).

```yaml
protocol:
  listen: 127.0.0.1:8080
  services:
    orders:
      address: 127.0.0.1:50051
      descriptors: reflection   # default; or "embedded", or a path to a descriptor set
      timeout: 30s
  mcp:
    deny: ["orders_delete_*"]
    max_stream_items: 100
    stream_timeout: 30s
    tools:
      orders_get_order: {title: Get an order, read_only: true}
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
