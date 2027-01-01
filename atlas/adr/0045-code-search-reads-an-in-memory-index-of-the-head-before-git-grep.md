---
kind: adr
number: 45
title: Code search reads an in-memory index of the head before git grep
status: accepted
date: 2026-12-03
public: true
summary: "source_search answers its code kind from an in-memory copy of each repository head's text files with a trigram filter per file, bounded by lake.limits.search_memory (1GiB). It gives the lines git grep gives, in the same order. A head with no index yet, or a word outside ASCII, still runs git grep."
---

## Context

`source_search` with the code kind ran one `git grep -I -n -i -F --and` per repository per
call (`Runner.Grep`). On the generated benchmark repository (100 files, 800 functions,
1,500 commits) a code search took about 13 ms. Most of that was starting git and reading
the files again for every call. The answer cache (`st.cache`) only helps the same question
asked twice. A grep that ran out of budget returned a partial group, and that group was
not cached.

Each call also compiled two Unicode-class regexps per word to rank and mark the hits.
Once the lines came from memory, those compiles took longer than the lookup itself (about
190 µs out of about 192 µs).

## Decision

- **An index per repository head.** It holds the text files of the head: each distinct
  blob once, in git's path order, with a Bloom filter of each blob's ASCII-lowercased
  trigrams (4 bits per distinct trigram, at least 64).
  - Text means what `git grep -I` reads. It skips symlinks, submodules, and blobs with a
    NUL in their first 8,000 bytes.
  - A lookup checks each file's filter against the trigrams of the words. It searches the
    files that pass for the longest word, then checks the line for the other words. The
    result is the same lines, line numbers, order and "more" flag that git grep gives.
- **Built once and shared.** The index is built through `Server.do`, which shares the
  build the same way a code scan is shared. It is kept in `Server.codeIndexes`, an LRU
  bounded in bytes, keyed by repository and head commit. `Server.warm` builds it after the
  other warm steps.
  - The LRU keeps an index as heavy as its whole bound (`newWholeLRU`, `lru.Options.MaxValue`).
    The other LRUs refuse a value over an eighth of their bound. For this cache, that refused
    every index over 64 MiB at the default, so a large repository rebuilt its index on every
    search and never read it (issue 464, fixed 2026-12-03).
  - A code search that finds no index yet starts the build and runs git grep for this
    call. The next call reads the index.
- **Bounded by a setting.** `lake.limits.search_memory` defaults to 1GiB. It takes a
  size or a share of RAM, and `0MiB` turns the index off. A head whose text is larger than
  three quarters of it is marked too big and keeps using git grep. The mark keeps later
  calls from reading the head again.
- **When the index does not answer.** A word with a byte outside ASCII or a line feed is
  left to git grep, because git grep folds case on those differently. So is an empty word.
- **No regexp per search.** The hit ranking and marking use `codeMatcher`. It folds case
  with `unicode.SimpleFold` and finds word starts by hand, with the same rules as
  `query.WordStart`: after a non-letter, or as the upper case in camelCase.

## Consequences

- On the benchmark repository (Apple M4 Pro): a new code search drops from about 13 ms
  (git grep) to about 7.6 µs, and a repeated one is about 1 µs (the answer cache). A
  lookup in the index alone takes about 1.8 µs, and a build takes about 30 ms.
- A search over every kind drops from about 64 ms to about 35 ms. Most of the rest is the
  DuckDB queries of the symbol, person, file and commit kinds (issue 447, part of issue 403).
- Memory: up to `search_memory` stays resident while the server runs.
- Limitation: the LRU is shared by all repositories. Several large repositories whose text
  together passes the bound evict each other, and an evicted repository goes back to git
  grep until its index is rebuilt.
- On a laptop lake with nine repositories (2026-12-03, issue 464), before the MaxValue fix the
  three indexes over 64 MiB (golang/go at 138 MB, solgo at 128 MB, captain-claw at 82 MB)
  were rebuilt after every code search. Each search there was cut at the 150 ms git grep
  budget and came back `partial` ("ReadFull" in golang/go: 177 of 376 hits, 156 ms). After
  the fix, each index is built once, and the same searches answer in full in 10.7 to
  15.7 ms, or about 0.07 ms when repeated. `TestCodeIndexCacheKeepsALargeIndex` covers it.
- `TestCodeIndexGrepMatchesGitGrep` compares the index with git grep on a fixture with
  CRLF lines, no final line feed, duplicate blobs, a binary file, a late NUL, a symlink,
  `-diff` attributes and non-ASCII text.

## Update 2026-12-03: the file, symbol, commit and person kinds (issue 447)

The other four kinds of `source_search` now read memory too, from one `query.SearchIndex`
per head.

- **What it holds.** The rows the four SQL statements read: the files of the head with
  their language, the symbols joined to those files with their declaration line, and the
  first-parent commits with their message and author. The person rows are counted from the
  same commits, per author name, with the newest time, the forge noreply address and the
  distinct emails.
- **Same rows, same order.** `Files`, `Symbols`, `Commits` and `People` give the rows and
  the total of `SearchFiles`, `SearchSymbols`, `SearchCommits` and `SearchPeople`, with the
  same rank and sort keys. `TestSearchIndexMatchesSQL` compares them on 18 word sets and 4
  limits, with upper case, non-ASCII names, a hex id prefix and several words.
- **One matcher.** The code kind's `codeMatcher` moved to `query.Matcher`. The code kind
  and the four new kinds share it, so exact, prefix, word-start and any-match rank the
  same everywhere. It replaces the SQL `WordStart` regexp for these kinds.
- **One cache, one flight, one warm path.** The index sits in the same LRU as the code
  index, under `search_memory`, and is built through `Server.do` by the shared
  `Server.index` (also now used by `codeIndex`). `Server.warm` builds it after the code
  index. While it is not built, or when its rows pass the bound (`TooBig`), the SQL
  answers as before.
- **Staleness.** Symbols and history arrive after a head is first crawled, so the key holds
  the commit and a hash of the table files the rows come from (`historyOf`). Logins change
  without a new snapshot, so the account of a person is looked up at query time and is not
  stored.
- **Result (Apple M4 Pro, `BenchmarkSearchAll`, new search over every kind).** Index: about
  12.4 ms before, about 38 µs after (git grep path with the index off: about 20 ms, unchanged).

## Update 2026-12-03: the key and the replaced entry (issue 482)

- **Key.** The search index key was the repository, the commit and `state.history`, a hash
  of the lake's table files. Lake files are shared by all repositories, so another
  repository's sync (or an `unchanged` one) rebuilt every index. The key is now the
  repository, the commit, the repository's last snapshot and a stamp of the symbol and
  file_versions rows of the head's files (`query.Repo.SearchIndexStamp`). The stamp keeps
  the earlier reason for the hash: symbols and languages land after the crawl with no new
  snapshot, and then this repository's key changes. `historyOf` and `state.history` are
  removed.
- **One entry per repository.** `Server.index` takes a slot, the repository and kind. When
  an index is stored it drops the entry its slot held, for the search index and the code
  index alike, so a new commit or stamp does not leave the old index in the cache.

## Update 2026-12-05: a search at a commit

- **What.** `source_search` takes `commit` (a commit id, branch, tag or `HEAD`), as
  `source_get_file` does. Empty and `HEAD` are the default branch head, as before. A commit
  needs one repository: `repo`, or a commit id only one repository holds.
- **Why.** Every other read tool answers at a commit, and the history bench asks each
  question as of one. A search without it answered from the head, so its paths and lines
  could differ from the commit asked about, and the model re-read the file to check.
- **The indexes stay head only.** The search index and the code index are built for the
  head. A search at another commit skips both and answers from the lake rows of that commit
  and `git grep` at it, the paths this ADR keeps for an index that is not built. A head
  search is unchanged.
- **A symbol hit carries its line.** Each symbol hit has `line`, the text of `start_line`
  as written, trimmed and cut at 200 bytes. The symbols query and the search index carry
  each symbol's blob id (one string per blob in the index). At the head, once the code
  index is built, the line comes from the index's own text (`codeIndex.textOf`, a binary
  search of its path order), with no call to git: a first build read each blob from git per
  hit and took `SearchAll/Index` from 1.6 to 4.5 µs on the Linux box. Otherwise, and for a
  file the index does not hold, the answer reads each distinct blob once, opening the mirror
  only then. A blob that cannot be read leaves `line` empty. `commit: "HEAD"` with no
  `repo` searches every repository, as an empty commit does. Before this, the model searched, then read the file only to see the
  declaration.

## Update 2026-12-29: search in a very large repository takes less memory

Diagram: art-43e66f28d747a4d1dfa9 (artifacts/diagrams/symbol-search-without-an-index.json)

- **What was seen.** On a gateway with eight repositories, two of them as large as torvalds/linux and nodejs/node, and
  `query_memory` 3 GB, a search in these two could fail after some seconds, with DuckDB's own text as the answer.
- **Why.** The first search of a repository starts the build of its index and asks the lake with SQL meanwhile. The build
  read all symbols of the head in one query: DuckDB held a join over them and then the whole result, for the 5,967,890
  symbols of torvalds/linux 2.8 GB for 10 s. The index was then over its limit and thrown away. The SQL search beside it also carried the signature of every match through the join,
  the window and the sort.
- **Decision, the build.** It counts the symbols of the head first and stops there when they cannot fit the limit. Else
  it reads them in slices by blob id (`BlobBuckets`), about 500,000 symbols each, and the comments only for symbols
  without `name_line`.
- **Decision, the SQL search.** It matches and sorts without the signature, and reads it, and the end of the doc comment,
  for the shown rows alone.
- **A lack of memory is said in words.** A search answers `resource_exhausted`, "the gateway had no memory left for this
  query; ...", as the SQL page does. Other calls answer `internal`, "the gateway ran out of memory before it could
  answer": some of them write first and read then, and `resource_exhausted` would say that nothing was changed (RFC 0049).
  The engine's own words go to the log.

The build of the index alone, on an M-series Mac, limit 1 GiB, the newest state of each repository, two builds each:

| | 0.2.18 | 0.2.19 | now |
|---|---|---|---|
| torvalds/linux, 3 GB: memory at the peak | 2819, 2549 MB | 2811, 2806 MB | 231, 200 MB |
| the same: time until it is known to be too big | 10.4, 10.5 s | 10.0, 9.0 s | 3.9, 3.0 s |
| nodejs/node, 3 GB: memory at the peak | 798, 815 MB | 785, 799 MB | 240, 182 MB |
| the same: time, the same 1,089,744 symbols | 3.0, 2.6 s | 2.7, 2.5 s | 1.6, 1.4 s |

The SQL search with no index; golang/go with its whole history (16.9 million symbols of 205,055 blobs) where nothing else
is named:

| | before | now |
|---|---|---|
| 250 MB, two searches of the symbols, two of all kinds | 4 of 4 fail | 4 of 4 answer |
| 3 GB, 22 words, symbols: middle / nine of ten / worst | 718 / 820 / 932 ms | 401 / 600 / 723 ms |
| nodejs/node, whole history, 1.2 GB, first search after a start | 4.74 s | 0.76 s |
| the same answers, 24 words with 20 hits each | | 24 of 24 |
| a generated repository of 3,000 files, one hit / many hits | 21.4 / 28.7 ms | 25.0 / 35.0 ms |

The last row is the price: a small repository is asked 4 to 6 ms longer while it has no index.

**After the release (2026-12-30).** The same gateway with 0.2.20: 13 searches in torvalds/linux and nodejs/node, none
failed for memory. One that was not kept from before took 7 to 9 s while nothing else ran and 9 to 13 s while
torvalds/linux was fetched. The code part says that it is partial when its time ran out, for torvalds/linux and, beside
the fetch, for nodejs/node too.

**Not solved here.** The indexes still push each other out when they do not fit together, and are built again at the next
question; torvalds/linux has none with 1 GB.

**Not shown.** That other questions or the whole gateway fail was not shown: with node, linux, go and ahto in one lake and
the same limits, 11 searches in a row passed in all versions on a Mac, which is through with the build sooner than a small
server.
