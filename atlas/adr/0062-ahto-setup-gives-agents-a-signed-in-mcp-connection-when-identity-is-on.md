---
kind: adr
number: 62
title: ahto setup gives agents a signed-in MCP connection when identity is on
status: accepted
date: 2026-12-06
public: false
summary: "With identity on, every MCP call without a live session answers 'sign in first', and ahto setup only ever gave agents the Ahto-Write token, which an identity-on gateway ignores. ahto mcp-headers now signs in with the node's key (the existing sign-in, kept in one session file and reused) and prints the headers as JSON; ahto setup writes it as Claude Code's headersHelper, replaces an ahto entry that points at the gateway and lacks working auth, and says plainly that the other agents are not covered yet. The agent gets the network owner's rights."
---

## Context

Asked on 2026-12-06: make `ahto setup` give coding agents an MCP connection that works when
the gateway has identity on, as a pull request, with tests, docs and this record.

Found on 2026-12-06, in the code:

- A gateway whose config has `p2p.networks[].authority.member: true` turns identity on.
  `Service.Authorize` (`src/identity/authorize.go`) then refuses every call without a live
  session, `errNoSession` "sign in first" (`src/identity/sessions.go`), MCP `tools/call`
  from loopback included. The write token (ADR 0027) is ignored with identity on.
- A session reaches the gateway as the `ahto-session` header or `ahto_session` cookie
  (`src/protocol/principal.go`).
- `ahto setup` (`cli/setup.go`) added an MCP server `ahto` with only `Ahto-Write`, and left
  a server already named `ahto` as it was, so every agent it set up, or had set up, got
  "sign in first".
- The CLI already signs in with the node's key: `identity.SignIn` (gRPC) and
  `identity.SignInHTTP` in `src/identity/client.go`, used by `signInLocal` in `cli/agent.go`
  for `ahto agent` and `ahto task`.
- Claude Code's `headersHelper` field on an MCP server runs a command on each connection
  and reads a JSON object of headers from its stdout (read 2026-12-06 against Claude Code
  2.1.337: `claude mcp add-json` accepts it). It runs only in a workspace whose trust dialog
  was accepted once; otherwise Claude Code prints "headersHelper not run" and sends no
  headers. `claude mcp get` shows scope, URL and fixed headers but not a headersHelper.
- Codex (`http_headers`, `env_http_headers`, `bearer_token_env_var`), Cursor, VS Code, Gemini
  CLI and Grok Build take fixed headers or an environment variable; none runs a command. A
  fixed session would idle out or end (identity.md: 30 days idle for personal, one hour idle
  and 24 hours for enterprise).
- The case that raised it: the gateway in a container with host networking, the agent on
  the host. The node key and config are in the container, so the sign-in has to run there.

Existing pieces reused, none duplicated: `identity.SignIn` through `signInLocal` (now split
so `localSession` returns the secret and `signInLocal` wraps it), `gatewayConn`,
`resolveWriteToken`, `writePrivate`, the setup's agent table and `editJSON`. One duplicate
found and left alone: `ownerSession` in `cli/ui.go` (a one-time-code sign-in over HTTP, used
by `ahto node` and `ahto p2p guardian`) is a second route to the same session as `SignIn`
and `SignInHTTP`; `SignInHTTP` has no non-test caller. Folding them is a separate change.

## Decision

1. `ahto mcp-headers` prints the headers an MCP client needs, as JSON. With identity on it
   signs in with `localSession` (the one sign-in path) and prints `{"ahto-session": ...}`.
   It keeps the session in `mcp-session` beside the write token (0600, via `writePrivate`),
   keyed by the gateway address, and on each call asks the gateway `GetSession`; a session
   the gateway still holds is reused, any other answer signs in again. With identity off it
   prints `{"ahto-write": ...}` or `{}`. Errors name no secret. It runs where the node key
   and config are.
2. `ahto setup` decides whether identity is on (`--identity auto|on|off`; auto asks the
   gateway at `--mcp-url` for a sign-in challenge, which needs no key). With it on, Claude
   Code gets `claude mcp add-json` with `headersHelper`. The command is
   `<ahto path> mcp-headers --listen <host:port of --mcp-url>`, or with `--helper-prefix`
   (for example `docker exec ahto`) `<prefix> ahto mcp-headers`, which runs in the
   container with its own config. The other agents are skipped with a plain message.
3. An existing `ahto` entry in Claude Code is replaced, in its own scope, when its URL is
   `--mcp-url` and it lacks working auth: with identity on, any such entry (its
   headersHelper cannot be read back); with identity off, one without the current write
   token. An entry that points elsewhere, one in the shared project scope, and one whose
   address cannot be read are left as they are. The other agents' existing entries are
   still left as they are.

Why not the alternatives: a fixed session in a header (it ends); a long-lived token the
gateway does not have; signing in over HTTP in the helper (the gRPC path already handles
identity off, no genesis and no key, and is what `ahto agent` uses).

## Security trade-off

The node's key signs in as the network owner (`ahto ui` does the same), so the session the
helper prints carries the owner's rights, and so does every agent that runs it. The session
file is 0600 and the helper prints the secret only to the process that asked, but Claude Code
holds it in memory and sends it to the gateway, and any process that can run `docker exec`
in the container can mint it. `docker exec` access is therefore owner access.

A member-only agent credential is feasible as a follow-up, not built here. The gateway
already has invites and roles (`/v1/identity/invites`, `/roles/grant`), and `SignIn` signs
with any member's device key. The work: an agent identity (its own key, invited as a
member), a `--key` flag on `ahto mcp-headers`, and a check which MCP tools the member role
allows. That last point is untested.

## Built

`cli/mcpheaders.go` (the command), `cli/agent.go` (`localSession`), `cli/setup.go`,
`src/lake/lakedir/lakedir.go` (`DefaultMCPSession`), tests in `cli/mcpheaders_test.go` (a
gateway with identity on, over h2c: a call with no session answers "sign in first", the
helper's session makes `source_list_repositories` succeed, the session is reused, a
session the gateway does not know is replaced, an unreachable gateway shows no secret) and
`cli/setup_test.go` (config with identity on and off, update in place, entries left alone,
the probe). Docs: `docs/gateway.md`, `docs/identity.md`, `docs/commands.md`,
`ahto setup --help`.

Not done: Codex, Cursor, VS Code, Gemini CLI and Grok Build with identity on; updating
their existing entries; a member-only credential; a monitor (no route or API was added to
the gateway).

When `--identity auto` gets no answer from the gateway, an existing Claude Code entry is kept unchanged and one line says so; `--identity on|off` chooses explicitly, and a new entry falls back to the write token.
