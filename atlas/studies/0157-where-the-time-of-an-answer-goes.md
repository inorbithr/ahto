---
kind: study
number: 157
title: Where the time of an answer goes
status: built
date: 2026-12-29
public: false
summary: "On a busy machine explain_symbol took 0.7 to 0.8 s in the middle, and 12.5 s in the seconds after a new snapshot. The index of names was built again at each snapshot, small files were never merged, and four stages read a whole tree or table for one name. After the repairs a default answer takes 69 ms on ahto and 77 on golang/go, half of before, in part because it leaves out three sections; with every section it is about a fifth faster. Measured against git grep on the same names in the same minutes."
---

# What was asked

Diagram: art-531c045432032100e8e1 (artifacts/diagrams/where-the-time-of-an-answer-goes.json)

Find out where the time goes when an agent asks, name the causes by the seconds they cost, and repair them. The bar: definition, callers and code under 50 ms in the middle, a default answer under 200 ms in the middle and under 500 ms for nine of ten, and faster than git grep.

# How it was measured

- **A served gateway in its container**, 0.2.14 (`f7cc452c`), with a large lake of several repositories and new commits every minute: 5 names of ahto and 10 of golang/go, the first ask and the second, and the gateway's own log of 7.8 hours.
- **Copies outside a container**, Apple M4 Pro, macOS: 0.2.14 and builds with the repairs, each on its own copy of one lake, `query_memory` 1500MB, `search_memory` 512MiB, 4 threads. ahto with its whole history, golang/go to a depth of 300 commits, 58 small files beside the large ones in each table that explain_symbol reads.
- The versions and git were asked name by name in turn, in random order, so that a burst of load hits all alike. The race of definition and callers is `git grep -n -w`; the one with the lines of code is `git grep -n -w -C 5`. git finds the word and not the call: the race compares the time only.
- The machine was not idle. The load stands beside each table. The same name asked again moves by about a fifth, so a smaller difference is noise.

Places are at `f7cc452c`.

# What was found

First ask, index there, load 12 to 18, milliseconds inside the served gateway, middle and nine of ten:

| Question | ahto | golang/go |
|---|---|---|
| explain_symbol, whole | 726 / 949 | 830 / 1550 |
| the same without history, owners, co-changes and security | 269 / 314 | 222 / 980 |
| impact | 343 / 365 | 254 / 947 |
| source_search (over HTTP) | 140 / 186 | 822 / 1446 |

The same question at the same snapshot takes 0 ms the second time, and HTTP adds 2 to 4 ms. An agent that sends one call waits 0.05 to 0.12 s outside the gateway.

One section alone, middle, load about 13. Sections share their work in a whole answer, so they do not add up:

| | definition | caller | test | history | owner | co_change | security |
|---|---|---|---|---|---|---|---|
| ahto | 123 | 223 | 240 | 330 | 270 | 291 | 431 |
| golang/go | 57 | 148 | 168 | 204 | 154 | 151 | 384 |

## The causes

1. **The index of names was thrown away at each snapshot: about 12 s for a question that met it.** `headUses` (`src/query/browse.go:577`) holds in memory which files name a symbol, and `keepVersions` (`src/source/changes_since.go:47`) kept it for the same snapshot only. A snapshot came every 51 s, the index was ready again after 8.5 to 9.4 s, so it was missing 14 % of the time. Without it explain_symbol took 12.5 s in the middle (6 calls) and source_search 3.3 s against 0.39 (85 calls).
2. **Most snapshots change nothing an answer reads.** ahto had 89 syncs with changes in that time, and its default branch moved 5 times: the rest were commits on other branches. The id of a snapshot also covers refs the crawl does not select (`makeSnapshot`, `src/crawl/crawl.go:443`). With each one the search index (1.4 to 1.7 s) and the kept answers of the repository went too.
3. **Small files were never merged.** `CompactSmall` (`src/syncer/syncer.go:395`) looked at the average size of a table's files, and a few large ones lift it. The table of calls had 668 files, 635 of them under 1 MB. The same rows in three shapes, definition and callers, middle in ms, load 27 to 44:

   | | ahto | golang/go |
   |---|---|---|
   | 3 to 6 files a table | 34 | 66 |
   | 61 to 64 files, 58 of them small | 64 | 106 |
   | one file a table | 58 | 140 |

   So 58 small files cost 30 to 40 ms, and one single file is no better: merge the small ones and leave the large ones alone. What 668 cost was not measured.
4. **A commit that is not the head had no index** (`src/query/browse.go:557`): impact and relevant_tests took 3.7 to 10 s there on the served gateway (17 calls).
5. **The text of search does not fit into 512 MiB when a gateway holds many repositories.** source_search on golang/go: 1463 ms in the middle there, 12 ms in the copy, where it fits. The default of `search_memory` is 1GiB.
6. **The rules of a language ran for names of another one.** `explainSymbol` (`src/source/agenttools.go:1225`) narrowed Rust and JavaScript to the language of the definitions, not Swift, so in a tree with Swift every name paid for reading its types.
7. **What depends on the tree alone is computed for each question**: the Rust modules that name a definition (`:330`), the names of the crates (`:353`), the types of a Swift tree (`:808`).
8. **History reads the symbols by blob for one name** (`:1099`). In the copy that is 53 of about 62 ms.
9. **Security joined every advisory for each name** (`fixesSQL`, `src/source/builtins.go:595`): 320,388 advisories, 148,027 references and 435,181 scores.

# What was decided and built

- The index is carried over to the new snapshot, and the old one answers until then (2 s at most) (cause 1). The search index stays while the head stays (cause 2).
- Files under 1 MiB are merged once a table that explain_symbol reads has more than 16 of them, the other tables at 64. Large files stay as they are (cause 3).
- A commit near the head gets an index of its own, made from the head's (`IndexNear`) (cause 4).
- The rules of Swift and Dart are read only for definitions in such files (cause 6).
- The fix commits of a head are kept, and the security rows of a symbol are looked up there (cause 9).
- explain_symbol answers up to 8 names at once, has a section with the lines of the definitions (`code`), and leaves history, owners and co-changes out unless asked: `section=all` gives them too, all sections but `code` and `member`, which come only by name.

Not chosen: one file for each table (cause 3); a second copy of all symbols sorted by name for the history (cause 8), since history is no longer in the default answer.

# What it gives

Load 9 to 15, two rounds, middle / worst in ms. "First" counts how often ahto was before git.

| Question | | git grep | 0.2.14 | with the repairs | first |
|---|---|---|---|---|---|
| definition and callers | ahto | 63 / 1173 | 65 / 87 | 61 / 86 | 6 of 10 |
| | golang/go | 174 / 210 | 72 / 110 | 70 / 115 | 20 of 20 |
| with the lines of code | ahto | 66 / 79 | - | 71 / 86 | 2 of 10 |
| | golang/go | 174 / 1860 | - | 87 / 141 | 20 of 20 |
| default answer | ahto | - | 150 / 173 | 69 / 95 | - |
| | golang/go | - | 151 / 185 | 77 / 125 | - |
| every section | ahto | - | 157 / 181 | 129 / 141 | - |
| | golang/go | - | 154 / 208 | 121 / 179 | - |
| eight names with code, one call | golang/go | 1358 | - | 267 | - |

A part of the gain of the default answer is less work: on ahto it is 1.5 KB instead of 10.8. "Every section" is the same work before and after.

A commit that is not the head, and eight callers at once, definition and callers, load 21 to 32, middle in ms:

| Question | | git grep | 0.2.14 | with the repairs |
|---|---|---|---|---|
| older commit | ahto | 54 | 255 | 104 |
| | golang/go | 210 | 285 | 138 |
| impact at an older commit | ahto | - | 307 | 114 |
| | golang/go | - | 302 | 136 |
| eight at once at the head, until all are done | ahto | 156 | 394 | 351 |
| | golang/go | 832 | 559 | 524 |
| eight at once at an older commit, until all are done | ahto | 130 | 1635 | 609 |
| | golang/go | 830 | 1566 | 951 |

In all these questions the rows were the same before and after. 451 definitions and callers were looked up in git, and each stands on its line.

# Measured again before 0.2.20 (30 December 2026)

The released 0.2.19 against the code of 0.2.20 (a build before the tag, with every change of the release in it) and
`git grep -n -w`, on an Apple M4 Pro with 14 cores and 48 GB, macOS 27.0.1, git 2.56.1. Other work was running: the load was
9 to 11. Both gateways ran at the same time, warm, on copies of the same lakes; the two were asked in turn and `git grep` after
them, for the same names. "Usual answer" is `explain_symbol` without `section`. Each cell is the middle and the ninth of
ten, in ms; the last column is the share of the pairs in which 0.2.20 was faster.

| Question | Repository | Pairs | 0.2.19 | 0.2.20 | git grep | 0.2.20 faster in |
|---|---|---|---|---|---|---|
| one name, definition, callers and code | ahto | 40 | 37 / 57 | 31 / 43 | 56 / 66 | 95 % |
| one name, definition, callers and code | golang/go | 40 | 44 / 53 | 38 / 46 | 172 / 195 | 98 % |
| one name, usual answer | ahto | 40 | 45 / 63 | 38 / 58 | 58 / 68 | 90 % |
| one name, usual answer | golang/go | 40 | 154 / 202 | 82 / 107 | 166 / 176 | 98 % |
| eight names, definition, callers and code | ahto | 15 | 96 / 113 | 71 / 84 | 82 / 120 | 100 % |
| eight names, definition, callers and code | golang/go | 15 | 122 / 159 | 95 / 130 | 396 / 873 | 100 % |
| eight names, usual answer | ahto | 15 | 116 / 130 | 84 / 114 | 80 / 100 | 100 % |
| eight names, usual answer | golang/go | 15 | 618 / 775 | 242 / 302 | 396 / 855 | 100 % |

The sections that are asked for by name, one name, 40 pairs each, the same day and machine, load 10 to 12. They follow moved
files since 0.2.20, and on golang/go that makes them slower:

| Section | Repository | 0.2.19 | 0.2.20 | git grep | 0.2.20 faster in |
|---|---|---|---|---|---|
| history | golang/go | 155 / 198 | 199 / 253 | 177 / 219 | 2 % |
| owner | golang/go | 118 / 156 | 160 / 198 | 165 / 170 | 2 % |
| all | golang/go | 179 / 229 | 223 / 271 | 167 / 196 | 2 % |
| history | ahto | 46 / 59 | 47 / 58 | 57 / 83 | 38 % |
| owner | ahto | 35 / 39 | 36 / 43 | 53 / 57 | 25 % |
| all | ahto | 60 / 74 | 61 / 75 | 52 / 56 | 38 % |

# What is left

As of 29 December 2026, by the measurements above of that day; the ones before 0.2.20 stand in the section before this one.

- On a repository of the size of ahto, git grep is level for one name and faster for eight at once: the engine has 4 threads, eight git greps use eight cores.
- The first question at an older commit: 346 ms on ahto, 439 on golang/go.
- The bar of 50 ms for definition, callers and code is not reached: 71 and 87 ms. On 30 December, with less load, one name takes 31 and 38 ms, and 0.2.19 took 37 and 44.
- Cause 7 is not repaired, and a commit on a branch that is not selected still makes a snapshot. Its refs have readers (the list of branches, a branch asked by name, the trees of tags), so they must still be written.
- Not measured: the repaired version in a container on a large lake.
