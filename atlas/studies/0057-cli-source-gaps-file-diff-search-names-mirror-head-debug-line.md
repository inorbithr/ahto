---
kind: study
number: 57
title: CLI gaps found measuring fix commits - print a file and a diff, search, names, mirror HEAD, the DBG line
status: built
date: 2026-12-07
public: true
summary: "An outside tool that measured fix commits over a large Go repository found five gaps (issue 1122). A file, a commit and a search had no CLI command, though the MCP tools exist; a commit's diff had no API at all; the three names of a repository were not written down; a mirror's HEAD pointed at an unborn branch; every command printed a config debug line at the development default level. Built: ahto cat, show and search over the same service code as the MCP tools, a commit_diff function, a documented name mapping with an identity column in repo list, HEAD set at crawl, and the config line only when the log level was asked for."
---

Links: PRD 0001 (what ahto is for), RFC 0004 (the CLI), RFC 0007 (functions over the lake), study 0031 (gaps against plain git and the tool list).

## The question

Issue 1122 lists five gaps. For each: is it real, what already exists, and what is the smallest change that closes it?

## What was found (2026-12-07, on main at c78339c4)

1. File and diff print. `source_get_file` and `source_get_commit` exist (src/source/service.go, GetFile and GetCommit) but no CLI command called them. GetCommit gives files and line counts, never the diff text; no surface served a diff. A proto field would need the Python, Rust and TypeScript SDKs regenerated from the schema registry, so the diff is a built-in function instead, which every surface (MCP function_call, REST, gRPC, CLI) already reaches.
2. Diff search. Partly there: `introduced_by` finds the commits that added or removed an exact text (git log -S), `history`, `changes_since path` and the `path_changes` table find commits by path, and source_search finds commits by message. What was missing is a CLI command for source_search. A regular-expression pickaxe (git log -G) is not built; it is a follow-up.
3. Names. A repository has an id, a display name and an identity key; `source_list_repositories`, `repo list` and the repositories table all use the same display_name, and `--repo`, every `repo` argument and `commits_of` accept all three. `crawl` prints the identity key and `repo list` did not show it, so a name from one did not visibly match the other. Documented the mapping and added the identity column to `repo list`.
4. Mirror HEAD. `git init --bare` leaves HEAD at the unborn refs/heads/master and ahto keeps every ref under refs/ahto/, so `git rev-parse HEAD` in a mirror failed. Real.
5. DBG line. Real: the development default level is debug and the line "config loaded" was logged at debug on every command.

## What was decided

- cat, show and search call the source service in this process (GetFile, GetCommit, Search) and the commit_diff function, so the CLI shows what an agent gets. No second implementation.
- commit_diff reads `git diff-tree -p` on the mirror, one row, capped at max_bytes on a whole line.
- The mirror's HEAD is set detached to the baseline commit after a fetch, and also on an unchanged crawl so a mirror made earlier is repaired. A failure to set it never fails a crawl.
- The config line is logged only when the person chose the level (flag, AHTO_LOG_LEVEL, or a file that differs from the default).

## What was built

src/git (Patch, SetHead), src/crawl (pointHead), src/source (commit_diff), cli (cat, show, search, repo list IDENTITY column, the log line), docs/commands.md, docs/querying.md, docs/lake.md. Tests: TestMirrorHead, TestCatPrintsAFile, TestShowPrintsACommitAndItsDiff, TestSearchFindsCommitsAndCode, TestRepoListShowsTheIdentityKey, TestConfigLoadedLineOnlyWhenAsked.

## 2026-12-07 addendum: regular-expression pickaxe (issue #1122, point 2)

Asked: the last open part of point 2, commits that added or removed text matching a regex. Found: `IntroducedByQuery` (src/query/history.go) already reads every changed blob through one cat-file stream and counts the text in the old and new blob, so it is the only pickaxe; no second diff-search code exists (`commit_diff` prints a diff, `search` finds by message).

Decided: extend `introduced_by` with a `match` choice param, `exact` (default, unchanged path) or `regex`. Regex counts matches with Go RE2 (linear time, no backtracking) in place of bytes.Count, so the semantics are git log -S --pickaxe-regex: a commit counts when the match count in a file changes. DuckDB regexp_matches was not used, because the function reads blobs, not hunk text in the lake. Guards: pattern at most 1000 bytes, an empty-matching pattern is refused (every commit would count), an uncompilable one is `invalid_argument`, the call context (query timeout) is checked per blob and the existing limit stops the scan. Not built: git -G (changed-line matching).

Built: the `match` param, the tests (literal regex equals exact and git; invalid patterns refused), docs/querying.md and docs/commands.md. Bench and MCP smoke numbers are in the PR.
