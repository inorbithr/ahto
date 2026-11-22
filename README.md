# ahto

A new project, made with `iohr project init`.

It is written in Go 1.27 or newer (`--lang go`).

## What is here

- `main.go`: the entry point; it hands the arguments to `cli`.
- `cli/`: the command line (urfave/cli v3): global flags, config and logger wiring, commands.
- `src/config/`: settings per environment, loaded in layers (defaults, file, variables, flags).
- `src/logger/`: zerolog setup; code logs through `github.com/rs/zerolog/log`.
- `inorbit.toml`: the project record InOrbit Desktop reads (name, template, kind, when).
- `.inorbit/space`: the link to an InOrbit space, so every session in this folder records to the
  same place. Committed. It is empty until you link it.

## Run

```sh
go run . config                                   # print the settings in effect
go run . --env production --log-level debug config
AHTO_ENV=staging AHTO_CONFIG=staging.json go run . config
```

Environments: development (default), test, staging, production. The design is in
`atlas/rfc/0001-how-ahto-is-built.md`.

## Test

```sh
go test ./...
```
