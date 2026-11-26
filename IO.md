# ahto

## What this is

ahto is Git analytics that runs on your machine: it reads repositories into a local lake of
Parquet tables, queried with the DuckDB engine inside the binary, and serves it to people,
programs and coding agents through one gateway. The public demo is demo.ahto.dev.

## Build and test

- `mise install` installs the tools, builds `dist/ahto` and installs it as `~/.local/bin/ahto`
  (`AHTO_BIN_DIR` picks another directory); `mise run install:global` does it again,
  `mise run build` only builds.
- `mise run test` runs the Go tests; `mise run ci` runs every gate the CI runs.
- `mise run ui:check` checks the web app in `ui/app`.
- More in `docs/development.md`.

## Working with iohr

`iohr-preview memory recall "<topic>"` reads what the project remembers; `iohr-preview context` shows the IO.md files Io reads when you ask it a question with `?` or `??`. Files named IO.md (or io.md) apply to their folder and below; the nearest one wins. Keep them short: each is cut at 4 KiB.
