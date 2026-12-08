---
kind: study
number: 59
title: A lone_maintainer row in the speed files, and what git needs to answer it
status: built
date: 2026-12-08
public: true
summary: "The site's hero chip 'Which files does only one person know?' still shows numbers typed on 2026-12-01 over seven repositories, because the speed script has no row for it. scripts/speed.sh now times ahto function call lone_maintainer on the golang/go lake against one git log and an awk count, and writes it as the lone_maintainer row. Checked by hand on two small repositories: the file lists are identical, except that ahto leaves out a generated file git cannot see."
---

Links: PRD 0008 (ahto's history answers are measured against plain git), RFC 0010 (speed numbers as json for the site, the bench rows), ADR 0037 (the speed scripts read the load average from one place; the script's conventions), Study 0058 (the explain_symbol row, the model for this one).

## The question

Two of the site's four hero chips read their time from the speed files (explain_symbol, shared_authors). The other two, "Which files does only one person know?" and "What changed most this year, and who changed it?", carry numbers typed on 2026-12-01. `hot_spots` already has a row (ahto `hot_files` against a git pipeline). `lone_maintainer` has none. What is the honest git equivalent, and does it give the same answer?

## What was found

Checked 2026-12-08 on main, by reading `src/source/builtins.go` and `src/query/workbench.go`.

- `lone_maintainer` (args `path`, `min_commits` default 3, `limit` default 50, at most 10000) lists files of the tree whose first-parent history has at least `min_commits` commits and exactly one author key (the email, else the name, after the `.mailmap`). It leaves out files whose role is `generated` or `vendor`, and orders by lines.
- git has no command for it. One log, `git log --first-parent --no-renames --format=@%ae --name-only <pin>`, gives each commit's author and files; awk counts commits and distinct authors per file; the tree's file list (`git ls-tree -r --name-only`) drops files that are gone.
- Not equal by construction: git cannot see a file's role (generated, vendor) and does not apply a `.mailmap` that is not on disk. The row's git command drops paths under `vendor/`, nothing else.

## What was decided

Add the row to `scripts/speed.sh` after `hot_spots`, with `limit=10000` so `rows` is the whole count rather than the top 50; the same limit does not change the work, the SQL filters before it cuts. The git side is a `gitrow` with its own count. The field is `lone_maintainer`, `null` under `ROWS=tools`, like `explain_symbol`. The site reads the row; the typed chip numbers go in a second pull request.

## What was built

The `lone_maintainer` block and its JSON field in `scripts/speed.sh`; a section in RFC 0010.

## Results

By hand with the built binary, a lake crawled from a local bare clone of each repository, fresh process each, `GIT_CONFIG_GLOBAL=/dev/null`, a loaded Mac, not the full speed script (which crawls golang/go):

| repository (commits) | min_commits | ahto rows | git rows | file lists |
| --- | --- | --- | --- | --- |
| golang/example (76) | 1 | 33 | 33 | identical |
| golang/example | 2 | 5 | 5 | |
| golang/example | 3 (the row's value) | 0 | 0 | |
| golang/website (3215) | 3 | 58 | 59 | git lists `package-lock.json`, which ahto leaves out as generated |

Time, golang/website, median of 3: git pipeline 0.06 s, ahto 0.11 s. On a repository this small ahto's start-up is most of its time; the speed files carry the golang/go numbers.

## Not proven

The golang/go times and counts: the full script crawls golang/go and was not run here. Whether ahto beats git on it is read from the next speed files, not assumed.
