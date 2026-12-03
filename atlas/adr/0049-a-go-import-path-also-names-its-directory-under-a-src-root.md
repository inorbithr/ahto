---
kind: adr
number: 49
title: A Go import path also names its directory under a src root
status: accepted
date: 2026-12-03
public: true
summary: "Callers and references resolve import x to directory d when d is x, ends in /x, is src/x, or ends in /src/x. A bare suffix is not taken. This makes golang/go's own packages resolve."
---

## Context

`explain_symbol`, `impact` and the other caller and reference answers join a call's
`import_path` to the directory that declares the callee. The join took a directory as the
package imported when it was the import path, or ended in `/` and the path (`underDir`).
That fits a module: the module path prefixes the import path, and ahto strips it.

golang/go is laid out as GOROOT: the standard library lives under `src/`, so import
`"net/url"` is the directory `src/net/url`. No import resolved there, and
`explain_symbol url.ParseRequestURI` at `c58fec1c` listed no caller from another package
(study 0009, "Callers through a Go import under src/").

## Decision

- `importOf(x, d)` in `src/source/agenttools.go` is the one SQL test for "import path `x`
  names directory `d`": `underDir(x, d)`, or `d = 'src/' || x`, or `d` ends in
  `'/src/' || x`.
- It replaces `underDir` in the imports join, the callers' `import_path` and the
  references' `import_path`.
- A bare suffix is not taken. Import `"net/url"` must not name
  `src/cmd/internal/net/url`, which golang/go also has.

## Consequences

- golang/go at `c58fec1c`: `explain_symbol url.ParseRequestURI` lists 5 callers where it
  listed 0, and 75 rows where it listed 69. The call took 2.8 to 3.3 s against 2.5 to
  2.9 s before.
- A repository that keeps Go packages under some other folder that is not `src/` still does
  not resolve; nothing in the bench needs that.
- No parser or lake change: the rows were already there, only the join changed. No
  re-parse.
