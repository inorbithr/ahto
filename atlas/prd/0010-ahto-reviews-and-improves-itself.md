---
kind: prd
number: 10
title: ahto reviews and improves itself
status: draft
date: 2026-12-01
public: false
summary: "ahto's own repository lives in ahto's own lake, so ahto can run its analysis functions on itself: a self-review suite scores hotspots, duplicate code, weak tests and security/perf regressions over inorbithr/ahto, ranks them, and writes an evidenced backlog into the existing task tree (PRD 0004) that a person or a build worker pulls from — a read-only sensing engine that is itself an ahto function, so every gain to the function system compounds its own ability to improve."
---

## Asked

2026-12-01, owner: "how can we get even better :) we need to build something — this is a
powerful platform, there are functions and whatnot that will help improving ahto with time by
itself." Decided in intake: build the **engine first** (read-only sensing + ranking that writes
a backlog; it changes no code on its own), mining four signals from day one — churn×complexity
hotspots, duplicate/parallel code, weak or missing test coverage, and security plus performance
regressions. The autonomous build arm and any auto-merge are explicitly later and out of scope
here.

## Problem

ahto indexes, queries and analyses git repositories, and its own repository is one of the
repositories it can index. Yet nothing points ahto at itself. The signals that say where ahto
should improve next — which files concentrate churn and complexity, where the same thing is
implemented twice (against the owner's unify rule), which central code has no test, which
findings and latency regressions are open — all already exist as ahto outputs (`hot_files`,
`impact`, `explain_symbol`, `source_run_query`, `security_list_findings`). They are produced
one question at a time, read by a human, and forgotten. There is no standing, ranked, evidenced
answer to "what is the single highest-leverage thing to fix in ahto right now," and no path that
turns that answer into tracked work. Improvement depends on someone remembering to ask.

## Users

- **The owner**, who wants one current, ranked, evidence-backed backlog of where ahto should get
  better, without commissioning each analysis by hand.
- **A build worker** (a session like the red-team loop), which wants to take the top ready item —
  with its `file:line` evidence and a proposed fix shape — and open a golden PR.
- **ahto itself**, dogfooding: the self-review is an ahto function, so it exercises and pressures
  the function API the same way any guest function does.

## Goals

- A **self-review suite** runs ahto's existing analyses over a target repository (default:
  ahto's own) and emits structured findings, each with `file:line`, a signal type, a score, and
  the evidence rows that justify it. Built on `function_*`, `source_*` and `security_*`; no new
  analysis engine.
- A **ranking** step dedupes and scores findings across the four signals into one ordered list,
  so the top of the list is the highest-leverage next fix, not the loudest one.
- The ranked list is **filed into the existing task tree (PRD 0004)** as tasks with evidence,
  not into a parallel store — so `task_list_next` already answers "what is ready now" and the
  build worker needs no new surface. Re-running updates open self-review tasks in place rather
  than duplicating them.
- The suite **re-measures after a merge**: once a fix lands and the lake re-syncs, the next run
  sees the improved signal and the item leaves the backlog — the loop closes with evidence.
- It is **read-only**: the engine changes no code and opens no PR. It only senses, ranks and
  files work.
- The self-review is itself an **ahto function** (or a thin command over the same built-ins), so
  the four signals are extensible by adding a function, not by editing a monolith.

## Out of scope

- The **autonomous build arm** (turning a task into a golden PR) — that is the next PRD; this one
  stops at a filed, ranked backlog.
- **Auto-merge / self-driving.** ahto never merges its own work; merge-guard and owner-merges
  stand. A closed no-human loop is explicitly rejected here.
- Reviewing repositories other than ahto's own in the first cut (the target is a parameter, but
  tuning and thresholds are set for ahto first).
- New analysis primitives. If a signal needs a capability `function_*`/`source_*` lacks, that is
  a separate change with its own doc.

## Success

- From a cold lake of ahto, one `ahto self-review` run produces a ranked backlog where a human
  agrees the top five items are worth doing (owner spot-check), each with correct `file:line`
  evidence — measured, not asserted.
- Every item in the backlog traces to a reproducible query or function call (no finding without
  evidence rows), enforced the same way the compare-evidence rule is: an item without proof is
  excluded.
- After a self-review-driven fix merges, a re-run drops that item automatically (close-the-loop
  test: the signal it was filed under measurably decreases).
- Running the suite over ahto adds no new MCP surface: the backlog is read through the existing
  `task_*` tools.

## Status log

- 2026-12-01: opened with `iohr atlas new`. Scope set by owner intake (engine first; four
  signals). Reuses PRD 0004 (task tree) for the backlog and `function_*`/`source_*`/`security_*`
  for sensing. RFC, ADR and the first study to follow before code; gateway was down
  (ECONNREFUSED) at writing, so live verification against the lake is pending its return.
- 2026-12-03: the engine, the task filing and `ahto self-review` are in PR 270 (RFC 0040 steps
  1 to 3), not yet merged. Goals met in the code and its tests: one ranked, evidenced list;
  `--write-tasks` files it under one self-review task and retires tasks whose signal clears,
  but only when that signal's pass completed. Not done: the nightly schedule (issue 514) and the
  live top-five check on ahto's own lake (Study 0051).
