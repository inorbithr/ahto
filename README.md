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
