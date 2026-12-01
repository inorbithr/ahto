---
name: ahto-mcp
description: How to answer questions about git repositories with the ahto MCP server (tools named source_*, function_*, security_*). Use it when a question is about a repository's code, history, authors, symbols, hot or stale files, or security findings, and before writing SQL against the ahto lake.
---

# Using the ahto MCP server

ahto keeps git repositories in a lake (commits, files, blobs, symbols, authors) and answers
over MCP. The server is `ahto` in `.mcp.json`. If its tools are missing, the gateway is not
running: start it with `mise run dev:all`, or ask the person to.

## Order of calls

1. `source_list_repositories`: the repository ids. Every other tool takes `repo`.
2. Pick the narrowest tool for the question:

| Question | Tool |
|---|---|
| Commits by weekday and hour; one line per repository (commits, authors, first and last time, head) | `function_call` with `commit_heatmap`; `repo_summary` |
| A count, a ranking, anything across many commits or files | `source_get_schema` once, then `source_run_query` (DuckDB SQL, read only) |
| Where is X defined, who calls it, what changed it | `function_call` with `explain_symbol` (`function_list` names the others: `impact`, `symbol_history`, `similar_code`, `hot_files`, `stale_files`) |
| Find files or text | `source_find_files` (`text`, `exclude`), `source_search` |
| Read code | `source_get_file` with `start_line` and `end_line`; `source_get_file_summary` for the outline |
| History of a path | `source_list_history`, `source_get_commit`, `source_get_blame` |
| Security | `security_get_posture`, then `security_list_findings` and `security_get_advisory` |

3. A `commit` argument is optional: empty reads the default branch head. It takes a commit
   id, a branch, a tag or `HEAD`.

## Answers

- Every tool takes `max_bytes` (49152 when unset). An answer over it keeps what fits and
  says `_truncated`, with `next_skip`. Call again with `skip` set to it. A file read says
  `next_start_line` instead.
- The tool list may be brief, with one sentence per tool. `describe_tools` with `names`
  gives the full description and schema.
- `source_run_query` and `function_call` answer rows the same way: `columns` (the names)
  and `rows` (each a list of values). An integer beyond 2^53 is a string; a null is null.
  `function_call` gives the run id only; `function_get_run` gives the whole run.
- Time columns in the lake are author time, in Unix seconds.

## Do not

- Do not call the tools that change state (`source_add_repository`,
  `source_remove_repository`, `source_sync_repository`, `function_add`, `function_remove`,
  `settings_update_settings`) unless the person asked for that change. The gateway lists
  them only when its `protocol.mcp.writes` names them; ask the person to add it, or use
  the web app.
- Do not paste a whole file when lines will do. Ask for the lines you need.
