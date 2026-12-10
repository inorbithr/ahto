---
kind: rfc
number: 31
title: A history benchmark against plain git
status: accepted
date: 2026-11-30
public: false
summary: "A benchmark of 60 history questions about five Go repositories, each with a single answer computed from git. It compares an agent with plain git, the same agent with git plus an eight-tool ahto profile, and an agent with only ahto, over five seeds per arm. It reports pass@1, pass^5, tokens, time and dollars, plus a paired 95 % interval clustered by task. Index time is reported separately."
---

## Problem

Study 0009 and study 0031 found where ahto's tools fall short of plain git. Each gap was found one at a time, by hand. Nothing measured them together, so these questions had no answer:

- Does an agent answer history questions better with ahto than with git in a clone?
- Does adding ahto to git help, or does it only add tool calls?
- What does each setup cost per answer, in tokens, seconds and dollars?

A claim on the site or in a pitch needs a number behind it. The number must come from a run that anyone can repeat, on tasks whose answers git can check without a person.

## Proposal

The benchmark is `bench history`, with five steps: make, check, grade, run and report.

### Tasks

There are 44 tasks in five families (the table below). Each task has one answer:

| Family | Question | Answer |
| --- | --- | --- |
| ownership | Who has the most commits, or the most lines at the pin, in this file? | an author (name or email, after `.mailmap`) |
| blast_radius | Which file changes most often in the same commit as this one? | a path |
| regression | Which commit added this line? | a commit (7 or more hex characters) |
| security_fix | Which commit fixed this CVE? | a commit |
| hot_spot | Which file changed in the most commits in this time window? | a path |

The repositories are golang/go and tokio-rs/tokio, two large public projects in two languages. Each is pinned at a head the lake mirrored (golang/go `c58fec1c`, 2026-11-28; tokio `d64421a1`, 2026-12-02). Until 2026-12-03 the bench also used the four repositories of the ahto demo; see "Public repositories only (2026-12-03)".

Each family has 4 tasks on golang/go and 4 on tokio, 8 a family. security_fix is the exception: all 12 of its tasks are on golang/go, because only its commit messages name CVEs. That makes 44 tasks.

A sixth family, `lookup`, holds Study 0009's first test: eight kinds of question (a function's file and line, the
most changed file in the last N commits, a directory's top author, a type's exported methods, the commit thadded a file, a package's files and lines, a function's call sites, go.mod's direct requirements). Its 16 tasks
are picked by hand in `lookup.json`, not by `make`, eight on golang/go and eight on tokio (Rust: a `fn` for a
function, an inherent `impl` block's `pub fn` for a type's methods, `Cargo.toml` for the requirements), and
checked with plain git like the others. Run it alone with `-only lookup`.

### Selection rules (`make`)

`make` picks tasks from the mirrors with a fixed seed. These rules keep every answer unambiguous:

- Vendored paths, test data and generated files are skipped: JSON, lock files, sum files and fixtures.
- A regression line must meet all of these conditions:
  - It is unique in its file.
  - It was added by one commit that is not the file's first.
  - It was never removed or added again.
  - `git log -S` and `git blame` both name the same commit.
- A hot_spot window is a calendar window in the last ten years with at least five commits and one file ahead of the rest. Months are tried first, then quarters and years, then weeks.
- The number of candidates per family is capped. A repository without enough clear answers makes `make` fail rather than search its whole history.

### Checker (`check`, `grade`)

The truth of every task comes from git on the lake's bare mirror, at the pin. It never comes from ahto. `check` fails if any task has no truth.

Grading reads the reply's last `ANSWER: {...}` line:

- A commit passes on any prefix of 7 or more characters of an accepted id.
- A path must match exactly, apart from a leading `./`.
- An author passes on any accepted name or email of the winner after `.mailmap`.
- A tie accepts every tied winner.

`grade` grades one answer by hand, to check the checker. A test builds a small repository with a mailmap alias, a tie, a CVE fix and a busy window, and checks every family against answers worked out by hand.

### Arms (`run`)

All three arms use the same model, prompt, turn limit and timeout. They differ only in their tools:

- **files_git:**
  - Bash, Read, Grep and Glob in a clean clone at the pin.
  - The clone is a new repository that has fetched only the pin. HEAD is detached, and there are no branches, tags, remote or FETCH_HEAD, so nothing newer than the pin can be read.
- **files_git_ahto:** the same, plus ahto's eight-tool profile:
  - `source_list_repositories`, `source_get_schema`, `source_run_query`, `source_get_blame`, `source_list_history`, `source_get_commit` and `source_get_file`.
  - `function_call`, for built-ins such as `explain_symbol`.
  - Every other ahto tool is denied.
- **ahto_only:** every ahto tool that only reads, plus `function_call`, and no shell or file tools.

The plain git arms run Bash in Claude Code's OS sandbox:

- Writes are allowed only in the clone and the temp folder.
- There is no network, and no command can escape the sandbox.
- Bash runs without asking, so pipes, `xargs`, `awk` and temp files work as they do for any sandboxed user.
- Claude Code still refuses a loop over `$(…)`, which it cannot check before it runs. Every sandboxed user gets the same refusal.
- Reading the lake is denied, because its mirrors hold history after the pin.
- Prefix rules deny the git commands that fetch, move HEAD or write refs.

After each run of a plain git arm, the clone is checked: HEAD at the pin, no refs, no FETCH_HEAD, and nothing changed or added, ignored files included. If any check fails, the run is recorded with the error and the bench stops.

The first smoke run used an allow-list of read-only git and text commands instead of the sandbox. It refused `xargs`, `git diff-tree --stdin` and loops, so the plain git arm gave up on questions it could answer. That measured the allow-list, not git.

### Runs and report

- **Runs:**
  - Each line of the JSONL output records one run:
    - The task, arm, seed and model.
    - Whether it passed, and the answer.
    - Tokens (in, out and cached), dollars, seconds and tool calls by name.
    - The tool calls that came back as errors.
    - A short trace of each call, and the end of the reply.
  - The run resumes from its output file.
  - It stops after three runs in a row fail before the model answers.
- **`report` shows:**
  - Per arm: pass@1 (the mean over tasks of each task's pass rate), pass^k (the unbiased chance that k runs of a task all pass; tasks with fewer than k runs are left out, and the table prints `n/a` when that leaves none, as on a 3-seed run with the default k of 5) and mean tokens, calls, tool errors, seconds and dollars.
  - pass@1 by family.
  - For each pair of arms, the paired difference in pass@1 with a 95 % percentile bootstrap interval that resamples tasks, since one task's seeds are not independent.
- **Index time:** how long ahto took to index the five repositories goes on its own line. It is paid once, so it stays out of the per-run numbers.

### The site's file (`report -json`)

`bench history report -json` writes the same summary as one JSON document to stdout, schema `ahto.bench.history/v1`. A bench run redirects it straight to the site's `bench/latest.json`, which the site reads for its bench section. No script sits in between, and the text report and the file come from one summarizer, so they cannot disagree. It is the bench's counterpart of the speed file in RFC 0010.

- **Top level:** `schema`, `measured_at` (the newest run's start, UTC, to the second), `model`, `runs`, `tasks`, `seeds`.
- **`arms`:** in the order `files_git`, `files_git_ahto`, `ahto_only`, skipping an arm with no runs. Each has runs, tasks, pass@1, dollars per run, mean and median seconds, `seconds_p50`, `seconds_p95` and `seconds_p99`, mean calls and mean tokens in, out and cached.
- **`families`:** per family that has runs in some arm, in the families' order, then per arm: pass@1, dollars per run, mean seconds and `seconds_p50`, `seconds_p95`, `seconds_p99`. A family nobody ran is left out, so a lookup-only run lists only `lookup` (the text table does the same).
- **`questions`:** one per task that has runs, in the task file's order, with its id, family, repository, the commit to 12 hex digits and the question sentence. Per arm: passed, runs, dollars per run and mean seconds. A run whose task is not in the task file (`-tasks`, the embedded set by default) still counts in `arms` and `families` and is left out of `questions`.
- **Percentiles (added 2026-12-07, still v1):** `seconds_p50`, `seconds_p95` and `seconds_p99` are nearest-rank over the arm's run times (the ceil(q*n)-th of the sorted values, no interpolation), so with 48 runs p99 is the slowest run. `seconds_median` is unchanged and averages the two middle runs when n is even, so it can differ from `seconds_p50`. The text report prints the three beside the mean seconds.
- **Rounding:** pass@1 and dollars to 4 places, seconds to 1, calls to 2, tokens to whole numbers.
- **The question sentence** is `Task.Question`, the same sentence the agent's prompt asks, so the site shows exactly what was asked. With it, the regression prompt now asks its question first, with the line quoted, and gives the line verbatim after it; the other families' prompts are unchanged.

### Any repository (`ahto bench run`)

`ahto bench run --repo <url|path|name>` runs the bench on one repository someone picks, with no task file (ADR 0023).

- **Repository:** a URL, a local repository, or a repository already in the lake by name or id. It is synced through the crawl and sync code. One already in the lake is synced in place, never copied.
- **Pin:** the head of the default branch after the sync.
- **Questions:** `--questions` per family (default 3) from `--families` (default all five), picked by `make`'s code with its fixed seed. A family takes what the history gives, so security_fix is empty when no message names a CVE, and the table says why.
- **Arms:** `--arms`, default `files_git,ahto_only`; `files_git_ahto` may be added. `--seeds` defaults to 1.
- **ahto:** with no `--mcp`, the command starts ahto's own gateway in process on 127.0.0.1, on a free port, over the lake it synced, and stops it at the end.
- **Before spending:** it prints the runs to do and a rough estimate of dollars and time, priced from `--out` when it has runs and from the full run below otherwise. On a terminal it asks; without one it needs `--yes`. A missing agent key fails before anything runs, naming `AHTO_AGENTS_CLAUDE_API_KEY`.
- **Output:** per family and overall, for each way: right answers, dollars per question and seconds per question. Then one line: `ahto alone vs files+git: X× cheaper, Y× faster`, or more expensive and slower when that is what was measured. `--out` keeps the runs as JSON lines and resumes; `--json` writes the `ahto.bench.history/v1` document.
- **Code:** the same `make`, checker, run loop and report as `bench history`. `ahto bench history` passes through to the bench binary's commands.

## Alternatives considered

- **Grade with a model:** this is cheaper to write, but it cannot be repeated and drifts with the grader. Git gives one answer.
- **Questions written by hand:** few, and biased toward what ahto is known to do well. A seeded `make` from the mirrors avoids both problems.
- **A shell allow-list instead of the sandbox:** tried first. It refused ordinary pipelines and made plain git look worse than it is.
- **Skip the sandbox (bypass permissions):** this would give the agent an unconfined shell on the host. That is not a fair stand-in for a user, and it is not safe.
- **Answer from the mirror rather than a clone:** the mirror has history after the pin, so the plain git arms would see answers from the future.

## Trade-offs

- Only questions with one checkable answer are measured. Questions like "why did this change" or "is this safe" are not.
- Five Go repositories, one of them very large. The results say nothing yet about other languages or about monorepos of other shapes.
- ahto's arms read the lake, which may hold commits after the pin once it syncs again. Every prompt names the pin commit and says to count nothing newer, and ahto's tools take a commit, so the arms answer the same question. A sync during a run is the one way the arms could differ.
- One model per run. Comparing models means running the bench again.
- The plain git arms pay no index time and ahto's arms pay it once. The report keeps the two apart rather than spreading index time over runs.
- A full run is 60 tasks × 3 arms × 5 seeds = 900 agent runs.

## Open questions

- security_fix depends on CVE ids appearing in commit messages. ahto's recall on that family is the first gap to check after the full run.
- Whether to add a family for questions about code, such as callers of a symbol, where `function_call` should matter more.

## Decision

Accepted. The benchmark is built as proposed, with the plain git arms in Claude Code's sandbox and the clone checked after every run. The full run of 900 runs fills in the results below.

## Results

Smoke run, 2026-11-30: 5 tasks (one per family), 1 seed per arm, all arms sandboxed or ahto-only as above.

| Arm | pass@1 | Calls | Tool errors | Seconds | $/run |
| --- | --- | --- | --- | --- | --- |
| files_git | 1.000 | 2.4 | 0.2 | 11 | 0.031 |
| files_git_ahto | 1.000 | 2.0 | 0.4 | 9 | 0.046 |
| ahto_only | 1.000 | 3.0 | 0.2 | 12 | 0.057 |

No infrastructure errors, and every clone was unchanged after its run. The smoke run checks the harness and says nothing about the difference between arms.

Full run, 2026-11-30 (21:33 to 22:14 UTC): 60 tasks, 5 seeds per arm, 900 runs, model Sonnet, 4 in parallel. ahto was a local development build (it reports version `dev`). No infrastructure errors, and all five clones were unchanged at the end. The grader had one bug: line ownership on a renamed file did not accept the top author's name (ownership-example-02 failed in all 15 runs with the right answer). The numbers below are regraded with the fix, which changed those 15 runs and no others.

| Arm | pass@1 | pass^5 | Calls | Tool errors | Seconds | $/run | $ total |
| --- | --- | --- | --- | --- | --- | --- | --- |
| files_git | 0.997 | 0.983 | 2.1 | 0.3 | 10 | 0.023 | 7.04 |
| files_git_ahto | 0.993 | 0.967 | 2.1 | 0.4 | 10 | 0.032 | 9.58 |
| ahto_only | 0.943 | 0.883 | 3.2 | 0.7 | 12 | 0.060 | 18.06 |

pass@1 by family:

| Family | files_git | files_git_ahto | ahto_only |
| --- | --- | --- | --- |
| ownership | 0.983 | 1.000 | 1.000 |
| blast_radius | 1.000 | 0.967 | 0.900 |
| regression | 1.000 | 1.000 | 0.900 |
| security_fix | 1.000 | 1.000 | 1.000 |
| hot_spot | 1.000 | 1.000 | 0.917 |

Paired difference in pass@1, 95 % bootstrap interval over the 60 tasks:

- files_git minus files_git_ahto: +0.003 [-0.007, +0.013]. A tie.
- files_git minus ahto_only: +0.053 [+0.010, +0.110]. Plain git is better.
- files_git_ahto minus ahto_only: +0.050 [+0.010, +0.103].

What it says. On these questions an agent with plain git already answers almost every one. Adding ahto to git changes nothing measurable and costs about 40 % more per run. ahto alone answers fewer and costs about 2.6 times as much. ahto has no measured win on this set. Its misses alone are the next fixes:

- blast_radius-go-04 (5 of 5) and blast_radius-goesl-02 (1 of 5): the files that change with a file.
- hot_spot-go-04 (5 of 5): the most changed file in a window.
- regression-go-01 (2), regression-go-04 (1), regression-peerd-01 (2), regression-solgo-02 (1): the commit that added a line.

Index time for the ahto arms was not measured in this run. The repositories were already indexed.

`ahto bench run` smoke run, 2026-12-01: ahto's own repository at 0c114fcabbc9, one ownership question, 1 seed, Sonnet, a fresh lake. Crawl and index took about 8 seconds. Both ways answered right. files+git: $0.031 and 10 s. ahto alone: $0.067 and 6 s, with one tool call. The closing line read "ahto alone vs files+git: 2.2× more expensive, 1.7× faster (right 1/1 vs 1/1)". One question says nothing about the difference; it checks the command end to end.

## Status log

- 2026-11-30: opened with `iohr atlas new`.
- 2026-11-30: accepted. Built `bench history` (PRD 0008, ADR 0021). The plain git arms moved from a shell allow-list to Claude Code's sandbox after the first smoke run.
- 2026-11-30: renumbered from 0030, which an agent-dispatch RFC also took.
- 2026-11-30: full run done, results above. Plain git ties git with ahto and beats ahto alone.
- 2026-12-01: `report -json` writes the site's `bench/latest.json` (schema `ahto.bench.history/v1`), replacing a one-off conversion script; `report` takes `-tasks`. Checked against the full run: arms and families equal the file the site already had.
- 2026-12-01: the `lookup` family (Study 0009's first test) joins the embedded tasks; results in Study 0009. `bench run --repo` and `make` pick every family but lookup (`PickedFamilies`), since its questions are hand-picked.
- 2026-12-01: `ahto bench run --repo` runs the bench on any repository: questions picked at run time, ahto served in process, an estimate and a confirmation before spending (ADR 0023).
- 2026-12-03: the bench runs on public repositories only, golang/go and tokio-rs/tokio; see "Public repositories only (2026-12-03)".
- 2026-12-03: `report` prints pass^k as `n/a` when no task has k runs (a 3-seed run printed pass^5 = 0.000), and the text table and `-json` list only the families that ran (a lookup-only run listed six empty families, as 0.000 in the text).

## Public repositories only (2026-12-03)

The bench's own repositories were golang/go plus the four of the ahto demo, three of which are small projects of
one owner. A result on them says little to a reader who does not know them, and one of them decided the last run
(its `go.mod` miss, "Requires replaced by a local folder" in Study 0009). The bench now uses two large public
projects in two languages:

| Repository | Pin | Files | Why |
| --- | --- | --- | --- |
| golang/go | `c58fec1c` (2026-11-28) | Go | the largest Go history; the only one whose commit messages name CVEs |
| tokio-rs/tokio | `d64421a1` (2026-12-02) | Rust | a large Rust workspace; shares 100+ authors with golang/go, so `cross_repo` has real answers |

What changed:

- `make.go`: the pins are golang/go (4 a family, 12 security_fix, a floor of 15 candidates) and tokio (4 a family).
  The `cross_repo` pair is golang/go and tokio. `tasks.json` (44 tasks) and `cross.json` (2) are regenerated with
  `ahto bench history make`, seed 20261130.
- `lookup.json`: 16 new hand-picked questions, the same eight kinds, one per kind on each repository.
- `lookup.go`: a task has `lang`; `rust` reads Rust. `definition` and `call_sites` match `fn name`; `methods`
  counts the `pub fn` of a type's inherent `impl` blocks (not `impl Trait for T`, not `pub(crate)`); `package_size`
  counts `.rs` files; `requires` reads `Cargo.toml`'s `[dependencies]` and `[dependencies.name]` tables and accepts
  the version as written or without its `^`, `~` or `=`.
- `lookup_test.go`: a Rust fixture (a workspace crate with a trait impl, a `where` clause, a `pub(crate)` method,
  a dependency table and target and dev dependencies) and five cases, one per Rust reader.
- `call_sites` reads code only: a name inside a string, a raw string or a rune literal is not a call, and a `//`
  inside a string no longer cuts the line (`codeOnly`). Before, golang/go's `url.ParseRequestURI` counted 11, two of
  them inside test strings; git and a reading of the 9 lines say 9. The fixture has a Go file with the name in a
  string, a raw string and after `"https://…"`, and a Rust `fn` with lifetimes and the name in a string; both cases
  fail on the old grader (5 for 4, 4 for 3).
- `lookup-tokio-02` asks for the most changed file in the last 40 commits, not 20: in the last 20 the top file led
  by one commit, too close to grade fairly; in 40, `.github/workflows/ci.yml` leads with 7 against 5.

Checked: `ahto bench history check` gives every one of the 62 tasks one answer or a named tie, with no empty
truth. The tokio lookups were checked by hand against `git show` at the pin: `watch.rs` was added by `2b909d68`,
`Notify` has 7 `pub fn` in its `impl Notify` block, and `consume_budget` has 14 call sites (17 lines name it; its
definition, a test helper's definition and a doc comment are not calls).

Results on these repositories are in Study 0009, "Public repositories (2026-12-03)". Results before this date are on
the old set and stay as they were.

## Several repositories (2026-12-01)

Asked: measure the reading of several lakes (RFC 0004, "Reading several lakes") against plain git. Study 0040 has the numbers and the reasons.

Built, in two parts:

- Speed, no agent. `scripts/speed.sh` gets a row `shared_authors`: how many authors wrote in both golang/go and golang/example. ahto answers it with one SQL over two lakes (a settings file with `locations:`). Git needs a log in each repository and a `comm` of the two lists. Same run rules and JSON as the other rows, so the site's table reads it as one more row. `LAKE2`, `SOURCE2` and `PIN2` set the second lake; `CRAWL=0` leaves the row out.
- History bench. A new family `cross_repo` for questions that need two repositories. A task now has `with`, a list of further repositories at their pins (`RepoAt`); the old tasks have none and read as before. Two kinds: `shared_top` (of the people who wrote in every repository, who has the most commits in all of them together) and `shared_people` (how many people wrote in every repository). People are told apart by author email after each repository's own `.mailmap`. Truth is plain git run in each repository's mirror. The files arms get one clone per repository, linked into one folder; ahto arms use the lake. The tasks live in `cross.json`, written by `bench history make -cross` (kept apart like `lookup.json`, so a plain `make` does not drop them). `bench run --repo` is one repository and skips the family (`PickedFamilies`); run it with `bench history run -only cross_repo`.

Not done: no paid run. A full run of the 4 embedded tasks is 60 runs (4 tasks, 3 arms, 5 seeds), about $2.30 and 640 agent seconds by `EstimateRuns`. That is the bench's own price table; ADR 0023 still holds, so ahto runs it only with the owner's go. Whether Claude Code's sandbox follows the linked clone folders is untested until then.
- 2026-12-01: `cross_repo` family and the `shared_authors` speed row (Study 0040); 4 embedded tasks, no paid run yet.

## The claude-code arms (2026-12-07)

Two more arms of the same bench ask the questions inside Claude Code itself (headless
`claude -p`): `claude_code` (Claude Code in a fresh checkout at the pin, no ahto) and
`claude_code_ahto` (the same, with ahto's MCP and the ahto-mcp skill that `ahto setup` installs).
They use the same questions, the same grader (plain git on the lake's mirrors) and the same
report. They are not in the default arms: `bench history run` refuses them and points here.

How to run (on a server with the lake, not on a laptop):

1. `bench history claude-code` prints the number of `claude -p` runs and stops.
2. `bench history claude-code -first-call` makes exactly one trivial call. Check in the Console
   that it was not billed as API usage.
3. `bench history claude-code -confirm` writes the marker (no model call). It refuses before step 2.
4. `bench history claude-code -go` runs the tries, one at a time. A rerun skips the tries already
   in `-out` (default `claude-code-runs.jsonl`). `-only`, `-seeds` (default 3), `-arms`, `-mcp`
   (default the public demo gateway), `-lake`, `-model`, `-max-turns`, `-timeout` and `-work` are as in `run`.
5. `bench history report -in claude-code-runs.jsonl` is the same report. The dollar column of these
   arms is labelled "notional (subscription)" (JSON: `usd_note`).

Billing rules the harness enforces:

- Subscription login only. It refuses to start when `ANTHROPIC_*`, `CLAUDE_CODE_USE_*`,
  `CLAUDE_CODE_OAUTH_TOKEN`, an AWS model credential or a Google credential is set (names are
  printed, never values), and runs `claude` with ahto's allow-list environment, so none can leak in.
- `claude auth status` must say a claude.ai login with a plan; anything else is refused.
- The first-call gate above. The marker lives in the user's config folder, not in a checkout.
- Every try, and the first call, reads `apiKeySource` from the stream's init line as it arrives and
  is cancelled unless it is `none` (a missing line counts too). Claude Code's reference lists
  `ANTHROPIC_API_KEY`, `apiKeyHelper` and `/login managed key` as the key sources it reports
  (read 2026-12-07). The run stops with a distinct error and the same stop file as a limit.
- No fallback to a key or to usage credits. A rate or usage limit (five-hour, weekly) or a
  low-credit message stops the run: the finished tries stay in `-out`, `-out.stopped.json` says
  where it stopped, and the same command resumes after the reset.
- Tries are sequential, each saved as it ends. Each try has its own scratch checkout at the pin,
  removed after it. The ahto arm reads a gateway that is not this machine (loopback is refused
  unless `-local-gateway`), and the gateway must list the questions' repositories.
- Per try it records turns, tool calls by tool, input, output and cached tokens, and seconds,
  from Claude Code's `stream-json` output.

## A fix task through the dispatch, and the leak guard (issue 1347, 2026-12-09)

Asked: the fix family of PR 1250 (Study 0009, round 2) runs claude on the host, so the sandbox MCP
chain of RFC 0030 (pin 1295, route 1301, credential 1307, opt-in 1313, expiry 1314) is never reached.
Found: only `ahto agent run --on <peer> --mcp` (AgentService Run with `mcp` set) reaches it, and it
returns the run's diff as a patch event; the lake of a task repository also holds the upstream fix
commit, so the MCP history could show the answer (Study 0009).

Decided and built (`src/bench/history/fixdispatch.go`, tests in `fixdispatch_test.go`):

- `DispatchFix` sends the same Run request as the CLI (`on`, `repo_url`, `commit` = the task's base,
  `mcp` true), reads the patch event, proves it with `Patch.Check` (sha256 and base), applies it to a
  copy of the bench's clean clone with `workspace.ApplyIn` (the code `--apply` uses), and hands the copy
  to a `FixGrader`. There is one grader: the caller passes the fix family's `gradeFix` (a closure over
  its task), so the dispatch grades exactly as `runFix` does. A run with no patch, an empty or truncated
  diff, or a patch that does not apply is recorded as a fail; a run error or a patch for another base is
  an error, not a grade.
- `CutLake` builds the run's repository from a mirror cut at the base commit (for a batch, the oldest
  task commit of the repository): a bare repository holding the base and its ancestors, crawled with
  `crawl.Crawl` and derived with `query.Derive` (the code `ahto crawl` runs), filed under the URL the
  run names so the peer's sandbox pin finds it.
- The guard: `NoLeak` answers `ErrLeak` when the lake mirror holds the fix commit at all (a mirror a
  full crawl made once keeps the object after refs move). `CutLake` checks the cut and the lake, and
  `DispatchFix` checks again before it calls the peer, so no run starts on a leaking lake. A lake th  already holds the repository in full is refused; use a new lake.
- The MCP opt-in is an AND (issue 1313): `DispatchFix` sets `mcp`, but the peer must also have
  `agents.claude.sandbox_mcp` on, or it refuses the run with FAILED_PRECONDITION. The bench operator
  turns that setting on at the peer; `DispatchFix` turns the refusal into `ErrPeerMCP`, which names the
  peer and the setting.
- The guard also reads the lake's `repo_commits` rows (`NoLeakLake`), so a pruned mirror under rows
  that hold the fix is refused; a fix reachable only by a tag or another branch name is in the mirror
  and refused too (tested). `FixDispatch.Lake` is required.
- One tail for the bench's crawls: `syncer.RunRow` (crawl, derive, parse, catalog row) and
  `crawl.Input.WithIdentity` serve both `benchSync` (cli/bench.go, which reuses the repository) and
  `CutLake` (a fresh cut). The cut is now parsed too.
- Not built here: the wiring in the fix family itself, which lives in PR 1250 (built there, 2026-12-09, below).

Wiring in PR 1250: for a task t, `DispatchFix(ctx, FixDispatch{Client: agentClient, Peer: peer, Model: m, Mirror: cutMirror, Clone: b.clones[t.RepoID], Git: lakeSettings.Git}, FixTask{RepoURL: the repository's https URL, Source: lake mirror or clone, Base: t.Commit, Fix: t.Fix, Prompt: t.Text}, func(ctx, dir) { return b.gradeFix(ctx, t, dir) })`, after `CutLake` for each repository once.

Wired in PR 1250 (2026-12-09): `bench history run -peer <peer> -gateway <addr> -peer-lake <dir>` sends the
`files_git_ahto` arm of the fix family through `DispatchFix`; `files_git` keeps the host `runFix`. With no
`-peer` both arms take the host path as before. `setupFixPeer` (fix.go) opens the new peer lake (it
refuses the bench's own lake, which holds the fixes) and calls `CutLake` once per repository, at the oldest
task commit of that repository, before the first run. The grader is the closure over `gradeFix`; there is
one grader and one crawl path. A task whose base is newer than its repository's cut has no base in the
peer's lake: `dispatchFix` refuses it (not recorded), so a repository with several tasks needs its tasks
cut at the same base or one run per base (follow-up). A leak, a missing base or a peer without
`agents.claude.sandbox_mcp` is an infra error: not recorded, and three in a row stop the run. Tests
(`fixpeer_test.go`, fake peer, tiny repository): the peer arm sends `mcp` and grades the returned patch
with the fix's own tests; a leak is refused in setup before any peer call; the without-ahto arm runs the
host agent and calls no peer. No model, peer or server was run.

Revised in PR 1250 (2026-12-09, after review): the cut is per base commit, not per repository. One cut the oldest task left a repository's newer tasks without a base, and one cut at a newer base holds an older
task's fix. `setupFixPeer` now calls `CutLake` once per fix task into its own lake, `-peer-lake/<task id>`,
so every task has its base and no task has its fix (`NoLeakLake` stays true per task). Cost: 12 cuts for
the 12 tasks instead of 3. Measured on the Mac with a two-commit repository: 1.2 s and 160 KB a cut
(mostly fixed cost). Estimated for the real repositories (go-humanize, pflag, python-humanize, each a few
thousand commits): a crawl and parse of that history per cut, seconds to tens of seconds and tens of MB,
so under 10 minutes and under 1 GB for 12 cuts; not measured. A refusal (a lake that leaks the fix, or
no cut) is a row with `outcome: refused`: not a pass or a fail, left out of the report's stats, and not
counted toward the stop after three failures. Real failures (a peer error, a peer without
`sandbox_mcp`) are still unrecorded infra errors and still stop the run after three in a row.

Peer-served lake guard in PR 1250 (2026-12-09, after the second review): `RunRequest` names no lake and
carries no cut, and `SourceService.RunQuery` has no `on` field, so no query goes through the peer's route:
the bench cannot probe what the peer's MCP serves (a probe through the dispatching gateway would read thgateway's lake, not necessarily the peer's). Until #1355, `-peer` is therefore refused unless
`-peer-lake-served` is set. The flag is the operator's promise that the peer serves each task's cut from
`-peer-lake` and no other lake; the local `NoLeak` and `NoLeakLake` checks prove only the local cut. Before
#1355 no with-ahto run is trustworthy unless that promise is true. Test: `TestFixPeerRefusedWithoutThePromise`.

## Serving the per-task lake to the with-ahto run (issue 1355, 2026-12-09)

Asked: PR 1250 cuts one lake per fix task at its base commit, but a peer's gateway serves its normal
lake, so a with-ahto run's MCP may see the upstream fix. Today `-peer` is refused unless
`-peer-lake-served` (the operator's promise, PR 1250). Goal: the MCP of the run reads exactly the
task's cut lake, and the bench proves it.

Found (code read on origin/main da3cc8e2, 2026-12-09):

- The sandbox chain (RFC 0030: pin 1295, route 1301, credential 1307, opt-in 1313) forwards the guest's
  `/ahto/mcp` to `agent.DispatchOptions.MCPBase + /mcp?tools=core&repo=<id>&pin=1`. `MCPBase` is not a
  setting and not a request field: `cli.sandboxMCP` derives it from the gateway's own loopback listen
  address (and gives none for TLS or a non-loopback listener). So the gateway that runs the sandbox is,
  by construction, the gateway whose lake the run's MCP reads. `RunRequest` has no lake field.
- A gateway holds one lake, and DuckDB allows one process on it, so a cut has to be built before the
  gateway that serves it starts (`CutLake` already crawls and derives into a lake it is given).

Options:

| | (a) scratch peer per cut | (b) `RunRequest.lake` on the peer | (c) local sandbox, no peer |
|---|---|---|---|
| Idea | The bench builds the cut into its own data dir, starts a second gateway there (own `XDG_DATA_HOME`, free loopback port, the peer's `agents` settings, `sandbox_mcp` on), and dispatches the with-ahto run to that gateway as the peer. | The peer keeps its lake and gains a per-run override naming a cut it holds; the `/ahto/` route's pin serves that lake. | The bench runs the agent in a local sandbox against a local scratch gateway on the cut. |
| proto | none | `AgentService.RunRequest` gains `lake`; `mise run proto`, SDK regenerated | none |
| src/agent | one exported helper (`MCPUpstream`, shared by the route and the probe) | route and dispatch learn a second lake; a gateway that serves two lakes at once (a new multi-lake MCP path in `src/protocol`) | a local sandbox runner in the bench (Firecracker is Linux/KVM only; the Mac cannot run it) |
| cli, protocol | none | new peer setting for the cuts folder, a lake resolver per request | none |
| bench | start, wait for health, probe, stop, delete the dir per cut (or per repository batch) | names the cut in the request | a second sandbox path to maintain beside `DispatchFix` |
| Security | A caller supplies nothing. The scratch gateway is started by the operator, loopback only, under the bench's own folder; the real peer is untouched. The scratch gateway's agent keys are the peer's config copied by the operator. | A caller names a path or id the peer then opens: needs NEED_ADMIN and a check that the path is under the bench's folder, a new surface on every peer. | No peer surface. Loses what the arm measures: the RFC 0030 sandbox chain (pin, route, credential). |
| Proof | pre-run probe through the same upstream URL the route builds, on the very address the run's route is built from | probe through the route needs a run; a direct probe says what the override serves, not that the route uses it | probe on the local gateway |

Decided: (a). It changes no proto, no cli behavior and no caller-reachable surface, it keeps the arm on
the real sandbox chain, and the proof is structural: the run's route is built from the scratch gateway's
own listen address, and that gateway's lake holds the cut only. (b) adds a path-naming field to every
peer and a multi-lake gateway; (c) cannot run on a Mac and stops testing the sandbox. If the owner
prefers (b), it is an AgentService change and a security review first.

Built (this PR, Mac-quick tests with a fake gateway):

- `history.ProbeServed(ctx, base, repo, baseOID, fixOID)` (`src/bench/history/probe.go`): connects to the
  gateway at `base` with the URL the route forwards to and calls `source_get_commit` for the base (must be
  present) and the fix (must be absent). `ErrNotServed` otherwise; an unreachable gateway is a plain
  error, never a pass. It sends no ahto session (the real run's route sends the per-run
  credential), so it needs a scratch gateway with identity off; an identity-on gateway answers 401 or 403 and the
  probe refuses with `ErrProbeAuth` naming that. One 30 s timeout covers a hung gateway. It shares `mcpCall`
  (connect, call, join the text, close) with `gatewayRepos`, which folded the two MCP callers into one.
- `agent.MCPUpstream(base, repo)` (`src/agent/sandboxed.go`): the route's upstream URL, now one function
  that `mcpRoute` and the probe both call, so the probe cannot drift from what the sandbox reads.
  Touches `src/agent`, which every gateway links; the URL it builds is byte for byte the old one.

Not built, and why: the scratch-peer launcher and the removal of `-peer-lake-served` live in
`cli/bench.go` and the fix family of PR 1250, which is still a draft and not on main. Wiring there: per
task (or per repository batch, at the oldest base) run `CutLake` into a fresh data dir, start the scratch
gateway (own data dir, free loopback port, memory limits as for any local serve, `agents.dispatch` and
`agents.claude.sandbox_mcp` as the real peer), call `ProbeServed(ctx, "http://127.0.0.1:<port>", repoID,
t.Commit, t.Fix)` before `DispatchFix`, then stop the gateway and wait and delete the dir. `-peer` then
names the scratch gateway, and `-peer-lake-served` goes. Not proven live: a real run through a scratch
peer (needs a Linux KVM host and the owner's model key).

## The scratch gateway for the host arm, p2p off (issue 1355, PR 1373, 2026-12-09)

Asked: serve each fix task's cut to the with-ahto run from a scratch `ahto serve` started by the bench.
A security review held the first design, which copied the peer's node keys and membership into the
scratch gateway so that the run could be dispatched to it as a peer.

Found (code read on this branch, 2026-12-09):

- Why that design needed an identity: `DispatchFix` sends `RunRequest{On: peer, Mcp: true}`. A run with
  `On` set goes through `dispatchTo` (`src/agent/service.go:154`), which signs in at the peer with
  `DispatchOptions.SignIn`; that is only set by `memberDispatch` from the node key (`cli/settings.go:484`),
  and the member is nil without p2p and `authority.member`. The sandboxed run (and the `/ahto/` MCP
  route, `agent.MCPUpstream`) starts only inside the `Dispatch` RPC, which refuses a caller with no
  signed-in person (`src/agent/dispatch.go:352`, "turn identity on") and asks the p2p share list. A run
  with `On` empty gets no sandbox, repository or MCP (`service.go:148-157`). So the sandbox arm cannot
  run with p2p off, and p2p on means a node identity: default listeners on all addresses at port 4100
  (TCP and QUIC), bootstrap dials, DHT, NAT port mapping, an authority voter (`src/p2p/settings.go`,
  `src/p2p/node.go`). A copied key would also be two processes with one peer ID.
- The host arm already runs claude on this host with `mcp__ahto` against an MCP URL (`config.go` arm
  settings, `-mcp`), with no identity.

Decided (owner's coordinator, 2026-12-09): no key is copied, minted or admitted; the scratch gateway has
no identity at all. The with-ahto arm of a fix task runs on this host (`runFix`) and its agent is given
the scratch gateway's loopback MCP URL (`ScratchMCP`, the same URL `ProbeServed` checks, from
`agent.MCPUpstream`). `-peer` and `-peer-lake-served` stay as on main; this is a second, separate way
(`-scratch-lake`), and the two are refused together.

Built:

- `src/scratchgw`: `Start` runs `ahto serve` as a child with a private folder (refuses unless mode 0700 and
  its own), a loopback address, `--otlp-listen off`, and an environment of its own: `AHTO_P2P_ENABLED=false`,
  `AHTO_LAKE_SECURITY_FIRST_SYNC=false` (no advisory feed fetch), `AHTO_LAKE_LIMITS_QUERY_MEMORY=2GB`,
  `AHTO_LAKE_LIMITS_SEARCH_MEMORY=512MiB`. Before it starts, `CheckIsolated` resolves those settings the way
  the gateway reads its environment (`config.Env`, prefix `AHTO_`) and refuses to start when p2p resolves
  on, the feed sync resolves on, or the address is not loopback; `--config` is refused (a file could turn
  p2p on). Errors carry the last five log lines with peer ids masked, not the log.
- Orphans: on Linux the child gets `Pdeathsig` SIGKILL (`procgroup.DieWithParent`, so it dies with the
  bench, also on SIGKILL of the bench; the signal is tied to the thread that started it, a Go limit);
  elsewhere, and as a second line, the child's pid is in `scratchgw.pid` in its folder and `KillStale` kills
  a child that is still an `ahto serve` at the next start (the bench sweeps `-scratch-lake` at start).
  A SIGKILL of the bench on macOS therefore leaves the child, and its folder, until the next bench start
  or a manual delete. The folder holds only the cut lake; there is no key in it.
- `history.runFixScratch` (`src/bench/history/scratch.go`), per run: a new folder (0700) under
  `-scratch-lake`, `CutLake` into `<folder>/ahto/lake` (a leak is a refused row), the gateway, `ProbeServed`
  (must pass before the agent gets the URL; a failed probe is a refused row), the agent with the URL, `runFix`.
  Deferred, so also on error and panic: stop the child and wait, then delete the folder.
- Folded: the probe and the agent build the URL with one function (`ScratchMCP`); the scratch-gateway
  starter is shared with `src/protocol/writeprobe_test.go` (its gateway folder is now a private one).
  Duplicate: `runFixScratch` repeats the cut-and-close steps of `setupFixPeer` (`fix.go`), which this PR
  does not touch; a later change can fold them.

Proven (Mac, short runs, throwaway data, no keys):

- `TestResolvedLimitsAndP2POff` (`src/scratchgw`): the env names are real setting keys, and read back
  they give 2GB and 512MiB (the real defaults are not those), p2p off, no feed sync.
- `TestCheckIsolatedRefuses`: p2p on, feed sync on, `0.0.0.0`, an empty host, a host name, `--config`, and
  a folder open to others are each refused before any process runs.
- `TestRealChildListensOnLoopbackOnly` (set `AHTO_SCRATCH_BIN`; run once on the Mac with a real build):
  the child's only sockets are on 127.0.0.1 and port 4100 is not open. Not run in CI.
- `TestKillStale`, `TestLogTailMasksPeerIDsAndKeepsFewLines`.
- `TestScratchFixRunReadsTheLoopbackGatewayAndTearsDown` (`src/bench/history`): the agent gets a
  `http://127.0.0.1:<port>/mcp?...pin=1&repo=<id>` URL, the gateway answers during the run and got p2p
  off and the limits, and afterwards its pid is gone and its folder deleted;
  `TestScratchFixRefusesAWrongCutAndStopsIt` (fix present, base absent): refused, no agent, no process, no
  folder; `TestScratchFixBadBinary`; `TestScratchSetup` (open folder, the bench's own lake, `-peer`, and a
  dead bench's folder).

Not proven then: Pdeathsig (Linux only, not run; see the next section); a real `claude` run against the scratch gateway; the
sandbox (RFC 0030) arm with a scratch gateway, which needs an identity and is the owner's decision.
`TestProbeTimesOut` fails on origin/main too on the Mac (5.2 s, not an effect of this change).

What the host arm does not isolate (from the code, 2026-12-09):

- The agent is `claude` on the bench's host, as the bench's user, with `cwd` a per-run temp clone
  (`os.MkdirTemp(Work, "fix-")`, `git clone --no-hardlinks` of the clean clone, `runFix`). The task sets
  `Sandboxed` and `Isolated`: the CLI gets `--settings {"sandbox":{"enabled":true,"autoAllowBashIfSandboxed":
  true,"allowUnsandboxedCommands":false}}`, `--permission-mode default` and `--setting-sources ""`
  (`src/agent/claude.go:107,124-126,158`). By the comment on `Task.Sandboxed` (`src/agent/agent.go:111`) th  confines the CLI's Bash to writes in the clone and the temp folder with no network; the enforcement is
  the CLI's, and nothing in this repository tests it.
- That setting is for Bash. The fix tasks also give the agent `Edit` and `Write` (`run.go`, `files`); the
  bench sets no path rule for them (the deny list is git commands and `Read` of the lake), so what stops
  an edit outside the clone is the CLI, not this code. The claude process itself has the bench's
  environment, filtered (`childEnv`), including the login or `CLAUDE_CODE_OAUTH_TOKEN`.
- That was the state before the next section: the grader ran `bash -c <the task's test command>` with the
  bench's whole environment, as the bench's user, with network. It is now run as the next section lists.
- The scratch gateway has no identity and no sign-in on loopback; any local process of the same machine
  can call its MCP while it runs. It holds only the cut. The run sends no write token, so a write is refused
  (`run.go` notes `function_call` is a write on a loopback gateway without identity).

### What the host arm confines and what it does not (PR 1373, 2026-12-09)

Asked: stop the grader from running agent-edited code with the bench's environment, the network and the
user's files; narrow what the claude child gets; say where the arm may run. A security read held the first
version because its grader still saw the whole home, and this section replaces its summary with a plain list.
The word "hardened" is not used: each line below is a fact from the code or a run, or it is listed as not
confined.

Confined, for the grader (the test command and the prefetch, `src/bench/history/grader.go`, view by
`src/internal/confine`):

- Environment: an allow list (`graderEnv`): `PATH` (the resolved toolchain's folders, then
  `/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin`), a fresh `HOME` and `TMPDIR` next to the clone (deleted after
  the run), the toolchain's own `GOROOT` or `RUSTUP_HOME`, the toolchain names of the language, the task's
  `test_env`, and the language's fixed settings (`GOPROXY=off`, `UV_OFFLINE=1`, `CARGO_NET_OFFLINE=true`, a
  fresh `CARGO_HOME`). No `MISE_*` name passes (the first version passed `MISE_DATA_DIR` and
  `MISE_CONFIG_DIR`).
- Files, Linux (`confine_linux.go`): `bwrap` (bubblewrap, the tool Claude Code's own Linux sandbox uses) with
  user, mount, pid, IPC and UTS namespaces, no capability, no new privileges. The root is a tmpfs. In it:
  `/usr`, `/bin`, `/sbin`, `/lib*` read-only (a link such as `/bin` is made again); the `/etc` entries of
  `etcEntries` only (loader, accounts, name resolution, certificates); a `/proc` of the new pid namespace; a
  basic `/dev`; an empty writable `/tmp`; the clone and the grader's `HOME` read-write; the toolchain
  read-only. Not in it: `/home`, `/root`, `/run`, `/var`, `/mnt`, the user's home, the user's mise folders.
  A toolchain folder that is or holds the user's home (from `$HOME` and the account database) is refused
  (`View.Clean`).
- Files, macOS (`confine_darwin.go`): `sandbox-exec` with `(deny file-read-data)(deny file-write*)` and allows
  for the system folders, the toolchain and the clone and `HOME`; writes only to the clone, `HOME` and
  `/dev/null`, `/dev/tty`, `/dev/fd/`. The root folder itself can be listed.
- Network: closed by default (a new network namespace on Linux; `(deny network*)` on macOS); the bench
  refuses to start a fix task where `CheckGraderNetwork` fails. Linux: a pathname unix socket outside the view
  (`docker.sock`, the ssh agent's) is not in the view, so it cannot be reached; an abstract socket belongs to
  the network namespace.
- Toolchain: resolved once at setup, before any agent (`resolveToolchain`): `mise which <tool>` run in the
  clone when mise is installed, else the `PATH` lookup; a mise shim is refused. Only the folders of the
  resolved tools are on the grader's `PATH` and in its view, read-only. `GOROOT` comes from `go env GOROOT`;
  `RUSTUP_HOME` from the environment or `rustup show home`.
- `-grader-network-open`: prints a `WARNING` at start, and every record of that run has
  `grader_network_open: true` (`Record`). The files stay confined; the network is the host's, so loopback
  services and abstract unix sockets of the host are reachable.
- Setup check (`CheckGraderConfinement`, run by `setupGrader`): a canary in a temp folder outside the view can
  be neither read, listed nor written by a command run the way the grader is run, and the clone can be
  written. Where it fails the run is refused.

Confined, for the claude child: nothing is confined by a view. Instead the run is refused unless the bench
runs as a user whose home is the bench's own (`checkBenchHome`, `-bench-home`; the rules below are replaced by
the 2026-12-09 second-read update at the end of this document: exact home, no exemption, every fix run). It holds when: `-bench-home` is an absolute existing folder;
`$HOME` and the account database's home are both under it (symlinks resolved); `CLAUDE_CONFIG_DIR` is set and
under it; and none of `.ssh`, `.aws`, `.gnupg`, `.netrc`, `.git-credentials`, `.config/gh`, `.config/gcloud`,
`.config/git/credentials`, `.docker`, `.kube`, `.npmrc`, `.azure`, `.claude`, `.claude.json`, `.codex`,
`.config/claude`, `.local/share/keyrings` exists in either home (a `CLAUDE_CONFIG_DIR` that is itself
`~/.claude` is the bench's own and allowed). The other option, giving the claude child the grader's view, was
not built: on a Linux test host a `bwrap` started inside a `bwrap` view fails ("No permissions to create new
namespace", 2026-12-09), and the CLI's Linux sandbox is bubblewrap; the subscription sign-in with only
`CLAUDE_CONFIG_DIR` visible was not tried. The claude child still gets the filtered environment of before
(`childenv`, minus `SSH_AUTH_SOCK` and `CLAUDE_CODE_OAUTH_TOKEN` through `agent.Task.DropEnv`). `Edit` and
`Write` stay governed by the CLI, with no path rule from this code.

Not confined:

- The claude child's files, network and processes (see above); the scratch gateway (loopback, no identity).
- CPU, memory, process count and disk of the grader: no limit beyond the test timeout (`fixTestTimeout`).
- With `-grader-network-open`: the network. On macOS also: file names and sizes outside the view stay visible
  (`file-read-metadata` is allowed), and everything the profile does not name (Mach services, signals,
  `sysctl`) is open; `sandbox-exec` is deprecated by Apple.
- Linux needs `bwrap`; without it the grader is refused. On hosts that restrict unprivileged user
  namespaces with AppArmor, `bwrap` works only if the distribution's profile for it is present (it is on
  a Linux test host).
- The toolchain's own files are readable to the grader (read-only), and `mise which` runs once with the
  bench's environment at setup, before any agent code.

Decided: the first build called the namespaces directly (clone flags, mount, `pivot_root`). On a Linux test host
(Ubuntu, `apparmor_restrict_unprivileged_userns=1`) it failed twice: exec of `/proc/self/exe` with a new mount
namespace returned EACCES, and `mount` in the new namespace returned EACCES even with capabilities set.
`bwrap` works there under its own AppArmor profile, so the Linux view is `bwrap`; the direct code was removed.

Also changed: Pdeathsig fires when the thread that started the child exits, so `procgroup.StartHeld` starts
the scratch gateway from a goroutine that holds its OS thread until the child ends (`scratchgw.Start`).

Proof:

- Package tests, Linux test host, 2026-12-09, `go test -tags=duckdb_arrow -race -count=1 -p 2
  ./src/bench/history/ ./src/scratchgw/ ./src/internal/confine/ ./src/internal/procgroup/`: all pass in 65 s
  with 53 MB in a scratch folder of its own (deleted) and 154 MB added to the existing Go build cache; loopback
  only; `-race` over a fresh build cache did not fit 2 GB (a build stopped by the run's own disk watch at 1.9 to 2.06 GB, four times, before any test ran).
- `src/internal/confine`: `TestViewHidesTheHome` (a canary in a fake home outside the view: read, list and
  write refused, also through a link in the clone and with the network open; controls read and write the
  clone and `HOME`), `TestViewReadOnlyIsReadOnly`, `TestViewRefusesAFolderThatHoldsTheHome`; Linux only:
  `TestViewCannotReachAUnixSocketOutside` (socket in a temp folder standing for `docker.sock`: unreachable
  from the view, reachable without it and when inside the view),
  `TestViewAbstractSocketFollowsTheNetwork`, `TestViewCommandHasNoPrivilegesAndNoHostProcesses` (no
  capability, no new privileges, own uid, no `/run`, `/root`, `/var`, few pids).
- `src/bench/history`: `TestRunGraderHidesTheHome` (through `runGrader`), `TestCheckGraderConfinement`,
  `TestGraderToolchainIsResolvedNotMise` (no `MISE_*`, no shim folder, `go` runs in the view),
  `TestGraderEnvIsAnAllowList` (now also sets `MISE_DATA_DIR`/`MISE_CONFIG_DIR`), `TestGraderEnvPerLanguage`,
  `TestRecordSaysTheGraderNetworkWasOpen`, `TestSetupGraderRefusesWithoutIsolation` (the warning),
  `TestCheckBenchHome`, `TestSetupBenchHomeAppliesToRealAgentsOnTheHost`.
- `src/internal/procgroup`: `TestStartHeldOutlivesThreadChurn`: a child with Pdeathsig outlives 200 locked
  threads that end, and the channel returns its exit when it is killed. It shows the child is not lost to
  thread churn; it does not show the old code lost it.
- Mac: the same packages with `-race -count=2` pass; the confine tests run under `sandbox-exec`.

Not proven: a real `claude` run under `-bench-home`; a Python (uv) or Rust prefetch and offline grade under
the view (the toolchain code for them is untested live, Rust's `RUSTUP_HOME` lookup included); a Linux host
without `bwrap` (the bench then refuses at setup); a macOS unix-socket proof; the macOS child left by a
SIGKILL of the bench.

## Update 2026-12-09: CI without bwrap (PR 1373)

Asked: PR 1373 was red on check and check-full. The CI runner has no `bwrap`, so `setupGrader`
refused ("bubblewrap (bwrap) is not installed") in five flow tests (`TestGradeFix`, three
`TestFixPeer*` and the refusal-rows test); lint also flagged a dropped exit error in `src/scratchgw`.

Decided: production keeps refusing without real confinement. The grader has one seam,
the unexported package variables `confineCmd`, `checkConfinement` and `checkNetwork` in
`src/bench/history/grader.go`; only `_test.go` files replace them (`unconfinedForTest`, which runs the
command as it is and records that it was asked to confine). No flag, env var or build tag selects it in a
build. Flow tests (grading, dispatch, cuts, refusal rows, scratch) use the double; the tests about
confinement use the real one and call `confinetest.SkipOrFail` when the host cannot confine: a loud skip
naming the confinement CI job, or a failure when `AHTO_REQUIRE_CONFINE=1`. The variable acts in tests only.
New workflow `.github/workflows/confine.yml` installs the runner's apt `bubblewrap`, lifts the Ubuntu
AppArmor limit on user namespaces on that throwaway VM, and runs the confinement tests with the variable set.
The gateway's exit error now goes to its own log.

Proven on the Mac: `-race -count=2` of the four packages passes; with the macOS confiner forced to refuse,
the flow tests pass, the five confinement tests skip with the reason, and with `AHTO_REQUIRE_CONFINE=1` they
fail. Not proven: the new workflow on a hosted runner (it runs first in this PR).

## Update 2026-12-09: the second security read (PR 1373)

Asked: a second security read held PR 1373. It confirmed as good: the bwrap argv is a slice (no shell), the
view is tight, there is no production switch that turns confinement off, the setup fails closed, and the macOS
profile is not injectable. It found eight problems; this section is what the code does after the fix, each
line a fact from the code or a run.

1. Bind sources the agent could write (`src/bench/history/grader.go`, `src/internal/confine/confine.go`).
   The grader's `HOME` used to be `<clone>.home`, beside the clone, and `newView` resolved it with
   `EvalSymlinks` and bound the target read-write: a link planted there (to `CLAUDE_CONFIG_DIR`, say) went to
   the grader read-write. Now: each run has a private root (`os.MkdirTemp`, mode 0700, an unpredictable name,
   made with its symlinks resolved). The prefetch fills `root/prefetch` before the agent. After the agent has
   run, `graderHomeFor` makes `root/home`: `root/prefetch` is renamed to it after `Lstat` says it is a real
   folder (a rename moves a planted link as a link, which is then refused), or, with nothing prefetched,
   `os.Mkdir` makes it and fails when anything is there. The result must be a real folder and equal to its own
   `EvalSymlinks` (`plainHome`); `HOME/tmp` that is not a real folder is removed and made again. `View.Clean`
   refuses any read-write path that is itself a symbolic link (`confine.PlainDir`). Not relied on: that the
   agent cannot write the root. The sandbox of the CLI may or may not allow it; the checks above hold either
   way. Tests: `TestPlantedHomeSymlinkIsRefused` (a link planted over the prefetched home, a link planted at
   the home's place, a linked home or clone given to `newView`: the run is refused and a canary in the linked
   folder is unchanged), `TestPlantedHomeSymlinkNeverReachesTheConfinedGrader` (the same with the real
   confiner), `TestCleanRefusesASymlinkedReadWritePath`.
2. The fix's test files were written by the bench's own unconfined process and followed agent-made links.
   `gradeFix` now calls `writeUnder` (`fix.go`): `Lstat` of every component of the path (a link, a non-folder
   folder, a non-regular final file, or a file with more than one name is refused), folders made one at a
   time, and the file opened with `O_NOFOLLOW` (`nofollow_unix.go`; on other platforms the `Lstat` pass is the
   whole guard). Test: `TestWriteUnderRefusesLinksAndHardLinks` (a link at the test path, a linked folder, a
   dangling link, a hard link, `..` and absolute paths: all refused, the file outside unchanged, a dangling
   link's target not made).
3. `checkBenchHome` (`benchhome.go`) is stricter. `-bench-home /` is refused; `$HOME` and the account
   database's home must each be exactly `-bench-home` (so it is never a folder above the real home);
   `CLAUDE_CONFIG_DIR` must be strictly under it and must not be, or be under, any path of the denylist
   (the old exemption that let `CLAUDE_CONFIG_DIR=$HOME/.ssh` or `.aws` pass is gone, and so is the exemption
   for `~/.claude`: the bench's sign-in goes in a folder of another name); the denylist now also names
   `Library/Keychains`, `Library/Cookies`, `.pgpass`, `.pypirc`, `.cargo/credentials(.toml)`, `.env`,
   `.envrc`, the shell and database history files, `.gem/credentials`, `.config/op`, `.password-store`,
   `.vault-token`, `.boto`, `.s3cfg`, `.oci`, `.config/rclone`, Terraform credentials, `.m2/settings.xml`,
   `.config/doppler` and the browser profile folders of Firefox and Chrome on Linux. It runs for every fix
   run (`setupBenchHome`, called by `Run` and `RunClaudeCode`): a stubbed `NewAgent` and a peer-only run are
   no longer exempt (tests swap the check through `checkHome`, in `unconfinedForTest` only). Tests:
   `TestCheckBenchHome` (every entry of the list, as the home's content and as the config folder, also through
   a link), `TestSetupBenchHomeAppliesToEveryFixRun`.
   This check is not proof of a dedicated account. It cannot see a credential in a place the list does not
   name, a file elsewhere that the user can read, the login keychain, a running agent, or an account that is
   the owner's own with a clean-looking home. The owner still has to run the bench as an account made for it.
4. Accepted risk, for the owner to see in the run ask and not a pass: the claude child runs as the bench user
   without a view, so it can read the whole bench home, `CLAUDE_CONFIG_DIR` included, which holds the
   subscription sign-in; whatever it reads goes to the model API. The run's value does not depend on that
   being false; it depends on the account holding nothing else. `XDG_RUNTIME_DIR` is now dropped from the
   claude child's environment (`claudeDropEnv`, and `scrubbedEnv` for `claude auth status`): the CLI does not
   need the session bus, the gpg agent's socket or the keyring there. Dropping the variable removes the
   pointer, not the folder (`/run/user/<uid>` can still be opened by path), so this is a reduction, not
   confinement. Test: `TestBenchDropsSignInExtrasFromClaude`; the agent's own `TestClaudeRunEnvDropsCanaryAndDropEnv`
   covers `DropEnv`.
5. macOS. The profile is allow-default plus denies. It does not stop the agent's code reading the
   environment and arguments of other processes of the same user (`KERN_PROCARGS2`), and the keychain and
   other services are reachable over mach. No `process-info*` or `mach-lookup` denies were added (not tested
   on a real run, and the grader needs some mach services). Chosen: the fix family refuses to run for real on
   macOS (`setupGrader`, `ErrLinuxOnly`, whatever the arm and with or without `-grader-network-open`). The
   run for issue 1220 is Linux only (bubblewrap with user namespaces). The macOS profile stays in the code
   for development and its own tests. Test: `TestSetupGraderRefusesNonLinux`.
6. A killed bench leaving no child. Before: true for the scratch gateway only. Now also for the claude child:
   `runProcess` (`src/agent/process.go`) sets Pdeathsig through `procgroup.DieWithParent` and starts the CLI
   with the new `procgroup.StartPinned`, which holds the starting thread until the CLI has been waited for.
   `StartHeld` is built on it. This applies to every CLI agent run, not only the bench's. The Linux grader's
   `bwrap` has `--die-with-parent`. On macOS, where Pdeathsig does not exist, a SIGKILL of the bench can leave a
   claude child behind; since the fix family does not run there for real (point 5), this is stated and not
   fixed. Tests (Linux, run in the confinement job): `TestPinnedChildDiesWithAKilledParent`
   (`src/internal/procgroup`) and `TestCLIChildDiesWithAKilledHost` (`src/agent`): a host process is killed
   with SIGKILL and the child it started is gone. They were not run on the Mac (they are Linux only).
7. `mise which` against an agent-edited clone. `toolchainOf` now refuses to resolve a toolchain after the
   agent has run or after `setupGrader` has resolved every language (`sealToolchains`; `ErrToolchainSealed`);
   a toolchain resolved at setup is still served from the cache. `runFix` seals before the agent starts.
   Test: `TestToolchainIsNeverResolvedAfterTheAgent` (a planted `mise` on the `PATH` is never run).
8. CI (`.github/workflows/confine.yml`). The paths filter now covers every package the tests build
   (`go list -deps -test` of the five packages: `src/bench/history` links most of `src`, so it is `src/**`,
   `sdk/go/**`, `migrations/**`, `skills/**`, `third_party/**`, plus `go.mod`, `go.sum`, `mise.*`). The job
   runs whole packages, with no `-run` list: `./src/internal/confine/...`, `./src/internal/procgroup/`,
   `./src/scratchgw/`, `./src/agent/`, `./src/bench/history/`, with `AHTO_REQUIRE_CONFINE=1`. The
   `|| true` on the sysctl is gone; the step ends by proving `unshare --user --map-root-user true` and
   `bwrap --unshare-user --unshare-net --ro-bind / / true` work, and fails the job if not. The whole
   `src/bench/history` package takes 36 s on the Mac (2026-12-09, `-count=1`). A `.github/` change needs a
   workflow audit; this one has not had it yet.

Proof, Mac, 2026-12-09: `go test -tags=duckdb_arrow -race -count=2` of `./src/bench/history/ ./src/scratchgw/
./src/internal/confine/ ./src/internal/procgroup/ ./src/agent/`, and golangci-lint on those packages (results
in the PR). Not proven: the two Pdeathsig tests and the real-bwrap tests on Linux before the confinement job
runs them; a real `claude` run under `-bench-home`; what the CLI's own sandbox lets the agent write.

## Update 2026-12-09: the third security read (PR 1373)

Asked: a third read held PR 1373 narrowly. Confirmed fixed: the grader's home after the agent, the
`writeUnder` links, Linux-only real runs, the toolchain seal and `StartPinned`; the workflow audit passed.
Three rounds showed that an unconfined agent on a shared account cannot be made safe by denylists, so the
direction changed: a real fix run now REQUIRES a dedicated account, and the denylist is only defence in depth.

Found and decided, each line a fact from the code or a run:

0. `.github/workflows/confine.yml` paths now include `docs/bench-baseline.md` (a test reads it). Re `StartPinned`:
   the children it starts (the scratch gateways, the agent CLIs) have Pdeathsig tied to the thread that started
   them (`procgroup/hold.go`); the exec of a gateway restart (ADR 0069) is expected to end them, see the line
   added to that ADR (not run here).
1. The account (`benchhome.go`, `checkAccount`, called for every fix run by `setupBenchHome`): refused unless
   (a) `$HOME` and the account database's home are exactly `-bench-home`; (b) the home holds only an
   ALLOWLIST (`homeAllowed`, below) plus the bench's own files (`-work`, `-out`, `-scratch-lake`, `-lake`,
   `-peer-lake` when under the home) plus `CLAUDE_CONFIG_DIR` (strictly under the home); an unexpected entry is
   refused by name, and an allowed entry that is a symbolic link is refused; (c) the account has no group but
   its primary one (`os/user` `GroupIds` and `os.Getgroups` both, `checkBenchGroups`); (d) every XDG variable
   the claude child gets (`XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_CACHE_HOME`, `XDG_STATE_HOME`;
   `XDG_RUNTIME_DIR` is dropped) is unset or resolves under the home, and has no `ahto` folder under a data or
   config home (`checkXDG`). The denylist `credentialPaths` stays and now also names `.local/share/ahto` (node
   key, admin key, write-token file), `.config/ahto` and `.inorbit`; it runs before the allowlist.
   Allowlist entries (relative to the home; each covers what is under it): `.bashrc`, `.bash_logout`,
   `.profile` (what `useradd -m` copies from /etc/skel), `.local/bin`, `.local/share/mise`, `.config/mise`,
   `.cache/mise`, `.cache/go-build`, `.cache/uv`. Tests: `TestBenchHomeAllowlist` (fake homes: every allowed
   entry passes; `notes.txt`, `Documents/`, other folders under `.config`, `.local/share` and `.cache`,
   ahto's key and config, `.inorbit`, a stray `work/` are each refused by name; a link at `.local/bin` is
   refused; an own path elsewhere adds nothing), `TestBenchGroups`, `TestBenchXDG`,
   `TestCheckAccountRefusesThisUser`, `TestCheckBenchHome` (the denylist rows, now with the new paths).
2. Hard links: `gradeFix` first calls `refuseHardLinks` (`fix.go`): a walk of the whole clone, `.git` included,
   that refuses any regular file with more than one name. Test `TestHardLinkInCloneIsRefused` (the test
   command never runs; the file outside keeps its content; a clean clone is graded).
3. A fix run's trace keeps the calls and drops what the tools printed (`execute`, `run.go`); the results file
   of a run with a fix task is opened 0600 and chmod-ed to 0600 when it existed (`openResults`, also for
   `RunClaudeCode`). Tests `TestFixTraceDropsToolOutput`, `TestResultsFileModes`.
4. `RunClaudeCode` refuses any fix task (it ran the agent in shared clones and ran git on them
   afterwards, with no prefetch, no grader view and no account check). Every git the host runs in a folder goes
   through `safeGit` (`gitsafe.go`; `gitOut` and `gitDir` were two copies and now use it): `-c
   core.fsmonitor=false -c core.hooksPath=/dev/null -c diff.external= -c core.attributesFile=/dev/null` and
   more, no global or system config, an environment of PATH and the locale, no optional locks. Filters and
   textconv have no flag that names them, so `checkCloneConfig` refuses a clone whose own `.git/config` holds a
   key `git init` does not write (read with `git config --file`, which runs nothing from the repository), in
   `gitOut` and in `checkClone`. The calls found by grep: `gitOut` (`makeClones`, `checkClone`, both
   clones of the non-fix arms), `gitDir` (the mirror and the cut), `git clone` of a clean clone (`runFix`,
   `gradePatch`; their source is the bench's own clone the agent never touched), `git show` on the mirror
   (`gradeFix`). Test `TestPlantedFsmonitorNeverRuns` (a planted `core.fsmonitor` and a planted clean filter,
   each writing a canary: neither runs; a control showed that a plain `git status` runs the monitor) and
   `TestClaudeCodeRefusesFixTasks`.
5. `scratchgw.KillStale` kills only a process that matches the pid file in full: the pid file now holds the
   pid, the process start time (`ps -o lstart=`), the `--listen` address and the folder; the process must
   have started at that time, its command line must be exactly `<bin> serve --listen <that address>
   ...`, and its working directory (which is the scratch folder, `cmd.Dir`; `ahto serve` takes the folder from
   its environment and has no folder argument, so the working directory is where it shows) must be that
   folder. What cannot be told is not killed. Test `TestKillStale` (a decoy that is this binary run as
   `serve --listen <same address>` in another folder is not killed; nor a bare-pid file, nor a wrong start
   time, address, folder or binary name; the real stale child is).
6. `writeUnder` takes an `Lstat` of the root first (`TestWriteUnderRefusesRootLink`). `newView` verifies the
   toolchain folders against the real paths recorded at setup (`toolchain.pin`, `verify`;
   `TestNewViewVerifiesToolchain`). Parallel: a fix run is forced to `-parallel 1` (`serialForFix`, printed
   at start; `TestFixRunsSerially`). This was chosen over a root per task that others cannot name because the
   agents share one user, so no folder is unnameable to a sibling.
7. The bench's own environment: `/proc/<pid>/environ` holds the environment the process started with and Go
   cannot rewrite it, so a fix run starts by executing itself again (`syscall.Exec`) with `childenv.Tools` plus
   `CLAUDE_CONFIG_DIR` and the graders' names (`benchenv.go`, `scrubOwnEnv`; never in a test binary). A secret
   name, `AHTO_WRITE_TOKEN` and `SSH_AUTH_SOCK` do not pass; the write token is read from the file beside the
   lake. Test `TestBenchEnvScrub` (the pure environment and the exec seam; the real exec is not run in a test).
   The accepted-risk list is below.

Accepted risk, complete (the owner sees it in the run ask; it is not a pass). The claude child of a fix run is
not confined by a view. As the dedicated account it can:
- write anywhere the account can write, including PATH shims and files the bench later runs unconfined
  (the ahto binary and the claude binary if the account owns them: install them root-owned);
- read the bench's own files: the sign-in (`CLAUDE_CONFIG_DIR`), the work, scratch and result folders and the
  lake the bench reads, which holds the fix commits (the CLI's `Read` deny rule is the only guard for the
  plain arm); what it reads goes to the model API;
- read `/proc/<pid>/environ` and the command lines of the bench and of every process of the account (the
  bench's environment is scrubbed at start, its arguments are not);
- reach every loopback gateway, the scratch ones and any real one on the host, over the open network;
- open `/run/user/<uid>` by path (`XDG_RUNTIME_DIR` is only dropped from its environment);
- use a docker socket that is world-accessible (the account has no groups, so a group-owned one is closed);
- read every world-readable file of other users;
- use the network without limit: the CLI needs it, and its sandbox's rules are the CLI's, not ours;
- run the repository's own code with the network at prefetch (`go mod download`, `uv`, `cargo fetch`), before
  the agent, in the grader's view but with the network open.

Proof, Mac, 2026-12-09: `go test -tags=duckdb_arrow -race -count=2 ./src/bench/history/ ./src/scratchgw/
./src/internal/confine/... ./src/internal/procgroup/ ./src/agent/` pass (history 89 s); golangci-lint on
`src/bench/history/...` and `src/scratchgw/...`. Not proven: the real `syscall.Exec` scrub on a fix run;
`checkAccount` as a real dedicated account (no such account exists; the tests use fake homes); the Linux
confinement job at this head.

Draft owner steps for the Linux bench host (nothing is created; it needs an approved ask first):
1. Create user `ahtobench`: `useradd --create-home --home-dir /home/ahtobench --shell /bin/bash
   --user-group ahtobench` (no `-G`), `chmod 0700 /home/ahtobench`, `passwd -l ahtobench`, no sudoers entry, no
   ssh keys. Check `id ahtobench` shows only its own group.
2. Install, root-owned and read-only for it: the ahto binary at `/opt/ahtobench/bin/ahto` (also
   `-scratch-bin`), the claude binary at a root-owned path it can run, `bwrap` (already at /usr/bin/bwrap).
   Toolchains (go, uv, cargo): root-owned folders it can read, or a per-user mise under
   `/home/ahtobench/.local/share/mise` and `.config/mise` (allowlisted).
3. The owner signs in as that user: `sudo -iu ahtobench`, `export CLAUDE_CONFIG_DIR=$HOME/claude-signin`, then
   the claude subscription sign-in. The folder is not named `.claude` or `.config/claude` (those are denylisted).
4. Start as that user with `XDG_*` unset: `ahto bench history run -bench-home /home/ahtobench -work
   /home/ahtobench/bench-work -out /home/ahtobench/bench-out/fix-runs.jsonl -scratch-lake
   /home/ahtobench/bench-scratch -scratch-bin /opt/ahtobench/bin/ahto -only fix ...` (the lake and the tasks as for
   any run).
5. Remove afterwards: end its processes (`pkill -u ahtobench`), `userdel -r ahtobench`, delete `/opt/ahtobench`,
   check `find / -xdev -nouser` and `getent passwd ahtobench` are empty.

## Update 2026-12-09: the fourth security read (PR 1373)

Asked: a fourth read found the code close (pass with narrow fixes) and the owner ask not ready. Six points,
one head. Each line is a fact from the code or a test run on the Mac.

1. Privilege (`benchguard.go`, `checkPrivilege`, called by `checkAccount` in `benchhome.go`): the account is
   refused when its uid or euid is 0, when `CapEff` in `/proc/self/status` is not zero (a status with no
   `CapEff` line is refused too), or when `sudo -n true` succeeds (`sudoSucceeds`; no `sudo` on PATH is
   fine). Tests `TestCheckPrivilege`, `TestSudoSucceedsRunsSudo` (a fake `sudo` that checks its arguments).
2. What the bench runs outside a view (`checkExecPaths`, `execPaths`, `recheckHome`): every PATH entry, the
   bench binary, `-scratch-bin` and the programs found for `git`, `bwrap`, `bash`, `mise` and the claude
   binary are refused when the running user owns or may write the file or any folder above it, and a
   relative or empty PATH entry is refused. Install them root-owned. The allowed home entries `.local/bin`,
   `.local/share/mise` and `.config/mise` are walked in full (`checkTree`): no socket, FIFO or device, no
   set-uid or set-gid file, no link that does not resolve inside the home; under `.config/mise` a config
   with `exec(`, `[hooks`, `_.source`, `_.file`, `_.path` or `[plugins` is refused (a denylist, best
   effort). At setup the bench also snapshots `.local/bin`, `.config/mise`, `.bashrc`, `.bash_logout` and
   `.profile` (content hash, mode, link target). Before each task (`prefetchFix`, which runs first for
   every fix task, the scratch gateway start in `runFixScratch`, and `gradeFix`) `recheckHome` repeats the
   account and executable checks and compares the snapshot: a planted `git`, `bwrap` or `mise`, or a changed
   binary or config, refuses the task. Tests `TestCheckExecPaths`, `TestExecPathsNamesWhatTheBenchRuns`,
   `TestHomeExecEntriesAreWalked`, `TestRecheckHomeCatchesAPlant`.
3. Grading (`fix.go`): `refuseHardLinks` also refuses a socket, FIFO or device, and `gradeFix` walks the
   run's HOME root (prefetch and grader HOME) as well as the clone. Before any walk, `gradeFix` calls
   `refuseOtherProcesses` (`scanLeftovers`, reads `/proc/<pid>/status`): any process of the uid that is not
   the bench, a descendant of it (the scratch gateway) or a zombie refuses the grading, so a `setsid`
   leftover cannot plant after the walk; an unreadable or empty `/proc` refuses. Tests
   `TestRefuseHardLinksSpecialFilesAndHome`, `TestScanLeftovers` (a fake `/proc`), `TestScanLeftoversReadsTheRealProc`
   (Linux only; skipped on the Mac).
4. Clone config (`gitsafe.go`, `checkCloneConfig`): refuses any top-level entry of `.git` that git does not
   write (`cloneEntries`: so `commondir`, `gitdir`, `worktrees`, `modules`, `shallow` are refused) and
   `objects/info/alternates` and `http-alternates`. `GIT_COMMON_DIR`, `GIT_DIR`, `GIT_OBJECT_DIRECTORY` and
   `GIT_ALTERNATE_OBJECT_DIRECTORIES` never reach a bench git: `safeGitEnv` is an allow list of `PATH`,
   `LANG`, `LC_*`. A real `git clone` writes `remote.origin.url` and `remote.origin.fetch` (and
   `branch.<n>.remote`/`merge` for a source with a branch): they are now allowed and a test makes a real
   `git clone` of both kinds of source and passes it. Call sites of `checkCloneConfig`: `checkClone` and
   `gitOut` (`run.go`), which see the clones made by `git init` + fetch (`cloneAt`) and the claude-code arms'
   clones; the fix run's `git clone` copies (`runFix`, `gradePatch`) are not passed through it today.
   Test `TestCheckCloneConfigAcceptsGitCloneAndRefusesRedirects`.
5. Validity: can the agent read the fix commits it is graded on? In the clone it works in, no: the clone is
   made at the base (`cloneAt` fetches the base only) and copied with `git clone --no-hardlinks`; the fix
   commit is not in either, there are no refs and no alternates. In the lake's mirror (`<lake>/git/<id>.git`),
   yes for any process of the same account that can read the lake folder: the test reads the fix from the
   mirror with a plain `git`. Evidence: `TestFixCommitIsNotInTheCloneButIsInTheMirrorTheAccountCanRead`
   (`git cat-file -e <fix>` fails in the pin clone and the run copy; `cat-file -p <fix>` works in the
   mirror). The plain arm's only guard is the CLI's `Read(/<lake>/**)` deny rule (`files`, `run.go`), which this
   code does not test against a real `claude`; the scratch and peer arms serve a lake cut at the base
   (`CutLake`, `ProbeServed`), but the full lake still sits on the host. So the owner step "the account
   cannot read the full lake" is what makes the result valid; until then the bench result is not proof.
   Also: `childenv.Tools` is an allow list (`childenv.go:44`: `Build(parent, keep)` keeps only the names in
   `Base` and `Toolchain`, then drops names that read as a secret); `GO*` and `MISE_*` are prefix patterns, so
   any `GO...` or `MISE_...` variable of the bench passes.

Accepted risk, additions (the earlier list stays):
- the write-token file beside the lake is readable by the account;
- the open network reaches the LAN and cloud metadata addresses;
- set-uid binaries of the host and the kernel's user-namespace surface are available to the account;
- no CPU, memory or disk limit for the account;
- processes, cron and `at` jobs the agent starts may outlive a task (the bench refuses to grade while one
  is alive, but does not stop it from being made);
- `/tmp` is shared with other users of the host;
- whatever the agent reads from the lake goes to the model provider;
- `/proc/<bench pid>/mem` is readable by the same uid where `ptrace_scope` is 0;
- the toolchains under `.local/share/mise` and the caches `.cache/go-build`, `.cache/uv`, `.cache/mise` are
  writable by the account; only their shape (toolchains) is checked, not their content;
- the validity point above: the plain arm relies on a deny rule for the full lake.

Owner steps, additions (R = needs root; N = no root):
- R: an nftables rule blocking the account's loopback egress except the scratch gateway's port (the owner's
  gateway and the model server listen on 127.0.0.1).
- R: `hidepid=2` on `/proc` (or the equivalent), so the account does not see other users' processes.
- R: a size-limited filesystem or a quota for the home and work folders.
- R: start the bench with `systemd-run` with `MemoryMax`, `CPUQuota` and `TasksMax` set.
- R: linger off for the account (`loginctl disable-linger`), the account in `/etc/cron.deny` and
  `/etc/at.deny`.
- R: a private `/tmp` for the unit (`PrivateTmp=yes`); a private primary group (`useradd --user-group`).
- R: `sudo -l -U ahtobench` must show nothing; check and report it.
- R: the home mounted `nosuid`.
- R: a root-owned PATH: the bench and scratch binaries, claude, `git`, `bwrap`, `mise` and every PATH folder
  owned by root and not writable by the account (the bench now refuses otherwise).
- R: the lake readable by root only, if the bench can be given a copy for the account (the validity point);
  until it is, say so in the ask.
- N: run the bench as that account only through a system unit, not a login shell, so there is no user manager
  or other process of the account besides the bench.

## Why not the microVM (design answer, 2026-12-10)

Asked (coordinator, for PR 1373, held five times on host confinement): why does the agent arm not run in
the Firecracker microVM that ahto already has for dispatched runs (RFC 0030), with a lake cut at the base
copied in and the grader outside reading only the patch? What does it cost, and do the host checks then
shrink to a few? Read on branch head 370ff1b7, 2026-12-10. Docs only; nothing was run, no model, no host.

### (a) Can the existing sandbox run the agent arm as is?

Mostly yes. The VM arm already exists for the with-ahto arm (`dispatchFix`, `fix.go:212`; `DispatchFix`,
`fixdispatch.go:203`): the VM gets the base tree, the CLI runs there, a patch comes back, and the bench
applies it to a clean clone and grades outside (`gradePatch`, `fixdispatch.go:272`). What is missing:

- Entry needs an identity. A run with `on` set goes through `dispatchTo` (`service.go:148-157`); the peer's
  `Dispatch` refuses a call with no signed-in person (`dispatch.go:356`); with `on` empty there is no
  sandbox (`service.go:148-157`). So the VM needs a peer identity (p2p, node key), which review 3 of this PR
  rejected for the scratch gateway (section "The scratch gateway for the host arm"). The smallest missing
  piece is a local, identity-free sandbox run (same `sandboxRun`, `sandboxed.go:129`, no `on`); it is not
  built and is a new surface on the gateway.
- Agent CLI in the guest: `scripts/sandbox-npm/package.json` pins `@anthropic-ai/claude-code` 2.1.332 and
  `scripts/sandbox-npm/bin` puts `claude` on PATH; `scripts/sandbox-image.sh:3` says the root has git, node,
  npm and the guest agent. Present when the image is built with `AHTO_SANDBOX_NPM`.
- Toolchains are NOT in the guest: no go, uv or cargo (`sandbox-image.sh:3`), and the guest reaches the model
  API only (`sandboxed.go:185-186`, `dispatch.go:168`). The fix agent "edits the clone and runs the tests
  itself" on the host (`run.go:623`, with a prefetched HOME, `grader.go:227`). In the VM it could not run
  `go test`, `pytest` or `cargo test`, so the task changes. Both arms must run in one environment or the
  comparison is not fair; this is the largest cost.
- Sign-in: the credential never enters the VM. The peer's gateway holds an API key or the `setup-token`
  OAuth token (`dispatch.go:607-624`) and the egress route adds it on the host; the guest gets a per-run
  token (`sandboxed.go:304-309`; RFC 0030 "The real claude run", 2026-12-01: checked live). No sign-in
  flow runs in the VM. Terms risk of using a subscription token this way: this repo holds no study or
  document on it (searched atlas and docs for terms, setup-token, usage policy: none), so it is not assessed
  here; ask Legal before a published run. An API key avoids the question.
- Egress to the model API: done. The gate allows `api.anthropic.com` plus the peer's `egress_hosts`, no
  wildcards, no IPs (`sandboxed.go:185-186`, `dispatch.go:168`, RFC 0030 "The peer's checks").
- Lake cut at the base commit: `CutLake` (`fixdispatch.go:157`) cuts a bare mirror at the base, crawls and
  derives it, and `NoLeak`/`NoLeakLake` (`fixdispatch.go:121,136`) refuse a cut that holds the fix. A lake
  is not copied into the VM: the guest reaches the cut through the gate's `/ahto/` MCP route to a gateway
  on the host (`sandboxed.go:595-614`; RFC 0031 "Serving the per-task lake"), because the image has no ahto
  gateway or DuckDB. The plain git tree comes from `fetchTree` (`sandboxed.go:535`): depth-1 fetch by URL at
  the base commit, `git archive`, so no later commit exists in the guest by construction.
- Return only the patch: yes. `git diff --cached --binary <base>` in the guest (`sandboxed.go:245`),
  `Patch.Check` for sha256 and base (`sandboxed.go:490`), `ApplyIn` on a clean clone (`fixdispatch.go:294`).
  `ApplyIn` refuses special modes and checks symbolic links (`src/workspace/check.go:49-66,108`).

### (b) Cost

- Boot: 199 ms median (198 to 205 ms, 5 boots) and 204 ms (194 to 226 ms) with the real image (RFC 0030
  "Timings", "The real claude run", 2026-12-01). A trivial real run took 5.36 s queued to finished, 2.89 s to
  the first tool call, with the GitHub fetch on the peer included. No number exists for a real fix task in a
  VM or for a go-sized tree. Defaults are 512 MiB, 1 vCPU, 1 GiB work (`provider.go:17-19`); a copy-in is
  capped at 64 MiB (`wire.go:40`).
- Cuts: 1.2 s and 160 KB for a two-commit repository (section "A fix task through the dispatch"); real
  repositories not measured. A per-task cut is already what the scratch arm does.
- KVM: the provider needs `/dev/kvm` and a Linux host (`preflight.go:39,56-79`); RFC 0030 records a Linux
  test host with KVM (lines 341, 876). The owner's Mac cannot run it (RFC 0031 option (c), "the Mac cannot
  run it"). Whether the bench host is that host is not stated in the repo.
- Plain-git arm in the same VM: not possible as built. The tar has no `.git`; the guest runs `git init` and one
  `base` commit (`sandboxed.go:217-226`), so `git log` shows one commit, but the plain arm is "a clean clone
  at the pin and read-only git" with its history (`run.go:31-32`, `79-83`). It needs a history bundle of the
  base and its ancestors copied in (the 64 MiB cap applies) and a setup step that unpacks it; not built. The
  with-ahto arm in the VM today also has less git history than the host arm, which biases the comparison; a
  point against moving only one arm.

### (c) Which host checks go and which stay (from the code)

Gone, because no agent code runs as the bench's user (about 790 lines plus tests):

- `checkAccount`, the home allowlist, groups, XDG, `checkBenchHome` (`benchhome.go:79,185,228,247,306`);
- `checkPrivilege` (`benchguard.go:64`); `checkExecPaths`/`execPaths` for the agent's PATH, claude and the
  bench's own binaries (`benchguard.go:93,137`), `recheckHome` and the home snapshot (`benchguard.go:224,298`);
- `refuseOtherProcesses`/`scanLeftovers` (`benchguard.go:396`), the hard-link and special-file walks
  (`fix.go:303`), `scrubOwnEnv` (`benchenv.go:41`), the claude `DropEnv`, the Pdeathsig pin for the CLI.
- `safeGit` and `checkCloneConfig` (`gitsafe.go:41,71`) for fix tasks: the clone is never touched by an
  agent. They stay while the other families run the agent on the host.

Stay:

- The grader view: it runs the patched repo's tests on the host (`grader.go:290,381,424`, `confine` package),
  the env allowlist and toolchain resolution (`grader.go:72`, `toolchain.go:100,193`), the network check.
  Unless grading also moves into a VM with a toolchain image, which does not exist.
- `writeUnder` for the fix's test files (`fix.go:255`): cheap, keep.
- `NoLeak`, `NoLeakLake`, `CutLake`, `ProbeServed`, the scratch gateway lifecycle (`scratchgw`).

So the checks shrink to about three groups: grader view, leak and probe guards, and the scratch gateway. The
PATH, toolchain-of-the-agent, hard-link, leftover and exec-path classes go away; the grader's own toolchain
class stays.

### (d) The validity hole

Confirmed, with a caveat. `TestFixCommitIsNotInTheCloneButIsInTheMirrorTheAccountCanRead`
(`benchguard_test.go:457`) shows the fix is absent from the clone and readable in the lake mirror with a
plain `git`. The only lake guard for the plain arm is `Read(/<lake>/**)` (`run.go:630`); `filesDeny`
(`run.go:79-83`) denies git subcommands only, so `cat`, `git --git-dir=<mirror> show` and `find` in Bash are
not covered by this code. Whether the CLI applies a Read deny to Bash is not tested here (RFC 0031, fourth
read, point 5); the reviewer's reading is plausible and not refuted. In the VM design the guest holds the
base tree only (`sandboxed.go:535`, depth 1), the MCP route is pinned to the cut and probed
(`ProbeServed`, `agent.MCPUpstream`), and no host path is mounted (RFC 0030 "The run on the peer"), so the
hole closes for the VM arm. It stays open for any arm left on the host.

### (e) Recommendation

Both, in this order. Keep the host arm for PR 1373 (it is built, and the other families need it), but state
that a host result is not proof of validity until the lake is unreadable to the account (already the
fourth-read owner step). Build the VM arm next as the arm that can be proven. Smallest first step: one
identity-free local sandbox run of the fix task (no `on`, no MCP), plain tree at base, no tests inside, patch
out, graded by the existing `gradePatch`, to measure the real per-task time; then decide on the toolchain
image (go first: one pinned toolchain tar in `sandbox-image.sh`, egress to the module proxy off, prefetched
module cache copied in) and a history bundle for the plain arm. Until both exist the VM arm answers a
different question (a fix without running tests), so it cannot replace the host arm. Open owner decisions:
a local identity-free sandbox entry (a new gateway surface, security read first), the subscription-terms
question for Legal, and whether both arms move together.
