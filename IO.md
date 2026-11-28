# ahto

## What this is

ahto is a code intelligence engine that runs on your machine: it reads repositories into a local lake of
Parquet tables, queried with the DuckDB engine inside the binary, and serves it to people,
programs and coding agents through one gateway. The public demo is demo.ahto.dev.

## Build and test

- `mise install` installs the tools, builds `dist/ahto` and installs it as `~/.local/bin/ahto`
  (`AHTO_BIN_DIR` picks another directory); `mise run install:global` does it again,
  `mise run build` only builds.
- `mise run test` runs the Go tests; `mise run ci` runs every gate the CI runs.
- `mise run ui:check` checks the web app in `ui/app`.
- More in `docs/development.md`.

## Working with InOrbit

This folder is an InOrbit project. `inorbit.toml` is its record, `.inorbit/` holds its memory
and the link to its Decisions space, and `atlas/` holds its documents. The commands below work
when `iohr`, the InOrbit CLI, is installed on this machine (`iohr --version` tells you). Without
it, everything here is still plain Markdown and TOML that you can read and edit by hand.

- Memory: `iohr memory recall "<topic>"` reads what the project remembers, and
  `iohr memory remember "<fact>" --why "<reason>"` keeps a new lesson. `iohr memory check` finds
  memories that are wrong, stale or repeated. Each memory is one file in `.inorbit/memory/`,
  committed with the code, and no sign-in is needed. More in `.inorbit/memory/README.md`.
- Documents: PRDs, RFCs, ADRs and studies are in `atlas/`.
  `iohr atlas new <prd|rfc|adr|study> "<title>"` adds one with the next free number. More in
  `atlas/README.md`.
- Roles: the project's built-in roles are in `atlas/roles/`.
- Sync: nothing leaves the machine until you run `iohr sync`. It sends `atlas/` to the project's
  Decisions space and imports the roles into your InOrbit account. `iohr sync --dry-run` says what
  it would send and sends nothing.
- Asking: `iohr ask "<question>"` asks your own AI agent (Claude Code or Codex) once, in this
  folder. With `eval "$(iohr shell hook zsh)"` in `~/.zshrc`, typing `? question` or
  `?? follow-up` at the prompt does the same.

## IO.md files

`?` and `??` read the IO.md (or io.md) files from the project root down to the current folder,
farthest first, so the nearest one wins. Each one holds what Io should know about its folder and
the folders below it. Keep them short: each file is cut at 4 KiB, and all of them together at
8 KiB. `iohr context` shows what would be loaded.
