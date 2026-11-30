---
kind: study
number: 32
title: The history bench grader missed names on renamed files
status: done
date: 2026-11-30
public: true
summary: "The History bench (RFC 0031) failed every run of one line ownership task, in every arm, because the truth for a renamed file accepted the top author's email and not their name. The grader now also accepts the name git blame gives. A regrade of the full run turned those 15 runs into passes and changed nothing else."
---

## What was asked

The first full run of the History bench (RFC 0031, PRD 0008, ADR 0021) finished on 2026-11-30 with 900 runs.
One task failed in every arm and every seed, which points at the truth rather than at the agents. This study
records why, and the fix.

## What was found

The task was `ownership-example-02`: who owns the most lines of `internal/cmd/weave/weave.go` in golang/example
at commit `7f05d21`. Agents in all three arms answered "Alan Donovan", which `git blame --line-porcelain`
confirms (147 lines, the most). The grader marked all 15 runs as failed.

Line ownership truth (`ownership()` in src/bench/history/truth.go) counts blamed lines by author email. It then
adds the names and other addresses of each winning email from `people()`, which reads `git log -- <path>`. That
log stops at a rename unless it is given `--follow`. The file was renamed, so blame credited lines to an email
that the file's log never showed. That email had no aliases, so the truth accepted the email alone. An answer
with the name failed.

Commit ownership is not affected. It counts from the same log, so every email it counts has its aliases.

## What was decided

Blame already gives the name next to the email (the `author` line before `author-mail`). When an email has no
aliases from the log, the truth keeps the names blame gave for it, lowercased, as it does with every other name.
`--follow` was not used: it follows only one path, can guess wrong on files that look alike, and would change
commit ownership's counts, which this fix leaves alone.

## What was built

- src/bench/history/truth.go: `ownership()` collects blamed names per email and adds them to `Accept` when the
  email has no aliases.
- `go test ./src/bench/...` passes.

## Proof

The full run was regraded with `bench history grade` against the fixed truth on 2026-11-30. The 15 runs of
`ownership-example-02` (5 per arm) changed from failed to passed. No other run changed. The regraded numbers
are the ones in RFC 0031.
