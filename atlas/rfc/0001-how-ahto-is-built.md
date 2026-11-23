---
kind: rfc
number: 1
title: How ahto is built
status: draft
date: 2026-11-22
public: false
summary: "How ahto is laid out: a urfave/cli v3 command line in cli/, layered YAML settings per environment in src/config that services extend, and zerolog set up in src/logger."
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

### Revision of 2026-11-23: YAML, and services that extend the base

Asked (owner, 2026-11-23): "configs should support yaml tool. And how are other services going
to extend the config, what if there's base config and service A tries to extend that config
with its own config based on the environment?"

Found, checked on 2026-11-23 at proxy.golang.org and in the README of github.com/yaml/go-yaml:

- `go.yaml.in/yaml/v4` v4.0.0 (tagged 2026-11-04) is the stable line with active development,
  maintained by the YAML organization. `go.yaml.in/yaml/v3` v3.0.6 (2026-10-13) is frozen,
  security fixes only. `gopkg.in/yaml.v3` v3.0.1 (2022-05-27) is the old path.
- Read with `go doc` and tried in tests: `yaml.Load(data, &v, yaml.WithKnownFields())` refuses
  unknown keys, also through an inline struct; loading onto a struct that already has values
  changes only the keys in the document (maps are merged, lists replaced); an empty document
  gives `io.EOF` from a `Loader`; an unquoted scalar fills an int, a bool, a duration or a
  string field as its text.

Decided and built. This replaces the `src/config` and `cli` bullets above where they differ.

- Files are YAML. JSON files still load, through the same parser. `encoding/json` is no longer
  used; the struct tags are `yaml`, and the `config` command prints YAML.
- `Load` is generic: `config.Load[T](ctx, env, sources...)`. A service's settings are a struct
  that embeds the base inline and adds its own sections:

  ```go
  type Settings struct {
      config.Config `yaml:",inline"`
      HTTP          HTTP `yaml:"http"`
  }
  ```

  `Load` calls `T.SetDefaults(env)` if present, then applies each layer, then `T.Validate()`
  if present. A service that does not declare them inherits the base ones through the
  embedding; one that does calls `c.Config.SetDefaults(env)` and `c.Config.Validate()` first.
- A `Source` now returns layers: `Layers(ctx, Request) ([]Layer, error)`, where a `Layer` is a
  name and a YAML document. Each layer is loaded onto the value in order, so a later layer
  wins key by key and an error names the file and line. A layer whose `env` key names another
  environment is refused, as before.
- Sources: `File(path)`; `Dir(dir)`, which reads `base.yaml`, then `<environment>.yaml`, then
  `local.yaml` (one machine's overrides, not read in the test environment); `Path` (a
  directory or a file); `Env(prefix, lookup)`; `Values(name, map)` with dotted keys for flags
  and tests; `Func` for anything else.
- `Env` has no table any more. `Load` lists the key paths of `T` from its yaml tags and `Env`
  reads one variable per key: `log.level` is `AHTO_LOG_LEVEL`, a service's `http.max_conns` is
  `AHTO_HTTP_MAX_CONNS`. The text is passed as an unquoted YAML scalar (`config.Raw`), so the
  field's type decides how it is read. Lists and maps cannot be set from a variable.
- The answer to "service A extends the base per environment" is the order of layers:

  ```text
  defaults of T for the environment
  configs/base.yaml             shared, every environment
  configs/production.yaml       shared, production
  configs/local.yaml            shared, this machine
  services/a/base.yaml          service A, every environment
  services/a/production.yaml    service A, production
  AHTO_* variables
  flags
  ```

  Service A's files may set the shared keys too (its own log level in production). A key that
  only service A has is refused when another program loads the same file into its own type.
- `cli`: `Flags(Options)`, `Before[T](Options)` and `ConfigCommand[T]()` are the parts `New`
  is made of, so a service builds its command line from them with its own type.
  `Options.Paths` are the directories read on every run; `--config` is repeatable and takes a
  file or a directory; `AHTO_CONFIG` is a path list. `Before` stores both `T` and the base
  `config.Config` in the context (`config.FromContext[T]`).

## Alternatives considered

- (2026-11-23) Merging raw maps from all sources and decoding once: one more function, and an
  error could no longer name the file and line it came from.
- (2026-11-23) A registry where each service registers a named section at init time: global
  state, and the full shape is not one type the compiler checks.
- (2026-11-23) Environment sections inside one file (`production:` blocks): one file per
  environment is easier to review and to keep out of an image.

- A config library (viper, koanf): more formats and watching, but several more dependencies
  for two settings. The `Source` interface leaves room to add one behind it later.
- YAML or TOML files: needs a third-party parser. JSON is in the standard library.
  (Reversed on 2026-11-23: the owner asked for YAML.)
- Reading flags through urfave's `Sources: EnvVars(...)`: it would put the environment
  variables in the command line layer, and the config package could not be used without it.
- Reflection or struct tags to map environment variables: less code per new setting, harder
  to read. The explicit table in `Env` is two lines today. (Reversed on 2026-11-23: a table in
  the base package cannot know a service's keys.)

## Trade-offs

- Each new setting is added in three places: the struct, `SetDefaults`, `Validate` (plus a
  flag if it needs one). Until 2026-11-23 the `Env` table was a fourth.
- (2026-11-23) `Env` and the key list use reflection once per load. One more dependency:
  `go.yaml.in/yaml/v4`.
- (2026-11-23) Forgetting `yaml:",inline"` on the embedded base nests it under `config:`;
  the base keys in shared files are then refused as unknown, so it fails loudly.
- (2026-11-23) The `config` command prints every setting. Secrets must stay out of the
  settings types, or get a type that prints as a placeholder.
- `Setup` writes two zerolog globals. It must run once, before other goroutines log.

## Open questions

- Answered 2026-11-23: files are found by convention inside a directory (`base.yaml`,
  `<environment>.yaml`, `local.yaml`); the directory itself is named, in `Options.Paths` or
  with `--config`. ahto itself names none yet.
- Where the shared and per-service directories live in this repository. No service exists
  yet; the tests use `configs/` and `services/a/`.
- Where secrets will come from. They do not go in config files; no secret `Source` exists yet.

## Decision

Built as proposed on 2026-11-22.

## What was built

`src/config/{config,source}.go`, `src/logger/logger.go`, `cli/cli.go`, `main.go`, with tests in
each package (`go test -race ./...` passes on go1.27.4, 2026-11-22). `main_test.go` and the
hello function were removed.

Revision of 2026-11-23: `src/config/{config,source}.go` and `cli/cli.go` rewritten as described
in the revision above; `go.yaml.in/yaml/v4` v4.0.0 added. Tests: `TestServiceExtendsBase`
(`src/config`) and `TestServiceCommandLine` (`cli`) cover a service that extends the base per
environment. `go vet ./...` and `go test -race ./...` pass on go1.27.4, 2026-11-23. Not built:
a secret source, hot reload, any real service.

## Status log

- 2026-11-22: project made from the `blank` template, go by `iohr project init`.
- 2026-11-22: stub replaced with the layout of config, logger and command line; built.
- 2026-11-23: YAML files, generic `Load[T]`, directory layers and service extension; built.
