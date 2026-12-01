---
kind: adr
number: 34
title: source_get_file answers a manifest's dependency counts
status: accepted
date: 2026-12-01
public: false
summary: "When source_get_file reads a file the deps parser knows (go.mod, package.json, a lockfile and the rest), its answer also carries manifest: the ecosystem and how many direct and indirect packages it requires, from the same parser security_list_dependencies uses. A model reading a manifest no longer counts lines by hand."
---

## Context

On the History benchmark (RFC 0031, PRD 0008) ahto alone missed one question twice in 48
runs: how many modules solgo's `go.mod` requires. Both runs read the file with one
`source_get_file` call and counted the `require` lines themselves, and read 22 for 21
(study 0009). A hint in the MCP instructions to use `security_list_dependencies` instead
moved it to 4 of 5: the model still opens the file first, because the question names it.

## Decision

`GetFileResponse` gains `manifest` (`ecosystem`, `direct`, `indirect`). `GetFile` fills it
for a text file `deps.Kind` recognises, parsing the bytes it already read with `deps.Parse`.
A lockfile reads its sibling `package.json` at the same commit to tell direct packages from
indirect ones, as the dependency sync does. Any other file, a binary, or a manifest that
fails to parse leaves it empty. The MCP instructions say that the field exists.

## Consequences

- The count a model reports from a manifest is the parser's, the same one
  `security_list_dependencies` totals, so the two answers cannot disagree.
- Rerun of the missed question with the field: 5 of 5, one call each (study 0009).
- A manifest read costs one parse of a file already in memory, and for a lockfile one more
  small file read. Answers grow by a few dozen bytes.
- The bench's own `go.mod` reader (`mirror.requires`) stays separate from `deps` on purpose,
  so the grader does not check the parser against itself.
