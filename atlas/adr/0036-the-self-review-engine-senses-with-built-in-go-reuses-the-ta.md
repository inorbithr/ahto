---
kind: adr
number: 36
title: The self-review engine senses with built-in Go, reuses the task tree, and never writes code
status: accepted
date: 2026-12-01
public: false
summary: "The self-review engine (RFC 0040) is a built-in Go package that composes ahto's existing built-ins to sense, files its ranked backlog into the PRD 0004 task tree rather than a new store, and only ever writes tasks — it edits no source and opens no PR — so the whole capability reuses what exists and adds no new attack surface."
---

The self-review engine of RFC 0040 is built on three decisions, each taken to reuse what ahto
already has rather than grow a parallel system.

## Context

PRD 0010 asks for a standing, ranked, evidenced answer to "what should ahto improve next,"
re-measured after a fix lands. Reading `src/source/builtins.go` and `src/source/agenttools.go`
showed every signal the PRD names already exists as a built-in: churn is `hot_files`, complexity
is `largest_functions`, duplication is `duplicate_functions`/`similar_code`, test reach is
`explain_symbol`'s tests section over `exported_api`, and risk is `security_list_findings` with
`todo_comments`/`parse_errors`. The task tree (PRD 0004 / RFC 0020) is an append-only store that
already refuses a bad write and already has a read side (`task_list_next`). The owner's standing
rules are explicit: check whether a thing exists before building it, extend the smallest thing,
and never ship a parallel version of something that exists.

## Decision

1. **Sense with built-in Go, composing the existing built-ins.** A new `src/selfreview` package
   runs the built-ins through the in-process function path (`fns.Stream`) and composes their
   columns in Go; it writes no fresh analysis SQL and reimplements no signal. A WASM guest was
   rejected for the full suite because a guest cannot reach `security_*`; the three SQL passes
   remain WASM-portable later if we want them sandboxed.
2. **File into the PRD 0004 task tree, not a new store.** The ranked backlog is upserted as tasks
   under one `self-review` project, keyed `selfreview:<signal>:<file>:<symbol>` so a re-run updates
   in place and a cleared signal retires its task. A fresh findings store was rejected: it would
   split "what to do" across two places against the unify rule.
3. **The engine only writes tasks.** It calls read tools plus task writes and nothing else — it
   edits no source and opens no PR. The autonomous build arm is a separate, later PRD, so the
   sensing engine can land and be trusted read-only first.

## Consequences

- Easier: every improvement to a built-in or to the function API immediately sharpens self-review,
  and the backlog is readable through tools that already exist — no new MCP surface, no new read
  model. Adding a signal is one new pass, not a fork of a monolith.
- Harder: self-review is only as good as the built-ins it composes, so a weak signal (near-
  duplicate detection, perf regressions without a bench table) is weak until the underlying
  built-in improves — the engine must be honest about a thin signal rather than invent one.
- Bounded blast radius: the only writes are task writes, which the store already validates; a bug
  in the engine cannot corrupt source or the lake.

## Status log

- 2026-12-01: accepted alongside RFC 0040, after the reconnaissance that found all four signals
  already exist as built-ins. Implements PRD 0010.
- 2026-12-03: implemented as decided in PR 270 (not yet merged). The command reuses `analyse`, `selectRepo`, `openBackends`,
  `callRows`, `withTasks` and `printRecords`; the only new store code is the label-keyed upsert in
  `src/selfreview/file.go`, over the existing task service.
- 2026-12-03: review fix. Reconcile closes a task only when its signal's pass completed, so the
  engine's "only writes tasks" guarantee also means it never retires work it could not verify.
