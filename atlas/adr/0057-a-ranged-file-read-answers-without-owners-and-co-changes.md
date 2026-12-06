---
kind: adr
number: 57
title: A ranged file read answers without owners and co-changes
status: accepted
date: 2026-12-03
public: true
summary: "source_get_file with start_line or end_line answers the lines, the entry and the commit, and leaves owners and co_changes unset. A whole-file read keeps them. The ranged read skips the commit chain walk that finds them, so it is smaller and faster."
---

## Context

An agent reads code with `source_get_file` and `start_line` and `end_line`, many times per
question. Every such read answered the file's `owners` and `co_changes` too, which come from
walking the commits that touched the path. On golang/go, lines 20 to 40 of
`src/strings/builder.go` answered 3,992 bytes, of which `owners` was 1,396 and `co_changes`
493: almost half the answer, on every read, for facts a model reading lines does not ask for.
`explain_change`, `explain_symbol` and the whole-file read already answer owners for the
question that wants them.

The ranges of one file already share one cached answer (the cache key leaves out the lines),
so the walk ran once per file, but it ran on the first read of every file.

## Decision

- `query.Repo.FileTimed` takes `entryOnly`: it stops after the entry and the gate, before the
  chain, owners and co-changes.
- `GetFile` passes `entryOnly` when `start_line` or `end_line` is set. Its cached answer is
  kept under its own method, `GetFileEntry`, so a whole-file read never gets an answer without
  owners. A kept whole answer still serves a ranged read, with owners and co-changes cleared.
- The proto comments on `owners` and `co_changes` say they are unset on a read of a range.

## Consequences

`source_get_file` with `start_line` or `end_line` set answers no `owners` and no
`co_changes`; a whole-file read answers them as before. The manifest counts read the entry
only. The first ranged read of a file skips the commit walk.

## Amendment, 2026-12-05: a match reads like a range

Found: on the History bench question `lookup-tokio-04` (how many `pub fn` the type `Notify`
declares), ahto alone read `tokio/src/sync/notify.rs` whole with `source_get_file`: 1,413
lines, about 50 KB, 15,000 to 21,000 input tokens a run, where the files arms answered with
one `grep -n`. There was no way to read only the lines of a file that match.

Decided:

- `GetFileRequest` takes `match`, a regular expression (RE2, as Go's `regexp` reads it). The
  text holds only the lines that match it, between `start_line` and `end_line`, each as its
  line number, a colon and the line, as `grep -n` prints them. A line is matched without its
  line ending.
- `match` implies `content`, and a read with `match` answers like a ranged read: no `owners`,
  no `co_changes`, cached under `GetFileEntry`.
- The 2,000-line cap counts the lines given, not the lines read; `next_start_line` is the line
  after the last one given when a cap stopped the answer.
- A `match` that is not a regular expression is `InvalidArgument`.
- The core MCP description of `source_get_file` names `match`, and the instructions say to
  read with `start_line` and `end_line`, or `match`.
