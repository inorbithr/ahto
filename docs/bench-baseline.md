# The History bench baseline

What every arm of the History bench runs under: the model, the limits, each arm's tools and
system prompt, the question prompt and how a run's dollars are priced. Nothing here is typed
by hand. `bench history config` writes it from the settings the bench runs with (`-in RUNS`
adds the rates the runs' own costs imply, `-mcp URL` adds ahto's tool definitions), and the
nightly report carries the same data as `config` in `bench/latest.json`. A test holds the arm
sections below to the code, so they fail the build when the bench changes and this page does not.

To regenerate it, serve ahto, run the bench against a lake's runs file and paste the output:

```sh
bench history config -in runs.jsonl -mcp http://127.0.0.1:8080/mcp
```

The measured run behind the rates and tool list below is the 2026-12-07 run, 162 runs
(18 questions, 3 tries, 3 arms). The `claude` CLI's own default system prompt is the base of
every arm and is not stored here. Its text and version are not recorded in the runs, which is
a gap in what this page can prove.

The runs file itself is kept outside the repository, because its traces carry local paths. Its sha256 is `603b38c1b8db2d338f295f7bb06b851608cdeac67478b5e9e92a460f99d9f9a4`, and study 0009 records the per-arm numbers taken from it, so a copy can be checked against this page.

## Settings

- Model: `claude-sonnet-5-5`
- Tool rounds per run (`--max-turns`): 25
- Time per run: 600 s
- Dollar limit per run (`--max-budget-usd`): none
- Base system prompt: The claude CLI's default system prompt, which lists the arm's tools; the bench appends append_system_prompt to it. The text and the CLI's version are not recorded in the runs.
- Cost: total_cost_usd, as the claude CLI prices the tokens of every model call of the run.
  The 162 runs' own costs fit $4.0 per million input tokens (uncached and cache-write together), $10.0 per million output tokens and $0.10 per million cache-read tokens, to within $5e-06 a run.

Every arm gets the same prompt, word for word. The shared_people question reads:

```text
Repositories:
- golang/go, as of commit c58fec1c4493db6bff4e0196a9676bd5dadce2ca (committed 2026-11-30T11:40:41-08:00); a clone, if you have one, is the folder go; it has no .mailmap
- tokio-rs/tokio, as of commit d64421a1fcd56d17b6a6347935246fbd22052b74 (committed 2026-12-02T12:30:24Z); a clone, if you have one, is the folder tokio; it has no .mailmap
Count nothing newer than each commit. Tell people apart by author email, after a repository's own .mailmap where it has one.

How many people authored at least one non-merge commit in each of the repositories golang/go and tokio-rs/tokio? Count two author emails that differ only in letter case as the same person.
Give the number.

End your reply with one line and nothing after it:
ANSWER: {"count": "..."}
```

### files_git

- Claude Code tools (`--tools`): `Bash`, `Read`, `Grep`, `Glob`
- Allowed: `Bash`, `Read`, `Grep`, `Glob`
- Denied: `Bash(git fetch:*)`, `Bash(git pull:*)`, `Bash(git clone:*)`, `Bash(git checkout:*)`, `Bash(git switch:*)`, `Bash(git reset:*)`, `Bash(git commit:*)`, `Bash(git remote:*)`, `Bash(git worktree:*)`, `Bash(git stash:*)`, `Bash(git update-ref:*)`, `Bash(git replace:*)`
- Command sandbox: true
- Works in: a clean clone at the pin, one per repository
- Appended to the system prompt: nothing

### files_git_ahto

- Claude Code tools (`--tools`): `Bash`, `Read`, `Grep`, `Glob`
- Allowed: `Bash`, `Read`, `Grep`, `Glob`, `mcp__ahto`
- Denied: `Bash(git fetch:*)`, `Bash(git pull:*)`, `Bash(git clone:*)`, `Bash(git checkout:*)`, `Bash(git switch:*)`, `Bash(git reset:*)`, `Bash(git commit:*)`, `Bash(git remote:*)`, `Bash(git worktree:*)`, `Bash(git stash:*)`, `Bash(git update-ref:*)`, `Bash(git replace:*)`, `every ahto tool that writes (read-only is the tool's own annotation)`
- Command sandbox: true
- Works in: a clean clone at the pin, one per repository
- ahto's MCP view: `?tools=core`
- Appended to the system prompt:

```text
For history and code (who wrote or owns a file, which commits or files changed, counts and rankings, dependencies, past code, where a symbol is) call ahto first: one call answers what takes many git, grep or file reads. Use git or files only for what ahto does not answer.
```

### ahto_only

- Claude Code tools (`--tools`): none
- Allowed: `mcp__ahto`
- Denied: `every ahto tool that writes (read-only is the tool's own annotation)`
- Command sandbox: false
- Works in: one empty folder
- ahto's MCP view: `?tools=core`
- Appended to the system prompt: nothing

### ahto's tool definitions (the core view)

Instructions ahto's MCP gives the model on connecting: ahto answers questions about git repositories. A cut answer has "_truncated" with next_skip (or next_start_line for file lines): call again with skip (or start_line) set to it. A commit argument is optional and defaults to the head. describe_tools names the other tools.

- `describe_tools`: The full description and input schema of the tools named, as the full tool list gives them. With no names, the names of every tool the server answers, listed or not: each can be called by name.
- `explain_change`: What a diff or a set of paths changes: symbols, callers, tests and owners.
- `explain_symbol`: A symbol: its definition, callers, tests and history.
- `function_call`: Calls a built-in; args.limit caps ranked rows. explain_symbol, explain_change, impact, relevant_tests and hot_files are tools of their own. exported_api with args.container and args.path: a type's methods and fields. language_breakdown with args.path: files and lines under a directory. co_changes: files changed with a path. introduced_by: commits adding or removing a text.
- `hot_files`: The most changed files: over the last N non-merge commits, or since and until.
- `impact`: What a diff or a set of paths reaches: callers, dependents and tests.
- `relevant_tests`: The tests to run for a diff or a set of paths.
- `source_find_files`: Files whose path contains text, ignoring case; all for empty text.
- `source_get_blame`: The last commit per line of a file. authors_only: who last changed most lines.
- `source_get_commit`: One commit: author, message, parents and the files it changes.
- `source_get_file`: One file at a commit, with top authors. content=true adds its text; start_line and end_line read part; match (a regex): only matching lines, as grep -n.
- `source_get_file_summary`: Totals under a path at any depth: files, bytes, lines, folders, per language, the most-changed files.
- `source_list_authors`: Authors of non-merge commits that change a path, most first: who owns it.
- `source_list_history`: Commits that change a path, newest first, first-parent. Page with page_token.
- `source_list_repositories`: Lists repositories. Call it first: other tools take its repository ids.
- `source_run_query`: Read-only DuckDB SELECT or WITH, no recursion or schema names: counts, rankings, anything across many commits or files. Tables: commits(commit_oid, parent_count, author_name, author_email, author_ts, committer_ts, message); repositories(repo_id, display_name host/path); changes(commit_oid, status A/D/M/T, path, old_oid, new_oid) against the first parent; path_changes: changes plus author_name, author_email, author_ts, subject, line_count, language, is_test; commit_parents(commit_oid, idx, parent_oid); commits_of(repo id or name, 'head' or a commit id, branch or tag) is git log <rev>: the commits columns plus repo_id; commits_of(NULL, 'head') is every repository's, so group on repo_id or INTERSECT. Paths start at the repository root. Times are Unix seconds: --since and --until compare committer_ts, --no-merges is parent_count < 2. Most changed files: hot_files. author_email is a hash: group on it, show author_name.
- `source_search`: Finds files, symbols, commits, people and code lines holding all words of text.

## Fix tasks in the local sandbox

`ahto bench run -local-sandbox <sandbox host socket>` runs the files_git_ahto arm of the fix family in a sandbox of this machine (a Linux host with KVM and `ahto sandbox host`), with no peer identity and no ahto MCP: the guest holds the base tree only, and the patch is graded outside. Each record has `phases` (fetch, boot, copy_in, agent, patch_out, grade, in seconds). See RFC 0031.
