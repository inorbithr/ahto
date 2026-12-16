---
kind: study
number: 40
title: Reading several repositories against plain git
status: accepted
date: 2026-12-01
public: false
summary: "ahto reads two lakes as one SQL; plain git needs a log per repository and a join. A speed row and a cross_repo bench family measure it. The first paid run stopped at its cap after 44 of 60 runs, at about 2.5 times the estimated cost per run; a trace check found why. After fixes to the harness, the tool text and an in-bench cap, all 60 runs completed for $2.43 ($0.040 a run): plain git 19/20, ahto arms 12 and 13 of 20, missing on \"in both\" counts."
---

# Reading several repositories against plain git

## Question

PRs 221 and 225 let one ahto read several lakes (RFC 0004, "Reading several lakes"; Study 0037). Is that faster than plain git, and can a bench show agents answer questions that need two repositories?

## What was checked (2026-12-01, origin/main 3c8ff66)

- The speed script held exactly one repository; a second lake needs a second crawl and a settings file with `locations:`.
- The bench task named one repository and one commit. Truth, clones and the prompt all assumed that.
- Questions only make sense when the repositories share people. In the demo lake, golang/go and golang/example share 20 author emails; solgo and ledgerd share 2; the other pairs share 0 or 1. One shared person makes the question trivial, so the picker needs at least 2 and a clear top.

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
| cross_repo-solgo-ledgerd-02 | how many people wrote in both | 2 |
| cross_repo-go-example-01 | who has most commits in both together | an author with 7535 commits in go and 2882 in example |
| cross_repo-solgo-ledgerd-01 | the same | an author with 164 total commits; the next has 141 |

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
| solgo-ledgerd-01 | 11 | 0.92 | 0.084 | 2/4, 4/4, 1/3 |
| solgo-ledgerd-02 | 10 | 0.84 | 0.084 | 0/3, 2/3, 0/3 |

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

Partly. Naming a link works: `cd go`, `git -C example` and `cd ../go-<commit>` all read the clone. A plain `ls` in the task folder came back empty every time it was run, so an agent that looks before it names sees nothing. Every wrong files-and-git answer was "unknown". In each of those runs the first loop over the repositories was refused, `ls` showed nothing, and the agent tried `git clone` and gave up. Most of that arm's misses on the solgo and ledgerd tasks come from the harness, not from git or the model.

### The fixes before the rerun (2026-12-01)

The decision was to fix first and rerun all 60 runs under a $6 cap. Each fix extends the code that was there:

1. **A cheaper start for the ahto arms (bench harness only).** The bench now asks ahto's MCP endpoint for the `source` and `function` tool groups (`?tools=source,function`; the brief view was already the default), not every group. When `-mcp` already names `tools`, it is kept. Both ahto arms get a short system note: `commits` holds one row per commit, shared by every repository; `repo_commits` says which repository has which commit; `source_get_schema` with `table` set reads one table, while no table returns about 36 KB.
2. **The query limits in the tool's first sentence.** The brief tool list keeps only the first sentence of each description. The `RunQuery` comment in the proto now says in that sentence that a query may not recurse, may not name a schema or catalog (`commits`, not `lake.commits`), may not use SUMMARIZE or DESCRIBE, and may not run past its timeout (10 s unless set, at most 60 s). The generated SDK, descriptor and API catalog were regenerated.
3. **No .mailmap where there is none.** None of the four pins has a `.mailmap`. A pin now carries `no_mailmap`. `MakeCross` sets it with `git cat-file -e <commit>:.mailmap`, and the prompt says "it has no .mailmap" for that repository. The closing line now says "after a repository's own .mailmap where it has one".
4. **The files-and-git harness.** The empty `ls` was not the links. Claude Code's Bash loads the aliases of `$SHELL`'s start-up files. On the bench machine `ls` was aliased to a tool that prints nothing outside a terminal. The bench now runs the agent with `SHELL` set to bash, which has no start-up file there. The 22 refused loops came from the sandbox's permission check, which refuses a command holding a shell variable unless Bash is allowed. The plain arms now allow `Bash`; the deny rules and the sandbox still apply. A third fault turned up in the smoke: with a relative `-work` folder, the cross-repo links pointed inside their own folder. The work folder is now made absolute.
5. **A money cap inside the bench.** `-max-usd` stops before a run could take the runs file past the cap. Runs already in the file count. Each run holds a reserve while it runs: `-run-usd` when set, otherwise the arm's mean cost so far, otherwise its `perRun` estimate. A new run starts only while spent + held + its reserve fit under the cap. When they do not, the bench waits for the runs in flight and stops if there is still no room. `-run-usd` is also passed to claude as `--max-budget-usd`, so one run cannot spend more than its reserve. `ahto bench run` has the same two flags.

### The rerun (2026-12-01, sonnet, 5 seeds, parallel 4, $6 cap)

First a smoke of 4 runs (one per arm on go-example-01, plus the files-and-git arm again after the work-folder fix) cost $0.24, $0.025 to $0.091 a run. The full run was given the rest of the $6: `-max-usd 5.76 -run-usd 0.35`, so smoke and run together could not pass $6.

All 60 runs completed, from 21:33 to 21:36 UTC with a load average of about 9. They cost $2.43, $0.040 a run, and the cap was never reached. With the smoke, the whole rerun cost about $2.67. No run was stopped by the cap or by its per-run budget. The bench writes only its runs file; nothing went to `bench/latest.json` or the site. These numbers are held.

Per arm, 20 runs each:

| Arm | Right | Seconds, mean ± sd | $ per run | First run $ per run | Estimate $ per run |
| --- | --- | --- | --- | --- | --- |
| files and git | 19 | 12.6 ± 5.2 | 0.032 | 0.038 | 0.023 |
| files, git and ahto | 12 | 13.6 ± 2.8 | 0.055 | 0.124 | 0.032 |
| ahto only | 13 | 13.1 ± 3.1 | 0.034 | 0.115 | 0.060 |

Per question, 15 runs each:

| Task | $ total | $ per run | Right: files and git / files, git and ahto / ahto only |
| --- | --- | --- | --- |
| go-example-01 | 0.53 | 0.035 | 5/5, 5/5, 5/5 |
| go-example-02 | 0.71 | 0.047 | 5/5, 3/5, 3/5 |
| solgo-ledgerd-01 | 0.58 | 0.039 | 5/5, 2/5, 5/5 |
| solgo-ledgerd-02 | 0.61 | 0.041 | 4/5, 2/5, 0/5 |

Tokens per run:

| Arm | Fresh input | Output | Cache reads | Calls |
| --- | --- | --- | --- | --- |
| files and git | 4,900 | 900 | 38,600 | 2.8 |
| files, git and ahto | 9,100 | 1,250 | 66,100 | 5.2 |
| ahto only | 3,950 | 1,170 | 61,100 | 5.2 |

What changed against the first run:

- **Cost.** A run cost $0.040 instead of $0.094. The ahto-only arm fell from $0.115 to $0.034, and its fresh input from 19,000 to 3,950 tokens; the arm with files, git and ahto fell from $0.124 to $0.055. Calls per ahto run fell from about 9 to 5.2. The ahto-only arm is now about half its old estimate; the arm with files, git and ahto is still 1.7 times its estimate.
- **The files-and-git arm was graded on the harness before.** With `ls` working and loops allowed it answered 19 of 20 (9 of 15 before). No Bash command was refused. Its remaining errors are its own: `head -n 0`, which macOS refuses (8 calls), two shell syntax errors, two paths outside the task folder and a commit asked for in the wrong repository.
- **The ahto arms now miss the counting questions.** On "how many people appear in both" (go-example-02 and solgo-ledgerd-02) the ahto arms were right in 8 of 20 runs. The wrong answers were 2,999 or 3,019, the authors of either repository, and 4 or 6 on the smaller pair. The final queries counted distinct emails over both repositories' rows (a union) or over one repository, instead of the emails found in both (an intersection). Six queries failed with a parser error because they used `both` as a name. In the arm with files, git and ahto, 3 runs on solgo-ledgerd-01 answered a commit id instead of a person. These are answers, not harness faults: no tool call was refused, and no query hit a limit in the new first sentence.

So the fixes removed the harness faults and cut cost by more than half. The right counts now say plain git is the better tool for these four questions with this prompt; ahto's arms lose on "in both", which one SQL `INTERSECT` or a `HAVING count(distinct repo_id) = 2` would answer.

## Decision

Extend what exists, with no parallel version: a task gets a `with` list; `Pins()` is the one place that lists a task's repositories; `people()` is reused for the log parsing. Old task files read unchanged. The only visible change in the report JSON is one empty `cross_repo` family row until a run fills it. No ADR: nothing here changes a rule.

## Open

Done in the rerun: the cap was agreed ($6) and the bench has its own (`-max-usd`, `-run-usd`); the ahto arms start from fewer tool groups and a schema note; the query limits are in the tool's first sentence; pins say when there is no `.mailmap`; the files-and-git arm can list and loop.

- Find why the ahto arms count a union for "in both": a sentence in the prompt, a worked example in the schema note, or a built-in function for people shared by repositories.
- The first run's refused `function_call`s came from the missing write-token header, which the bench now sends (merged separately while this rerun ran; the rerun's ahto arms made no `function_call`). Still to check: whether an unknown function name is refused for the token before it is reported as unknown.
- Update `perRun` for cross_repo from this run: $0.032 files and git, $0.055 files, git and ahto, $0.034 ahto only.
- Fill `RunOptions` in one place: `bench history run` and `ahto bench run` each build it from their own flags.
- Take the speed row on the usual quiet machines.
