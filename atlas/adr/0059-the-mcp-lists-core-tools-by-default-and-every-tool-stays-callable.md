---
kind: adr
number: 59
title: The MCP lists core tools by default, and every tool stays callable
status: accepted
date: 2026-12-03
public: true
summary: "A bare /mcp listed 114 tools, 60 KB of tools/list and 4.6 KB of instructions, which every session reads before its first call. It now lists the 9 core tools and describe_tools, about 6 KB. ?tools=all, or protocol.mcp.default_tools: all, lists every tool as before, and every tool the allow and deny settings keep is callable by name from any list."
---

## Context

A bare `/mcp` (and stdio) listed every tool the gateway serves, briefly. On a local gateway
built from main `67635030` with every backend loaded, that was 114 tools: 60,411 bytes of
`tools/list` JSON and 4,646 bytes of instructions, read by every session before its first
call. `?tools=full` is 113 tools and 256,463 bytes.

Published guidance says a model chooses tools worse as the list grows: Anthropic's tool
search guide loads tools on demand rather than all up front, GitHub reported better
Copilot results and lower latency after cutting its default tool set from 40 to 13, and VS
Code caps a chat session at 128 tools. An agent answering questions about code and history
calls a small set of ahto's tools (RFC 0042 measured it for `?tools=core`, PR 471).

`?tools=core` already listed those 9 tools in 5,687 bytes with 232 bytes of instructions,
but only when asked for, and a session called only the tools its list had: a tool outside
the view answered "unknown tool", so a small list also cut what the session could reach.

## Decision

- `protocol.mcp.default_tools` picks what a bare `/mcp` and stdio list: `core` (the
  default, also when unset) or `all` (every tool, as before). Any other value is refused
  when the settings load.
- The core list is the 9 core tools (`coreTools`: `source_list_repositories`,
  `source_run_query`, `source_list_history`, `source_list_authors`, `source_get_blame`,
  `source_get_file`, `source_find_files`, `source_search`, `function_call`) and
  `describe_tools`. Its instructions are the short core ones, plus a line saying that
  `describe_tools` names the other tools.
- `describe_tools` with `names` gives those tools in full; with no names it answers the
  names of every tool the gateway serves, listed or not.
- Every tool that `protocol.mcp.allow` and `deny` keep is callable by name from every list
  (`hiddenCall`, a receiving middleware on each view's server). A tool `deny` drops stays
  unknown everywhere, so the call path is no wider than the full list.
- `?tools=all` lists every tool briefly, `?tools=full` in full and `?tools=brief` briefly;
  `?tools=core` names the core list explicitly. Groups and `schema` combine as before.
- The core list keeps the resources (the schema and file resources), which follow the
  `source` group, not the core filter.

## Consequences

- A session that connects to a bare `/mcp` reads about 6 KB of tools and instructions
  instead of about 65 KB, about 90% less.
- A client that relied on finding every tool in the default list (a model that reads the
  list to pick a rare tool such as `security_get_posture` or `task_list_tasks`) now has to
  call `describe_tools`, or connect with `?tools=all`. Calls by name keep working.
- A gateway operator who wants the old default sets `default_tools: all`.
- On the History bench (one seed, 11 tasks, study 0009), the core list passed 11 of 11 as
  every tool did, at $0.22 against $0.48 and 168 K input tokens against 522 K.
  `default_tools: all` undoes the default without a release.

## Amendment, 2026-12-03: the core list names the four built-ins

Found: a bare `/mcp` listed 10 tools; `explain_symbol`, `explain_change`, `impact` and
`relevant_tests` were reachable only through `function_call`, so a model that reads the list
never learned they exist, and `source_get_file_summary` and `source_get_commit` were missing
too. A second fault: `FunctionService.Call` is a POST without `NO_SIDE_EFFECTS`, so
`ReadOnly` treated it as a write, and on a loopback gateway with a write token and no
`Ahto-Write` header (the usual agent setup) `function_call` of a built-in failed the write
gate (`allowWrite`) although a built-in only reads the lake.

Decided:

- The core list is 15 tools and `describe_tools`: the earlier 9 (`coreTools`), plus
  `source_get_file_summary`, `source_get_commit`, and `explain_symbol`, `explain_change`,
  `impact`, `relevant_tests` as tools of their own (`src/protocol/mcpbuiltin.go`). Each is
  read-only (`readOnlyHint` true, `destructiveHint` false), takes `repository`, `commit`,
  `name`, `path`, `paths`, `diff`, `section` and `limit` at the top level, and forwards to
  `FunctionService.Call` with its name. It reuses the view, `toolEntry` and `hiddenCall`
  machinery; it is a view onto the built-in in `src/source/agenttools.go`, not a second
  definition. They are in the `function` group, with `function_call`.
- One per-call answer to "does this call change nothing": `protocol.ChangesNothing(rpc,
  req, builtin)` is `ReadOnly(rpc)` or a `FunctionService.Call` of a built-in (the hook is
  `function.Server.IsBuiltin`, set on `Options.Builtin` and on `identity.Service.Builtin`).
  `Invoke` and `identity.Service.Authorize` use it, both for a public visitor with no
  session and for a member, so a public gateway serves `explain_symbol` and a member role
  no longer sees it as a write. A Call of a wasm function stays a write in all three places,
  because its name is not a built-in (built-in names are reserved, so `function add` cannot
  take one). `ReadOnly(rpc)` itself is unchanged, so `function_call` keeps its listed hints.
- Cost: on the real catalog the core list grows from 10 tools and 5,988 B to 16 tools and
  8,497 B (+2,509 B), still about 4% of the 57-65 KB full list. The core notes budget in
  `TestMCPCoreList` moves from 2,100 to 2,300 B for the two short notes added; instructions
  plus notes are 2,223 B. The prompts, instructions, AGENTS.md and the skill name the direct
  tools, not `function_call`, for these four.

Tests: `TestMCPDirectBuiltins` (listed with read-only hints; explain_symbol and
function_call of a built-in pass with a write token set and no header; a wasm function Call
is refused), `TestAuthorize` (public and member: built-in Call allowed, wasm Call refused),
`TestMCPDirectBuiltinsNeedHook`, `TestCoreNotes`, `TestMCPCoreList`.

## Amendment, 2026-12-04: function_call is listed read-only

Found (issue #735, from the #732 smoke): `function_call` was listed `readOnlyHint` false and
`destructiveHint` true, so a client that respects the hints asked before every call although
the built-ins it reaches only read. The wasm functions it can also reach cannot write: the
module has no file system, network or real clock (`src/function/run.go`), and its host
imports are `read_blob`, a read-only `query` (`FunctionSQL`) and `log`.

Decided: every function `function_call` reaches only reads, so `tool()` lists it with
`readOnlyHint` true and `destructiveHint` false (`callHints`, `src/protocol/mcp.go`). Only the
listed hint changes. `ReadOnly(rpc)` and `ChangesNothing` are unchanged, so a wasm Call still
needs a write grant; a config override still wins. Any future function kind that can write
must drop this rule. Test: `TestMCPDirectBuiltins` checks the `tools/list` hints.

## Amendment, 2026-12-04: repo and repository are one argument (issue #853)

Found (local dogfood, ahto v0.1.8): the four direct built-ins took `repository` and refused
`repo` ("takes no argument"), while every `source_*` and `security_*` tool took `repo` and
refused `repository` ("unknown field"). The `ahto-mcp` skill said "Every other tool takes
`repo`", so an agent that followed it failed its first `explain_symbol` call.

Decided: every tool that reads one repository takes both names for the same value. The
advertised schema keeps one canonical name per tool, so no caller breaks; the other name is an
alias. One receiving middleware, `aliasRepo` (`src/protocol/mcpviews.go`), reads the tool's
advertised name from its schema (`repoArg`, also used by `scopeRepo`) and rewrites the alias
to it before the call is logged, scoped or decoded. Both names with different values is a
tool error that says so; equal values pass. A tool that advertises both names is left alone.
This is one place for the generated tools and the direct built-ins, not a check per tool or in
the transcoder, so REST, gRPC and the other surfaces are unchanged. The skill text now names
both. Tests: `TestAliasRepo`, `TestMCPDirectBuiltins` (each built-in with `repo`, and the
differing pair).

## Amendment, 2026-12-04: the alias costs nothing on a call that has none (issue #860)

Found (`mise run bench:mcp`, a shared build host, interleaved samples against main b5275967): after
the alias, `aliasRepo` decoded the arguments of every call to a tool that takes a repository,
and warm calls ran 3 to 5% slower with 9 more allocations, at the edge of noise.

Decided: `renameArg` returns the arguments untouched, with no decode, unless they hold the
alias key as `"repository"` or `"repo"` text or a backslash (a JSON-escaped spelling, which
decodes to the same key). Every other call, the common case, pays one byte scan. A caller that
writes the alias still gets the rewrite, the equal-values rule and the differing-values error.
Other per-call decodes found and left alone: `withDefaultArg` (`scopeRepo`, only on a scoped
view), the argument decode in `mcpbuiltin.go` and the size fit in `mcpsize.go`; each reads
different fields for a different job, and folding them into one decode is a larger change.
Tests: `TestAliasRepo` (arguments pass byte for byte with no alias; an escaped alias is still
read). Numbers are in the PR.

## Amendment, 2026-12-05: one decode of the arguments per call (issue #866)

Asked: a `tools/call` decoded its JSON arguments in several steps (#860 left them in place):
`withDefaultArg` (`scopeRepo`, scoped views only), the decode in `mcpbuiltin.go` (direct
built-ins), `sizeOptions` (`mcpsize.go`), and `renameArg` when the alias is written.

Found (reading the code at a65dbf54, 2026-12-05): a plain call to a source_* tool decoded once
(`sizeOptions`). A call on a scoped view decoded twice and encoded the arguments once
before the size step. A direct built-in decoded in `callArgs`, encoded the function_call
arguments, then `sizeOptions` decoded that output again. A call that wrote the alias on a
scoped view could decode three times. The two other `json.Unmarshal` sites on arguments are
not call paths: `describe_tools` (`mcpbrief.go`, decodes a names list into a struct) and the
agent's tool box (`src/agent/mcp.go`, decodes for the client side); they were left alone.

Decided: `argSet` (`src/protocol/mcpargs.go`) holds the arguments of one call and decodes them
at most once. `aliasRepo` (only when the alias key can be present, as in #860), `scopeRepo`,
the direct built-in's `forward` and the size options of `call` all read and edit that one
map. It travels on the request context and is used only when it holds the very bytes of
`Params.Arguments` (same slice), so a step that replaced the arguments gets a fresh set rather
than a stale one. The bytes are encoded again only when a step changed an argument, once, when
the next step or the handler needs them. `callArgs` returns the set it built, so the call after
a direct built-in reads `max_bytes` and `skip` from it with no decode.

Built: the tests `TestArgSetSharedAcrossSteps`, `TestArgSetKinds`,
`TestDirectCallArgsFeedSizeOptions`; the existing `TestAliasRepo`, `TestScopeRepo`,
`TestMCPDirectBuiltins` and `TestSizeOptions` pass unchanged in what they assert. Bench (BenchmarkMCPCall warm, default view, 6 alternating pairs of 3 runs on a shared
48-core host at load 16 to 32): median ns/op explain_symbol 1.96 ms vs 1.97 ms, impact 1.98 ms
vs 2.14 ms, get_file 1.12 ms vs 1.17 ms (main vs branch); allocs per op +2 to +3. The default
view decodes once on both sides, so no measurable change in time is the expected result.

The scoped and direct built-in paths got their own cases (#894): `scoped_get_file`,
`scoped_alias_get_file` and `direct_explain_symbol`. 4 alternating pairs of 3 runs, load 12 to
21, median main vs branch: scoped_get_file 974 us vs 1059 us, allocs 2357 vs 2351 (-6);
scoped_alias_get_file 981 us vs 1014 us, allocs 2369 vs 2355 (-14); direct_explain_symbol
1.71 ms vs 1.79 ms, allocs 6003 vs 6002 (-1). There is no measurable change in time: a call is
about 1 ms and a decode of a small object is microseconds. The alloc counts are the evidence.

One behaviour change: arguments that are only whitespace (spaces, tabs, newlines) are now
empty, like a missing or null value, because `object()` trims with `bytes.TrimSpace`. The
scope default (`withDefaultArg`) fills them in; before, it left them alone, as they did not
decode. `TestArgSetKinds` pins this.
