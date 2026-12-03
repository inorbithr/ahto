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
- Bound it with `lake.limits.search_memory` (default 1GiB since 2026-12-03, issue 482) and build it in warm.
- Fall back to git grep when the index is missing, too big, or the words are outside ASCII.
- Replace the per-search regexps with a hand-written case-folding matcher.

## What was built

| File | What |
|---|---|
| `src/source/codeindex.go` | The build (`EachListed` plus one `cat-file` stream), the Bloom filters, the lookup, and `Server.codeIndex` |
| `src/source/search.go` | `Server.grep` reads the index first; `codeMatcher` without regexps |
| `src/source/posture.go` | `Server.warm` builds the indexes last |
| `src/source/source.go` | `codeIndexes`, an LRU bounded in bytes, and `codeIndexLimit` |
| `src/source/cache.go`, `src/internal/lru/lru.go` | `newWholeLRU` and `Options.MaxValue`: the code index LRU keeps an index as heavy as its bound (issue 464) |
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

## Large repositories rebuilt their index on every search (2026-12-03, issue 464)

The LRU refused any value over an eighth of its bound. At the default `search_memory` of
512MiB, that meant every code index over 64 MiB, while `codeIndexLimit` allows 384 MiB. Such
an index was built, refused and handed to `Evicted`. The search ran git grep within the
150 ms budget and answered `partial`, and the next search built the index again. One gateway
session logged 416 builds.

`lru.Options.MaxValue` now sets the heaviest entry kept. Zero keeps the eighth. The code
index cache sets it to the whole bound through `newWholeLRU`. Measured through
`source_search` (`kinds: ["code"]`, `limit: 3`) on a laptop lake of nine repositories:

| Search | Before | After |
|---|---|---|
| "func TestReadFull", all repositories | 0 hits, `partial`, 155 ms | 1 hit, 10.7 ms |
| "func TestReadFull" in golang/go | 1 hit, `partial`, 156 ms | 1 hit, 15.7 ms |
| "ReadFull" in golang/go | 177 hits, `partial`, 156 ms | 376 hits, 15.1 ms |
| The same searches repeated | the same, plus three index rebuilds | 0.07 ms (answer cache), no rebuild |
| Index builds after a restart | 3 more per search | 9, one per repository |

`TestCodeIndexCacheKeepsALargeIndex` fails without `MaxValue` and passes with it.
`TestMaxValue` covers the option in the LRU.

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

## Update 2026-12-03: the search index key (issue 482)

A gateway on a laptop over nine repositories rebuilt all nine search indexes (23 builds,
145 s) after one local commit and seven `unchanged` syncs. The key held `state.history`, a
hash of the paths of the lake's commits, trees, file_versions, symbols and comments files.
Lake files are shared by all repositories, so any write changed every key, and the replaced
entries stayed in the cache until the LRU evicted them.

The key is now the repository, the commit, the repository's last snapshot (`Repo.Snapshot`,
which an `unchanged` crawl keeps) and a stamp: the number of `symbols` and `file_versions`
rows the head's files have (`Repo.SearchIndexStamp`, two counts, once per state). The parse
step adds those rows after the crawl without a new snapshot, so the stamp is what makes the
key move when this repository's symbols or languages land, and only then. The commit rows
come with the crawl, so the snapshot covers them. A store also drops the entry its slot
(one per repository and kind) held before, so a rebuild never holds both.
`TestSearchIndexKeptAcrossOtherRepositoryWrites` fails before the change (another
repository's write dropped the index) and passes after, and holds one search index per
repository after two rebuilds. `TestSearchIndexStampMovesWhenSymbolsLand` holds the other
direction. The budget sizing of issue 482 is not part of this change.

## Update 2026-12-03: one budget for both kinds (issue 482)

Asked: on a lake of nine repositories the code indexes (about 416 MiB) and the search
indexes (about 162 MiB) are 578 MiB together, over the 512MiB default, so one all-repositories
`source_search` evicted an index it needed on every call and answered `partial`. The issue
offered two options: a separate budget for search indexes, or one default sized for both.

Decided: keep the one cache (`Server.codeIndexes`) and raise `lake.limits.search_memory` to
1GiB. A second cache would split a bound the owner sets once and would need its own eviction
rule, while the issue's own measurement shows 1GiB holds every index of the nine-repository
lake with no rebuild (34 ms warm, 0.15 ms cached, against 155 to 1,278 ms and `partial`).
Memory is only taken as indexes are built, so a lake of small repositories does not use it.
The setting stays a size or a share of RAM, and the ADR 0045 and RFC 0043 text now says 1GiB.

Built: `Server.index` notes the key each slot held. When the cache has dropped that very
key and a search needs it again, it logs one warning, "source: the code and search indexes
do not fit in search_memory ...", with the index, the bytes held and the bound. A new
commit replaces the slot's key and logs nothing. `TestIndexesThatDoNotFitLogOneLine` covers
both cases. The other two parts of the issue (the per-repository key and dropping the
replaced entry) were done in the earlier change of this study.

Not measured here: a nine-repository gateway with the new default (the numbers above are
from the issue's run).

## Update 2026-12-03: measured on main with both changes

A gateway on a laptop, main b313cabb (the per-repository key and the 1GiB default, no
`search_memory` override), over the same nine-repository lake. This measures the gap noted
in the previous update.

`source_search` over every kind, `limit: 3`, all repositories, four runs per text:

| Text | First run | Runs 2 to 4 | `partial` |
|---|---|---|---|
| `Server.Close` | 26.3 ms | 0.6 to 0.8 ms | none |
| `search index built` | 43.2 ms | 0.6 to 1.1 ms | none |
| `newproc1` | 22.9 ms | 0.6 to 0.8 ms | none |
| `func main` | 180.5 ms | 0.6 to 0.9 ms | none |

The log since the restart, during about three minutes of scheduled syncs:

| | Count |
|---|---|
| "source: code index built" | 9 (startup) |
| "source: search index built" | 11: 9 at startup, then 1 per published commit of the local repository (2) |
| syncs that finished `unchanged` | 9, none followed by a build |
| "do not fit in search_memory" warnings | 0 |

Before, the same lake rebuilt all nine search indexes after every sync (23 builds in four
minutes, see the issue 482 update), and the default bound answered `partial` on every
all-repositories search.

`scripts/speed.sh`, tool rows (`ROWS=tools`, `RUNS=5`, golang/go at pin 4f55df07), medians.
Main 62f7b380 is before both changes and #490, #489 and #506; the machine was busy in both
runs (load 18.2 and 21.8), so read the small rows as equal:

| Row | 62f7b380 | b313cabb |
|---|---|---|
| `get_file_cold` | 314 ms | 72 ms |
| `get_file_warm` | 21.3 ms | 19.6 ms |
| `get_file_past_end` | 34.3 ms | 30.7 ms |
| `search_symbol` | 740 ms | 267 ms (runs 170 to 525 ms) |
| `search_phrase` | 17.4 ms | 14.9 ms |
| `search_author` | 16.0 ms | 16.2 ms |

`search_symbol` is still the slowest row by an order of magnitude. That is the next thing to
look at.
