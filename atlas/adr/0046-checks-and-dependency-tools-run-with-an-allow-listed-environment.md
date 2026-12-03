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

## Consequences

A check that needs a token must have its Env set by its caller. Tests:
`TestRunOneHidesSecrets`, `TestRunHidesSecrets`, `TestTools`.
