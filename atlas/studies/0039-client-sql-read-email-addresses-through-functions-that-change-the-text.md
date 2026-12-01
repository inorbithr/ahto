---
kind: study
number: 39
title: Client SQL read email addresses through functions that change the text
status: accepted
date: 2026-12-01
public: false
summary: "Client SQL hid email addresses only in the answer, so reverse(), hex(), string_agg() or a raw blob carried them out in a form the check did not match, and a client could read files beside the lake. Fixed by a salted-hash shadow of the tables that hold addresses and a locked list of what client SQL may read (ADR 0028)."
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

Each one is trivial to undo. A client of the server could also read files outside the
views:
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
1. Client SQL runs over a shadow of `commits`, `tags`, `path_changes` and `author_logins`:
   - each email column is the first 16 hex characters of the SHA-256 of a per-install
     salt and the trimmed, lower-case address;
   - the raw blobs and the message text go through `masked` before the client sees them.
2. On the server's locked engine, client SQL reads only the lake's views and a short list
   of table functions. `SUMMARIZE`, `DESCRIBE` and `current_query()` are refused.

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

## What is not built

- The hash differs between installs, so a join across two servers cannot use it. It
  goes through the author's GitHub login (`author_logins`).
- File contents are not masked; on the public demo the source is public.
