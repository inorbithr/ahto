# ahto

A new project, made with `iohr project init`.

It is written in Go 1.27 or newer (`--lang go`).

## What is here

- `main.go`: the entry point; it hands the arguments to `cli`.
- `cli/`: the command line (urfave/cli v3): global flags, config and logger wiring, commands.
- `src/config/`: settings per environment, loaded in layers (defaults, YAML files, variables,
  flags). A service embeds the base `Config` in its own struct and loads it the same way.
- `src/logger/`: zerolog setup; code logs through `github.com/rs/zerolog/log`.
- `inorbit.toml`: the project record InOrbit Desktop reads (name, template, kind, when).
- `.inorbit/space`: the link to an InOrbit space, so every session in this folder records to the
  same place. Committed. It is empty until you link it.

## Run

```sh
go run . config                                   # print the settings in effect
go run . --env production --log-level debug config
AHTO_ENV=staging go run . --config configs config # a directory: base.yaml, staging.yaml, local.yaml
go run . -c configs -c services/a config          # layers, the later one wins
```

Settings come from, later wins: the defaults of the environment, the config files, `AHTO_*`
variables (`log.level` is `AHTO_LOG_LEVEL`), flags.

Environments: development (default), test, staging, production. The design is in
`atlas/rfc/0001-how-ahto-is-built.md`.

## Test

```sh
go test ./...
```
