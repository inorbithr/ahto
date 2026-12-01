---
kind: adr
number: 28
title: Client SQL reads a salted hash in place of each email address
status: accepted
date: 2026-12-01
public: false
summary: "Hiding email addresses in the answer alone let a client read them through any function that changes the text (reverse, hex, string_agg). Client SQL now runs over a shadow of the tables that hold addresses: each address is the first 16 hex characters of a salted SHA-256, and on a locked engine client SQL reads only the lake's tables and a short list of table functions."
---

## Context

Client SQL is every query a person or an agent writes: `ahto query sql`, the server's SQL
route, the MCP tool `source_run_query`, stored functions and the Arrow stream. Until now
`limited` (src/query/workbench.go) hid addresses at the end: each column of the answer
went through `masked`, which replaces an address in text with `[email hidden]` and drops a
blob or other value that holds one.

That check runs on the answer, not on the data the query read. A query that changes the
text before it reaches the answer leaves nothing for the check to find:
`reverse(author_email)`, `hex(author_email)`, `upper(...)`, a `string_agg` over many rows,
or `hex(author_raw)`. Each gave back every author's address in a form that is trivial to
undo. A client could also read files with `read_csv` or `read_parquet`, or the lake's own
files, without going through the views at all (found 2026-12-01; Study 0039).

## Decision

1. **A shadow in front of the tables that hold addresses.** `shadow` (src/query/shadow.go)
   puts a `WITH` clause in front of every client query. It names the shadowed tables, so
   the client's SQL reads the shadow, not the view:
   - `commits`, `tags`, `path_changes` and `author_logins`;
   - each one is `SELECT * REPLACE (...) FROM <table>`, marked `NOT MATERIALIZED` so DuckDB
     still pushes filters and the columns read down into the scan.

   In the shadow:
   - an email column becomes `left(sha256(salt || lower(trim(email))), 16)`;
   - a blank email stays blank, and NULL stays NULL;
   - the raw person and message blobs, and the message and subject text, pass through
     `masked` before the client's SQL sees them.

   What the shadow keeps:
   - The same address has the same hash in every table, so a client can still count,
     group and join authors across tables.
   - The answer keeps its final `masked` pass as before.
2. **A salt per install.** The salt is 32 random bytes, written once as 64 hex characters
   to `private/email-salt` in the data folder:
   - the folder is private (`datadir.Private`);
   - the file is written with `atomicfile.WriteOnce`, so of two processes that start at
     once, one writes and the other reads;
   - so a hash stays the same across restarts;
   - and a client cannot hash a guessed address and look for it.

   Without a data folder, and in tests, the salt is random for the process. No error or
   log carries the salt: the shadow's text is never part of an error message.
3. **A locked engine reads only the lake.** `LockDown` (the server's engine) sets
   `Engine.locked`. On a locked engine:
   - a table name that is not a view of the lake or a CTE of the query is refused, which
     covers `FROM 'x.parquet'`, `main.commits`, `lake.commits` and other qualified names;
   - a table function outside a short list is refused, which covers `read_csv`,
     `read_parquet`, `glob`, `duckdb_tables()` and `main.range()`. The list is the run
     views, `commits_of`, `head_files`, `range`, `generate_series`, `unnest`, `json_each`
     and `json_tree`;
   - `SUMMARIZE`, `DESCRIBE` and `current_query()` are refused, because they can show the
     shadow's text.

   The CLI's engine is not locked, so a person keeps reading their own files from
   `ahto query sql`.

Considered:
- **Masking harder at the answer.** For example, refusing every function that takes an
  email column. Refused: the list of text functions is long and grows with DuckDB, and an
  aggregate or a cast is enough to slip past.
- **Dropping the email columns from client SQL.** Refused: counting distinct authors and
  joining commits to authors are common questions, and a hash answers them.
- **An unsalted hash.** Refused: the address of anyone whose email is known or guessed
  could be found from the table.

## Consequences

- `author_email`, `committer_email` and `tagger_email` read as 16 hex characters in
  every client answer.
- Text and blobs that hold an address read as before: `[email hidden]` or NULL.
- Built-in functions and the routes that answer authors (ListAuthors, GetCommit and the
  others) do not run client SQL, so they are unchanged.
- The hash is not stable across installs. Two servers give the same author two different
  hashes; a join across servers goes through the author's login, not the hash.
- A client query that named another schema, read a file or used `SUMMARIZE` on the
  server now fails with `ErrInvalid`. Nothing in ahto, its docs or its built-ins did.

## Tests

- `TestSelectReadOnly` (src/query/workbench_test.go):
  - holds each refused form;
  - checks that every leak form (`reverse`, `hex`, `upper`, `concat`, `string_agg` over
    `path_changes`, `hex(author_raw)`, `decode(committer_raw)`, `commits_of`) returns no
    address, no part of one and no hex of one;
  - checks that a self-join of `commits` on author and committer hash still matches.
- `TestLoadSalt` checks that the salt is made once, read back the same, sits in a private
  folder, and that a bad file is refused.
- `TestShadowLocked` checks that the unlocked engine reads a file and the locked one does
  not, and that no failing query's error carries the salt or `sha256`.
