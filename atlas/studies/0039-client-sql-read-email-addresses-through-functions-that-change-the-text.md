---
kind: study
number: 39
title: Client SQL read email addresses through functions that change the text
status: accepted
date: 2026-12-01
public: false
summary: "Client SQL hid email addresses only in the answer, so reverse(), hex(), string_agg() or a raw blob carried them out in a form the check did not match, and a client could read files beside the lake. The same held for every other text column: file contents, paths, ref and tag names, urls and the parse tables. Fixed by a shadow of every view client SQL reads (a salted hash for each email column, addresses hidden in every other text column) and a locked list of what client SQL may read (ADR 0028)."
---

# Client SQL read email addresses through functions that change the text

## What broke

Client SQL is every query a person or an agent writes: `ahto query sql`, the server's SQL
route, the MCP tool `source_run_query`, stored functions and the Arrow stream. ahto never
sends an email address to a client of the server.

Until this change, client SQL hid addresses at the end. `limited` (src/query/workbench.go)
wrapped the query and passed each column of the answer through `masked`:
- text had each address replaced by `[email hidden]`;
- a blob that held an `@` became NULL.

The check reads the answer, not what the query read. Any function that changes the text
on the way gave the address back in a form the pattern does not match:
- `SELECT reverse(author_email) FROM commits`;
- `SELECT hex(author_email) FROM commits`;
- `upper()`, or `concat()` with a separator in place of the `@`;
- `string_agg(author_email, ' ')` over `path_changes`;
- `hex(author_raw)` and `decode(committer_raw)` on the raw person blobs;
- the same through the table function `commits_of`.

Each one is trivial to undo. The first fix shadowed only the tables with email columns.
Every other text column still leaked the same way, since its addresses were hidden only
in the answer:
- `reverse(text)` and `hex(text)` of `blob_contents` (file contents);
- `reverse(path)` on `changes`, `file_versions` and `head_files`;
- `reverse(name)` on `refs`, and `tags.name` and `tree_entries.name`;
- `submodules.url` and `remotes.url`;
- the parse tables (symbols, comments, syntax nodes), which copy names and text from
  the files.

A client of the server could also read files outside the views:
- `read_csv`, `read_parquet` and `glob`;
- a file path in `FROM`;
- the lake's own tables by a qualified name (`main.commits`, `lake.commits`);
- `SUMMARIZE` and `DESCRIBE`.

## Evidence (2026-12-01, origin/main 9b97f08)

- Every client path goes through `limited`, which calls `readOnly`: `Engine.Select`,
  `SelectEach` and `SelectArrow`. Stored functions use `SelectArrow`.
- Each form above was written as a case in `TestSelectReadOnly` on the test lake. Before
  the change, each one returned every author's address reversed, in hex, in upper case or
  joined. The hex of `example`, `6578616d706c65`, was in the answer.
- On the server the engine is set up by `LockDown` with external access off, so reading a
  file outside the data folder failed. The lake's own Parquet files and the qualified names
  were inside it.
- The routes that answer authors (ListAuthors, GetCommit, GetBlame and the others) already
  send a name with an empty email in public mode (Study 0007, "No email addresses in public
  mode"). They do not run client SQL and are unchanged.

## Fix chosen

ADR 0028:
1. Client SQL runs over a shadow of every view it reads:
   - each email column (of `commits`, `tags`, `path_changes` and `author_logins`) is the
     first 16 hex characters of the SHA-256 of a per-install salt and the trimmed,
     lower-case address;
   - every other column that can hold text goes through `masked` before the query sees
     it: file contents, paths, ref and tag names, urls, the parse tables, the raw blobs
     and the message text;
   - numbers, dates, booleans and ids (`*_oid`, `repo_id`) pass as they are, so a filter
     on them still reaches the Parquet files;
   - the masking is one macro, `hide_emails`, which runs the slow pattern only on text
     that holds an `@` with a domain after it.
2. On the server's locked engine, client SQL reads only the lake's views and a short list
   of table functions. `SUMMARIZE`, `DESCRIBE` and `current_query()` are refused, and so
   is a run view called as a function (`run_changes()`).

The hash keeps the questions people ask working: counting authors, grouping by author and
joining tables on the author.

Turned down:
- refusing every function that takes an email column, because the list is open-ended;
- dropping the email columns, because the joins are useful;
- an unsalted hash, because a known address could be looked up.

## Proof

```
GOFLAGS='-mod=readonly -tags=duckdb_arrow' go test ./src/query/... ./src/lake/ \
  ./src/source/... ./src/crawl/ ./src/syncer/ ./src/function/... ./cli/... ./entrypoint/...
```

- `TestSelectReadOnly`:
  - every leak form returns no `@`, no `example`, no `moc.` and no hex of an address;
  - `author_email` reads as 16 hex characters;
  - a self-join of `commits` on author and committer hash finds the 4 rows it should.
- `TestShadowLocked`:
  - the CLI's unlocked engine reads a CSV;
  - after `LockDown` the same query is refused;
  - six failing queries return errors that carry neither the salt nor `sha256`.
- `TestLoadSalt` checks that the salt file is made once, read back the same and kept in a
  private folder, and that a bad file is refused.
- `TestWorkbenchMatchGit` (src/source) checks that the server's RunQuery answer holds no
  `@` and holds a hash.
- `TestShadowEveryView` crawls and parses a repository with `leaky@secret-corp.io` in a
  file name, a branch name, a tag name, a submodule url, a comment and a string. `reverse`
  and `hex` of the contents, paths, names, comments, symbols, and of every column of
  every view, hold no `@`, no part of the address (forwards or reversed) and no hex of it.
- `TestRunViewsDenied` checks the same for a run event's text, and that `run_changes()`
  is refused on every gate.

## Cost (2026-12-01)

Measured on a lake of one mid-size repository (4,991 blobs with 56 MB of text, 1,616
commits, 24,986 changes, 22,176 file versions), on the locked engine, the median of 21
runs, three rounds alternating the two builds:

| Query | No shadow | Email shadow only | Every view |
|---|---|---|---|
| `changes WHERE path = '...'` | 2.3 ms | 4.7 ms | 5.8 ms |
| `count(*) FROM changes WHERE path LIKE 'docs/%'` | 2.1 ms | 4.1 ms | 4.7 ms |
| `commits WHERE commit_oid = '...'` | 3.7 ms | 8.6 ms | 9.5 ms |
| count of commits by author | 1.7 ms | 6.3 ms | 7.0 ms |
| `blob_contents WHERE text LIKE '%TODO%'` | 42.6 ms | 45.0 ms | 72.9 ms |
| commits joined to changes, by author | 4.9 ms | 9.0 ms | 12.2 ms |
| file versions under `src/`, by path | 1.9 ms | 4.6 ms | 6.0 ms |

- A path filter costs 0.6 to 1.4 ms more (15 to 30 percent). It filters the masked path,
  so it no longer reaches the Parquet files.
- A search through every file costs 60 percent more. Running the pattern on all text
  that held an `@` cost 160 percent more (112 ms); the check for a domain after the `@`
  skips most of it, since 1,875 of the 4,991 blobs hold an `@`.
- A filter on masked text sees `[email hidden]` in place of an address, so a filter that
  names an address, or a path that holds one, finds nothing.

## What is not built

- The hash differs between installs, so a join across two servers cannot use it. It
  goes through the author's GitHub login (`author_logins`).
