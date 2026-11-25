# Development

```sh
mise tasks            # list every task
mise run test         # tests with the race detector
mise run check        # format, tidy, protos, vet, lint, tests, vulnerabilities, secrets
mise run ci           # check, then the build; the same thing the CI workflow runs
mise run proto        # regenerate src/pb/ from proto/
mise run compose:up   # local PostgreSQL and ClickHouse (see adapters.md)
mise run test:adapters  # adapter tests against them
mise run build        # dist/ahto and dist/ahto-engine (ship both, side by side)
mise run release      # dist/ahto-<os>-<arch> and dist/ahto-engine-<os>-<arch> for linux and darwin, with SHA256SUMS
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
| `entrypoint/` | `main.go` of the `ahto` front (standard library only: answers a cached `files` listing, runs the engine for the rest); `engine/main.go` of `ahto-engine`, every command |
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
