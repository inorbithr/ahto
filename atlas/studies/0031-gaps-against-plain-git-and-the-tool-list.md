---
kind: study
number: 31
title: Gaps against plain git and the tool list
status: in progress
date: 2026-11-30
public: true
summary: "Eighteen gaps (G1 to G18) and eight duplicates (D1 to D8) found by measuring ahto against plain git on a golang/go mirror on 2026-11-30, with an id for each. G3 (security fix commits found by message ids), G7 (a built-in call with no commit is now cached), G8 (history built-ins: co_changes, introduced_by, a hot_files window), G9 (enum names as callers say them), G10 (size arguments given as strings), G11 (MCP answers without empty fields) G5 (tool groups with /mcp?tools=; measured, they do not cut cost), G12 (numbers in built-in arguments), G13 (a commit hit names one commit) G14 (blame by author), G16 (a symbol's line is its declaration line), G17 (hot_files over the last N commits) and G18 (exported_api for one type) are fixed; the rest are planned here. G19 to G25 and D9 (2026-12-02) extend the list to general coding work: what to know before an edit, tests to run, history since a ref, own runs, edit scope and snapshots; planned."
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
| G11 | Answer size | History bench, full run of 2026-12-01: a hot spot run with ahto alone in one call took about 5,700 uncached input tokens against git's 3,600; the `hot_files` answer was 5,827 bytes, git's five lines a few hundred | the MCP answer wrote every empty list (`ints`, `floats`, `bools`, `blobs`, `nulls` on each column, `logs`) and null, and agents left `limit` at its default of 50 rows when the question asked for five |
| G12 | Built-in arguments as numbers | History bench (hot spot, seed 1, 2026-12-01): ahto alone sent `args` `{"limit": 5}`; the call was refused and retried, about one retry a run | `args` is a `map<string,string>`, so a number or a bool in it was refused, while agents write a count as a number |
| G13 | Commit hits name two commits | security fix runs called `source_get_commit` after `source_search` with kind commits, to tell the hit's commit from the `commit` field beside it | a hit's `commit` was the head the search read, also for a commit hit, whose own id sits in `commit_hit.oid` |
| G14 | Who owns a file's lines | History bench (ownership, lines kind, seed 1, 2026-12-01): ahto alone cost $0.026 to $0.050 a run against git's $0.023, with 4.8k to 10.4k input tokens | `source_get_blame` answers every hunk and commit; the agent needs only lines per author, which `git blame` piped to a count gives in a few lines |
| G15 | A new folder per run | History bench, full run on the current build, 2026-12-01: every ahto alone run wrote about 3.9k tokens to the prompt cache, about half of its $0.021; two `claude -p` calls in one folder wrote 2,417 tokens then none ($0.0098 then $0.0004), in a new folder each wrote 2,417 again | the bench gave each ahto alone run an empty `Dir`, so `runProcess` made a new temp folder; the CLI's system prompt names its folder, so the cache missed it every run. The git arms reuse one clone folder per repository and pay it once |
| G16 | A symbol's line | History bench, lookup family, definition kind, 2026-12-01: ahto alone was wrong 6 of 6 times, each by the length of the doc comment | `symbols.start_line` counts from the doc comment; `source_search`, `explain_symbol` and `exported_api` each answered it as the symbol's line |
| G17 | The last N commits | lookup family, recent hot kind: ahto alone read the history in one large answer, $0.050 a run against git's $0.021 | `hot_files` took a time window but not a count of commits, so `git log -n N` had no built-in |
| G18 | One type's methods | lookup family, methods kind: ahto alone took 6.3 turns and $0.049 a run against git's 2.7 and $0.028 | `exported_api` listed a whole path; nothing kept one type's members, so agents read files and wrote SQL |
| G19 | Before changing a symbol or file | read on main at 5b28328, 2026-12-02 | `explain_symbol` answers definition, doc, callers, callees, references, tests, history and owners, but has no co-change or security section, and takes a symbol name, not a path |
| G20 | Which tests to run | read on main at 5b28328, 2026-12-02 | `impact` and `explain_symbol` list test files reached by calls or references, not what to run (package and test names); `ahto check plan` takes no set of changed paths |
| G21 | History since a commit or tag | read on main at 5b28328, 2026-12-02 | `since` on `source_list_history` and `source_stream_history` is a time only (proto/ahto/source/v1/source.proto:1005, :1032) |
| G22 | Why a line exists | read on main at 5b28328, 2026-12-02 | the `history` section of `explain_symbol` has commit subjects, not bodies |
| G23 | An agent's own runs | read on main at 5b28328, 2026-12-02 | `run_changes` and `run_summary` answer admins only, so an agent cannot read its own earlier runs |
| G24 | Edit scope of a run | read on main at 5b28328, 2026-12-02 | a run's patch is refused for `.git`, submodule and escaping-symlink paths, but a run cannot be held to the paths it said it would change |
| G25 | Snapshots | read on main at 5b28328, 2026-12-02 | `Capabilities.Snapshot` (src/sandbox/sandbox.go:75) is set by no provider (RFC 0028) |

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

G19 to G25 in detail: on 2026-12-02 the list was extended from history questions to general coding work,
where an agent reads code, edits it and runs tests until they pass. Most of its calls go to what it must know
before an edit, what else the edit touches, which tests to run and what a run did. Most of the engines exist:
`explain_symbol`, `impact` (diff or paths in; changed symbols, callers, tests and co-changed files out), `co_changes`,
`symbol_history`, `run_changes`, the workspace patch check (RFC 0023) and the egress gate (RFC 0022). The gaps are
the sections and inputs above. Across repositories, built-ins already run over up to 50 (ADR 0030); lake sharing
between peers is RFC 0008 chunk 5 and is not built.

The front page shows a History bench run of 2026-12-01 (ahto alone 100.0% pass@1, $0.008 and 7.5 s a try; files
and git 99.3%, $0.023 and 13.2 s). RFC 0031 holds the full run of 2026-11-30, where ahto alone was behind (0.943,
$0.060, 12 s), and the Proof below holds the 2026-12-01 family runs. The full 2026-12-01 run is not in the atlas
yet, so the front page cites numbers no document here holds.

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
| D8 | Three readers of a symbol's line, each from `start_line` | `SearchSymbols` (src/query/search.go), `explain_symbol` and `exported_api` (src/source/agenttools.go, builtins.go); folded into `query.DeclLineSQL` with G16 |
| D9 | Co-change computed twice | `query.CoChangesQuery` behind `co_changes` (src/source/builtins.go:170), every reachable non-merge commit; inline SQL in `impact` (src/source/agenttools.go:561) over first-parent history; they can disagree on merges, side branches and renames |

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
- G11: an MCP answer leaves out object fields that hold nothing (null, `""`, `[]`, `{}`), at any depth. Lists keep
  every item, since a place in a list means something (a column's values and its nulls), so empty-string list
  items stay, and so do zeros and false: a count of 0 still reads 0. Note 2026-12-02: `""` was added to the
  dropped values (src/protocol/mcpsize.go); `function_*` rows answers lose empty-string fields too, for
  example an error row reads `{"error":{"message":"boom"}}`. REST answers keep every field, so their shape stays fixed.
  The server instructions say that a built-in that ranks takes `args.limit`, to set to the number asked for.
- G5: tools come in groups, a tool's group being its name up to the first `_` (`source`, `function`,
  `security`, `task`, `agent` and so on). `/mcp?tools=source,function` lists only those groups; `brief` and
  `full` sit in the same list, and no group keeps every tool, so today's clients see no change. The gateway
  keeps one MCP server per view (up to 64) and updates each when the backends load, so a session that stays
  open hears `list_changed`. A word that is neither `brief`, `full` nor a group name is refused with the reason.
  Measured on 2026-12-01: the whole list is 98 tools and 44,617 bytes; `source,function,security` is 52 tools
  and 25,182 bytes; `source,function` 44 tools and 20,808 bytes. The server instructions name the parameter.
  Not taken here: D1 (list and stream pairs), which groups do not remove; it stays open.
- G12: a `map<string,string>` field takes a JSON number or a bool as its text, so `args` of `{"limit": 5}`
  reads as `"5"`. Other value types stay refused.
- G13: a search hit's `commit` is the commit the hit is in. For a commit hit that is its own id, the same as
  `commit_hit.oid`; for a file or line hit it stays the head the search read.
- G14: `source_get_blame` takes `authors_only`. It answers, for the whole file or the lines asked, how many
  lines each author last changed and in how many commits, most lines first, with no hunks. Authors are told
  apart by email, or by name when the email is empty; in public mode the email is not sent. The server
  instructions name it for who changed most lines of a file.
- G15: every ahto alone run works in one empty folder, `ahto-only` under `-work`, as the git arms work in one
  clone per repository. A person runs their agent in one project folder, so this is the usual case, not a
  bench trick. `-work` now defaults to one new temp folder for the clones and this folder together.
- G16: a symbol's line is the line it declares its name on: the line after its last doc comment line, else
  `start_line` (`query.DeclLineSQL`). `source_search` (`SymbolHit.start_line`), `explain_symbol` and
  `exported_api` answer it. The meaning of `SymbolHit.start_line` changes with it, which the proto says; the
  lake column keeps its meaning, a symbol's span with its comment. `largest_functions` and
  `duplicate_functions` answer it too since 2026-12-02 (issue 294); their `lines` still count the span
  with the comment.
  Every built-in column has a description (issue 304), also those of `shared_authors` and `relevant_tests`
  added after it (2026-12-02); `TestBuiltinColumnsDescribed` keeps it so.
- G17: `hot_files` takes `last`, the newest N non-merge commits by commit time, as `git log --no-merges -n N`.
- G18: `exported_api` takes `container`, the members of one type, a leading `*` ignored. With no container it
  leaves fields out, as before.
- G16 to G18: the server instructions name one tool per question kind of the lookup family.
- D9 then G19: `CoChangesQuery` gains a form over a set of paths (it takes one path; `impact` has many), and `impact` uses it. `explain_symbol` gains a `co_change` section from the same query and
  a `security` section from the findings for the definition's path; a path target routes to `impact` with `paths`.
- G20: each test row of `impact` also says what to run (for Go, the package and a `-run` pattern of the tests
  reached), and `ahto check plan` takes `--paths` or a diff and names the checks those paths feed.
- G21: `since` also takes a commit or tag, read as commits reachable from `commit` and not from `since`.
- G22: the `history` section adds the first paragraph of the commit body, bounded.
- G23: `run_changes` and `run_summary` answer a caller's own runs to that caller; other runs stay admin only.
- G24: a run may name the paths it will change; the workspace check refuses a patch outside them before Apply and
  records the refused paths in the run's events.
- G25 waits for a provider that can snapshot. A run is discardable already: its patch reaches the tree only when
  it is applied.
- G19 to G25 rank in that order by benefit for the cost. Check `similar_code` across repositories before building
  anything new for it. The full 2026-12-01 History bench run goes into RFC 0031 with its date and build.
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
- G11: `prune` in src/protocol/mcpsize.go, called on every tool answer in src/protocol/mcp.go before `fit`;
  the `limit` sentence in the instructions. `TestPrune` covers nested empties, list places, zeros, escaped
  text and numbers kept as written.
- G5: src/protocol/mcpviews.go (the view, `requestView`, one server per view), the instructions sentence in
  src/protocol/mcpsize.go, docs/gateway.md. `TestMCPToolGroups` lists and calls through views and refuses a word that is no group;
  `TestMCPToolsChange` opens a view of one group before its backend loads and sees its tools after;
  `TestRequestView` covers the order of brief and full, case and repeats.
- G12: `mapStrings` in src/protocol/transcode/enum.go, called by `fixEnums` on map fields. `TestMapStrings`.
- G13: `searchPart` in src/source/search.go; the `SearchHit.commit` comment in the proto. `TestSearch` checks
  that a commit hit's `commit` is its own id and every other hit's is the head.
- G14: `authors_only`, `BlameAuthor` and `GetBlameResponse.authors` in the proto; `blameAuthors` in
  src/source/workbench.go, over the cached whole-file blame; the sentence in src/protocol/mcpsize.go.
  `TestBlameMatchGit` checks each author's line count against `git blame`, the order, and that no hunks come
  back.

- G15: `ahtoDir` in src/bench/history/run.go, set for the ahto_only arm.

- G16 to G18: `DeclLineSQL` in src/query/search.go; `last` in `HotWindowQuery` (src/query/history.go) and the
  `hot_files` manifest; `container` in the `exported_api` manifest (src/source/builtins.go); the tool sentences
  in src/protocol/mcpsize.go. `TestAgentTools` checks the definition line and the container,
  `TestHistoryBuiltins` checks `last` against `git log --no-merges -n 3`, `TestSearch` checks a hit's line, and
  `TestMCPPrompts` the instructions. Each failed before the change.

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
- Full History bench, all 60 tasks, five seeds, 900 runs, 2026-12-01, with G8 to G10 in: pass@1 is 0.993
  for git alone, 1.000 for git with ahto and 0.997 for ahto alone (pass^5 0.967, 1.000 and 0.983). The cost
  a run is $0.024, $0.029 and $0.030, and the time 13 s, 13 s and 9 s. Ahto alone answers as often as git and
  faster, but still costs about a quarter more. By family it wins on blast radius and loses on hot spot
  ($0.036 against $0.019), ownership ($0.032 against $0.020) and security fix ($0.030 against $0.022).
- G11 on the History bench, hot spot, ownership and security fix, 36 tasks, seed 1, 2026-12-01, ahto alone:
  36 of 36 pass. The mean cost a run falls from $0.036 to $0.029 on hot spot (uncached input from 6,814 to
  4,522 tokens), from $0.032 to $0.030 on ownership and from $0.029 to $0.027 on security fix, against the
  same seed of the full run. Git alone is $0.019, $0.020 and $0.022 there, so the gap narrows but stays.
  `go test -tags duckdb_arrow ./src/protocol/...` passes (`TestPrune`).
- G5 on the History bench, all five families, 60 tasks, one seed, 2026-12-01, ahto alone, the brief list: the
  whole list (98 tools) passes 60 of 60 at $0.029 a run (median $0.026) in 1.4 calls; `?tools=source,function,security`
  (52 tools) passes 60 of 60 at $0.030 (median $0.026) in 1.7 calls. Groups do not make these tasks cheaper:
  with the brief list and the instructions naming the built-ins, agents already reach the right tool in one or
  two calls, so the 15 turns G5 recorded no longer show. Groups stay as an option for a client that wants a
  shorter list; they are not a cost fix. `go test -tags duckdb_arrow ./src/protocol/...` passes.
- G12 to G14 on the History bench, hot spot, ownership and security fix, 36 tasks, seed 1, 2026-12-01, ahto
  alone: 36 of 36 pass. Mean cost a run, against the G11 run and git alone on the same seed of the full run:
  hot spot $0.025 (was $0.029; git $0.020), ownership $0.025 (was $0.030; git $0.023), security fix $0.020
  (was $0.027; git $0.025). Each hot spot run now makes one call where it made two (G12). Each ownership run
  that asks who changed most lines calls `source_get_blame` with `authors_only` and costs $0.020 to $0.023,
  where the whole blame cost $0.026 to $0.050 (G14). Security fix runs make one call where they made 1.75
  (G13). The ownership mean holds one run that paid to write the prompt cache ($0.068, the first of the run);
  without it the family is $0.021. Ahto alone is now cheaper than git on security fix and ownership and still
  dearer on hot spot, where one of 12 runs read the schema three times and wrote SQL after the built-in.
  `go test -tags duckdb_arrow ./src/source/ ./src/protocol/...` passes.
- Full History bench, all 60 tasks, five seeds, 900 runs, 2026-12-01, with G12 to G14 in and before G15:
  pass@1 is 0.990 for git alone, 1.000 for git with ahto and 1.000 for ahto alone. The cost
  a run is $0.023, $0.030 and $0.022, and the time 9 s, 9 s and 6 s. Ahto alone answers every task, in one
  call, and is a little cheaper than git overall, but dearer on hot spot ($0.022 against $0.021) and
  ownership ($0.021 against $0.020).
- G15 on the History bench, all five families, 60 tasks, seed 1, 2026-12-01, ahto alone with
  `?tools=source,function`: 60 of 60 pass. With one folder for every run the mean cost a run is $0.0147, against
  $0.0225 the same tasks, seed and view cost with a new folder per run. Uncached input falls from about 4.4k to
  2.3k tokens a run. By family, against git alone in the full run of the same build (five seeds, 2026-12-01):
  blast radius $0.015 (git $0.033), hot spot $0.014 (git $0.021), ownership $0.017 (git $0.020), regression
  $0.015 (git $0.022), security fix $0.013 (git $0.022). Each ahto alone run takes 5.5 to 6.9 s and 1.0 to 1.3
  calls; git alone takes 6.8 to 15.2 s and 1.1 to 4.5 calls. Ahto alone is now cheaper and faster than git on
  every family. `go vet` and `go test ./src/bench/history/` pass.
- Full History bench, all 60 tasks, five seeds, 900 runs, 2026-12-01, with G15 in and ahto served with
  `?tools=source,function`: pass@1 is 0.993 for git alone, 1.000 for git with ahto and 1.000 for ahto alone. The
  cost a run is $0.023, $0.028 and $0.008, the time 13.2 s, 12.5 s and 7.5 s, and the calls 2.1, 2.1 and 1.1.
  Ahto alone is 63% cheaper and 43% faster than git alone. It wins every family. Cost and time against git alone:
  ownership $0.008 against $0.019 (8.2 s against 10.4 s), blast radius $0.009 against $0.034 (7.9 s against 20.0 s),
  regression $0.009 against $0.021 (7.2 s against 13.7 s), security fix $0.007 against $0.021 (6.9 s against
  11.5 s), hot spot $0.009 against $0.020 (7.2 s against 10.2 s). Git alone missed 2 of its 300 runs, one on
  ownership and one on blast radius. `bench history report -json` (PR #198) writes this run as the site's bench
  file, and the site's `/proof` page shows it by family and by question.
- After the deploy, the speed side re-measures G3 (count against `git log --grep`) and G7 (`explain_symbol` with
  no commit, second call) on the demo.
- G16 to G18 on the History bench, lookup family, 16 tasks, three seeds, sonnet, 2026-12-01: ahto alone passes
  48 of 48 (was 42 of 48) in 2.02 turns at $0.015 a run (was 3.27 and $0.028), 5.9 s a run. Git alone passes
  46 of 48 in 2.25 turns at $0.024, 6.3 s. Details in Study 0009. `go test -tags duckdb_arrow ./src/source/
  ./src/query/ ./src/protocol/... ./src/function/... ./src/bench/...` passes.
- G19 to G25 and D9 read on main at 5b28328 on 2026-12-02: `explain_symbol` sections at
  src/source/agenttools.go:308-339, the `impact` co-change SQL at :561, `co_changes` at src/source/builtins.go:170,
  `Snapshot` at src/sandbox/sandbox.go:75, history `since` at proto/ahto/source/v1/source.proto:1005 and :1032.
  Front page numbers read from ahto.dev on 2026-12-02.

## G26: source_get_file took about a second (2026-12-02)

What was asked: `source_get_file` (gRPC `GetFile`) took 760 to 1160 ms for one file on a running gateway, over three
calls in its log, where `git show` is instant. A `start_line` past the end of the file took 265 to 300 ms only to be
refused. A read should cost a few milliseconds plus the blob read.

Method: `BenchmarkGetFile`, `BenchmarkGetFilePastEnd` and `TestGetFileBreakdown` in `src/source/getfile_bench_test.go`
use the generated repository of `agenttools_bench_test.go` (1500 commits, 100 files, parsed lake with the read
models), the hot file `p0/f0.go` read with content and a line range. Every iteration of the benchmarks asks for a
different range, as an agent paging through a file does, so no two requests are equal. Run on one Mac (14 cores),
`-benchtime 200x -count 3`, on main at 82ab8ac and on the change. The test times each part of one cold read.

Where the time went (one cold `GetFile`, 20 runs each):

| Part | Time |
|---|---|
| `query.Repo.File`, whole | 15.2 ms |
| of it: `Lookup` of the directory | 1.7 ms |
| of it: `entries` (tree entry, `stats` over `path_changes`) | 6.5 ms |
| of it: `owners` | 1.7 ms |
| of it: co-changes SQL | 4.5 ms |
| `Repo.Logins` (read once per `Repo`) | under 0.1 us |
| blob read through the held cat-file stream | 0.06 ms |
| `fileText` | 0.001 ms |
| `manifestCounts` for a non-manifest file | 0.0002 ms |
| `manifestCounts` for a `go.mod` | 0.002 ms |

So the cost is `query.Repo.File`, four SQL reads over the history. The blob, `fileText`, `Logins` and
`manifestCounts` are not the cause; the first guess (Logins on every call) was wrong, it is cached.

Cause: `Server.file` (src/source/service.go) cached the answer under the whole request, including `content`,
`start_line` and `end_line`. Those only choose the text `GetFile` cuts from the blob after `file` returns, yet each
new range of the same file missed the cache and ran the four SQL reads again. A refusal for a `start_line` past the
end comes after `file` returns, so each retry with a new `start_line` paid the whole cost again.

Decision: key `file` by repository, commit and path only. The answer carries the same fields and the same meaning;
nothing in the response changes. Not done, and why: a cheaper owners and co-changes computation or a lazy one would
change the first read of a file and needs the SQL rewritten; it is a larger change with its own risk, left open
below. Validating `start_line` before the costly work is not possible without the blob's line count, and with the
shared key the refusal now costs a blob read.

What changed, measured on the same repository (mean of three runs of 200 calls):

| Call | Before | After |
|---|---|---|
| `GetFile` with content and a new range each call | 15.2 ms | 0.069 ms |
| `GetFile` with `start_line` past the end (refused) | 15.1 ms | 0.065 ms |

The first read of a file is unchanged by this change (15 ms on the bench repository, `query.Repo.File`). The first
read was then measured on real repositories, cold (a file never read since the gateway started), through the REST
and MCP surfaces of a gateway built from this branch, on one Mac with no other load:

| Repository (commits) | Cold `GetFile`, read models current | Cold, base tables (read models forced off) | Eight cold reads at once |
|---|---|---|---|
| bench (1500) | 15 ms | not measured | not measured |
| a Go tools clone (11053) | 19 to 28 ms | not measured | not measured |
| the Go compiler and library (69309 commits, 379272 trees, 253019 blobs) | 28 to 60 ms (12 files over REST, hot ones included) | 54 to 86 ms | 32 to 82 ms each |

Second read of the same file: 3 ms over REST. A `start_line` past the end of a file never read before: 34 ms over MCP
(the gateway log `duration` of that call is 32.8 ms), the same cost as a cold read, since the refusal comes after
`File`. The cold cost grows slowly with history (15 to 60 ms from 1500 to 69309 commits) and does not reach 760 ms
on any repository tried, with read models on or off, with eight reads at once, or through MCP.

Finding: the 760 to 1160 ms and 265 to 300 ms of the gateway log are not reproduced. What differs on that gateway is
not known: its lake size, disk, other work running at the same time (a sync, a derive, other tool calls) and whether
the call came right after a snapshot change are all candidates. The cache-key fix removes the repeated cost for sure;
the cold cost on that gateway needs its own timing (issue linked from the PR). Not changed: `File` stays four SQL
reads, because no repository tried shows it to be the bottleneck, and a rewrite without a measured target would add
risk to every answer field.

Built: the key in `Server.file`; `TestGetFileRangesShareOneAnswer` (fails before with five cached answers for one file,
passes with one); the benchmarks above. No duplicate implementation of this cache or of the owners and
co-changes computation was found.

## G26 follow-up: a log line for slow source calls (#348, 2026-12-02)

What was asked: three first `source_get_file` reads on a live gateway took 760 to 1160 ms while the same read alone
takes 15 to 86 ms (issue #348). The gateway's `call` line (src/protocol/invoke.go) has the tool, the code and the
duration but not the repository or the phase, so the cause cannot be read from the log. The cause is not known;
this change does not fix the slowness, it makes the next occurrence explain itself.

What was found (main at 5592832): no slow-call log, timing helper or threshold for source calls existed. The nearest
are the `took` on the warm-up lines (src/source/posture.go:179, src/source/repositories.go:231) and the `duration` on
the call line and on the binary route (src/protocol/binary.go:136); each logs one duration only, so none was reused
as is. `lake.limits` is the settings pattern for bounds (`query_time`, `query_wait`), so the threshold lives there.

What was decided and built:

- `lake.limits.slow_call`, default 250 ms (src/lake/settings.go, docs/configuration.md). Negative turns the line off,
  0 logs every call (used by the test).
- `cached()` (src/source/service.go) now records the acquire time, the repository id, the snapshot's manifest seq and
  whether the cache answered. Every call that goes through it can log; `GetFile` adds the phases.
- `query.Repo.FileTimed` takes an optional `*query.FileTimings` (lookup, entries/stats, owners, co-changes; the
  history chain is counted with the owners). `File` calls it with nil and reads no clock, so no call that does not
  ask pays for it. No global.
- One Info line, `slow source call`, when the call took `slow_call` or longer. Fields: `method`, `repo` (the
  RepoID, never a URL), `manifest_seq`, `cache_hit`, `total_ms`, `acquire_ms`, and for `GetFile` `lookup_ms`,
  `entries_ms`, `owners_ms`, `cochanges_ms` (a cache miss only) and `blob_ms`.
- The line never holds the path, the query text, a search pattern, a header, a token or file contents: a path or a
  query can be a customer's data (the same rule as the call line, which logs "never the arguments or the
  answers"). The repository id says which lake size to compare against, which is what #348 needs. The test checks
  that the path is absent.

Tests: `TestSlowSourceCallLog` (threshold 0: fields, miss then hit, no path) and `TestSlowSourceCallLogQuiet` (a
fast call and a negative threshold log nothing), in src/source/slowcall_test.go; the default is checked in
src/lake/lake_test.go.

Not done: a live gateway has not yet produced a line; the hypotheses in #348 (cold page cache, a larger repository,
the development build) stay open until one does. Methods other than `GetFile` log the shared fields only.

## G26 follow-up: source_search took about a second, and the slow phase (2026-12-02)

What was asked: source_search stayed near 1.2 s on a laptop gateway after #350, and #350 times only GetFile. Time
Search with the same timer, find the slow phase, fix it, and make measuring a task's tool latency routine.

What was found (a scratch lake of golang/go pinned at 4f55df07b9744679e23218b5b277f6de9cb4bed7, one repository, a
laptop, slow_call 0, `ListenAndServeTLS`, limit 3, kinds all):

- Search now logs the same `slow source call` line with `repos`, `partial`, `head_ms` and one `<kind>_ms` per kind
  (the slowest part of that kind). `callTrace` and `SlowCall` are the #350 timer; there is no second one. No query
  text is logged (ADR 0043); the test checks that.
- One line, before: `total_ms` 648, `symbol_ms` 646, `commit_ms` 110, `code_ms` 153 (the 150 ms git grep budget,
  `partial: true`), `file_ms` 58, `person_ms` 43. The parts run in parallel, so the total is the slowest: symbol.
- Cause, measured by timing variants of the query inside SearchSymbols (temporary, removed): the symbol join over
  the head's files and the 16.2 million rows of `symbols` costs 100 ms without `count(*) OVER ()`, 65 ms as a bare
  filtered count, and 550-650 ms with the window in the same SELECT. With the window DuckDB did not narrow the
  join to the head's blobs (hypothesis: the window blocks the filter pushdown; the plan was not read).
  A `MATERIALIZED` CTE for the matches, the window and LIMIT over it, and the doc-comment line read for the limit
  rows only, took 260-300 ms.
- Cold GetFile owners (about 160 ms in the brief): not reproduced. On this lake the first GetFile of a fresh
  gateway had `owners_ms` 3.5 of 54 total. The brief's number came from another lake; it stays open until a live
  line from that gateway shows it.

What was decided and built: SearchSymbols in src/query/search.go uses the materialized CTE (same columns, same
order: rank, NOT exported, name, path, start_line; same total). Answers are identical: the symbol answers for three
queries are byte-equal before and after, and the Search tests in src/source/search_test.go still pass.

Before and after, `symbol_ms`, same binary pair interleaved on a busy laptop (load average 40-65, so absolute
numbers are inflated; the ratio holds):

| run | before (symbol_ms) | after (symbol_ms) |
|---|---|---|
| fresh process, queries 1-3 | 6598, 5398, 2001 | 584, 300, 291 |
| fresh process, queries 1-3 | 4416, 916, 676 | 335, 326, 357 |
| quiet machine, single query | 646 | 260-300 |

Commit and code phases measured (2026-12-03, #403; golang/go at the pinned commit, 68,999 commits, one repository,
a laptop at load average 12, slow_call 0, 7 different queries, limit 3, kinds all, then one kind alone):

- All kinds together: `total_ms` 190-440. `commit_ms` 170-440, `symbol_ms` 190-390, `code_ms` 152-176 (`partial`
  true in 6 of 7 queries), `file_ms` 60-100, `person_ms` 45-155.
- One kind alone: commit 92-127 ms, code 50-82 ms when git grep finishes and the 153 ms budget when it does not,
  symbol 137-264 ms. So most of the commit time in the full search is the parts sharing the CPU.
- Commit cause: the match reads every commit message (40.6 MB in 68,999 rows, one DuckDB row group, so one thread).
  Timed with `ahto query sql` (process start, about 50 ms, included): `contains(lower(message), ...)` 150-170 ms,
  `ilike` 140 ms, `contains` without `lower` 110 ms, bare `count(*)` 50 ms. A MATERIALIZED match CTE with the join
  after it was 140-170 ms: no gain. The total in the answer needs every match counted, so the scan cannot stop early.
- Code cause: `git grep` reads a tree on one thread: 170-200 ms for all of golang/go (177 MB, 78% under src/),
  so a rare word cannot finish in the 150 ms budget. Cutting the tree into pathspecs and running 4 greps side by side
  was tried and then dropped: the code phase moves to an in-memory index of the head tree (another session), so
  it was not kept.

Decided: no code change for the commit phase from this study. A query rewrite gains under 15%; a real cut needs
the lowercased messages kept in memory or indexed per snapshot (about 40 MB for golang/go), which is the same shape as
the code index and should be decided with it. #403 stays open.

Bench rows for tools (2026-12-02): `scripts/speed.sh` now times the tool calls on every bench, so a slow tool
shows up in the numbers and not only in a log line (rows: atlas/rfc/0010, "Built (2026-12-02)"). `commit_ms`
(110-290 ms) is the next slowest search part and was not touched.

Method: the script starts one gateway of its own on a free loopback port and times the REST routes behind
`source_get_file` and `source_search` with a fresh `curl` process per run, the same `measure` helper and `row` shape
as the other rows, so client start-up is in every number. `get_file_cold` is the first `GetFile` of a fresh gateway
(one run); every other row is the median of 5 runs. The file is `src/runtime/proc.go`, lines 1 to 100; the past-end
row asks for `start_line` 10,000,000; the three searches use every kind and 3 hits of each: a symbol
(`ListenAndServeTLS`), a phrase (`func main`) and the lake's most frequent author's name. Repository: the pinned
golang/go lake (68,999 commits, 16,513 files, one repository). Machine: a laptop (Apple M4 Pro, 48 GB), `ROWS=tools`,
one repetition set of 5, binary built from this branch.

Result, seconds, on a laptop with a load average of 25, so the absolute numbers are inflated:

| Row | Median | Min to max | Answer |
|---|---|---|---|
| `get_file_cold` | 0.080 | one run | 100 lines |
| `get_file_warm` | 0.013 | 0.011 to 0.024 | 100 lines (`git show` and `head`: 0.017) |
| `get_file_past_end` | 0.015 | 0.011 to 0.024 | refused, HTTP 400 |
| `search_symbol` | 0.516 | 0.335 to 0.644 | 8 hits |
| `search_phrase` | 0.564 | 0.488 to 0.730 | 8 hits |
| `search_author` | 0.444 | 0.381 to 0.598 | 7 hits |

An earlier set of the same rows, a few minutes before at load 20 to 30, gave `get_file_cold` 0.093 and 0.128,
`get_file_warm` 0.013 and 0.027, `get_file_past_end` 0.012 and 0.031, `search_symbol` 0.74, `search_phrase` 0.63 and
`search_author` 0.58. The spread is the machine's load, not the code; compare rows only from runs at a similar load
(the document records `load_avg`).

Reading: a warm read and the refusal both cost a few milliseconds over the `curl` floor, as G26 asked, and the first
read of a fresh gateway is 80 to 130 ms. Search is the slow tool, about half a second on a busy laptop. No query text
is in the document: the shown commands name `<symbol>`, `<phrase>` and `<author>`.

Duplicates checked: `cli/bench.go`, `entrypoint/bench` and `src/bench/history` time whole agent runs (`rec.Seconds`)
and never a tool call, so nothing there was folded in. The server-side timer is the #350 `callTrace`; the Go
benchmarks `BenchmarkGetFile` and `BenchmarkGetFilePastEnd` time one call in process. They measure other layers and
none is a copy of another. Inside `speed.sh` the three curl helpers share one argument builder (`qa`).

## G27: MCP answers carried fields that said nothing (2026-12-02)

Asked: make MCP tool answers as small as possible without losing information (RFC 0043 D3), measured with
`mise run bench:mcp` before and after.

Found (bench, Apple M4 Pro, count 5, wire bytes): explain_symbol 9605 warm and 25989 cold, impact 8924 warm and 16526
cold, get_file 3464 warm. In explain_symbol, all 274 rows said `matched` "name"; owner, co_change and security rows had
null path and line cells; caller details repeated "of F0_0_0 at p0/f0.go:4" although the name has one definition. In
get_file every owner had `name_source` NAME_SOURCE_UNSPECIFIED and the entry had five false flags.

Decided: leave the `matched` value null for a name match (the column then drops out), drop a column that is null in
every row and trim null cells at the end of a row (`mcprows.go`), drop a false and an unspecified enum in an object
(`prune`), and name the definition in a caller or reference detail only when the name has several. A zero is never
dropped: proto3 cannot tell a count or line 0 from absent, so only false and unspecified enums are default-dropped.
JSON escaping was left alone. The `compactBatch` of the backup branch `perf-bench-compact-rows-2026-12-02` is
superseded by `mcprows.go` and was not merged.

Built, after (wire bytes): explain_symbol 8274 warm and 21095 cold, impact 8922 warm and 16510 cold, get_file 3024
warm. The impact answer is almost unchanged because its rows are mostly full. ns/op in the after run is not
comparable to the before run (machine under other load); allocations fell (explain_symbol warm 6642 to about 6090).
Tests: `TestPrune`, `TestMCPRowsLeaveOutNulls`, `TestMCPCallPayload` (`checkMCPShape`), and the callers-detail check in
`agenttools_test.go`. Duplicated MCP test setup was found and left for a later PR: `serveWith` in `source_test.go`,
the inline server in `function_test.go`, and `benchMCP`.
||||||| 0ab08ce9
## G26 follow-up: a log line for slow source calls (#348, 2026-12-02)

What was asked: three first `source_get_file` reads on a live gateway took 760 to 1160 ms while the same read alone
takes 15 to 86 ms (issue #348). The gateway's `call` line (src/protocol/invoke.go) has the tool, the code and the
duration but not the repository or the phase, so the cause cannot be read from the log. The cause is not known;
this change does not fix the slowness, it makes the next occurrence explain itself.

What was found (main at 5592832): no slow-call log, timing helper or threshold for source calls existed. The nearest
are the `took` on the warm-up lines (src/source/posture.go:179, src/source/repositories.go:231) and the `duration` on
the call line and on the binary route (src/protocol/binary.go:136); each logs one duration only, so none was reused
as is. `lake.limits` is the settings pattern for bounds (`query_time`, `query_wait`), so the threshold lives there.

What was decided and built:

- `lake.limits.slow_call`, default 250 ms (src/lake/settings.go, docs/configuration.md). Negative turns the line off,
  0 logs every call (used by the test).
- `cached()` (src/source/service.go) now records the acquire time, the repository id, the snapshot's manifest seq and
  whether the cache answered. Every call that goes through it can log; `GetFile` adds the phases.
- `query.Repo.FileTimed` takes an optional `*query.FileTimings` (lookup, entries/stats, owners, co-changes; the
  history chain is counted with the owners). `File` calls it with nil and reads no clock, so no call that does not
  ask pays for it. No global.
- One Info line, `slow source call`, when the call took `slow_call` or longer. Fields: `method`, `repo` (the
  RepoID, never a URL), `manifest_seq`, `cache_hit`, `total_ms`, `acquire_ms`, and for `GetFile` `lookup_ms`,
  `entries_ms`, `owners_ms`, `cochanges_ms` (a cache miss only) and `blob_ms`.
- The line never holds the path, the query text, a search pattern, a header, a token or file contents: a path or a
  query can be a customer's data (the same rule as the call line, which logs "never the arguments or the
  answers"). The repository id says which lake size to compare against, which is what #348 needs. The test checks
  that the path is absent.

Tests: `TestSlowSourceCallLog` (threshold 0: fields, miss then hit, no path) and `TestSlowSourceCallLogQuiet` (a
fast call and a negative threshold log nothing), in src/source/slowcall_test.go; the default is checked in
src/lake/lake_test.go.

Not done: a live gateway has not yet produced a line; the hypotheses in #348 (cold page cache, a larger repository,
the development build) stay open until one does. Methods other than `GetFile` log the shared fields only.

## G26 follow-up: the first get_file of a new manifest (#348, 2026-12-02)

What was asked: after the slow-call line, (1) refuse a `start_line` past the end of the file before paying for
owners and co-changes, (2) make the cold `query.Repo.File` cheaper, (3) study whether a file answer is valid across
manifests, since a busy gateway installs one about every 2 s and the per-state cache (`cached()`) starts empty each time.

What was found (bench repo, `BenchmarkGetFileCold`, quiet machine, min of 8 runs of 15 iterations, cold state):

- Phases of a cold whole-file read: lookup about 14 ms, entries about 35 to 42 ms (the stats query and the first
  chain, graph and fp_chain build, all per state), owners about 24 to 26 ms, co-changes about 11 ms. Owners and
  co-changes were read one after the other.
- A past-end `start_line` paid all of it (62 ms min) only to be refused afterwards.
- Validity across manifests: owners and co-changes follow the first-parent history up to the resolved commit, the
  `.mailmap` at the repository's snapshot head, and the profiles read from `author_logins`, which a sync changes
  without a new snapshot. So (repo, commit, path) alone is not valid; with the lake id, the repository's snapshot, the
  `author_logins` file fingerprint, the public flag and the resolved commit it is. A new manifest for another
  repository, or any table that does not feed the answer, leaves all of those as they were.

What was decided and built:

- Gate: `FileTimed` takes a gate called with the entry as soon as it is known; `GetFile` reads the blob, counts lines
  and refuses a past-end `start_line` there. A refusal is not cached. Past-end cold call 62 to 41 ms (median 72 to 43).
- Owners now run beside the co-changes SQL, so the phases overlap: whole-file cold call 49 to 44 ms (median 51 to 45).
  The dominant entries phase is per-state set-up and is not cut here.
- Carry: the answer is also kept in `Server.kept`, the existing server-level byte-bounded cache (`src/internal/lru`,
  budget `Answers().Kept`), under lake id, repo id, snapshot, `author_logins` fingerprint, public flag, commit and
  path. `keptEntries` went from 256 to 1024 so file answers do not push out the scans. No second cache type. The
  manifest-file fingerprint of `feedsOf` and the new `loginsOf` are one helper, `filesOf`. A get_file on a new
  manifest of the same snapshot (`BenchmarkGetFileNewManifest`) took about 10 ms under heavy machine load, against
  100 ms for the cold whole file measured in the same run; the quiet cold figure is 44 ms.
- Tests: `TestGetFileSurvivesANewManifest`, `TestGetFilePastEndSkipsOwners`, `TestLoginsOf` in
  src/source/getfile_bench_test.go. See ADR 0041.

Not done: the per-state entries phase (stats and chain build) is unchanged; the benchmarks were noisy because the
machine was loaded by other sessions at times, so the quiet-run numbers above are the ones to trust.
