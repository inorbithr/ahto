---
kind: study
number: 56
title: function_call given a tool name answered a bare not_found
status: built
date: 2026-12-07
public: true
summary: "In a history benchmark run an agent called function_call with name source_list_authors. That is an MCP tool, not a function, so the answer was `no function \"source_list_authors\"` and the agent spent a call recovering. When the name is a tool, the not_found now says so and points at function_list; any other name keeps the old text. The change is on the error path only."
---

Links: PRD 0001 (what ahto is for), RFC 0007 (functions over the lake), RFC 0031 (a history benchmark against plain git), study 0009 (MCP gaps and a Claude benchmark, 2026-12-07 run).

## The question

One ahto run of the 2026-12-07 history benchmark hit not_found on `function_call` with `name: "source_list_authors"` and recovered. Why did the agent try it, and can the answer teach it in one step?

## What was found

- `source_list_authors` is a tool listed beside `function_call`; the function service only knows built-ins and wasm functions, so it answered `no function "source_list_authors"` (src/function/service.go, `get`).
- Every surface calls a function through `Gateway.Call`, which sees both the rpc and the tool names; the function service does not know the tool names.
- No suggestion helper for function names exists (searched `nearest`, `closest`, `suggest`: only a line-number helper in src/debug), so none was added.

## What was decided

`Gateway.Call` rewrites the not_found of FunctionService.Call when the requested name is the tool name of a catalog rpc: `<name> is a tool, not a function: call it directly; function_list names the functions`. Other errors and unknown names pass unchanged. One place covers MCP, REST, JSON-RPC and the `ahto function call` CLI when it goes through the gateway.

## What was built

`toolHint` in src/protocol/catalog.go, and `TestFunctionCallToolNameHint` in src/protocol/mcpbuiltin_test.go (fails before, passes after; a name no tool has keeps `no function`). No hot path changes: the lookup runs only after a not_found.
