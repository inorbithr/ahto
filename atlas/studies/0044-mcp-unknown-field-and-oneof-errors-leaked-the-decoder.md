---
kind: study
number: 44
title: MCP unknown-field and oneof errors leaked the decoder
status: done
date: 2026-12-02
public: false
summary: "An unknown field, a oneof conflict or an argument to a tool with no arguments answered with protojson's text behind a transcode prefix. They now answer like a bad enum value: the field is named, the accepted fields are listed, and a oneof says which fields exclude each other. One builder family in src/protocol/transcode now serves all three and the enum case."
---

## What was asked

Issue 298: `task_update_task {titel}`, `function_add {path}` and a call with `limit` on a tool
that takes none answered `transcode: <message>: proto: (line 1:N): unknown field "..."`.
`function_add {folder, fetch:false}` answered `... oneof ahto.function.v1.AddRequest.source is
already set`. A bad enum value already had a clean answer.

## What was found (2026-12-02)

- `fixFields` in `src/protocol/transcode/enum.go` skipped a key the message did not have, so
  protojson rejected it later with its own text. It never looked at oneofs.
- `FromJSON` and `Bind` wrapped every decoding error in `transcode: ...`, so even the enum
  message carried a `transcode:` prefix.
- The enum refusal was built twice (`bind.go` for query values, `enum.go` for JSON) and the
  REST query path had a third wording for an unknown field.

## What was decided

One error type, `requestError`, written for the caller. Its builders are `enumError`,
`unknownField` and `oneofConflict`; `FromJSON` and `Bind` pass it on without a prefix
(`wrap`). `fixFields` now refuses an unknown key, and a set of two or more fields of one real
oneof (null counts as unset). Well-known types (Struct, Timestamp, Any) are skipped, because
their JSON has a shape of its own.

## What was built

Tests in `src/protocol/transcode/transcode_test.go`: `TestUnknownField`, `TestOneofConflict`,
`TestNoArguments`. Each failed before the change and asserts the field is named, the accepted
fields are listed, and there is no `proto:` or `transcode:` in the answer.
