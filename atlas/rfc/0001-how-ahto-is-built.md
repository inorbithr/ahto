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

### Revision of 2026-11-23: mise, and the command in `entrypoint/`

Asked (owner, 2026-11-23): "now we need mise with production ready implementation for it so
mise.toml is needed in the repo", and "main.go cannot stay in the root of the repo, we want to
use this as a module later on so please make sure it's in /entrypoint/main.go".

Found, 2026-11-23: the repository had no `mise.toml`, no Makefile, no lint config and no CI
workflow (`.github/` holds only CODEOWNERS). Versions read from proxy.golang.org, `mise
ls-remote` and the mise releases on GitHub: go 1.27.4, golangci-lint v2.15.0 (2026-10-16),
govulncheck v1.10.0 (2026-11-17), gitleaks v8.30.1 (2026-02-21); mise 2026.11.12 is the newest,
2026.9.12 is installed here.

Decided and built:

- `mise.toml` pins the four tools at exact versions; `mise.lock` (written by mise, committed)
  holds their checksums and download URLs per platform. `min_version` is 2026.9.0;
  below 2026.12.2 mise warns (study 0018, 2026-12-22).
- `GOTOOLCHAIN=local` so the pinned Go is the one that runs; `GOFLAGS=-mod=readonly` so no
  build or test edits `go.mod`. Only the `tidy` tasks clear it.
- Tasks: `build`, `run`, `release`, `clean`; `fmt`, `fmt:check`, `vet`, `lint`, `tidy`,
  `tidy:check`, `mod:verify`; `test`, `test:cover`, `bench`; `vuln`, `secrets`; and the gates
  `check` (all checks) and `ci` (`check`, then the build).
- `scripts/build.sh` builds the binaries with cgo (`CGO_ENABLED=1` since 2026-11-23, see
  ADR 0003; it was a static `CGO_ENABLED=0` build before), `-trimpath`, `-buildvcs=false` and
  `-s -w`, and stamps `main.version` from `scripts/version.sh` (`git describe`). With targets
  it writes `dist/ahto-<os>-<arch>` and `dist/SHA256SUMS`. The build lives in a script, not in
  the TOML, so one build is used by `build`, `ci` and `release`.
- `.golangci.yml` (v2 format): the standard set plus bodyclose, copyloopvar, errorlint, gosec,
  misspell, nilerr, noctx, unconvert. gosec G304 is silenced on the two lines in
  `src/config/source.go` that read a config path the operator names.
- `main.go` moved to `entrypoint/main.go`. The root of the module has no `main` package, so
  `github.com/inorbithr/ahto` can get a root library package later. Nothing imports `entrypoint`.

Proof, 2026-11-23, go1.27.4 on macOS arm64: `mise run ci` exits 0 (format, tidy, module
verify, vet, lint 0 issues, tests with race, govulncheck 0 called vulnerabilities, gitleaks no
leaks, build). `mise run release` wrote four binaries and `SHA256SUMS`.

Not done: no CI workflow runs `mise run ci` yet; the tasks were not run on Linux; binaries are
not signed and have no SBOM; govulncheck reports 1 vulnerability in a required module that
ahto's code does not call (not looked into); `go install github.com/inorbithr/ahto/entrypoint@latest`
would name the binary `entrypoint`, so install with `mise run build`.

### Revision of 2026-11-25: two binaries

To answer `ahto files` faster than `git ls-tree` (study 0008), `entrypoint/` now holds two
commands. `entrypoint/main.go` is the `ahto` front: standard library only, built with
`CGO_ENABLED=0`; it answers a cached `files` listing and otherwise `exec`s the engine with
the same arguments and environment. `entrypoint/engine/main.go` is `ahto-engine`: cgo,
DuckDB and every command. `scripts/build.sh` builds both, with the same `main.version`,
into `dist/ahto` and `dist/ahto-engine` (and `-<os>-<arch>` names for a release). The front
finds the engine next to itself, also through a symlink, so both binaries ship side by side.

### Revision of 2026-11-26: one binary again

The owner asked for one binary and for `mise install` to be all a fresh clone needs
(atlas/adr/0008). `entrypoint/main.go` is `ahto` again: cgo, DuckDB and every command,
built into `dist/ahto` (and `ahto-<os>-<arch>` for a release). It still answers the
plainest `files` form from the listing cache before it opens DuckDB. `ahto check` alone,
standard library only, is `entrypoint/check` for CI (RFC 0015). The mise `postinstall` hook
runs `scripts/build.sh` after `mise install` unless `CI` is set.

## Alternatives considered

- (2026-11-23) A Makefile: does not install or pin the tools. mise does both.
- (2026-11-23) goreleaser for releases: more than a prototype with one binary needs today; the
  `release` task can be swapped for it without changing the task name.
- (2026-11-23) `cmd/ahto/main.go`, the common Go layout: the owner named `entrypoint/`.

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

`src/config/{config,source}.go`, `src/logger/logger.go`, `cli/cli.go`, `main.go` (moved to `entrypoint/main.go` on 2026-11-23), with tests in
each package (`go test -race ./...` passes on go1.27.4, 2026-11-22). `main_test.go` and the
hello function were removed.

Revision of 2026-11-23: `src/config/{config,source}.go` and `cli/cli.go` rewritten as described
in the revision above; `go.yaml.in/yaml/v4` v4.0.0 added. Tests: `TestServiceExtendsBase`
(`src/config`) and `TestServiceCommandLine` (`cli`) cover a service that extends the base per
environment. `go vet ./...` and `go test -race ./...` pass on go1.27.4, 2026-11-23. Not built:
a secret source, hot reload, any real service.

## Status log

- 2026-11-22: project made from the Go `blank` template by `iohr project init`.
- 2026-11-22: stub replaced with the layout of config, logger and command line; built.
- 2026-11-23: YAML files, generic `Load[T]`, directory layers and service extension; built.
- 2026-11-23: `mise.toml` with pinned tools and tasks; command moved to `entrypoint/`; built.
- 2026-11-23: README rewritten for users (see below).
- 2026-11-28: help text rewritten: grouped commands, a root description, wrapping (see below).

## README for users (2026-11-23)

Asked (owner, 2026-11-23): the README "shows developer internals how to extend and is not
really that good"; write a better one.

Found: the README had 496 lines. Most of them covered the gateway's surfaces and Go
extension points, the storage adapters and migrations, and the mise tasks. None of it said
how to crawl a repository or query the lake, which is what ahto is for (PRD 0001, RFC 0004).

Decided: the README is for a person who wants to use ahto. It covers what ahto does, how to
install it, a first crawl with real output (golang/example, 2026-11-23), choosing refs,
queries, the lake on disk, the command list, configuration and security. Developer material
moved to `docs/`, with its text unchanged except for headings and links:

- `docs/gateway.md`: the gateway, its surfaces, calling an rpc, its settings, extending it
  from Go.
- `docs/adapters.md`: the PostgreSQL, ClickHouse, DuckDB and Parquet adapters, migrations,
  local servers.
- `docs/development.md`: mise tasks, cgo and cross builds, protos, repository layout.

Every default the README states was checked against the code on 2026-11-23:
`git.timeout` 1h (`src/git/settings.go`), `lake.lock_timeout` 0s, which fails at once with
exit code 75 (`src/lake/settings.go`, `cli/crawl.go`), the default branch as the default
selection, and the git environment (`src/git/env.go`: no hooks, no global or system config).

### Quick start for engineers and agents (2026-12-02)

Quick start ended in an SQL author count and `ahto serve`, and the README had no map of the
CLI, so it showed neither connecting a coding agent nor the questions ahto answers.

Decided: Quick start is install, `ahto crawl`, `ahto setup` (connects the coding agents),
three commands an engineer runs first (`explain_symbol`, `ahto security posture`,
`ahto history <path>`), then `ahto serve`. SQL is one sentence below them. A level-3 table,
"What the CLI covers", listed every command group from `ahto --help` (removed 2026-12-03:
Quick start now links `docs/commands.md`, which stays the full list). "What you get" and "The API" became tables.
The level-2 headings, and so the in-app docs addresses, are unchanged (ADR 0040). Details and
timings: study 0020, seventh pass.

Then `ahto -h` itself: urfave/cli sorts command groups by name, which put `setup` in "Serve"
after `serve`. Decided: seven groups in workflow order (Start here, Ask the lake, Look after
the lake, Gateway, Agents and peers, Look after ahto, Tools), printed in the order of their
first command by ahto's help printer, with `setup` first; Quick start runs `ahto setup`
before `ahto crawl`. Study 0020, eighth pass.

## CI cache refreshed on every run (fixed 2026-11-26)

Asked: ahto-ui reported on 2026-11-26 that CI's Go cache was frozen.

Found: `.github/workflows/ci.yml` restored and saved the Go modules, Go's build cache and
golangci-lint's cache under one key, `go-<os>-<hash of go.sum and mise.toml>`. A cache key on
GitHub is written once and never replaced, and the save step skipped on an exact hit, so the
cache stayed as first written on 2026-11-25. Every later change to Go code, and every `-race`
test build of the cgo DuckDB, was compiled from scratch, about 14 minutes a run.

Decided and built: the key ends in the commit (`...-${{ github.sha }}`). Restore matches by
prefix, first the same go.sum and mise.toml, then any, and GitHub returns the newest entry.
Each run saves what it built, even when a gate fails. Only a rerun of the same commit hits
exactly, and it then has nothing new to save. GitHub evicts the oldest entries once a
repository passes its cache quota, so the entries per commit do not pile up.

Proof: `actionlint` passes on the workflow. Whether it worked shows on the run after the
first one with the new key: the restore step names the previous commit's entry, and the
build and test steps take minutes, not about 14.

## Help text that reads well (2026-11-28)

Asked (owner, 2026-11-28): "the cli help text description is horrible we need to fix
description for cli".

Found, on commit 43698f9 with urfave/cli v3.14.0:

- The root help called ahto "the ahto command line" and had no description, so it never
  said what ahto does.
- It listed 20 commands with no groups.
- Usage lines carried whole paragraphs. 11 of the 42 lines of `ahto --help` were over 100
  columns, the longest 287, and `ahto crawl --help` was the same.
- Two lines cited design documents by their `atlas/` path, which means nothing to a user.
- `--profile` and `--pprof-listen` named their environment variable in the text and again in
  urfave's `[$AHTO_...]` suffix.
- The cause of the long lines: urfave's default `wrap` uses a line length of 10000, so it
  never wraps. Its slice flags also add a `[ --config string, -c string ]` repeat hint, and
  that hint widens the whole flag column.

Decided:

- The root gets a one-line Usage ("a code intelligence engine that runs on your machine")
  and a Description of what ahto does, three commands to start with, and where to read more.
- Every command keeps a short Usage. The detail moves into its Description.
- Commands sit in five categories: Lake (crawl, login, repo, storage, parse), Query (query,
  files, history, inspect, security, function), Serve (serve, mcp-tools, migrate, p2p),
  Setup (doctor, version, config) and Tools (cas, check).
- Help wraps at the terminal width, capped at 100 columns, and is 100 when stdout is not a
  terminal. Flag usage wraps under its own column.
- urfave's `--help`, its command layout and its GLOBAL OPTIONS on subcommands stay as they
  are. Only the text and the wrapping change.

Built, in `cli/cli.go` `wrapHelp`:

- `ucli.HelpPrinter` renders through `HelpPrinterCustom` with a `wrap` that wraps prose but
  leaves alone lines with a tab and indented example lines.
- `wrapFlags` then wraps any rendered flag line still over the width, under its usage column.
- `ucli.FlagStringer` drops the slice-flag repeat hint, since each of those flags already
  says "repeat" in its usage.
- The width comes from `golang.org/x/term`, which was already a dependency.

The texts changed in `cli/*.go`. `docs/commands.md` now uses the same five groups and adds
`function new`, `function test`, `check` and `cas`.

Proof:

- `ahto --help` is now 71 lines, the longest 100, and none cites `atlas/`. `ahto crawl --help`
  is 55 lines, the longest 100.
- `TestHelp` (`cli/help_test.go`) renders the help of every command and subcommand. It fails
  on any of these:
  - a line over 100 columns;
  - an `atlas/` path;
  - an environment variable named twice;
  - a top-level command with no category;
  - a root help that lacks the description or a group.
- `TestWrapFlags` covers the flag wrapping, and checks that an example line is never wrapped.
- `go test -tags=duckdb_arrow ./cli/...` passes on go1.27.4, 2026-11-28.

Not changed: `ahto check --help` is the standalone checker's own text (RFC 0015). It
already fits, but in development it prints the config debug line before the help.

## build:race:test builds into its own directory (#1378, 2026-12-09)

Asked: `build:race:test` failed in check-full on #1371 with "temporary file left in dist/",
though the PR did not touch the build.

Found: `scripts/build-race-test.sh` ended with `ls dist/*.tmp.*`. In one `ahto check` run,
`build`, `ingest-gate:probe` and `write-gate:probe` also run `scripts/build.sh` into `dist/`
at the same time. Each build writes `dist/ahto.tmp.<pid>` before the rename, so the check saw
another task's in-flight file. Source: the check-full log of #1371 and the script.

Decided: the test owns its output. Prefer this to ordering the task graph, which would slow CI.

Built: `scripts/build.sh` takes `AHTO_DIST=<dir>` (default `dist`, so nothing else changes).
The race test sets it to a directory inside its own scratch dir, runs its exec loops against
the binary there, and checks only that directory for `*.tmp.*`. The check is a function that
the script first proves on a scratch dir: silent when empty, firing on a planted `.tmp.` file.
The ETXTBSY exec loop is unchanged. No change to mise.toml or ci/checks.json.
`bash scripts/build-race-test.sh 3` passes on the Mac, 2026-12-09.
