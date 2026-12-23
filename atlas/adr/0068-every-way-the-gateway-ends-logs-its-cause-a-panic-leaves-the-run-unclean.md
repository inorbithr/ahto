---
kind: adr
number: 68
title: Every way the gateway ends logs its cause, and a panic leaves the run unclean
status: accepted
date: 2026-12-09
public: false
summary: "The gateway logs the signal that stops it, one end line with the exit code and signal, and a main-goroutine panic with its redacted, truncated value and stack. A panic or a return nobody asked for leaves the restart record unclean, and every unclean start logs its likely cause."
---

## Context

On 2026-12-09 at 01:35:52 UTC the local Docker gateway ended with, as reported, exit 0 and no
clean stop (issue #1334). Its log ended at 01:35:46 with no shutdown line, and the next start only
said "the last run ended with no clean stop", with no cause: the cause text existed only for a loop
of three restarts. Read-only evidence (docker inspect and logs, 2026-12-09): `ahto serve` is PID 1
with no init, the restart policy is `unless-stopped`, the memory limit is 4.5 GiB, and the
healthcheck only reports. The restart overwrote the earlier exit code, so "exit 0" could not be
checked. The query worker's `os.Exit(0)` runs only in a child started with the exact worker
argument and a parent-death signal, so it cannot end the gateway. The cause of this end was not
found.

## Decision

- **The signal is logged.** `cli.SignalContext` logs the signal (SIGINT, SIGTERM) that stops the
  process and keeps it as the context cause.
- **One end line.** For `serve`, `cli.Ended` logs one line with the exit code and the signal: an
  error (1), a locked lake (75), or a clean return (0).
- **A panic is logged.** A panic of the main goroutine logs its value, redacted of secrets and cut
  to 512 bytes (`restartlog.PanicText`), with its stack, and the process exits 2.
- **The marker follows the end.** A clean stop is recorded only for a return after a signal. A
  panic (`finishRun` re-panics to main) or a `serve` that returns with no error and no signal
  leaves the restart record unclean; the second logs a warning. A failed clean-stop write is logged.
- **A panic in another goroutine is logged too (#1339, 2026-12-09).** `safego.Go(name, fn)` and
  `safego.Recover(name)` (src/safego) wrap the long-lived goroutines: the syncer's job loop,
  schedule and folder watch, the issue sync, the debug prune, the run-table expire and prune
  loops, the code-scan workers, the p2p watch and expire loops, the p2p node start per network,
  the SIGHUP reload loop and the authority lease and group loops. A panic there logs one line with the goroutine name, the
  redacted value (`restartlog.PanicText`), the stack and exit code 2, then panics again with
  the same value. It is not swallowed: a goroutine that died half way leaves a lock held or a
  worker gone, so the process ends with exit code 2 and Go's all-goroutine trace as before.
  Stop is never reached, so the restart record stays unclean. Short and per-call goroutines are not wrapped: the protocol, mqtt and ws handlers, sync.go and
  the peer fan-out in node.go live for one request or one round and end with it, so a panic there
  is not a half-dead gateway and wrapping each would be noise.
  One function builds the line for both the main goroutine and the others:
  `safego.LogPanic` (`restartlog.LogPanic`, `cli.LogPanic` and `safego.Recover` only add their message and the name).
- **safego is light (2026-12-11).** safego imported restartlog only for `PanicText`, and restartlog
  imports `internal/redact`, which pulls the secret scanner (go-enry, net/http) and the git package
  (goose, yaml). Any light package that used safego grew: on #1497 the race test binary went from
  41 MB to 53 MB and the `build:race:test` job ran out of runner disk. The line builder
  (`LogPanic`) and the redactor hook (`safego.SetText`) now live in safego, which has 99
  dependencies, none of them another ahto package (297 before, 14 of them ahto packages, restartlog
  and the module's duckdb-linked ones among them). `restartlog`
  installs `PanicText` in its `init`, so every binary that links it (the gateway: `cli` calls
  `restartlog.LogPanic`) still logs the redacted value; one that does not link it logs only the
  value's type, never the value. `TestDepsStayLight` (src/safego) fails if safego imports
  restartlog, redact, secscan, git or duckdb again. Related: PRD 0011 (the light build), ADR 0008.
- **A worker's exit is logged with its code (2026-12-13, #1334).** The parent's line for a query
  worker that ended with no answer carries `exit_code` and `state`, and each exit of the worker
  itself (cap, parent gone, idle retire) writes one stderr line first, which the parent logs as the
  tail (study 0102).
- **The cause is logged at every unclean start**, not only in a loop (`Report.Cause`), and says
  when the cgroup did not do it (no out-of-memory kill counted, memory below the limit).
  **Changed 2026-12-23:** the cgroup's count can no longer rule memory out, because a container gets a
  new cgroup, and a count of 0, at every restart. Only the kernel's count for the whole machine can
  (study 0102, "The machine ran out of memory").

## Alternatives

- **An init process in the container** (tini or `docker run --init`): reaps zombies and forwards
  signals, but does not log why the gateway ended. Separate work, issue #1338.
- **Recover every goroutine, or swallow the panic**: wrapping every `go` statement is noise, and
  swallowing leaves a half-dead gateway; only the long-lived goroutines are wrapped and the panic
  goes on (issue #1339).
- **Guess the cause of #1334**: the evidence does not support one.

## Consequences

- The next unexplained end leaves a signal, an exit code or a stack in the log, or, for a kill
  from outside and for Go fatal runtime errors, which the process cannot log, a cause line at the
  next start that names those cases.
- A panic value is never logged whole: it is redacted and cut.
- Every `serve` run now ends through `runWith` in the entrypoint. The light build
  (`main_light.go`) is unchanged.
- Tests cover the signal path, the end lines, the panic leaving the run unclean, the redaction and
  the gateway never being the query worker.
