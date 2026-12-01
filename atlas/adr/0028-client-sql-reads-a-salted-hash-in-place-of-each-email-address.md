---
kind: adr
number: 28
title: Client SQL reads a salted hash in place of each email address
status: accepted
date: 2026-12-01
public: false
summary: "Hiding email addresses in the answer alone let a client read them through any function that changes the text (reverse, hex, string_agg). Client SQL now runs over a shadow of every view it reads: each email column is the first 16 hex characters of a salted SHA-256, every other text column (file contents, paths, ref names, urls) has its addresses hidden before the query sees it, and on a locked engine client SQL reads only the lake's tables and a short list of table functions."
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

1. **A shadow in front of every view the query reads.** `shadow` (src/query/shadow.go)
   puts a `WITH` clause in front of every client query. It names each view the query
   reads, so the client's SQL reads the shadow, not the view:
   - the views read are the table names in DuckDB's parse tree of the query, and the
     views each macro it calls reads (`commits_of`, `files_at`, `head_files`,
     `head_tree`);
   - each one is `SELECT * REPLACE (...) FROM <view>`, marked `NOT MATERIALIZED` so DuckDB
     still pushes filters and the columns read down into the scan.

   In the shadow, by column:
   - an email column (`shadowed`: the author, committer and tagger emails of `commits`,
     `tags`, `path_changes` and `author_logins`) becomes
     `left(sha256(salt || lower(trim(email))), 16)`; a blank email stays blank, and NULL
     stays NULL;
   - a number, a date, a time, a boolean or a UUID passes as it is, and so does an id the
     crawl writes (`*_oid`, a git object id in hex, and `repo_id`, a UUID), so a filter on
     them still reaches the files;
   - every other column goes through `masked`: text has each address replaced by
     `[email hidden]`, a list of text has it in each item, a blob that holds an `@` is
     NULL, and any other value whose text holds an address is NULL.

   So file contents (`blob_contents.text`), paths (`changes`, `file_versions`,
   `head_files`, `tree_entries`), ref and tag names, submodule and remote urls, and the
   parse tables (symbols, comments, syntax) are masked before any function sees them.
   The run views (`runs`, `run_events`, `run_changes`) are shadowed the same way; client
   SQL reads them as tables, and calling them as table functions (`run_changes()`) is
   refused, because the call would read past the shadow.

   `hide_emails(s)` is a macro the engine makes when it opens. It runs the slow pattern
   only on text that holds an `@` with a domain after it, so text with no address costs
   one fast check. Built-in functions and agent tools that answer text call the same
   macro (`HideEmailsSQL`).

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
     `read_parquet`, `glob`, `duckdb_tables()`, `main.range()` and a run view called as a
     function (`run_changes()`). The list is `commits_of`, `head_files`, `range`,
     `generate_series`, `unnest`, `json_each` and `json_tree`;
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
- Text and blobs that hold an address read as before: `[email hidden]` or NULL. This now
  holds for every function over them, not only for the answer.
- A filter on a text column sees the masked text. `WHERE path LIKE '%.txt'` does not
  find a file named `a@b.io.txt`, since its path reads `[email hidden].txt`. A filter
  that names an address finds nothing.
- A filter on a text column (a path, a ref name) no longer reaches the Parquet files,
  because it filters the masked text. A filter on an id, a number or a date still does.
- Measured cost, on a lake of one mid-size repository (4,991 blobs with 56 MB of text,
  1,616 commits, 24,986 changes, 22,176 file versions), locked engine, median of 21 runs,
  in ms:

  | Query | No shadow | Email shadow only | Every view |
  |---|---|---|---|
  | `changes WHERE path = '...'` | 2.3 | 4.7 | 5.8 |
  | `count(*) FROM changes WHERE path LIKE 'docs/%'` | 2.1 | 4.1 | 4.7 |
  | `commits WHERE commit_oid = '...'` | 3.7 | 8.6 | 9.5 |
  | count of commits by author | 1.7 | 6.3 | 7.0 |
  | `blob_contents WHERE text LIKE '%TODO%'` (all file contents) | 42.6 | 45.0 | 72.9 |
  | commits joined to changes, by author | 4.9 | 9.0 | 12.2 |
  | file versions under `src/`, by path | 1.9 | 4.6 | 6.0 |

  A path filter costs 0.6 to 1.4 ms more (15 to 30 percent). A search through every file
  costs 60 percent more; without the check for a domain after the `@` it cost 160
  percent more (112 ms).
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
- `TestShadowEveryView` (src/query/shadow_views_test.go) crawls and parses a repository
  with an address in a file name, a branch name, a tag name, a submodule url, a comment
  and a string. It reads `reverse` and `hex` of the contents, paths, ref and tag names,
  comments and symbols, and of every column of every view, and checks that none holds an
  `@`, a part of the address or its hex. A path filter in a join still finds its file.
- `TestRunViewsDenied` (src/query/runs_test.go) checks that `reverse` and `hex` of a run
  event's text carry no address, and that `run_changes()` is refused.
