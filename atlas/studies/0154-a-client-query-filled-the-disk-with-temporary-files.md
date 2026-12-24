---
kind: study
number: 154
title: A client query filled the disk with temporary files
status: built
date: 2026-12-23
public: false
summary: "One SQL query could write gigabytes of temporary files and not end. Most of it came from head_files, which walked the tree at query time. head_files now reads the finished file list, and one client query has a spill limit of its own, lake.limits.query_spill (2GB)."
---

# What was asked

Diagram: art-8043f02ce07068b837f2 (artifacts/diagrams/one-client-query-its-process-and-its-limits-beside-index-bui.json)

A client's SQL query filled the disk with temporary files. Find why, and stop it.

# What was found

Read on main at `3f7fb71e4` and measured on 2026-12-23.

- `head_files(repo)` was `SELECT * FROM files_at(head_tree(repo))` (`src/query/query.go:192-193`): a recursive walk of the tree entries at query time, although the derive step already writes every head tree's file list to `tree_files`.
- A client query had no spill limit of its own. Its process (`src/source/isolate.go:631` sets its other caps) got `spill_max` as every engine does (`src/lake/settings.go:396`, `SpillLimit`): 32GB or a quarter of the free disk.
- golang/go, 16,822 files, a count over `head_files`: 2.9 s and 3.7 GB of memory.
- Four questions on `head_files` on a lab store (375 MB, 4 threads, six at a time, 18:56 UTC, idle machine): `LIMIT 2` took 24 s and ended out of memory, a count 23 s, the join with `symbols` 21 s and out of memory, the join with `calls` 21 s and out of memory. They wrote 1.2 to 3.0 GB of temporary files.
- 16 real statements through a served gateway on a lab store wrote 9,073 MB, the temporary folder reached 1,722 MB and 8 of the 16 timed out.
- For the size of a limit: 26 real questions that ended well each wrote 0 MB of temporary files. Four large sensible ones need 723, 1,084, 1,293 and 1,356 MB. `symbols` joined with `calls` over a whole lake fails with or without a limit (out of memory at 4.7 GB).

# What was decided

- `head_files` reads `tree_files` and a small table, `head_walk`. Before a statement runs, only the heads of the repositories it names that `tree_files` does not have yet (crawled, not derived) are walked into `head_walk`, once per engine, so no answer is short and a ready repository keeps the short plan while another one waits. A statement that does not name its repository as a literal looks at every repository and walks only the missing ones.
- `lake.limits.query_spill` (default 2GB, `"0"` for none) limits the temporary files of one client query that runs in a process of its own. It only lowers `spill_max`. Index builds and ahto's own questions keep `spill_max`. Four queries at once (`query_running`) can write at most 4 x 2 GB.
- At 2GB, the 26 questions and the four large ones are not refused by it.

# What was built

- `src/query/query.go`, `src/query/heads.go`: the `head_files` macro over `tree_files` and `head_walk`, filled for the named repositories only.
- `src/lake/settings.go`, `src/source/isolate.go`: the limit, set in the query's process, and its refusal.
- Tests: `TestHeadFilesReadsNoTreeEntries` (same rows as `git ls-tree` and `files_at`), `TestQuerySpill`, `TestQueryWorkerSpillCap`.
- Rule: atlas/rfc/0004, "Client SQL". Pointer: atlas/adr/0067.

The same measurements after the change:

- golang/go count: 0.14 s and 0.15 GB, the same md5 over all rows.
- The last form, with `head_walk`, on the same golang/go lake (7.9 GB with its other files), three new processes each: `SELECT 1` 0.05 s; a statement that needs the macros 0.09 to 0.13 s; `count(*)` over `head_files` 0.11 to 0.13 s, over `tree_files` directly 0.12 to 0.13 s. So the look for missing heads costs a new process about 0.02 s at most.
- Found in review: a call of `head_files` or `commits_of` with its name in quotes, or with a comment inside, was not recognised, so nothing was filled for it and it answered no rows and no error (`commits_of` before this change too). Quotes and comments are part of the pattern now, and a call it still does not know looks at every repository (`otherCalls` in `src/query/heads.go`, `TestCallSpellings`).
- Measured after the first push: the look for missing heads, one statement with `NOT EXISTS`, took each `head_files` question to a peak of about 435 MB on a lake with 2.8 million rows in `tree_files` (190 MB before it), since the join built a table over every row's tree id. Now it reads the heads of the named repositories first (about 180 MB) and asks `tree_files` for those ids by value (about 155 MB).
- `head_walk` holds paths as the lake has them, so client SQL reads it only through `head_files`, masked like `tree_files` (`src/query/shadow.go`), and is refused when it names the table; `TestShadowEveryView` checks both.
- The four questions: 0.8 s, 0.7 s, 1.4 s and 2.1 s, no temporary files, all rows equal to `git ls-tree`.
- The 16 statements: 127 MB written, the temporary folder at most 1 MB, none timed out.

# Known limits

- The walk is left for a repository that waits for its list, and for a statement that does not name a repository as a literal while one waits. On a gateway in daily use 1 of 197 samples in 15 minutes had such a repository, with 7 crawls in that time.
- The refusal names `query_spill`, and `spill_max` or a quarter of the free disk where that is less; raising `query_spill` does not help in the second case.
- A much larger lake, or less memory, needs more than 2GB for the same questions.
- Where a query runs in the calling process (no process of its own), `query_spill` does not apply.
