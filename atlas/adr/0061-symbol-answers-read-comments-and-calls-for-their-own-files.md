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
