---
kind: prd
number: 8
title: ahto's history answers are measured against plain git
status: accepted
date: 2026-11-30
public: false
summary: "A repeatable benchmark that git grades. It says whether an agent answers questions about a repository's history better, cheaper or faster with ahto than with git in a clone, so claims about ahto rest on a number."
---

## Problem

Nobody has measured whether an agent answers history questions better with ahto than with plain git. Study 0009 and study 0031 found ahto's gaps one at a time, by hand. Neither said how often ahto wins, loses or ties against git, or what each answer costs.

Claims on the site, in a pitch or in a release note need a number behind them. Without one, a claim is a guess, and a gap stays hidden until a user hits it.

## Users

- **Whoever writes claims about ahto** (site, proof page, pitch). Today they cite single examples.
- **ahto's developers.** Today they find gaps from bug reports and spot checks, and cannot tell whether a change helped.

## Goals

- A fixed set of history questions with one answer each, picked from real repositories with a seed.
- Every answer checked by git at a pinned commit, never by a model or a person.
- The same agent compared with plain git, with git plus ahto, and with ahto alone, on the same model and prompt.
- Each arm reports how often it is right and how often it is right every time, plus tokens, seconds and dollars per answer.
- Anyone can run it again and get the same tasks and truths.

## Out of scope

- Questions graded by a model or a person, such as "why did this change".
- Repositories in languages other than Go, for now.
- Comparing models. One run uses one model.
- Speed of indexing as a per-answer cost. It is reported on its own line.

## Success

- The full run (60 tasks, 3 arms, 5 seeds) finishes with no infrastructure errors, and every plain git clone is unchanged after its run.
- The report gives pass@1 and pass^5 per arm and the paired difference between arms with a 95 % interval clustered by task.
- The numbers are written into RFC 0031's Results, and the families where ahto loses become the next fixes.

## Status log

- 2026-11-30: opened with `iohr atlas new`.
- 2026-11-30: accepted. Built as `bench history` (RFC 0031, ADR 0021). The smoke run passed. The full run is under way.
- 2026-11-30: the full run finished with no infrastructure errors and the clones unchanged. Results are in RFC 0031: no measured win for ahto. The losing families (blast radius, hot spot, regression for ahto alone) are the next fixes.
