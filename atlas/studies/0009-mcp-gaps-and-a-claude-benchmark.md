---
kind: study
number: 9
title: MCP gaps and a Claude benchmark
status: running
date: 2026-11-25
public: false
summary: "Claude with only the ahto MCP answered 8 of 8 repository questions but took 4x the time and 2x the cost of file tools; file text, short ids, owner/name lookup, a schema tool and a read-only query cut its time 32% and cost 20%, and a diff tool and when-to-use hints come next."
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
  peerdns/peerd), each with regexes the answer must match:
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

## Not done

- Gap 2 (a diff or range tool), gap 5 (a byte cap on collected streams and one copy of
  each answer), gap 7 (a syntax outline), gap 8 ("when to use" lines in the proto
  comments) and gap 9 (folding the duplicate tools).
- Arm B's escape attempts: the tools cannot stop a model from trying `git clone`; the
  permission layer does. A server-side note in the MCP instructions ("everything is here,
  do not clone") is a cheap try for the next chunk.
- More than one run per task and arm.
