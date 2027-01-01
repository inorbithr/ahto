---
kind: adr
number: 61
title: Symbol answers read comments and calls only for their own files
status: accepted
date: 2026-12-04
public: true
summary: "explain_symbol, impact, explain_change and similar_code scanned the whole lake's comments and calls tables for every answer, because the lake tables are parquet views and a join filter does not reach the scan. They now filter those tables by blob_oid IN (the files of the matched symbols or uses), which DuckDB pushes into the scan, and take the declaration line from an aggregate joined back instead of a correlated subquery. The first explain_symbol after a restart went from about 4.5 s to about 1.0 s, and a warm one from about 2.9 s to about 0.9 s, with the same rows."
---

## Context

Each lake table is a view, `read_parquet(...) UNION ALL BY NAME` an empty table. DuckDB
does not push a join's dynamic filter through that view into the parquet scan. So every
symbol answer read every row of `comments` and `calls` in the lake:

- the declaration line was `coalesce(name_line, (SELECT max(end_line) + 1 FROM comments
  WHERE blob_oid = s.blob_oid AND symbol_idx = s.idx), start_line)`. DuckDB plans the
  correlated subquery as a semi join over the whole `comments` table; a `blob_oid IN (...)`
  inside it is not pushed down either;
- callees, callers and references joined `calls` to the matched symbols or uses, and read
  `symbols` for the callers' files by joining the whole table;
- a CTE named more than once was planned once per use.

A `blob_oid IN (SELECT blob_oid FROM <small CTE>)` in a top-level `WHERE` is pushed into the
parquet scan, so the scan skips the row groups of other files.

Measured on a laptop, a lake of 10 repositories, main `7b3757f4` against the branch
(study 0009, section "Symbol answers that read only their own files"). "First" is the first
call of each probe after a restart and about 75 s of warm-up. "Warm" is the median of the
next five calls, each with a different `limit` so that the answer cache does not answer.

| Probe | main first (ms) | branch first (ms) | main warm (ms) | branch warm (ms) |
|---|---|---|---|---|
| explain_symbol, 5 symbols on golang/go and tokio, mean | 4,515 | 952 | 2,877 | 888 |
| impact, relevant_tests, explain_change, exported_api, impact, similar_code, mean | 678 | 612 | 714 | 586 |

The branch is faster than main on every one of the eleven probes when warm.

The rows were the same for all five explain_symbol probes and five of the six function
probes. The sixth (impact on tokio's `Semaphore.acquire`) has the same 104 rows as a set;
rows that tie on section, path, line and caller come in another order, as they could
before.

## Decision

- `query.DeclLineSQL(s, blobs...)` takes an optional file list. `addSymbols` builds
  `name_dc`, the last doc comment line per symbol from `comments WHERE blob_oid IN (SELECT
  blob_oid FROM name_s)` grouped by file and symbol, and joins it back with a `LEFT JOIN`.
  `addHistory` passes the files it reads.
- Callees filter `calls` by the files of the matched symbols. Callers and references read
  their call and reference sites first (`cc`, `rc`) and then `symbols` only for those
  files (`us`).
- similar_code's shared and own calls read `calls` only for the candidates' files.
- A CTE named more than once in the built query is marked `AS MATERIALIZED`. The names are
  counted with a plain word scan of the built query, not a regular expression per CTE: a
  compiled expression per CTE cost more than the materialization saved on warm calls.

## Consequences

- The cost of a symbol answer now follows the number of files it touches, not the size of
  the lake. Adding repositories no longer slows every explain_symbol.
- The rule for new SQL over lake tables: filter by `blob_oid IN (SELECT ... FROM <cte>)` at
  the top level before a join, and use an aggregate joined back instead of a correlated
  subquery.
- The order of rows that tie on every sort key is still not fixed; an answer that needs a
  stable order must sort by a key that does not tie.

## Amendment, 2026-12-04: callers and references share one use rule

`callSitesSQL` and `refSitesSQL` each spelled out the same four ways a row names a
definition: in the same file, through an import of the definition's directory, by a bare
name in the definition's own directory and language, and through a Rust module path. They
now share one helper, `useOf(x, col)` in `src/source/agenttools.go`, and the definition's
directory is computed once in `symbolCols` (`d.dir`) instead of in every comparison. Callers
keep their one extra rule (a method called through a qualifier in the same language).

- The SQL each answer runs is the same rule as before; the answers do not change.
- `BenchmarkAgentChange/ahto` before and after, run in turn eight times on a laptop with a
  load average of 7 to 9: 50.5 ms and 50.2 ms (-0.5%, p=0.38, no significant change).
- A new way for a row to name a definition is added once, in `useOf`, and reaches callers
  and references both.

## Amendment, 2026-12-05: callers and references filter by the explained name

Callers (`cc`) joined `calls` to the definitions on `c.callee = d.name`, and references
(`rc`) joined `symbol_refs` on `x.name = d.name`. Neither join filter reaches the parquet
scan (see Context), so every caller, test, `relevant_tests` and `impact` answer for a name
read every call and every reference of the lake into the join. On a common name such as
`Notify`, `Close` or `spawn` that took 6 to 31 s, and tokio's `Notify` with
`section: "test"` sometimes ran past the 30 s deadline.

- When `d` holds the definitions of one name (`explain_symbol`, and `impact`,
  `relevant_tests` and `explain_change` with `args.name`), `callSitesSQL` and
  `refSitesSQL` also say `c.callee = '<name>'` and `x.name = '<name>'` as a constant
  (`nameIs` in `src/source/agenttools.go`, quoted with `duckdb.QuoteText`). DuckDB filters
  the scan by a constant.
- A diff or path target has many names in `d` and keeps the join alone.
- The rows are the same: 42 cases (`explain_symbol` with `all`, `caller`, `reference` and
  `test`, `relevant_tests` and `impact`, for four golang/go and three tokio names) answer
  the same as a second run of main, one cold call each on a fresh laptop gateway.

| Cases | main mean (ms) | main median (ms) | main max (ms) | branch mean (ms) | branch median (ms) | branch max (ms) |
|---|---|---|---|---|---|---|
| all 42 | 6,844 | 1,600 | 30,884 | 800 | 807 | 1,672 |
| `explain_symbol` caller, reference, test (21) | 6,952 | 3,116 | 30,884 | 639 | 555 | 1,315 |
| `relevant_tests` (7) | 9,496 | 14,600 | 19,087 | 990 | 1,061 | 1,310 |
| `impact` (7) | 9,430 | 11,680 | 23,804 | 770 | 788 | 1,010 |
| `explain_symbol` all (7) | 1,284 | 1,345 | 1,709 | 1,122 | 1,006 | 1,672 |

The second run of main was 5,650 ms mean (max 18,850). The 18 cases slower than 3 s on
both main runs answer in at most 1,315 ms on the branch.

## Amendment, 2026-12-06: the history reads the definitions' own files

`explain_symbol` with the history, owner, co_change or security sections built `h` from
the changes of the whole repository (or of `args.path`), then kept the versions of the
definitions' files with `h.path IN (SELECT path FROM d)`. That join filter does not reach
the scan (see Context), so every such answer read the change rows of every file. A
version's declaration line also looked up the comment ends with a subquery over every
version's blob.

- `explain_symbol` reads `d` first (`defsOf`, the same read that narrows the languages,
  kept per commit, snapshot and the hash of that query with its arguments: `impact`,
  `relevant_tests` and `explain_change` build a different `d` from the same arguments,
  so a key of the arguments alone gave one tool the other's paths) and builds `h` with
  `query.ChangesOfPathsQuery`: the definitions' paths as bound constants, so DuckDB reads
  only their row groups. No definition gives `false` and no history.
- `addHistory` splits `v`: `v_s` joins the versions to the symbols, `v_dc` reads the
  comment ends (`query.DocEndSQL`) only for versions with no `name_line`, and `v` joins
  them. `symbol_history` uses the same `addHistory`.
- co_change counts the paths changed by the symbol's own commits (`sc`), read from the
  changes table by commit (`query.ChangedPathsSQL`), instead of from `h`; the history
  bodies are read for `sc`.
- `query.Repo.changesTable` names `path_changes` on a derived lake and `changes` otherwise;
  `FileTimed` uses it too.
- The rows are the same as main's for golang/go's `ServeMux.Handle`,
  `ServeMux.HandleFunc` and `Server.Shutdown` and tokio's `interval_at`, every section.

Median of 5 calls with the answer cache empty (`args.limit` varied), laptop gateway:

| Name | main (ms) | this change (ms) |
|---|---|---|
| `ServeMux.Handle` | 890 | 653 |
| `ServeMux.HandleFunc` | 827 | 640 |
| `Server.Shutdown` | 896 | 617 |
| `interval_at` (tokio) | 757 | 655 |

A repeat of the same call answers from the cache in 1 to 2 ms. Also filtering the callee
sites by the definitions' blob ids as constants was tried and gave no gain; it is not in.

## Amendment, 2026-12-06: the probe caches use the shared LRU

`defsOf` and the language probe (`commitLangs`, `rustMacros`) kept their answers in
`kept[T]`, a map that cleared every entry once it held 1,024 and had no bound on bytes.
It was a third cache beside `src/source/cache.go` and `Server.kept`, both over
`src/internal/lru`.

- Both now use `internal/lru` through `probeOnce`: a hit returns the kept answer, a miss
  runs the probe and keeps it, an error is not kept. The key is the commit, the snapshot
  and the call, as before.
- `langProbe` is bounded at 1,024 entries. `defProbe` is bounded at 1,024 entries and
  16 MiB, weighed by its paths, so a full cache drops its oldest answer rather than every
  answer, and the definitions of a name found in very many files are not kept at all.
- `TestProbeOnce` covers the four cases: an error not kept, an answer kept, a new snapshot
  probing again, and a value over the per-value cap neither kept nor flushing the others.
- The key also carries the lake position (`Repo.Position`, the lake and its manifest's
  sequence). The snapshot is a hash of the refs, so two lakes of one repository share it,
  and a parse rewrites `symbols` without a new one. The caches are process-wide, so a key
  without the position could answer from another lake or from the rows before a parse; a
  test package that builds many lakes of the same fixture saw `explain_symbol` lose its
  history, co-change and security rows this way. With the position, a write to the lake
  starts the probes again.

## Amendment, 2026-12-06: callers and references at the head come from an in-memory index

The caller and reference parts (`callSitesSQL`, `refSitesSQL`) scanned `calls` by callee
and `symbol_refs` by name in full, since both tables are sorted by blob.

- After the heads are indexed, `query.Engine.IndexHeadUses` keeps, per head tree, the
  blobs that call each callee and that name each name. `query.Repo.HeadUses` answers only
  for the commit whose tree it was built for.
- At that commit the two parts add `blob_oid IN (...)` with those blobs as constants, or
  `false` when there are none. The filter is a subset of the tree join the parts already
  do, so the rows are the same. Over `query.HeadUsesCap` (2,048) blobs, at another commit,
  or before the index is built, the parts scan as before.
- `explain_symbol`, `impact`, `relevant_tests` and `explain_change` all get it, since they
  build their callers and references through the same two functions.
- Measured in Study 0042, "The head index of callers and references": the same rows in
  12 calls on golang/go and tokio, `impact` up to 22% faster, a geometric mean of -10%.

## Amendment, 2026-12-06: the name's symbols at the head come from the files that declare it

`nsym`, the one read of `symbols` by name that the rule, the definitions and the versions
share, still scanned the whole table, which is sorted by blob and not by name.

- The head uses index also keeps, per head tree, the blobs that declare each name
  (`query.UseSymbols`, next to `UseCalls` and `UseRefs`). `Repo.HeadUses` takes the use.
- At the head, `addRule` adds `nsb`, the symbols of those blobs (`blob_oid IN (...)`, a few
  row groups), and `nsym` filters it by the name. Elsewhere, over the cap or before the
  index is built, `nsym` scans by name as before.
- Every part that reads `nsym` joins the commit's own files, so it keeps the same rows.
  The versions are the exception: they read older blobs. When `nsb` is present they read
  `symbols` for the changed blobs of the history instead (`s.blob_oid IN (SELECT new_oid
  FROM h)`), also a few row groups.
- `explain_symbol`, `impact`, `explain_change`, `relevant_tests`, `symbol_history` and
  `similar_code` all build their rule through `addRule`, so all of them get it.
- Measured in Study 0042, "The head symbols of a name".

## Amendment, 2026-12-07: explain_symbol lists and scans the tree once, and only for the sections that use it

A fresh `ahto function call explain_symbol name=ServeMux.Handle --repo golang/go` took a median of
1252 ms (main d63e700b, loaded Mac). `section=definition` alone took about 580 ms, so a fixed
floor of about 530 ms sat under every section, including the ones that read no uses or history.

- Cause: the floor was the same work done three times in separate queries. `commitLangs`
  listed the tree at the commit (`FindQuery`) and scanned it for the five language flags;
  `files()` built the same `FindQuery` as CTE `f`; `defsOf` ran its own Arrow query over `d`
  before the main query. The in-process caches (`langProbe`, `defProbe`) never hit on a fresh
  CLI call.
- `langsAndDefs` reads the language flags from `f` and the definitions' facts from `d` in one
  Arrow query over the parts the call already holds (`f` is materialized once), and keeps each
  answer in `langProbe` and `defProbe` under the keys `commitLangs` and `defsOf` use, so
  `impact`, `relevant_tests` and a repeated call find them. `probeLangs` and `defsOf` share
  the same `langsSelect` and `defsSelect` text.
- The languages and the definitions' files only shape `addUses` (callers, references, tests)
  and the history. When the sections asked for need neither (definition, doc, members), the
  probe is not run at all.
- Same rows, same order: byte-identical jsonl before and after for ServeMux.Handle,
  Server.Close, Client.Do, `explain_change`, and the sections definition, doc, member,
  caller, reference, test, history and co_change. Study 0058 has the numbers.
- A one-shot command (`ahto function call`, `query sql`) no longer runs `warmHeads` for every repository of the lake: `swap` starts it only when `warming` is on (`Start`), as the flag's comment says. The full call went from 1310 ms to 1149 ms. Study 0055.

## Addendum 2026-12-07: impact symbol rows carry signature, exported and language

Asked for: a tool that picks changed Go and TypeScript or JavaScript functions to probe
needs, per changed symbol in `impact`, the declaration's signature, whether it is exported
and its language, without parsing the file again.

Found: `symbols` already holds `exported` (by language rule) and `signature`, but that
signature is the parameters and results only (`(ctx context.Context) error`), without
`func`, the receiver or the name. `explain_symbol` and `symbol_history` print that same
column in their detail, and `explain_symbol` members print the declaration line from
`blob_contents`. `file_versions.language` is not in the `f` CTE.

Decided and built: `impact` has three more columns after `detail`: `signature`, `exported`,
`language`, filled on `symbol` rows and empty elsewhere; every older column and the row order
are unchanged (`explain_change` is unchanged). `signature` is the SQL scalar
`decl_signature(line, name, signature)` (`query.DeclSignature`): the text of the
declaration's name line before the name, the name, and the stored signature; when the
signature does not follow the name on that line (an arrow function, a type) it is the line
trimmed of a trailing brace. When the file text is not held (blob_contents covers the baseline commit's tree only by default) it is the name and the stored parameters and results, such as `Open(ctx context.Context) error`; found on a scratch gateway, where the first version answered NULL there. No parser change, so no re-parse of any lake. `exported` is the
stored flag. `language` is the parse language of the extension (`parse.LanguageOf`, as a SQL
CASE). The lines come from `blob_contents` and `symbols` read for the changed files only
(`blob_oid IN (SELECT blob_oid FROM d)`), as this ADR asks. Tests: `TestImpactSymbolSignature`
(Go pointer-receiver method, generic function, unexported function; TypeScript exported and
not) and `TestDeclSignature`. Latency against main is in the pull request.

Follow-up, 2026-12-07 (gate review: `BenchmarkAgentImpact/ahto` was +13.6% over main, limit 5%).
Found by timing variants of the query on a shared 48-core host (alternating runs of a main build
and a branch build, `-benchtime 20x`): reading `exported` through a second scan of `symbols`
cost several ms (now carried in the definitions table, `symbolCols`/`nsymCols`, at no
measurable cost); the language as a CASE with a WHEN per extension cost about 4 ms to plan
(now the SQL scalar `language_of`, which calls `parse.LanguageOf` through the hook
`query.LanguageOf` that package parse sets, since parse imports query); the file text was
split for every changed file (now only for the files of the kept rows, the first `limit` of the
symbol section). The signature is cut at 300 bytes (`query.DeclSignature`), so a minified
line cannot make a huge cell; CRLF line ends are trimmed. Result: about +6% on the cold arm
(main mean 71.7 ms, branch 76.2 ms over 12 alternating runs, a loaded host), not under 5%.
A second try that computed the three columns inside the symbol branch of the shared change
sections (`changeSections`) measured no better (+6% to +8%) and was dropped; the simpler
`sx` part stays. A trivial `sx` with no text, language or signature costs about +3%, so the
rest is the extra part in the plan. `explain_change` is pinned by `testdata/explain_change.golden`
(byte-identical rows), and `BenchmarkAgentChangePaths` benches the shared sections on a path.

Decision, 2026-12-07 (speed first): the `language` column is dropped from `impact`; it keeps
`signature` and `exported`. Computing the language in SQL cost 3 to 4 ms of a 72 ms call
whichever way it was written (a CASE with a WHEN per extension: about 4 ms; a constant map: about
2.5 ms; a Go scalar `language_of`: about the same, and the build-time hook it needed), and a
client can tell the language from the path's extension. `language_of`, the hook
`query.LanguageOf` and the `parse` init that set it are removed; nothing else used them.
Measured after the drop (16 alternating pairs of main and branch builds, `-benchtime 20x`, host
load 21 to 24, so noisy): `BenchmarkAgentImpact/ahto` main mean 82.9 ms, median 75.5, min 71.9;
branch mean 96.9, median 82.3, min 76.3; the best 8 of 16 average 73.9 against 78.7 ms (+6.5%).
The language was therefore not the whole cost: dropping it did not bring the call under 5% on this
host, which is why the gate has to decide. `BenchmarkAgentChangePaths/ahto` (explain_change on a
path, the shared sections; it now asserts at least 6 rows, since it ran as a 1 ms
failure-shaped answer before) main mean 95.0, median 89.4, min 85.7; branch mean 91.4, median
90.1, min 85.3: no change.

Decision, 2026-12-07 (second gate hold, +6.5% on the cold arm): the two columns are computed only
when the caller passes `signatures=yes` (default `no`). Without it `impact` builds the same query
as before this change plus two NULL constants, so the plan does not grow for a default call. The
columns stay in the result in both cases. `exported` rides in the definitions table at no
measurable cost. Numbers are in the pull request.

## Amendment, 2026-12-23: a question about a file reads its own repository's lake files

Diagram: art-a223f875a2c8b67f96f3 (artifacts/diagrams/own-files-for-a-file-question.json)

**Found.** `impact` on one file took 1.8 to 3.0 s on a gateway with eleven repositories, and the same
question 0.1 s on a lake that held only that repository. The way to the gateway took 1 ms. The
profile of one such question (69 million calls, 67 million references, golang/go with its history in
the same lake) gave 80% of the 9.8 s of processor time to four reads of the whole `calls` and
`symbol_refs` tables. The in-memory index of the amendments of 2026-12-06 was not used: it is asked
for one name, and a question about a file, a directory or a diff has many.

**Decided.**

- The index also keeps, for the head tree, which lake files hold its rows of `calls`, `symbol_refs`
  and `symbols` (`Repo.HeadRows`). A crawl writes its own files, so a repository's rows are in a few
  of them. A question about the head opens only those. The answer still joins on the blobs of the
  tree, so other rows in the same files change nothing.
- `Repo.HeadUsesOf` answers for every name that the asked files declare, with the cap of
  `HeadUses`. It helps where one repository's own files are large.
- Without the index (another commit than the head, the time before the warm-up ends, an engine over
  several lakes) the tables are read whole, as before.

**Measured** on a laptop with four threads, two gateways on copies of one lake of five repositories,
three calls each, medians. All 63 answers were identical, row by row.

| Question | Before | After |
|---|---|---|
| `impact`, a file of a repository with 599 commits (5 paths) | 1079 to 1795 ms | 154 to 241 ms |
| `impact`, a file of a repository with 1,646 commits (4 paths) | 918 to 2090 ms | 72 to 203 ms |
| `impact`, `src/sort/sort.go` of golang/go | 965 ms | 139 ms |
| `relevant_tests` (4 paths) | 973 to 1427 ms | 119 to 331 ms |
| `explain_symbol` (5 names) | 213 to 593 ms | 199 to 429 ms |

The bytes read for one question fell from 950 MB to 132 MB. Filling the index takes about 0.1 s
longer (0.88 and 0.96 s before, 1.01 and 1.04 s after).

**Not solved here.** A sync of any repository makes a new manifest: the kept answers of every
repository are dropped (ADR 0052) and the index is filled again, and until then a question reads the
tables whole. The callers found by a common method name are still too many. Both are separate work.

`TestHeadRowsReadsItsOwnFiles` and `TestAgentAnswersDoNotDependOnTheHeadIndex` pin it.

## Amendment, 2026-12-23: every agent question opens the asked tree's lake files

Diagram: art-ccee2c7e75034237bc4e (artifacts/diagrams/own-files-for-every-agent-question.json)

**Found.** After the amendment above only `calls`, `symbol_refs` and, for a file, a directory or a
diff, `symbols` were narrowed to the lake files of the tree, each at its own place in the SQL. The
other reads of `symbols`, `calls`, `imports`, `blob_contents` and `comments` still opened every
file of the lake, so their cost grew with repositories the question was not about.

**Decided.**

- The index keeps the lake files of `symbols`, `calls`, `symbol_refs`, `imports`, `blob_contents`
  and `comments` per head tree (`headTables`, `Repo.HeadTables`). A table that holds no row of the
  tree has an empty list; a table with no list (several lakes) is read whole.
- They are put in front of an agent query at one place (`parts.with`): a CTE named like the table,
  `AS NOT MATERIALIZED`, only for the tables the query names. `HeadRows` and the two special cases
  in the use queries are gone.
- What reads versions older than the head says `main.symbols` and `main.comments` (`addHistory`).
- `blobs` is not read by the agent tools. The exported-API read of `src/query/rustmod.go` is kept
  lazily per repository and still reads `symbols` and `imports` whole.

**Measured** on a 16-core server, one lake of six repositories (17.2 million symbols, 69 million
calls, 67 million references, 43 million comments, 12 to 68 files per table), medians of six warm
calls per question, "main 2fe0fd356 to the branch" in each cell, with the index built. Row counts were equal.

| Question | Repository of 1,600 commits, ms | bytes read, MB | golang/go with history, ms | bytes read, MB |
|---|---|---|---|---|
| `explain_symbol`, a name | 291 to 267 | 153 to 105 | 358 to 305 | 306 to 269 |
| `impact`, a name | 157 to 128 | 39 to 5 | 199 to 185 | 66 to 19 |
| `impact`, a file | 220 to 215 | 32 to 8 | 370 to 311 | 47 to 23 |
| `relevant_tests`, a name | 284 to 248 | 242 to 162 | 237 to 226 | 253 to 174 |
| `relevant_tests`, a file | 356 to 347 | 245 to 164 | 382 to 364 | 252 to 179 |
| `symbol_history`, a name | 153 to 204 | 170 to 174 | 475 to 467 | 282 to 291 |
| `similar_code`, a name | 543 to 114 | 450 to 4 | 209 to 83 | 295 to 25 |

A run before this one gave `symbol_history` 145 and 142 ms (name, main and branch with the index);
it reads old versions, so it reads whole tables as before.

Without the index (before the warm-up ends, or right after a crawl of the asked repository dropped
it) main and branch are the same: 0.1 to 0.9 s and 0.2 to 0.9 GB per question. That is the second
cause and is not solved by this amendment.

The index of all six repositories was built in 2.3 to 2.9 s on both. Its memory did not grow:
golang/go with history held 26.75 MB on main and 26.70 MB on the branch, the other five between
4 and 18 MB each, equal to within 0.1 MB.

`BenchmarkAgent…` on the same server, main to branch, medians of six runs: the lake arms
(`/ahto`) take -12% to -2% for explain, impact, change and since; for the three tests benchmarks,
run again with main and branch alternating, -2% to -7%. Warm (cached) arms allocate the same. The
lake arms allocate 2% to 14% more bytes and up to 5% more objects per question (the CTE text and
file lists).

`TestHeadTablesReadTheirOwnFiles` pins that each narrowed table gives the rows of the whole table.
`TestAgentAnswersDoNotDependOnTheHeadIndex` now compares all six lake-reading agent tools, names,
paths, diffs and history, with and without the index, row by row.

## Amendment, 2026-12-23: DuckDB is told how many rows a table has

Diagram: none (one option of read_parquet, no part changed)

**Found.** On a lake of ten repositories with golang/go, filling the index above took 20 to 39 s, all of
DuckDB's 1,800 MB and 6.3 GB of temporary files, after each new manifest. Until it was done, questions
read whole tables. DuckDB takes a table to have the rows of its first file times the number of files. The
first of the 762 files of `calls` has a few rows, so it expected 0.6 million rows where there are 101
million. A join then kept `calls` in memory and not the few thousand blobs it was joined with. The query
that fills the index had this fault before the files were added to it; the added one made it three times
worse.

It starts with a compaction. On a second lake (2.76 million rows of `tree_files`, 1,428 branches) the join
kept the right side in memory while `tree_files` was ten small files, and the wrong one after
`ahto storage compact` had made one file of them. Told the rows, DuckDB keeps the right side on both.

Rows DuckDB expected, on that lake (the other tables were within 16 percent, `advisory_versions` at 1.9
times):

| Table | Files | Rows | Expected before | Expected now |
|---|---|---|---|---|
| calls | 762 | 101,365,905 | 607,400 | 101,365,905 |
| comments | 362 | 50,576,316 | 219,356 | 50,576,316 |
| syntax_nodes | 1,584 | 1,623,046,040 | 18,039,096 | 1,623,046,040 |
| fn_todo_count | 783 | 273,531 | 196,888,482 | 273,531 |

**Decided.** `readParquetOf` gives each `read_parquet` the rows of its files (`explicit_cardinality`). They
come from the footers it reads anyway, once per file and process. It holds for every table and every
question, not only for the index, and the order of the files stays.

**Measured** on a laptop, two threads, 1,800 MB for DuckDB:

| | Before the files were added | With them | Told the rows |
|---|---|---|---|
| Filling the index | 6 to 8 s | 20 to 39 s | 2.1 to 2.6 s |
| Memory of DuckDB | 1,717 MB | 1,717 MB | 110 to 123 MB |
| Temporary files | 2.9 to 4.0 GB | 6.3 GB | none |

The text of a query over 762 files costs the same as before (0.13 to 0.18 ms, 461 KB, 789 allocations).
`TestReadParquetTellsTheRows` reads DuckDB's own estimate with a tiny file first, a big one first and two
schemas. It also fails if a later DuckDB no longer takes the option.

**Not taken.** A file of average size first: with one big file among many tiny ones the guess is still wrong
by up to the number of files, and rows without an order come back in another one. Rewriting the one query
helps the index only.

## Amendment, 2026-12-23: the uses index is built before the author warm-ups

Diagram: art-e7fda50239556c59f86d (artifacts/diagrams/head-uses-index-extended-after-a-crawl.json)

**Found.** After new data a state has no uses index until its own is built, and until then
`explain_symbol`, `impact` and `relevant_tests` read every head file. On the public demo, 2026-12-23,
that window was 95 s (head files 66 s before the index), and 149 s in a later measurement; 12 of 20
questions asked inside it answered within 12 s, and 20 of 20 with the index. The build itself takes
1.5 to 1.8 s on a lab lake of ten repositories with 8 GB of memory. The rest was waiting:
`indexHeads` started the author warm-ups first, each repository taking the heavy slot in turn, and
waited for all of them before it built the index.

**Decided.** `indexHeads` builds the head files, then the uses index, then warms the authors. The
authors now start a few seconds later (head files and uses index), and a burst of new manifests
reaches them later still. Nothing about the index or an answer changes. Three new debug lines time the
steps (`head files built`, `uses slot` with `waited`, `author warm-up`).

**Not solved.** The index still waits for what runs before `indexHeads` (the chain, `head_reach` and
Rust warm-ups) and for other holders of the heavy slot (security warm, code index). Questions in that
time still read every head file.

**Looked at and not taken: a provisional index.** The new state would answer at once with the old
state's lists plus every blob that may have rows the old index did not see: blobs the tree gained, and
blobs with rows in lake files added since. It is a correct superset, since the index only narrows what
a question reads (`IN` lists and lake file lists; each reader still joins the head files, and limits
apply after the joins). Two further cases need extras or rows are lost: a blob that returns to the tree
(its rows are in old files the old list does not name), and the names a changed file declares
(`explain_change` takes its names from them). A cancelled build passes the last index on, the extras
grow up to `HeadUsesCap`, and a compaction drops it. It was built and tested (rows equal to a full
index for the six lake-reading tools after a push, a force push, a deleted file, a removed
repository, a late parse and a compaction; 3.2 ms and 0.32 MB to make, against 55 ms and 34 MB for a
full build of the test lake). It is about 290 lines outside tests where the reorder is about 20, and keeps one
more index in memory until the exact one is ready. It is kept on the local branch
`perf/provisional-uses-index`, for the case that the window left by the reorder is still too long.

**Measured.** A lab gateway on an Apple M4 Pro over a clone of a demo-size lake, seven repositories,
`GOMAXPROCS=4`, query memory 2 GB; two repositories gain a commit each round while questions go out.
Two runs, the first on a much busier machine (load average 15 to 560, not the same for the arms), the
second calmer (30 to 100). Every question below was asked inside a rebuild.

| Arm | Within 12 s, run 1 / 2 | Slowest, s | New data to index ready, median / most, s | Footprint median, MB |
|---|---|---|---|---|
| before | 43 of 48 / 49 of 49 | 27.7 / 9.4 | 15.8 / 63.8, 5.4 / 16.0 | 2777 / 3126 |
| reorder | 56 of 56 / 56 of 56 | 7.2 / 8.8 | 5.1 / 6.7, 5.7 / 10.7 | 2815 / 2724 |
| provisional (before reorder) | 49 of 49 / 54 of 54 | 10.8 / 3.4 | provisional 0.3 / 5.3 | 3899 / 2380 |

The 22 or 23 answers per arm and run that could be compared with a second ask on the same data had
the same rows. The calm run does not tell the arms apart; the busy one does, but its load differed by
arm. Peak footprint was within the spread of the runs (reorder against before: +3% in run 1, -3% in
run 2). The demo's longer window was not reproduced in the lab, so what the reorder saves there is an
inference from its own timestamps (up to 66 of 95 s), not a measurement.

`TestIndexHeadsWaitsForHeavySlot` now also pins that the uses index is built before the author
warm-ups; it fails on the old order.

## Amendment, 2026-12-29: the uses index is carried from state to state

Diagram: art-02df2530a575313e77fa (artifacts/diagrams/who-uses-a-name-carried-to-the-next-state.json)

**Found.** In 9 hours of a laptop's gateway over eleven repositories the lake got a new manifest every
51 s (547 were served). Each new state dropped the index and built it from nothing: 8.5 s in the middle
until it was there, 6.7 s of them the build. A question about a symbol in that time took 12.5 s in the
middle. 174 builds never finished, since the next manifest came first, and the state after them started
from nothing too. Hardly any of it was needed: nearly every new snapshot was a commit on another branch,
and the head's tree was the one before.

**Decided.** The last finished index goes from state to state (`Repo.KeepUses`), also through states
that never finished theirs. A new state brings it up to date before it is served (`carryUses`,
`Engine.CarryHeadUses`), while the state before still answers:

- the same tree and lake files: the index as it is, and the head's file list with it;
- lake files that are new: read, for the files of the tree;
- files that are new to the tree: their rows are read from the whole table;
- lake files that are gone, after a parse that repeats itself or a merge of small files: what they held
  is taken out, and comes back from the files that are new, or from a remaining file that held a part.

The index before is never written to, so the state that uses it goes on answering. It gives up, and
`IndexHeadUses` builds from nothing as before, after 2 s, with more than 2 million rows in new lake
files, with more than 4,096 files to look up, or when more than half of the tree is new.

This is the exact index, where the provisional one looked at above was a superset with an exact one
built behind it; that branch is not needed any more.

**Measured.** An Apple M4 Pro, a copy of a lake with seven repositories, load average 18 to 22,
one run each:

| The next state | Index ready after |
|---|---|
| built from nothing, as before for every manifest | 2,648 ms |
| nothing of the head changed | 0.7 ms |
| two new lake files in every table | 61 ms |
| two lake files of every table put together into others | 113 ms |
| 40 files of each repository's head new | 589 ms |

`TestCarriedUsesMatchBuilt` compares the carried index with one built from nothing after eight kinds of
change; `TestUsesCarriedToTheNextState` asks a server whose full build is blocked.

**Not solved.** The first start builds from nothing.

### A commit that is not the head has an index too (2026-12-29)

An agent asks about the commit it has checked out, which is often not the head of the default branch: a
branch, or a main some commits back. Such a question had no index and read the calls and references of
the whole lake: 30 commits back, `explain_symbol` took 637 ms where the head took 69, `impact` 530 where
it took 72 (medians of seven, the same copy of a lake, load average 14).

The first question about such a commit makes its index from the head's, by the same difference
(`IndexNear`, `src/query/nearuses.go`): only the files that differ are read. The eight commits asked
about last are kept, over all repositories, and handed on while nothing of the repository changed. A
commit that differs from the head in more than 4,096 files gets none, and its questions read the tables
as before.

With it both commits cost the same: `explain_symbol` 295 ms at the older commit and 231 at the head,
`impact` 122 and 132, `relevant_tests` 178 and 185, measured side by side at a load average of 38.
`TestCarriedUsesMatchBuilt` compares the index of every earlier head with one built from nothing, and
`TestAgentAnswersDoNotDependOnTheHeadIndex` every agent tool at the head and at an older commit, with
and without the index.

### The fix commits of a head are kept (2026-12-29)

The security rows of a symbol are the CVE and GHSA fixes among the commits that changed it. Each
question joined every advisory, its references and scores to those few commits, about 49 ms, and read
the symbol's whole history to find them, most often for no row.

The fix commits of a head are kept in memory now (`src/source/fixeskept.go`), with the paths they
changed, for one head and one state of the advisory files. A question looks its commits up there (0.3
to 7 ms). When no fix commit changed a file the symbol is defined in, there can be no row, and the
history is not read at all unless another section asks for it. More than 128 KB of fix commits or
32,768 paths are not kept, and the tables are read as before: a long list of constants costs time too.

Medians of nine names never asked before, in the running gateway on the same copy of a lake, load
average 13 to 20: the security section alone 72 to 30 ms, the default answer 82 to 100 before and 60
to 69 after. `TestAgentTools` compares the answers with and without the kept list.

The search index of a head is kept the same way: while the head and its history stay, a new state of the
lake does not build it again (`searchIndexKey`, ADR 0045).

### The rules of a language run for definitions in that language (2026-12-29)

A tree with one Swift or Dart file ran the Swift and Dart rules for every name, also for one defined in
Go files alone. They run now only when a definition of the name is in a file of that language, as the
Rust and JavaScript rules already did (`defFacts.narrow`, one place for all of them).

### The same answers (2026-12-29)

All changes of this day together were compared with the version before them on a copy of a real lake:
`explain_symbol` with every section, `impact` and `relevant_tests` for 15 names, over ahto at its head and
30 commits back and over golang/go. 135 of 135 answers were the same, row for row.

### The newest head answers when it is read (2026-12-29)

A crawl publishes the new commits first and the parse follows. In between, for 1 to 7 seconds, a
function in a changed file had no definition, and the tools said there is no such name. A question that
names no commit is now answered from the head before, whole, until every source file of the newest one is
parsed (`Repo.HoldHead`, at most 5 minutes). A `not_read` row says so, and takes the place of `not_found`
while files are missing, also for a commit that is asked for by its id and after a start.
Only files a parse will still read count as missing: in a lake with a cut history (`crawl --depth`) a file that
was replaced since the cut is never read, and a name that stood in it is `not_found`, as before (`Repo.Unread`).

### Answers say that a newer commit is being fetched (2026-12-29)

Before the crawl publishes, the index does not know the new commit yet, and the tools answered from the one
before without a word: for 1.8 s in a repository of 3,276 source files, 42 answers in a row. A sync knows the
commit from the moment the remote named it. Its reports carry it now (`crawl.Progress.Newest`), the syncer keeps it until
5 s after the job, or drops it when the job fails (`Syncer.Coming`), and a question about the newest commit the
index has gets the `not_read` row "the newer commit ... is being fetched" (`Repo.Fetching`). The commit is part of the key of the kept answers of
the five tools that say it (`explain_symbol`, `explain_change`, `impact`, `relevant_tests` and `similar_code`), and of no other: they
would be computed again for each fetch. An answer whose key changed while it was computed is given and not kept, so one that says "is being fetched" does not outlive a fetch that failed.
One case is left: a fetch that starts and fails while one answer is computed. That answer is kept with the note until the repository changes.
The commit is the one the remote's HEAD is at, which a baseline (`--baseline`) need not be. Measured with the same gateway, three commits: 36 to 44 answers say it, one in the first 0.1 s does not, as the
remote was not asked yet. Not covered: a crawl by another process (`ahto crawl`), which the gateway sees only when it publishes, and the time
between a commit and the sync that finds it.

Diagram: art-8e46e2759b1f7bac5f42 (artifacts/diagrams/answers-say-a-newer-commit-is-being-fetched.json)

### Tables of a head, and one read for all rules (2026-12-29)

What the Swift rules read of the files alone (the symbols, the inheritance clauses and the types of the
properties) is kept in the engine for each head (`Repo.KeepTables`), built after a start in about 100 ms.
The rules of every language are branches over the same calls and references of the name; each read them
from the lake again, up to six times, and the imports three times. They are read once now, the imports for
the calling files only. One Swift name: 32 reads of lake files before, 14 now; processor time 611 ms before,
125 now; the query 127 ms before, 64 now. The answers were compared for every name of the Swift tests and
for 135 questions over two public repositories: the same, row for row.

The definitions of the name were read three times for one answer: for the lines of the code, for the
languages, and in the query. They are read once and their rows written into the query, up to 32 KB.

### One name, one turn (2026-12-29)

A call with several names was one query. The engine computes the branches of a query at once, so eight
names with every section took about 1.7 GB on golang/go, in one turn that stands for 300 MB. With
`query_memory` 1500 MB five of six such calls failed, also alone; with the default sections one of six. Each name is a query
of its own now (`query.Named.Next`): the call runs them one after the other in its turn, and up to four
beside each other in turns that are free (`turns.each`). The rows are taken out of the engine at once, as a
reader holds a connection. Measured on golang/go
with these limits, load 21 to 31, six calls of each kind, none fails:

| Eight names with | alone, before | alone, now | three calls at once, before | now |
|---|---|---|---|---|
| every section | 3 of 3 failed | 0.8 to 1.0 s | 2 of 3 failed, 20.3 s | 1.6 to 2.4 s |
| the default sections | 1 of 3 failed, 1.2 to 2.5 s | 0.7 to 1.0 s | 2.1 to 4.9 s | 1.3 to 2.5 s |
| definition, callers, code | 0.7 to 1.0 s | 0.5 to 0.6 s | 2.1 to 3.6 s | 0.8 to 1.1 s |

### The same for Rust, the imports and the list of files

Diagram: art-3e8ded40566ece8c5706 (artifacts/diagrams/explain-symbol-several-names-code-section-history-on-request.json)

**Found.** In a tree with some Rust, every question for callers worked out all re-exports of the tree again: it read the
imports table twice (3 million rows of the lake), walked them in a recursion and read the text of each Cargo.toml, about 280 ms of
processor time that had nothing to do with the asked name. Every question about a method read the imports of the
whole tree, and every question the list of its files.

**Built.** `KeepTables` takes several sets, each with the file extensions that need it. Kept for a head are now also `rsu` (the uses of the
Rust files, with the modules they name) and `crates`, the head's rows of `imports`, and the list of files, which
`FindQuery` reads. A kept table with the name of a table of the lake is read in its place. Imports over 262,144 rows and lists over
131,072 files are not kept, and are read as before.

**Measured**, a copy of a lake with seven repositories, one gateway after the other on a Mac at work, ten names for
each question, settled 40 s after the start, the middle of the ten:

| Repository | callers, 0.2.17 | callers, here | definition and callers, 0.2.17 | definition, callers and code, here |
|---|---|---|---|---|
| golang/go | 68 ms | 54 ms | 79 ms | 55 ms |
| kubernetes/kubernetes | 108 ms | 49 ms | 124 ms | 60 ms |
| a private one, Swift and Rust | 219 ms | 102 ms | 222 ms | 105 ms |

The kept tables of all seven take 43 MB, Kubernetes 14 MB of them, made in 65 ms. 135 of 135 compared answers are the same as before.

**Not reached.** The goal is 50 ms for the definition, the callers and the code. What is left is the search for the calls of a
name in files that are not in the order of the names, and about 20 ms in which the engine plans the query.

**Tried and left out** (the private repository, names with many definitions, 66 to 73 ms in the engine without the planning):

- The head's calls kept in the engine in the order of the names: 51 to 57 ms, and half the processor time, but 50 to 90 MB for each
  repository. Too dear beside a limit of 1,300 MB. A file in that order would cost no memory; the upkeep would have to write it.
- The symbols of all files that use the name read beside the calls, not after them: slower, 71 to 86 ms, as these
  files are many more than the ones of the calls that count.
- Fewer threads for one query: 4 are as fast as 14, 2 are slower.

## Amendment, 2026-12-29: the head held has its index too

Diagram: art-144e85470853d1bc0b18 (artifacts/diagrams/the-head-before-a-new-commit-keeps-its-index.json)

A crawl publishes a commit before its files are listed and parsed. Until then a question without a commit is answered from the
head before (`HoldHead`). That head had an index one state earlier, but the new state had none for it: the newest head's files
were not listed, so its index could not be carried (`left=1` in the log), and `IndexNear` started from the newest head's index
only. The first questions after a commit, which is when agents ask, read whole tables.

`IndexNear` now starts from the index of the state before when the newest head has none yet. The commit asked about is mostly that
index's own head, so its list of files is taken as it is. A new state builds it before it is served, within the 2 s of `carryUses`.

First question after each of six commits of one line, on a lake with this repository and golang/go with its whole history (69,645
commits), four processors, 1500 MB, the two programs in turn, load average 17 to 18:

| | the six first questions | middle |
|---|---|---|
| before | 1018, 140, 162, 363, 117, 1203 ms | 263 ms |
| now | 134, 72, 256, 135, 75, 230 ms | 135 ms |

The three slow ones are commits whose question came while the head was held without an index. The questions after the first took 33
to 255 ms before and 38 to 176 ms now.

`TestUnreadHead` looks for the index of the head held, before the new head's files are listed and after.

Not measured: a lake with many repositories, where the security calculation of the changed repository runs beside the question.

## Measured on a lake in daily use (2026-12-29)

Diagram: art-02df2530a575313e77fa (artifacts/diagrams/who-uses-a-name-carried-to-the-next-state.json)

A copy of a lake in daily use, 15.6 GB with 11 repositories, on the machine that uses it: four processors for the gateway,
`query_memory` 1500 MB, `search_memory` 1 GiB. The build is a9f816a0, the first with the carried index. Every question is an
`explain_symbol` over MCP, one at a time.

| | first run | second run |
|---|---|---|
| heads ready after a start | 4.8 s | 2.6 s |
| uses index built | 12.1 s | 8.2 s |
| first question about a name | 0.5 to 1.5 s | the same |
| the same question again | 1 to 4 ms | the same |

Then six commits of one line each, three in ahto (3,262 files) and three in another repository (2,483 files), and five questions after each:

| | first commit | second | third |
|---|---|---|---|
| first question in the changed repository, ahto | 3.49 s | 1.33 s | 0.43 s |
| the same, the other repository | 5.25 s | 2.68 s | 0.39 s |

The first question about the repository that did not change took 0.24 to 0.78 s, and all five were answered 1.5 to 9.6 s after
the commit. The index was carried in 0.2 to 350 ms. Of 19 carries, 13 left nothing to build, four left one repository and two
left all eleven; the builds after those two took 413 and 700 ms. None of the 60 questions failed, for lack of memory, for time
or for another reason. The most memory the gateway held was 2.09 GiB without commits and 4.56 GiB with them.

**What was still slow** in that run was the first question after a commit. In the worst case the security calculation of the changed
repository (3.0 s) and the build of its code index (4.6 s) ran beside it. The same commits in a lake with ahto alone gave
0.14 and 0.23 s.

**The same with the code of 0.2.19** (commit 31d00234, with the two changes made after the run above: the held head keeps its
index, and the advisories are downloaded before the lake is locked), later that day on a new copy of 15.2 GB, with the same
limits and again three commits in each of the two repositories:

| | before, a9f816a0 | 31d00234 |
|---|---|---|
| heads ready after a start | 4.8 and 2.6 s | 2.6 s |
| uses index ready | 12.1 and 8.2 s | 6.8 s |
| first question about a name after a start | 0.5 to 1.5 s | 0.34 to 1.71 s |
| the same question again | 1 to 4 ms | 1 to 18 ms |
| first question in the changed repository after a commit | 0.39 to 5.25 s | 0.23 to 0.48 s |

The slowest of all 30 questions after a commit took 1.18 s. None of the 45 questions failed. The security calculation of all 11
repositories was done about 31 s after the start, with no commit needed for it. The most memory was 4.63 GiB for the gateway
and its child processes together, 4.52 GiB for the gateway alone. The system indexed files beside this run, so its times are
rather too long than too short.

**Not measured**: questions at the same time, large commits, a container, an advisory download beside it, and the memory of
the release before on the same lake.

## Security rows from the fix commits only (2026-12-30)

Diagram: art-efcef8b1f8707eb9a813 (artifacts/diagrams/security-rows-from-the-fix-commits-only.json)

A trace of single questions about golang/go showed where a full `explain_symbol` spends its time: 118 of 141 ms were the
security section. Two things were asked that need not be.

**Which commit is meant.** Every call turns the newest state into a full commit id, and that id was looked up again as a branch, as
a tag and as a commit: five reads, 5 to 6 ms, for each question of every tool. What a ref or a full id names is fixed for a
snapshot, so it is now kept beside the head and the trees. A short id is not kept, because a crawl of another repository can make it
name two commits, and neither is a failure.

**The whole history of the files.** The section names the fix commits that changed the symbol. To tell that, every version of the
symbol in the history of its files was read, hundreds of old files, and then all but the few fix commits were dropped. Those
commits are kept in memory since 2026-12-29; now each path is kept with the commits that changed it. So the versions read are the
one at each fix commit and the one before it, which are what the change is told from. When the history, the owners or the
co-changes are asked for too, or the fix commits are too many to keep, the whole history is read as before.

Lakes of golang/go (6.5 GB) and of ahto on a Mac, `query_memory` 1500 MB, five groups of eight names, times over HTTP. Median
and nine of ten, before and after in turns:

| | before | after |
|---|---|---|
| golang/go, one name, all sections | 146 and 189 ms | 58 and 70 ms |
| golang/go, eight names, all sections | 571 and 709 ms | 187 and 204 ms |
| golang/go, one name, definition, callers and code | 41 and 49 ms | 36 and 44 ms |
| ahto, one name, all sections | 39 and 55 ms | 35 and 49 ms |
| ahto, eight names, all sections | 103 and 133 ms | 98 and 140 ms |

A second round on golang/go, with other work on the machine, gave 67 and 82 ms for one name and 233 and 259 ms for eight.

The answers are the same: 400 names of functions that fix commits of golang/go changed, 227 of them with security rows, and
81 names of ahto, 51 with such rows, each asked with the section alone and with all of them.

**Files that moved.** The history of a file goes on at the path it had before a move (ADR 0050). A fix from before the move is
found by today's path too: when the fix commits are kept, each path they changed is followed through the moves the lake holds, by the
same rule. golang/go has 7,058 of them among 404,749 changes, and finding them takes less than 0.1 s in the background. The kept
paths do not say when a file was at a path. They only decide which history is read, and that history knows it. With both changes,
again in turns on golang/go: one name with all sections 189 and 196 ms without the kept paths in two rounds, 74 and 81 with them; eight names 700
and 708 against 229 and 239. The answers to the same 962 questions are the same as those from the whole history.

**Tried and left out**: the calls of the head in the order of the called name. In memory it took 6 ms off a question about ahto, but
the calls of a large head do not fit there. As a file beside the lake it took nothing off for ahto and 3 to 4 of 37 ms for
golang/go. That is too little for what it adds.

**What is left** of a full answer about golang/go is about 33 ms of reading and 28 ms in which the engine reads and plans the text of
the queries.

**Not measured**: node and linux, a gateway with a memory limit in a container, many questions at once.

## The definitions of several names in one read (2026-12-30)

Diagram: art-075030818085cbdb0abb (artifacts/diagrams/several-names-in-one-read.json)

A question can hold up to eight names. For each of them the definitions were read in a query of its own, and most of the time of such a
query is the engine planning it. The queries differ in the name alone, so the names are now read together and each name gets its own rows,
at most ten definitions a name as before. A name with a rule of its own (`Type.Method`, `pkg.Func`) is still read alone, and so is
one whose files are not known, at a commit other than the head. The names read together are of one type (or of none given).

Measured in pairs: both programs run at once, each on its own copy of the lake, a question goes to one and then to the other, the first of
the two in turns, and then to `git grep -n -w` for the same names. So other work on the machine meets all three. It was busy, so
the times are longer than in the section before. Median and nine of ten:

| | before | after | after is faster in | git grep |
|---|---|---|---|---|
| ahto, eight names, definition, callers and code | 101 and 125 ms | 86 and 113 ms | 80 of 100 pairs | 91 and 120 ms |
| ahto, eight names, all sections | 149 and 250 ms | 146 and 207 ms | 53 of 100 pairs | 127 and 209 ms |
| golang/go, eight names, definition, callers and code | 203 and 321 ms | 173 and 225 ms | 95 of 100 pairs | 882 and 1372 ms |
| golang/go, eight names, all sections | 516 and 702 ms | 443 and 634 ms | 75 of 100 pairs | 695 and 1217 ms |

One name takes the same time as before. The answers are the same as before: 180 for eight plain names each (150 on golang/go, 30 on ahto),
and 224 that mix names with `Type.Method` in front, in the middle and with a type given for all (144 and 80). The first draft took the
type of the first name for all of them, which only the mixed ones show: 20 of 40 were wrong.

**Not better than git grep**: eight names with all sections on a repository of ahto's size. git grep answers less there, only the lines
with the name, but it is faster.
## Amendment, 2026-12-30: the security work waits for the uses index

Diagram: art-655b7e08ba3ae0c0da13 (artifacts/diagrams/uses-index-before-the-security-work.json)

Asked: why the first questions after a start are slow. A first `relevant_tests`, `explain_symbol` or `impact` about ahto took 0.7 to 1.4 s,
with outliers of 2.3 and 5.4 s, and the same question first asked when all was warm 0.1 to 0.3 s. Nearly all of it was one query, which reads whole
tables while the uses index is not there.

Found: the index is built in 0.7 to 0.9 s, but it and the security work want the one heavy slot, and the security work of the first
repository mostly had it first. In 25 of 27 starts the index waited 2.0 to 3.5 s. A gateway with 11 repositories had it 12 s after
its start: 3.1 s of waiting, 5.9 s of building.

Decided:
- `Server.warm` does the stats and the pages as before, then waits until the uses index and the fix commits of the heads are there or given
  up (`state.symbols`), then does the security work. The fix commits add 0.3 s to the wait; the security section of `explain_symbol` reads them.
- A state that took the index over from the one before does not wait. So a commit into a running gateway changes nothing.
- The wait does not hold the state. A newer manifest ends it, and the newer state does the work.
- The wait has one end for the whole server: 15 s after the heads of the start are ready (`usesFirst`, `Server.warmedAt`). A state that waits
  then goes on with the security work, and no later state waits. The gateway with 11 repositories had its index 12 s after its start, about 9
  without the queue, so 15 s are enough for it. They count from the ready heads because the index cannot begin before: a cold disk
  or a large lake would use the time up. A server without a lake at its start counts from then, so its first lake mostly does not wait.
- The code and search indexes come after the security work in `warm`, so they are later by the same time.
- `symbols` closes on every way out: at the end of the build, when it fails, and when `warmHeads` ends before the build starts.
- Considered, found in review: a wait without an end. With manifests that come faster than the index is built, no state has an index to take over,
  so each waits and gives way to the next: 0 of 5 states did their security work, 5 of 5 without the wait. And the heads of a new state are read
  only when the calls on the state before are over, so one long call held the security work for as long as it went on. Letting only the first
  state of a start wait was considered too: a sync right after the start publishes a second state, which would lose the gain.
- Not done: the code scan and the code index each read the files of the head from git. One read for both would hold more at once.

Measured on a Mac (GOMAXPROCS=4, `query_memory` 1500 MB, load 9 to 19, file cache warm), a lake of ahto and golang/go, the versions in turns.
A question asked 1.2 s after `/readyz` answered 200, each on its own start, three starts:

| | before | after |
|---|---|---|
| relevant_tests, ahto | 774, 838, 1,641 ms | 122, 123, 126 ms |
| explain_symbol, ahto | 694, 710, 807 ms | 73, 75, 76 ms |
| impact, ahto | 700, 828, 831 ms | 84, 90, 118 ms |
| explain_symbol, golang/go | 173, 181, 189 ms | 51, 52, 52 ms |
| explain_symbol, golang/go, security section | 161, 169, 180 ms | 47, 52, 53 ms |

The security work of both repositories was over 6 to 7 s after the start before, 7 to 8 s now: it waited 1.0 s. After one commit into a running gateway, four
commits each, it took 198 to 231 ms before and 192 to 232 ms now.

With the 15 s in, on a busier machine: the index waited for the slot in 0 of 15 starts, before in 10 of 15, by 2.0 to 3.3 s. Three starts each,
before and after: explain_symbol of ahto 755, 808 and 1,002 ms, 95, 114 and 119 ms; impact 657, 678 and 1,573 ms, 104, 115 and 184 ms.
relevant_tests was uneven: 166 to 3,392 ms before, 135 to 1,499 ms after, eight starts each. In a ninth of each the script stopped the gateway before it
had asked. Two starts after the change took over a second; why was not looked into.

A question in the first second is as slow as before. On a lake with many repositories the security work starts later by the time their index takes.

**Tests** in `src/source/warmstart_test.go`: `TestSecurityWaitsForTheHeadUses` (the order; a state with the index carried over does not
wait), `TestSecurityRunsWithoutTheHeadUses` (an index that fails, one that is never started), `TestSecurityWaitGivesWayToANewManifest`,
`TestSecurityWaitEndsForManifestsFasterThanTheIndex`, `TestSecurityWaitEndsBesideALongCall`, `TestSecurityWaitEndsWhileTheIndexIsBuilt` and
`TestSymbolsAreOverBeforeTheAuthors`.
