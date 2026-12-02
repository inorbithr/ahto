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

## Review follow-up (2026-12-02)

An independent review found that `fixFields` did not look inside a message-valued map, so
`{"questions":{"a":{"bogus":1}}}` on `ahto.decide.v1.DecideRequest` still answered with
protojson's text, and that an error named only the leaf field. Now `fixFields` carries the path
from the request and recurses into nested messages, list items and map values, and an error
names the field by it: `task.titel`, `groups[0].hits[1].bogus`, `questions["a"].bogus`. Enum
errors and oneof conflicts use the same path; keys are shown as the caller wrote them (camelCase
too). Keys are read in sorted order, so the first bad key in sorted order is the one named, and
a key echoed in an answer is cut to 64 bytes at a rune boundary with "...".

Tests: `TestFieldPaths` (nested message, camelCase, repeated message, map value, oneof in a
list, enum in a nested message and in a list item, each with its exact path) and
`TestKeyOrderAndLength`. With `enum.go` and `bind.go` put back to origin/main, these and the
three first tests all failed, with the decoder text in the answer; restored, they pass.

Second review (2026-12-02): an enum value was echoed whole (a 5000-character value gave a
5145-character error); `enumError` now cuts it like a key, which covers the query-string path
too (`TestLongEnumValue`). A map-value error (`field args: key "a": want a string, number or
boolean`) had the decoder prefix because it was a plain error; it is a `requestError` now
(`TestMapOfStrings`). `TestOpenShapes` pins what is not refused: any key inside a Struct or an
Any. `TestFieldPaths` gained a recursive type (`google.api.HttpRule.additionalBindings`), with
the path through every level. A map of strings still reads as before: a number or boolean
becomes its text, an object is refused naming the field and key.

Third review (2026-12-02): the query path had no test for the enum cut, and its errors still
got `transcode: field "states":` in front of a `requestError` while the unknown-field error had
none. `fieldErr` in `bind.go` now keeps a `requestError` as it is, with the field name added
and no prefix, and wraps any other error as before (`TestQueryErrors`; with the raw value
echoed it fails at 5141 characters). `TestOpenShapes` now asserts that every open shape is
accepted. Folded: `shorten` into `words.Clip` (the echoed text is cut at 64 bytes at a rune
boundary and ends in "..."), the two name loops into `fieldNames`, the two key-sorting loops
into `sortedKeys`. Other truncation helpers, not touched: `cut` in `src/protocol/calllog.go`,
`shorten` in `src/bench/history`, `truncate` in the dependency watcher.

Fourth review (2026-12-02): the call log's own `cut` in `src/protocol/calllog.go` was `words.Clip`
without the "..."; it is now `words.Cut`, which `words.Clip` is built on, so one function cuts
at a rune boundary (`TestCut`). Left for later: `shorten` in `src/bench/history/check.go` and
`truncate` in `src/git/objects.go`.
