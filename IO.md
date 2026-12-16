# ahto

## What this is

ahto is a code intelligence engine that runs on your machine: it reads repositories into a local lake of
Parquet tables, queried with the DuckDB engine inside the binary, and serves it to people,
programs and coding agents through one gateway. The public demo is demo.ahto.dev.

## Build and test

- `mise install` installs the tools and builds `dist/ahto`; it installs nothing on PATH.
  `mise run install:global` puts the build on PATH as `~/.local/bin/ahto` (`AHTO_BIN_DIR` picks
  another directory, and alone never switches installing on); `mise run build` only builds.
- `mise run test` runs the Go tests; `mise run ci` runs every gate the CI runs.
- `mise run ui:check` checks the web app in `ui/app`.
- More in `docs/development.md`.

## More to read

- `README.md` for what ahto does and how to run it.
- `docs/development.md` for building, testing and the CI gates.
- `AGENTS.md` for the rules a coding agent follows in this repository.
- `atlas/README.md` for the project documents (PRDs, RFCs, ADRs and studies).

## InOrbit

The maintainers use InOrbit's `iohr` tool to manage the documents in `atlas/`. It is optional:
everything here is plain Markdown and TOML that you can read and edit by hand.
