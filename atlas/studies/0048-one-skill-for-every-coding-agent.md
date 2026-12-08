---
kind: study
number: 48
title: One skill for every coding agent
status: done
date: 2026-12-02
public: false
summary: "The ahto-mcp skill now lives once in skills/, is embedded in the binary, is served over MCP with the SEP-2640 skills extension, and is installed with the server registration by a new `ahto setup` for Claude Code, Codex, Gemini CLI, Cursor and VS Code. get.sh and mise call the same command instead of their own Claude-only code."
---

## What was asked

The owner (2026-12-02) asked that coding agents use ahto better and with less setup: one
portable skill that tells any agent when to call which tool, a command that wires the agents
on a machine to the gateway, Cursor included, and a cleanup of what already existed, built on
`main` itself.

## What was found (2026-12-02)

- The skill lived in `.claude/skills/ahto-mcp/SKILL.md`, with `.agents/skills/ahto-mcp` a
  link to it (ADR 0012). It reached only an agent opened in this repository. `AGENTS.md`
  repeated most of its tool table, so the two could drift.
- Registration was Claude Code only, written twice: `setup_claude` in `scripts/get.sh` and
  the `mcp:add` task in `mise.toml`. Neither installed the skill.
- The MCP skills extension, SEP-2640 (`io.modelcontextprotocol/skills`, Final 2026-04-23),
  adds `skills/list` and `skills/get` and names each skill file as a `skill://` resource, so
  a client that does not know the extension can still `resources/read` it. go-sdk v1.9.0 has
  no extension support; it does let a server add a custom JSON-RPC method
  (`mcp.AddReceivingCustomMethod`). Native support was merged upstream on 2026-11-27 and is
  not released yet.
- Where each agent reads skills and MCP servers, checked against their docs and CLIs on
  2026-12-02:
  - Claude Code: `~/.claude/skills`; `claude mcp add --scope user --transport http --header`.
  - Codex: `~/.agents/skills`; no header flag on `codex mcp add`, so `[mcp_servers.<name>]`
    with `url` and `http_headers` in `~/.codex/config.toml`.
  - Gemini CLI: `~/.agents/skills`; `gemini mcp add --scope user --transport http --header`.
  - Cursor (cursor.com/docs/skills): `~/.cursor/skills`, and it also reads `~/.agents/skills`,
    but only `~/.cursor/skills` shows in its `/` menu and syncs to Cloud Agents. MCP servers
    in `~/.cursor/mcp.json` under `mcpServers`. It reads a project's `.agents/skills`, so the
    repository needs no `.cursor/skills`.
  - VS Code: `~/.agents/skills`; `code --add-mcp <json>`, user servers in
    `<config>/Code/User/mcp.json` under `servers`.
- `.gitignore` re-included `.claude/skills/ahto-mcp/` as a directory only; a link there was
  ignored.

## What was decided

- **One source.** The skill moves to `skills/ahto-mcp/` and is embedded in the binary
  (`skills.All`). `.claude/skills/ahto-mcp` and `.agents/skills/ahto-mcp` are links to it, so
  ADR 0012's repository setup keeps working. `AGENTS.md` points at the skill and keeps a
  five-line summary instead of a second table.
- **The skill travels with the server.** The gateway serves SEP-2640 with go-sdk's custom
  methods: `skills/list`, `skills/get` (by `uri`) and each file as a resource. Cache hints
  (`resultType`, `ttlMs`, `cacheScope`) go out only on protocol 2026-07-28 or later. An
  unknown skill or a cursor (there is one page) answers -32602. When go-sdk releases native
  support, the custom methods give way to it.
- **One setup command.** `ahto setup` finds each agent, registers the server with the
  `Ahto-Write` header and installs the skill where that agent reads it. It never prints the
  token, writes the files that hold it 0600, and leaves alone a server named `ahto` that is
  already there and a skill folder that is a link. `--dry-run` reads no token and writes
  nothing. `scripts/get.sh --setup` (all) and `--claude` (Claude Code only) and
  `mise run mcp:add` call it; their own Claude-only code is gone.
- **The skill body stays short** and task-ordered: first call, before you change code, which
  tool when, how answers are cut, what not to call.

## What was built

- `skills/` (embed and `All`), `src/protocol/mcpskills.go` (the extension), `cli/setup.go`
  (`ahto setup`), with tests for each.
- `scripts/get.sh`: `--setup`, and `--claude` now runs `ahto setup --agent claude`.
- `mise.toml` `mcp:add` runs `ahto setup` from the checkout.
- `.gitignore` tracks the `.claude/skills/ahto-mcp` link.
- Docs: `AGENTS.md`, `README.md`, `docs/gateway.md` (new "Set up coding agents" section and
  the skill rows), `docs/getting-started.md`, `docs/development.md`.

## Proof (2026-12-02)

- A scratch gateway with its own data directory on a free port:
  - protocol 2025-11-25 session: `initialize` names the extension with
    `{"directoryRead":false}`; `skills/list` names `skill://ahto-mcp/SKILL.md` with its
    digest; `resources/read` of that uri returns the Markdown.
  - protocol 2026-07-28 (stateless, `_meta` and `Mcp-Method`): `skills/list` and
    `skills/get` answer with `resultType` `complete`, `ttlMs` 3600000, `cacheScope` `public`;
    an unknown uri answers -32602.
- `ahto setup --dry-run` on this Mac: Claude Code already had `ahto` and was left alone;
  Codex and VS Code would be added; the skill would go to `~/.claude/skills` and
  `~/.agents/skills`. Gemini CLI and Cursor are not installed here.
- `scripts/get.sh --dry-run --setup` would run `ahto setup --mcp-url ...`; with `--claude`
  it adds `--agent claude`.
- Unit tests: every agent's command or file, Cursor keeping its other servers, 0600 modes,
  the skill files in all three roots, no token in the output, a second run changing nothing,
  a dry run reading no token, a linked skill left alone, unknown agents refused.

## Follow-ups

- Move to go-sdk's native skills extension when it is released.
- Zed, opencode, Amp and Goose read `.agents/skills` in a repository; `ahto setup` can add
  their MCP registration when someone asks for it.

## Install docs review (2026-12-02)

Asked: review the install description as a new user, and document how to register the gateway
with the write header by hand.

Found, checked against the code and `--help` of a binary built from `main` (66af442):
- `docs/gateway.md` and the refusal text in `src/protocol/invoke.go` give
  `claude mcp add --transport http --header "..." ahto <url>`. `claude mcp add` declares
  `--header <header...>`, so the name and URL after it are read as more headers and the
  command fails. The working form puts the name and URL first and `--header` last.
- Install steps were written three times (README, getting-started, development) and the
  prerequisites twice, each a little different. The by-hand path, where the token is kept, how
  to replace it, and that a project `.mcp.json` entry is overridden by a local-scope add were
  nowhere.
- `ahto setup` runs the agent's command with its stdout discarded, so it does not echo the
  token. `claude mcp add` run by hand prints it, and Claude Code stores it in `~/.claude.json`.
- A first `ahto serve` that mints the write token logs it in an info line on stderr
  (`cli/settings.go`). Not changed here.

Decided: `docs/getting-started.md` is the one install guide; the README keeps the one-liner
and links to it, and `docs/development.md` keeps only the `get.sh` reference. The by-hand
registration is a subsection of `docs/gateway.md` under "Set up coding agents", with the
working command, the token's storage, how to replace it (delete `write-token`, restart,
register again), and `/mcp` to reconnect.

Built: docs only. Left for follow-up: the refusal text in `src/protocol/invoke.go` still shows
the failing argument order; the token in the serve log line.


## Setup's last line names a URL no agent was given (2026-12-03)

Found: `ahto setup` ends with "ahto answers them while `ahto serve` runs at <url>", where
<url> is `--mcp-url` or the default `http://127.0.0.1:8080/mcp`. When every agent already
had a server named `ahto`, setup left those servers as they were and added none, but the line
still named the default URL. On a machine whose `ahto` server points at a gateway on another
port, the line named an address no agent uses (seen on `ahto setup --agent claude` with an
existing server; source `cli/setup.go`, the `setup` function, at main 6b0fdb35).

Decided: name the URL only when this run added a server at it. When it added none, say that
the gateway must run at the address the agents' own server names.

Built: `register` says whether it added the server; `setup` counts them. The second run in
`TestSetupRegistersEachAgentAndInstallsTheSkill` (every agent already has `ahto`) checks that
the output no longer names the default URL.


## Tools before the shell (2026-12-03)

Found: agents given the skill still reached for `git log`, `git blame` or `grep -r` when an
ahto tool answered the question. The skill already had a table of shell commands and their
tool replacements, but no single rule up front, and the one `function_call` example sat after
the list, detached from the step it belonged to (`skills/ahto-mcp/SKILL.md`, main cbfb8c66).

Decided: name the fallback. Use the shell only after an ahto tool failed or cannot answer,
and say so in the answer when it was used. A shell call then points at a missing tool or a
skipped skill instead of passing unseen.

Built: a `## Hard rule` section before `## First call`, and one JSON example per step in
`## Before you change code` (`explain_symbol`, `impact` after editing with the diff,
`relevant_tests`), inside the numbered list so it still renders as one list. The skill is
embedded from `skills/ahto-mcp` only; no other copy of its text exists, and no RFC or ADR
states these rules, so none changed.

## Update 2026-12-07: examples that run, work that is not crawled (issue 1143)

Found (checked 2026-12-07 on main and a live gateway): two examples used the `function_call`
shape (`args`) for `impact` and `relevant_tests`, which are direct tools; both answered
`invalid_argument` ("takes no argument args"). The skill also never said that ahto answers
from crawled commits only: after an edit `source_search` and `source_get_file` still return
the committed text, and an empty `commit` reads the default branch head, not the branch the
agent is on.

Decided: every example uses the direct tool shape and `function_call` is mentioned once,
without an example. For files changed in the session and commits not crawled, read the
checkout and pass `diff` to `impact` and `relevant_tests`; off the default branch pass
`commit` (`git rev-parse HEAD`), and on `not_found` read the checkout or ask the person to
crawl. `repository` everywhere. The hard rule is stated once. A tool answering `sign in
first`, and the commands `ahto serve` and `ahto setup`, go to the person by default. One
runner example is kept. Tasks stay out of the skill.

Built: the SKILL.md changes, the matching sentence in AGENTS.md, and
`TestSkillExamplesCall` (src/protocol): each JSON fence names its tool (`json impact`) and
the test sends every example as written, placeholders filled, to a test gateway; none may be
refused. Copies: the text lives only in `skills/ahto-mcp`; `.claude/skills` and
`.agents/skills` are links, the gateway and `ahto setup` embed that folder.
Not done: the bench pages saying whether the skill was loaded in the git + ahto arm; the
generated bench page (PR 1135) is not on main yet.
