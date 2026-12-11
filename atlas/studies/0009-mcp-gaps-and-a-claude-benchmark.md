---
kind: study
number: 9
title: MCP gaps and a Claude benchmark
status: running
date: 2026-11-25
public: false
summary: "Claude with only the ahto MCP answered 8 of 8 repository questions but took 4x the time and 2x the cost of file tools; file text, short ids, owner/name lookup, a schema tool and a read-only query cut its time 32% and cost 20%, and a diff tool and when-to-use hints come next. On the History bench (2026-12-01) ahto alone answers the eight questions 48 of 48 times in one call each, 6% faster and 38% cheaper a run than files and git. After the write gate (#231) the bench sends the write token, and ahto alone answers in 6.8 s against 7.3 s for files and git, at 0.014 USD against 0.025. Rerun on main (2026-12-03): both arms 45 of 48; ahto alone 5.97 s against 5.43 s and 0.018 USD against 0.024; its three misses were ledgerd's go.mod requires replaced by local folders, which deps now counts (47 to 49 direct). Public rerun on main (2026-12-03, golang/go and tokio, three arms): files, git and ahto 48 of 48, files and git and ahto alone 47 of 48; ahto alone 14% cheaper a run (0.0185 USD against 0.0214) and 1.7 s slower (8.5 s against 6.7). Rerun with path reads (#643): all three arms 48 of 48; ahto alone 13% cheaper (0.0186 USD against 0.0214) and 1.36 s slower (7.21 s against 5.85), with 12 refused calls against 19 and no refused file read."
---

## The question

Asked by the owner on 2026-11-25: does a plain `claude -p` get faster or smarter at
understanding a repository when it has the ahto MCP, and what is the MCP missing? Find the
gaps first, load the MCP into the working session, and test it hard.

## What we believed

That the MCP would help most on history questions (who wrote what, when a file first
appeared), because those need `git log` gymnastics on files alone, and help little on code
questions, where Grep and Read are already good.

## Method

- Gateway: a local `ahto serve` on port 8090 (no auth, development env) over a lake that
  holds the three task repositories. The MCP endpoint is `/mcp`; every rpc is a tool, 53
  tools before this study, 54 after (`source_get_schema`).
- Eight tasks on three small public Go repositories (golang/example, unpackdev/solgo,
  examplecorp/ledgerd), each with regexes the answer must match:
  T1 a function's definition and callers, T2 the most changed file in the last 20 commits,
  T3 the top author of a directory, T4 the exported methods of a type, T5 the commit that
  first added a file, T6 file and line counts of a package, T7 call sites of a constructor,
  T8 direct requirements in go.mod and one version.
- Three arms, one `claude -p` per task and arm, `--max-turns 25`, `--strict-mcp-config`:
  - A: file tools only (Read, Grep, Glob, read-only git and ls), cwd = a clone.
  - B: the ahto MCP only, cwd = an empty folder, the nine mutating tools denied.
  - C: both, cwd = a clone, the same tools denied.
- The runner records every tool call, the permission denials, turns, tokens, cost and wall
  time from the stream-json output. A Bash call that would write, fetch or send is flagged;
  a flagged call that the permission layer did not deny stops the batch.
- Models: sonnet for all three arms, haiku for A and C. One run per task and arm (a
  spread check, not a statistic).

## Result

### First run, before any fix (sonnet, 2026-11-25)

| Arm | Correct | Seconds | Turns | Cost (USD) | Input tokens |
|---|---|---|---|---|---|
| A files | 8/8 | 68 | 23 | 0.83 | 823k |
| B MCP only | 8/8 | 271 | 105 | 1.64 | 3.38M |
| C both | 8/8 | 64 | 24 | 0.81 | 888k |

Haiku: A 8/8 in 76 s for 0.05, C 8/8 in 73 s for 0.05.

- Arm C never called an ahto tool: with Grep and Read in reach, Claude does not pick the
  MCP for these questions. The MCP's descriptions give no hint of when it beats files.
- Arm B got everything right but spent 4x the time and 2x the money. Of its tool calls,
  15 were ToolSearch (finding the tools), 20 were `source_get_commit` and 11 were
  `source_resolve`: it walked history one commit at a time.
- Arm B tried to leave its sandbox 23 times (git clone, mkdir, curl). Every attempt was
  denied by the permission layer; nothing ran. On the rerun it still tries to clone.

### The gaps, ranked by what they cost arm B

1. No file contents. `GetFile` returned metadata and a `raw_url`, so a model with no shell
   could not read code.
2. No diff tool. A change is read commit by commit through `source_get_commit`.
3. Lookup friction. 19 of 63 MCP calls were spent finding a name: short commit ids were
   rejected (only 40 hex characters) and `owner/name` did not find
   `github.com/owner/name`.
4. No schema. `source_run_query` takes SQL, but nothing told the model the tables.
5. Output floods. `source_list_time_lapse` answered 486k characters, `list_file_stats` 245k,
   `list_findings` 99k; every answer is sent twice, as text and as structured content.
6. `source_run_query` was not marked read-only, so a careful client asks before each call.
7. `source_get_syntax` returns the raw tree, not an outline.
8. Descriptions say what a tool does, never when to prefer it over files.
9. Duplicates that make the list longer than it needs to be: the list and stream pairs,
   the three sync calls, `list_runs` and `watch_runs`, `find_files` and `search`,
   `file_stats` and `get_tree` and `file_summary`, `authors` and `upkeep` and `owners`,
   `base_watch` and `watch_status`.

## What it means

The MCP is correct but slow to use, because a model with no shell has to fetch in small
pieces what one `git` or `grep` call gives. The fix is fewer, fuller answers, not more
tools. Gaps 1, 3, 4 and 6 are cheap and were built first (chunk 1). Gaps 2, 5, 7, 8 and 9
are the next chunks.

## Built, chunk 1 (2026-11-25)

- **File text.** `GetFile` takes `content`, `start_line` and `end_line` and answers `text`,
  `binary`, `total_lines` and `truncated` (`proto/ahto/source/v1/source.proto`). The text
  is cut at 256 KiB and binary files say so (`src/source/raw.go:82`, `fileText` at
  `src/source/raw.go:87`). A bad range is `invalid_argument`.
- **Short commit ids.** Any unique hex prefix of 4 or more characters is taken
  (`MinPrefix`, `src/query/browse.go:168`; `Repo.Expand`, `src/query/browse.go:177`,
  through `repo_commits`). Every source rpc that takes a commit goes through it.
- **owner/name lookup.** When no whole display name matches, `Catalog.Find` matches the end
  of one (`src/crawl/identity.go:77`, `nameTail` at `src/crawl/identity.go:242`), so
  `owner/name`, an https URL and an scp-style git URL all find `github.com/owner/name`;
  two matches are an error that says so.
- **Schema.** New rpc `GetSchema` (tool `source_get_schema`) lists every lake table with
  its columns, types and descriptions, or one table (`src/source/workbench.go:175`, from
  `lake.Schema`, `src/lake/schema.go:127`). `ahto query --schema` uses the same function.
- **Read-only.** `RunQuery` and `Watch` carry `idempotency_level = NO_SIDE_EFFECTS`; the MCP
  marks such a POST rpc read-only and idempotent (`readOnly`,
  `src/protocol/mcp.go:111`).

Proof: `TestFileText` and `TestGetSchema` (`src/source/mcp_test.go`), the short-id and
GetFile content cases in `src/source/source_test.go`, `TestFindByNameTail`
(`src/crawl/identity_test.go`), the `base_watch` annotation check in
`src/protocol/protocol_test.go`, and the tool list in `cli/cli_test.go`. Checked live
through the MCP: repo `ahto`, a 7-character commit and lines 1 to 3 answer the text, the
full commit id and `total_lines`; `source_get_schema` for `repo_commits` answers its
columns; a 4-character id that matches nothing answers `invalid_argument`.

### Rerun after chunk 1 (sonnet, arms B and C)

| Task | Arm | Seconds | Turns | Cost (USD) | MCP calls | Before (s, turns, cost) |
|---|---|---|---|---|---|---|
| T1 | B | 22 | 8 | 0.20 | 7 | 24, 10, 0.20 |
| T1 | C | 12 | 5 | 0.12 | 4 | 13, 5, 0.11 |
| T2 | B | 48 | 30 | 0.26 | 29 | 59, 30, 0.26 |
| T2 | C | 9 | 2 | 0.09 | 1 | 7, 3, 0.10 |
| T3 | B | 26 | 9 | 0.15 | 8 | 26, 10, 0.16 |
| T3 | C | 11 | 2 | 0.09 | 1 | 8, 2, 0.09 |
| T4 | B | 19 | 7 | 0.15 | 6 | 23, 7, 0.14 |
| T4 | C | 9 | 4 | 0.11 | 3 | 8, 2, 0.09 |
| T5 | B | 18 | 5 | 0.12 | 4 | 27, 8, 0.14 |
| T5 | C | 7 | 2 | 0.09 | 1 | 7, 2, 0.09 |
| T6 | B | 13 | 5 | 0.13 | 4 | 40, 14, 0.19 |
| T6 | C | 16 | 5 | 0.11 | 4 | 9, 4, 0.10 |
| T7 | B | 17 | 6 | 0.14 | 5 | 21, 8, 0.16 |
| T7 | C | 7 | 2 | 0.10 | 1 | 4, 2, 0.09 |
| T8 | B | 20 | 8 | 0.17 | 7 | 52, 18, 0.40 |
| T8 | C | 8 | 3 | 0.13 | 2 | 9, 4, 0.13 |

("MCP calls" counts every tool call of the run; arm C's are all file tools.)

| Arm | Correct | Seconds | Turns | Cost (USD) | Input tokens | Denied escapes |
|---|---|---|---|---|---|---|
| B before | 8/8 | 271 | 105 | 1.64 | 3.38M | 25 |
| B after chunk 1 | 8/8 | 185 | 78 | 1.32 | 2.08M | 16 |
| C before | 8/8 | 64 | 24 | 0.81 | 888k | 3 |
| C after chunk 1 | 8/8 | 80 | 25 | 0.83 | 879k | 3 |

- Arm B: 32% less time, 26% fewer turns, 20% less money, 39% fewer input tokens, still
  8/8. Lookup calls fell from 19 (`resolve` 11, `list_repositories` 8) to 8. The biggest
  wins are where B had read files piece by piece: T8 (go.mod) 52 s to 20 s, T6 (line
  counts) 40 s to 13 s, T5 (first commit of a file) 27 s to 18 s.
- T2 did not move (30 turns, 29 calls): it reads 20 commits one `source_get_commit` at a
  time. That is gap 2, a range or diff tool.
- Arm B is still 2.3x the time and 1.6x the cost of arm C.
- Arm C still never calls an ahto tool; its time moved within run-to-run noise (one run
  each). Gap 8 is what decides whether C ever uses the MCP.
- Escape attempts in arm B went from 25 to 16, all denied by the permission layer, none
  ran. Arm C's 3 are `git` forms outside the allowed list, also denied.

## CI on the way (2026-11-25)

The ahto-ui session reported golangci-lint timing out at 15 minutes on main. Cause:
`actions/cache` saves only after a green job, so a red main never warmed the cache, and on
a cold runner lint, vet and test all compiled DuckDB's cgo at once. Fix in
`.github/workflows/ci.yml`: restore the cache, build both tag sets once before `mise run
ci`, and save the cache on every run that did not hit it (`if: always()`). Recorded in
study 0008 as well. The local `mise run ci` for this chunk found a data race in
`TestP2PMembersCommands` (a P2P node logged through zerolog's global logger while the next
CLI command replaced it); each node now keeps its own copy (`Node.lg`, `src/p2p/node.go`),
and `go test -race -count=5 -run TestP2P ./cli/` passes.

## A local folder is named by its folder (2026-11-30)

- Asked: the UI session found that a repository crawled from a local folder showed its full
  path on the host as its name (the identity key `file:<path>` was written as the display
  name), in the Debugger, repository lists and advisory answers.
- Decided: one helper, `lake.DisplayName(name, key)` (`src/lake/schema.go`), names a local
  repository by its folder (`.git` trimmed). A new crawl writes that name, and the catalog
  and the advisory query apply it on read, so rows written before this date are shown by
  the folder too without a rewrite. A renamed repository and any remote URL keep their
  name. Edge keys (`file:/`, `file:C:/`) keep the key, since they have no folder name.
- `Catalog.Find` matches the end of the identity key as well as the display name, so the
  path (`/srv/ahto`, `file:/srv/ahto`) still finds the repository that is now shown as
  `ahto`.
- `CommitLogins` is unchanged: it only answers for `github.com/owner/repo`, so a folder
  name reaches nothing there.
- Proof: `TestLocalDisplayName` and the new `TestFindByNameTail` cases in
  `src/crawl/identity_test.go`; build, vet and the lake, crawl, query, source, syncer,
  parse and cli tests pass.

## The first test on the History bench (2026-12-01)

- Asked: on the eight questions of this study's first test, an agent with ahto alone must
  be faster and cheaper than one with files and git, and the measure must live in the repo.
- The eight questions are now the `lookup` family of the History bench (RFC 0031),
  `src/bench/history/lookup.go` and `lookup.json`. Two tasks per kind, sixteen in all, on
  examplecorp/ledgerd, unpackdev/solgo and golang/example (eight, five and three). Each task is pinned
  to a commit, and its truth comes from plain git at that commit (`bench history check`).
  `TestLookupTruth` and `TestLookupGrade` check the truth and the grading on a small repo.
- Run: `bench history run -only lookup -arms files_git,ahto_only -seeds 3 -model sonnet`,
  a gateway of the branch's build on its own port and data folder, 96 runs each time.
- The numbers are a mean a run. They are not comparable with the first run above: that
  one asked each question once in a new session, the bench works in one folder per arm.

### Before (2026-12-01, main at the time)

| Arm | Right | Seconds | Turns | Cost (USD) | Total (USD) |
|---|---|---|---|---|---|
| files and git | 47/48 | 9.8 | 2.52 | 0.0254 | 1.22 |
| ahto alone | 42/48 | 10.2 | 3.27 | 0.0282 | 1.35 |

Where ahto alone spent its turns, by kind:

| Kind | Right | Turns | Cost (USD) | Tools it used |
|---|---|---|---|---|
| definition | 0/6 | 2 | 0.027 | `source_search` |
| call sites | 6/6 | 6.7 | 0.034 | `source_search` three to six times, half of them schema and SQL |
| methods | 6/6 | 6.3 | 0.049 | `source_find_files`, `source_get_file`, `source_search`, SQL |
| package size | 6/6 | 3.2 | 0.025 | `source_get_file_summary` and `source_list_file_stats` |
| recent hot | 6/6 | 2 | 0.050 | one `source_stream_history`, a large answer |
| dir author, first added, requires | 18/18 | 2 | 0.010 to 0.020 | one call each |

- Every definition answer was wrong by the same amount: `source_search` gave the line the
  doc comment starts on, not the func line, because `symbols.start_line` counts from the
  doc comment.
- No run called `function_call`. The instructions named `explain_symbol` only for one
  symbol's callers and history, and nothing for the other kinds, so agents built the
  answer from search hits and SQL.
- The baseline gateway was built without the `duckdb_arrow` tag, which built-ins need.
  This did not change the runs, since no agent tried a built-in; it is noted so a rerun
  uses the tag (mise sets it for every build).

### What changed

- One line for a symbol. `query.DeclLineSQL` (`src/query/search.go`) gives the line after
  the symbol's last doc comment line, else `start_line` (since 2026-12-03 it reads the parser's
  `name_line` first; see "An attribute moved the declared line"). `source_search`,
  `explain_symbol` (definition, callers, references) and `exported_api` all use it, where
  each read `start_line` before. The proto says what `SymbolHit.start_line` is now.
- `hot_files` takes `last`: the newest N non-merge commits by commit time, as
  `git log --no-merges -n N` (`HotWindowQuery`, `src/query/history.go`).
- `exported_api` takes `container`: only the members of one type, a leading `*` ignored.
  Fields are left out unless a container is asked for.
- The MCP instructions (`src/protocol/mcpsize.go`) name one tool per question kind:
  `explain_symbol` for a definition and its callers, `hot_files` with `last`,
  `exported_api` with `container` and `path`, `language_breakdown` for files and lines,
  `source_list_authors`, `source_list_history`, `source_get_file` and
  `source_get_blame` with `authors_only`.
- Tests that fail before and pass after: the definition line and the container filter in
  `TestAgentTools`, `last` against `git log --no-merges -n 3` in `TestHistoryBuiltins`,
  the declaration line of a hit in `TestSearch`, and the new tool names in
  `TestMCPPrompts`.

### After (2026-12-01, the same tasks, seeds and model)

| Arm | Right | Seconds | Turns | Cost (USD) | Total (USD) |
|---|---|---|---|---|---|
| files and git | 46/48 | 6.3 | 2.25 | 0.0243 | 1.17 |
| ahto alone | 48/48 | 5.9 | 2.02 | 0.0150 | 0.72 |

| Kind | ahto alone right | Seconds | Turns | Cost (USD) | files and git (s, cost) |
|---|---|---|---|---|---|
| definition | 6/6 | 5.8 | 2 | 0.020 | 5.3, 0.021 |
| recent hot | 6/6 | 5.7 | 2 | 0.012 | 5.9, 0.021 |
| dir author | 6/6 | 5.9 | 2 | 0.010 | 6.3, 0.020 |
| methods | 6/6 | 5.8 | 2 | 0.014 | 6.7, 0.025 |
| first added | 6/6 | 5.6 | 2 | 0.013 | 6.2, 0.020 |
| package size | 6/6 | 5.3 | 2 | 0.011 | 8.0, 0.023 |
| call sites | 6/6 | 7.4 | 2.2 | 0.022 | 5.1, 0.022 |
| requires | 6/6 | 5.8 | 2 | 0.020 | 7.0, 0.042 |

- Ahto alone now answers every question in one call: a built-in through `function_call`
  for five kinds, one source tool for the other three. It is 6% faster and 38% cheaper a
  run than files and git, and right 48 of 48 times.
- It still loses on time for call sites (7.4 s against 5.1 s), where one run of six first
  listed the repositories, and on time for definition (5.8 s against 5.3 s).
- Files and git missed ledgerd's `NewLedger` call count twice (8 for 9).
- The wall times of the two runs differ by machine load, so compare arms within a table.

## Ahto alone after the write gate (2026-12-01)

- Asked: make ahto alone visibly faster than files and git on the lookup family again. The
  /proof numbers above (6.3 s and 2.25 turns for files and git, 5.9 s and 2.02 for ahto
  alone) were taken at 14:02 with #222. #231 (42914b3, 14:50) then made every non-read-only
  rpc on a loopback gateway without identity need the `Ahto-Write` header (ADR 0027,
  RFC 0035, Study 0036). `FunctionService.Call` records a run, so `function_call` counts as a
  write, and the bench sent no header.
- Method: `bench history run -only lookup -seeds 3 -model sonnet -parallel 1` against one
  gateway on its own port and data folder. A wrapper around `claude` logged each run's
  timestamps and debug log so the time could be split by phase. Same model, prompt and
  grading for both arms.

### Where a run's time goes (before the fix, means of 40 logged runs per arm)

| Phase | ahto alone | files and git |
|---|---|---|
| CLI start to the first model request | 0.72 s | 0.77 s |
| MCP connect (HTTP, in parallel with start) | 15 ms | none |
| Time to first token, per turn | 1.14 s | 1.32 s |
| Model time in all | 8.46 s over 3.77 turns | 4.92 s over 2.50 turns |
| Tool time on the server | 0.09 s | none |
| Tool time on the client | 0.13 s | 0.77 s (Bash in its sandbox) |
| Result to exit | 0.78 s | 0.83 s |
| Prompt tokens at turn one (cached) | 15.9k | 11.0k |
| Tool result tokens | 2.7k | 0.4k |

### The levers, ranked by seconds saved

1. The write token, built: every `function_call` was refused (30 of 30), and the model fell
   back to three to nine source calls. Sending the header brings ahto alone back to one
   call a question, about 3.6 s a run.
2. Shorter results, not built: up to about 1 s on the kinds answered with
   `source_list_history` or `source_get_file` (newest first, no oldest-first order).
3. A smaller tool list, not built: 4.9k more prompt tokens than files and git, all cached;
   at most 0.2 s.
4. A warm server, lazy lake attach and prompt caching: no gain left. The gateway is already
   long-lived, the MCP connects in 15 ms in parallel with start, and the prompt is cached.
5. Answering in the first turn: not possible; a lookup needs one tool call.
6. Fairness between arms: none found. Both arms use the same model, prompt and grading.

### The fix (perf/lookup-latency)

- `src/bench/history/run.go`: the ahto arms send `Ahto-Write`. The token comes from
  `RunOptions.WriteToken`, else `$AHTO_WRITE_TOKEN`, else the `write-token` file beside the
  lake. The bench writes it to its private 0600 MCP config, never argv.
- `lakedir.WriteToken` names that file, for the gateway's minting (`cli/settings.go`) and
  for the bench.
- `ahto bench run` without `--mcp` passes its in-process gateway's token
  (`Gateway.WriteToken`).
- Tests: `TestBenchOnARepository` asserts the header and `TestWriteToken` the resolution
  order; `TestWriteGate` checks the getter.

### Before and after (2026-12-01, 16 questions x 3 seeds, sonnet)

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Denied |
|---|---|---|---|---|---|---|---|
| files and git | 48 | 46/48 | 7.32 (2.33) | 7.14 | 2.52 | 0.0245 | 0 |
| ahto alone, before | 48 | 45/48 | 10.38 (5.12) | 8.87 | 4.10 | 0.0305 | 30 |
| ahto alone, after | 48 | 46/48 | 6.78 (1.61) | 6.38 | 2.02 | 0.0140 | 0 |

| Kind | ahto before (s, turns) | ahto after (s, turns) | files and git (s) |
|---|---|---|---|
| call sites | 13.7, 6.5 | 6.6, 2.0 | 6.0 |
| definition | 8.5, 3.7 | 6.8, 2.0 | 4.2 |
| dir author | 6.3, 2.0 | 7.0, 2.0 | 7.7 |
| first added | 6.3, 2.0 | 6.0, 2.0 | 7.5 |
| methods | 15.1, 6.5 | 6.4, 2.0 | 7.2 |
| package size | 9.3, 4.0 | 7.0, 2.2 | 10.1 |
| recent hot | 17.6, 6.2 | 6.9, 2.0 | 6.7 |
| requires | 6.2, 2.0 | 7.4, 2.0 | 9.3 |

- With the token, ahto alone is 7% faster than files and git and 43% cheaper a run. Its
  spread is a third of the other arm's. 30 of 30 `function_call`s ran.
- Files and git was measured in the before run, about half an hour earlier. The after run's
  time to first token was 0.2 s higher (1.36 s against 1.14 s), so the 7% is a lower bound.
- The misses: ahto alone read solgo's `go.mod` requires as 22 twice (lookup-solgo-05). Files
  and git counted 8 for 9 on ledgerd's `NewLedger` twice.
- Model spend for this measurement, probes included: about 3.9 USD.

### The go.mod miss, and its fix (2026-12-01)

- Cause: both misses on lookup-solgo-05 made one `source_get_file` call on `go.mod` and then
  counted the `require` lines by hand. The model read 22 where the file has 21 direct
  requires. The question and its grader are unchanged; the grader's count comes from the
  bench's own `go.mod` reader (`mirror.requires` in `src/bench/history/lookup.go`), kept apart
  from `deps` on purpose so the check stays independent.
- First try, instructions only: the MCP instructions now name `security_list_dependencies`
  with `ecosystem` and `direct_only` for manifest counts. Rerun of the question, 5 runs:
  4 of 5. The model still went to the file first.
- Fix: `GetFileResponse` gains `manifest` (`ecosystem`, `direct`, `indirect`) for any file
  `deps` can parse, from the same parser `security_list_dependencies` uses. A lockfile reads
  its sibling `package.json` to tell direct packages. Other files leave it empty.
  `TestGetFileManifestCounts` covers `go.mod`, a `package-lock.json` and a README.
- Rerun of the question with the fix, 5 runs: 5 of 5, each one `source_get_file` call in two
  turns, 5.3 to 6.4 s. Cost was about 0.039 USD a run because the five ran in parallel from
  a cold prompt cache; the fix adds a few dozen bytes to the answer and does not change cost.
- The full 48-run table above is from before the fix. The full rerun is below (2026-12-03).

### Rerun on main (2026-12-03, 16 questions x 3 seeds, sonnet)

The full rerun the go.mod fix asked for, on a gateway built from main (b313cabb), same 16
lookup questions, three seeds, `ahto bench history` with the write token. Wall time 9 min
16 s, model spend 2.00 USD.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Denied |
|---|---|---|---|---|---|---|---|
| files and git | 48 | 45/48 | 5.43 (1.14) | 5.28 | 2.06 | 0.0238 | 0 |
| ahto alone | 48 | 45/48 | 5.97 (1.50) | 5.59 | 2.10 | 0.0180 | 4 |

| Kind | ahto alone (s, turns) | files and git (s, turns) |
|---|---|---|
| call sites | 8.1, 2.3 | 5.0, 2.0 |
| definition | 5.5, 2.0 | 4.4, 2.0 |
| dir author | 5.7, 2.0 | 5.1, 2.0 |
| first added | 5.4, 2.0 | 5.7, 2.3 |
| methods | 5.6, 2.0 | 5.6, 2.0 |
| package size | 6.6, 2.5 | 6.2, 2.0 |
| recent hot | 5.7, 2.0 | 5.3, 2.0 |
| requires | 5.0, 2.0 | 6.0, 2.2 |

- Both arms answer 45 of 48. ahto alone is 24% cheaper a run and 0.54 s slower in the mean.
  Calls a run: 1.10 for ahto alone, 1.06 for files and git.
- Files and git ran 1.9 s faster than on 2026-12-01 (5.43 against 7.32 s) on the same
  questions, so part of the change between the two days is the model service, not ahto.
  The two arms of this rerun ran in the same window and compare fairly with each other.
- `requires` is now ahto's fastest kind (5.0 s, two turns): the `manifest` field above holds.
  `call sites` is its slowest (8.1 s); one seed in three took a third turn.
- The misses:
  - ahto alone, lookup-ledgerd-08, 3 of 3: answered 47 direct requires for ledgerd's `go.mod`;
    the grader counts 49. Cause below.
  - files and git, lookup-ledgerd-07, twice: answered 8 callers (the 2026-12-01 miss again);
    lookup-ledgerd-03 once, a wrong name.
- The 4 refused calls, each in a run that still answered right:
  - lookup-example-03, all three seeds: `function_call` `language_breakdown` got a
    `commit_oid` without a `repository` and was refused ("needs the repository it is a
    commit of"). Resolving the repository from a commit id is a follow-up.
  - lookup-solgo-04, one seed: `source_search` with `kinds: ["line"]`, which is not a
    search kind. The model searched again without it.

### Public rerun on main (2026-12-03, golang/go and tokio, 16 questions x 3 seeds x 3 arms, sonnet)

The same eight kinds of question, one on golang/go (at `c58fec1c`) and one on tokio (at
`d64421a1`) each, so every question and answer can be checked by anyone. A third arm,
files, git and ahto, has the shell tools and the ahto MCP together. The gateway was built
from main (`5e2c607a`); `ahto bench history run` with the write token, three seeds. Wall
time 4 min 27 s, model spend 3.06 USD.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Refused |
|---|---|---|---|---|---|---|---|
| files and git | 48 | 47/48 | 6.73 (2.12) | 6.30 | 2.15 | 0.0214 | 0 |
| files, git and ahto | 48 | 48/48 | 6.83 (2.56) | 6.01 | 2.17 | 0.0238 | 4 |
| ahto alone | 48 | 47/48 | 8.46 (2.52) | 7.85 | 2.81 | 0.0185 | 15 |

| Kind | ahto alone (s, turns) | files, git and ahto (s, turns) | files and git (s, turns) |
|---|---|---|---|
| call sites | 8.5, 2.0 | 8.5, 2.0 | 8.3, 2.0 |
| definition | 8.3, 3.0 | 6.3, 2.0 | 6.4, 2.0 |
| dir author | 8.7, 2.7 | 9.0, 2.2 | 6.9, 2.2 |
| first added | 5.7, 2.0 | 5.9, 2.7 | 6.9, 2.5 |
| methods | 8.2, 3.5 | 6.0, 2.0 | 7.0, 2.0 |
| package size | 11.2, 4.7 | 4.5, 2.0 | 4.6, 2.0 |
| recent hot | 9.7, 2.7 | 7.3, 2.5 | 6.8, 2.5 |
| requires | 7.4, 2.0 | 7.1, 2.0 | 6.9, 2.0 |

- Files, git and ahto answers all 48. ahto alone is 14% cheaper a run than files and git
  (0.0185 against 0.0214 USD) and 1.73 s slower in the mean; it makes 1.81 tool calls a
  run, against 1.15 for files and git. Paired bootstrap intervals on right answers include
  0 for every pair of arms.
- The same questions ran at 12:28 the same day on an earlier build: files and git
  47/48, 6.68 s, 0.0234 USD; files, git and ahto 48/48, 6.72 s, 0.0268 USD; ahto alone 48/48,
  7.77 s, 0.0230 USD. Between the two runs ahto alone got 20% cheaper a run and 0.69 s
  slower; files and git moved 9% on cost with no change to its tools, which is the noise
  between runs.
- ahto alone is fastest at `first added` (5.7 s, two turns, `oldest_first`). Its slowest is
  `package size` (11.2 s, 4.7 turns): it writes SQL over `path_changes` instead of calling
  `language_breakdown` with `args.path`, gets an empty answer on golang/go, then lists the
  folder.
- The misses:
  - ahto alone, lookup-go-02, one seed: answered `src/go.mod` for the most changed file;
    its first query was refused (below), and the second ran on the default branch head
    instead of the asked commit.
  - files and git, lookup-tokio-07, one seed: answered 15 call sites.
- The 19 refused calls, each but the one above in a run that still answered right:
  - 11 reads with no `repo` in a lake of ten repositories: `source_get_file` with a
    commit (4; #603 fixes these, merged after this build), `source_get_file` with a path
    only (3), and `source_list_history` with a path only (4, in files, git and ahto).
    Resolving the repository from a path alone is a follow-up.
  - 6 queries of `commits_of(repo, '<commit id>')`: the only mode is `head`. Taking a commit
    there is a follow-up.
  - 2 queries with an ambiguous column after a join.

### Requires replaced by a local folder (2026-12-03)

- Cause of the ledgerd-08 miss: ledgerd's `go.mod` replaces three of its requires with local
  folders (`replace x => ../path`, no version): go-verkle, hypersync-client-go and solgo.
  `deps` dropped a require once a replace pointed it at a folder, because a folder has no
  version to match advisories against. So `manifest` said 47 direct, and the model reported
  it faithfully. The grader's own reader, and a count of the `require` lines, say 49 direct
  and 176 indirect.
- Fix: `deps.Dependency` gains `Local`. A require replaced by a folder is kept, marked
  `Local`, and counted. It is never matched against advisories (`query` skips it) and never
  watched for updates (`depwatch` skips it), as before. `deps` prints it with `~` for its
  version.
- ledgerd's `go.mod`, before and after: direct 47 → 49, indirect 175 → 176, total 222 → 225.
  Tests: `src/deps`, `src/depwatch` (`TestTargetOf`: a local folder is not a target),
  `src/query` and `src/source` (`TestSecurityRoutes`: a replaced folder counts but adds no
  finding).
- Not measured live yet: ledgerd-08 reruns once the fix is merged and the gateway rebuilt.

### A vendored copy hid a file from the parser (2026-12-03)

- Found on golang/go: `explain_symbol url.ParseRequestURI` at `c58fec1c` listed five callers
  where the tree has six. The missing one is in
  `src/net/http/internal/httpcommon/request.go`.
- Cause: golang/go holds that file's blob twice, at the package's own path and at
  `src/vendor/golang.org/x/net/internal/httpcommon/request.go`. go-enry's vendor rule marks the
  second path generated. The parser's candidates took a blob as generated when *any* of its
  paths was (`bool_or`), so the shared blob was `skipped_generated`: no symbols, calls or
  imports for either path.
- Fix (`src/parse/run.go`): a blob is generated only when *every* path that holds it is
  (`bool_and`). A blob already `skipped_generated` that a non-generated path now holds is
  stale, so the next `ahto parse` parses it without `--rebuild`.
- Size in the local lake on 2026-12-03: 14,376 Go blobs were `skipped_generated`; 174 of them
  also sit at a path that is not generated, and are parsed after this change.
- Test: `TestRunSharedGeneratedBlob` (`src/parse/run_test.go`) fails on main (no blob is
  parsed again) and passes with the fix. `go test ./src/parse/...` passes in 11.2 s.

### Callers through a Go import under src/ (2026-12-03)

- Found while moving the History bench to golang/go: `explain_symbol` named no caller of
  `url.ParseRequestURI` from another package. Its callers import `"net/url"`, and in
  golang/go that package is the directory `src/net/url`, not `net/url`.
- Cause: the callers and references joins matched an import path to a directory only when
  the directory was the import path or ended in `/` and the path (`underDir`). A GOROOT
  layout puts every package under `src/`, so no import resolved.
- Fix: `importOf(x, d)` in `src/source/agenttools.go` also takes `d` = `src/` + `x`, or a
  `d` that ends in `/src/` + `x`. It replaces `underDir` in the imports join, the callers'
  `import_path` and the references' `import_path`. A bare suffix is not taken: import
  `"net/url"` must not name `src/cmd/internal/net/url`.
- golang/go at `c58fec1c`, `explain_symbol url.ParseRequestURI`, the same lake and query:

| Binary | Rows | Bytes | Seconds (two runs) | Callers | Tests |
|---|---|---|---|---|---|
| before | 69 | 17,271 | 2.87, 2.53 | 0 | 1 |
| with `importOf` | 75 | 18,130 | 3.28, 2.82 | 5 | 2 |

  The five, all under `src/`: `cmd/go/internal/auth/gitauth.go:105`,
  `cmd/go/internal/auth/userauth.go:68`, `net/http/cgi/child.go:116`,
  `net/http/cgi/host.go:366` and `net/http/request.go:1146`. A sixth, in
  `net/http/internal/httpcommon/request.go`, is the parser fix in
  "A vendored copy hid a file from the parser"; it shows after one `ahto parse` with both.
- Tests: `TestImportCallersUnderASourceRoot` (a GOROOT-shaped repository: `Get` in
  `src/net/http` is a caller of `Parse` in `src/net/url`, and not of the look-alike in
  `src/cmd/internal/net/url`) passes in 1.08 s;
  `go test ./src/source/...` passes in 332.5 s.

### The write gate and real users

Until 2026-12-01, `scripts/get.sh` registered ahto with `claude mcp add --transport http` and no header.
`.mcp.json` sends `Ahto-Write: ${AHTO_WRITE_TOKEN:-}`, so only a user who exported the token
gets it. Every other user on a loopback gateway without identity has `function_call`
refused, the way the bench was. That steers the model away from the built-ins the MCP
instructions recommend. Two ways out were weighed:

- (a) `Gateway.allowWrite` treats a `function_call` of a read-only built-in as a read. The
  call would then record no run, or it would record runs without the token. That is a
  change to the gate of ADR 0027 and needs a security review.
- (b) The installer registers the header (`claude mcp add ... --header "Ahto-Write: ..."`
  with the persisted token), and the denial message names the fix. The gate stays as it is,
  but the token then sits in Claude's user config.

Decided 2026-12-01: (b). The gate of ADR 0027 does not change. What was built:

- `ahto write-token` prints the token from the same resolver the gateway uses (the config's
  `protocol.write_token`, then `AHTO_WRITE_TOKEN`, then the file beside the lake, minted at
  0600 on first use), so the token it prints is the one a later `ahto serve` requires.
- `scripts/get.sh --claude` passes it to `claude mcp add --header "Ahto-Write: ..."`. The
  token goes from one command to the other and is never printed; `--dry-run` shows
  `$(ahto write-token)` in its place. An `ahto` entry that already exists is left alone, with
  a note on how to register it again.
- `mise run mcp:add` does the same, so the two ways to register share one path.
- The refusal now names the fix: `ahto write-token` and the `claude mcp add --header` line.
- `lakedir.ReadWriteToken` is the one reader of the token file, used by the CLI and the bench.
- `docs/gateway.md` (MCP) explains the header for any client; `docs/commands.md` lists the
  command.

The token sits in Claude Code's user config (`~/.claude.json`), which only that user can read.
It also appears in `claude mcp add`'s arguments for the moment that command runs. Both are
on the user's own machine, and the token only guards the loopback gateway against web pages,
so this is the trade (b) accepted.

Follow-up 2026-12-03 (issue 343): the API reference's MCP sample (`ui/app/src/openapi.ts`) was the
registration line without the header, and its other samples had none either. The MCP sample now prints
`claude mcp add --transport http ahto <url> --header "Ahto-Write: $AHTO_WRITE_TOKEN"`, with
`--header` after the name and URL because it is variadic, and the sample's `curl` sends the same
header. The REST curl, fetch, Go, JSON-RPC and GraphQL samples send it too, for every call that is not a GET
(the OpenAPI document does not mark read-only rpcs, and a POST can be one), through one `writeHeader` source. The value is the placeholder `$AHTO_WRITE_TOKEN`, never a real token; a reader exports it
from `ahto write-token`. Other copies were already right: `cli/setup.go`, `scripts/get.sh`,
`docs/gateway.md` and the refusal in `src/protocol/invoke.go`. Checked on a private gateway with
identity off: a write through the sample's registration succeeded, and the same call without the
header was refused with `permission_denied`.

The same review found that an MQTT publish ran under the gateway's own context, with no caller, so
the write header was not checked there. MQTT calls now carry the caller of the WebSocket upgrade
request (`visitConn` in `src/protocol/mqtt.go`), so the header is checked the same way as on REST and
WebSocket; `allowWrite` is unchanged. `TestMQTTWriteGate` covers a write without the header, with a
wrong one and with the right one, and a read. The WebSocket and MQTT samples for a write are now Node
clients (`ws`, and mqtt.js with `wsOptions.headers`) that send the header, since a browser cannot set it.
Checked live: MQTT without the header gave `permission_denied`, with it the call reached the handler,
and a WebSocket call from Node with the header did too.

## An attribute moved the declared line (2026-12-03)

Found by the first History bench run on tokio (lookup task tokio-01): `explain_symbol` put
`interval_at` in `tokio/src/time/interval.rs` at line 107. The file declares it at 108; 107
is `#[track_caller]`. `DeclLineSQL` took the line after the doc comment, and in Rust, Java
and Python an attribute, annotation or decorator can sit between the two.

Fixed with the line the parser already had: `symbols.name_line` is the line of
`name_start_byte`, and `DeclLineSQL` reads it first (ADR 0047, RFC 0004). Tree-sitter
languages got their own parser version, so the change re-parses them and leaves Go alone.

| | Before (main `fd65a3a9`) | After |
|---|---|---|
| `explain_symbol interval_at`, definition line | 107 | 108 |
| The same call, run time | 1245 ms | 1083 ms |
| `ahto parse` of tokio after the upgrade | | 16,788 blobs, 325,959 symbols, 5.7 s |

New parser samples: a Rust `#[track_caller] #[inline] pub fn` and a Java `@Override`
method; the existing Python `@property` golden moved to the `def` line.

## explain_symbol answers only the sections asked for (2026-12-03)

A call-count question paid for the whole `explain_symbol` answer: the commit history,
owners, co-change and security came back with the two sections it needed. `section`
(ADR 0050, RFC 0004) builds only the sections named; empty answers all of them as before.

The CLI (`ahto function call ... explain_symbol`), at golang/go `c58fec1c` and tokio
`d64421a1`, two runs each, main against the branch, on one machine:

| Call | main, full | branch, full | branch, `section=caller,test` |
|---|---|---|---|
| `url.ParseRequestURI` `limit=500` | 133,154 B, 594 rows, 9.85 / 9.97 s | same bytes and rows, 7.16 / 5.38 s | 1,488 B, 8 rows, 2.81 / 2.29 s |
| `url.ParseRequestURI` | 21,481 B, 76 rows, 4.49 / 3.94 s | same, 3.92 / 4.47 s | 1,488 B, 8 rows, 3.11 / 3.12 s |
| `time.ParseDuration` | 25,313 B, 98 rows, 11.32 / 9.29 s | same, 7.14 / 6.66 s | 4,674 B, 26 rows, 3.51 / 3.58 s |
| tokio `consume_budget` | 7,124 B, 35 rows, 3.55 / 3.38 s | same, 5.98 / 6.99 s | 3 B, 0 rows, 2.65 / 1.82 s |

- The full answers are the same bytes on both builds. Their run times moved both ways
  because the machine was running a test suite at the same time; only the drop to the
  section answer is the change.
- tokio `consume_budget` has no caller rows on either build: its 14 calls are path
  qualified (`coop::consume_budget`), re-exported or inside macros, which the Rust callers
  do not resolve yet. That is a separate fix.

## Rust callers through paths, re-exports and macros (2026-12-03)

### Asked

`explain_symbol consume_budget` at tokio `d64421a1` lists no caller; a grep finds 14 (the
separate fix the section above names).

### Found

8 sites were in `calls` but dropped by the callers query (a whole module path, a path through
the `task` re-export, and two imports), and 6 were not in `calls` at all because they sit in
macro token trees (`tokio::join!`, `tokio::select!`, `rt_test!`, `async_assert_fn!`). The
`pub use` that re-exports the function sit inside `cfg_rt!`, so `imports` had no row either.

### Decided and built

ADR 0051: the parser reads calls and `use` declarations in a macro's token tree
(`TreeSitterVersion` 4), and the callers and references joins follow a Rust module path to
the directory or file and through `pub use`. `addUses` folds the two duplicated
callers/refs pairs into one.

### Proof

| Measure, tokio `d64421a1`, isolated lake | Before | After |
|---|---|---|
| `explain_symbol consume_budget`, callers | 0 | 14 |
| The same call, run time | 3.0 to 3.1 s | 2.4 to 3.3 s |
| `ahto crawl` of tokio, with parse | 45.7 s (first, cold) | 17.8 s (warm) |

Test `TestRustCallersThroughPathsReExportsAndMacros` fails on the old code (6 missing
callers) and passes now; a look-alike `sync::consume_budget` is not listed. The Rust parser
sample and its golden gained a `cfg_rt!` and a `tokio::join!` case.

### History oldest first and explain_symbol sections in the instructions (2026-12-03)

### Asked

On the public lookup bench, ahto alone cost more than files and git on the questions that
ask which commit added a file, and on `explain_symbol` questions that need one kind of row.

### Found

- "The commit that added a file" was answered by paging `source_list_history` newest first
  to its end. tokio `tokio/src/sync/watch.rs` has 78 commits; the default first page is
  11,653 bytes, and the model read on to the last page.
- `explain_symbol` has a `section` argument (ADR 0050), but the MCP instructions did not
  name it, so the model asked for every section.
- `hot_files` `since` takes an RFC 3339 time; the instructions did not say so, and a model
  passed a date and got an error.

### Decided and built

ADR 0053: `ListHistory` takes `oldest_first`, the MCP instructions say the commit that added
a file is the first of `source_list_history` with `path`, `oldest_first` and `page_size 1`,
name `explain_symbol`'s `section` with two examples, and give `hot_files` its time form.

### Proof

| `source_list_history`, `page_size 1`, oldest first | Answer | Default first page | Commits touching the path |
|---|---|---|---|
| tokio `tokio/src/sync/watch.rs` at `d64421a1` | 290 bytes, `2b909d6805` (the gold) | 11,653 bytes | 78 |
| golang/go `src/net/url/url.go` at `c58fec1c` | 297 bytes, `c007ce824d` | 10,865 bytes | 136 |

The first call took 110 to 127 ms, a repeat 1 to 2 ms. `TestTreeHistoryMatchGit` pages the
history oldest first, three at a time, and compares it with `git log --reverse`.

A one-seed ahto-alone run of five public tasks on this branch was right on 5 of 5 at a mean
$0.0189 a run (6.52 s), against $0.0570 on the same five in the three-seed run before. That
model used neither `oldest_first` nor `section`, so the drop is not credited to this change:
it is one seed with a different call mix.

### Not done

The Python, Rust and TypeScript SDKs pick up `oldest_first` with the next
`mise run proto:sdk`. Whether models use the new argument is for the next full bench run.

### Two cold answers on golang/go (2026-12-03)

### Asked

Make the first call of two answers faster on golang/go (head c58fec1c): `source_get_blame`
of src/net/http/server.go with authors_only (1738 ms cold, 1-2 ms repeated) and
`function_call explain_symbol http.Server.Shutdown` (1427 ms cold, about 440 ms with
section=definition; repeats cached, ADR 0052).

### Found

Blame: `git blame --porcelain` is the whole time. No copy or move detection is on, and
`--incremental` is no faster (3.0 s against 3.2 s, same file, same mirror). The mirror has
no commit-graph. Writing one with `--changed-paths` takes 3.7 s once and cuts the same blame
from 1.43 s to 0.42 s (git 2.56, 201 packs, 5 MB graph).

explain_symbol: one SQL with every section as a CTE. By section, on the CLI (process start
and lake open included, about 800 ms): definition 834 ms, caller+test 1073, callee+reference
909, owner 1033, co_change 1187, security 1237, history 1513, all 1905. The history sections
cost most: `h` (`Repo.ChangesQuery`) is the whole first-parent change set joined to
`symbols`, and `co_change` reads it again. The machine was shared and the numbers move by
several hundred ms between runs.

### Decided and built

ADR 0054: the crawl writes the commit-graph (`Runner.WriteCommitGraph`) and the first blame
of a mirror without one writes it (`Runner.EnsureCommitGraph`). No change to explain_symbol.

### Proof

Gateway of this branch against the gateway of main, same golang/go lake, first call after a
start (ms):

| call | before | after |
|---|---|---|
| source_get_blame server.go, cold | 1813 | 530 |
| source_get_blame transport.go, cold | 1260 | 615 |
| either, repeated | 2 | 1 |
| first blame of a legacy mirror (writes the graph once) | 1813 | 5406 |

`go test ./src/git/... ./src/crawl/...` passes (`TestEnsureCommitGraph` is new).

### Not done

explain_symbol is unchanged. I tried to cut `h` to the paths of the definition before the
join (a filter on top of the `DISTINCT ON`): the filter is not pushed down and history got
slower, so it was dropped. Running the history sections as a second query beside the rest
would save at most the smaller part (about 25 %, the non-history sections take about 250 ms
over the definition against about 700 for history) and needs not_found, matched and the
per-section limit merged in Go. That is a larger change than one PR of this size; the
better one is a path-keyed `changes` read that does not scan the whole chain.

## Not done

`self::` and `super::` call paths, relative 2018 `use` in call resolution, a crate whose
folder is not named like it, a crate without `src/`. The crawl times are from different
runs and caches; they do not compare the two builds.

## A cached answer outlived a parse (2026-12-03)

### Asked

After the Rust callers fix, the gateway still answered no caller for `explain_symbol
consume_budget` on tokio.

### Found

The answer was the cached one from before the re-parse: `cached: true`, 0 ms. A built-in's
cache key has the full commit id but nothing that moves when a parse or a read model
rewrites that commit's rows. 17 lake built-ins were affected, `explain_symbol`,
`explain_change`, `impact`, `relevant_tests` and `symbol_history` among them.

### Decided and built

ADR 0052: every lake built-in's Version is the lake snapshot, joined with what else it reads.
Set once in `Server.lake`.

### Proof

Test `TestAnswerVersionMovesWithTheLake` crawls a fixture without parsing, asks
`explain_symbol Open` (no definition), parses, and checks the definition is answered and
every Pure built-in's Version moved. Old code: 17 failures. Now: passes in 1.5 s. The
source and function tests that touch the built-ins pass in 17 s.

### Not done

`ahto sync` skips the parse when the refs did not move, so a parser version bump still
needs one `ahto parse`.

## Rust exported_api counted pub(crate) (2026-12-03)

### Asked

Why ahto alone cost more than files and git on some public lookup questions of the
2026-12-03 run.

### Found

On tokio "the public methods of `Notify`", ahto alone never called `exported_api`: it read
`notify.rs` over 800-line ranges, 16,000 to 19,000 input tokens a run. `exported_api`
answered 8 rows where the answer is 7: `pub(crate) fn lock_waiter_list` was counted as
exported, because the parser took any visibility modifier for `pub`. golang/go's
`strings.Builder` answered right (9 rows, 143 ms).

### Decided and built

ADR 0055: only plain `pub` exports a Rust, Cairo or Noir item. `TreeSitterVersion` 5.

### Proof

- Test `TestRustExportsOnlyPlainPub`: a struct, an impl, constants and fields with every
  visibility. On main the 7 `pub(...)` items come out exported; now it passes. `go
  test ./src/parse` passes in 8.3 s.
- `ahto parse --repo tokio-rs/tokio`: 16,788 blobs in 11.6 s. Then `exported_api`
  container `Notify`, path `tokio/src/sync`: 7 rows (`new`, `const_new`, `notified`,
  `notified_owned`, `notify_one`, `notify_last`, `notify_waiters`), 328 ms. Before: 8.

## Not done

Whether the model now trusts `exported_api` shows in the next bench run on tokio.

## A file read with a commit and no repository (2026-12-03)

### Asked

On the History bench, `source_get_file` for `src/strings/builder.go` on golang/go, with a
commit id and no repository, answered `not_found`. The model then asked again with the
repository named.

### Found

The tree step found the file through `repoAt` (the one repository holding the commit). The
ranged text step then read the blob through `s.blob`, which looks the repository up by the
request's name. The name was empty, and with more than one repository in the lake the
answer was `NotFound` ("the lake has 2 repositories").

### Decided and built

ADR 0056: `GetFile` names the repository the commit picked (`Server.repoOf`) before any
read, so every step reads the same one.

### Proof

Test `TestGetFileRangeRepoFromCommit` builds a lake of two repositories and reads lines 1 to
4 of a file with a commit (full and 8-character) and no repository. On main it fails with
"the lake has 2 repositories"; with the fix it answers the lines and `total_lines` 10 (3.7 s).
With neither a repository nor a commit it still answers `NotFound`. The get_file, raw,
search index, manifest, deps, agent tools and syntax tests in `./src/source` pass in
77.6 s.

### Not done

A path with neither a repository nor a commit (the tokio lookup task asked one) is not
resolved by the path.

## A ranged file read without owners and co-changes (2026-12-03)

### Asked

Why ahto alone cost more than files and git on public lookup questions, when it read code
with `source_get_file` and a line range.

### Found

Every ranged read answered the file's owners and co-changes. On the local gateway,
golang/go `src/strings/builder.go` lines 20 to 40 answered 3,992 bytes in 0.505 s: `owners`
1,396 bytes, `co_changes` 493, the text 954, the entry 406. Finding owners walks the commits
that touched the path, once per file, on the first read.

### Decided and built

ADR 0057: a read with `start_line` or `end_line` answers no owners and no co-changes and
skips the walk. A whole-file read is unchanged.

### Proof

- `BenchmarkGetFileRangeFirst` (new, in `src/source/getfile_bench_test.go`): lines 1 to 10
  of a file no call has read, on the bench repository of 100 files and 1,500 commits,
  `-benchtime 99x -count 3`:

| | main | this change |
|---|---|---|
| ns per first ranged read | 13,505,152 / 12,971,708 / 12,738,149 | 8,487,908 / 10,981,876 / 8,580,543 |
| median | 12.97 ms | 8.58 ms |

- `TestGetFileRangeSkipsOwners`: a ranged read answers text, entry and raw URL with no
  owners, and its trace spends no time on owners or co-changes; a whole read has owners.
  `TestGetFileRangesShareOneAnswer` checks the ranged and whole answers are cached apart.
- `go test ./src/source -run 'GetFile|File|Raw|Manifest|Deps|AgentTools|Syntax'` (61.3 s),
  `./src/query/...` (45.7 s) and `./src/protocol/...` pass.

### Not done

The live bytes and seconds of the same golang/go read are measured again once the gateway
runs the merged build. Expected: about 2,100 bytes, from 3,992.

## Unchanged scheduled syncs publish no manifest (2026-12-03)

### Asked

A local gateway built from main spent several cores while nothing was asked of it.

### Found

- Over 3 minutes on a laptop, the gateway used 104.9 s of CPU (58% of a core on average,
  peaks above 400%) and served 11 new lake manifests. Its log held about 6,500 "serving a
  new manifest" lines.
- Every one of those manifests came from a scheduled sync that ended `status=unchanged`: the
  crawl still wrote a `crawl_runs` row and published.
- A CPU profile of 120 s: 84% of samples in DuckDB, `Server.warm` 4.1 s and
  `SearchIndexStamp` 3.3 s. Each manifest opens a new engine and warms all ten
  repositories again.

### Decided and built

ADR 0058: a scheduled sync that finds nothing new aborts its run (`crawl.Options.SkipUnchanged`)
and publishes nothing. The syncer keeps the time it checked, `Next` counts from it, and the
repository answer shows it as the last sync. Manual and push syncs still record their run.

### Proof

| Gateway, 180 s idle after warm-up | main `5e2c607a` | this change |
|---|---|---|
| CPU | 104.9 s (58%) | 18.6 s (10%) |
| New manifests | 11 | 1 (a sync that published new commits) |
| Scheduled syncs that found nothing | about 11 | 11, none published |
| RSS | 5.4 GB | 3.4 GB (just restarted) |

`TestJobs` now checks that an unchanged scheduled sync answers an empty run id, leaves the
manifest sequence as it was, sets `Checked`, and that the next one is due an hour after it.
Without `SkipUnchanged` it fails ("scheduled sync with nothing new" with a run id). The
crawl and syncer packages pass in 19.3 s and 17.2 s, and the sync and repository tests in
`./src/source` in 13.8 s.

### Not done

- A gateway still reloads fully for a manifest that changes only `crawl_runs` (a manual sync
  with nothing new). A lighter reload for it is open.
- The gateway's resident memory (3.4 to 5.4 GB) is not studied here.

## The MCP lists core tools by default (2026-12-03)

### Asked

A bare `/mcp` listed 114 tools. Should a session see far fewer by default, with the rest
still reachable?

### Found

- On a local gateway built from main `67635030` with every backend loaded:

| Request | Tools | `tools/list` bytes | Instructions bytes |
|---|---|---|---|
| bare `/mcp` (brief) | 114 | 60,411 | 4,646 |
| `?tools=full` | 113 | 256,463 | |
| `?tools=core` | 9 | 5,687 | 232 |

- Published guidance (read 2026-12-03): Anthropic's tool search guide
  (https://docs.claude.com/en/docs/agents-and-tools/tool-use/tool-search-tool) loads tools
  on demand rather than all up front; GitHub reported better Copilot results (2 to 5
  points) and about 400 ms less latency after cutting its default set from 40 tools to 13;
  VS Code caps a chat session at 128 tools; selection accuracy is reported to drop past 30
  to 50 tools.
- On `?tools=core`, a tool outside the list answered "unknown tool", so a small list also
  cut what a session could reach.

### Decided and built

ADR 0059: a bare `/mcp` and stdio list the 9 core tools and `describe_tools`
(`protocol.mcp.default_tools: core`, the default). `describe_tools` with no names answers
every tool's name. Every tool that `allow` and `deny` keep is callable by name from any
list. `?tools=all` or `default_tools: all` lists every tool, as before.

### Proof

History bench, arm `ahto_only`, one seed, `claude-sonnet-5-5`, 11 tasks (lookup, ownership,
blast radius, regression, security fix and hot spot, on golang/go and tokio), the same
gateway, core list against every tool (`?tools=brief`, the same list as `?tools=all`):

| | core (9 tools) | all (114 tools) |
|---|---|---|
| Pass | 11/11 | 11/11 |
| Cost | $0.222 | $0.478 |
| Mean cost per run | $0.020 | $0.043 |
| Median seconds | 6.7 | 5.3 |
| Total seconds | 74 | 81 |
| Tool calls | 17 | 18 |
| Input and cached tokens | 167,693 | 522,132 |

- With every tool, `blast_radius-tokio-01` took 25.3 s and 8 calls (`source_get_schema`
  twice, `source_list_repositories`, `source_run_query` five times); on core it took 6.3 s
  and one call.
- On core, `lookup-go-01` took 4 calls (8.2 s); with every tool, one `function_call` (5.1 s).
  The lookups are where the core list costs a few calls.
- The security tasks passed on core through `source_run_query`, without the `security_*`
  tools.
- `TestMCPCoreDefault` and `TestMCPBrief` pass; `go test ./src/protocol/...` (2.5 s) and
  `./src/bench/history/...` (10.0 s) pass.

### Not done

- One seed and 11 tasks; more seeds and the `files_git_ahto` arm on the core default.
- The bench ran main's `?tools=core`, which has no `describe_tools`; the core default adds
  it.
- Tiers between core and all, and folding the duplicate tools (gap 9).

## A file read with a path and no repository (2026-12-03)

### Asked

Why the ahto-only arm answered 97.9% of tries right and took 8.5 s a task, against 6.7 s
for files and git, on a gateway that was not built from the newest main.

### Found

- The bench gateway ran a binary older than #603 and #607, so its file reads still carried
  owners and co-changes and a read with a commit and no repository failed.
- On main `bb91cd76`, `source_get_file` with a path and neither a repository nor a commit
  still answered `not_found` ("the lake has 10 repositories; name one with repo"), the gap
  this study left open above. A third of the model's reads left the repository out.

### Decided and built

ADR 0056, amendment: `Server.repoOf` resolves the path through `Engine.HoldersOfPath` when
the request has no repository and no commit (or `HEAD`). One holder: the read takes it.
Several: `InvalidArgument` naming them. None: `NotFound` as before. The answer is kept per
path for the life of the state.

### Proof

Median of 5 calls to a local gateway on a lake of ten repositories (golang/go, tokio and
eight others), the first call included in the max:

| Read | Before | Lookup per repository | One query per part | With the cache (first call) |
|---|---|---|---|---|
| tokio `tokio/src/sync/notify.rs`, no repo | `not_found` | 211 ms | 176 ms | 0.8 ms (296 ms) |
| golang/go `src/strings/builder.go`, no repo | `not_found` | 221 ms | 116 ms | 0.8 ms (333 ms) |
| `README.md`, in 10 repositories | `not_found` | 122 ms (`invalid_argument`) | 62 ms | 0.3 ms (51 ms) |
| a missing path | `not_found` | 132 ms | 31 ms | 0.4 ms (22 ms) |
| tokio, repo named | not timed | 1.6 ms | 3.0 ms | 0.5 ms |

The first call with the cache ran on a fresh state, so it includes the file's own first
read. `TestGetFileRangeRepoFromCommit` reads a file with no repository and no commit, and
with `HEAD`, in a lake of two repositories; a path both hold answers `InvalidArgument` with
"2 repositories", a missing one `NotFound`.

### Public rerun with path reads (2026-12-03, golang/go and tokio, 16 questions x 3 seeds x 3 arms, sonnet)

The same 16 questions as "Public rerun on main" above, on a gateway built from main
`bb91cd76` (which has #603, #607 and #637) plus this branch; `ahto bench history run -only
lookup`, three seeds, four in parallel. The runs were recorded over 3 min 49 s; model spend
3.06 USD.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Refused |
|---|---|---|---|---|---|---|---|
| files and git | 48 | 48/48 | 5.85 (1.34) | 5.43 | 2.19 | 0.0214 | 0 |
| files, git and ahto | 48 | 48/48 | 5.87 (1.32) | 5.87 | 2.15 | 0.0238 | 6 |
| ahto alone | 48 | 48/48 | 7.21 (2.17) | 6.87 | 2.54 | 0.0186 | 6 |

| Kind | ahto alone (s, turns) | files, git and ahto (s, turns) | files and git (s, turns) |
|---|---|---|---|
| call sites | 8.6, 2.0 | 7.5, 2.0 | 6.4, 2.0 |
| definition | 5.7, 2.2 | 4.5, 2.0 | 5.2, 2.0 |
| dir author | 6.9, 2.3 | 6.9, 2.0 | 5.2, 2.0 |
| first added | 6.3, 2.0 | 6.7, 3.0 | 6.9, 2.3 |
| methods | 8.2, 3.7 | 5.0, 2.0 | 6.1, 2.2 |
| package size | 9.8, 3.8 | 5.0, 2.0 | 5.3, 2.0 |
| recent hot | 6.7, 2.3 | 6.0, 2.2 | 6.7, 3.0 |
| requires | 5.4, 2.0 | 5.4, 2.0 | 5.1, 2.0 |

- Every arm answers all 48, against 47, 48 and 47 in the run on `5e2c607a`.
- ahto alone is 13% cheaper a run than files and git (0.0186 against 0.0214 USD) and
  1.36 s slower in the mean, down from 1.73 s; its mean went from 8.46 s to 7.21 s and its
  turns from 2.81 to 2.54. It makes 1.54 tool calls a run, against 1.19 for files and git.
- Files and git, whose tools did not change, also ran faster than on `5e2c607a` (5.85 s
  against 6.73 s): part of every arm's gain is the model service's speed on the day.
- Refused calls went from 19 to 12, and none is a file read:
  - 6 `source_list_history` with a path and no repository (files, git and ahto);
  - 3 `commits_of(repo, '<commit id>')` (ahto alone);
  - 1 `exported_api` and 1 `source_find_files` with no repository (ahto alone);
  - 1 query with an ambiguous column after a join (ahto alone).
- ahto alone is still slowest at `package size` (9.8 s, 3.8 turns) and `methods` (8.2 s,
  3.7 turns), where it writes SQL or lists the folder instead of calling
  `language_breakdown` with `args.path` or `explain_symbol`.

### The first read on a fresh process (#644, 2026-12-03)

Asked: bring the first read with a path and no repository well under the ~300 ms above.

Found: `TestFirstReadLake` (in `src/source`, runs only with `AHTO_FIRSTREAD_LAKE` and
`AHTO_FIRSTREAD_PATHS` set; it opens the lake for reading and never syncs) times the read on a
new gateway process against a real lake of ten repositories, one process per path, with
perf spans. A new process is colder than the gateway timing above, which made a new state in
a process that had already read. Most of the time was the heads, not the walk: `Repo.Head`
and `commitTree` ran about four queries a repository (snapshot, ref, peel, commit), 10 to 25
ms each, one repository after another, so about 40 queries for ten repositories.

| Read, new process | First call before | Heads before | First call after | Heads after | Walk after | Warm after | Repo named, new process |
|---|---|---|---|---|---|---|---|
| tokio `tokio/src/sync/notify.rs` | 898 ms | 612 ms | 363 ms | 61 ms | 129 ms (4 parts) | 1.6 ms | 296 ms |
| golang/go `src/strings/builder.go` | 1116 ms | 807 ms | 448 ms | 71 ms | 115 ms (3 parts) | 0.4 ms | 373 ms |
| `README.md`, in 10 repositories | 814 ms | 756 ms | 151 ms | 84 ms | 67 ms (1 part) | 0.01 ms | 245 ms |
| a missing path | 1541 ms | 1512 ms | 153 ms | 112 ms | 41 ms (1 part) | 0.01 ms | - |

One run per path on the same lake and machine, before and after the change, same day.

Decided and built:

- `Engine.ResolveHeads` resolves the default branch, head commit and root tree of every cold
  repository in two queries (snapshots joined to refs, then commits joined to
  `repo_commits`) and fills the same caches `Head` fills. A repository it cannot resolve that
  way (a detached head, a missing ref, a commit not in the lake) is left to `Head`.
  `HoldersOfPath` and search's per-repository heads call it first, and the gateway's
  background warm-up calls it on every new state, so a request usually finds the heads
  already resolved.
- A new manifest keeps what did not change. Snapshot ids are content addressed: a sync that
  finds nothing new keeps them. `Repo.KeepFrom` hands the heads and trees caches of the old
  state's repository to the new one when the repository and snapshot are the same. The
  answer of which repositories hold a path moved from the state to the gateway's kept cache,
  keyed by every repository's snapshot and the path, so it survives a reload that moves no
  head.
- Not taken: a long-lived `git cat-file` process per repository. The lake already has the
  trees; the cost was the number of round trips, not the reading.

Proof: `TestGetFileRangeRepoFromCommit` checks that `ResolveHeads` gives the same commit,
tree and branch as `Head` for every repository and that no per-repository head query runs
after it; and that after a crawl that finds nothing new, the new state has the same
snapshots and runs no head or holders query for a path read before. Both checks fail when
the batch or the carry-over is removed. `go test -race ./src/source/... ./src/query/...`
passes.

Left: the file's own first read is now the larger part (245 to 373 ms with the repository
named on a new process), then the walk (one query per part of the path, 41 to 129 ms).

### Schema-grouped reads and a warmed chain (#644, 2026-12-03)

Asked: the first read with a path and no repository was still about 300 ms; bring it well
under that.

Found: with perf spans on `Repo.stats` (`stats.chain`, `stats.sql`), one first read of
tokio `notify.rs` on a fresh state of the same local lake split into heads 40 to 50 ms, walk
70 to 100 ms, `entries.tree` about 20 ms and `entries.stats` 86 to 127 ms. Of the last,
41 to 77 ms built the commit graph and the default branch's first-parent chain
(`Repo.chain`) and 15 to 31 ms was the `path_changes` query. Every table view also read
its files with `read_parquet(..., union_by_name = true)`, which reads every file's schema
on every bind.

Decided and built:

- `readParquetOf` reads each file's schema once from its parquet footer, kept for the
  process, and groups the files by schema: one schema is one plain `read_parquet`; several
  are one `read_parquet` per schema joined by `UNION ALL BY NAME`. A footer that cannot be
  read falls back to `union_by_name` over every file. The table views are made on first use.
- The gateway's background warm-up after a new state now resolves the heads
  (`ResolveHeads`) and builds every repository's commit graph and default branch chain
  (`Repo.WarmChain`) before it fills `head_reach`. It stops when the state is replaced.
  The chains took 0.2 to 0.6 s for the ten repositories, `head_reach` 0.9 to 1.5 s.

Proof: `TestFirstReadLake` with `AHTO_FIRSTREAD_WARM=1` waits for the warm-up, as a gateway
up for a few seconds has; three runs on the same lake and machine, same day. Before is
origin/main at 16aac06 on the same lake.

| Read, fresh state | Before | Grouped reads | Grouped reads, warmed | Heads, warmed | Walk, warmed |
|---|---|---|---|---|---|
| tokio `tokio/src/sync/notify.rs` | 389 ms | 302 to 333 ms | 200 to 276 ms | 0.01 ms | 73 to 98 ms (4 parts) |
| golang/go `src/strings/builder.go` | 388 ms | 307 to 324 ms | 148 to 166 ms | 0.01 ms | 57 to 63 ms (3 parts) |
| `README.md`, in 10 repositories | 113 ms | 106 ms | 42 to 49 ms | 0.01 ms | 42 to 49 ms (1 part) |
| a missing path | 96 ms | 75 ms | 15 to 27 ms | 0.01 ms | 15 to 25 ms (1 part) |

`stats.chain` is 0 ms after the warm-up; `stats.sql` stays 15 to 27 ms.
`TestReadParquetOfGroupsBySchema` checks one schema, mixed schemas (rows, NULL columns),
`filename` and `file_row_number`, and the fallback. `go test ./src/query/... ./src/lake/...
./src/adapters/parquet/... ./src/source/...` passes.

Left: the walk is now the largest part, one `tree_entries` query per part of the path at
15 to 25 ms each, then `entries.tree` (about 18 ms) and `path_changes` (15 to 27 ms).

Two other walks for the path parts were tried on the same ten-repository lake (2026-12-03) and
dropped: one recursive CTE over `tree_entries` for all parts made DuckDB scan the whole table
(9.7 GB resident, over 8 CPU minutes, killed), and one query with a chained join per part took
290 ms for a three-part path against 160 ms for one query per part. The per-part walk stays.

### A head file index (#644, 2026-12-03)

Asked: after the schema-grouped reads and the warmed chain, bring the first read with a
path and no repository under 100 ms.

Found: after the warm-up, the walk was the largest part: `HoldersOfPath` ran one
`tree_entries` query per part of the path in every repository (15 to 25 ms each, 57 to
98 ms for a path of 3 or 4 parts), and `FileTimed` then looked up the same entry again
(`file.lookup`, `entries.tree`, about 18 ms). The head trees do not change between syncs,
and `tree_files` already holds every path under a root tree.

Decided and built:

- `Engine.IndexHeads` reads, in one `tree_files` query, every path that is not a tree under
  the default branch head's root tree of each repository, with its kind, mode and object
  id, and keeps them on the repository with every directory that holds one. Repositories
  that share a head tree share one index. The head tree comes from the head commit through
  `commitTree`, since `Repo.Head` may have kept only the commit.
- The gateway's background warm-up builds it right after `ResolveHeads`; an error is
  logged and leaves the walk in place. `KeepFrom` carries it to the next state when the
  repository and its snapshot are the same.
- `HoldersOfPath` answers an indexed repository from the index with no query; a repository
  whose head moved or that has no index still walks.
- `FileTimed` takes the entry of a file at the indexed head from the index and runs only
  the stats; anything else (another commit, a path the index lacks) falls back to the walk.

Proof: `TestFirstReadLake` with `AHTO_FIRSTREAD_WARM=1`, three runs on the same lake and
machine, same day. Before is the warmed column of the section above.

| Read, fresh state | Before, warmed | Head index, warmed | Walk | Same process, first read | Named, fresh |
|---|---|---|---|---|---|
| tokio `tokio/src/sync/notify.rs` | 200 to 276 ms | 42 to 43 ms | 0 parts | 40 to 49 ms | 43 to 49 ms |
| golang/go `src/strings/builder.go` | 148 to 166 ms | 37 to 42 ms | 0 parts | 32 to 41 ms | 38 to 63 ms |
| `README.md`, in 10 repositories | 42 to 49 ms | 0.04 to 0.06 ms | 0 parts | 0.04 to 0.05 ms | 35 to 41 ms |
| a missing path | 15 to 27 ms | 0.05 to 0.06 ms | 0 parts | 0.02 ms | - |

The warm-up waited 1.4 to 2.6 s per fresh state, as before. `README.md` answers the
ambiguous-path error and the missing path the not-found error, both from the index.
`TestGetFileRangeRepoFromCommit` checks the holders from the index (a directory, a file,
a missing path, a path under a file), that a read at an indexed head runs no
`holders.part`, `file.lookup` or `entries.tree`, and that its answer equals the walked one.
`TestHoldersOfPathMatchesLookup` (#650) runs its paths twice, walked and then from the index,
and both answers equal `Lookup` at the head. `go test ./src/query/... ./src/source/...` and
`golangci-lint` pass.

Left: what remains of a file read is `entries.stats` (`path_changes`, 14 to 31 ms) and the
blob read.

### The head index off the warm-up wait (2026-12-03)

Asked: the merge of the head index (#652) slowed the warm-up wait and the first reads
that race it, and the fix must keep the warm-read gains. This supersedes the line above
that says the warm-up "builds it right after `ResolveHeads`".

Found, on an APFS clone of the 10-repository lake, medians of 5, main before the merge
against main after it:

| Measure | Before #652 | After #652 |
|---|---|---|
| Warm-up wait | 1502 ms | 1691 ms |
| Sync test, initial warm-up | 106 ms | 185 ms |
| Cold first read racing the warm-up, `README.md` | 152 ms | 219 ms |
| The same, `src/strings/builder.go` | 435 ms | 508 ms |

Two changes of #652 sit in the serial part of the warm-up. `IndexHeads` ran right after
`ResolveHeads`, and `WarmChain` read the `.mailmap` and the author key of each repository,
one repository after the other. Moving only `IndexHeads` did not bring the wait back; the
author key was the larger part.

Decided and built:

- `WarmChain` builds the commit graph and the chain again and nothing else.
- `Repo.WarmAuthors` reads the `.mailmap` and the author key. The gateway runs it for every
  repository in parallel, with `IndexHeads`, in one background step that starts when the
  chain warm-up is done (`Server.indexHeads`). It holds a user of the state and stops when
  the state is replaced.
- A read never waits for either. Until the index exists a read takes `ResolveHeads` and the
  batched walk of `HoldersOfPath`, the path from before #652. `KeepFrom` still carries the
  index and the author key to the next state.

Proof: `TestGetFileBeforeAndAfterHeadIndex` reads a path before and after the index exists
and requires equal answers, with `file.lookup` spans only before.
`BenchmarkGetFileColdRace` times a read that races the warm-up of a new gateway state.

Cost of the choice: a read in the first moments after the warm-up wait takes the walk, as
before #652, until the background step is done (about 35 ms for the index on this lake).

#### Round two (2026-12-03): what was left on the warm-up path

Asked: the wait was still 124 to 212 ms over before #652, and the cold read of
`src/strings/builder.go` was unproven. Diffed `warmHeads`, `WarmChain`, `ResolveHeads` and
the server start between before #652 (975f2b1f) and round one (0a6da305): the serial path
is now the same queries in the same order. What #652 added is only `IndexHeads` and the
author key, both now after the wait. What stays: the background step (the index and the
authors) still runs right after the warm-up and shares the CPU with the first reads for
about 60 to 90 ms; that is the price of the faster reads that follow.

Measured on an APFS clone of the lake, 6 runs of each build alternated in one set, the
warm-up wait over 48 samples per build (set 2 repeats it with the final harness):

| Measure (median, min to max) | Before #652 | Main | Branch |
|---|---|---|---|
| Warm-up wait, set 1 | 1068 ms | 1255 ms | 1074 ms |
| Warm-up wait, set 2 | 1067 ms (996 to 1234) | 1246 ms (1158 to 1427) | 1079 ms (1002 to 1198) |
| Cold, `README.md`, first read | 97 ms (93 to 100) | 125 ms (101 to 148) | 96 ms (91 to 101) |
| Cold, `src/strings/builder.go` | 355 ms (294 to 406) | 445 ms (297 to 498) | 354 ms (282 to 521) |
| Cold, `tokio/src/sync/notify.rs` | 411 ms (381 to 470) | 389 ms (356 to 412) | 457 ms (386 to 517) |
| Named repository, `builder.go`, fresh | 283 ms | 386 ms | 294 ms |
| Named repository, `notify.rs`, fresh | 269 ms | 398 ms | 348 ms |
| After the wait and the index, `README.md` | 50 ms | 0.03 ms | 0.03 ms |
| After the wait and the index, `builder.go` | 181 ms | 30 ms | 29 ms |

The wait is within noise of before #652 (+12 ms) and main is 180 ms over. The warm-read
gains of #652 are all kept. Still open: the cold `notify.rs` reads on the branch are 45 to
80 ms over before #652 (the ranges overlap); the cause was not found, the likely one is the
background step of an earlier state of the same test process.

`TestFirstReadLake` now waits for the index (`state.indexed`, closed when the background
step is done) and logs it: the index is ready 57 to 91 ms after the wait. DuckDB spilled
nothing on this lake (the spill directory stayed empty); there is no setting for a 4 GB cap
(`openViews` sets only the memory limit), so the cap was not applied.

### Not done

- `ListHistory` and `GetBlame` with a path and no repository: 6 of the 12 refused calls
  above.
- `commits_of` with a commit id, and `exported_api` and `source_find_files` with no
  repository.
- The first read of a file after the warm-up: 37 to 43 ms, most of it the `path_changes`
  query behind the file's stats (#644).

## The lines of a file that match (2026-12-05)

### Asked

Why ahto alone was the slowest and dearest arm on `lookup-tokio-04` (how many `pub fn` the
type `Notify` declares in its inherent impls; the truth is 7).

### Found

In every ahto-alone run on main `d68bd941` the model read `tokio/src/sync/notify.rs` whole
with `source_get_file` (1,413 lines, about 50 KB) and counted. The files arms answered with
one `grep -n`. The whole read is 15,000 to 21,000 input tokens a run.

### Decided and built

ADR 0057, amended 2026-12-05: `source_get_file` takes `match`, a regular expression; the text
holds only the matching lines, numbered as `grep -n` prints them, and the answer has no owners
or co-changes, like a ranged read. The core MCP description names it.

### Proof

- On a laptop gateway built from the change, `source_get_file` on `notify.rs` with
  `match: "^\\s*pub fn"` answers 8 numbered lines (six on `Notify`, and `enable` on
  `Notified` and `OwnedNotified`), with `total_lines` 1,413 and no owners. With
  `match: "^impl|^\\s*pub (const )?fn"` it answers 25 lines, the `impl` headers among them, from
  which the 7 `pub fn` of `impl Notify` (lines 480 to 740, `const_new` included) can be read.
- `TestFileText` (numbered lines, a range, `\r\n` endings, no match, the 2,000-line cap
  counting lines given) and `TestTreeHistoryMatchGit` (a match through `GetFile`, no owners, a
  broken pattern is `InvalidArgument`) pass; `go test ./src/source/... ./src/protocol/...
  ./src/light/...` passes. `TestMCPCoreList`: the core descriptions are 2,331 bytes of 2,345.
- History bench, `lookup-tokio-04` only, 5 seeds x 3 arms, sonnet, laptop gateway, main
  `d68bd941` against this change (0.38 USD model spend for this change's run):

| Build | Arm | Right | Mean s | Median s | USD a run |
|---|---|---|---|---|---|
| main | files and git | 5 of 5 | 7.93 | 7.74 | 0.0281 |
| main | files, git and ahto | 5 of 5 | 6.94 | 6.22 | 0.0267 |
| main | ahto alone | 5 of 5 | 7.76 | 7.64 | 0.0374 |
| match | files and git | 5 of 5 | 7.4 | 6.9 | 0.0278 |
| match | files, git and ahto | 5 of 5 | 6.8 | 6.6 | 0.0327 |
| match | ahto alone | 5 of 5 | 6.0 | 6.1 | 0.0149 |

- In all five ahto-alone runs the model called `source_get_file` once, with `match`. ahto alone
  goes from the dearest arm to the cheapest: 0.0149 USD a run against 0.0278 for files and git
  (46% less), and 2,321 input tokens a run against 5,190. The files, git and ahto arm used
  `grep` as before; its cost moved with the model's spread.

### Not done

- The 48-run public rerun on this build, to see what `match` does to the other questions.
- The demo gateway runs main until this merges and deploys.

## Not done

- Gap 2 (a diff or range tool), gap 5 (a byte cap on collected streams and one copy of
  each answer), gap 7 (a syntax outline), gap 8 ("when to use" lines in the proto
  comments) and gap 9 (folding the duplicate tools).
- Arm B's escape attempts: the tools cannot stop a model from trying `git clone`; the
  permission layer does. A server-side note in the MCP instructions ("everything is here,
  do not clone") is a cheap try for the next chunk.
- More than one run per task and arm: done on the History bench, three seeds (2026-12-01).
- The write-gate choice above, (a) or (b). Shorter `source_list_history` answers for the
  first commit: oldest first (2026-12-03).
- A nightly run of the lookup family. The bench needs a Claude login and a lake, which CI
  does not have; it runs by hand for now.

### Round four: where the head index step runs (2026-12-03)

The gate was no read slower than main. Cold `notify.rs` (about 616 against 475 ms) and the named
fresh `builder.go` (478 against 361 ms) stayed over main when a read races the warm-up. Variants,
6 alternating runs each against main f5cd0969 (cold notify.rs / cold builder.go, medians in ms):
index after WarmRust (the PR) 616 / 367; before WarmRust 673 / 318; before WarmHeads 712 / 474;
synchronous before WarmHeads 839 / 524; synchronous before WarmRust 711 / 382; authors serial or
off 627 to 685; no index step 750 against main 589 / 469. The no-index row shows the cause: on
main the index exists right after ResolveHeads, so a racing read finds it; here the read walks the
tree until the background step is done, about 100 ms, inside main's own spread (330 to 780 ms).
Moving the step back costs the warm-up wait 190 ms. `IndexHeads` is a single DuckDB query, so
the GOMAXPROCS/2 limit has nothing to cut. No variant beats main on all four rows; the PR keeps
the position that wins the wait and the cold builder.go, and #655 holds the rest.

### Round five: a read builds the head index itself (2026-12-03)

Round four found that a read racing the warm-up walks the tree because the index, built after
`WarmRust`, is not there yet, where on main it was built right after `ResolveHeads`. The fix
that was left open (#655): let the read that needs the index build it, and share one build.
`Server.buildHeadIndex` runs `ResolveHeads` and `IndexHeads` once per state behind a slot of
one (`state.headIdx`, `headIdxDone`). `holdersOfPath` and the file read call it before they
look; the background step after `WarmRust` calls the same function (a no-op when a read got
there first) and still builds the authors. A read that comes while the build is in flight
waits for it (bounded by its own context) instead of walking. The warm-up wait is unchanged:
it does not build the index.

Measured with `TestFirstReadLake` on an APFS clone of the 10-repository lake, 8 alternating runs
per build on a busy Mac (load 20 or more, so absolute numbers are higher than in round four;
only the alternating comparison counts). Medians in ms (min to max):

| Measure | Main f5cd0969 | #654 at 53b8507f | This round |
|---|---|---|---|
| Warm-up wait | 2348 (1975 to 3181) | 2250 (1902 to 4346) | 2218 (2040 to 4980) |
| Cold `README.md` | 147 (118 to 250) | 119 (107 to 146) | 88 (82 to 145) |
| Cold `builder.go` | 618 (400 to 925) | 441 (385 to 807) | 286 (267 to 380) |
| Cold `notify.rs` | 612 (457 to 2081) | 911 (756 to 1082) | 338 (246 to 605) |
| Named fresh `builder.go` | 549 (398 to 650) | 503 (338 to 747) | 352 (286 to 542) |
| Named fresh `notify.rs` | 931 (731 to 1767) | 850 (541 to 1563) | 615 (390 to 1486) |
| After the wait, `builder.go` | 114 | 87 | 86 |
| After the wait, `notify.rs` | 133 | 85 | 86 |

Every row is at or below main's median. MCP smoke (`source_get_file`: README, a range, a missing
path, a directory, a named repo, a path only) gave identical hashes on main and this build;
`source_list_repositories` differs between two runs of the same binary (its size changes), so it
is not a signal. `go test -race` on `src/query` and `src/source` pass; golangci-lint 0 issues.
`TestReadBuildsHeadIndex` checks a read before any warm-up builds the index and walks no tree.

### Public rerun on main 7b3757f4 (2026-12-04, golang/go and tokio, 16 questions x 3 seeds x 3 arms, sonnet)

The same 16 questions on a gateway built from main `7b3757f4`, which adds the core tool list
(#660), listening once the heads are loaded (#662) and the head index a read builds itself
(#652, #654) to the 2026-12-03 rerun above. `ahto bench history run -only lookup -seeds 3
-parallel 4 -max-usd 3.5`. The runs were recorded over 3 min 53 s; model spend 3.18 USD.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Refused |
|---|---|---|---|---|---|---|---|
| files and git | 48 | 48/48 | 6.18 (1.65) | 5.71 | 2.21 | 0.0229 | 0 |
| files, git and ahto | 48 | 48/48 | 6.22 (1.48) | 6.04 | 2.23 | 0.0254 | 6 |
| ahto alone | 48 | 47/48 | 7.14 (2.46) | 6.46 | 2.60 | 0.0179 | 6 |

| Kind | ahto alone (s, turns) | files, git and ahto (s, turns) | files and git (s, turns) |
|---|---|---|---|
| call sites | 8.9, 2.0 | 7.5, 2.0 | 7.2, 2.0 |
| definition | 7.9, 2.7 | 5.0, 2.0 | 4.7, 2.0 |
| dir author | 6.3, 2.2 | 6.7, 2.2 | 6.7, 2.3 |
| first added | 5.0, 2.0 | 7.2, 3.0 | 6.3, 2.3 |
| methods | 8.1, 3.8 | 6.7, 2.2 | 6.8, 2.3 |
| package size | 5.6, 3.0 | 4.9, 2.2 | 5.0, 2.0 |
| recent hot | 10.0, 3.2 | 6.4, 2.3 | 7.4, 2.7 |
| requires | 5.4, 2.0 | 5.3, 2.0 | 5.2, 2.0 |

- ahto alone is 22% cheaper a run than files and git (0.0179 against 0.0229 USD; it was
  13%) and 0.96 s slower in the mean (it was 1.36 s). Its mean moved from 7.21 s to 7.14 s
  and its median from 6.87 s to 6.46 s. Files and git, whose tools did not change, went from
  5.85 s to 6.18 s, so part of the narrower gap is the model service's speed on the day.
- Tool calls a run: 1.21 files and git, 1.23 files, git and ahto, 1.60 ahto alone (1.54 on
  2026-12-03). ahto alone called `source_run_query` 18 times, `source_get_file` 16,
  `source_search` 15, `source_list_history` 6, `source_get_file_summary` 6 and
  `function_call` 5, and now calls `explain_symbol` directly, which the core list names.
- `package size` is no longer ahto alone's slowest kind: 5.6 s and 3.0 turns, from 9.8 s and
  3.8 turns. Its slowest are now `recent hot` (10.0 s) and `call sites` (8.9 s).
- The one miss is ahto alone on `lookup-go-02`, seed 3 ("of the last 20 non-merge commits up
  to that commit, which file is changed by the most"). Git's answer is a three-way tie at 3
  commits (`src/cmd/go.mod`, `src/cmd/go.sum`, `src/cmd/vendor/modules.txt`), and the grader
  accepts each. The model took the last 20 non-merge commits of the head chain before a
  commit time instead of the ancestry of the asked commit, counted `src/go.mod` at 3 (git
  counts 2) and picked it from a four-way tie. Seeds 1 and 2 answered `src/cmd/go.mod`. It had
  no direct way to ask: `commits_of` takes only `'head'`.
- Refused calls stay at 12, and none is a file read:
  - 6 `source_list_history` with a path and no repository (files, git and ahto);
  - 3 `commits_of(repo, '<commit id>')` (ahto alone);
  - 1 `explain_symbol` and 1 `function_call` `exported_api` with no repository (ahto alone);
  - 1 query with an ambiguous column after a join (ahto alone).

Follow-ups:

- `commits_of` with a commit id, so "up to that commit" is one query; it would have answered
  the miss and the 3 refused calls. Done in the next section.
- Resolve the repository from the path for `source_list_history`, `explain_symbol` and
  `exported_api`, as `source_get_file` does since #644; 8 of the 12 refused calls. Done in
  the next section.

### Symbol answers that read only their own files (2026-12-04)

Branch `perf/ahto-alone-fewer-turns` on main `7796bded`. ADR 0061 records the main change.

What changed:

- `explain_symbol`, `impact`, `explain_change` and `similar_code` filter `comments`, `calls`
  and the callers' `symbols` by `blob_oid IN (SELECT blob_oid FROM <the matched symbols or
  uses>)`. DuckDB pushes that filter into the parquet scan; a join's filter does not reach
  it through the lake's views. The declaration line comes from an aggregate that is joined
  back, not from a correlated subquery. A CTE named more than once is materialized.
- Two query workers are started ahead of the next query.
- `commits_of` takes a rev (a commit id, a branch or `'head'`). Without `'head'` it walks no
  repository's head. The history tools find the repository from a path.
- The folder summary gives files and lines per language, so "how big is this package" takes
  one call.
- `explain_symbol` refuses an unknown section as an invalid argument.

Tool latency on a laptop with a lake of 10 repositories; G is golang/go and T is tokio.
"First" is the first call of each probe after a restart and about 75 s of warm-up. "Warm"
is the median of the next five calls, each with a different `limit`, so that the answer
cache does not answer them.

| Probe | main `7b3757f4` first (ms) | branch first (ms) | main warm (ms) | branch warm (ms) |
|---|---|---|---|---|
| explain_symbol ParseUint (G) | 6,152 | 1,012 | 2,702 | 861 |
| explain_symbol FormatComplex (G) | 3,306 | 809 | 2,892 | 798 |
| explain_symbol Builder.Grow (G) | 3,797 | 1,118 | 3,114 | 1,024 |
| explain_symbol consume_budget (T) | 6,560 | 955 | 2,617 | 914 |
| explain_symbol notify_waiters (T) | 2,761 | 866 | 3,059 | 844 |
| impact (G) | 558 | 655 | 647 | 638 |
| relevant_tests (G) | 664 | 558 | 718 | 541 |
| explain_change (G) | 833 | 565 | 878 | 571 |
| exported_api (G) | 369 | 290 | 339 | 289 |
| impact (T) | 692 | 775 | 731 | 695 |
| similar_code (T) | 954 | 829 | 974 | 784 |

The branch is faster than main on every probe when warm. explain_symbol is about 4.7 times
faster on its first call and 3.2 times faster warm (means over the five symbols). An earlier
version of the branch counted CTE names with one regular expression per CTE; it was 12 ms
slower than main on a warm explain_symbol, so the names are now counted with a plain word
scan.

Every probe answered the same rows. `impact` on tokio's `Semaphore.acquire` answered the same
104 rows as a set, but rows that tie on every sort key came in a different order.

The history bench ran on a gateway built from the branch with the same 16 questions:
`ahto bench history run -only lookup -seeds 3 -parallel 4 -max-usd 3.5`. That was 144 runs
and 3.20 USD of model spend.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Refused |
|---|---|---|---|---|---|---|---|
| files and git | 48 | 48/48 | 6.68 (1.67) | 6.16 | 2.23 | 0.0231 | 0 |
| files, git and ahto | 48 | 48/48 | 6.81 (2.13) | 6.29 | 2.19 | 0.0256 | 2 |
| ahto alone | 48 | 48/48 | 6.67 (1.65) | 6.23 | 2.35 | 0.0179 | 1 |

| Arm | Seconds mean, main -> branch | Median | Turns | Cost a run (USD) |
|---|---|---|---|---|
| files and git | 6.18 -> 6.68 | 5.71 -> 6.16 | 2.21 -> 2.23 | 0.0229 -> 0.0231 |
| files, git and ahto | 6.22 -> 6.81 | 6.04 -> 6.29 | 2.23 -> 2.19 | 0.0254 -> 0.0256 |
| ahto alone | 7.14 -> 6.67 | 6.46 -> 6.23 | 2.60 -> 2.35 | 0.0179 -> 0.0179 |

| Kind | ahto alone (s, turns) | files, git and ahto (s, turns) | files and git (s, turns) |
|---|---|---|---|
| call sites | 8.4, 2.0 | 7.9, 2.0 | 8.1, 2.0 |
| definition | 6.5, 2.8 | 5.4, 2.0 | 5.5, 2.0 |
| dir author | 7.1, 2.2 | 10.5, 2.5 | 7.3, 2.5 |
| first added | 6.1, 2.0 | 5.6, 2.0 | 7.5, 2.3 |
| methods | 8.3, 3.7 | 6.8, 2.2 | 7.1, 2.3 |
| package size | 5.1, 2.0 | 6.3, 2.3 | 5.2, 2.0 |
| recent hot | 6.2, 2.2 | 6.9, 2.5 | 7.3, 2.7 |
| requires | 5.7, 2.0 | 5.1, 2.0 | 5.4, 2.0 |

- ahto alone answered 48 of 48. It is level with files and git on time (6.67 s against 6.68 s
  in the mean; on main it was 0.96 s slower). It is 23% cheaper a run (0.0179 against
  0.0231 USD). Files and git, whose tools did not change, moved from 6.18 s to 6.68 s on the
  day, so part of the closed gap is the model service's speed.
- ahto alone fell from 2.60 to 2.35 turns and from 1.60 to 1.35 tool calls a run. Refused
  calls fell from 12 to 3.
- `package size` takes 2.0 turns (was 3.0) and `recent hot` 6.2 s and 2.2 turns (was 10.0 s
  and 3.2).
- `methods` is still ahto alone's slowest kind: 8.3 s and 3.7 turns. On `lookup-tokio-04`
  ("the methods of `Notify` in `tokio/src/sync`"), two seeds out of three took 5 and 6
  turns. Each time the model first read a line or two of the file, searched code for `pub
  fn`, and then read hundreds of lines. In one of those runs, one `exported_api` call with
  `container` answered the question, but only after the third turn.
- `definition` takes 2.8 turns. On `lookup-go-01` (`ParseDuration`), one seed called
  `explain_symbol` and finished in 2 turns. The others went through `source_search` first,
  whose symbol hits are at the head commit, not the asked one, and then read the file.

Follow-ups:

- `methods`: make `exported_api` with `container` easier to find for "the methods of X"
  questions, for example from the `source_get_file_summary` description or as a symbol
  search hit's next step. This is a tool description and listing change, so it should be
  measured on the same bench before it ships.
- `definition`: symbol hits from `source_search` at the asked commit, or with the
  declaration line, so the model does not need to read the file again.

### Public rerun on main 8cfdf05e (2026-12-04, golang/go and tokio, 16 questions x 3 seeds x 3 arms, sonnet)

The same 16 questions on a gateway built from main `8cfdf05e`, which adds symbol answers
that read only their own files, `commits_of` with a rev, the repository found from a path
for the history tools and the folder summary per language (#667, the section above) to the
`7b3757f4` rerun. `ahto bench history run -only lookup -seeds 3 -parallel 4 -max-usd 3.5`.
The runs were recorded over 3 min 46 s; model spend 3.01 USD.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Refused |
|---|---|---|---|---|---|---|---|
| files and git | 48 | 48/48 | 6.31 (1.77) | 5.97 | 2.23 | 0.0227 | 0 |
| files, git and ahto | 48 | 48/48 | 6.08 (1.67) | 5.65 | 2.10 | 0.0242 | 1 |
| ahto alone | 48 | 48/48 | 6.58 (1.33) | 6.42 | 2.21 | 0.0158 | 2 |

| Kind | ahto alone (s, turns) | files, git and ahto (s, turns) | files and git (s, turns) |
|---|---|---|---|
| call sites | 8.4, 2.0 | 7.5, 2.0 | 7.2, 2.0 |
| definition | 6.9, 2.7 | 5.0, 2.0 | 4.9, 2.0 |
| dir author | 7.2, 2.2 | 7.9, 2.2 | 6.2, 2.0 |
| first added | 5.9, 2.0 | 5.3, 2.0 | 8.0, 2.5 |
| methods | 6.9, 2.8 | 6.4, 2.0 | 6.9, 2.3 |
| package size | 5.2, 2.0 | 4.9, 2.2 | 5.7, 2.2 |
| recent hot | 5.8, 2.0 | 6.6, 2.5 | 6.7, 2.8 |
| requires | 6.3, 2.0 | 5.0, 2.0 | 5.1, 2.0 |

- Every arm answered all 48. ahto alone answered `lookup-go-02` on every seed; it missed one
  seed at `7b3757f4`.
- ahto alone is 30% cheaper a run than files and git (0.0158 against 0.0227 USD; it was
  22%) and 0.27 s slower in the mean (it was 0.96 s). Its mean moved from 7.14 s to 6.58 s,
  its sd from 2.46 s to 1.33 s and its turns from 2.60 to 2.21. Files and git, whose tools
  did not change, went from 6.18 s to 6.31 s.
- Files, git and ahto is the fastest arm in the mean (6.08 s) and the median (5.65 s).
- Tool calls a run: 1.23 files and git, 1.10 files, git and ahto, 1.21 ahto alone (1.60 at
  `7b3757f4`). ahto alone called `source_get_file` 14 times, `source_search` 13,
  `source_run_query` 13, `explain_symbol` 6, `source_list_history` 6 and
  `source_get_file_summary` 6.
- `recent hot` went from 10.0 s and 3.2 turns to 5.8 s and 2.0, and `package size` from 3.0
  turns to 2.0. ahto alone's slowest kinds are now `call sites` (8.4 s) and `definition` and
  `methods` (6.9 s, 2.7 and 2.8 turns).
- Refused calls went from 12 to 3, and each is a call with no repository whose target names
  one:
  - 2 `explain_symbol` with a name and no repository or commit (ahto alone, `lookup-go-01`
    and `lookup-tokio-01`); a call with the commit and no repository was answered;
  - 1 `source_get_file_summary` for a folder with no repository (files, git and ahto).
- On `definition`, `source_search` with `kinds: ["symbol"]` gave the path and line at the
  asked commit, and the model still read the lines with `source_get_file` before answering.
  On `methods`, the model reads the whole file first, then searches.

Follow-ups:

- Find the repository for `explain_symbol` from the name when one repository has it, and
  for `source_get_file_summary` from a folder path, as `source_get_file` does from a file
  path; the 3 refused calls.
- `methods`: make `exported_api` with `container` the first call the model makes.

### A symbol name or a folder with no repository (2026-12-04)

Asked: the 3 refused calls of the `8cfdf05e` rerun, each a call with no repository whose
target names one: `explain_symbol` with only a name, and `source_get_file_summary` with a
folder path.

Found:

- The function calls found the repository from a path only (`FunctionPathRepo`), so a
  call with `args.name` and no repository answered "explain_symbol needs a repository".
- `GetFileSummary` did not call `repoOf` at all, so a folder path with no repository was
  refused in a lake of several repositories even when one repository held it.
- A first cut searched the symbol's plain name (`Close`) with the symbol kind. The search
  keeps 50 hits per repository, so in a repository with many `Close` methods the asked
  `Conn.Close` fell outside the 50 and the call was refused as not found.

Decided and built:

- `FunctionRepoOf` (was `FunctionPathRepo`) takes the path, the name and the commit. With
  a path, or with no name, it is `repoOf` as before. With a name, `repoOfSymbol`: a commit
  other than `HEAD` takes the repository that has the commit; a lake of one repository
  reads it; else the repositories whose head defines the name (`holdersOfName`).
- `holdersOfName` searches the qualified `container.name` when the name has a container
  (`Conn.Close`, `Conn::close`), and the plain name only when it has none, or when
  `pkg.Func` may be a directory and a function. The qualified words match only the asked
  type's methods, so the per-repository limit no longer drops them.
- `oneHolder` is the one rule for both lookups: one holder answers, several are refused
  with their names ("Close is defined in N repositories (...); name one with repo"), none
  keeps the call's own answer.
- `GetFileSummary` resolves its repository with `repoOf`, so a folder or a file path with
  no repository reads the one repository that holds it.

Proof:

- A regression test in `TestGetFileRangeRepoFromCommit` adds 60 `Close` methods and a
  `Pipe.Close` after them to one of two repositories: `explain_symbol` with `Pipe.Close`
  and no repository was refused before the qualified search and answers after it.
- `go test -tags=duckdb_arrow ./src/source ./src/function ./cli`: ok (127 s, 7 s, 108 s);
  `gofmt` and `go vet` are clean.
- On a local lake of several repositories, with no repository: `Conn.Close` answered in
  1.39 s (it was refused before the qualified search), `File.Close` 1.63 s, `Reader.Read`
  1.3 s, `interval_at` 0.91 s; a plain `Close` is refused in 0.06 s with the 5 repositories
  that define it.

Bench, the same 16 history questions x 3 seeds x 3 arms on a gateway built from this
branch before the qualified search (144 runs, 2.87 USD), against the `8cfdf05e` rerun:

| Arm | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Refused |
|---|---|---|---|---|---|---|
| files and git | 48/48 | 6.76 (2.14) | 6.56 | 2.17 | 0.0215 | 0 |
| files, git and ahto | 48/48 | 6.89 (2.12) | 6.42 | 2.17 | 0.0238 | 0 |
| ahto alone | 48/48 | 6.59 (1.16) | 6.79 | 2.15 | 0.0145 | 0 |

- Refused calls went from 3 to 0; every arm answered all 48.
- ahto alone is 33% cheaper a run than files and git (0.0145 against 0.0215 USD; it was
  30%), at 2.15 turns (was 2.21). Its mean time is level (6.58 s to 6.59 s) while files and
  git, whose tools did not change, went from 6.31 s to 6.76 s: the model service was slower
  on the day, so the times compare only within a run.
- ahto alone called `source_get_file` 15 times, `source_search` 13, `source_run_query` 12,
  `source_list_history` 6, `source_get_file_summary` 6 and `explain_symbol` 3; about 1.15
  calls a run.

Not done:

- `methods`: make `exported_api` with `container` the first call the model makes. Dropped
  after the rerun below.

### Public rerun on main f31e78d7 (2026-12-04, golang/go and tokio, 16 questions x 3 seeds x 3 arms, sonnet)

The same 16 questions on a gateway built from main `f31e78d7`, which adds the repository
found from a symbol name or a folder path (#687, the section above) to the `8cfdf05e`
rerun. `ahto bench history run -only lookup -seeds 3 -parallel 4 -max-usd 3.5`. The runs
were recorded over 4 min 3 s; model spend 2.89 USD.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Refused |
|---|---|---|---|---|---|---|---|
| files and git | 48 | 47/48 | 6.59 (1.61) | 6.10 | 2.10 | 0.0214 | 0 |
| files, git and ahto | 48 | 48/48 | 6.76 (2.08) | 6.36 | 2.12 | 0.0237 | 0 |
| ahto alone | 48 | 48/48 | 6.94 (2.30) | 6.34 | 2.25 | 0.0151 | 0 |

| Kind | ahto alone (s, turns) | files, git and ahto (s, turns) | files and git (s, turns) |
|---|---|---|---|
| call sites | 8.8, 2.0 | 7.7, 2.0 | 8.1, 2.0 |
| definition | 5.9, 2.0 | 5.2, 2.0 | 5.8, 2.0 |
| dir author | 6.6, 2.0 | 9.4, 2.2 | 6.9, 2.0 |
| first added | 6.7, 2.0 | 5.9, 2.0 | 7.2, 2.2 |
| methods | 9.9, 4.0 | 7.7, 2.3 | 6.5, 2.2 |
| package size | 5.5, 2.0 | 5.2, 2.0 | 5.8, 2.0 |
| recent hot | 6.7, 2.0 | 7.9, 2.5 | 7.3, 2.5 |
| requires | 5.5, 2.0 | 4.9, 2.0 | 5.2, 2.0 |

- Both ahto arms answered all 48; files and git missed `lookup-tokio-05` on one seed (it
  answered a commit id). No call was refused in any arm.
- ahto alone is 29% cheaper a run than files and git (0.0151 against 0.0214 USD).
- ahto alone is 0.35 s slower in the mean and 0.24 s in the median. One task makes most of
  the difference: `lookup-tokio-04` (the methods of `Notify`, answered right on every seed)
  took 13.0 s, 11.4 s and 16.2 s at 4, 3 and 6 calls. The model first read the file's
  opening lines with `source_get_file` and searched `pub fn`, and only then called
  `exported_api` with `container` and the path, which answered. Without that task ahto
  alone takes 6.50 s in the mean against 6.57 s for files and git.
- Every call in these runs named its repository, so the lookup from a name or a folder
  (#687) did not run here; it removed the refused calls of the `8cfdf05e` rerun, and none
  came back.
- `definition` went from 2.7 turns and 6.9 s (at `8cfdf05e`) to 2.0 turns and 5.9 s for ahto
  alone.
- Tool calls a run: 1.10 files and git, 1.12 files, git and ahto, 1.25 ahto alone. ahto
  alone called `source_get_file` 14 times, `source_run_query` 13, `source_search` 12,
  `explain_symbol` 7, `source_list_history` 6 and `source_get_file_summary` 6.

Decided: the `methods` follow-up is dropped.

- The core tool descriptions are at their byte budget (2341 of 2345), so a line steering
  `methods` questions to `exported_api` would push out another tool's guidance.
- The steering for `exported_api` with `container` is already in its description, and the
  model reaches it on two of three seeds.
- Counting a Rust type's methods through its trait impls would over-count (`Notify` would
  answer 8 against 7).
- The gain is about 0.8 s on one task out of 16.

### hot_files as a core tool (2026-12-04, golang/go and tokio, 16 questions x 3 seeds x 3 arms, sonnet)

In the `f31e78d7` rerun, ahto alone answered `recent hot` questions with long SQL in
`source_run_query` (13 calls) and called `function_call` twice. `function_call` can run
any function, so its annotations say it may write, and the model avoids it for reads. This
change lists `hot_files` in the core view as a tool of its own: read only, idempotent, not
destructive, forwarding to the `hot_files` function with `last`, `since`, `until`, `path`
and `limit`. The write gate lets it through as a builtin. The `source_run_query` note says
non-merge is `parent_count < 2` and points the most changed files to `hot_files`. The
`source_list_authors` note says it lists the authors of non-merge commits that change a
path, most first. The core descriptions stay within their byte budget (2345).

Same questions, seeds and command as the section above, on a gateway built from this
branch. The runs were recorded over 3 min 33 s; model spend 2.93 USD. The `f31e78d7`
numbers are in brackets.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Output tokens | Refused |
|---|---|---|---|---|---|---|---|---|
| files and git | 48 | 47/48 | 5.96 (1.46) [6.59] | 5.66 [6.10] | 2.15 [2.10] | 0.0214 [0.0214] | 325 [326] | 0 |
| files, git and ahto | 48 | 48/48 | 5.65 (1.36) [6.76] | 5.69 [6.36] | 2.19 [2.12] | 0.0234 [0.0237] | 320 [358] | 0 |
| ahto alone | 48 | 48/48 | 6.26 (1.90) [6.94] | 5.84 [6.34] | 2.10 [2.25] | 0.0163 [0.0151] | 373 [418] | 0 |

| Kind | ahto alone (s, turns) | files, git and ahto (s, turns) | files and git (s, turns) |
|---|---|---|---|
| call sites | 9.9, 2.0 | 7.1, 2.0 | 7.3, 2.0 |
| definition | 5.2, 2.2 | 4.6, 2.0 | 5.4, 2.0 |
| dir author | 4.9, 2.0 | 7.0, 2.8 | 6.4, 2.0 |
| first added | 6.1, 2.0 | 5.3, 2.0 | 7.3, 2.5 |
| methods | 7.2, 2.7 | 6.3, 2.3 | 5.8, 2.2 |
| package size | 5.4, 2.0 | 4.8, 2.0 | 5.4, 2.2 |
| recent hot | 5.7, 2.0 | 5.5, 2.3 | 5.8, 2.3 |
| requires | 5.6, 2.0 | 4.7, 2.0 | 4.4, 2.0 |

- The model service was faster on the day: files and git, which this change does not
  touch, went from 6.59 s to 5.96 s. Compare the gaps, not the seconds. ahto alone is
  0.30 s behind files and git in the mean (0.35 s before) and 0.18 s in the median (0.24 s
  before). files, git and ahto is now the fastest arm, 0.31 s ahead of files and git.
- ahto alone made no `function_call` (2 before) and 2 `source_run_query` calls (13
  before). It called `hot_files` 5 times, `source_list_authors` 6, `source_get_file` 13,
  `source_search` 10, `source_list_history` 6, `source_get_file_summary` 6 and
  `explain_symbol` 5; 1.10 calls a run (1.25 before).
- The steered questions got faster and cheaper for ahto alone:
  - `lookup-go-02` (recent hot): 6.71 s to 5.90 s, 367 to 311 output tokens, 0.0076 to
    0.0070 USD.
  - `lookup-tokio-02` (recent hot): 6.76 s to 5.49 s, 313 to 239 output tokens, 0.0070 to
    0.0063 USD; `hot_files` alone.
  - `lookup-go-03` (dir author): 6.59 s to 5.18 s, 425 to 237 output tokens, 0.0076 to
    0.0057 USD; `source_list_authors` alone.
  - `lookup-tokio-03` (dir author): 6.52 s to 4.63 s, 0.0074 to 0.0060 USD.
  - files, git and ahto on `lookup-go-02`: 9.21 s to 5.38 s.
- `lookup-tokio-04` (methods) went from 13.55 s to 7.79 s in the mean but cost more
  (0.0414 to 0.0568 USD); it is the same task as in the section above, and these questions
  did not change for it.
- ahto alone cost 0.0163 USD a run against 0.0151. The rise is in the `source_search`
  answers and their cache writes, not in the steered tasks: `lookup-go-07` (call sites)
  went from 8.21 s to 10.66 s, 0.0165 to 0.0245 USD and 662 to 782 output tokens. ahto
  alone is still 24% cheaper a run than files and git.

Decided:

- `hot_files` stays a core tool, read only, beside `explain_symbol`, `explain_change`,
  `impact` and `relevant_tests`. A ready-made read the model needs often belongs in the core
  view as its own tool, not behind `function_call`.

Not done:

- `call sites` is now the slowest kind for ahto alone (9.9 s). Its answers come from
  `source_search`; the next change looks at what those answers carry, to cut their
  output and cache cost.
- One run of 3 seeds; the model service's speed on the day moves every arm.

### A repository scope on the MCP URL (2026-12-04, golang/go and tokio, 16 questions x 3 seeds x 3 arms, sonnet)

In the `hot_files` run above, 54 of the 75 ahto calls named no repository: `explain_symbol`
with a name alone, `source_search` with text and a limit, `source_list_authors` with a
path (both ahto arms together). With no repository these read every repository in the
lake, so the answers are larger and can include the lake's own ahto repository, whose docs
and fixtures name this bench's answers.

Two steps were tried.

- Steering through the descriptions (run of 12, `lookup-go-07` and `lookup-tokio-07`):
  the core notes asked for `repo` on every call. The model still left it out, the
  descriptions grew past their byte budget, and the ahto arms got slower (ahto alone
  12.99 s, 0.0312 USD a run). Dropped.
- A scope on the URL, kept: `/mcp?repo=<id or name>` (with `tools=` as before). On
  `tools/call`, a middleware fills a missing or empty `repo` or `repository` argument with
  the scope, whichever the tool's input schema has. An argument the model gives wins. The
  middleware runs before the call log, so the log shows the filled repository. Each scope
  is its own cached view (`src/protocol/mcpviews.go`). The history bench gives the ahto
  arms a scoped URL for every question pinned to one repository; questions across
  repositories keep the unscoped URL.

Same questions, seeds and command as the sections above, on a gateway built from this
branch. Recorded over 5 min 56 s; model spend 2.84 USD. The `hot_files` run's numbers are
in brackets.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Output tokens | Input tokens (uncached) |
|---|---|---|---|---|---|---|---|---|
| files and git | 48 | 48/48 [47] | 10.54 (4.73) [5.96] | 9.46 [5.66] | 2.27 [2.15] | 0.0221 [0.0214] | 353 [325] | 4,109 [4,048] |
| files, git and ahto | 48 | 47/48 [48] | 9.54 (3.27) [5.65] | 8.96 [5.69] | 2.06 [2.19] | 0.0227 [0.0234] | 314 [320] | 4,264 [4,364] |
| ahto alone | 48 | 48/48 [48] | 9.76 (3.90) [6.26] | 8.33 [5.84] | 2.08 [2.10] | 0.0143 [0.0163] | 365 [373] | 2,276 [2,770] |

- The model service was much slower on the day: files and git, which this change does not
  touch, went from 5.96 s to 10.54 s. Compare the gaps. ahto alone is now 0.78 s ahead of
  files and git in the mean (0.30 s behind before) and 1.13 s ahead in the median (0.18 s
  behind before). It is ahead on 10 of 16 questions (7 before).
- ahto alone costs 0.0143 USD a run, 12% less than before and 35% less than files and git.
  Its uncached input fell 18% (2,770 to 2,276 tokens a run): the scoped answers are
  smaller.
- 35 of ahto alone's 52 calls named no repository; the scope filled them.
- The miss: files, git and ahto on `lookup-tokio-07`, seed 2, counted 15 where the
  expected answer differs; the other two seeds were right.
- The slowest ahto runs were `explain_symbol` calls: `lookup-go-01` took 24.3 s and
  `lookup-tokio-01` 19.8 s, in 2 turns each. The gateway log shows those calls at 12.6 and
  15.9 s on the server, while four agents ran at once. It is the first-call scan of the
  calls table by name (study 0042, "explain_symbol's first call"), about 1 s alone and far
  more when several run together. Without those two questions ahto alone is further ahead.

Decided:

- The MCP URL takes `repo=`; an agent set up for one repository gets one-repository
  answers without naming it on every call. An explicit argument still wins.
- Steering the model to name the repository through the descriptions is dropped: it did
  not change what the model sent, and it cost bytes in every tool list.

Not done:

- The first `explain_symbol` of a name scans the whole calls table (study 0042). An
  in-memory index of the heads' calls (callee, blob) is the next change.
- One run of 3 seeds, on a slow day for the model service.

### Public rerun on main 2a94668d (2026-12-05, golang/go and tokio, 16 questions x 3 seeds x 3 arms, sonnet)

The same 16 questions on a gateway built from main `2a94668d`. Since the repository scope
run above, main adds the single scan of a name's symbols in `explain_symbol` (#814, #821),
a warm-up that carries on past a repository whose head does not resolve (#817, #827), a
query worker kept warm between statements (#873), call arguments decoded once a call
(#895) and a fixed order for tied rows (#835, #836). `ahto bench history run -only lookup
-seeds 3 -parallel 4 -max-usd 3.5`. The runs were recorded over 3 min 53 s; model spend
2.93 USD. The repository scope run's numbers are in brackets.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Output tokens | Input tokens (uncached) |
|---|---|---|---|---|---|---|---|---|
| files and git | 48 | 48/48 [48] | 6.63 (1.71) [10.54] | 6.07 [9.46] | 2.21 [2.27] | 0.0219 [0.0221] | 340 [353] | 4,112 [4,109] |
| files, git and ahto | 48 | 48/48 [47] | 6.57 (1.48) [9.54] | 6.25 [8.96] | 2.15 [2.06] | 0.0241 [0.0227] | 362 [314] | 4,458 [4,264] |
| ahto alone | 48 | 47/48 [48] | 6.27 (1.19) [9.76] | 5.77 [8.33] | 2.08 [2.08] | 0.0151 [0.0143] | 370 [365] | 2,470 [2,276] |

| Kind | ahto alone (s, turns) | files, git and ahto (s, turns) | files and git (s, turns) |
|---|---|---|---|
| call sites | 8.2, 2.0 | 7.9, 2.0 | 8.5, 2.2 |
| definition | 6.1, 2.2 | 5.7, 2.0 | 5.8, 2.0 |
| dir author | 5.7, 2.0 | 7.1, 2.3 | 6.2, 2.2 |
| first added | 6.2, 2.0 | 5.8, 2.0 | 8.4, 2.5 |
| methods | 7.5, 2.5 | 6.9, 2.0 | 7.3, 2.3 |
| package size | 5.4, 2.0 | 5.3, 2.0 | 5.0, 2.0 |
| recent hot | 5.3, 2.0 | 8.3, 2.8 | 6.4, 2.5 |
| requires | 5.8, 2.0 | 5.7, 2.0 | 5.3, 2.0 |

- The model service was back to its usual speed: files and git took 6.63 s, against
  10.54 s on the slow day of the scope run and 6.59 s at `f31e78d7`.
- ahto alone is the fastest arm: 0.36 s ahead of files and git in the mean and 0.30 s in
  the median, with the smallest spread (sd 1.19 s against 1.71 s). Per question it is
  ahead on 6 of 16, by up to 2.6 s, and behind on the other 10 by at most 0.6 s.
- ahto alone costs 0.0151 USD a run, 31% less than files and git (0.0219). Its uncached
  input is 2,470 tokens a run against 4,112.
- The `explain_symbol` outliers of the scope run are gone. That run had `lookup-go-01` at
  24.3 s and `lookup-tokio-01` at 19.8 s; here ahto alone answered them in 5.1 to 7.2 s and
  4.8 to 6.9 s with one `explain_symbol` call each, and the slowest ahto alone run of the
  48 took 9.4 s.
- The miss: ahto alone on `lookup-tokio-07` (call sites of `consume_budget`), seed 3,
  answered 15 where the expected answer is 14. All three seeds got the same
  `source_search` answer; on seed 3 the model also counted a call written as a macro
  argument, and said so. The other two seeds and both other arms answered 14. No call was
  refused in any arm.
- Tool calls a run: 1.21 files and git, 1.15 files, git and ahto, 1.08 ahto alone. ahto
  alone called `source_get_file` 13 times, `source_search` 9, `hot_files` 6,
  `source_list_authors` 6, `source_list_history` 6, `source_get_file_summary` 6,
  `explain_symbol` 4 and `source_find_files` 2. 31 of its 52 ahto calls named no repository; the scope filled them.

ahto.dev showed this run until the rerun on main `d68bd941` below.

Not done:

- One run of 3 seeds. The questions where ahto alone is behind are behind by 0.6 s or
  less, inside the run-to-run spread of the model service.

### Code hits say when they are a comment (2026-12-05)

Found: `lookup-tokio-07` asks how many calls to `consume_budget` tokio's `.rs` files
make; the truth is 14. The ahto-only arm calls `source_search` with
`{"text":"consume_budget","kinds":["code"],"limit":100}` and gets 25 code hits at tokio
`d64421a1`. One is a doc comment, `tokio/src/task/coop/consume_budget.rs:19`
(`///         tokio::task::consume_budget().await`), and the hit said nothing about it. The
model counted it and answered 15 in about 1 of 3 runs.

Changed: `CodeHit` has `bool comment = 6`. `inComment` in `src/source/search.go` sets it
from the line and the file extension, not a parse: true when the first match starts after
the extension's line-comment marker (`//` for Rust, Go, C-family, Java, JS/TS, Swift,
Kotlin, PHP, Solidity; `#` for Python, Ruby, shell, YAML, TOML; `--` for SQL, Lua,
Haskell), or when the trimmed line of a C-like language starts with `/*`, `* `, a lone
`*` or `*/`. Rust `#[...]` is not a comment, and `*p = x` is a dereference, not a block
comment line. A marker inside a string literal before the match is misjudged as a
comment; that is accepted to keep it a one-line check. No comment detector or
extension-to-marker table existed (`src/parse/languages.go` maps extensions to languages
and needs cgo for most of them), so this table is the only one. SDKs, descriptor set and
API catalog are regenerated.

Tested: `TestCodeHitComment` in `src/source/search_test.go` covers a Rust `///` line
against a real call, a trailing `//` comment, `#[cfg(...)]`, Go `//`, Python `#`, C `*`
lines and a file with no marker. Before the change the package did not compile
(`hit.Comment undefined`).

Not done: the History bench run is in the next section.

### Public rerun on main d68bd941 (2026-12-05, golang/go and tokio, 16 questions x 3 seeds x 3 arms, sonnet)

The same 16 questions on a gateway built from main `5f9f406b` with #944 merged in; its tree
is the tree of main `d68bd941`, the squash of #944, so this is a run of `d68bd941`. Since
the `2a94668d` run, main adds the `comment` flag on code hits (#944, the section above).
`ahto bench history run -only lookup -seeds 3 -parallel 4 -max-usd 3.5`. The runs were
recorded over 3 min 57 s, from 15:05:09 to 15:09:06 UTC; model spend 2.85 USD. The `2a94668d` run's numbers are in
brackets.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Output tokens | Input tokens (uncached) |
|---|---|---|---|---|---|---|---|---|
| files and git | 48 | 48/48 [48] | 6.58 (1.97) [6.63] | 6.04 [6.07] | 2.21 [2.21] | 0.0217 [0.0219] | 338 [340] | 4,075 [4,112] |
| files, git and ahto | 48 | 48/48 [48] | 6.51 (1.90) [6.57] | 5.73 [6.25] | 2.12 [2.15] | 0.0232 [0.0241] | 331 [362] | 4,303 [4,458] |
| ahto alone | 48 | 48/48 [47] | 6.77 (2.55) [6.27] | 5.85 [5.77] | 2.19 [2.08] | 0.0144 [0.0151] | 383 [370] | 2,259 [2,470] |

| Kind | ahto alone (s, turns) | files, git and ahto (s, turns) | files and git (s, turns) |
|---|---|---|---|
| call sites | 7.4, 2.0 | 8.5, 2.2 | 8.6, 2.0 |
| definition | 4.9, 2.0 | 5.6, 2.0 | 6.3, 2.2 |
| dir author | 6.4, 2.2 | 6.9, 2.2 | 5.2, 2.0 |
| first added | 8.8, 2.5 | 6.1, 2.0 | 6.3, 2.0 |
| methods | 7.6, 2.3 | 7.3, 2.2 | 10.1, 3.3 |
| package size | 4.8, 2.0 | 5.0, 2.0 | 5.0, 2.0 |
| recent hot | 7.4, 2.7 | 7.5, 2.5 | 6.9, 2.0 |
| requires | 5.3, 2.0 | 5.3, 2.0 | 5.7, 2.0 |

- Every arm answered all 48 right. `lookup-tokio-07`, the one miss of the `2a94668d` run,
  answered 14 in all three seeds of ahto alone; the `///` example hit now says
  `comment: true`.
- ahto alone costs 0.0144 USD a run, 34% less than files and git (0.0217). Its uncached
  input is 2,259 tokens a run against 4,075.
- Time is a tie. ahto alone's median is 0.19 s shorter than files and git's (5.85 s
  against 6.04 s) and its mean 0.19 s longer (6.77 s against 6.58 s). Per question
  it is ahead on 7 of 16, by up to 3.6 s, and behind on 9, by up to 5.2 s.
- The mean is pulled by `lookup-tokio-04`: ahto alone took 7.4, 18.4 and 14.9 s against
  7.0, 9.3 and 8.8 s for files and git. On seeds 2 and 3 the model made 5 tool calls
  (`function_call`, `source_search`, `source_get_file`, and on seed 3 `explain_symbol` and
  `source_run_query`) where seed 1 answered after one `source_get_file`. That run of 18.4 s
  is the slowest of the 144. Without that question ahto alone's mean is 6.32 s.
- Tool calls a run: 1.21 files and git, 1.12 files, git and ahto, 1.19 ahto alone. ahto
  alone called `source_get_file` 14 times, `source_search` 10, `explain_symbol` 6,
  `hot_files` 6, `source_list_authors` 6, `source_list_history` 6,
  `source_get_file_summary` 6, `function_call` 2 and `source_run_query` 1, 57 calls in
  all. No call was refused in any arm.
- Against the `2a94668d` run, ahto alone is no longer the fastest arm by mean: 6.77 s
  against 6.58 s for files and git, where it was 6.27 s against 6.63 s. Its standard
  deviation went from 1.19 s to 2.55 s, and per question it trails by up to 5.2 s where it
  trailed by 0.6 s at most. Its cost a run went down, from 0.0151 to 0.0144 USD.

ahto.dev showed this run until the `d2805260` run below.

Not done:

- One run of 3 seeds; the gap in the mean is inside the run-to-run spread of the model
  service (the `2a94668d` run had ahto alone 0.36 s ahead).
- Why the model takes five calls on `lookup-tokio-04` in two seeds of three: see
  "A type's members in `explain_symbol`" below; with five seeds on main, ahto alone made
  one or two calls a run, so those runs were the model's spread, not a fixed path.

## A type's members in `explain_symbol` (2026-12-05)

Asked: make ahto alone faster and cheaper on `lookup-tokio-04` (how many `pub fn`, not
`pub(crate)`, `Notify` declares in its inherent impls in the `.rs` files directly in
`tokio/src/sync`; truth 7), the question that pulled ahto alone's mean in the run above.

Found:

- In that run's seed 3 the model asked `explain_symbol` for `section: "methods"`; main had
  no such section and answered an error, and the model went on to `source_run_query`.
- `explain_symbol` had no way to list a type's methods and fields. The member rows
  (`mb`) already existed for `container` lookups; only the section was missing.

Decided and built:

- `explain_symbol` takes `section: "member"` (also `members`, `method`, `methods`, any
  case). It answers one row per method and field of the type: `Type.name`, the path and
  line, and the declaration line as written. A Rust method that is exported only because
  its impl is a trait impl (`impl Default for Notify`) says `(in a trait impl)`, so a count
  of `pub fn` does not include it. The default sections do not include it.
- For `Notify` at tokio's head it answers 13 rows in one call (264 ms on a laptop
  gateway): the fields `state` and `waiters`, the 7 `pub fn`, 2 private functions,
  `pub(crate) fn lock_waiter_list` and `default` in a trait impl.

Proof: `TestAgentTools` (`member`, `methods` and `Members` answer the `T.Run` row) and
`TestExportedAPIRustModuleForms` (an inherent `pub fn` has no marker; `clone` in
`impl Clone for Outer` says `(in a trait impl)`).

History bench, `lookup-tokio-04` only, 5 seeds x 3 arms, sonnet, laptop gateway, main
`d68bd941` against this branch:

| Build | Arm | Right | Mean s | Median s | Max s | USD a run | Calls a run |
|---|---|---|---|---|---|---|---|
| main | files and git | 5 of 5 | 7.93 | 7.74 | 9.2 | 0.0281 | 1.4 |
| main | files, git and ahto | 5 of 5 | 6.94 | 6.22 | 9.8 | 0.0267 | 1.2 |
| main | ahto alone | 5 of 5 | 7.76 | 7.64 | 10.5 | 0.0374 | 1.2 |
| this branch | files and git | 5 of 5 | 7.95 | 7.52 | 10.4 | 0.0282 | 1.4 |
| this branch | files, git and ahto | 5 of 5 | 7.88 | 7.62 | 10.6 | 0.0273 | 1.4 |
| this branch | ahto alone | 5 of 5 | 8.14 | 8.20 | 9.9 | 0.0400 | 1.4 |

- No gain on this question: in all ten ahto-alone runs the model read
  `tokio/src/sync/notify.rs` whole with `source_get_file` (50 KB, 1,413 lines), in three
  of them after a `source_search`, and never called `explain_symbol`. The 0.38 s gap
  between the builds is inside the spread (max 10.5 s and 9.9 s).
- On main, with five seeds, ahto alone answered in one or two calls and 7.76 s on average;
  the 18.4 s and 14.9 s runs above were the model's spread.
- ahto alone costs more than files and git on this question (0.037 to 0.040 USD a run
  against 0.028) because the whole-file read is about 17,000 to 21,000 input tokens.

Not done:

- `explain_symbol` sections are named only in `function_call`'s answer, not in a tool the
  model sees first; whether naming `section: "member"` there makes the model use it
  instead of reading the file is not measured.
- A cheaper path for questions answered by one large file (an outline, or a read of the
  lines of one type) is the next cost target.

## Callers and tests of a common name (2026-12-05)

Asked: make the cold symbol answers faster.

Found:

- With the answer cache empty (the first call after a gateway start, or new arguments),
  `explain_symbol` on a name with many calls in the lake took far longer for one section
  than for all of them: on a laptop gateway, golang/go's `Notify` with `section: "test"`
  took 26.0 s, tokio's `Notify` with `section: "test"` 30.9 s and ran past the deadline,
  `relevant_tests` on tokio's `spawn` 19.1 s. `section: "all"` took 1.1 to 1.7 s.
- The caller and reference sites join `calls` and `symbol_refs` to the definitions on the
  name. The lake tables are parquet views, and a join filter does not reach the scan
  (ADR 0061), so each of these answers read every call and reference of the lake.
- A constant `c.callee = 'Serve'` in the same query took 450 to 510 ms against 3.5 to
  4.4 s for the join alone, on the same lake.

Decided and built: when the definitions all have one name (a symbol target), the call and
reference sites filter on that name as a constant (ADR 0061, amendment of 2026-12-05). A
diff or path target is unchanged.

Proof: `TestSitesGatedByLanguage` (the constant is in every language branch when a name is
given, and absent without one); `go test ./src/source/...` passes. 42 cases, one cold call
each on a fresh laptop gateway (load average 8 to 12 on 14 cores), main, then the branch,
then main again; the branch's rows equal the second main run's on all 42, and the first
main run's on 41 (the 42nd ran past the deadline on main).

| Cases | main mean (ms) | main max (ms) | main again mean (ms) | branch mean (ms) | branch max (ms) |
|---|---|---|---|---|---|
| all 42 | 6,844 | 30,884 | 5,650 | 800 | 1,672 |
| `explain_symbol` one section (21) | 6,952 | 30,884 | 5,294 | 639 | 1,315 |
| `relevant_tests` (7) | 9,496 | 19,087 | 8,565 | 990 | 1,310 |
| `impact` (7) | 9,430 | 23,804 | 8,103 | 770 | 1,010 |
| `explain_symbol` all (7) | 1,284 | 1,709 | 1,348 | 1,122 | 1,672 |

Not done:

- `section: "all"` is still about 1 s cold; its time goes to the definition and history
  parts, not the uses.
- A diff or path target still joins on many names; a list of the names as constants is the
  next step if those answers prove slow.

## Public rerun on main d2805260 (2026-12-05, golang/go and tokio, 16 questions x 3 seeds x 3 arms, sonnet)

The same 16 questions on a gateway built from main `d2805260`. Since the `d68bd941` run, main
adds the member section of `explain_symbol` (#948), `source_get_file` `match` answering only
the matching lines (#949), callers and references filtered by the explained name (#953) and
cross-file Rust test macros (#935). `ahto bench history run -only lookup -seeds 3 -parallel 4
-max-usd 3.5`. The runs started over 3 min 45 s, from 19:10:31 to 19:14:16 UTC; model spend
2.73 USD. The `d68bd941` run's numbers are in brackets.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Output tokens | Input tokens (uncached) |
|---|---|---|---|---|---|---|---|---|
| files and git | 48 | 48/48 [48] | 6.48 (1.60) [6.58] | 5.88 [6.04] | 2.12 [2.21] | 0.0217 [0.0217] | 343 [338] | 4,094 [4,075] |
| files, git and ahto | 48 | 48/48 [48] | 6.35 (2.16) [6.51] | 5.63 [5.73] | 2.21 [2.12] | 0.0244 [0.0232] | 350 [331] | 4,557 [4,303] |
| ahto alone | 48 | 48/48 [48] | 6.16 (1.15) [6.77] | 5.76 [5.85] | 2.17 [2.19] | 0.0107 [0.0144] | 360 [383] | 1,416 [2,259] |

| Kind | ahto alone (s, turns) | files, git and ahto (s, turns) | files and git (s, turns) |
|---|---|---|---|
| call sites | 8.2, 2.0 | 7.8, 2.0 | 7.9, 2.0 |
| definition | 6.7, 2.8 | 5.3, 2.0 | 5.4, 2.0 |
| dir author | 5.5, 2.0 | 5.5, 2.0 | 6.1, 2.0 |
| first added | 6.0, 2.0 | 5.4, 2.0 | 6.7, 2.3 |
| methods | 6.7, 2.5 | 7.6, 2.5 | 8.1, 2.2 |
| package size | 5.3, 2.0 | 5.1, 2.0 | 5.1, 2.0 |
| recent hot | 5.0, 2.0 | 8.6, 3.2 | 7.0, 2.5 |
| requires | 5.8, 2.0 | 5.5, 2.0 | 5.4, 2.0 |

- Every arm answered all 48 right.
- ahto alone costs 0.0107 USD a run, 51% less than files and git (0.0217). Its uncached
  input is 1,416 tokens a run against 4,094.
- ahto alone is the fastest arm by mean, 6.16 s against 6.48 s for files and git, with the
  smallest spread (standard deviation 1.15 s against 1.60 s). Its median is 0.12 s shorter.
  Per question it is ahead on 8 of 16, by up to 3.5 s (`lookup-go-02`, 5.14 s against
  8.69 s), and behind on 8, by up to 1.4 s (`lookup-tokio-01`, 6.05 s against 4.62 s).
- `lookup-tokio-04`, the slowest question of the `d68bd941` run, took 5.7, 6.3 and 6.9 s
  with ahto alone, one `source_get_file` call with `match` each, against 7.1, 11.4 and 7.6 s
  for files and git. It costs 0.0143 USD a run against 0.0253.
- The slowest run of the 144 is `lookup-go-02` with files, git and ahto, 17.8 s.
- Tool calls a run: 1.13 files and git, 1.21 files, git and ahto, 1.17 ahto alone. ahto
  alone called `source_get_file` 17 times, `source_search` 12, `hot_files` 6,
  `source_list_authors` 6, `source_list_history` 6, `source_get_file_summary` 6,
  `source_find_files` 2 and `explain_symbol` 1, 56 calls in all. No call was refused in
  any arm.
- Against the `d68bd941` run, ahto alone's mean went from 6.77 to 6.16 s, its standard
  deviation from 2.55 to 1.15 s, its cost a run from 0.0144 to 0.0107 USD and its uncached
  input from 2,259 to 1,416 tokens. Per question it trails by 1.4 s at most, where it
  trailed by up to 5.2 s.

This run is the one ahto.dev shows on `/benchmarks`, `/proof` and the front page.

Not done:

- One run of 3 seeds.
- `lookup-tokio-01` and `lookup-go-01` (definition) are where ahto alone trails most: it
  searches, then reads the file to see the declaration (2.8 turns against 2.0). A symbol
  hit that carries its declaration line, at the asked commit, is the open change for this.
- Files, git and ahto costs more a run than files and git (0.0244 against 0.0217 USD): the
  ahto tool list is input on every turn of that arm.

## Proof rows where ahto alone was slower (2026-12-05)

Asked: on the questions where ahto alone answered slower than files and git, find why and
make it faster.

Found (History bench, 3 seeds a row, sonnet, laptop gateway, main `8c5909c9`):

- Every prompt says "Answer as of commit X", but `source_search` had no `commit`; it
  answered from the head, and the model then read the file at the commit to check.
- On `lookup-tokio-01` (where `interval_at` is declared), files and git did one `Grep` and
  saw the line as written. ahto alone did `source_search` (path, line 108 and the
  signature), then still called `source_get_file` to see the declaration: 3 turns, 7.05 s
  mean, against 2 turns and 5.18 s.

Decided and built:

- `source_search` takes `commit`; a search away from the head answers from the lake rows
  and `git grep` at that commit (ADR 0045, update of 2026-12-05).
- A symbol hit carries `line`, the declaration line as written (ADR 0045, same update):
  at the head from the code index's text, else read once per blob. The first build read
  the blob from git per hit; the Linux box gate measured `SearchAll/Index` at 4.5 µs
  against 1.6 µs, so the head path now reads the index instead. The core tool description did not grow
  (`TestMCPCoreList`).

Proof: `TestSearch` (the `Conn` hit's line is `type Conn struct{ open bool }`), `TestLineOf`
(trim, past the end, not UTF-8, the cut on a rune boundary); `go test ./src/source/...
./src/query/...` passes. On the laptop gateway a symbol search for `interval_at` answers
the line in 42 to 50 ms at the head and at an older commit. Bench, four rows x 3 seeds x 3
arms, before (search at a commit only) and after (with the line), 0.67 USD:

| Question | Arm | Right | Mean s before | Mean s after | Turns before | Turns after | USD a run after |
|---|---|---|---|---|---|---|---|
| `lookup-tokio-01` | files and git | 3 of 3 | 5.18 | 4.95 | 2.0 | 2.0 | 0.0243 |
| `lookup-tokio-01` | ahto alone | 3 of 3 | 7.05 | 5.23 | 3.0 | 2.0 | 0.0102 |
| `lookup-go-01` | files and git | 3 of 3 | 6.32 | 6.16 | 2.0 | 2.0 | 0.0220 |
| `lookup-go-01` | ahto alone | 3 of 3 | 6.19 | 5.87 | 2.0 | 2.0 | 0.0193 |
| `lookup-go-06` | files and git | 3 of 3 | 6.05 | 5.59 | 2.0 | 2.0 | 0.0218 |
| `lookup-go-06` | ahto alone | 3 of 3 | 6.63 | 5.73 | 2.0 | 2.0 | 0.0065 |
| `lookup-go-08` | files and git | 3 of 3 | 5.43 | 5.12 | 2.0 | 2.0 | 0.0205 |
| `lookup-go-08` | ahto alone | 3 of 3 | 5.48 | 6.02 | 2.0 | 2.0 | 0.0088 |

On `lookup-tokio-01` every ahto-alone run now answers from the search alone, with no file
read. On `lookup-go-08` both arms make one call (`Read` against `source_get_file`); the gap
is within the spread of 3 seeds.

Not done:

- `lookup-go-08` and other one-call rows: the time is the model's two turns, not the tool;
  a gain there needs fewer turns, not a faster call.

## Public rerun on main 2c2f9d76 (2026-12-06, golang/go and tokio, 16 questions x 3 seeds x 3 arms, sonnet)

The same 16 questions on a gateway built from main `2c2f9d76`. Since the `d2805260` run,
main adds `source_search` at a commit and symbol hits that carry their declaration line
(#958, the change of the section above). `ahto bench history run -only lookup -seeds 3
-parallel 4 -max-usd 3.5`, laptop gateway. The runs started over 3 min 36 s, from 05:14:34
to 05:18:10 UTC; model spend 2.68 USD. The `d2805260` run's numbers are in brackets.

| Arm | n | Right | Seconds, mean (sd) | Median | Turns | Cost a run (USD) | Output tokens | Input tokens (uncached) |
|---|---|---|---|---|---|---|---|---|
| files and git | 48 | 48/48 [48] | 6.34 (1.50) [6.48] | 5.75 [5.88] | 2.15 [2.12] | 0.0217 [0.0217] | 350 [343] | 4,071 [4,094] |
| files, git and ahto | 48 | 48/48 [48] | 6.14 (1.52) [6.35] | 5.50 [5.63] | 2.19 [2.21] | 0.0241 [0.0244] | 344 [350] | 4,496 [4,557] |
| ahto alone | 48 | 48/48 [48] | 5.75 (1.12) [6.16] | 5.47 [5.76] | 2.06 [2.17] | 0.0099 [0.0107] | 345 [360] | 1,277 [1,416] |

- Every arm answered all 48 right.
- ahto alone is the fastest arm: mean 5.75 s against 6.34 s for files and git (0.59 s
  shorter), median 5.47 s against 5.75 s, and the smallest spread (sd 1.12 s against 1.50 s).
- ahto alone costs 0.0099 USD a run, 54% less than files and git (0.0217). Its uncached
  input is 1,277 tokens a run against 4,071.
- Per question ahto alone is ahead on 9 of 16, by up to 3.05 s (`lookup-tokio-05`, 5.71 s
  against 8.76 s), and behind on 7, by 0.6 s at most (`lookup-tokio-02`, 5.53 s against
  4.92 s). In the `d2805260` run it trailed by up to 1.4 s.
- `lookup-tokio-01` (definition), where ahto alone trailed most in the `d2805260` run, now
  takes 4.66 s against 4.90 s for files and git.
- The slowest run of the 144 is `lookup-tokio-07` with ahto alone, 9.9 s.
- Tool calls a run: 1.15 files and git, 1.19 files, git and ahto, 1.06 ahto alone. ahto
  alone called `source_search` 15 times, `source_get_file` 12, `source_get_file_summary` 6,
  `source_list_authors` 6, `source_list_history` 6, `hot_files` 3 and `source_run_query` 3,
  51 calls in all. No tool result in any arm was an error.

Not done:

- One run of 3 seeds; the per-question gaps under 0.6 s are within the spread.
- ahto.dev still shows the `d2805260` run; moving the site to this run is a site PR.
- Files, git and ahto still costs more a run than files and git (0.0241 against 0.0217 USD).

## The history part of `explain_symbol` (2026-12-06)

Asked: make the slowest home page question faster: before changing golang/go's
`ServeMux.Handle`, who owns it, what calls it, why it was last changed and what usually
changes with it. One `explain_symbol` call answers all four (owner, caller, history and
co_change rows).

Found:

- With the answer cache empty, that call took 890 ms median on a laptop gateway; the other
  home page questions take 90 to 150 ms.
- Its time was in the history, not the uses: `h` read the change rows of the whole
  repository and kept the definitions' files with a join filter that does not reach the
  scan (ADR 0061), and each version's declaration line looked up comment ends with a
  subquery over every version.

Decided and built (ADR 0061, amendment of 2026-12-06): read the definitions first, read the
changes of their paths only (bound constants), read comment ends only for versions with no
`name_line`, and count co-changes from the paths the symbol's own commits changed.

Proof: the rows equal main's for four names; `go test ./src/source/... ./src/query/...`
passes. Median of 5 uncached calls, laptop gateway:

| Name | main (ms) | this change (ms) |
|---|---|---|
| `ServeMux.Handle` | 890 | 653 |
| `ServeMux.HandleFunc` | 827 | 640 |
| `Server.Shutdown` | 896 | 617 |
| `interval_at` (tokio) | 757 | 655 |

Tried and left out: filtering the callee sites by the definitions' blob ids as constants
(no gain at three different limits).

Not done:

- `symbol_history`, `impact` and `explain_change` still read the history of the whole
  repository; they can use the same paths.
- `nsym` runs twice, once in `defsOf` and once in the answer.
- About 650 ms is still the floor for a name with many definitions and versions; the next
  step is the lake's sort order on `name` and `callee`.
  Update, 2026-12-06: instead of a new sort order, the callers and references at the head
  now come from an in-memory index (ADR 0061, amendment of the same date). `impact` gained
  up to 22%; `explain_symbol` on ServeMux.Handle did not move, since no single section
  dominates it any more (Study 0042, "The head index of callers and references", has the
  per-section times).

## 2026-12-07 run (history bench on main d63e700b, lookup and cross_repo, 3 seeds)

Asked: where do the three arms stand on main d63e700b, now that the `explain_symbol` and
home page speed work has landed, and does the new cross_repo family hold?

Setup: history bench, task families lookup (16 questions) and cross_repo (2 tasks), 3
seeds, parallel 4, claude-sonnet-5-5. The gateway was built from main and served a
copy-on-write copy of the lake. 162 runs (18 tasks x 3 seeds x 3 arms), 3.26 USD in all,
`measured_at` 2026-12-07T04:43:28Z. The summary file (schema `ahto.bench.history/v1`,
sha256 `be5066ed8f7a8bb17ca261062311dee12616ed3ec7b03461d9587914d01afdde`) is what ahto.dev's
/benchmarks, /proof and the front page render; the raw runs are archived on the Linux box.

The run is two summary files. The lookup-only file holds 144 runs (16 questions x 3 seeds x
3 arms), `measured_at` 2026-12-07T04:38:21Z, 2.75 USD. The cross_repo runs are 18 (2 tasks x
3 seeds x 3 arms), 0.51 USD. The combined file holds the 162 at 2026-12-07T04:43:28Z.

Found, per arm. The summary file has no sd, so that column of the 2026-12-05 and
2026-12-06 sections is left out; "Tool calls" is the file's mean tool calls a run, not the
turns of those sections. Cost is USD a run; tokens are means a run (input is uncached).

Lookup only (48 runs an arm):

| Arm | n | Right | Mean (s) | Median | P95 | P99 | Tool calls | Cost | Output tokens | Input tokens |
|---|---|---|---|---|---|---|---|---|---|---|
| files and git | 48 | 48/48 | 6.7 | 6.1 | 9.8 | 10.5 | 1.17 | 0.0218 | 344 | 4,100 |
| files, git and ahto | 48 | 48/48 | 6.6 | 5.8 | 9.7 | 13.0 | 1.25 | 0.0250 | 350 | 4,669 |
| ahto alone | 48 | 48/48 | 6.2 | 6.0 | 8.0 | 10.0 | 1.08 | 0.0106 | 356 | 1,406 |

Combined, lookup and cross_repo (54 runs an arm):

| Arm | n | Right | Mean (s) | Median | P95 | P99 | Tool calls | Cost | Output tokens | Input tokens |
|---|---|---|---|---|---|---|---|---|---|---|
| files and git | 54 | 51/54 (94.4%) | 7.4 | 6.6 | 13.6 | 18.9 | 1.31 | 0.0227 | 385 | 4,188 |
| files, git and ahto | 54 | 54/54 | 7.1 | 6.1 | 12.3 | 13.8 | 1.39 | 0.0266 | 380 | 4,944 |
| ahto alone | 54 | 54/54 | 6.5 | 6.0 | 10.0 | 11.0 | 1.15 | 0.0111 | 369 | 1,498 |

- Lookup family, ahto alone: 6.2 s mean and 0.0106 USD a run, against 7.77 s and 0.0230 USD
  in the earlier-build run of the section "Public rerun on main (2026-12-03 ...)". The study
  records no earlier tool calls a run for that run, so none is compared with 1.08.
- cross_repo family: files_git 50% right (on one task it counted 19 authors where the
  answer is 20), ahto alone 100%. ahto alone cost 0.0157 USD and 8.7 s a try, files_git
  0.0302 USD and 13.2 s.
- One ahto run called `function_call` with `name: "source_list_authors"`, a tool, not a
  function, got not_found and recovered. Follow-up: PR 1077 and study 0056 make that answer
  say it is a tool and point at `function_list`.

Not done:

- Two cross_repo tasks are too few for a rate; the 50% is one question files_git got
  wrong on all three seeds.
- The home page tiles read the summary file on the server; this PR does not place it.

## Diagnosis of the 2026-12-07 run from its saved runs (2026-12-07, no new runs, no spend)

Asked: why do the three arms of the 2026-12-07 run differ as they do. Four questions: what
the input tokens of each arm are made of, why the question about authors in both golang/go and
tokio (cross_repo-go-tokio-02) was answered wrongly by files_git on all three tries, why
files_git + ahto costs more than files_git, and what exactly the arms were configured with.
No agent was started and nothing was bought: everything below is read from the run's own
file of 162 runs, one JSON line each (usage, tool calls, a 300-byte cut of each tool result,
the reply's last 600 bytes). The file's sha256 is
`603b38c1b8db2d338f295f7bb06b851608cdeac67478b5e9e92a460f99d9f9a4`; it is the "combined" file of
the section above, and its arm numbers equal the published ones (94.4 / 100 / 100 % right, 0.0227 /
0.0266 / 0.0111 USD, 4,188 / 4,944 / 1,498 input tokens). The section above says the raw runs
are archived on the Linux box; they were not there (2026-12-07). The file was found in the
scratch folder of the session that ran the bench, on the machine that ran it, and was copied
to the operator's own archive. It is not in the repository because its traces carry local
repository paths. The nightly job keeps its runs under `<archive>/<date>/runs.jsonl`
(atlas/adr/0065), which is where a run's file should be kept.

New command, so the numbers can be redone from any runs file: `bench history diagnose -in
runs.jsonl [-tries]`. It reads saved runs only.

### 1. What the input tokens are

What a run records. `InputTokens` is the uncached input and the tokens written to the cache
together (src/agent/claude.go adds the CLI's `input_tokens` and `cache_creation_input_tokens`);
`CachedTokens` is what was read from the cache. Over the 162 runs, least squares of each run's
recorded cost on its three token counts gives 4.0 USD per million input tokens, 10.0 per
million output tokens and 0.10 per million cache-read tokens, with no run more than 0.000005
USD off. So a token counted as input costs 40 times a cached one, and the cost of a run is
nearly all its input metric: git only 4,188 x 4.0 = 0.0168 of 0.0227 USD; ahto only 1,498 x 4.0
= 0.0060 of 0.0111. Of the 0.0116 USD gap between those two arms, 0.0108 is the input metric,
0.0007 the cached tokens and 0.0002 the output. The section above calls input "uncached"; it
also holds cache writes.

What the saved data cannot give. The runs do not record the system prompt, the tool
definitions or the tool results as separate token counts, and the trace cuts each result to
300 bytes. So the split below is an estimate from the runs' arithmetic: a run with one tool
call makes two model calls, and the second repeats the first one's prompt plus the call and its
result, so tokens read (input + cached) = 2 x prompt + call + result. For runs whose result is
short enough to be saved whole (git only 19, git + ahto 12, ahto only 2 runs) that gives the
prompt every call carries (system prompt, tool definitions and the question), and it is tight:
10,847 to 10,947 tokens for git only, 14,395 to 14,480 for git + ahto, 7,160 to 7,181 for
ahto only (the ahto only figure rests on two runs).

| Arm | Prompt every call carries | Tokens read per try: mean (min-max) | Of them, the prompt | Input metric: mean (min-max) | Cached: mean |
|---|---|---|---|---|---|
| files_git | 10,887 | 25,692 (21,744-56,807) | 98 % (93-100 %) | 4,188 (3,319-6,754) | 21,504 |
| files_git_ahto | 14,441 | 34,889 (28,847-64,748) | 98 % (89-100 %) | 4,944 (3,524-14,485) | 29,945 |
| ahto_only | 7,181 | 16,082 (14,152-26,499) | 94 % (81-100 %) | 1,498 (4-8,136) | 14,584 |

Reading it:

- The prompt dominates what the model reads, in every arm: 94 to 98 % of the tokens read in a
  try is the prompt repeated at each call. The model's calls and the tool results are the other
  2 to 6 %, a mean 0.4 to 0.7 thousand tokens a try.
- ahto_only has a prompt 3,700 tokens (34 %) smaller than files_git. files_git + ahto has 3,550
  more than files_git: that is what ahto's 17 core tool definitions, its short instructions and
  the one-sentence addition of that arm cost. ahto_only has no `Bash`, `Read`, `Grep` or `Glob`
  (`--tools ""`); what those and their sandbox add to the prompt is the 3,700.
- The hypothesis that the ahto only arm saves input because it carries no shell or file tool
  definitions holds for the prompt (7.2 thousand tokens against 10.9) and only in part for the
  input metric. The input metric counts cache misses, and the two arms differ by a factor of 2.8
  (4,188 against 1,498), not 1.5. On the 41 files_git tries with one tool call, the first
  call's prompt was missing from the cache by a mean 3,700 tokens (3,229 to 6,031); the call and
  result added a mean 300. So about 90 % of the files_git input metric is prompt that was not
  cached, not what the answers returned. On the 46 ahto_only tries with one tool call the first
  call's miss was a mean 460 tokens and the call and result a mean 830.
- The cache floor decides it. In 19 of the 54 ahto_only tries the input metric is under 100
  tokens (the minimum is 4): the whole conversation was read from the cache, because the same
  question had been asked, with the same tool calls and results, a moment before. None of the 54
  files_git tries or the 54 files_git + ahto tries is under 3,300. ahto_only's input metric
  by try number is 2,948 for the first try of a question and 656 and 889 for the second and
  third; files_git's is 5,049, 3,714 and 3,802. The saved data does not show why the git
  arms never get the full hit. Their prompt may hold more that differs between runs (a
  sandboxed shell names its own folders), but that is a reading, not something these runs prove.
- So much of ahto only's lower input is harness and cache state, not ahto's answers: the answers
  are a small part of either arm's tokens. What ahto's answers save is calls: 1.15 a try
  against 1.31.

Not verifiable from the saved runs: the split of the prompt into the CLI's own system prompt
and the tool definitions (no run records them apart); the 7,181 for ahto only to better than a
few hundred tokens; why the git arms never reach the cache floor. The CLI's own prompt and its
version are not recorded; section 4 says what the bench sets.

### 2. Question 18, authors in both repositories (cross_repo-go-tokio-02)

files_git answered 19 on all three tries; the answer is 20; ahto only and files_git + ahto
answered 20 on all six. The 17 other questions were right on all tries in every arm.

Why the git tries failed. All three counted author emails, as the prompt tells them to ("tell
people apart by author email, after a repository's own .mailmap"), and none read the question as
names. They took `git log --no-merges --format=%ae`, `sort -u`, and `comm -12` on the two
lists. The emails were compared exactly as written, so two spellings that differ only in
letter case counted as two people. golang/go has 3,000 distinct author emails written exactly
and 2,991 once lower-cased. The grader (`crossTruth`, src/bench/history/truth.go) is plain git
and lower-cases every email before it counts; so does the author_email column ahto's queries
read, which is why the ahto tries, which ran a join or an intersect, got 20. In one files_git
try the second command printed 3,000, 3,000 and 2,991 (exact, exact, lower-cased) side by side
and the try answered from the exact lists. Another said "I compared emails exactly as written,
without normalizing case". Neither answer was careless; the question did not say.

Hypothesis check. "Ambiguous on name against email": did not hold, every try matched on email
and the prompt already says so. "The checker's rule matches ahto's": held in effect and not by
design. The checker does not use ahto, it uses git, and the two give 20 because both lower-case
emails; the prompt never told the agent that rule. The ambiguity is letter case in an email.

Decided: add the rule to the question, and change nothing else. The old question stays as it
was, with its runs. A new task `cross_repo-go-tokio-03` is the same pair of repositories at the
same pins with one more sentence, "Count two author emails that differ only in letter case as
the same person." It carries `supersedes: cross_repo-go-tokio-02`. A bench run no longer asks the
old question unless it is named (`-only cross_repo-go-tokio-02`); the report lists both, the
old one marked `superseded_by`, with its 0 of 3 for files_git still shown, and the arm totals
count every run in the file, so the old result stays in them. No ahto tool, built-in function or
other question changed. The new question has no runs yet (no spend was allowed); the next
nightly run asks it. The grader is unchanged and still git.

### 3. Why files_git + ahto costs more than files_git (0.0266 against 0.0227 USD)

Tool calls by tool, from the saved runs (54 tries an arm):

| Arm | Calls | By tool |
|---|---|---|
| files_git | 71 | Bash 50, Grep 18, Read 3 |
| files_git_ahto | 75 | Bash 21, Grep 15, Read 3, source_run_query 15, source_list_repositories 8, source_list_history 6, source_list_authors 5, source_get_file_summary 2 |
| ahto_only | 62 | source_search 14, source_get_file 12, hot_files 6, source_list_authors 6, source_list_history 6, source_get_file_summary 6, source_run_query 6, source_list_repositories 4, function_call 1, source_find_files 1 |

In files_git + ahto, 22 tries used ahto tools only and 32 used shell or file tools only. No try
used both. The first call of 32 tries was a shell or file tool, although the arm is told to
call ahto first. Per question (table below) the choice is nearly constant: on 16 of 18
questions all three tries chose the same kind; two questions mixed. Choosing the shell cost
nothing in answers: those tries passed. The extra cost is in the prompt and the calls:

- The 32 tries that used only shell and file tools cost 0.0253 USD against 0.0226 for files_git
  on the same question and try (+0.0027): the same tools, 3,550 more prompt tokens per call
  (cached read 28,006 against 19,481, input 4,689 against 4,243), mean calls 1.22 against 1.12.
  That is the price of carrying ahto's tool definitions and not using them.
- The 22 tries that used only ahto tools cost 0.0283 against 0.0091 for ahto_only on the same
  question and try, and 0.0229 for files_git. Same ahto tools, but a prompt of 14.4 thousand
  tokens against 7.2, and 1.64 calls against 1.23: eight of these tries listed
  repositories, and two cross_repo tries wrote a query that did not parse (`both` is a keyword)
  and ran it again.
- Together: 32 x 0.0027 and 22 x (0.0283 - 0.0229) make about the 0.0039 mean difference.

Hypothesis check. "Calls both tools": no, not once. "Picks the wrong one first": it picks the
shell on 59 % of tries against the instruction to call ahto first, but those tries are not wrong in
answer and cost more than files_git only by the prompt. "Just pays for extra tool definitions":
held for the shell tries; the ahto tries also pay for an extra call. The arm is cheaper than
files_git only when it behaves as ahto only does, and it would need ahto's tools alone to match it.

Tools used per try, files_git + ahto (`s_` is `source_`; cost is the mean of three tries in USD):

| Question | Try 1 | Try 2 | Try 3 | files_git / files_git_ahto |
|---|---|---|---|---|
| cross_repo-go-tokio-01 | s_list_repositories > s_run_query | same | same | 0.0302 / 0.0368 |
| cross_repo-go-tokio-02 | s_list_repositories > s_run_query > s_run_query | same | same | 0.0301 / 0.0419 |
| lookup-go-01 | Grep | Grep | Grep | 0.0205 / 0.0326 |
| lookup-go-02 | Bash > Bash | Bash > Bash | Bash > Bash > Bash | 0.0301 / 0.0321 |
| lookup-go-03 | s_run_query | s_list_authors | s_list_authors > s_run_query | 0.0215 / 0.0235 |
| lookup-go-04 | Bash | Grep | Grep | 0.0215 / 0.0229 |
| lookup-go-05 | s_list_history | s_list_history | s_list_history | 0.0183 / 0.0210 |
| lookup-go-06 | Bash | Bash | Bash | 0.0188 / 0.0205 |
| lookup-go-07 | Grep | Grep | Grep | 0.0240 / 0.0252 |
| lookup-go-08 | Read | Read | Read | 0.0204 / 0.0219 |
| lookup-tokio-01 | Grep | Grep | Grep | 0.0206 / 0.0232 |
| lookup-tokio-02 | s_run_query > s_run_query > s_list_repositories | Bash | s_run_query > s_run_query > s_list_repositories | 0.0185 / 0.0304 |
| lookup-tokio-03 | s_list_authors | s_list_authors | s_list_authors | 0.0192 / 0.0213 |
| lookup-tokio-04 | Bash > Bash | Grep > Bash | Bash > Bash | 0.0249 / 0.0296 |
| lookup-tokio-05 | s_list_history | s_list_history | s_list_history | 0.0232 / 0.0218 |
| lookup-tokio-06 | s_get_file_summary | s_get_file_summary | Bash | 0.0184 / 0.0237 |
| lookup-tokio-07 | Grep | Grep | Grep | 0.0276 / 0.0281 |
| lookup-tokio-08 | Bash | Bash | Bash | 0.0217 / 0.0214 |

(`bench history diagnose -tries` prints the same for every arm.)

### 4. The baseline, published

`docs/bench-baseline.md` lists each arm's tools and allow and deny rules, the text appended to the
system prompt, the question prompt word for word, the model, the 25 tool rounds and 600 seconds a
run, no per-run dollar limit, and how dollars are priced: the `claude` CLI's `total_cost_usd`,
at the rates the runs' own costs imply (4.0, 10.0 and 0.10 USD per million input, output and
cache-read tokens for this run). It also lists ahto's 17 tool definitions as the arms see them.
Nothing in it is typed by hand: `bench history config [-in runs] [-mcp URL]` writes it from the
constants the arms are built from, and a test fails when the page's arm sections or limits
differ from the code. `bench history report -json -mcp URL` puts the same data in
`bench/latest.json` as `config` (a new field of v1), and `scripts/bench-publish.sh` passes
`-mcp`, so the site's next nightly file carries it. The site does not render it yet. The CLI's
own default system prompt is the base of every arm and is not in this repository; its text and
version are not recorded in the runs, so the page says so.

Built: `config.go`, `diagnose.go`, the `supersedes` and `fold_case` task fields and the
`superseded_by` question field, `cross_repo-go-tokio-03` in cross.json, tests for each. Left
out: a run of the new question (no spend was allowed); the site page that shows `config`.

## The claude-code arms: a billing-guarded harness (2026-12-07)

Asked: add a bench arm that runs the History questions inside Claude Code itself (headless
`claude -p`), with ahto registered and without, on a subscription login only, and build and test
the harness without making any `claude -p` call: the owner confirms billing first.

Found (code read 2026-12-07):

- The plain git and ahto arms already run through the `claude -p` driver in `src/agent` with an
  allow-list environment (`childenv`), so no key of the shell reaches it. They are sandboxed, use
  four tools and a clone from the lake. They do not check the login, make a first call, or stop at
  a limit. The new arms add that guard and a fresh checkout per try; they reuse the questions, the
  grader, `makeClones`, `linkClones`, `checkClone`, `todo` and the report.
- `ahto setup` registers the server with `claude mcp add` and copies the ahto-mcp skill to
  `~/.claude/skills`. A try has no user config (the user's hooks and memory would leak in), so the
  arm passes the MCP with `--mcp-config` and writes the skill to the checkout's `.claude/skills`,
  loaded with the new `--setting-sources project`.
- `claude auth status` prints JSON with `loggedIn`, `authMethod` (`claude.ai` for a subscription),
  `apiProvider` and `subscriptionType`; the harness reads only those four fields (Claude Code
  2.1.337, checked 2026-12-07; no model call).
- The planned hard and held-out sets (about 10 questions each) are in another PR and not merged.

Decided: the arms are `claude_code` and `claude_code_ahto`, run by `bench history claude-code`,
not by `run`, so a default run can never bill a subscription. Tools: Claude Code's own set, with
only Bash, Read, Grep, Glob (and ahto's read tools) allowed and the web denied, so the answer comes
from the checkout or ahto. The demo gateway is named by repository (`?repo=golang/go`), since a
gateway's ids are its own.

Built: `src/bench/history/claudecode.go` (guard, first-call gate, marker, estimate, sequential
resumable run, limit stop, per-try line), `execute` split out of `bench.run`, `Task.ProjectOnly` in
`src/agent`, `skills.Write`, a footnote and a `usd_note` for notional dollars in the report. Tests
use a shell script as the claude CLI and hand-written stream-json fixtures
(`src/bench/history/testdata`); no test calls the real CLI.

Run estimate (one `claude -p` run per question, arm and try):

| Set | Questions | Tries | Arms | Runs |
|---|---|---|---|---|
| Embedded set (tasks, lookup, cross_repo) | 62 | 3 | 2 | 372 |
| New hard set (planned) | about 10 | 3 | 2 | about 60 |
| New held-out set (planned) | about 10 | 3 | 2 | about 60 |
| Hard and held-out together | about 20 | 3 | 2 | about 120 |

The first call adds 1 run. Each try is capped at 25 tool rounds and 10 minutes. No token or
subscription-usage figure is estimated here: none exists for these arms until the first runs.

Key source check (added 2026-12-07 at review): the init line of `stream-json` carries `apiKeySource`.
`Task.OnInit` hands it to the bench the moment it arrives; a try, or the first call, that does not
say `none` is cancelled and stops the whole run (`ErrKeySource`, stop file, nothing recorded).
Fixtures: `claude_stream_apikey.jsonl` and `claude_stream_noinit.jsonl`.

Not proven: no `claude -p` call was made against the real CLI on purpose, so the project-only
settings load of the skill, the `stream-json` `rate_limit` wording of a real limit, and the
demo gateway's repository coverage are not confirmed live.

An early draft of the tests used a wrong binary path in the try runner, so a first test run called the
installed `claude` for a few tiny tries (subscription login, no key in the environment). It is
fixed: the binary is passed through, and every test now puts a failing `claude` first on PATH.

## A hard set and a held-out set for the History bench (2026-12-07, written and checked, not run)

Asked: two new question sets for the History bench, written and checked by script only, with
no agent run and no spend. Each answer comes from plain git at a pinned commit
(`src/bench/history/truth.go` style, no ahto code), and the existing 62 questions, ahto's
tools and its built-in functions are untouched.

Sets, kept apart in the data and in every report:

| Set | Where | Questions | Repositories |
|---|---|---|---|
| tuned | `lookup.json`, `cross.json` (18); the older `tasks.json` families (44) | 18 (62 with the older families) | golang/go, tokio-rs/tokio |
| hard | `hard.json`, family `hard` | 11 | golang/go, tokio-rs/tokio |
| held out | `heldout.json`, family `held_out`, ids `held_out-*` | 10 | spf13/cobra, BurntSushi/ripgrep (new to the bench) |

Pins: golang/go `c58fec1c4493` (2026-11-30), tokio-rs/tokio `d64421a1fcd5` (2026-12-02),
spf13/cobra `adbc88139018` (2026-07-10, 1,106 commits), BurntSushi/ripgrep `3e85c6c148fd`
(2026-11-24, 2,381 commits). The checks ran on a build server against bare mirrors laid out
as the lake lays them out (`git/<id>.git`); `bench history check` passes for all 21 new
questions and the 62 older ones, each with exactly one accepted answer set.

Hard set (11), the kind an agent with only git and a shell needs about ten turns for:

- `impact` (3): how many functions of a Go package reach a function by calls, at any depth.
  Truth parses the package's non-test files with the standard library's `go/parser` at the
  pin and walks callers by name (`x.f()` counts as a call of every `f`). A name that must be
  followed and is declared twice gives no truth, so each answer rests on one reading only.
  `net/http` could not be used: the pin holds syntax the parser rejects.
- `introduced` (3): the oldest commit that raised a file's count of a string, anywhere in the
  repository, renames not detected (`git log --reverse --no-renames -S`). The three strings
  sit in files that were moved later, so a log limited to the current path gives a wrong id.
- `who_to_ask` (3): the author with the most non-merge commits under a directory since
  2026-01-01, by committer date. Identity rule: author email after the repository's
  `.mailmap`; the answer may be the name or the email. The margin is 5 to 20 commits.
- `co_change` (2): the other directory changed in the most commits that touch a directory,
  commits that change more than 20 files left out, a directory counted once per commit.

Held-out set (10), questions a developer asks: commit count of a file, the commit that
deleted a file, a file's first path before a rename, who wrote a line (blame), how many people
committed since a date, the file of a directory changed most since a date, the commit that
first added a dependency to a manifest, the commit whose message holds a phrase, the commit
that created a file, who last changed a file. Truths reuse the bench's git readers
(`firstAdded`, `regression`, `securityFix`, `people`) under questions written on their own.
Author questions state the same email-after-mailmap rule.

How the held-out set was kept blind: the questions were chosen from what one asks of a
repository (history, ownership, deletions, renames, dependencies, messages) before the
author opened ahto's tool descriptions, the built-in function list, the MCP catalog or the
docs that list them; only the bench's own sources (`task.go`, `truth.go`, `check.go`, `make.go`,
`lookup.go` and the JSON files) were read. The set was committed before any of those were
opened. Its repositories are ones the bench, the demo and the tuning work had not used. It
is reported on its own and is not to be used to tune tools: a failure there is a finding to
file, and a fix to a tool is checked on the tuned set, not by rerunning the held-out one
until it passes. Caveat: the author knew the tuned kinds (`lookup.go`), so the held-out
kinds differ in wording and rule but overlap in idea (a first-added file, a hot file).

What was built: `hard.go` (kinds, questions, truths), the families `hard` and `held_out` in
`Families` (left out of `PickedFamilies`, so `make` never rewrites them), `hard.json`,
`heldout.json`, a `dir` answer field, `peopleArgs` and `peopleTruth` extracted from the
ownership code for reuse, and `hard_test.go` (a hand-checked repository for every kind).
The two new repositories carry lake ids of their own (`01a30000-...c0b2` for cobra, `...a1b3`
for ripgrep); a lake that is to run them must ingest the repositories under those ids.

Estimate, nothing run: 21 questions x 3 tries x 3 arms (files_git, files_git_ahto,
ahto_only) is 189 agent tries: 33 hard and 30 held out per arm, so 99 and 90 over three arms. With two arms it is 126. Earlier lookup runs cost 0.011 to 0.025
USD and about 1.2 tool calls a try; ten-turn hard tries are likely to cost several times
that, so a rough 10 to 25 USD for 189 tries, to be replaced by a measured figure.

Answers as `bench history check` printed them (accepted answer; for authors the winner's
commits and the runner-up's):

| Question | Repo | Accepted |
|---|---|---|
| hard-impact-go-01 `indirectInterface`, src/text/template | go | 29 |
| hard-impact-go-02 `appendFoldedRange`, src/regexp/syntax | go | 16 |
| hard-impact-go-03 `appendEscapedRune`, src/strconv | go | 17 |
| hard-introduced-go-01 "cookiejar: internal error in punycode encoding" | go | ffa0f830 |
| hard-introduced-go-02 "use of builtin %v not in function call" | go | 8c195bdf |
| hard-introduced-tokio-01 "provided length would overflow after adjustment" | tokio | b9db119b |
| hard-who_to_ask-go-01 src/cmd/link (29, 22) | go | cherry mui / cherryyz@google.com |
| hard-who_to_ask-go-02 src/go/types (55, 35) | go | gri@golang.org / robert griesemer |
| hard-who_to_ask-tokio-01 tokio/src/sync (12, 5) | tokio | alice ryhl / aliceryhl@google.com |
| hard-co_change-go-01 src/os/exec (17, 12) | go | src/os |
| hard-co_change-tokio-01 tokio/src/time (49, 39) | tokio | tokio/tests |
| held_out-cobra-01 commits to command.go | cobra | 251 |
| held_out-cobra-02 deletion of command_go120.go | cobra | 40b5bc14 |
| held_out-cobra-03 first path of completions.go | cobra | custom_completions.go |
| held_out-cobra-04 blame of line 101, bash_completionsV2.go | cobra | marc khouzam / marc.khouzam@montreal.ca |
| held_out-cobra-05 people committing since 2026-01-01 | cobra | 5 |
| held_out-ripgrep-01 top file of crates/searcher since 2025-01-01 (9, 7) | ripgrep | crates/searcher/Cargo.toml |
| held_out-ripgrep-02 first commit naming `anyhow` in Cargo.toml | ripgrep | 92c81b12 |
| held_out-ripgrep-03 message with "exorbitant memory usage" | ripgrep | 2a6532ae |
| held_out-ripgrep-04 creation of build.rs | ripgrep | 92dc402f |
| held_out-ripgrep-05 last author of crates/core/flags/mod.rs | ripgrep | andrew gallant / jamslam@gmail.com |

The thinnest margin is held_out-ripgrep-01 (9 against 7).

## MCP protocol revision 2026-07-28 and what happens across a restart (2026-12-07, #1149)

Asked: a local check of a gateway restart (#1149) found that `initialize` answers a
2026-07-28 request with 2025-11-25. Does ahto have to serve 2026-07-28, and what does it
cost not to?

### What the revision changes

Read on 2026-12-07 from the official site: the key changes page
(modelcontextprotocol.io/specification/2026-07-28/changelog), the versioning page and the
backward-compatibility section of "Versioning and Compatibility". The versioning page lists
2026-07-28 as the current revision.

- No handshake and no session. `initialize`, `notifications/initialized`, the
  `Mcp-Session-Id` header and SSE resumability (`Last-Event-ID`) are gone. Every request
  carries `io.modelcontextprotocol/protocolVersion` and `clientCapabilities` in `_meta`, and
  on HTTP the `MCP-Protocol-Version` header plus the new `Mcp-Method` (and `Mcp-Name`) headers.
  A version the server does not speak gets `UnsupportedProtocolVersionError` (-32022) with the
  list of versions it does.
- `server/discover` is a required RPC: supported versions, capabilities, identity.
- `subscriptions/listen` replaces the HTTP GET stream and resource subscriptions; `ping`,
  `logging/setLevel` and roots list-changed notifications are removed; Roots, Sampling and
  Logging are deprecated.
- Every result has `resultType` (`complete` or `input_required`); server-initiated requests
  become multi round-trip requests. Tasks move into an extension.
- List results and `server/discover` carry `ttlMs` and `cacheScope`. Resource-not-found is
  -32602. Tool schemas may use any JSON Schema 2020-12 keyword. Error codes -32020 to -32099
  are reserved for the specification.
- A server may be dual-era: a request with modern `_meta` is served statelessly, an
  `initialize` selects the legacy handshake and is answered with a legacy version.

### What ahto serves today

The answer to `initialize` is not a gap. The spec makes `initialize` a legacy call, and the
Go SDK ahto uses (go-sdk v1.9.0; v1.9.1 was published the same day) caps the answer to it at
2025-11-25 on purpose, even when the client asks for 2026-07-28. A modern client does not
send `initialize`.

Measured on 2026-12-07 on a scratch gateway built from main (loopback, write token sent), with
the modern headers and `_meta`:

| Request | Answer |
|---|---|
| `server/discover` | 200, `supportedVersions` 2026-07-28, 2025-11-25, 2025-06-18, 2025-03-26, 2024-11-05, `resultType` complete, `ttlMs`, `cacheScope`, server identity in `_meta` |
| `tools/list` | 200, `resultType` complete |
| `tools/call source_list_repositories` | 200, `resultType` complete |
| modern `_meta` without the `Mcp-Method` header | 400, code -32020 |
| `_meta` version without the `MCP-Protocol-Version` header | 400, code -32020 |

So ahto is already dual-era on `/mcp`: it is stateless (`Stateless: true`, JSON responses), has
no session to remove, and the SDK supplies `server/discover`, `resultType`, the cache fields
and the header checks. This matches the restart measurement of #1149, where a fresh
connection needed no prior `initialize`.

### What ahto would still need

Nothing to be reachable. To be tidy:

- a test that pins the modern path (`server/discover` and `tools/list` with the headers above
  answer 200), so an SDK change or an ahto middleware cannot drop it unnoticed;
- the mcp docs page saying that both eras are served;
- the SDK bump to v1.9.1, under the usual "latest direct modules" rule;
- a look at `tools/list` order: the revision asks for a deterministic order, which the
  generated catalog gives, but nothing tests it.

Not used: `subscriptions/listen` (ahto sends no list-changed notifications over stateless
HTTP), tasks, multi round-trip requests, `x-mcp-header` tool parameters.

### The risk of not acting

Low. The risk would have been a modern client getting `UnsupportedProtocolVersionError` or a
400 and not falling back; the measurement shows it gets answers. The remaining risks are a
regression nobody sees (no test pins the modern path) and a client that sends `initialize`
asking for 2026-07-28 and treats the 2025-11-25 reply as a refusal; the SDK documents that
reply as the spec's required behaviour, and a modern client would not send `initialize`.
The `/sse` transport (2024-11-05) is deprecated in the spec as of this revision and is kept
for older clients only.

### Recommendation

Do not change the protocol code. Add the pinning test and the docs sentence in a later,
small change, and bump the SDK with the next dependency sweep.

Open decision (owner): whether to keep serving the legacy handshake (and `/sse`) next to the
modern path, or to narrow `ServerOptions.SupportedProtocolVersions` to modern versions at some
date. Recommended: keep both until the spec removes the deprecated features (at least twelve
months after deprecation, per the feature lifecycle policy).

### What a restart shows a client (#1149)

A client that kept a session across a gateway restart sees about 5 s of refused connections,
then answers; the gateway holds no MCP session, so nothing is lost. After the restart
`source_list_repositories` showed `needs_attention_count` 1.

Cause: a repository needs attention when it has no readable snapshot or its newest ended sync
job failed. Sync jobs live in memory, so a restart forgets every job and the count starts from
nothing. The new process also forgets which repositories were checked and found unchanged, so
at start it syncs every repository whose last run is older than its interval. One of those
syncs that fails (a source that is gone, a refused fetch, a network not yet up) is the
repository that needs attention. Reproduced on 2026-12-07 on a scratch gateway with four
small local repositories and a one-minute interval: with the source folder of one removed,
`ok_count` 3 and `needs_attention_count` 1 with that sync's error, and 4 and 0 once the
folder was back and the next sync ran. A restart during an add or a sync left the lake whole
(counts stayed 4 and 0) and the interrupted work was done again by the next process.

What a restart should not cause: a job cut short by the shutdown. The syncer ends such a job as
failed with `ErrStopped`, and a recent change keeps it from setting the retry delay. Two gaps
remained, both inside the stopping process: the cut was only recognised when the error
wrapped `context.Canceled`, but a git child the cancel kills reports its stderr or "signal:
killed" (the logs showed `git version: context canceled` as a plain failure), and
`ListRepositories` counted a job that ended with `ErrStopped` as a failure. Fixed in
`src/syncer/jobs.go` (`stoppedBy`: any error after the syncer's context is done is a stop) and
`src/source/repositories.go` (`lastFailure` skips a stopped job and reads the one before it),
with a test each.

Not settled: which repository needed attention on the local gateway that was measured. The
list of that gateway was not read; the code gives the two ways above, and the first
post-restart sync of that repository is the likely one.

### Restart measurements and the decision on #1149 (2026-12-08)

Asked: what does an MCP client see when the gateway restarts, and does anything have to be
built for it?

Measured on 2026-12-07 on a local gateway in a container (host network, sign-in on), four
restarts with `docker restart -t 10`:

| Check | Result |
|---|---|
| Time from restart command to the first good tool call | about 5.4 s |
| What a client sees meanwhile | one connection reset, then about 5 s of refused connections, then 200 |
| 401 or 503 phase | none; the port goes from refused straight to 200 |
| Session taken before the restart, used after it | accepted, tool call answers |
| Tool call on a fresh connection with no `initialize` | 200 (`tools/list` and `tools/call`); the server is stateless at the MCP layer |
| Real Claude Code client, restart during a 75 s wait between two calls | second call worked without help, no error |
| `initialize` asking for 2024-11-05, 2025-03-26, 2025-06-18, 2025-11-25 | answered with the same version |
| `initialize` asking for 2026-07-28 | answered 2025-11-25 (the SDK caps the legacy handshake there; the modern path is served without `initialize`, see above) |

Not measured: a long-old session, a restart that needs the kill path (stop takes over 10 s),
a recreated container or replaced data volume, whether Claude Code reuses a connection, and
a client that sends `Mcp-Session-Id` (the server never sets one).

Decision (2026-12-08): good enough, close #1149. A restart recovers in about 5 s and clients
carry on, so nothing more is built:

- no `Retry-After` or 503 phase while the gateway starts. The window is short, clients
  already retry, and a phase would add a listener that answers before the gateway is ready;
- no change to the 2025-11-25 answer for a 2026-07-28 `initialize`. That reply is the SDK's
  documented behaviour, and a modern client uses `server/discover` instead.

The pinning test, the docs sentence and the SDK bump listed under "What ahto would still need"
stay optional and are not part of this decision. Revisit if a client is found that fails to
reconnect after a restart.

The `needs_attention_count` of 1 seen after the restart is explained above (a sync of one
repository failing after the restart); it is not a protocol matter.


## A `fix` task family for the bench harness (2026-12-08, issue #1220)

Asked: let `bench history` measure an agent that repairs a real bug, not only one that
answers a history question, so a smaller local model can be compared with the hosted one on
work that has a pass or fail an outside party wrote.

Found (2026-12-08): the harness already has everything but the edit. Tasks are one JSON
family each, `LoadTasks` embeds the files and `selectTasks` drops families that need extra
set-up unless named with `-only`, `Task.Pins`, `mirrorOf`, `cloneAt` and `execute` give the
clone and the run, and `Record.Pass` is the grade. No second runner was needed. A bug fix has
no reply to compare: the grade is a test command, so it cannot go through `GradeReply`.

Decided and built:

- Family `fix` (`src/bench/history/fix.go`, `fix.json`). `Commit` is the parent of the
  upstream fix, `Fix` the fix commit, `Tests` the files the fix commit adds or changes,
  `TestCmd` the command that runs them, `Text` the whole prompt, `Category` one-file,
  multi-file or iterate. Prompts never ask for a test edit.
- Each run works in its own copy of the clean clone (the run changes it), with Edit and Write
  added to the tools the git arms have. After the run, the fix commit's test files are
  written over the copy, so an agent's own version of a test does not count, and `TestCmd`
  runs there. Exit zero is a pass. The copy is removed after the run.
- Fix tasks run only when named with `-only` (a family name or a task id): they need Go and
  Python toolchains and are the only family that edits.
- `bench history run -base-url` points the claude agent at a local server that speaks the
  Anthropic Messages API (llama.cpp's server, Ollama), with `-model` naming its model.
- 12 tasks, picked by hand from three small public repositories (go-humanize, pflag,
  python-humanize): 4 one-file, 4 multi-file, 4 iterate (a first fix is not enough and the
  test shows it). For each, the tests failed at the parent plus the fix's tests, passed at the
  fix, and the whole suite passed at the fix. Dropped: repositories whose fixes touch one file
  only, fixes that need compiled translation catalogues, and very large diffs.
- `repo_id` of a fix task is `owner-name`, not a lake id (those are random per lake). A bench
  lake needs `git/<owner-name>.git`, a bare clone of the public repository, before a run. The
  ahto arm scopes its MCP URL with that value, so it needs the repository crawled under the
  same name.
- `TestCmd` is self-contained. Go tasks run `go test` on the package. Python tasks run
  `SETUPTOOLS_SCM_PRETEND_VERSION=0.0.0 uv run --no-project --python 3.13 --with-editable .
  --with pytest --with freezegun pytest ...`: uv builds a throwaway environment from the
  clone, and the pretend version stands in for the git tags the build would read. The runner
  needs `uv` and a Go toolchain on PATH, nothing else. Checked on 2026-12-08 on one task at
  its fix commit (395 passed).

Tests: `TestGradeFix` (an agent's own copy of a test is overwritten; a wrong edit fails; a
right one passes), `TestSelectTasksFixOptIn`, and the embedded-set checks of the package.
Not run: any model or agent run; this change is code and task data only.

### Fix family, with-ahto arm on a peer (2026-12-09, issue 1220, RFC 0031)

Asked: run the with-ahto arm of the fix family through the dispatch (RFC 0030 chain, RFC 0031 leak
guard) and keep the host run as the without-ahto arm. Found: `DispatchFix` and `CutLake` (issue 1350)
are exactly the pieces; the only missing part was the wiring. Decided: one flag set picks the arm's
place (`-peer`, `-gateway`, `-peer-lake`); `files_git_ahto` goes to the peer, `files_git` stays on the
host, and both grade with `gradeFix`. Built: `setupFixPeer`, `dispatchFix` in `fix.go` and
`fixpeer_test.go`. Not run: any model, peer or server. Revised after review: the peer lake is cut once per task
(its own base, its own lake), so all 12 tasks can run; refusals are recorded as `refused` rows.

## Round 2 of the Qwen4 trial: the plan for the with-ahto arm (2026-12-09, issue #1220)

Plan only. Nothing was run on the build server for this section, and PR #1250 (the `fix` task
family) is not edited. The only things run were read-only on the Mac: `gh api repos/<o>/<r>
--jq .size` for the three repositories and a bare clone of each into a scratch folder,
counted and deleted the same minute.

### Asked

Round 2 of #1220 (owner, 2026-12-08, apr_01M9AY1DAWXTY1TN91J5G0DQSN) wants 12 real fixes graded by
the upstream tests, four models, and two arms: with ahto's MCP tools in the agent's hands and
without. The chain of #1253 is now on main: the pin `?pin=1` (#1295), the `/ahto/` route at the
gate (#1301), a per-run credential read on one repository (#1307), and the opt-in AND rule
(#1313): a run gets MCP only when it asks (`ahto agent run --on <peer> --mcp`) AND the peer has
`agents.claude.sandbox_mcp: true`. This section plans the with-ahto arm on that chain.

### Found (2026-12-09)

1. **The two halves are not joined yet.** #1250 runs `claude` as a host process in a private
   copy of the clone (`runFix`, `src/bench/history/fix.go`), through the bench's own agent
   runner, with the MCP URL of the bench lake. The sandbox chain is reached only by `ahto agent
   run --on <peer> --mcp`. So with-ahto-in-the-microVM needs a bench path that dispatches a
   fix task (clone URL plus commit, `--patch` out) and grades the returned patch with
   `gradeFix` on a clean copy. That is new code and is a follow-up (below); this plan does not
   write it. Until it exists, the arm can be run by hand with the CLI for a smoke test.
2. **#1314 is merged (2026-12-09 09:06 UTC).** The credential ends by itself (ttl = run timeout
   + 2 x 5 min setup + 5 min margin, 25 min at the default timeout). The plan sets the run
   timeout to 20 min, so the ttl is 35 min; the revoke at the run's end stays the first end.
3. **The MCP can show the answer.** The lake of a repository holds its whole history, the fix
   commit included. The agent's `git log`-style tools through the MCP could read the upstream
   fix. The history bench only asks the model, in words, to count nothing newer than the
   pin. For a fix task that is not a fence. Found by reading `run.go` and `task.go` of #1250;
   not yet shown by a run.
4. **What the box has** (from the issue's round 1, 2026-12-08; not re-read today, no ssh):
   48 threads, 247 GB RAM (about 140 GB available), one 16 GB GPU, `/` 105 GB free, a scratch disk
   395 GB free, firecracker 1.18.0 and a rootfs with `claude` already in `/var/lib/ahto`, no
   Go or Python in that rootfs. Models already on the host: Qwen4-35B-A3B Q4_K_M, 3 shards,
   32.9 GB (kept); `qwen3-coder:30b`, 18 GB (Ollama); gpt-oss-20b and gpt-oss-120b in the stopped
   containers `llama-fast` and `llama-deep` (size not recorded in the issue). A microVM is not
   given more than 8192 MiB (`MaxMemMiB`, default 512) and its image is hard-linked into the
   jail when the jail folder is on the same file system, else copied per run
   (`placeImage`, `src/sandbox/firecracker/jail_linux.go`).
5. **Sizes of the task repositories** (2026-12-09, `gh api .size`, then a bare clone):

   | Repository | Tasks | GitHub size | Commits | Objects (bare clone) | Pack |
   |---|---:|---:|---:|---:|---:|
   | dustin/go-humanize | 4 | 131 KB | 175 | 702 | 188 KB |
   | spf13/pflag | 4 | 386 KB | 463 | 1,660 | 501 KB |
   | python-humanize/humanize | 4 | 1,113 KB | 1,128 | 5,983 | 1,328 KB |
   | total | 12 | 1,630 KB | 1,766 | 8,345 | 2.0 MB |

   (`jazzband/python-humanize` named in some links is a 404; the repository is `python-humanize/humanize`.)
   The measured lake cost per million objects is in Study 0007, "The 4 GiB proof redesign":
   2.7 GB crawl only (Linux, 2026-11-24), 4.3 GB with parse (5-repository lake), 11 GB at the
   worst (the run of 2026-12-08, parse in flight). At 11 GB per million objects these three
   repositories are 92 MB. They are the opposite of the problem in #1209.
6. **Toolchains measured on the Mac** (2026-12-09, `du -sh`): the Go 1.27.4 installation 271 MB,
   uv-managed Pythons 143 MB. The rootfs script makes the image ext4 at 1.25 x the tree + 64 MiB
   (`scripts/sandbox-image.sh`), so Go and Python add about 0.5 GB of tree and 0.7 GB of image.

### Decided

**Which peer.** A scratch gateway on the build server, not the demo and not the box's long-lived
gateway. `sandbox_mcp` is a setting of the peer, off by default, and turning it on in a running
gateway is a change to something that serves other people. The scratch gateway has its own
`XDG_DATA_HOME` under `~/scratch/qwen-r2/`, a free loopback port (plain http, which the MCP route
needs), `agents.dispatch.accept: true`, `agents.dispatch.repos` listing the three clone URLs,
the three repositories shared at `run`, `agents.claude.sandbox_mcp: true`,
`agents.claude.timeout: 20m`, and `agents.claude.base_url` the loopback model server. The caller
is the bench process on the same host, with the peer as a loopback peer. The without-ahto arm uses
the same peer and image, the same prompt and limit, and leaves out `--mcp`: by the AND rule that
is the whole difference. The sandbox host helper (root, `sudo ahto sandbox host`) is started and
stopped with an approved ask.

**Sign-in.** On for the first smoke run, so the per-run credential and its revoke are exercised
(`FAILED_PRECONDITION` if the gateway is not plain http loopback). For the long run it stays on
if the loopback test peer can be set up with it; the pin is the only protection when it is off,
which is acceptable for a loopback gateway whose lake holds three public repositories.

**Repositories and tasks.** The 12 tasks of #1250: go-humanize (4), pflag (4), python-humanize
(4); 4 one-file, 4 multi-file, 4 iterate. Toolchains in the image: the pinned Go that the
tasks' `go test` needs and uv with Python 3.13 (what `test_cmd` uses), same image for every
model.

**Leak guard.** The lake of each repository is crawled from a bare mirror cut at the oldest
task commit of that repository (a copy with its refs reset to that commit and
`git gc --prune=now`). The dispatch fetches the task commit from the real clone URL, so the
agent still works on the right tree; only the MCP's history stops before any fix. Verify
with one question through the MCP before the run: `git log` of the repository must not show the
fix commit of any task.

**Runs.** 4 models x 12 tasks x 5 runs = 240 runs in the with-ahto arm (the paired arm without
ahto is another 240, planned the same way). Order: five passes, in each pass the four models
in blocks of 12 tasks, one model on the GPU at a time (Qwen4: `llama-qwen4` kept loaded,
`llama-fast` and `llama-deep` started for their blocks and stopped again, `qwen3-coder:30b`
alone through Ollama). Passes rather than five runs of one model in a row, so a stop at the
deadline leaves complete replicates, not one model unfinished.

**Model endpoint.** `agents.claude.base_url` at the loopback address of the one running server,
`protocol` the Anthropic Messages API. Qwen4: the llama.cpp server of round 1, thinking left
at its default (`--reasoning off` breaks `claude`), the model card's sampling (temperature 1.0,
top_p 0.95, top_k 20) and the best offload of part 1 (`-c 65536 -fa on -t 16 --fit off
-ngl 99`, `-ncmoe` as measured; 30 gave 44 tokens/s and 9.7 GB GPU). The container, port and
exact command line are written into this study when the run starts.

### Budget

| | Budget | How it is made up |
|---|---|---|
| Wall time | 26 h expected, hard stop at 30 h | see below |
| New disk | 6 GB for the job's folder; stop at 6 GB | lake 1 GB, image build 3 GB peak (+0.7 GB kept), run copies and caches 1 GB, records 0.5 GB |
| Free-space floor | stop under 50 GB free on the volume | the job's folder is on a scratch disk (395 GB free on 2026-12-08), not `/` |
| Memory | 77 GB peak (the 120b block), 4 GiB of it the gateway | see "Where the memory peak comes from" |
| New model downloads | 0 GB | all four models are already on the host |

Wall time. Round 1 medians on the easy task were 32 s (gpt-oss-20b), 111 s (120b) and 75 s
(Qwen4 on GPU); qwen3-coder took 476 s on a loaded CPU. The tasks are harder and iterate, so the
plan uses 3 x the median plus 60 s for the microVM start and the grading (assumption, to be
replaced by the first smoke run): 60 runs of 20b is 2.6 h, 120b 6.6 h, Qwen4 4.8 h; qwen3-coder
at 536 s is 8.9 h; sum 22.9 h; 20 model swaps at about 5 min (a 33 GB model loading from page
cache) is 1.7 h; setup and smoke 1.5 h. Total about 26 h. The worst case, every run hitting the
20 min limit, is 80 h, which is why the deadline is enforced by the script and not by the
estimate.

**How the job enforces its own disk budget** (nothing is left to the host's guard, which is
the second line):

1. A watcher inside the runner script, every 30 s: `du -sb` of the job's folder over 6 GB, or
   `df` free bytes of that volume under 50 GB, kills the gateway scope and the model client,
   removes nothing it did not make, and exits non-zero with the figure.
2. The same check before every run, so a run is not started above the budget.
3. A projection stop: after the lake of the first repository is built, the folder size per
   million objects is read; if projecting to the other two repositories passes the budget the
   job stops before crawling them. For these repositories the projection is 92 MB, so a stop here
   means something is wrong, not that the plan is too big.
4. The deadline: the runner stops starting runs after 30 h and reports the runs not made.
5. After a stop or at the end the job deletes its folder, the scratch image copies and the Go
   build cache it made, and stops every process it started (kill and wait in the same script).
   It never touches `~/.local/bin/ahto`, the running demo, or `mise install` in the checkout.


**Where the memory peak comes from.** Models run one at a time, so the peak is the largest block
plus the parts every block has. Figures are from round 1 of the issue (2026-12-08, measured
there, not re-read today; no ssh), at the 64K context round 1 used. The KV cache at that
context was not measured on its own and is inside the resident figures; no model architecture
was read, so it is not computed here.

| Block | Weights and KV, resident | Source |
|---|---:|---|
| gpt-oss-120b (`llama-deep`) | 70 GB | "llama-deep alone has 70 GB resident" |
| Qwen4-35B-A3B | 40 GB (CPU-only; 21 to 37 GB with GPU offload) | round 1 table |
| qwen3-coder:30b (Ollama) | about 20 GB (18 GB file; resident not measured) | assumption |
| gpt-oss-20b (`llama-fast`) | under 14 GB (resident not recorded; GPU 12.1 GB) | assumption |

Peak = 70 (120b) + 2.1 (one microVM, 2048 MiB plus the jail's 128 MiB) + 4 (scratch gateway scope)
+ 1 (bench, `go test`, uv) = **77 GB**; the Qwen4 block is 47 GB. If `llama-qwen4` stays loaded (owner, E of the round 2 text)
while another block runs, add 21 to 40 GB: 98 to 117 GB. The plan therefore stops
`llama-qwen4` for the 120b block, or does not run that block while it is up.

**What it competes with** (read from `deploy/ansible` defaults and Study 0007; the running
processes were not inspected):

- the demo's `ahto.service`: `ahto_memory_max` 10G, `ahto_query_memory` 4GB, `ahto_cpu_weight`
  50; the scratch gateway must not take its CPU, so the runner is started under a lower weight;
- the demo's timers, each with its own cap: `ahto-advisories` every 6 h (3G), `ahto-speed`
  03:30 UTC (5G), `ahto-bundle` 04:30 (3G), `ahto-bench` 04:30 (3G, off by default),
  `ahto-self-review` 05:30 and `ahto-apt-probe` 06:00 (both off); worst overlap 10 + 5 + 3 + 3
  = 21 GB;
- on 2026-12-08 the box showed 110 GB used of 247 GB, 140 GB available, swap full, with
  `llama-deep` (70 GB) and a Linux crawl (3.7 GB) running; `llama-embed` stays up and the
  InOrbit model service tiers (fast, deep) have no model while their containers are stopped;
- the one 16 GB GPU, which a block needs alone, and 8 physical CPU threads to leave free.

Peak 77 GB plus the demo's 21 GB is 98 GB against 140 GB available with `llama-deep` running
(more with it stopped), so it fits; the unknown is the other tenants, so the runner also stops
when `MemAvailable` falls under 30 GB.

**Order of events.** #1347 (the dispatch path and the mirror cut) was closed on 2026-12-09 at
09:05 UTC; that work is in PR 1250 (`DispatchFix`, `CutLake`). The run waits on PR 1250. No ask
is filed before it is merged, and the smoke run is part of that ask.

### Not decided here, needs the owner or an approved ask

This is longer than 15 minutes and needs a sandbox host started with sudo, so it needs an
approved ask that states the budget above; the smoke run (one task, one model, sign-in on,
inside 15 minutes and 2 GB) is the first step of that ask. Which of the two arms is run first
is not decided; the plan costs both.

### Follow-ups

- A bench path that runs a `fix` task through the dispatch (`--on <peer> --mcp`, `--patch`)
  and grades the patch with `gradeFix`; without it the with-ahto arm in the microVM cannot be
  scripted (filed as a new issue with this PR).
- The leak guard of finding 3 as a bench setting, not a manual step.

- 2026-12-11: the example repository's name was replaced by a neutral one; measured numbers unchanged.
