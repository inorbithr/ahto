---
kind: study
number: 102
title: Every process end of the gateway leaves a line with its cause, and a worker's exit code is logged by the parent
status: built
date: 2026-12-13
public: true
summary: "Issue 1334 (a gateway container that ended with exit 0 and no clean stop) was traced again to every code path that can end the process; none can end it silently except a kill from outside or a Go fatal error, so the cause line exists for the rest, and this change adds the worker child's exit code and state to the parent's log."
---

# What was asked

Issue 1334 (PRD 0013, RFC 0011, ADR 0008, ADR 0068): the gateway in Docker ended with exit 0 and no
clean stop, and the container restarted it. Find what can end the process that way, and make every
process end leave a log line with its cause (exit code, signal, panic); a child worker's exit is
logged by the parent with its code.

# What was found

Read on 2026-12-13 against main `d761ed89`.

- **PID 1 is tini, then `ahto serve`** (`deploy/docker/Dockerfile:88`, `ENTRYPOINT ["/sbin/tini", "--", "ahto"]`).
  tini forwards signals and exits with the child's code (128 plus the signal for a kill), so exit 0
  means `ahto serve` itself returned 0.
- **Exit 0 paths of the gateway.** `entrypoint/main.go` `runWith` is the one exit: a panic exits 2
  after `cli.LogPanic`; `cli.Ended` logs one line with `exit_code` for an error (1), a locked lake
  (75), a return after SIGINT or SIGTERM, and a return with no signal (`cli/ended.go`). `finishRun`
  leaves the restart record unclean for a panic and for a return with no signal, and logs a warning
  (`cli/ended.go`, `cli/settings.go:1200`). The restart by re-exec (`cli/serve_restart.go`,
  `syscall.Exec`) logs `restart asked for` first and keeps the PID.
- **The query worker cannot be the gateway.** The worker is the same binary started with exactly
  `__query-worker` (`src/source/isolate_unix.go:workerCommand`). `RunQueryWorker` takes the worker
  branch only when `len(args) == 2 && args[1] == WorkerArg` (`src/source/isolate.go:85`), no
  environment variable or other argument selects it, and `entrypoint/main.go:43` is the only
  caller in the program. `TestGatewayIsNeverTheWorker` covers `ahto`, `ahto serve ...`,
  `ahto __query-worker serve` and `__query-worker` alone. Its `os.Exit(0)` (idle retire,
  `isolate_unix.go:88`) and `os.Exit(1)` (parent gone, cap) therefore cannot end PID 1.
- **Other `os.Exit` and `log.Fatal` in the program**: none outside the worker, the entrypoint and a
  test fixture (`grep` over `cli`, `src`, 2026-12-13).
- **Panics**: the main goroutine is recovered and logged (exit 2); the long-lived goroutines are
  wrapped by `safego` (ADR 0068) and log the stack, then panic again.
- **What cannot log**: SIGKILL (the kernel's out-of-memory kill, `docker kill`, a host stop), SIGSTOP,
  and a Go fatal error (concurrent map write, out of memory, a DuckDB abort that raises SIGABRT or
  SIGSEGV) which the runtime prints to stderr with exit 2 and the process cannot intercept. The next
  start logs the likely cause (`restartlog.Report.Cause`).
- **Gap found**: a worker that ended with no answer was logged with a cause text and its stderr, but
  not its exit code or state, and the worker's own exits (parent gone, a cap, idle retire) wrote no
  line of their own, so the tail of the parent's log did not say which one it was.

# Decision

Most of the end paths were logged already (#1337, #1342). The cause of the exit 0 in #1334 is not
found: no code path in the current program returns 0 without a line, and the original run predates
that logging. Keep the issue as a reference (`Refs`), not a fix.

Add only what was missing: the parent's worker line carries `exit_code` and `state`, and each worker
exit writes one line to its stderr before it ends, which the parent logs as the tail.

# What was built

- `src/source/isolate.go` (`noAnswer`): `exit_code` and `state` fields on `source: a query worker ended without an answer`.
- `src/source/isolate.go`, `src/source/isolate_unix.go`: one stderr line before each worker `os.Exit` (cap, parent gone, idle).
- `entrypoint/main_test.go` `TestRunWithLogsTheCause`: a SIGTERM to the process leaves the signal lines and exit 0; a panic leaves its line and exit 2.
- `src/source/isolate_exit_test.go` `TestNoAnswerLogsTheWorkersExitCode`: a worker that exits 3 is logged by the parent with `exit_code` 3.
- `entrypoint/main.go` `runWith`: `defer stop()`, so a panic no longer leaves the signal watch registered (found when the new test raced an earlier test's watch under `-race`).
- Docs: `docs/configuration.md` says what logs and what cannot.

# What stays unproven

The cause of the 2026-12-09 end. No run of the container was made here. A recurrence now leaves a
`ahto: ended ...` line (exit code, signal), a panic line with its stack, or, after a SIGKILL or a Go
fatal error, the cause line at the next start.

# Review fixes (2026-12-13)

- Parent gone: a worker whose parent died writes its exit line to a closed fd 2. Go ends a process on a write error to fd 1 or 2 with SIGPIPE, which changed the exit status to "signal: broken pipe" (reproduced by `TestExitNoteToClosedStderrKeepsTheStatus` before the fix). `exitNote` (`src/source/isolate_unix.go`) now ignores SIGPIPE first, so the write fails with EPIPE and the status stays 1, and it waits at most 200 ms for the write, so a stalled reader cannot block the exit. The cap, parent gone and idle exits all use it.
- Signal watch: `TestRunWithStopsTheSignalWatchAfterAPanic` shows that after a panic in `runWith` a SIGTERM is no longer taken by the run's watch (it fails with the old `stop()` placement).
- Cap line content: it is built from the cap message constants and the exit code only, never query text or a path; `TestExitNoteLineHasOnlyConstants` asserts the exact lines.
