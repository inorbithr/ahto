## Summary
The MCP now decodes the arguments of a call once. One `argSet` is decoded lazily and carried through alias, scope, direct built-in and size steps. It is encoded again only when a step changed an argument.

## Why
A call decoded the same JSON object up to three times: the repo alias or scope step, the direct built-in step that rewrites arguments for function_call, and `sizeOptions` for max_bytes and skip. Fixes #866. Closes #894.

## What changed
- New `src/protocol/mcpargs.go`: `argSet` (decode once, set, encode once), reused through the context only when it holds the same bytes as the request.
- `aliasRepo`, `scopeRepo`, `renameArg`, `withDefaultArg`, `sizeOptions`, `call` and the direct built-in `forward`/`callArgs` take the `argSet`. `callArgs` hands its built map to the inner call, so that call does not decode again.
- `BenchmarkMCPCall` gets three cases (#894): `scoped_get_file` (`/mcp?repo=` without repo), `scoped_alias_get_file` (scoped, with the `repository` alias) and `direct_explain_symbol` (a direct built-in). `TestMCPCallPayload` checks them too.
- ADR 0059 amended (2026-12-05) with what was found, decided and built.

## Results
Behaviour is unchanged. Allocations per op: +2 to +3 (the set and the context value). Default view decodes once on both sides, so level is expected.

## Proof
BenchmarkMCPCall warm, default view, main vs branch alternating, 6 finished pairs of 3 runs each, shared 48-core host at load 16 to 32. Median:

| tool | main ns/op | branch ns/op | main allocs | branch allocs |
|---|---|---|---|---|
| explain_symbol | 1959324 | 1969232 | 6002 | 6004 |
| impact | 1980904 | 2135036 | 6679 | 6682 |
| get_file | 1120644 | 1168837 | 2339 | 2341 |

Differences are inside the noise of that load (an earlier run at load 97 to 123 was discarded as invalid).

MCP smoke on a real crawl (a git repo crawled into a private lake, served on a loopback port, JSON-RPC over HTTP), all answered correctly: source_get_schema, source_run_query (also with max_bytes), source_search (with `repo` and the `repository` alias), source_find_files, explain_symbol, impact, explain_change, relevant_tests (each with its advertised repo key and with the other alias), argument errors (unknown arg, missing name), and a scoped `/mcp?repo=<id>` session with no repo argument, with the alias, and with max_bytes. `go vet`, `go test -tags=duckdb_arrow ./src/protocol`, `go test ./src/source -run MCP` and golangci-lint on src/protocol passed on the build host before the rebase.

Scoped and direct cases (#894), same method: the new bench file copied into main, main and branch alternating, 4 finished pairs of 3 runs, warm arm. Host load at each pair start: 13.8, 15.8, 12.1, 17.4, 16.8, 18.9, 13.5, 21.2 (main, branch per pair). Median:

| case | main ns/op | branch ns/op | main allocs | branch allocs |
|---|---|---|---|---|
| explain_symbol (function_call) | 1854480 | 1691950 | 6001 | 6004 |
| get_file | 978658 | 928084 | 2340 | 2342 |
| scoped_get_file | 974310 | 1059158 | 2357 | 2351 |
| scoped_alias_get_file | 981080 | 1014146 | 2369 | 2355 |
| direct_explain_symbol | 1710280 | 1790287 | 6003 | 6002 |

Allocations fall by 6 and 14 on the scoped paths. Time is level within the noise of a shared host: one call is about 1 ms and a decode of a small object is microseconds, so it cannot show here.

## Not proven live
A time gain from the saved decode is not visible at this call size; only the allocation counts show it.

## Follow-ups
None. (#894, the bench cases, is done here.)

## Notes
Duplicates looked at: `describe_tools` (mcpbrief.go) decodes a names list into a struct and `src/agent/mcp.go` is the agent client side; neither is a call path, left as they are. No other duplicate JSON-argument helper found.

Monitors: none needed, because this changes no behaviour and adds no service; CI and the bench cover it.
