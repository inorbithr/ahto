---
kind: adr
number: 61
title: Symbol answers read comments and calls only for their own files
status: accepted
date: 2026-12-04
public: true
summary: "explain_symbol, impact, explain_change and similar_code scanned the whole lake's comments and calls tables for every answer, because the lake tables are parquet views and a join filter does not reach the scan. They now filter those tables by blob_oid IN (the files of the matched symbols or uses), which DuckDB pushes into the scan, and take the declaration line from an aggregate joined back instead of a correlated subquery. The first explain_symbol after a restart went from about 4.2 s to about 1.8 s with the same rows."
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

Measured on a laptop, a lake of 10 repositories, first call of each probe after a restart
and about 75 s of warm-up, main `7b3757f4` against the branch (study 0009, section
"Symbol answers that read only their own files"):

| Probe | main (ms) | branch (ms) |
|---|---|---|
| explain_symbol, 5 symbols on golang/go and tokio, mean | 4,247 | 1,768 |
| impact, relevant_tests, explain_change, exported_api, impact, similar_code, mean | 993 | 636 |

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
- A CTE named more than once in the built query is marked `AS MATERIALIZED`.

## Consequences

- The cost of a symbol answer now follows the number of files it touches, not the size of
  the lake. Adding repositories no longer slows every explain_symbol.
- The rule for new SQL over lake tables: filter by `blob_oid IN (SELECT ... FROM <cte>)` at
  the top level before a join, and use an aggregate joined back instead of a correlated
  subquery.
- The order of rows that tie on every sort key is still not fixed; an answer that needs a
  stable order must sort by a key that does not tie.
