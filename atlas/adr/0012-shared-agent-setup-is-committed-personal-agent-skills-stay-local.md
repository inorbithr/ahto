---
kind: adr
number: 12
title: The shared agent setup is committed, and personal agent skills stay local
status: accepted
date: 2026-11-27
public: false
summary: "AGENTS.md, CLAUDE.md, .mcp.json, .claude/settings.json and the ahto-mcp skill are committed, so an agent opened in the repository knows ahto; every other file in .claude, such as the deploy skills and settings.local.json, stays on each machine."
---

## Context

ADR 0007 put all of `.claude/` in `.gitignore`, because its skills described a deploy that
was about to change. RFC 0019 adds files that every agent in this repository should read:
how to reach the gateway, which tools to allow, and one skill on using ahto's MCP tools.
None of them describes the deploy.

## Decided

1. **Committed:** `AGENTS.md`, `CLAUDE.md` (`@AGENTS.md`), `.mcp.json`,
   `.claude/settings.json`, `.claude/skills/ahto-mcp/` and the link
   `.agents/skills/ahto-mcp`.
2. **Local:** every other path in `.claude/`, through `.claude/*` in `.gitignore` with
   exceptions for the two shared paths. The deploy skills and `settings.local.json` stay on
   each machine, as ADR 0007 decided.
3. **The committed settings allow only read-only tools.** A tool that changes state asks each
   time.
4. **The committed files follow ADR 0007's rules:** no session ids, home paths, private
   repositories or hosting details.

## Consequences

- A new shared skill needs its own exception line in `.gitignore`. A skill without one stays
  local.
- A person's own settings in `settings.local.json` or their user settings still win over the
  committed ones.

## History

- 2026-11-27: written and accepted. It replaces decision 5 of ADR 0007 for the shared files.
