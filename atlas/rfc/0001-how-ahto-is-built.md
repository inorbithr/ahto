---
kind: rfc
number: 1
title: How ahto is built
status: draft
date: 2026-11-22
public: false
summary: "How ahto is laid out: a urfave/cli v3 command line in cli/, layered settings per environment in src/config, and zerolog set up in src/logger."
remote_id: ldoc_01M81TZ9X9FMKPY1A0TZXPSSM6
remote_version: 2
remote_number: 1
remote_sha: b66cc4f6604e85e4e9405c9eb1858acc06065a24a02b0f72612d4d1ba09a367e
---

## Problem

What was asked (owner, 2026-11-22): a real config package in `src/config` that is easy to
abstract and supports different environments, a base `cli/` in the repository root built on
urfave/cli v3, and a `src/logger` package that sets up zerolog (`github.com/rs/zerolog/log`).

What was found, 2026-11-22: the repository held only `main.go` with a hello function. No
config, logger or command line code existed, so nothing was duplicated or replaced. Versions
read from proxy.golang.org on 2026-11-22: `github.com/urfave/cli/v3` v3.14.0 (tagged
2026-10-02) and `github.com/rs/zerolog` v1.35.1 (tagged 2026-04-20). The v3 API was read with
`go doc` before use (Before returns a context, Action takes a context).

## Proposal

Three packages, each with one job. Only `cli` knows the other two.

- `src/config`: a plain `Config` value and `Load(ctx, env, sources...)`. Load starts from
  `Default(env)`, applies each `Source` in order (a later one wins), then runs `Validate`,
  which reports every invalid setting at once. `Source` is a two-method interface (`Name`,
  `Apply`); the built-in ones are `File` (JSON, unknown fields refused), `Env` (variables with
  a prefix) and `Func` (flags, tests). A new origin such as a secret store is a new `Source`;
  no caller changes. Environments: development, test, staging, production (`dev` and `prod`
  accepted). A source may not change the environment, so a production file is refused when
  staging is selected. `WithContext` and `FromContext` carry the result.
- `src/logger`: `New(Options)` builds a zerolog logger without touching globals; `Setup`
  installs it as the global logger of `github.com/rs/zerolog/log` and as the default of
  `zerolog.Ctx`. Formats: `json` and `console`; colours only on a terminal and never with
  `NO_COLOR`. The package does not import `config`.
- `cli`: `New(version)` returns the root command with the global flags `--env`, `--config`,
  `--log-level`, `--log-format`. Its `Before` hook loads the config, sets up the logger and
  puts the config in the context. One command so far, `config`, prints the settings in effect.
  `main.go` only handles signals and the exit code.

Order of settings, later wins: environment defaults, the `--config` file (or `AHTO_CONFIG`),
`AHTO_LOG_LEVEL` and `AHTO_LOG_FORMAT`, then flags. The environment is `--env`, else
`AHTO_ENV`, else development. Defaults: development debug and console, test warn and console,
staging and production info and JSON.

## Alternatives considered

- A config library (viper, koanf): more formats and watching, but several more dependencies
  for two settings. The `Source` interface leaves room to add one behind it later.
- YAML or TOML files: needs a third-party parser. JSON is in the standard library.
- Reading flags through urfave's `Sources: EnvVars(...)`: it would put the environment
  variables in the command line layer, and the config package could not be used without it.
- Reflection or struct tags to map environment variables: less code per new setting, harder
  to read. The explicit table in `Env` is two lines today.

## Trade-offs

- Each new setting is added in four places: the struct, `Default`, `Validate`, and the `Env`
  table (plus a flag if it needs one).
- `Setup` writes two zerolog globals. It must run once, before other goroutines log.

## Open questions

- Whether config files should be found by convention (for example `configs/<env>.json`).
  Today a file is read only when named.
- Where secrets will come from. They do not go in config files; no secret `Source` exists yet.

## Decision

Built as proposed on 2026-11-22.

## What was built

`src/config/{config,source}.go`, `src/logger/logger.go`, `cli/cli.go`, `main.go`, with tests in
each package (`go test -race ./...` passes on go1.27.4, 2026-11-22). `main_test.go` and the
hello function were removed.

## Status log

- 2026-11-22: project made from the `blank` template, go by `iohr project init`.
- 2026-11-22: stub replaced with the layout of config, logger and command line; built.
