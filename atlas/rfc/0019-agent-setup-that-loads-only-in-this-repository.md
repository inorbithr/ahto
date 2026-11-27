---
kind: rfc
number: 19
title: Agent setup that loads only in this repository
status: accepted
date: 2026-11-27
public: false
summary: "An agent opened in the ahto repository finds the gateway, a skill and the rules from committed files (AGENTS.md, CLAUDE.md, .mcp.json, .claude/settings.json, one skill), and the MCP server itself says which tool when and offers three prompts, so any client starts the same way; a command that writes the same files into any repository, and a plugin, come later."
---

## Asked (2026-11-27)

An agent opened in the ahto repository should know what ahto is and how to use its MCP tools
from the first message. It must not need the person's global agent setup changed, and it must
not break anything they already have. The setup should be the one that engineers like best,
and it should cover the other coding agents as well as Claude Code.

## Found (sources fetched 2026-11-27)

### What each agent reads from a repository

| Agent | Instructions | Skills | MCP config in the repository |
|---|---|---|---|
| Claude Code | `CLAUDE.md` (imports with `@file`) | `.claude/skills` | `.mcp.json` |
| Codex | `AGENTS.md` | `.agents/skills` | `.codex/config.toml` (trusted projects only) |
| Cursor | `AGENTS.md` | `.agents/skills`, `.claude/skills` | `.cursor/mcp.json` |
| VS Code Copilot | `AGENTS.md` | `.agents/skills`, `.claude/skills` | `.vscode/mcp.json` (`servers`), and `.mcp.json` |
| Copilot cloud agent | `AGENTS.md` | | none (set in the repository's settings) |
| Gemini CLI | `GEMINI.md`, `AGENTS.md` when configured | `.agents/skills` | `.gemini/settings.json` (`httpUrl`) |
| Windsurf | `AGENTS.md` | | `.devin/mcp_config.json` |
| Zed | `AGENTS.md`, unless a `.rules` or `.cursorrules` file comes first | `.agents/skills` | `.zed/settings.json` (trusted projects only) |
| Grok CLI | `AGENTS.md` | `.claude/skills` | `.mcp.json` |
| Mistral Vibe | `AGENTS.md` | | `.vibe/config.toml` (trusted projects only) |
| opencode | `AGENTS.md` | `.agents/skills`, `.claude/skills` | `opencode.json` (`type: remote`) |
| Cline | `AGENTS.md` | `.claude/skills` | none |
| Roo Code | `AGENTS.md` | | `.roo/mcp.json` (`streamable-http`) |
| Amp | `AGENTS.md` | `.agents/skills`, `.claude/skills` | `.amp/settings.json` (trusted projects only) |
| Goose | `AGENTS.md` | `.agents/skills`, `.claude/skills` | none |
| Junie | `AGENTS.md` | | `.junie/mcp/mcp.json` (trusted projects only) |

- `AGENTS.md` is read by nearly every agent. Claude Code reads `CLAUDE.md` only, and a
  `CLAUDE.md` of one line, `@AGENTS.md`, gives it the same text.
- `.agents/skills` and `.claude/skills` between them reach every agent that reads skills.
  The skill format (`SKILL.md` with `name` and `description`) is the same in both.
- MCP config has no shared file. `.mcp.json` reaches Claude Code, VS Code Copilot and Grok.
- The MCP server's own `instructions` are passed to the model by Claude Code, Gemini CLI and
  opencode. MCP prompts become slash commands in Claude Code, Gemini CLI, opencode and Zed.
  Both reach any client, whichever file it reads.
- Claude Code asks once before it trusts a folder's `.mcp.json` and `.claude/settings.json`.
  `enabledMcpjsonServers` in the committed settings turns the server on once the folder is
  trusted, and `permissions.allow` with `mcp__ahto__<tool>` lets a tool run with no prompt.
  The person's own `settings.local.json` and user settings still win.

Sources: the Claude Code docs on memory, skills, MCP and settings (docs.claude.com);
agents.md; agentskills.io; modelcontextprotocol.io; and the docs of Codex, Cursor, VS Code,
GitHub Copilot, Gemini CLI, Windsurf, Zed, Grok CLI, Mistral Vibe, opencode, Cline, Roo Code,
Amp, Goose and Junie.

### What engineers prefer

Posts and threads on committed agent setup agree on these points:

- Commit `.claude/` (settings, skills) when one repository needs it: it is reviewed with the
  code, it works on clone, and it changes nothing outside the folder.
- Use a plugin once the same setup is shared by three or more repositories. A plugin needs a
  trust step and an install on every machine.
- Keep personal settings out of git, in `settings.local.json`.

### What ahto already had

- `mise run mcp:add` ran `claude mcp add` with local scope, which registers ahto for this one
  folder. A committed `.mcp.json` does the same for everyone, so the task is folded into it.
- `.gitignore` held all of `.claude/`, because its skills describe today's deploy (ADR 0007).
- `AGENTS.md` held only the shared engineering rules, nothing about ahto's own tools.
- The MCP server's `instructions` said how answers are cut, not which tool to call when.

## Decided

1. **One text for every agent.** The ahto part goes in `AGENTS.md`; `CLAUDE.md` is
   `@AGENTS.md`. No `.cursorrules` or `.rules` file, because Zed reads those instead of
   `AGENTS.md`.
2. **One MCP file, `.mcp.json`,** pointing at `${AHTO_MCP_URL:-http://127.0.0.1:8080/mcp}`.
   The other agents' MCP files are not added by hand; the command in the next chunk generates
   them from it.
3. **`.claude/settings.json` allows only the 50 read-only tools.** The 11 tools that change
   state still ask.
4. **One skill, `ahto-mcp`,** in `.claude/skills`, with a link from `.agents/skills`, so both
   paths reach the same file.
5. **The gateway carries the same guidance,** so a client that reads none of these files
   still gets it: the `instructions` say which tool when, and three prompts start common
   tasks (`ahto_start`, `ahto_explain`, `ahto_review`).
6. **`mcp:add` registers ahto for every folder** (`--scope user`). In this repository
   `.mcp.json` does it.
7. **`.gitignore` keeps the deploy skills local** (ADR 0012, which replaces decision 5 of
   ADR 0007 for the shared files).

## Built (2026-11-27)

- `AGENTS.md`: a section "ahto in this repository": what ahto is, how to start and check the
  gateway, which tool when, cut answers, test against the running gateway, which files are
  shared.
- `CLAUDE.md`, `.mcp.json`, `.claude/settings.json`, `.claude/skills/ahto-mcp/SKILL.md`, and
  the link `.agents/skills/ahto-mcp`.
- `.gitignore`: `.claude/*` with exceptions for `settings.json` and `skills/ahto-mcp/`.
- `src/protocol/mcpsize.go`: the instructions say which tool when and name the prompts.
- `src/protocol/mcpprompts.go`: the three prompts; each answers one user message, the
  orientation and then the task with its arguments. A missing required argument is refused.
- `src/protocol/mcpprompts_test.go`: prompts/list, prompts/get for each prompt, the refusal,
  and the instructions.
- `mise.toml`, `docs/gateway.md`, `docs/getting-started.md`: `mcp:add` with user scope, and
  the new section "Agents in this repository".

## Next chunks

1. **`ahto agent-setup` writes the same files into any repository** that ahto indexes:
   `AGENTS.md` (a section between markers, so the person's text stays), `.mcp.json`, the skill,
   and on request the MCP files of Cursor, VS Code, Gemini, Codex, opencode, Windsurf, Roo,
   Amp and Junie, generated from one table. `--dry-run` prints them. It never overwrites a
   file it did not write.
2. **A plugin and marketplace** for people who use ahto across many repositories: the same
   skill, the MCP server and the prompts, installed once.
3. **MCP `instructions` in `server/discover`** when the 2026-07-28 spec is supported by the
   Go SDK.

## Not done

- No hooks. Nothing runs on the person's machine on its own.
- No outputSchema on tools; `docs/gateway.md` records why.
