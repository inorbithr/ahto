---
kind: adr
number: 21
title: The history benchmark grades with git and sandboxes the plain git arms
status: accepted
date: 2026-11-30
public: false
summary: "The history benchmark computes every answer with git on the lake's mirror at a pinned commit, and runs the plain git arms' Bash in Claude Code's OS sandbox, with the lake denied and the clone checked after each run."
---

## Context

The benchmark in RFC 0031 compares an agent with plain git against the same agent with ahto. Two choices decide whether its numbers can be trusted.

**Grading.** A model grader is cheap to write, but it cannot be repeated and it drifts with the grader's model. Questions with one answer that git can compute need no judge.

**The plain git arms' shell.** The arms must use git as an ordinary user would, with pipes, `xargs`, `awk` and temp files.

- The first smoke run used an allow-list of read-only commands. It refused `xargs`, `git diff-tree --stdin` and loops, so the arm gave up on questions it could answer. That measured the allow-list, not git.
- Skipping permissions entirely would give the agent an unconfined shell on the host. That is unsafe and not what a user runs.

**Future history.** The lake's mirrors may hold commits newer than the pin. An arm that could read them would see answers from the future.

## Decision

1. Every task's truth is computed by git on the lake's bare mirror at the pinned commit, never by ahto or a model. `check` fails if any task has no truth. A test checks every family against a small repository with hand-worked answers.
2. The plain git arms run Bash in Claude Code's OS sandbox. Writes go only to the clone and the temp folder, there is no network, Bash runs without asking, and reading the lake is denied. Prefix rules deny the git commands that fetch, move HEAD or write refs.
3. Each clone holds only the pin, with HEAD detached and no refs. After every run it is checked: HEAD at the pin, no refs, no FETCH_HEAD, and nothing changed or added. If a check fails, the run is recorded with the error and the bench stops.

## Consequences

- **Easier:**
  - Results can be repeated, and grading costs nothing.
  - The plain git arm is a fair stand-in for a sandboxed user, so a win for ahto means something.
  - A leak of future history or a changed clone stops the run instead of skewing it.
- **Harder:**
  - Only questions with one checkable answer can be measured.
  - Claude Code still refuses a loop over `$(…)` in the sandbox. Every sandboxed user gets the same refusal, so it is counted, not worked around.
  - The bench depends on the Claude Code sandbox, which runs only on macOS and Linux.

## Status log

- 2026-11-30: opened with `iohr atlas new`.
- 2026-11-30: accepted, after the allow-list smoke run showed it measured the allow-list rather than git.
