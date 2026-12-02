---
name: ahto-mcp
description: Answer questions about git repositories, and check a change before making it, with the ahto MCP server (tools named source_*, function_*, security_*). Use it before you read, explain or change code in a repository ahto knows, when asked who owns or calls something, what a change breaks or which tests to run, and instead of git log, git blame or a broad grep.
---

# ahto: code and history over MCP

ahto keeps git repositories in a lake (commits, files, symbols, calls, authors) and answers
over MCP. If its tools are missing, the gateway is not running or not registered: run
`ahto serve`, then `ahto setup` once (it registers the server with the agents it finds), or
ask the person to.

## First call

`source_list_repositories` gives the repository ids. Every other tool takes `repo`.

## Before you change code

1. `function_call` `explain_symbol` with `args.name` (`Type.Method`, `pkg.Func` or a name;
   `args.path` narrows it). One call answers the definition, doc, callers, callees, tests,
   commits and owners, one `section` column per kind.
2. `function_call` `impact` with `args.diff` (the `git diff` text) or `args.paths`: the
   symbols the change touches, their callers, the tests that reach them, and the files that
   usually change with them. Run those tests.
3. `function_call` `co_changes` with `args.path` when one file is the change.

Prefer these over `git log`, `git blame` and `grep`: one call replaces a dozen reads, and
it sees every repository in the lake, not only the checkout.

## Which tool, when

| Question | Tool |
|---|---|
| A count, a ranking, anything across many commits or files | `source_get_schema` once, then `source_run_query` (DuckDB SQL, read only) |
| A ready-made answer | `function_list` names them: `symbol_history`, `similar_code`, `hot_files`, `stale_files`, `lone_maintainer`, `introduced_by`, `exported_api`, `repo_summary`, `commit_heatmap` and more; then `function_call` |
| Find files or text | `source_find_files`, `source_search` |
| Read code | `source_get_file_summary` for the outline, then `source_get_file` with `start_line` and `end_line` |
| History of a path | `source_list_history`, `source_get_commit`, `source_get_blame` |
| Security | `security_get_posture`, then `security_list_findings` and `security_get_advisory` |

A `commit` argument is optional: empty reads the default branch head. It takes a commit id,
a branch, a tag or `HEAD`. `function_call` args are strings; a ranking takes `args.limit`.

## Answers

- Every tool takes `max_bytes` (49152 when unset). A longer answer keeps what fits and says
  `_truncated` with `next_skip`: call again with `skip` set to it. A file read says
  `next_start_line` instead.
- The tool list may be brief: `describe_tools` with `names` gives a tool's full schema.
- `source_run_query` and `function_call` answer `columns` and `rows`. An integer beyond 2^53
  is a string. Time columns are author time in Unix seconds.
- `function_call` gives a run id with the rows; `function_get_run` gives the whole run.

## Do not

- Do not call the tools that change state (`source_add_repository`,
  `source_remove_repository`, `source_sync_repository`, `function_add`, `function_remove`,
  `settings_update_settings`) unless the person asked for that change.
- Do not read a whole file when lines will do, and do not guess a symbol's callers or tests
  when `explain_symbol` can list them.
- Say which tool answered and at which commit, so the person can check it.
