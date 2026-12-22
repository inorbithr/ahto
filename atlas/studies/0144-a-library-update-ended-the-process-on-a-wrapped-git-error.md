---
kind: study
number: 144
title: A library update ended the process on a wrapped git error
status: built
date: 2026-12-22
public: true
summary: "urfave/cli 3.15 also looks for an exit code inside a wrapped error, so a failed git command ended ahto with git's code before main could print the error; the root command now lets the library exit only for an exit the command itself returned."
---

# What was asked

Take the grouped Go update of 2026-12-21 (pull request 1935, 11 modules). Its tests failed: package `cli` stopped in the middle of `TestAgentRun`, in the case "folder with no HEAD^", with no failed assertion. Implements PRD 0001's command line; the exit codes are those of RFC 0004 (75 when another crawl holds the lake, 1 for any other error).

# What was found (2026-12-22)

- `github.com/urfave/cli/v3` v3.14.0, `HandleExitCoder` in `errors.go`: it ends the process only when the error itself has an `ExitCode()` method, or is a `MultiError`.
- v3.15.2, the same function: it uses `errors.AsType[ExitCoder](err)`, which also looks at what the error wraps.
- `*exec.ExitError` of the standard library has an `ExitCode()` method. ahto wraps a failed git command with `%w` (`cli/agent.go`), so with v3.15.2 the library printed the error itself and called `os.Exit` with git's code. `main` never ran its own handling: no `ahto:` in front of the message, and git's exit code (128 for example) instead of 1. In a test the whole test process ended.
- The commands that choose their own exit code all return `ucli.Exit(...)` unwrapped: `check`, `check affected`, `sandbox`, `bench`, `security scan` and `tap`.
- The library calls the root command's `ExitErrHandler`, when set, for every command below it.

# What was decided

`cli.New` sets `ExitErrHandler` on the root command. The handler passes an error on to the library only when the error itself is an `ExitCoder` or a `MultiError`, the rule of v3.14.0. Every other error returns to `main`, as before the update.

Not chosen: staying on v3.14.0, which blocks later fixes of the library; or removing `%w` where a child process fails, which loses `errors.Is` and `errors.As` for callers and must be remembered at every new place.

# What was built

`cli/cli.go` (`exitOnlyWhenAsked`), `cli/cli_test.go` (`TestOnlyOurExitsEndTheProcess`), `go.mod` and `go.sum` (the 11 updates).

Diagram: art-7060d0c3c8c360321c4e (artifacts/diagrams/command-exit-handling.json)

# Evidence (2026-12-22, one Mac)

- With v3.15.2 and without the handler the new test fails: "a wrapped child failure: returned read the commit: exit status 2, exit code 2". With the handler it passes, and so do the cases for a plain error, `ucli.Exit` with a message and `ucli.Exit` without one.
- The tests of `cli`, `entrypoint` and the packages that import the updated MCP, OpenAPI, JSON schema and Parquet modules pass.

- Speed, the same code built with main's module versions and with the new ones, runs alternated, medians (6 runs each, Parquet 8), Apple M4 Pro. No time changed beyond the noise:

| Benchmark | main | new |
|---|---|---|
| `Invoke/unkeyed` (one call through the protocol layer) | 3.00 µs, 80 allocs | 2.95 µs, 80 allocs |
| `OpenStream/serial` | 44.2 µs, 35.98 KiB, 513 allocs | 41.3 µs, 36.42 KiB, 514 allocs |
| `MCPCall/explain_symbol/warm` | 643 µs, 6,002 allocs | 620 µs, 6,002 allocs |
| `MCPCall/impact/warm` | 710 µs, 7,259 allocs | 697 µs, 7,258 allocs |
| Parquet write, 100,000 rows, zstd | 8.24 ms, 245 allocs | 8.03 ms, 253.5 allocs |
| Parquet read, the same file | 13.2 ms, 400,400 allocs | 13.0 ms, 400,400 allocs |

  Opening a stream takes about 1.2 % more memory. The Parquet rows come from a temporary benchmark that is not in the repository.

# What stays unproven

The speed was measured on one Mac, not on Linux. The other ten updates are patch and minor versions; the existing tests and these benchmarks are the only checks on them.
