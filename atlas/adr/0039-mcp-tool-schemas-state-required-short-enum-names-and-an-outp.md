---
kind: adr
number: 39
title: MCP tool schemas state required, short enum names and an outputSchema in the full view
status: accepted
date: 2026-12-02
public: false
summary: "tools/list now carries required for every field the .proto file marks REQUIRED, the short enum names the server accepts, a first-sentence description on required and enum arguments of the brief list, and an outputSchema with structuredContent for the unary task and function tools in the full list only. The brief list stays text only, because structuredContent would send each answer twice."
---

## Context

Issue 299: a model reading tools/list saw only 8 of the tools with `required`, an enum
that listed only full names (`TASK_STATE_DOING`) while the server also takes `doing`, and
no outputSchema. The full schema already had descriptions from the proto comments; the
brief list, the default, kept type-only arguments. Under the MCP specification a tool with
an outputSchema must also send structuredContent, which puts the answer in the result
twice.

## Decision

1. Mark every request field that must be set with `(google.api.field_behavior) = REQUIRED`
   in the .proto file; `transcode.Schema` already turns that into `required`.
2. An input enum lists its full names and its lower-case short names (the shared prefix
   cut, the form `enumValue` already accepts).
3. The brief list gives the first sentence of the description (the same text
   describe_tools returns) only for required and enum arguments, and the short names of an
   enum.
4. The unary, not line-paged task and function tools list an outputSchema in the full
   list only, written by `transcode.OutputSchema`: no `required`, open objects, 64-bit
   integers as number or string. Their full-list answers also send structuredContent when
   the answer is a JSON object. The brief list has no outputSchema and sends text only.

## Consequences

Validating clients get what they need from the full list. The brief default keeps its
answer size, so the perf work on answer content is not undone, but a client on the brief
list gets no outputSchema; that is a follow-up. The full list grows (numbers in RFC 0042).

Built 2026-12-02 (issue 377): the outputSchema now covers every tool in the full list, streaming ones included, and the function row shape matches the MCP answer. The brief default still sends none.

Built 2026-12-03 (issue 387): the brief default still sends none, by design; `?tools=schema` is the opt-in brief list with outputSchemas and structuredContent (RFC 0042).
