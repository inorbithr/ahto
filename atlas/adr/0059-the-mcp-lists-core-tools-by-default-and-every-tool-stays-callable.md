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
