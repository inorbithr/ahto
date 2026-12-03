---
kind: adr
number: 48
title: A blob is generated only when every path that holds it is
status: accepted
date: 2026-12-03
public: true
summary: "The parser skips a blob as generated only when every path that holds it is generated. A blob skipped as generated is parsed again once a path that is not generated holds it."
---

## Context

`ahto parse` skips blobs that go-enry marks generated (`skipped_generated`, RFC 0004), unless
`lake.parse.skip_generated` is false. Being generated belongs to a path, not to a blob, and the
same blob can sit at several paths. The candidate query took a blob as generated when any of its
paths was.

golang/go vendors golang.org/x/net under `src/vendor`. go-enry's vendor rule marks
`src/vendor/golang.org/x/net/internal/httpcommon/request.go` generated, and the same blob is
`src/net/http/internal/httpcommon/request.go`, the package's own code. That blob was never
parsed, so its symbols, calls and imports were missing, and `explain_symbol
url.ParseRequestURI` lost a caller (study 0009, "A vendored copy hid a file from the parser").
On 2026-12-03, 174 of the local lake's 14,376 `skipped_generated` Go blobs were in this case.

## Decision

- A blob is generated only when every path that holds it is generated (`bool_and` over its
  paths in `candidatesQuery`, `src/parse/run.go`).
- A blob whose `parse_status` says `skipped_generated` and that a path that is not generated
  now holds is stale. The next `ahto parse` parses it and supersedes the old row, without
  `--rebuild`.

## Consequences

- One `ahto parse` after upgrading parses those blobs once. A blob held only at generated paths
  is still skipped.
- A rows' path is chosen by the query that reads it, so the vendored path answers with the same
  symbols as the package's own path. Queries that should leave vendored code out filter on
  `file_versions.is_vendor`, as before.
