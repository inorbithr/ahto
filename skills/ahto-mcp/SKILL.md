---
name: ahto-mcp
description: Answer questions about git repositories, and check a change before making it, with the ahto MCP server (tools named source_*, function_*, security_*). Use it before you read, explain or change code in a repository ahto knows, when asked who owns or calls something, what a change breaks or which tests to run, and instead of git log, git blame, grep -r or find.
---

# ahto: code and history over MCP

ahto keeps git repositories in a lake (commits, files, symbols, calls, authors) and answers
over MCP. If its tools are missing, the gateway is not running or not registered: run
`ahto serve`, then `ahto setup` once (it registers the server with the agents it finds), or
ask the person to.

## Hard rule

If the repository is in ahto, call the ahto tools first. Use the shell (`git log`,
`git blame`, `grep -r`, `find`) only after an ahto tool failed or cannot answer the question.
If you still used one of those, say so in your answer: it signals a missing tool or a
skipped skill.

## First call

`source_list_repositories` gives the repository ids. The `source_*` and `security_*` tools take `repo`; `explain_symbol`, `impact`, `relevant_tests`, `explain_change` and `hot_files` take `repository`. Every tool takes either name for the same value (both with different values is an error).

## ahto first, the shell last

When a repository is in ahto, ask ahto. Do not fall back to `git log`, `git blame`,
`git show --name-only`, `grep -r` or `find` when an ahto tool answers the question: those
read one checkout one file at a time, and ahto has already read every repository in the
lake. Keep the shell for building, testing, formatting and editing files.

| Instead of | Call |
|---|---|
| `git log -- path`, `git show --name-only` | `source_list_history` with `path`, then `source_get_commit` |
| `git blame` | `source_get_blame`, or `explain_change` with `path` for who changed it and when |
| `grep -r`, `rg` | `source_search` for text, `explain_symbol` for a name |
| `find`, `ls -R` | `source_find_files` |
| reading callers by hand | `explain_symbol` or `impact` with `name` |
| guessing which tests to run | `relevant_tests` |

## Before you change code

`explain_symbol`, `impact`, `relevant_tests` and `explain_change` are tools of their own in
the default list: call them directly with `repository`, `name`, `path`, `paths`, `diff` and
`limit` as top-level arguments. `function_call` with that name and `args` still works and
answers the same.

1. `explain_symbol` with `name` (`Type.Method`, `pkg.Func` or a name;
   `path` narrows it). One call answers the definition, doc, callers, callees, tests,
   commits and owners, one `section` column per kind. For example, before editing
   `Server.Close`:

   ```json
   {"repository": "<id>", "name": "Server.Close"}
   ```

2. `impact` (the blast radius) with one target: `diff` (the
   `git diff` text), `paths` (files), `name` (a symbol) or `path` (a file or
   a folder). It answers the symbols the change touches, their callers, the tests that reach
   them and the files that usually change with them. `not_found` rows name a target the
   commit does not have. After editing, with the diff:

   ```json
   {"name": "impact", "repository": "<id>", "args": {"diff": "<git diff output>"}}
   ```

3. `relevant_tests` with the same target: one row per test, nearest first,
   with the `command` that runs it (`go test ./pkg -run '^TestX$'`, `pytest path::test`, `cargo test --manifest-path crates/x/Cargo.toml --test api name` (a crate's top-level tests/ file), `cd web && npx jest a.test.ts`; empty when the repository does not show the JS runner). Run
   those. For `Server.Close`:

   ```json
   {"name": "relevant_tests", "repository": "<id>", "args": {"name": "Server.Close"}}
   ```

4. `explain_change` with the same target, to say why the code is as it is:
   `impact` plus the commits that changed these files (`history`) and who wrote them
   (`owner`). A name alone answers as `explain_symbol`.

## Who owns it

- `lone_maintainer`: files only one person ever changed, biggest first.
- `explain_change` with `path`: the `owner` rows of a file or folder.
- `shared_authors`: the people who committed to two or more repositories in the lake; with
  `repo`, only those who also committed to that one.

## Which tool, when

| Question | Tool |
|---|---|
| A count, a ranking, anything across many commits or files | `source_get_schema` once, then `source_run_query` (DuckDB SQL, read only) |
| What a change reaches, which tests to run, why code is as it is | `impact`, `relevant_tests`, `explain_change` |
| A ready-made answer | `function_list` names them: `symbol_history`, `similar_code`, `hot_files`, `stale_files`, `lone_maintainer`, `shared_authors`, `introduced_by`, `commit_diff` (a commit's unified diff), `exported_api`, `repo_summary`, `commit_heatmap` and more; then `function_call` |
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
