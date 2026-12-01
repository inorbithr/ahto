---
kind: study
number: 40
title: Reading several repositories against plain git
status: accepted
date: 2026-12-01
public: false
summary: "ahto reads two lakes as one SQL; plain git needs a log per repository and a join. A speed row and a cross_repo bench family measure it. The first paid run stopped at its cap after 44 of 60 runs, at about 2.5 times the estimated cost per run; a trace check found why."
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

A full run would be 60 runs, about $2.30 and 640 agent seconds (`EstimateRuns`).

### The first run (2026-12-01, sonnet, 5 seeds, parallel 4)

The run went from 16:51 to 16:56 UTC with a load average of about 8. A cap of $4 was asked for. It was enforced from outside the bench: a wrapper read the runs file every 20 s and stopped the bench above $3.80. It stopped at a recorded $3.96 after 44 of the 60 runs. Two runs were stopped mid-flight and recorded no usage. Each had already made calls (one had made 14), so the real spend was about $4.0 to $4.1, at or just over the cap. The bench has no money cap of its own, only `-max-turns`. With 4 runs in flight and a 20 s poll, an outside cap can overshoot by a few runs.

These numbers are held. They are not in `bench/latest.json` or on the site.

Per arm, completed runs only:

| Arm | Runs | Right | Seconds, mean ± sd | $ per run | Estimate $ per run |
| --- | --- | --- | --- | --- | --- |
| files and git | 15 | 9 | 15.7 ± 7.6 | 0.038 | 0.023 |
| files, git and ahto | 14 | 11 | 24.7 ± 14.9 | 0.124 | 0.032 |
| ahto only | 13 | 7 | 23.0 ± 7.6 | 0.115 | 0.060 |

Over all arms a run cost $0.094, against $0.038 estimated (2.5 times). The arm with files, git and ahto cost 3.9 times its estimate. The estimate uses the per-run costs of the single-repository full run (RFC 0031). That run's ahto-only runs made 1.1 calls and read 733 fresh input tokens each. Here they made 8.8 calls and read 19,000. At the measured costs, the full 60 runs would cost about $5.60.

Per question, recorded spend:

| Task | Runs | $ total | $ per run | Right: files and git / files, git and ahto / ahto only |
| --- | --- | --- | --- | --- |
| go-example-01 | 12 | 1.05 | 0.087 | 4/4, 4/4, 4/4 |
| go-example-02 | 11 | 1.15 | 0.104 | 3/4, 1/3, 2/3 |
| solgo-peerd-01 | 11 | 0.92 | 0.084 | 2/4, 4/4, 1/3 |
| solgo-peerd-02 | 10 | 0.84 | 0.084 | 0/3, 2/3, 0/3 |

Tokens per run:

| Arm | Fresh input | Output | Cache reads | Calls |
| --- | --- | --- | --- | --- |
| files and git | 5,800 | 1,100 | 62,000 | 4.9 |
| files, git and ahto | 23,800 | 2,300 | 147,000 | 9.2 |
| ahto only | 19,000 | 2,200 | 167,000 | 8.8 |

### Where the tokens went (trace check, from the run's own traces and the server log; no rerun)

1. **The schema.** All 28 ahto-arm traces start the same way. They call `source_get_schema` with no table, then call it again for `commits`. The server log shows 60 such calls. The full schema answer is 35,845 bytes, about 9,000 to 10,000 tokens. The tool list is another 45,389 bytes. Together they explain most of the 13,000 to 18,000 extra fresh input tokens per run. They then stay in the context and are read again as cached tokens on every later turn. That gives 150,000 to 260,000 cache reads per run, against 21,500 in the single-repository run. At list prices, fresh input is roughly 40% of an ahto-arm run's cost, cache reads 35% and output 25%.
2. **Tool errors that add turns.** There were 28 errors in the ahto-only traces and 48 in the files, git and ahto traces:

   | Count | Error |
   | --- | --- |
   | 28 | `source_run_query` refused a recursive query |
   | 13 | `source_run_query` refused a 2 minute timeout (the limit is 1 minute) |
   | 17 | `source_get_file` or `source_resolve` found no `.mailmap`; the prompt tells the agent to use the repository's `.mailmap` |
   | 9 | `function_call` needed a write token |
   | 5 | `source_run_query` refused a column read through a schema or catalog name |
   | 2 | a call to a tool the arm does not have |

   Neither limit (no recursion, at most 1 minute) is said in the tool description. Each refusal costs a turn, and every turn re-reads the cached schema.
3. **The agent sandbox (files and git arm).** 22 Bash commands were refused before they ran, because they hold a shell variable (`for r in ...; do ... $r`). There were also 2 `git clone` attempts and 1 missing file.

### Do the linked clone folders work?

Partly. Naming a link works: `cd go`, `git -C example` and `cd ../go-<commit>` all read the clone. A plain `ls` in the task folder came back empty every time it was run, so an agent that looks before it names sees nothing. Every wrong files-and-git answer was "unknown". In each of those runs the first loop over the repositories was refused, `ls` showed nothing, and the agent tried `git clone` and gave up. Most of that arm's misses on the solgo and peerd tasks come from the harness, not from git or the model.

## Decision

Extend what exists, with no parallel version: a task gets a `with` list; `Pins()` is the one place that lists a task's repositories; `people()` is reused for the log parsing. Old task files read unchanged. The only visible change in the report JSON is one empty `cross_repo` family row until a run fills it. No ADR: nothing here changes a rule.

## Open

- Agree a new cap before any rerun. At the measured costs the 60 runs are about $5.60.
- Give the bench its own money cap that counts runs in flight, instead of a wrapper polling the runs file.
- Make the schema cheaper to start from: a short schema by default and the full one on request, or a compact schema hint in the prompt for ahto arms.
- Say the query limits (no recursion, at most 1 minute, no schema-qualified columns) in the `source_run_query` description.
- Ask for `.mailmap` only when the repository has one, or make a missing one a clear, cheap answer.
- Make the clone folders visible to `ls` (real folders, or the folder names in the prompt) so the files-and-git arm is not graded on the harness.
- Update `perRun`, or estimate cross_repo runs from their own family, so the next estimate is closer.
- Take the speed row on the usual quiet machines.
