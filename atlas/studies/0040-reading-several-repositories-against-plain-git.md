---
kind: study
number: 40
title: Reading several repositories against plain git
status: accepted
date: 2026-12-01
public: false
summary: "ahto reads two lakes as one SQL; plain git needs a log per repository and a join. A speed row and a cross_repo bench family now measure it, graded by git run in each repository."
---

# Reading several repositories against plain git

## Question

PRs 221 and 225 let one ahto read several lakes (RFC 0004, "Reading several lakes"; Study 0037). Is that faster than plain git, and can a bench show agents answer questions that need two repositories?

## What was checked (2026-12-01, origin/main 3c8ff66)

- The speed script held exactly one repository; a second lake needs a second crawl and a settings file with `locations:`.
- The bench task named one repository and one commit. Truth, clones and the prompt all assumed that.
- Questions only make sense when the repositories share people. In the demo lake, golang/go and golang/example share 20 author emails; solgo and peerd share 2; the other pairs share 0 or 1. One shared person makes the question trivial, so the picker needs at least 2 and a clear top.

## Findings

Speed, `shared_authors` (authors in both golang/go at 4f55df07 and golang/example at 7f05d217), one Mac, 3 runs, median, a busy machine (load average about 25, so read the ratio, not the seconds):

| | rows | median |
| --- | --- | --- |
| one ahto SQL over two lakes | 20 | 0.148 s |
| git log in each repository, then comm | 20 | 0.526 s |

Both give 20. The script prints a line if they differ. The row is one more key in `rows` of `ahto.speed/v1`, the same fields as the others. A quiet run on the usual machines is still to do.

Bench: the `cross_repo` family, 4 embedded tasks. True answers, from plain git on the mirrors:

| Task | Question | Answer |
| --- | --- | --- |
| cross_repo-go-example-02 | how many people wrote in both | 20 |
| cross_repo-solgo-peerd-02 | how many people wrote in both | 2 |
| cross_repo-go-example-01 | who has most commits in both together | an author with 7535 commits in go and 2882 in example |
| cross_repo-solgo-peerd-01 | the same | an author with 164 total commits; the next has 141 |

A full run would be 60 runs, about $2.30 and 640 agent seconds (`EstimateRuns`). It was not run.

## Decision

Extend what exists, with no parallel version: a task gets a `with` list; `Pins()` is the one place that lists a task's repositories; `people()` is reused for the log parsing. Old task files read unchanged. The only visible change in the report JSON is one empty `cross_repo` family row until a run fills it. No ADR: nothing here changes a rule.

## Open

- Run the 60 runs (needs the owner's go).
- Check the sandbox follows the linked clone folders.
- Take the speed row on the usual quiet machines.
