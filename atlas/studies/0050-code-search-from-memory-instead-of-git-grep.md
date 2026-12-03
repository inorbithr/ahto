---
kind: study
number: 50
title: Code search from memory instead of git grep
status: done
date: 2026-12-03
public: true
summary: "The code kind of source_search ran git grep on every call, about 13 ms on the benchmark repository. An in-memory index of each head's text answers the same lines in about 7.6 µs, and about 1 µs when cached. A search over every kind went from about 64 ms to about 35 ms; the DuckDB kinds are the rest (issue 403)."
---

## What was asked

Make `source_search` as fast as grep, and make warm calls approach 1 ms or less, using the
caching the server already has (answer cache, kept answers, warm). Issue 403 asks to cut
the commit and code phases of `source_search`. This study covers the code phase.

## What was found (2026-12-03)

- The code kind ran `git grep -I -n -i -F --and` per repository per call
  (`src/source/search.go`, `Runner.Grep`). Only an identical repeated question was served
  from `st.cache`, and a grep that hit its budget returned a partial group, which was not
  cached.
- `BenchmarkSearchCode/GitGrep`, on the generated repository of
  `agenttools_bench_test.go` (100 files, 800 functions, 1,500 commits), Apple M4 Pro:
  about 13 ms per new search.
- The first in-memory version took about 192 µs per search, and almost all of it was
  `regexp.MustCompile` of two Unicode-class patterns per word in `newCodeMatcher`.
- A CPU profile of a search over every kind with the index built
  (`BenchmarkSearchAll/Index`): about 39% of the time is DuckDB `Engine.SQL`. Of that,
  `SearchSymbols` is about 15%, `SearchPeople` about 9% and `SearchFiles` about 8%. The
  commit kind runs through `r.SearchCommits`.

## What was decided

ADR 0045:
- Keep an in-memory index of each head's text files, with a trigram Bloom filter per file.
- Bound it with `lake.limits.search_memory` (default 512MiB) and build it in warm.
- Fall back to git grep when the index is missing, too big, or the words are outside ASCII.
- Replace the per-search regexps with a hand-written case-folding matcher.

## What was built

| File | What |
|---|---|
| `src/source/codeindex.go` | The build (`EachListed` plus one `cat-file` stream), the Bloom filters, the lookup, and `Server.codeIndex` |
| `src/source/search.go` | `Server.grep` reads the index first; `codeMatcher` without regexps |
| `src/source/posture.go` | `Server.warm` builds the indexes last |
| `src/source/source.go` | `codeIndexes`, an LRU bounded in bytes, and `codeIndexLimit` |
| `src/lake/settings.go`, `docs/configuration.md` | `search_memory`, `SearchBytes`, validation |
| `src/source/codeindex_test.go` | Index against git grep on an edge-case fixture; the too-big mark |
| `src/source/search_bench_test.go` | `BenchmarkSearchCode`, `BenchmarkSearchAll`, `BenchmarkCodeIndex` |

## Proof (2026-12-03)

`go test -tags duckdb_arrow ./src/source -run '^$' -bench 'SearchAll|SearchCode|CodeIndex' -benchtime 200x -benchmem`, Apple M4 Pro:

| Benchmark | Before (git grep) | After |
|---|---|---|
| Code search, new question | 12.98 ms, 421 allocs | 7.6 µs, 61 allocs |
| Code search, cached | 2.4 µs | 1.1 µs |
| Search over every kind, new question | 64.2 ms | 35.5 ms |
| Index lookup alone | | about 1.8 µs |
| Index build (100 files) | | about 30 ms |

`TestCodeIndexGrepMatchesGitGrep` checks the index against git grep on 14 searches: the
same lines, line numbers, order and "more" flag. It also checks that the index refuses
four searches that git grep folds differently.

## Follow-ups

- Issue 447 (part of issue 403): in-memory indexes for the commit, symbol, person and file
  kinds. Their DuckDB queries are most of the 35.5 ms left in a new search over every kind.
- One index per head. Several large repositories whose text passes `search_memory`
  together evict each other.

## Update 2026-12-03: the four DuckDB kinds (issue 447)

Re-measured on the benchmark repository: a search over every kind with the code index only
took about 12.4 ms (the 35.5 ms above was on a busier machine), almost all of it in the
DuckDB statements of the file, symbol, commit and person kinds. With a per-head
`query.SearchIndex` for those four it takes about 38 µs. `TestSearchIndexMatchesSQL` holds
the four to the rows, totals and order of their SQL. See ADR 0045, update 2026-12-03.
