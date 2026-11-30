---
kind: study
number: 31
title: Gaps against plain git and the tool list
status: in progress
date: 2026-11-30
public: true
summary: "Ten gaps (G1 to G10) and seven duplicates (D1 to D7) found by measuring ahto against plain git on a golang/go mirror on 2026-11-30, with an id for each. G3 (security fix commits found by message ids), G7 (a built-in call with no commit is now cached), G8 (history built-ins: co_changes, introduced_by, a hot_files window) and G9 (enum names as callers say them) and G10 (size arguments given as strings) are fixed; the rest are planned here."
---

## What was asked

The ahto.dev site's speed study (in the ahto-site repository, study 0004) compared ahto with plain git and listed
where ahto is slower or finds less, and where it has two ways of doing the same thing. It asked the ahto side
to take items and give them ids. This study files the list with ids, records what each one rests on, and says
which are fixed.

## What was found

All numbers were measured on 2026-11-30 against plain git on a golang/go mirror, on the demo server and on a Mac,
unless a line says otherwise.

| Id | Gap | Measured | Cause |
|---|---|---|---|
| G1 | Blame | git 1.0 s; ahto 1 to 1.7 s on the first call, 1 ms after | the first call reads the file's history cold |
| G2 | Files at a commit | server: git 19 ms, ahto 51 ms; Mac: git 11 ms, ahto 20 ms | the server path does more than the Mac's; `files_at` is a second way to ask `FindQuery` |
| G3 | Security fix commits | `git log --grep` finds 618 commits that name a CVE; `security_fix_commits` found 2 | the built-in read only the fix commits OSV advisories name; it never read the messages, though docs/security.md said it did |
| G4 | Text search | not in the speed script yet | the script has no `git grep` against `source_search` row |
| G5 | Finding tools | agents spent about 15 turns finding the right tool among 88 | no small core profile |
| G6 | Diff | about 20 turns to compare two commits | no diff tool |
| G7 | `explain_symbol` at HEAD | 0.7 to 1.5 s with no commit, about 70 ms at a commit id | a call with no commit skipped the built-in cache |
| G8 | History questions cost more than git | History bench (RFC 0031), first full run: the most changed files cost $0.074 a run with ahto alone, $0.020 with git; files that change together $0.078 against $0.033; the commit that added a text $0.082 against $0.022 | no built-in answers them, so agents read the whole lake schema (about 36 KB) and wrote SQL, over more turns |
| G9 | Enum names | an agent's `source_search` with kinds `["commits"]` was refused and retried | an enum was read only by its full name (`SEARCH_KIND_COMMIT`) or its number |
| G10 | Size arguments as strings | on the History bench (ownership, 12 tasks, 2026-12-01) ahto alone sent `max_bytes` as `"400000"`; 6 calls were refused and retried | `max_bytes` and `skip` were read only as JSON numbers, while models often quote them, and protojson itself reads quoted integers in the request |

G7 in detail: `function.Server.Call` caches a built-in's answer only at a full commit id. `FunctionResolve` keeps
an empty commit empty (a test pins that, because a WebAssembly function with no commit reads no tree), so the
cache key was empty and the call ran every time, while `Repo.At` read the empty commit as HEAD anyway. The speed
study also said the demo never caches answers. That is not so: source answers are cached per snapshot
(`cached` in src/source/service.go) in public mode too. Only `RunQuery` (free SQL) is never cached, by design.

G3 in detail: `fixCommits` joined `advisory_refs` (the fix commit of each OSV record) with the repository's commits.
For golang/go few OSV records name a commit, while the project writes the CVE id in the fix commit's message.

G8 in detail: on the first full run (2026-11-30, 900 runs) the agent with ahto alone answered as often as git
but paid three to four times as much on three of the five families. The traces show why: each hot spot run
started with `source_get_schema` and no table, an answer of about 36 KB (around 10k tokens, most of them
uncached input), then one to three SQL queries. The regression family took 7.4 turns a run against git's 2
to 3, walking `source_list_history` and `source_get_commit` where git runs one `git log -S`.

### Duplicates

The speed side reported these; the places were looked up on 2026-11-30, and each is checked again when it is taken.

| Id | Duplicate | Where |
|---|---|---|
| D1 | List and stream pairs of the same tool | the MCP tool list (src/protocol/mcp.go) |
| D2 | The file stats, tree and file summary tools | `GetTree` and `GetFileSummary` in proto/ahto/source/v1/source.proto, and the stats built-ins over `StatsQuery` |
| D3 | Two branches that build the stats query | `StatsQuery` in src/query/workbench.go |
| D4 | The `files_at` macro next to `FindQuery` | src/query/query.go |
| D5 | Three caches | the built-in LRU in src/function, `cached` in src/source/service.go, and a third the speed side named |
| D6 | Two MCP code paths | src/protocol/mcp.go and src/agent/mcp.go |
| D7 | `repo` and `repository` for the same field | the proto |

## What was decided

- G7: `Call` asks for HEAD when a built-in is called with no commit, so the answer carries a full id and is cached
  like any other. WebAssembly functions keep their meaning: no commit, no tree.
- G3: `security_fix_commits` (and `known_exploited_fixes`) also read the commit messages. A CVE or GHSA id in a
  message, in any case, matches an advisory by its CVE alias or by its own id and takes its severity, KEV and
  EPSS. An id no advisory has is kept, with no severity, so it shows when the call asks for any severity and
  drops out when it asks for one. A new column, `found_by`, says `advisory` or `message`. When both find the same
  commit and advisory, one row is kept, `advisory`.
- Not taken: messages that say "security" or "vulnerability" without an id. They match far more than fixes and
  would need a classifier with its own measure of precision.
- G4 belongs to the speed script in ahto-site; its spec went to that side: one row per query, `git grep -n -F`
  against `source_search` at the same commit, cold and warm, the same three words the script already uses.
- G8: three history built-ins next to `hot_files`, through `function_call`: `co_changes` (the files that change
  in the same commits as a path, as `git log --full-diff --name-only -- path` counts them), `introduced_by` (the
  commits whose diff changes how many times a text appears, as `git log -S`) and a `since`/`until` window on
  `hot_files` (as `git log --since --until`, over commit times). Each answers in one call and a few rows.
  `GetSchema`'s description says to set `table`, since the whole listing runs to tens of kilobytes. The MCP
  server instructions name the three built-ins before SQL, and send SQL questions to `source_get_schema` with
  `table` set to each table the query needs (src/protocol/mcpsize.go, added after the built-ins merged).
- G9: an enum is read by the name a caller says: without its shared prefix, in any case, singular or plural
  (`commits` is `SEARCH_KIND_COMMIT`), in JSON and in a query string. A name that fits no value, or two, is
  refused with the list of names, so the next call can be right.
- G10: `max_bytes` and `skip` are read as a JSON number or as a string that holds a whole number (spaces
  around it allowed). The range checks stay: a string under 1024, a fraction or a word is refused as before.
- The other gaps and the duplicates stay open here, each with its id, to be taken one PR at a time.

## What was built

- src/function/service.go: a built-in with no commit resolves HEAD before the cache key.
- src/source/builtins.go: `fixCommits` reads message ids; the `found_by` column; the description says both ways.
- Tests: `TestFunctionResolve` now calls a built-in with no commit and expects the cached answer;
  `TestSecurityFixCommits` covers a CVE alias, a GHSA id in another case, an unknown id, text that only looks
  like an id, the severity filter and the KEV filter.
- docs/security.md says what the function matches.
- G8: src/query/history.go (the three queries), src/source/builtins.go (the manifests), the `GetSchema` and
  `Call` comments in the proto. `TestHistoryBuiltins` checks each against git on a fixture with a merged side
  branch, a branch never merged and a text added, moved, respaced and removed, with the read models derived
  and not.
- G9: src/protocol/transcode/enum.go, used by `FromJSON`, `Bind` and the query string. `TestEnumNames`.
- G10: `intArg` in src/protocol/mcpsize.go; `TestSizeOptions` takes `"400000"` and `" 20"` and refuses `"10"`,
  `"big"`, `"4096.5"`, `"-1"` and `true`.

## Proof

- `go test -tags=duckdb_arrow ./src/function/... ./src/source/` passes on 2026-11-30.
- `go test ./src/protocol/...` and `go test -tags=duckdb_arrow ./src/source/` pass on 2026-12-01
  (`TestEnumNames`, `TestHistoryBuiltins`).
- G9 on the History bench, security fix tasks, 12 tasks, one seed, 2026-12-01: ahto alone passes 12 of 12 at
  $0.026 a run in 2.6 turns, against $0.034 and 4.6 turns in the first run, where 67 calls were refused for an
  enum name. No call was refused this time. Plain git was $0.022 a run in the first run.
- G8 on the History bench, hot spot tasks, one seed, 2026-12-01, with the built-ins but not the instruction
  sentence: ahto alone still reads the whole schema first and costs about $0.077 a run, git with ahto about
  $0.022. The built-ins are not reached until the server instructions name them.
- G8 again, same 12 tasks and seed, 2026-12-01, with the instruction sentence: ahto alone passes 12 of 12 (was
  11 of 12) at $0.031 a run in 1.4 calls (was $0.079 and 2.3 calls). Git alone is $0.023 in 1.1 calls and git
  with ahto $0.024, so ahto alone is still about a third dearer on these tasks. `TestMCPPrompts` checks the
  instructions name the three built-ins.
- G10 on the History bench, ownership tasks, 12 tasks, one seed, 2026-12-01: ahto alone passes 12 of 12 at
  $0.029 a run in 2.0 turns with no refused call, against $0.031, 2.5 turns and 6 refused calls before.
- After the deploy, the speed side re-measures G3 (count against `git log --grep`) and G7 (`explain_symbol` with
  no commit, second call) on the demo.
