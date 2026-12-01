---
kind: adr
number: 26
title: Client SQL refuses the functions that run SQL from a string
status: accepted
date: 2026-12-01
public: false
summary: "SQL a client sends is checked on DuckDB's own parse of it (json_serialize_sql). SQL passed as a string to query(), query_table() or json_execute_serialized_sql() is not in that parse, so readOnly refuses those functions outright, beside files_at."
---

## Context

Every client query (`query sql`, `source_run_query`, a stored function's query, the Arrow
stream) passes `readOnly` in `src/query/workbench.go`. It reads DuckDB's JSON parse of the
text and accepts exactly one SELECT with no recursive CTE and no `files_at`. DuckDB also has
table functions that take SQL as a string and run it: `query`, `query_table` and
`json_execute_serialized_sql`. The string is a literal in the parse, so whatever it holds,
a recursive query or `files_at` included, was never checked (found 2026-12-01).

## Decision

`readOnly` refuses a call to `query`, `query_table` or `json_execute_serialized_sql` with
`ErrInvalid`, matched on the function name in the parse. DuckDB writes function names in
lower case there, so every spelling (`QUERY`, `"query"`) is caught. A string literal escapes
its quotes in the JSON, so text inside the SQL cannot fake a match.

Considered: parsing the string argument and checking it too. Refused: the argument may be
an expression rather than a plain literal, so checking literals alone would not be enough,
and nothing ahto answers needs these functions.

## Consequences

- Client SQL names its tables directly; `query_table('commits')` becomes
  `SELECT * FROM commits`. Nothing in ahto or its docs used these functions.
- The engine limits stay as they were: external access off, configuration locked,
  `lake.limits.query_memory` (50% of RAM), a time limit and a row limit per query.
- Not built: a separate process per query with an OS memory and CPU cap
  (atlas/rfc/0004, "Client SQL").

## Tests

`TestSelectReadOnly` holds a refused case for each function and spelling; all failed before
the change.
