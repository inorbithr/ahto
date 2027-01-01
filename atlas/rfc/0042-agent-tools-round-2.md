---
kind: rfc
number: 42
title: "Agent tools, round 2: one call before a change, faster than git"
status: accepted
date: 2026-12-02
public: false
summary: "Coding agents ask the same few questions before every change: what is this symbol, what changes with it, which security fixes touched it, which tests to run, what happened since a commit. Study 0031 lists them as G19 to G25 and the duplicated co-change as D9. Chunk 1 answers G19 for a symbol: explain_symbol gains co_change and security sections, impact and explain_symbol share one co-change query, and both answer from a cache after the first call. Warm calls take about 3 µs; cold calls beat git log on the same mirror by about 2x for explain_symbol and 1.3x for impact. The later chunks take paths, tests to run, history since a commit, commit bodies, own runs and edit scope."
---

# Agent tools, round 2: one call before a change, faster than git

## Problem

A coding agent that is about to change a symbol asks a short list of questions every time.
What is it, who calls it, which tests reach it, which files usually change with it, did a
security fix ever touch it, which tests should it run, what changed since its last look,
and why does this line exist. Study 0031 measured ahto against plain git and recorded the
questions it cannot yet answer in one call (read on main at 5b28328, 2026-12-02):

| Id | Gap |
|---|---|
| G19 | `explain_symbol` has no co-change or security section, and takes a symbol, not a path |
| G20 | the tools list test files, not which tests to run; `ahto check plan` takes no changed paths |
| G21 | `since` on the history routes is a time only, not a commit or tag |
| G22 | the history section has commit subjects, not bodies |
| G23 | an agent cannot read its own earlier runs |
| G24 | a run cannot be held to the paths it said it would change |
| G25 | no sandbox provider sets `Capabilities.Snapshot` |
| D9 | co-change is computed twice: `co_changes` over all non-merge commits, `impact` inline over the first-parent history |

Each answer must also be cheaper than asking git. An agent that gets a slower answer from
ahto than from `git log` stops calling ahto.

## Proposal

Build in chunks, one PR each, in the study's benefit-for-cost order. Every chunk adds its
tests, a mutation table, and a benchmark against the git command it replaces.

1. **G19 for a symbol, D9, and the speed floor** (this record's first build, below).
2. **G19 for a path:** `explain_path`, the same sections for a file.
3. **G21 and G22 (done 2026-12-03):** `changes_since` takes a commit or tag; the history section carries the body.
4. **G20:** `relevant_tests` names packages and tests, and `ahto check affected` runs them. (done 2026-12-03)
5. **G23:** a caller reads its own runs; admins still read everyone's. (done 2026-12-03)
6. **G24:** a run declares its edit paths, and a patch outside them is refused. (done 2026-12-03)
7. **G25** waits for a sandbox provider that can snapshot (RFC 0028).

Cross-repository answers come after all of these.

## Chunk 1: what was built

### explain_symbol gains two sections

- **`co_change`** lists the files most often changed in the commits that changed the
  symbol's file, apart from that file itself. The co-changes are counted over the whole
  first-parent history, not only the commits under the path where the definition was found.
- **`security`** lists the CVE or GHSA fix commits among the commits that changed the
  symbol's file. It reuses the query behind `security_fix_commits`, now `fixesSQL(commits)`
  in `src/source/builtins.go`, which takes the commits to look in. Its names start with
  `fx_`, so it sits inside the agent query without name clashes.

A symbol call that the tree does not define still answers one `not_found` row.

### D9: one co-change query for the agent tools

`query.CoChangeSQL(changes, touched, exclude)` in `src/query/browse.go` is the single
first-parent co-change query. The File view, `impact` and `explain_symbol` all call it, so
they cannot disagree. `query.CoChangesQuery`, behind the `co_changes` built-in, stays
separate on purpose. It answers what `git log --no-merges --full-diff` answers, and the
History bench checks it against git, so it is a different question, not a duplicate.

### Speed: the cold path

Profiles (pprof, CPU and allocations, `GOMAXPROCS=1`) showed that a cold call is
DuckDB-bound and Go is about 5% of the CPU. The Go-side wins were the round trips that
ran before every query:

- **Per-Repo memos** (`src/query/browse.go`, `src/query/find.go`) keep the head by
  kind, the tree of a commit, and whether `tree_files` has a root tree. Each was a DuckDB
  round trip of 1 to 3 ms before every agent tool's query. They are LRUs (head 2, the
  commit trees and the root-tree checks 4096 each, `lookEntries`) and never keep an error. A snapshot does not change under a Repo, so the memos
  need no invalidation.
- **Declaration lines** come from `query.DeclLineSQL`, the one expression every
  declaration view uses. A grouped join over the definitions' blobs was tried first; an
  interleaved A/B under load showed no difference (explain cold 43 to 60 ms either way,
  impact 25 to 34 ms), so the duplicate was folded instead of kept.

These levers were measured and gave nothing, so they were dropped: prepared statements
with `EXECUTE`, splitting the `UNION ALL`, `MATERIALIZED` CTEs, and compacting the lake
first.

### Speed: the warm path

- **The pure built-in cache.** `explain_symbol` and `impact` are `Pure`. A call at a full
  commit id is keyed by name, repository, commit and sorted args, and is answered from an
  LRU of 256 entries.
- **The run log is written behind the answer.** Before this change, a warm call spent
  7.5 to 12.7 ms writing its run record. The record is now queued and flushed every
  100 ms, and `Close` flushes what is left, so `ahto serve` loses nothing when it stops.
  `Close` does not wait for built-in calls still running, so it also puts the log in a
  closed mode: a run added after that is written before `add` returns. A call that ends
  during shutdown keeps its run (review finding, fixed before merge).
- **Advisories invalidate the right answers.** `explain_symbol` reads advisories in its
  `security` section, so a commit-only key would serve a stale answer after an advisory
  sync. `function.Builtin` gains `Version func() string`. When it is set, its value joins
  the cache key. explain_symbol's Version is the hash of the advisory, KEV and EPSS file
  paths in force (`feedsOf`, the same value that keys the security analysis cache), so
  each sync starts a new key. The key is computed before the call takes its lake state.
  States only move forward, so the data under a key is never older than the key's version.
  `impact` reads no advisories and keeps a commit-only key.

### Benchmarks

`mise run bench:agent` runs `src/source/agenttools_bench_test.go` with `-benchmem`,
`-count 5` and `GOMAXPROCS=1`. Each benchmark is measured three ways: a cold call (cache
off), a warm call, and the git command that answers the same question on the same
repository. Each cell gives the range over a `-count 3` run on main after PR 312, which adds a
no-match hint to every explain_symbol query (2026-12-02, Apple silicon, one core). The
first cold run of each set also pays DuckDB's warm-up and is listed apart:

| Benchmark | Cold | Warm | git |
|---|---|---|---|
| explain_symbol, time | 41.0 to 43.4 ms (first run 50.7 ms) | 2.6 to 3.3 µs | 79.0 to 82.6 ms |
| explain_symbol, allocs | 398 to 431 (first run 589) | 37 | about 1015 |
| explain_symbol, bytes | 89 to 100 KB (first run 817 KB) | 2961 B | about 235 KB |
| impact, time | 24.7 to 26.0 ms (first run 33.7 ms) | 2.4 to 2.6 µs | 36.1 to 36.8 ms |
| impact, allocs | 333 to 349 (first run 411) | 36 | about 507 |

Before the rebase onto PR 312, a cold explain_symbol took 36.7 to 39.9 ms; the no-match
hint costs about 4 ms on a cold call and nothing on a warm one.

For explain_symbol, git runs `log` for the history and the co-changes plus `grep` for the
callers. A cold explain_symbol call answers more than that and still takes about half
the time.

### Proof

Each change was broken on purpose and a test caught it:

| Mutation | Caught by |
|---|---|
| `Close` does not flush | `TestRunsOutlastRestart` |
| `add` ignores a closed log | `TestRunsKeptDuringClose` |
| `Close` flushes without closing the log | `TestRunsKeptDuringClose` |
| `Remove` keeps the pending write | `TestRunLogWritesBehind` |
| The head memo keeps errors | `TestRepoKeepsLookups` |
| No commit-tree memo | `TestRepoKeepsLookups` |
| `sc` counts commits that only touched the file | `TestAgentTools` |
| Co-change counted over the path, not the whole history | `TestAgentTools` |
| Co-change keeps the definition's own file | `TestAgentTools` |
| No security section | `TestAgentTools` |
| A call via an import ranked as by-name | `TestAgentTools` |
| `line` ignores the doc comment | `TestAgentTools` |
| `impact` keeps callers in changed files | `TestAgentTools` |
| `cacheKey` ignores Version | `TestBuiltinCacheVersion` |
| explain_symbol has no Version | `TestSecurityRoutes` |

`TestAgentTools` runs on a crawled and parsed repository (`crawlParsed` in
`src/source/source_test.go`), the same way `ahto crawl` builds one, so the symbol tools
have real definitions to answer.

## Chunk 2 and the tool side of chunk 4: what was built

### Asked (owner, 2026-12-02)

Four answers an agent should get in one call instead of a chain of git commands: why code
is as it is (`explain_change`), what a change reaches and which tests prove it (`impact`
plus `relevant_tests`), who works across several repositories (`shared_authors`), and who
alone owns a file. The `ahto-mcp` skill and the `AGENTS.md` summary say to use these
before `git log`, `git blame`, `grep -r` or `find`.

### Found

- `impact` took only a diff or `paths` from a commit. An agent that has a symbol's name
  or a folder had to make a diff first.
- Ownership by file already exists: `lone_maintainer` takes `path`. Nothing new was
  needed there; the skill now points at it.
- No built-in looked across repositories. `repo_commits` maps each listed repository to
  its commits and `commits` holds the authors once for the whole lake, so one query
  answers it.
- `runBuiltin` and the new cross-repository query both admit a query, open an engine and
  hold it until the reader is released. That was one function's body, so it became
  `heldQuery` in `src/source/runs.go` and both use it.
- `authorKey` in `src/query` (email, else name) was private; `shared_authors` needs the
  same key, so it is exported as `query.AuthorKeySQL` instead of copied.

### Decided and built

- **One change builder** in `src/source/agenttools.go` turns a diff, `paths`, a `name` or
  a `path` into the changed symbols and files. `impact`, `relevant_tests` and
  `explain_change` all start from it. An unknown name or path answers one `not_found`
  row, so an agent never reads an empty answer as "nothing depends on this".
- **`relevant_tests`** gives each test file and test with its `go test` command:
  `-run '^TestX$'` for a test function, the package alone for a test file with no single
  test. Since 2026-12-04 Rust and JS/TS rows carry a command too (see the status log). `ahto check --affected` (running them) stays in chunk 4 on the peer's side.
- **`explain_change`** gives a symbol's definition, and for a symbol or a path the
  commits that changed it and its owners; for a diff, the same per touched symbol and
  file. Emails are hidden.
- **`shared_authors`** (`src/source/repositories.go`) counts, per author key, the listed
  repositories and distinct commits; `repository` keeps the people who touched that one.
  A fork shares its parent's commits, so a fork counts as a second repository; the
  description says so.
- The skill gains a substitution table (git command to ahto tool) and the rule that the
  shell is for build, test, format and edits.

### Proof

| Mutation | Caught by |
|---|---|
| `shared_authors` keeps authors of one repository | `TestSharedAuthors` |
| `shared_authors` shows a name that is an email address | `TestSharedAuthors` |
| `shared_authors` ignores `repository` | `TestSharedAuthors` |
| `relevant_tests` drops `-run` from the command | `TestAgentTools` |

The email mutation first survived: the test's names held no address. One author's git
name is now an address, which happens when `user.name` is unset.

Speed on the generated benchmark repository (`BenchmarkAgentChange`, Apple M-series,
2026-12-02): `explain_change` for one function takes 50 ms cold and 3 µs from the cache;
`git log -L` plus `git blame -L` for the same answer take 43 ms. The cold call is slower
than git by 7 ms but answers owners and history in one call with emails hidden. The
three benchmarks now share one helper (`benchArms`) instead of three copies of the same
arms.

## Tool schemas: required, enum names, outputSchema (issue 299)

### Asked (issue 299, 2026-12-02)

`tools/list` lacked `required`, parameter descriptions and `outputSchema`, and the enums
disagreed with what the server accepts.

### Found

Measured over all 135 catalog tools (`TestMCPToolSchemas`), before and after:

| | before | after |
|---|---|---|
| tools with `required` | 8 | 42 |
| full list | 160,955 B | 189,509 B |
| brief list (default) | 58,189 B | 63,471 B |
| tools with `outputSchema` | 0 | 26 (full list only) |

- The full schema already held a description for every proto field with a comment (703
  arguments); the brief list dropped them all.
- Enums listed `TASK_STATE_DOING`; `enumValue` also takes `doing`, `depends_on`, singular
  or plural, any case.
- A tool with an outputSchema must send structuredContent, which doubles the answer. The
  answer-size work is on another branch, so the brief list keeps text only.

### Decided and built

ADR 0039. REQUIRED added to the request fields of the task, function, agent, debug,
decide and source services (generated Go and descriptor regenerated). Short enum names in
the input schema. The brief list keeps a first sentence for required and enum arguments
(reusing `firstSentence`, the text describe_tools returns). `transcode.OutputSchema`
and `structuredResult` give the task and function tools their outputSchema in the full
list. The brief list grew 5.3 KB (9 percent) and the full list 28.5 KB; the full growth is
the schemas and the doubled enum lists.

### Not done

The default brief list has no outputSchema (kept on purpose, see the 2026-12-02 Built note below).

## The core list is the default (2026-12-03, ADR 0059)

A bare `/mcp` and stdio list the 9 core tools and `describe_tools`; `?tools=all` (or
`protocol.mcp.default_tools: all`) lists every tool. Every tool that `allow` and `deny`
keep is callable by name from any list, and `describe_tools` with no names names them all.
Measured on a local gateway (main `67635030`, every backend loaded): the bare `/mcp` was 114
tools, 60,411 B of `tools/list` and 4,646 B of instructions; the core list is 9 tools,
5,687 B and 232 B, plus `describe_tools`.

## Proposed, not decided: members start runs (2026-12-04)

Status: **proposed**. Letting a member start a run is a security change, so the owner decides
it. Nothing below is built.

### Found

- Today every `AgentService` method, starting and cancelling a run included, is admin only
  (`adminOnly` in `src/identity/authorize.go`). Chunk 5 (G23) let a member *read* the runs
  they started; it did not let them start one.
- `runs.started_by` (migration 00013) already records who started a run, so an owner check on
  start and cancel needs no new column.
- A run already carries the limits a member's run would need: `MaxTurns` (0 means no limit for
  claude, `src/agent/agent.go`), `egress_hosts` and, since chunk 6, `edit_paths`.

### Proposed rules

1. Identity must be on. The caller is a member by `identity.Standing`; a node with identity off
   keeps today's behaviour (every caller is admin).
2. A member's run goes to a peer sandbox only, never to the serving node's own workspace.
3. `started_by` is the caller. Cancel takes the same check: a member cancels only their own
   runs; an admin cancels any run.
4. Each person has a concurrency cap and a budget.
5. A member's run must set `max_turns` and give non-empty `egress_hosts` and `edit_paths`; a
   request without them is refused before dispatch.

### Open before a decision

- The cap and budget numbers, and where they are configured.
- Whether a member may pick the peer, or the node picks one.
- The threat model: what a member's run can reach through the peer, and what the audit log
  records for it.

## Alternatives considered

- **Give `CoChangesQuery` a form over a set of paths** (the study's first suggestion).
  This was rejected because the two queries answer different questions (first-parent
  history against git's `--no-merges --full-diff`). Merging them would break either the
  git parity bench or what `impact` already answers.
- **Mark explain_symbol impure.** This is correct but slow: every call would be cold,
  about 42 ms instead of 3 µs. A Version keeps the cache and stays correct.
- **Clear the cache on every sync.** This needs a hook from the security syncer into the
  function server. It would also drop `impact` answers that no sync can change.

## Trade-offs

- The memos and the cache hold memory: at most 256 answers per built-in server, and per
  repository 2 heads and 4096 entries in each of the two lookup memos.
- A run record can arrive up to 100 ms after its answer. A reader that lists runs right
  after a call may miss the newest one for that long.

## Follow-ups

- `security_fix_commits` and `known_exploited_fixes` can become `Pure` with the same
  Version.
- Chunks 2 to 6 as listed under Proposal. ahto builds chunk 2 and the tool side of
  chunk 4 (with impact by symbol, a cross-repository shared-authors answer and a
  lone-maintainer path filter); chunks 3, 5 and 6 and the runner of chunk 4 followed on this side.
- `ahto check affected` takes the repository from `--repo` when the lake holds several; it
  could infer it from the working tree's remote.

## Status log

- 2026-12-02: proposed. ahto agreed to chunk 1 and to number 42, folding into what
  exists. Chunk 1 built.
- 2026-12-02: review held chunk 1 on runs lost during `Close`; fixed with the closed
  mode and a test. `addSymbols` folded onto `query.DeclLineSQL`. In study 0031, D9 is
  fixed by the one co-change query and G19 is partly done. Chunk split agreed: 2 and 4 with ahto, 3, 5 and 6 here.
- 2026-12-02: chunk 2 and the tool side of chunk 4 built: `impact` by name or path,
  `relevant_tests`, `explain_change`, `shared_authors`; the skill says ahto first.
- 2026-12-02: issue #336 (three gaps found while using the tools on this repository),
  fixed in one change.
  - Per-call time. The gateway's `call` log line already carried the time as
    `duration`, and that field is unchanged. Every run record already stored
    `duration_ms`; the shortened MCP answer of `function_call`
    dropped it, so it now returns `run.duration_ms` next to the run id (a run without
    an id still returns no `run`). Arguments and headers are still never logged.
    Test: `TestMCPRowsRun`.
  - Code on other branches. The lake crawls only the default branch unless the
    repository was added with `branches` or `all_branches`; `commit_oid` reads only
    crawled refs or commits and answers `not_found` for the rest (checked live: a
    local branch name was refused with "was not crawled"). Nothing was wrong in the
    read, so only the wording changed: the `not_found` row of `explain_symbol` now
    names the 12-character commit it read, says other branches were not read and
    says how to read one (crawl it, then pass `commit_oid`). Test: `TestAgentTools`.
    Not built: indexing local branches and worktrees by default. It would need a
    crawl of all local refs, worktree discovery, a decision on uncommitted files
    (they are not in the lake), a refresh when a branch moves, and a `commit_oid`
    default that follows the checked-out ref.
  - `impact` test list. Tests now come ordered with the ones that reach a changed
    symbol first (detail such as "calls fit, uses Truncated" kept) and the
    same-directory-only ones after them; `args.tests=direct` drops those. Live, on
    `src/protocol/mcpsize.go` the 19 listed tests start with `mcprows_test.go`,
    `mcpsize_test.go` and `protocol_test.go`; with `tests=direct` only those three
    remain. Test: `TestAgentTools`.
- 2026-12-02: issue 299 built: required on 42 tools, short enum names, outputSchema on 26 tools in the full list (ADR 0039).
- 2026-12-02: issue 378 built: the source tests and the MCP benchmark build their gateway with one helper (`gatewayURL`) and open MCP sessions with one helper (`mcpSession`), and the protocol tests list tools through one helper (`listTools`, which `toolNames` uses). A new option or header now reaches every caller. No product code changed.
- 2026-12-02: issues 299 and 377 built: every tool in the full list now has an outputSchema, built by `transcode.OutputSchema`: streaming tools give `items`, `truncated`, `reason` (what `Collected` answers), and `function_call`/`function_test` give `columns` and `rows` as MCP answers them, lists of values, where it used to describe the REST column layout. The brief default stays text only, because outputSchemas would take it from 64.7 KB to 179.6 KB and structuredContent would double each answer; the full list grew from 189.5 KB to 281 KB. `TestMCPStructuredContent` calls a unary read, a server stream and `function_call` over MCP and validates each structuredContent against its own outputSchema. Found on main: `required`, parameter descriptions and short enums were already done by issue 299 (ADR 0039).
- 2026-12-02: issue 385 built: `src/testmcp.Session` is the one streamable-HTTP MCP client for tests; the source, protocol (`connectTo`, the rate-limit test) and function tests use it. Clients with other transports (stdio, SSE) or custom methods keep their own setup.
- 2026-12-03: issues 387 and 388 built. 387: `?tools=schema` is the opt-in brief list with every tool's outputSchema (`briefToolOut`, one more token of `requestView`, no second tool table); its calls send structuredContent. Measured 2026-12-03 over the catalog: brief 64,739 B, brief with outputSchemas 180,437 B, full 282,038 B. The default brief stays at 64,739 B and sends each answer once; a validating client asks for `?tools=schema` or calls `describe_tools`. Chosen over a per-tool schema reference because a client validates against the schema the list gives it, and a reference it must resolve is not that. 388: the rows of `function_call`, `function_test` and `source_run_query` are lists of cells (a cell is any JSON value), `columns` are strings, and the run of the function tools is an object of `id`, `duration_ms` and `status` only (`mcpRowsSchema`). Tests: `TestMCPStructuredContent` (validates the answers of the full, schema and brief lists), `TestMCPRowsSchemaTyped`, `TestMCPToolSchemas`.
- 2026-12-03: chunk 3 built (G21, G22). Design: `changes_since` is a pure built-in (cached per repo, commit, args and snapshot). `rev` is resolved by `Repo.At` (ref, tag, full or short id; an unknown rev names itself). The commits are the in-memory `walked` list less those reachable from `rev` (`walkedSince`), merges left out, then one SQL (`SinceQuery`) joins files and bodies for the kept ids only. `hot_files` takes the same rev as `since` (a number or RFC 3339 is still a time). Bodies come from one shared `BodySQL` (after the first line, trimmed, emails hidden, 2 KiB cap marked `…`); the explain sections cut it to 300 characters. The body is joined from `h`'s commit set, not from `x`: a first version read `x` twice and made explain_symbol cold 2.5 to 3 times slower (210 to 366 ms against 75 to 91 ms), so it was changed. Bench (Apple M4 Pro, GOMAXPROCS=1, -count 3, rev = HEAD~300): changes_since cold 39 to 51 ms, warm 14 to 20 us (3 KB, 38 allocs), git log 71 to 115 ms; explain_symbol cold 46 to 53 ms after, 75 to 91 ms before. Mutations, each caught: not-set dropped, merges kept, path filter dropped, body cap dropped, body trim dropped, email hiding dropped, limit dropped, unknown rev ignored, time read as rev, explain body dropped, symbol_history body blank, explain_change history body dropped (TestChangesSince, TestHistoryBodies). One time parser (`parseTime`) now reads `since` and `until` for both `rangeParams` and `hot_files`, where there were two. Activity, heatmap and the HTTP routes stay time-only.
- 2026-12-03: PR 471 (kept work from perf/bench-beat-git) taken to the finish line. Asked: finish or close the orphaned branch, 80+ commits behind main. Found: main already had the answer pruning of this branch's second commit (null, empty string, false and unspecified enums left out, in `prune`, PR 354 and after) and the typed rows answers, so on the merge main's `prune`, `TestPrune` and row-answer tests were kept and the branch's false-only version dropped; the schema view (`?tools=schema`, PR 445) and the branch's `?tools=core` coexist in `requestView` and `fill` (core is applied to the tool, schema picks the call). PR 466 (in-memory code search index) merged first; it touches `source/search.go`, and the branch's search limits (a limit over 100 is 100, a timeout over 10 s is 10 s, 2 s when unset) merged without conflict beside it. Kept: the `?tools=core` view (8 tools, short instructions and notes, no describe_tools); `head_commits` and a warmed `head_reach` with a cached default branch (`query/heads.go`), so a count over the default branch needs no `repo_commits` filter; `source_get_schema` with several tables comma separated; `source_get_blame` authors_only with `limit` and `authors_total`; the no-repository error names up to 20 repositories; `paging.Size` takes a size over the maximum as the maximum (AIP-158, ADR 0004 revised); `deps.Counts` for the bench's direct and indirect counts; `function` resolves a commit given without its repository; the bench's ahto arms use the core view and the both-arm prompt (the wip commit is finished: its test `TestArmsAhtoTools` passes and no wip remains in code). Measured 2026-12-03 over the test catalog (tools/list JSON bytes plus instructions): default brief 19,934 B and 3,856 B of instructions on main, 19,992 B and 4,352 B here (the instructions grew by the head_commits and multi-table schema lines); `?tools=core` is new: 8 tools, 4,433 B and 232 B of instructions, 4.7 KB against 24.3 KB for the brief list, 80 percent less. The warm `head_reach` speed-up was not benchmarked; its tests prove the result, not the time.
- 2026-12-03: PR 471 review round (HOLD, nine fixes). (1) Docs: `?tools=core` in docs/gateway.md (9 tools, no describe_tools, about 4.4 KB against 24.3 KB, combines with `schema` and groups), the head form in docs/querying.md. (2) Blame `limit`: 0 means every author on gRPC and REST, as before; the default of 10 is applied only in the MCP layer (`mcpDefaults`, set after decode for `authors_only` with no limit); `authors_total` is always set. Tests: `TestBlameAuthorsLimit` (12 authors, limits 0, 3, 50), `TestMCPBlameDefault`. (3) One implementation: `head_commits` is gone, folded into `commits_of` as an overload, `commits_of(repo, 'head')`, backed by `head_reach`. DuckDB keeps only the last of separate CREATE MACRO statements of one name, so both forms are one statement. Both forms resolve the argument through `headRepoID` (the `repo_arg` table for the one-argument form), so `commits_of` now also takes a display name or owner/name. `commits_of(NULL, 'head')` is every repository. The "possible overlap" note of the first round is resolved. (4) The literal-argument parse requires `)` right after the closing quote, and a mode other than 'head' is an invalid-argument error; `'a' || x` and `'a'||'b'` fall back to filling every repository, and never fill only 'a' (`TestRepoArgs`). (5) An ambiguous name is `crawl.ErrAmbiguousName`, surfaced as `query.ErrInvalid`, in both forms (`TestCommitsOfAmbiguousName`). (6) Warming only repositories whose refs changed was not small: each lake state has a fresh engine, so it means moving rows between DuckDB instances; filed as issue 517 (priority/p3, area/core). (7) `TestHeadReachConcurrent`: four goroutines, one fill, run with -race. (8) `source_get_schema` dedupes table names and names only the missing fn_ tables (`TestGetSchema`, `TestGetSchemaMissingFunctionTables`). (9) Tests for the claims with none: `TestResolveCommitWithoutRepository` (function), blame limit and `authors_total` above; `deps.Counts` is covered by the existing `TestCounts`.
- 2026-12-03: chunk 6 (G24) built: `repeated string edit_paths` on `RunRequest` and `AskRequest`, `--edit-path` on `ahto agent run`, `workspace.Scope` (`ParseScope`, `Allows`, `Outside`) and `workspace.ApplyIn`; `Apply` is `ApplyIn` with an empty scope. Design: the one existing `checkPath` validates declared paths (no second path checker); the scope test runs inside `check` on the set of changed paths, which already holds both sides of a rename, after the patch is applied to the throwaway index and before checkout, so a refusal writes nothing; the match is O(paths) with a slash boundary, no globbing. The server records the paths outside the declaration as a `refused_paths` run event when the patch arrives (the list is marked not checked when its cap cut it); the CLI apply enforces. Tests: scope and `ApplyIn` cases (inside, outside, prefix boundary, rename, delete, unchanged state), run events, dispatch and service refusals, CLI flag, `BenchmarkScopeOutside` (4 declared paths against 1,000 changed: 3.47 to 3.52 µs, 80 B, 3 allocs, one core, Apple silicon). A dispatched run declares at most 64 edit paths (`MaxEditPaths`, beside `MaxEgressHosts`), because each changed path is checked against every declared one. 12 mutations, all caught: the slash boundary dropped, the scope skipped in `check`, the old side of a rename or a delete not checked, `checkPath` skipped in `ParseScope`, an empty scope refusing everything (caught only by `TestParseScopeRefuses`, since `Outside` returns early on an empty scope), a trailing slash kept, `refusePaths` not called, dispatch skipping the edit-path check, dispatch dropping the cap, `--apply` ignoring the scope, a local run accepting `edit_paths`, and `Allows` always true. Not yet: the serving peer records but does not enforce, because the workspace has no server-side apply (RFC 0023).
- 2026-12-03: chunk 5 (G23) built. `runs.started_by` (migration 00013, nullable, no backfill) holds the gateway's `ahto-person`, set in `agent.begin` for all three run paths; `runs.peer` is the holder peer, not the caller, so it could not serve. `identity.Standing` returns (person, admin) and `Recheck` is built on it; the run table's admit func now returns (person, admin, err). `run_changes` and `run_summary` let a member through with `started_by = ?` as a bound parameter; every other caller (`RunQuery`, `StreamQuery`, worker run views) keeps the admin-only `admitRuns`. Another person's run_id, and a row with NULL `started_by`, answer the same not_found row as a missing id; identity off is unchanged. Tests: `TestRunBuiltinsOfAMember` (admin sees all, member own only, same not_found rows, no runs gives empty and no error, NULL hidden, SQL refused, identity off), `TestRunStartedBy`, `TestRecheck` (Standing), `TestDispatchTwoPeers` (begin records the person). Mutations, each caught: owner filter dropped in run_summary and in run_changes, member treated as admin, owner bound to a constant, NULL shown to members, SQL path opened to members (all `TestRunBuiltinsOfAMember`); begin not recording the person (`TestDispatchTwoPeers`); Standing reporting a member as admin (`TestRecheck`); store dropping started_by (`TestRunStartedBy`). `BenchmarkRunBuiltins` (2,000 runs over four people, `-count 3`, `GOMAXPROCS=1`): run_summary 10.0 to 11.4 ms as admin and 10.1 to 10.3 ms as a member; run_changes 11.9 to 12.2 ms as admin and 11.7 to 12.7 ms as a member. The owner filter costs no measurable time and about 12 allocations (the bound parameter) out of 40,000 to 69,000 per call.
- 2026-12-03: chunk 4's runner (G20) built: `ahto check affected`, a subcommand of `ahto check` (the flag form `--affected` would have clashed with `check`'s own flag parsing, which reads flags before names). Design: `src/check` reads the change and plans the jobs, and asks the lake nothing itself; the CLI calls `relevant_tests` at the merge base through the same backends as `function call`, so there is no second walker and no second test finder. `Repo.Change` reads the merge base, then a `-U0` diff (renames as a delete and an add), the changed names and the untracked files; the three reads are independent and run at once (`errgroup`, already a dependency). `PlanTests` groups Go hits per package in the module holding it (the nearest `go.mod`), one `go test ./pkg -run '^(A|B)$'` each, runs a package whole when a hit or a changed test file asks for it, and groups pytest ids into one `pytest`; `not_found` rows and test files gone from the working tree become notes. Jobs run through the existing `RunJobs` with the check environment; `Job.Line` prints them for `-n`. Limits: a diff with more hunks than `source.MaxImpactRanges` (now exported) is sent as its paths; more files than that, or as many hits as `function.MaxBuiltinRows`, is refused. Tests: `TestPlanTests`, `TestJobLine`, `TestChange`, `TestCheckAffected` (the real CLI against a crawled lake: dry run, a pass, a failure exits 1), `TestChangeArgs`. 12 mutations, all caught: a changed test file not run whole, `-run` names unsorted, a nested `go.mod` ignored, `not_found` notes dropped, gone test files planned, a whole file not winning over its tests (`TestPlanTests`); shell quoting off (`TestJobLine`); renames read as renames, untracked files dropped (`TestChange`); the big-diff fallback dropping untracked files (`TestChangeArgs`); a failing test passing the command, a dry run running the tests (`TestCheckAffected`). Bench (`-count 3`, `GOMAXPROCS=1`, Apple silicon): `BenchmarkChange` 46.0 to 54.7 ms with the reads one after another, 24.4 to 25.3 ms at once (1,052 allocs, 122 KB; git's start-up is most of it, and the child processes run in parallel even on one core); `BenchmarkPlanTests` (2,000 hits over 200 packages) 1.38 to 1.41 ms, 428 KB, 3,649 allocs, 96 percent of it `stat` calls, one per distinct test file and one per new directory up to a cached ancestor, so it was left as is. A mutation that serialises the reads changes only the time, so the bench shows it, not a test.
- 2026-12-03: issue 517 built: warm `head_reach` only for repositories whose refs changed. Asked: stop `WarmHeads` walking every repository's graph each time a new lake state opens. Found: each state has a fresh engine (`source.swap`), so the per-engine `headFilled` map starts empty; the cost is the commit-graph load and reach walk (`headOids`), not the append. A crawl that finds no change keeps `LastSnapshot` (`crawl.go`, the `pre.id == c.state.LastSnapshot` early exit), so the snapshot id is the per-repository fingerprint of refs and commits; no ETag-style check exists elsewhere in `src/crawl` or `src/query`. Decided: extend `headReach` instead of adding a cache: the engine keeps `headKept` (repo id to snapshot and commit oids, the data it filled), `Engine.InheritHeads(old)` copies the old engine's map before the warm-up, and `headRowsKept` reuses an entry whose snapshot is unchanged, walks the rest, and keeps only what the new engine fills, so a removed repository is dropped. The copy is of Go strings, not DuckDB rows, so no rows move between instances; the append into the new engine's `head_reach` still happens per repository. `source.swap` calls `InheritHeads` with the state it replaces, under the same lock rules (`headMu`) as the fill. Trade-off: the oids of every repository stay in memory twice (engine table and kept slice) until the old engine retires. Built: `TestWarmHeadsChangedRefsOnly` (first warm walks 2; unchanged walks 0; a moved ref plus a new repository walk 2; a removed one is dropped and not carried; back again walks 1); `TestHeadReachConcurrent` still passes with -race. Review round: `TestWarmHeadsRefDeletedAndDefaultChanged` proves a deleted branch and a changed default branch change the snapshot id and cause a re-walk with the right rows; `headPrev` is set to nil after a finished warm-up so the old oid slices are not held for the engine's life. The `source.swap` to `InheritHeads` call is not tested (the walk counter is private to package query). Timing not measured.
- 2026-12-03: PR 568 merged with main (#529 and #524 landed beside it). The only conflict was this log: both sides appended a bullet, both kept. Searched main for an existing affected-tests runner (`cli/security.go` "affected" is OSV package ranges, unrelated) and found none, so `ahto check affected` stays the one runner over the one `relevant_tests`.
- 2026-12-03: review of PR 568 held it for two gaps, both closed. `docs/commands.md` had no row for `ahto check affected`; it now has one beside `check run` (flags `--base`, `-j`, `-n`, `--repo`, exit 1 on a failing test, the limits). README only links the checks page by area, so it needed no change. The branch was merged with main again, and `go test -count=1 -tags=duckdb_arrow` ran on `./src/check`, `./cli` and `./src/source` (results in the PR body).
- 2026-12-03: ADR 0059 built: the core list (9 tools and `describe_tools`) is the default of a bare `/mcp` and stdio; `?tools=all` and `default_tools: all` list every tool; every tool the allow and deny settings keep is callable by name from any list (`hiddenCall`), where a tool outside the view answered "unknown tool"; `describe_tools` with no names names every tool. Measured on a local gateway (main `67635030`): bare `/mcp` 114 tools, 60,411 B and 4,646 B of instructions before; core 9 tools, 5,687 B and 232 B. Tests: `TestMCPCoreDefault`, `TestMCPBrief` (bare `/mcp` lists the core tools the gateway has).
- 2026-12-03: ADR 0059 amended: `explain_symbol`, `explain_change`, `impact` and `relevant_tests` are core MCP tools of their own, with `source_get_file_summary` and `source_get_commit` (`src/protocol/mcpbuiltin.go`, `coreTools`). Found: they were reachable only through `function_call`, which the per-call write check treated as a write, so a loopback gateway with a write token and no `Ahto-Write` header refused it. A Call of a built-in is now read-only there (`Options.Builtin`, `callsBuiltin`); a wasm function Call stays gated. Measured with a gateway built from the branch against one built from main, over the real catalog on stdio: core 10 tools and 5,988 B before, 16 tools and 8,497 B after; the full catalog 114 tools and 57,002 B before, 118 tools and 58,881 B after (the four tools are also listed there; the brief list recorded above at 64,739 B was taken on another date). Tests: `TestMCPDirectBuiltins`. Follow-up, same day: the two read-only decisions are one, `protocol.ChangesNothing(rpc, req, builtin)` (`ReadOnly`, or a Call of a built-in); `Invoke` and `identity.Service.Authorize` (public visitor with no session, and member) both use it, with the same `fns.IsBuiltin` hook set on `identity.Service.Builtin`. Found before: a public gateway refused `explain_symbol` to a visitor with no session and a member role counted it a write; a wasm Call stays refused in all three places (`TestAuthorize`: public and member built-in Call allowed, public and member wasm Call refused). The `ahto_explain` and `ahto_review` prompts, the instructions text, AGENTS.md and the ahto-mcp skill now name the direct tools once instead of `function_call`; core instructions plus notes are 2,223 B against the 2,300 B budget; the tool lists are unchanged (core 16 tools 8,497 B, all 118 tools 58,881 B).
- 2026-12-04 (superseded in part by the two entries after it: the `jsrunner` CTE became per-package evidence, then the lazy `manifests` and `near_manifests` stages): `relevant_tests` fills `command` for Rust and JS/TS, not only Go and Python. Asked: more languages than Go and Python get a test command, quoted safely, and `ahto check affected` must still read every command form. Found: `testCommand` in `src/source/agenttools.go` was the only place that builds the command, and it returned an empty string for Rust and JS/TS; `PlanTests` in `src/check/affected.go` was the only reader; no second implementation exists (`cli/security.go` "affected" is OSV ranges, unrelated). The Rust parser does not resolve `use m::add` across crates, so a call from `tests/api.rs` into `src/` is not a caller edge; the tests are found by path or by a same-crate call. Decided: Rust gives `cargo test` plus ` --test <stem>` for a crate's top-level `tests/<file>.rs` (a `Cargo.toml` beside the `tests` folder; `src/tests/x.rs` is a module and gets none) plus ` <name>` when the name is a plain identifier. JS/TS (`.test` or `.spec` with js, jsx, ts, tsx, mjs, cjs, mts, cts) gives `npx vitest run <path>` when the tree has a `vitest.config.*`, else `npx jest <path>` (the documented default); the whole file runs, since the parser names functions and not `it()` titles, so no `-t` filter is invented. The same rules cover Go and Python: a path outside `[A-Za-z0-9_@+.][A-Za-z0-9_./@+-]*` (so none starts with a dash) gives no command, and a name outside the identifier set adds no filter. `tests/*.rs` counts as a test in the `relevant_tests` list only (`isTestFile`); the shared `isTest` is unchanged and `impact` and `explain_symbol` answer exactly as on main, so a `tests/` file stays a caller there (CI caught the first version, and the smoke on a Rust fixture showed the `impact` test row differed, so that section went back to `isTest`). The name pattern now lives once, in `filerole.TestFilePattern`, used by `isTest` and the self-review filter. `affected.go` gets a `default` case: a command it does not run becomes a note `no runner for <path> (run: <command>)`, because the lake does not know the crate or package folder. Built: the two branches, the `jsrunner` CTE, tests `TestTestCommand` (table over Go, Python, Rust, JS, unsafe names and paths, jest and vitest trees), `TestRelevantTestsLanguages` (crawled repo), the extended `TestPlanTests`, and `BenchmarkAgentTests`. Not handled: Java and Kotlin, C and C++, C#; a JS `-t` filter; crate and package folder detection; in-file Rust `mod tests`. Bench and smoke numbers are in the PR.
- 2026-12-04: PR 676 gate HOLD, two command-correctness fixes in `testCommand` (`src/source/agenttools.go`). Asked: name a JS runner only when the repo shows it, and give cargo and npx commands the crate or package folder (issue 673). Found: the first version chose vitest only on a repo-wide `vitest.config.*` and otherwise guessed jest, so vite.config-only, Playwright and mocha packages got a wrong `npx jest`, and one vitest package flipped every package in a monorepo; and `cargo test --test api` for `crates/x/tests/api.rs` fails from the repo root. Decided: the runner is decided per package folder (nearest package.json above the file) from evidence only: a vitest or jest config file in that folder, a `jest` key in its package.json, or a package.json `test` script naming vitest or jest (read from `blob_contents`, which may lack the file, and then only config files count); a devDependency alone is not evidence; both shown or none shown gives an empty command, and so does a test file with no package.json above it. The command for a package folder is `cd <dir> && npx <runner> <file relative to the dir>`, because `check affected` only lists these commands for a person and a `cd` form works from the repo root (`npx --prefix` does not set jest's root). A Rust file gets `cargo test --manifest-path <crate>/Cargo.toml` from the nearest Cargo.toml (none at the root), `--test <stem>` when the file is `tests/<stem>.rs` relative to that crate, and no command when no Cargo.toml is above it. The relative path must also pass the safe-path check, so a `-x.test.js` in a package cannot become an option. Built: CTEs `jspkg` (`jsPackages`) and `crates` replace `jsRunner`; table tests in `TestTestCommand` (vite-only gives empty, jest config gives jest, jest key, vitest script, mocha, both shown, mixed monorepo, nested crate manifest, nested package `cd`) and `TestRelevantTestsLanguages` on a real crawl. Left alone: the duplicate test-file regexes (issue 679). The filerole import moved into the ahto group.
- 2026-12-04: PR 676 second gate HOLD, speed. Asked: cold `BenchmarkAgentTests` was 27.1 ms on main and 34.7 ms on the head (+28%), B/op 648 KB to 822 KB. Found: `EXPLAIN (ANALYZE, FORMAT JSON)` of the bench query (through a temporary hook, removed) shows the new CTEs are not heavy operators (`blob_contents` is read for 102 rows in 0.1 ms; the crate and package work is tiny); the cost is the parquet reads of symbols, comments, calls and imports, which main pays too. The head's extra time is a fixed cost per added pipeline stage and join (about 1 to 2 ms each in a 27 ms run), and the old `jspkg` and `crates` CTEs each added correlated nearest-ancestor joins for every test row. Decided: one `manifests` CTE (Cargo.toml and package.json files, kept only when a Rust or JS test row sits under the folder) and one `near_manifests` CTE (one row per Rust or JS test path: the nearest crate folder, the nearest package folder and the runner, from a join on the path's ancestor folders), joined to the rows once; the old two nearest-ancestor lookups are folded into it, and Go and Python rows touch none of it. Tried and rejected: a correlated `nearest` subquery (33 ms), a three-way UNION split by kind (37 ms, and it broke the unknown-name case through a NULL path). Measured (interleaved, 5 runs each, medians): relevant_tests cold 26.4 ms on main against 31.5 ms on the head (+19%, was +28%), B/op 611 KB against 735 KB; explain_symbol cold control 46.2 against 46.4 ms. Not closed: a residual of about 5 ms on a Go-only repo, the price of the extra stages that still plan when no Rust or JS row exists; removing it needs a Go-side probe that skips the SQL stage, which changes the query shape and is left for the owner to decide. Behaviour and tests are unchanged.
- 2026-12-04: members starting runs recorded as proposed, not decided (section above). The owner decides it as a security change; nothing is built.
- 2026-12-04 (superseded by the entry after it: `noNearJoin` and the `rt` CTE are gone on the Go-only path): PR 676, Go-side probe (coordinator decision: the merge rule is no regression against main beyond noise, so +19% cannot merge). Asked: skip the manifest stages when no Rust or JS test row can exist, same output for every case, one source for the CTE text. Built: `hasRustOrJSTests` in `src/source/agenttools.go` asks the lake once per commit whether any file of the tree ends in `.rs` or matches the JS test pattern (`filerole.TestFilePattern`, the same constant `isTest` uses), over the same `FindQuery` file list; the answer is cached per commit (a tree is immutable; the map is cleared at 1024 entries). When it says no, `relevantTests` leaves out the `manifests` and `near_manifests` parts and joins the rows to `noNearJoin`, three NULL columns with the names `near_manifests` would give; when it says yes the parts and `nearJoin` are added exactly as before, from the same `manifests` and `nearManifests` constants (no second copy of the query). Tests: `TestRelevantTestsManifestStage` proves a Go-only repo never builds the stages (the part names carry neither) and a mixed repo builds both, with the same Go command in both; `TestTestCommand` and `TestRelevantTestsLanguages` pass unchanged. Measured (interleaved main against head, 5 runs each, medians, ms, `explain_symbol` as control): Go-only relevant_tests cold 26.1 on main, 27.7 on the head (+6%, inside the roughly 5 ms noise); a repo with Rust and JS tests (`BenchmarkAgentTestsPolyglot`) 27.2 on main, 32.4 on the head (+19%, the stage is really needed there); control 46.7 against 46.8. Residual: about 1.5 ms from the extra `rt` CTE and cross join, and the first call per commit also pays about 1.5 ms for the probe (the cold bench hides this, later calls hit the cache). A `VALUES` form of `noNearJoin` was no faster. Scratch MCP smoke on a Go repo and a Go plus Rust plus JS repo gave the same rows as the table tests expect.
- 2026-12-04: PR 676 third gate HOLD, Go-only speed. Asked: the gate measured Go-only `relevant_tests` 5 to 10% slower than main (26.0 against 28.7 ms median); make it cost the same as main (about 2%), reusing `manifests`, `nearManifests`, `filerole.TestFilePattern` and `isTest`, with no new classifier, and test the probe cache and a tree with only `.rs` files. Found: the residual came from the extra `rt` CTE, the cross join and re-sort, and the wider test-file regex run on every row. Decided: probe first, then shape the query by the answer. `isTestFile(col, poly)` is plain `isTest(col)` unless the probe saw Rust or JS tests (then it also takes `tests/*.rs`); `testCommand(path, test, poly)` adds the Rust and JS branches only when poly. For a Go-only commit `relevantTests` cuts the ordered, limited rows first and computes `command` on those few rows only, with no CTE, no join and no second sort (the safe-path regexes run on at most `limit` rows); `noNearJoin` is removed. A Rust or JS commit builds `rt`, `manifests`, `near_manifests` and `nearJoin` as before. Built: tests `TestHasRustOrJSTestsCache` (Go-only false, answer kept per commit, a poisoned cache value is read back, a `.rs`-only tree true, a JS test tree true) and `TestRelevantTestsRustOnly` (Cargo.toml, `src/lib.rs`, `tests/api.rs`; path `tests` gives `cargo test --test api`). Measured (Mac, interleaved main merge-base against head, 8 rounds of 3 s each, medians, ms; load average fell from 8.1 to 5.2 over the run and was 10 to 18 in earlier passes, so the Mac was loaded by other agents): Go-only relevant_tests 25.90 on main, 25.77 on the head (-0.5%); a second 12-round Go-only pass 25.83 against 26.03 (+0.8%); `explain_symbol` control 47.47 against 46.28 (flat); Polyglot 25.78 against 31.95 (+24%, the cost of producing Rust and JS commands that main leaves empty). The probe's first call per commit (about 1.5 ms) is hidden by the warm cache in the bench. Scratch MCP smoke (own data dir, free port, gateway killed and waited): Go repo `Add` gives `go test ./ -run '^TestAdd$'`; polyglot repo path `tests` gives `cargo test --test api`, path `web` gives `cd web && npx jest a.test.ts`, name `Add` gives the same Go row as the Go repo. Not run on the build server; numbers are from the Mac only.
- 2026-12-04: test-file classification unified (issue 679). Asked: three places decided what a test file is and which runner it needs. Found: `filerole.TestFilePattern` (names; the lake `isTest` SQL and the self-review), `filerole.TestRole` (names plus go-enry plus folders such as `tests/`, `fixtures/`, `e2e/`; the role Test, and the key-fixture check in `query/codescan.go`), and the extension checks in `check.PlanTests` (`_test.go`, `test_*.py` for changed files) and `source.testCommand` (`_test.go`, `.py`, `jsTestFile`, `tests/<f>.rs`). Not folded, recorded: `nonProductTest` in `src/filerole/role.go` (a third, narrower folder rule for the set-aside, on purpose: `spec/` and `fixtures/` ship), go-enry's `is_test` lake column (`src/crawl/changes.go`; changing it changes stored data), and the secscan key-store rules (`src/secscan/secscan.go`, a rule list, not a classifier). Decided: one table in `src/filerole/role.go` (runner, file-name regexp) feeds `TestFilePattern`, `RunnerPattern(runner)` and `TestRunner(path)`; one predicate `IsTest(path, folders)` replaces `TestFile` and `TestRole` (false: names only; true: names, go-enry and test folders, the role Test). `PlanTests` reads changed test files through `TestRunner`, `testCommand` and the JS probe through `RunnerPattern`, and the Rust integration pattern is `filerole.RustIntegrationTest`. Behaviour: results of `isTest` are unchanged (same alternation, now built from the table); role Test now also includes name-only matches such as `FooTests.java` (before, only go-enry and the folder rule decided it), which is the same rule the SQL already used. Tests: `TestIsTestAndRunner`.
- 2026-12-04: issues 674 and 675, `relevant_tests` for JS titles, in-file Rust tests, cross-crate Rust calls and more languages. Asked: JS and TS commands ran the whole file, in-file Rust `mod tests` were not found, `use m::add` from `tests/*.rs` was not a caller edge, and Java, Kotlin, C#, C and C++ had no command. Found: the parser named JS functions only, so `it('adds', ...)` had no name; `rustOf` matched a crate by its folder name only, so a root-level crate or a crate whose package name differs from its folder never matched; a relative JS import (`./a`) never matched `d.dir` in `useOf`, so a JS test was a caller only when it imported nothing (found while writing the title test; this was true on main, so JS tests were rarely callers); the JS test-file regex lived in `source.jsTestFile` and in `filerole.RunnerPattern` (now one: `filerole.RunnerPatterns` joins the runners the manifests table needs). Decided: an `it`/`test` call (also `.only`, `.skip`, `.concurrent`) with a plain string or template title (no `${`, no newline, at most 200 characters) is a symbol of kind `test` named by the title, and the calls in its callback have it as caller; the carried caller kind becomes `rt.title`, and `-t '<title>'` is added only when the title also matches `safeTitle` (words, digits, space, `_` and `-`, not starting with a dash), so a helper function name never gets `-t`. A Rust `#[test]`, `#[tokio::test]`, `#[rstest]` or `#[test_case]` function is marked by an import row of kind `test_fn` (not a new function kind, so no other view changes; `query.ImportRow` excludes it from import logic); a `.rs` call is a test when its caller carries that mark in the same file. The crate name is read from `Cargo.toml` (`crates` CTE, `_` as `-`), so `use foo_bar::add` reaches a crate in `crates/foo/` or at the root. Relative JS and TS imports resolve against the importing folder (`../` per level, extension and `#name` suffix dropped, a folder for index files) in `relImportOf`, used by callers and references alike. The `manifests` CTE now also reads `pom.xml`, `build.gradle[.kts]`, `CMakeLists.txt` and `*.csproj`; `near_manifests` gives the nearest of each. Commands: gradle `cd <dir> && gradle test --tests '*.Class[.method]'`, mvn `mvn test -Dtest=Class[#method]`, dotnet `dotnet test --filter 'FullyQualifiedName~Class[.method]'`, ctest `ctest -R <file stem>` (no function filter, ctest names are not function names); the class is the file stem and must pass the safe-name check, a method that is not an identifier adds no fragment, and a file with no build file above it gets no command. `check affected` already turns any command it does not run into a note, so only its comment changed. Parse versions: Rust +4, TypeScript +2, new JavaScript +2, so only those languages re-parse. Known limits: a gradle `*.Class` pattern misses a class in the default package; a test whose title is built at run time is not named; Kotlin and C# test methods are not extracted as titles (the whole class runs, or the method name when the parser names it). Conflict note: PR 755 (branch worker/check-affected-cargo-js-673) changes `addNpx` in `src/check/affected.go`; this change touches only a comment there, but both change the manifests and `near_manifests` handling in `testCommand`, so the later one rebases. Tests: `TestTestCommand` (titles safe and unsafe, gradle, mvn, dotnet, cmake, unsafe names), `TestRelevantTestsLanguages` (cross-crate integration test, in-file test and helper, jest title through a relative import), `TestTestTitlesAndRustTestMarks`, `TestVersionOfPerLanguage`. Bench and smoke numbers are in the PR.
- 2026-12-04 (bench, issues 674 and 675): on the ahto lake, medians of 3 to 5 rounds on a busy server, head is slower than main: Impact 104 to 119 ms, Explain 144 to 162 ms, Tests 85 to 114 ms, Polyglot 100 to 132 ms (the git fixture is flat). Cutting `rustOf` from `useOf` gave 91 ms and cutting `relImportOf` gave 105 ms, so both clauses cost. A CASE guard and an uncorrelated crate lookup did not help. That run is superseded by the 2026-12-05 entry below.
- 2026-12-05 (issues 674 and 675, finish): Asked: bring the draft PR up to main, make it do what its body says, and pass the stability gate (bench against main, MCP smoke on a real crawl). Found: the merge with main needed only a hand fix in this file and in `src/check/affected.go`. The first bench on the build host regressed Go-only trees by 24 percent, because the Rust and relative-import rules were in every `useOf`. Decided: probe the languages once per commit (`commitLangs`, cached per commit) and build the Rust rule (`rustOf`, `rx`, `crates`) only for a tree with a `.rs` file and the relative-import rule only for a tree with a JS or TS file; a tree with neither builds the same SQL as before. Built: `langs`, `commitLangs`, `probeLangs` (replacing the single Rust-or-JS probe) and tests for the probe, its cache and the gating. Bench (a Linux test host, taskset, 10 interleaved rounds, benchstat, load 7 to 33 so noisy): Explain -10%, Impact -24%, Tests -19% against main; TestsPolyglot +31% (99 to 130 ms), the cost of building the Rust and JS commands that main leaves empty. Smoke on real crawls (scratch gateway): JS (`defu`) gives `npx vitest run <file> -t '<title>'`, Rust in-file tests (`glob`) give `cargo test <name>` and `cargo test --test glob-std main`, Java (`commons-codec`) gives `mvn test -Dtest=<Class>`, C# (`MediatR`) gives `dotnet test --filter` for the test files of a changed directory. Limits seen, not fixed here: a bare `test.js` is not a test file by name; Rust tests written inside a macro are not seen; a C# test in another folder is not linked to the code it calls (the `using` is a namespace, not a path), so only the changed-directory rule finds C# tests. Each is a follow-up issue.
- 2026-12-05 (issues 674 and 675, Polyglot fix): Asked: a +31 percent slowdown does not merge, so fix TestsPolyglot in this PR. Found: even with the language gate by tree, a Go target in a tree with Rust and JS read both rules; one union branch per language was worse (+66 percent, each branch scans `calls` again). Decided: the Rust and relative-import rules only match a definition that is not a method in a file of their language, so gate them by the definitions `d`, not the tree (`defLangs`, kept per commit and call, same cache as `commitLangs`). Built: `defLangs`, `langKey`, `keptLangs`, test `TestDefLangs`. Bench (a Linux test host, 4 idle cores gated on mpstat under 20 percent, 10 interleaved rounds, benchstat): Explain -12.7, Impact -25.6, Tests -17.0, TestsPolyglot -7.3 percent against main. Cost: the first query of a new name in a mixed tree reads d once more (about 20 ms).
- 2026-12-04: `check affected` runs cargo and npx jobs (issue 673). Asked: the nearest-manifest command already names the crate or package folder, but `PlanTests` only listed those rows as notes. Found: the command line is the contract, so no new column is needed (`cargo test [--manifest-path <crate>/Cargo.toml] [--test <stem>] [<name>]` and `[cd <pkg> && ]npx <runner> <file>`). Decided: parse it in `check.PlanTests` (`testGroups` in `src/check/affected.go`), with the crate or package folder as the job Dir, no shell. Built: one cargo job per crate and test target (names after `--`, a row without a name runs the target whole), one npx job per package and runner with its files; `docs/checks.md` updated. The npx job runs `npx --no-install` (2026-12-04), so it never downloads a package; a missing runner fails the job. Not built: running a package's `scripts.test` when no runner shows (the lake gives no command then, so it stays a note).
- 2026-12-04: tied rows get a fixed order (issue 820). Asked: `explain_symbol` and `hot_files` returned rows that tie on their sort key in no fixed order, so two identical calls could differ. Found: each `explain_symbol` section ranks with `row_number() OVER (ORDER BY ...)` and the final query sorts by `o, rn`, so a tie inside the window decides the order; `addDefinitions`, the history window and the caller, callee, reference, test, history, owner and security branches ended their ORDER BY on a column that repeats (for example `near`, `line` or `commit_oid`). `hot_files` takes its rows from `StatsQuery` in `src/query/workbench.go`, whose `DISTINCT ON (f.path)` picked an arbitrary row among the `file_versions` and `blobs` join duplicates; the `ORDER BY commits DESC, path` of the tool itself and `HotWindowQuery` were already tie-safe. Decided: extend each ORDER BY with the remaining row columns (path, line, name, container, idx, then the join columns) and give `StatsQuery` the columns of its join as the last keys; no new helper, no change to the doc-comment join of `query.DocEndSQL` (PR 814) or to `addSymbols` and `callSitesSQL`. Built: `TestTiedRowsHaveAFixedOrder` (three callers on one line and files with equal commit counts; each call twice, compared to each other and to the expected order; `hot_files` default and `last=10`, `explain_symbol` caller section). On the old code the caller case answers `Zeta, Alpha, Mid` against the expected `Alpha, Mid, Zeta` in all of 8 runs. Not changed, noted: the same pattern in `symbol_history`, `explain_change` and `similar_code`.
- 2026-12-04: tied rows get a fixed order in `similar_code`, `explain_change` and `symbol_history` too (issue 823, follow-up of 820). Asked: the same tie-break in the three tools 820 left alone. Found: `similar_code` ended its candidate order, its result order and its definition pick on `path, line` (copies on one line tied; the pick had no name); `explain_change` ordered its symbols by `path, start_line`, its callers by `near, test, path, line`, its history by `pos` and its owners by commit count and last change; `symbol_history` ended on `container`, so two symbols of one file and container at different lines, or two with one signature, were in no fixed order. Decided: the same rule as 820, the remaining row columns as last keys, no helper (the columns differ per query). Built: `TestTiedRowsHaveAFixedOrderMore` (exact copies `Zeta`, `Alpha`, `Mid` on one line for `similar_code`; the same file for `explain_change` paths; on the old code `similar_code` answers `Mid, Alpha, Zeta` and `explain_change` differs between calls in 6 runs). Not proven: no test reproduces a `symbol_history` tie (a same-named pair in one file gave one row), so that key is added by reading the query only.
- 2026-12-04: one definition for the shared tie-break keys (issue 842, follow-up of 823). Asked: the same ORDER BY tails were written out by hand in several agent tools, so one copy could change and two tools order the same rows differently. Found in `src/source/agenttools.go` only (no copy in other packages or in tests): definition and symbol rows (`start_line, name, container, idx`) in `addDefinitions`, `explain_symbol` definition and doc, `explain_change` symbols and `similar_code`; caller rows (`path, line, caller, how, d_path, d_line, d_name` after `near`) in `explain_symbol` and `explain_change`; the owner key in both. Decided: `symbolKeys(prefix)` (a function, because the `similar_code` and `addDefinitions` copies read `s.`-prefixed columns), `callerKeys` and `ownerKeys`, each next to `ofTarget`; the leading keys that differ per tool (`kind = 'field'`, test before code, `near`) stay at the call site. History keys are not folded: `explain_symbol` ends on `pos, path, kind, container, commit_oid` and `explain_change` on `pos, commit_oid` over different rows. Built: the three definitions and their uses; no SQL text changes, `tiebreak_test.go` and the goldens pass unchanged.
- 2026-12-05 (issues 918, 919 and 921, follow-ups of 674 and 675). Asked: link a C# test in another folder to the code it names (918); count a bare `test.js` or `tests.js` and a `#[test]` written in a `macro_rules!` body as tests (919); one source of truth for the test command format, and the gradle default-package miss (921). Found: (921) the command format was written twice, as SQL string literals in `testCommand` (`src/source/agenttools.go`) and as string prefixes and field splits in `addCargo` and `addNpx` (`src/check/affected.go`); the npx reader took the last field as the file, so `npx jest a.test.ts -t 'one'` gave the file `one'` (a latent bug since the `-t` filter of 674). The gradle pattern `*.Class` needs a dot, so a class in the default package (a file straight under `src/test/java`) matched nothing. (919) the JS test-file pattern needs `.test.` or `.spec.`; `testPath` and `nonProductTest` in `src/filerole/role.go` each carried a copy of the bare-name rule (`tests.rs`, `tests.py`). The Rust parser reads `#[test]` only on a `function_item`; the body of a `macro_rules!` is a `token_tree`, so a test there was invisible. (918) ahto has no C# parser (`src/parse/languages.go` has no `.cs`), so there are no call or reference rows for C#; the only rule was the changed-directory one. A C# test names code by `using <namespace>`, not by a path. Decided: (921) a new package `src/testcmd` holds the words of the command (constants), `Runner(cmd)` and the two parsers `ParseCargo` and `ParseNpx`; `testCommand` builds from the constants and `check affected` reads with the parsers, and `ParseNpx` drops a `-t '<title>'` first. The gradle command adds `*.` only when the file sits under a package folder (`src/<set>/java|kotlin/<package>/File`), so the default package gets the bare class name. (919) one `bareTestJS` fragment (`(^|/)tests?\.[cm]?[jt]sx?`) feeds the JS entry of `testNames`, `testPath` and `nonProductTest`; `attest.js` stays a non-test. The parser adds an import row of kind `test_macro` for each `#[test]`-like attribute in a macro body (the name is written as in the macro, for example `$name`), and reads the calls in such a macro body (a macro with no test attribute is left alone, as before); `relevant_tests` treats a call or use in a `.rs` file that has a `test_macro` row as a test call, with the whole-target command `cargo test` because the generated test names are not known. `RustVersion` is `TreeSitterVersion + 5`, so only Rust blobs re-parse. (918) a text rule, `csharpNames`, only for a tree that has a `.cs` file (`langs.cs`, probed once per commit with `commitLangs`): a changed non-test `.cs` file is a type by its file name in the namespace it declares (from `blob_contents`); a C# test file in any folder links when its text mentions the type as a word and takes the namespace (`using <ns>;`, or `namespace <ns>` or a child of it). The row has the reason `names <Type> of namespace <ns>` and near 2, and the command is the dotnet command of the test project's folder. Built: tests `TestRelevantTestsOtherFolderCSharpBareJSMacroRust` (crawled repo; fail before, pass after, including a same-named test type in another namespace that must not link), `TestRustMacroTests`, `TestIsTestAndRunner` (bare names and `attest.js`), the gradle default-package rows in `TestTestCommand`, `TestTestCommandContract` (each runner's command reads back through `testcmd.Runner`), and `src/testcmd/testcmd_test.go`. Limits: the C# rule works for a `path`, `paths` or diff target, not a `name` target (no C# definitions exist to resolve a name); it needs the file text in `blob_contents`; a type is its file name (a file with several types links for the file name only); a partial or global-using setup that never names the namespace does not link. The Kotlin class rule has no namespace rule. Smoke (scratch gateway on the build host, own data dir, free port, killed and waited): path `src/Lib/Mediator.cs` gives the test in `test/Lib.Tests` with `cd test/Lib.Tests && dotnet test --filter 'FullyQualifiedName~MediatorTests'`; name `render` gives `web/test.js` with `cd web && npx jest test.js`; name `add` gives `src/lib.rs` with `cargo test`. Bench numbers are in the PR.
- 2026-12-05 (issues 922, 923 and 924, follow-ups of 918 and 919). Asked: (922) link a C# test to a `name` target (a type), and a file with several types by each type it declares; (923) link Kotlin and Java tests in other folders by package plus class name; (924) give a Rust test written by a macro its own name and line where the invocation says it, else keep the whole-target `cargo test`. Found: the 918 rule linked C# only for path and diff targets (a name target had no changed file to read the types from); ahto parses no C#, Kotlin or Java in the lake tables, so the types come from a text scan of `blob_contents`; a Rust file with a `test_macro` row made every call in the file a test of the whole target. The macro's invocation had no row at all. Decided: one `typeScope` rule for C# and JVM (declared types by a light regex scan; C# sees a type by `using <namespace>` or the same namespace, Java and Kotlin by the same package or an import of `package.Class`; a name target is a type name read as text, gated on no symbol of that name existing, with the not_found hint kept only when neither finds it). Rust: the parser writes `test_macro_def` (the macro, bytes of the definition) and `test_macro_call` (macro in Path, the test name in Name when the invocation's argument at the matcher position of `$name:ident` is one identifier, else empty; bytes and line of the invocation); `RustVersion` is bumped so lakes re-parse. The new `mt` CTE gives one row per test a call reaches (a call in the macro body reaches every invocation's test, a call in the arguments reaches that invocation's), at the invocation's line, with a `forced` column so they skip the test-file filter. Limits kept and stated: a macro whose invocation gives no known name (a repetition `$(...),*`, a name built by `paste!`, an arm of another shape) keeps the whole-file rule, so its row is the whole-target `cargo test`; a Rust file that has one named invocation and another macro invoked only elsewhere loses the whole-file fallback for that second macro; a Java or Kotlin file with no `package` line is not linked; `.mts` and `.cts` count as JS now. Duplicates folded in the same change: the JS extension list (`filerole.JSExts`, used by the relevant_tests SQL, secscan and checked against the parser's language table by a test); `testPath` and `nonProductTest` are one expression (`testPathExpr`) with two folder lists, pinned by `TestTestPathPatterns`; `check.PlanTests` reads the runner with `testcmd.Runner` instead of `strings.HasPrefix` on the command words. Built, with tests that fail on the base and pass here (C# name target and multi-type file, Kotlin and Java across folders, Rust macro per-call names, `TestTestPathPatterns`, `TestJSExtsMatchLanguages`). Bench (a Linux test host, cores 4 and 5, interleaved, 7 rounds, 20x, against the 918/919/921 branch): AgentTests ahto 62.65ms to 62.92ms (no change), AgentTestsPolyglot ahto 94.64ms to 91.63ms (no change, p=0.07), git repo cases unchanged, geomean -0.70%, B/op +0.43% (no change). The first cut was +30% on Polyglot (+18% with the single-pass macro CTE alone): every commit paid for the macro stage. Fixed by adding the stage only when a kept probe finds a `test_macro` row in the commit. Smoke on scratch gateways (2026-12-05, small fixture repo): by name and by path, base gives `cargo test` for the Rust macro tests and nothing for C# `Alpha` and Kotlin `Tally`; head gives `cargo test adds_one` and `cargo test adds_two` at lines 9 and 10, `tests/AlphaTests.cs` (names Alpha of namespace Acme) and `checks/kotlin/com/acme/TallyTest.kt` (names Tally of package com.acme).
- 2026-12-05: issues 927 and 928 built (one PR). Asked: read Rust test-macro names from the `$(...),*` repetition and `paste!` shapes, and keep the whole-file `cargo test` fallback per macro, not per file (927); build the hand-written JS extension patterns and the C#, Java and Kotlin extension checks of relevant_tests from one helper, and link Java and Kotlin files with no `package` line by folder (928). Found: the `rm` stage dropped the fallback for every macro of a file as soon as one call gave a name; `macroTestFns` and `rustTokens` never entered `token_repetition`; the matcher repetition is a `token_repetition_pattern`; a call's arguments are flat tokens; `[cm]?[jt]sx?` in `src/filerole/role.go` (twice) and `\.(m|c)?[jt]sx?$` in `src/source/agenttools.go` repeated `JSExts`, as did `ends_with(path, '.cs'|'.java'|'.kt')` and `\.(java|kt|cs)$`. Decided: `filerole.ExtsSQL` and `filerole.ExtRegexp` (with `CSharpExts`, `JavaExts`, `KotlinExts`, `JVMExts`, `JSExtRegexp`) next to `JSExts`; every pattern above is built from them. The fallback is a byte range per macro (`rmu`): a macro with no call rows or a call of unreadable name keeps it, a named macro does not. A scope-less Java or Kotlin file links to tests of the same folder that also have no package line (`src/main` and `src/test` mirrored). Built: template names per macro rule (`nameTpl`, repetition chunks, paste parts), `RustVersion` +7, tests `TestRustTestMacroRepetitionAndPaste`, `TestRelevantTestsMacroPerMacroAndNoPackage`, `TestExtHelpers`, `TestJavaExtsMatchLanguages`, bench `BenchmarkAgentTestsMacros`. Proved on the build host (pinned to 2 cores, 10 interleaved rounds, benchstat vs main): AgentTests 63.7 ms vs 62.9 ms (~), Polyglot 92.9 ms vs 93.5 ms (~), Macros 169.9 ms vs 179.2 ms (~, p=0.052, +5.5%, under the +21% the macro stage cost in 926). The new tests fail on main and pass on the branch. MCP smoke base vs head on two scratch gateways: Go answers identical; repetition gives tests a and b (base: none), paste gives test_c_ok (base: whole-file), the unnamed macro keeps the whole-file row, the package-less Kotlin file lists its folder's test (base: none). Limits: a macro called only from another file has no call rows; with several rules in one macro the last rule with tests wins; an empty separator gives no names; a call outside an unresolved macro range is no longer a test by the old whole-file rule. The vitest and jest config patterns (`[cm]?[jt]s$`) stay hand-written: config files, not JSX.
- 2026-12-05 (issue 930, follow-up of 927 and 928). Asked: build the vitest and jest config patterns in the relevant_tests npm stage, `[cm]?[jt]s` and `[cm]?[jt]s(on)?`, from the filerole extension helpers, not by hand. Found: no list covered them (grep for cjs, mjs, cts and mts over src/ found only `JSExts`, which also holds the JSX extensions a config never has). The `(on)?` form also matched `.tson`, `.cjson` and `.mjson`, which no tool reads. Decided: `JSConfigExts` (js, ts, mjs, cjs, mts, cts) and `JSONConfigExts` (the same plus json) next to `JSExts`, with `JSConfigRegexp` and `JSONConfigRegexp` built by `ExtRegexp`; the stage splices them in. Built: the two lists and regexps in `src/filerole/role.go`, the splice in `src/source/agenttools.go`, and `TestJSConfigExts`, which checks a table of config names against both the new and the old hand-written patterns (so a drift fails), pins the regexp text, and states the three dropped accidents. Known limit left alone: a Rust macro called only from another file.
- 2026-12-05: gate review of the 927 work found a bug: `callArgs` cut an invocation at every separator token, so a comma inside a closure (`|a, b| a + b`) or a generic list (`Foo::<1, 2>`) left a stray chunk, and `compose` named a test that does not exist (`cl!(first => |a, b| a + b, ...)` gave `first`, `second` and `b`). Decided: a shape check rather than bracket tracking, because it also covers the paste prefix and the negative literal (`-1` is two tokens) with one rule. The matcher keeps the tokens a chunk starts with (`testMacro.shape`: fragment kinds and literal tokens such as `=>`); a chunk that does not start that way (`chunkFits`) names no test, and when no chunk fits the invocation gets one unnamed row, so `relevant_tests` keeps the whole-target fallback. A missing name is allowed, a wrong one is not. `RustVersion` is now 14. Test: `TestRustTestMacroRepetitionStrayChunks` (failed before with the stray `b`, passes after; the ordinary `rep!(a: 1, b: 2)` still gives its names).
- 2026-12-05 (issue 933, follow-up of 930). Asked: fold every hand-written `ends_with` check on `.rs`, `.go` and `.py` in the agent tools into the filerole extension lists, with the SQL answers unchanged. Found: 930 did it for the JS family only; `agenttools.go` still spelled `.rs`, `.go` and `.py` by hand in the test-command stages. Decided: add `GoExts`, `PythonExts` (`.py` only, because the SQL runs pytest on source files and not on `.pyi` stubs) and `RustExts` beside `JVMExts`, and build the checks with one `endsWith` helper that emits plain `ends_with` for one extension, so the SQL is the same and no regexp is added to a hot stage. Built: the three lists, the helper, and `TestRustGoPythonExtsMatchLanguages`, which checks each extension against the parser's language table. Proof: grouped tests of source, filerole and parse, lint 0 issues.
- 2026-12-05 (issue 943, follow-up of 933). Asked: fold the `.rs` checks that 933 left (the `ExtOf(col) = '.rs'` tests in `src/query/rustmod.go`, the `\.rs$` regexes in `agenttools.go`, `RustIntegrationTest` and the `_test\.rs` runner pattern in `filerole`, `rustExt` in `secscan`, `hasExt(".rs")`) into `filerole.RustExts`. Found: the `endsWith` helper lived in `src/source`, so `query` could not use it; `filerole` is already imported by `query`, `source` and `secscan`, so no import cycle. Decided: move the helper to `filerole.EndsWith` (one implementation, no copy); the SQL for one extension is a plain `ends_with(col, '.rs')`, which replaces the `regexp_extract(...) = '.rs'` test (same answer, no regexp in the hot rust stages); the hand-written regexes are built with `filerole.ExtRegexp(RustExts)`, which spells `\.(rs)`, same matches. Left literal on purpose: `src/parse/languages.go` (it is the table the lists are tested against), `src/source/search.go` comment-prefix tables (keyed by extension for many languages, not an is-Rust test), `src/bench/history/lookup.go` (names the file a benchmark task patches, not a language check), `build\.rs` in the build-file name list (a file name, not an extension). Built: `EndsWith`, `RustIntegrationTest` as a var, `hasExt` taking a list, `TestRustExtHelpers`; `TestRustGoPythonExtsMatchLanguages` keeps the lists tied to the parser's table. Proof: grouped tests of filerole, secscan, parse, query and source; benchstat vs main in the PR.
- 2026-12-05 (issue 932, follow-up of 927). Asked: link a Rust macro invoked in another file (same repo and commit) to its definition by name, so `relevant_tests` names the tests and lines of the calling file. Found: SQL alone cannot do it, because the parser writes call rows only for macros defined in the same file. Decided: the parser keeps one `test_macro_tpl` row per test fn a macro defines (name with `{k}` for the k-th argument, empty when it cannot be read elsewhere, `alias` the argument count) and one `test_macro_use` row per item-level `m!(..)` call of a macro not defined in the file (parenthesis form only, so `m! { .. }` blocks of items add no rows). A new `mx` stage joins use to tpl by name and composes the names. The same file wins first; a macro name defined in more than one file is not guessed at and keeps the whole-target `cargo test` fallback. `RustVersion` is bumped so Rust blobs re-parse. Built: parser rows, `mx` stage, tests (a.rs definition with b.rs calls gives names from b.rs; a name defined in two files keeps the fallback; same-file cases unchanged). Limit: only the first four arguments can feed a name, and a macro with a repetition is not composed across files.
- 2026-12-05: second gate finding: with the matcher `$($name:ident: $v:expr),*`, `gen!(x: |a, b: i32| a, y: 3)` still gave a bogus `b`, because the chunk `b: i32| a` fits the shape (the shape stops at the first fragment longer than one token). Fix: the split tracks closure parameter lists (a `|` that does not follow a value opens one, the next `|` closes it, and commas inside do not split), so the example gives `x` and `y`. A `|` after a value is a bit-or and cannot be told from a closure, so a chunk left with an odd number of `|` (`openPipe`) makes the whole invocation one unnamed row with the whole-target fallback. `RustVersion` stays TreeSitterVersion+8 (main is +6). `chunkFits` is O(len(shape)) per chunk, so Results on d2629f31 stand without a re-bench. Test: `TestRustTestMacroRepetitionStrayChunks` now holds the typed closure (fails before with `b`) and the bit-or case.
- 2026-12-23: a bare Rust call whose name comes in through a glob use (`use super::*`) is tied
  to the function it calls, so callers, impact and `relevant_tests` find it (ADR 0051).
- 2026-12-29: `explain_symbol` takes several names, gives the code of the definitions on
  request, and leaves history, owners and co-changes until asked. Details below.

## Addition, 2026-12-29: several names, code, and history on request

Diagram: art-3e8ded40566ece8c5706 (artifacts/diagrams/explain-symbol-several-names-code-section-history-on-request.json)

### Asked

Agents should use `explain_symbol` instead of a text search. Of 3,615 agent calls that
searched for a name, 71 % also read the code in the same command and 66 % asked for
several names; the tool took one name and gave no code. History and co-changes were about
66 % of a full answer (median 2,369 tokens).

### Decided

- `name` takes up to 8 names, separated by commas or spaces. Each is answered under a
  `symbol` row, in the order asked; a name not found says so and does not fail the others.
  The names share one list of the commit's files and one query.
- The title of a test is a symbol's name too, with spaces and commas in it. When a symbol of
  the asked commit is named as the whole text, that one is answered; only else is the text a
  list (2026-12-29: such a title was cut into words, or refused as too many names).
- A `code` section, off by default, holds the lines of the definitions: the first 5 of a
  name, 120 lines and 16 KiB each, 400 lines an answer. A cut one names the path and lines
  for `source_get_file`. E-mail addresses are masked. The text comes from the code index
  at the head, else from the kept blobs, through the reader the search uses.
- `history`, `owner` and `co_change` come when `section` asks for them (`all`: every
  section); the default ends with one line that names them. The web page's name card and
  `explain_change` for a name alone ask for what they showed before.
- The function's version changed, so kept answers of the old form are not served.

### Measured

A scratch lake of this repository, one gateway at a time, on a loaded laptop (14 cores,
load 25 to 50), 10 names, so the numbers vary from run to run.

| first call of a name, median ms | before | after |
|---|---|---|
| default, four alternated rounds | 83 to 232 | 84 to 207 |
| definition and callers, four alternated rounds | 49 to 124 | 46 to 113 |
| definition, callers and code, one round | (no code section) | 102 |
| `git grep -n -w`, same names | 54 to 93 | |
| `git grep` and reading the files | 94 to 131 | |

The first call of a freshly started gateway, for 3 names, took 132 to 240 ms before and
111 to 185 ms after by default, and 92 to 113 ms after with definition, callers and code.

A kept answer is under 10 ms. The median default answer shrank from about 13.5 KB to
2.7 KB. A first default answer is not faster than `git grep`: before the change its
`security` section alone took a median of 105 ms (it walks history), and in a profile 91 %
of the time was in the engine, the larger part of it binding and planning.

Three names in one call are cheaper than three calls, but not by enough: with code, a
median of 156 to 168 ms against 203 to 238 ms for three single calls, which is 2.2 to 2.6
times one single call. The wanted 1.5 times is not reached: one combined query costs about
as much to plan as its parts.

Go benchmarks of the built-in on this repository, 5 runs each, median:

| benchmark | ns/op | B/op | allocs/op |
|---|---|---|---|
| one name, before (`BenchmarkAgentExplain/ahto`) | 43.0 M | 283 K to 295 K | 962 to 992 |
| the same, after | 38.7 M | 271 K | 964 |
| kept answer, before / after | 1.9 K / 2.2 K | 3,169 / 3,194 | 39 / 40 |
| one name, default | 37.3 M | 271 K | 963 |
| one name, every section | 43.0 M | 266 K | 980 |
| three names, default / three calls | 98.0 M / 100.7 M | 997 K / 716 K | 2,545 / 2,672 |
| three names with code / three calls | 40.3 M / 60.1 M | 743 K / 546 K | 2,979 / 3,106 |

In the benchmark three default names cost 2.6 times one, the same as three calls; with
definition, callers and code they cost two thirds of three calls.

### Who may read the code section

Asked: the code section follows `source_get_file`. Tested over `explain_symbol` and
`function_call` over MCP, HTTP, `/rpc` and the Arrow route, with `code` and `all,code`
(`TestExplainCodeFollowsNeverShare`, `TestExplainCodeFollowsGetFile` in
`src/source/surfaceauth_test.go`), 2026-12-29:

| case | result |
|---|---|
| remote caller names a `never_share` repository, by id, key or name | refused |
| repository left empty, also with a commit alone, or a list that holds it | refused |
| several names while naming another repository | nothing from the listed one, in rows or counts |
| the owner on this machine asked first; the answer was already kept | the remote caller is refused |
| repository added to the list after an answer was kept | refused from then on |
| owner, admin, member with nothing, one or all shared, read with `network.read` (the tester roles), agent credential, no session, public visitor | code given exactly when the file is |
| member with a scoped grant only | file given, code refused: a function call needs a role on the node |

A policy that denies `source.GetFile` also refuses `section=code`, the whole call
(`all,code` too), in words that name the setting: `protocol.rpcs` on every way of calling,
`protocol.mcp` on the MCP ones. The other sections go on. The gateway evaluates the same two
policies for that rpc when it builds its table and tells the backend with the call
(`ahto-no-files`); a routed surface such as Arrow is told where it is admitted. The function
service refuses before it looks for a kept answer, so an answer kept from HTTP does not go
out over MCP (`TestExplainCodeFollowsFilePolicy`). A built-in says which call asks for file
lines (`function.Builtin.FileText`). `source_get_file` answers are not
marked as data in any way, so the code section has no mark either.

Memory, 8 names with 5 definitions each in files of 1,000,000 bytes (40 files, one test
process on the loaded laptop, one run each):

| case | time | allocated | peak heap above start |
|---|---|---|---|
| head, code, 1 call / 8 at once | 159 ms / 412 ms | under 1 / 7 MiB | under 1 / 7 MiB |
| older commit, code, short definitions, 1 / 8 | 291 ms / 678 ms | 44 / 357 MiB | 44 / 100 MiB |
| older commit, code, long definitions, before, 1 / 8 | 103 ms / 214 ms | 44 / 358 MiB | 44 / 101 MiB |
| the same, after | 83 ms / 210 ms | 5 / 40 MiB | 5 / 40 MiB |

At the head the lines come from the code index with no copy. At an older commit each file
is read whole, five of a name at a time. A file is now not read once the answer's 400
lines are used up.

Engine memory on golang/go (16,825 files at the head, 300 commits of history), 2026-12-29: one
process, a new server for each case, the head tables loaded first, `duckdb_memory()` read
every 3 ms (it includes pages the engine holds as cache). Eight names, two sets of common Go
names:

| call | 1 name, peak | 8 names, peak, engine 1.8 GiB | 8 names, engine 954 MiB |
|---|---|---|---|
| `section=code` | 15 to 17 MiB | 310 to 400 MiB | answered, peak 237 MiB |
| no section | 199 to 210 MiB | 1570 to 1576 MiB | out of memory alone, or answered at the limit |
| `section=all` | 210 to 248 MiB | 1703 to 1907 MiB | out of memory alone |

With `section=all`: 2 names peak at 291 to 436 MiB, 4 names at 572 to 792 MiB, all in one turn that
stands for 300 MiB. So a call with several names is no longer one query: each name is a query of its
own, one after the other in the turn of the call, and beside each other only in turns that are free
(ADR 0061, "One name, one turn"). With `query_memory` 1500 MB five of six calls of eight names with
`section=all` on golang/go failed before; all are answered now, alone in about 1 s, three at once in
1.6 to 2.4 s.

### Not proven, and left

- A name with a space in it, such as a C++ `operator new`, is read as two names.
- A cheaper `security` section and fewer planned statements would be the next gains.

## 2026-12-29: a symbol that only moved to another line did not change

Diagram: art-7b4a594f9a6e5e07bf90 (artifacts/diagrams/what-counts-as-a-change-of-a-symbol.json)

**Found.** `explain_symbol` said of `Cut` in golang/go (`src/strings/strings.go`): "35 commits that changed
it". 33 of them edited the file above the function, so only its line is another one. Two touched its text:
`8e36ab05` added it and `d69f8744` changed its body. On golang/example the same count named an owner of
`cleanListing` who never touched the function.

**Cause.** `addHistory` (`src/source/agenttools.go`) marks such a commit `moved`. Its readers left out
`touched` only, in four copies of one condition.

**Decided.** A commit changed a symbol when it added it, removed it, or changed its signature or its body
(`isChange`, one condition for all readers). It holds for the `history`, `owner` and `co_change` rows, for
the commits that co-changes are counted over, and for `symbol_history`. `symbol_history changes=all` still
answers every commit of the file, with the word `moved` or `touched`.

**Test.** `TestAShiftedSymbolIsNotChanged`: a function is added, shifted twice and changed once. Without the
repair it finds four changes, with it two.

**Not in it.** A history stops where the file was moved to its path: a move is a delete and an add in the
changes table.
