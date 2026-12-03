---
kind: adr
number: 46
title: Checks and dependency tools run with an allow-listed environment
status: accepted
date: 2026-12-03
public: true
summary: "ahto check and the dependency watcher start their commands with childenv.Tools of the process environment, not all of it. One allow list lives in src/internal/childenv; the depwatch copy (CleanEnv) is gone."
---

## Context

`src/check/run.go` ran every check with `os.Environ()` when the repository gave no
environment, and `src/depwatch/tools.go` ran `git ls-remote` and the package tools the same
way. Every secret in the gateway's environment (API tokens, cloud keys) reached tools that
do not need them. `src/depwatch/apply.go` had its own filter (`CleanEnv`) next to the shared
`src/internal/childenv` allow list that the agent, git, source and decide packages use.

## Decision

`childenv.Tools(parent)` is the one environment for programs that run a repository's own
commands: `childenv.Base` without `SSH_AUTH_SOCK`, plus `childenv.Toolchain` (`CC`, `CXX`,
`GO*`, `CGO_*`, `MISE_*`), minus any name that reads as a secret (`TOKEN`, `SECRET`,
`PASSWORD`, `AUTH`, `COOKIE`, `SESSION`, `_KEY`, `PRIVATE`, and so on). It keeps PATH,
HOME, the XDG folders, locale, temp, proxies and certificate paths, which builds need.
`CleanEnv` is replaced by it.

Left on the full environment on purpose: the `gh` and `glab` token lookups and the user's
git credential helpers in `src/git/login.go` (they read the user's own login variables),
and test helpers and the debug toolexec build, which run only in development.

Review follow-up (2026-12-03):

- `childenv.Build` drops any kept variable whose value is a URL with a login in it
  (`HTTPS_PROXY=http://u:p@h`, a `GOPROXY` list with one entry like that, and the forms with no scheme, `user:pass@host:3128` and `//u:p@h`, which Go and curl read as http), so every user of
  `Base` gets it, not only `Tools`. A name filter alone missed these.
- A checks file has an `env` list of names (`File.Env`); `ahto check` passes them from the
  caller's environment through `childenv.Tools(parent, names...)`. Names only, no values. A
  named variable is kept even when it reads as a secret, but not when its value has a login.
- `Repo.git` (ls-files, status, rev-parse) runs with `childenv.Tools` too, since a
  `.git/config` fsmonitor setting runs code.
- `src/git/env.go` no longer has its own `keptEnv`; it uses `childenv.Base`. Git now also
  keeps USER, SHELL, LANG, XDG_* and the certificate paths, none of which carry secrets.

## Consequences

A check that needs a token lists its name in `env` of ci/checks.json. Tests:
`TestRunOneHidesSecrets`, `TestRunHidesSecrets`, `TestTools`, `TestLoginInValueIsDropped`, `TestToolsPass`, `TestEnvListPassesNamedVariables`, `TestGitDoesNotInheritSecrets`.
