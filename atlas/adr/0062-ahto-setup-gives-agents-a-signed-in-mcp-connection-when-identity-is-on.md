---
kind: adr
number: 62
title: ahto setup gives agents a signed-in MCP connection when identity is on
status: accepted
date: 2026-12-06
public: false
summary: "With identity on, every MCP call without a live session answers 'sign in first', and ahto setup only ever gave agents the Ahto-Write token, which an identity-on gateway ignores. ahto mcp-headers now signs in with the node's key (the existing sign-in, kept in one session file and reused) and prints the headers as JSON; ahto setup writes it as Claude Code's headersHelper, replaces an ahto entry that points at the gateway and lacks working auth, and says plainly that the other agents are not covered yet. The agent gets the network owner's rights."
---

Diagram: art-ef36ca76cb6a6d045a75 (artifacts/diagrams/ahto-setup-when-the-gateway-redirects.json), what setup says when the gateway redirects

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

When `--identity auto` gets no answer from the gateway, an existing Claude Code entry is kept unchanged and one line says so; `--identity on|off` chooses explicitly, and a new entry falls back to the write token. A gateway that redirects (http behind a front that serves https) counts as no answer, and the line says "the gateway redirected; use its https URL", or "use the address it answers on" when the address is https already: the probe follows no redirect, because a sign-in must not travel to another address (issue #1826).

## 2026-12-06: member credential and the other five agents (issues #1004, #1005)

Asked: a member-only credential for coding agents when identity is on (#1004), and a
signed-in MCP for Codex, Cursor, VS Code, Gemini and Grok (#1005).

Found: only Claude Code can run a command for headers. The other five read headers from
static config, so a session (which ends) cannot go there. All five start stdio MCP servers.
`ahto serve --stdio` exists but starts its own gateway. A member passes the read calls
(`protocol.ChangesNothing`) and is refused invites (`adminOnly`). `SignIn` takes any
device key, and `AcceptInvite` takes a device key that signs the possession text.
Duplicate noted: `ownerSession` in `cli/ui.go` repeats `localSession` (`cli/agent.go`); folded on the same day, see the status log below.

Decided:
- One session path. `liveSession` takes a sign function: `localSession` (node key, owner)
  or `memberSession` (agent key). The cache, the refresh and the output are shared.
- The agent credential is a separate ed25519 key (`agent-key`) made on first use. The node
  key signs in as owner, invites a member (one minute), the new key joins with
  `identity.JoinWithKey`. A key that exists but is refused is never re-admitted, since that
  would undo an owner removing it; the error says to delete the file.
- Other agents get `ahto mcp-proxy`, a stdio server that posts each message to `/mcp` with
  `mcp-headers` output, retries once with fresh headers on 401 or 403, and keeps the
  gateway's `Mcp-Session-Id`. A header-less static entry was rejected: sessions end.
- `ahto setup --agent-role member|owner`, default member. It adds `--member` to the Claude
  helper and the proxy. The refresh path is shared: a plain HTTP entry at the gateway is
  replaced, a proxy entry kept, an entry elsewhere left alone.

Built: `cli/mcpheaders.go` (`--member`, `memberSession`, `admitAgentKey`),
`cli/mcpproxy.go`, `cli/setup.go` (`registerProxy`, `writeProxy`, `splitTOMLTable`,
`proxyEntry`), `src/identity/client.go` (`JoinWithKey`), `lakedir.DefaultAgentKey` and
`DefaultMemberSession`. Docs: gateway, identity, commands, `ahto setup --help`.

Proof: tests in `cli/mcpheaders_test.go` (a member's session reads over MCP, is refused
`CreateInvite`, the key is made once and kept, an unknown key is refused and kept, identity
off makes nothing), `cli/mcpproxy_test.go` (JSON and event-stream answers, a notification,
session id, retry, error reply) and `cli/setup_test.go` (all five agents, replace and keep).

Not proven live: Codex, Cursor, VS Code, Gemini and Grok loading the entry and calling a
tool. The Gemini, Grok and Cursor config shapes follow their documented files and were not
run here (those CLIs are not installed on this Mac). Not done: removing a member credential
from the CLI, and a monitor.

### Status log, 2026-12-06: gate HOLD on PR 1024, fixed on the same branch

Asked: the gate held the PR for one overclaim, a race, proxy edge cases, a silent flag
and four duplicates.

Found and decided:
- `ahto setup` does not make `agent-key`. The first `ahto mcp-headers --member` or
  `ahto mcp-proxy --member` call does. The comment on `lakedir.DefaultAgentKey` and the PR
  body said otherwise; both are fixed.
- First-run race: Claude Code can start several helpers at once. Two first calls could both
  invite and join, and the loser removed the key file the winner had admitted. `memberSession`
  now holds a lock (`lake.LockFile` on `agent-key.lock`) across the load, make and admit of
  the key, so the second call finds the admitted key. The lock covers the key's whole first
  run because a key that exists but is not yet admitted is refused. A test runs four first
  calls at once.
- Proxy: a line that is not JSON gets a JSON-RPC -32700 error with id null. A line over
  64 MiB gets -32600 with id null and the proxy reads on, where it used to stop.
- Limits that stay, by design: the proxy sends requests one at a time (it reads the answer
  to one line before the next), and it does not relay the server-initiated GET stream, so
  server-to-client requests and notifications outside a POST answer do not reach the agent.
  The five agents' tools need neither.
- `--agent-role` with identity off prints one line saying it is ignored (the agents use the
  write token).
- Duplicates folded: `ownerSession` (HTTP) and `localSession` (gRPC) now share `ownerSignIn`
  in `cli/agent.go` (loopback check, node key, identity-off mapping), and the HTTP side uses
  `identity.SignInHTTP` instead of its own one-time-code round trip. `jsonAgent` is the one
  table of JSON agent paths and keys, used by `has`, `register` and the proxy writer. The
  codex TOML edits share `splitTOMLTable` and `setTOMLServer`; `dropTOMLTable`, the hand
  scan in `proxyEntry` and `tomlQuoted` are gone.
- Left as it is at the time: `mintCode` (`cli/ui.go`) repeated the challenge and proof steps
  of `identity.SignInHTTP`; folded on 2026-12-06 (see the next entry).

Proof: `cli/mcpheaders_test.go` (concurrent first calls), `cli/mcpproxy_test.go` (bad
lines), `cli/setup_test.go` (`TestSplitTOMLTable`), plus the existing suites.

### Status log, 2026-12-06: folds from the review (#1031) and the live check (#1005)

Asked: fold `mintCode` into the shared sign-in, share the sign-in status switch between the
owner and member paths, make `ahto mcp-proxy` answer a line that is JSON but not an object,
and check live that setup gives the five agents a working signed-in connection.

Built (answers unchanged):
- `identity.ChallengeProofHTTP` is the challenge-and-proof half of `identity.SignInHTTP`;
  `SignInHTTP` and `mintCode` both call it, and `SignIn` (gRPC) shares the network and peer
  checks with it (`proveChallenge`).
- `signInOutcome` (`cli/agent.go`) is the one reading of a sign-in answer: session on OK,
  identity off on FAILED_PRECONDITION or UNIMPLEMENTED, the error on UNAVAILABLE, refused for
  the rest. `ownerSignIn` and `memberSession` both use it.
- `mcp-proxy` answers `5`, `[]`, `"x"`, `null`, `true` and an array holding a non-object
  (`[1,2]`) with -32600, id null, without calling the gateway, and reads on. A JSON-RPC
  batch (a non-empty array of objects) is forwarded as before, since the gateway's go-sdk
  accepts batches. An object is told by its first byte; only arrays get a second parse.
  `mintCode` keeps the "is `ahto serve` running?" hint through `serveHint`, shared with
  `callProto` and `ownerSession`. Tests: `TestMCPProxyNonObjectLines`,
  `TestMCPProxyForwardsBatch`, `TestSignInOutcome`, the refused-connection check in `TestUICode`; `TestMCPHeadersMemberCredential` and `mintCode` tests still pass.

Live check (scratch gateway, identity on: members network, authority member, one node; HOME,
config and data folders in a scratch folder; run on 2026-12-06 with this branch's binary).
Setup ran with `--identity on` against the scratch home:

| Agent | CLI on this Mac | Entry written | Proxy handshake (initialize, tools/list) |
|---|---|---|---|
| Claude Code | yes | `headersHelper` with `mcp-headers --member` | not driven here (Claude Code helper path, covered by #1003) |
| Codex | yes (`codex mcp list` showed `ahto` enabled, command `ahto`, args `mcp-proxy --url ... --member`) | `~/.codex/config.toml` | ok, 17 tools |
| VS Code | yes (`code`, entry written through `code --add-mcp`, file `Code/User/mcp.json`, type stdio) | `mcp-proxy ... --member` | ok, 17 tools |
| Cursor | no (folder `~/.cursor` made in the scratch home) | `~/.cursor/mcp.json` | ok, 17 tools |
| Gemini CLI | no (a stub on PATH) | `~/.gemini/settings.json` | ok, 17 tools |
| Grok Build | no (a stub on PATH) | `~/.grok/config.toml` | ok, 17 tools |

The proxy was started as each entry says. Each time it reached the gateway signed in as a
member: the agent key made on the first call, tools listed, and a call of
`identity_create_invite` answered `permission_denied` ("no grant of yours allows this call"),
not `unauthenticated`, so the session is a member's, not the owner's and not none. Without the
agent credential the same call answers "sign in first".

Not proven live: the agents themselves loading the entry and calling a tool (that needs each
agent's own sign-in and a model); Cursor, Gemini and Grok were not installed, so only their
written files and the proxy command from them were checked. Note: the entries carry no
`--config`, so the proxy finds the gateway's settings the way any `ahto` command does (default
settings or `AHTO_SETTINGS_FILE`); a gateway started with `--config <file>` needs the same
file for the helper and the proxy.


## Amendment 2026-12-07: the helper follows --mcp-url, the entry scope is user, loopback has no exemption

Asked: three bugs found against a gateway in a container started with `--listen 127.0.0.1:8088`
(#1128, #1129, #1130).

Found and decided:

- #1128. `chooseAuth` built the helper with `--listen` only when there was no `--helper-prefix`,
  so a prefixed helper fell back to the container's `protocol.listen` (8080). The host and port
  of `--mcp-url` are now parsed once, before the prefix branch, and both helpers carry them. The
  proxy already carried `--url`, so it needed no change.
- #1129. Setup has always written Claude Code's entry at user scope: the table in docs/mcp.md
  says `--scope user`, the skill goes in the user folder, the tap is in the user config, and
  `refresh` replaces an entry in whichever of local or user scope it is found. Only the
  container example in docs/mcp.md said local scope. Code kept, docs fixed: one gateway per
  machine is the model. Nothing existing breaks, since no scope changed. The page and
  `ahto setup --help` now say that `--agent-role owner` at user scope puts the owner's rights in
  every project, and that a folder-only entry is added by hand at local scope.
- #1130. `Service.Authorize` (src/identity/authorize.go) lets a loopback caller skip only the
  authority lease check. A session is still required for every call when the node holds a log
  (`authority.member: true`), and `Service.on()` is just `log != nil`. The code is right and
  docs/identity.md was wrong; its "When it applies" now has two conditions and says loopback
  callers need a session too. docs/gateway.md already said so.

Built: `cli/setup.go` (the helper's address from `--mcp-url`, with the scheme's default port when the URL has none; `refresh` replaces an `ahto mcp-headers` helper whose `--listen` is missing or differs, and leaves a helper ahto did not write alone; help text), tests
`TestSetupHelperPrefixKeepsTheMCPURLPort`, `TestSetupHelperAddressFromTheURL`,
`TestSetupRepairsAHelperWithTheWrongAddress` and `TestSetupClaudeEntryScope`, and the docs pages
mcp.md, identity.md and debugger.md (which said a loopback gateway has no sign-in; it now says a
session is needed when the node holds the authority log). Nothing was left unfixed.

## One check walks the whole path (2026-12-07, #1147)

Asked: every problem found on 2026-12-07 (#1128, #1129, #1130, #1143, #1118) was on the path a new
user's agent takes, and no check walked that path; features were tested, the path was not.

Decided: one check, `scripts/deploy-check.sh agent-path` (`mise run agent:path`), against a
gateway started from the image in a container with sign-in on (a one-node members network,
`authority.member: true`) and the port given as a flag. Its five steps are `ahto setup
--helper-prefix` with assertions on the entry (scope, url, and that the helper as written prints
a session); `initialize`, `tools/list` and `source_list_repositories` with that helper's header;
every JSON example of the SKILL.md that setup installed (so the skill of the image under test,
not of the tree); a container restart and step 2 again within 60 s; `ahto task` and `ahto p2p
status` inside the container with no flags. The MCP calls are Go tests in `src/testmcp`
(`TestAgentPathSession`, `TestAgentPathSkills`), which reuse `CallSkillExamples`, the code
`TestSkillExamplesCall` (#1143) now calls too, so the skill's examples have one extractor and one
fence convention (```` ```json <tool> ````). The container steps extend `scripts/deploy-check.sh`
beside `helm-kind`; no second harness. Every step runs and the last line names the failures; when
step 1's helper does not work, steps 2 to 4 use the helper with the port by hand, so one defect
is not reported four times.

Wired in: the release workflow's `image` job runs it on the image before it is pushed (nothing is
pushed when it fails), and `agent-path.yml` runs it on an image built from the tree every night,
by hand, and when the script, `src/testmcp`, the skill or `cli/setup.go` change. The release
rehearsal does not reach the `image` job, so it does not run it; the nightly does. It is not in
`ci/checks.json`: that file's entries run on every pull request in the CI image, which has no
Docker, so (like `helm-kind`) it has its own workflow.

Proof: against the image of 89a3d358 it fails at the steps named in the pull request, and on the
tree with #1137, #1142 and #1144 it passes (both runs are in the pull request).

## Amendment 2026-12-07: one URL-to-dial-address helper (#1146)

Asked: three places turned an MCP URL into the address to dial, each with its own parsing,
and `mcp-proxy` dropped the default port that setup adds (#1146).

Found: `chooseAuth` parsed `--mcp-url` for the helper address, `probeIdentity` parsed it again
for the sign-in probe, and `mcpURLHost` in `cli/mcpproxy.go` returned `u.Host` as it was, so
`--url http://127.0.0.1/mcp` asked the headers helper for `127.0.0.1` with no port. The default
`--mcp-url` in setup and `loopbackURL` each re-applied the default listen address next to
`gatewayTarget`.

Decided and built: `urlDialAddr` in `cli/ui.go` (host, then the port or the scheme default,
`net.JoinHostPort`, IPv6 kept in brackets, an error for a URL with no host or one that does
not parse). `listenTarget` in the same file is the listen-address half (default when empty,
wildcard host on 127.0.0.1); `gatewayTarget`, `loopbackURL` and setup's default `--mcp-url`
use it. `mcpURLHost` is gone. Only change in behaviour: `mcp-proxy` keeps the default port.
Not folded, on purpose: `tap.go` `isTapURL` (checks a URL is loopback, dials nothing).

## 2026-12-08: the proxy no longer mistakes "cannot sign in" for "identity off" (issue 1223)

Asked and found: on a Mac with the gateway in a container and identity on, `ahto setup` wrote
`mcp-proxy` entries for Cursor and Gemini that answered "sign in first" on every call. The
host has no network key, so `memberSession` returned no session and `headersWith` read that as
identity off and sent the write token. Grok Build 3.33.23 (app only, data folder `.cursor`)
was not detected because `present()` looked for a `grok` command (issue text, 2026-12-08).
Decided: with no session, `headersWith` asks the gateway (`identityOn`, the probe setup
uses); if identity is on it returns `errNoSignIn`, which names `--helper-prefix`. The proxy
prints that error at start; `ahto setup` signs in once before writing and writes nothing when
that fails. Grok Build as an app is set up through the cursor entry. Built: tests
`TestMCPHeadersWithoutAKeyNamesTheFix`, `TestSetupFindsGrokBuildApp`. Not done: Gemini CLI's
replacement `antigravity-cli` (its command and config path are unread).

## 2026-12-08: setup proves the proxy command it writes, and rewrites a broken entry (issue 1223, reopened)

Asked and found: after the fix above, `ahto setup --helper-prefix "docker exec ahto"` still wrote
`command: docker`, `args: [exec, ahto, ahto, mcp-proxy, ...]`. `docker exec` without `-i` gives
the proxy no stdin, so a client got no answer and no error; with `-i` the same handshake returns
27 tools (issue comment, 2026-12-08). The headers helper needs no stdin, the proxy does. Setup's
one real call signed in but did not go through the command it writes. An existing proxy entry
that ran on the host was "left as it is (it already signs in through ahto mcp-proxy)".
Decided: (1) `interactivePrefix` adds `-i` to a `docker exec` or `podman exec` prefix for the
proxy only (smaller and safer than refusing: the user's intent is clear, and the helper keeps
the prefix as written); any other prefix is not guessed at. (2) `proveStdioMCP` runs the exact
proxy command, sends `initialize`, `notifications/initialized` and `tools/list`, and setup
writes nothing when `tools/list` gets no result (`proveProxy`, only when an agent that takes the
proxy is in scope). A prefix that drops stdin fails here with a message saying so. (3) An
existing proxy entry whose command differs from this run's under `--helper-prefix`, with the
same role, is rewritten in place (`relaunch`, `proxyEntry` now returns the command it read for
JSON and TOML); another role is kept, as before. Built: tests `TestInteractivePrefix`,
`TestSetupProvesTheProxyItWrites`, `TestProveStdioMCPFailsWithoutStdin`,
`TestSetupRewritesAProxyEntryThatRunsTheOtherWay` in `cli/setup_test.go`, with a fake `docker`
that passes stdin only when given `-i`. Not done: the Claude Code headers helper behind a
prefix is still not driven before writing; Gemini CLI's replacement `antigravity-cli`.

## 2026-12-08: Antigravity replaces Gemini CLI in setup (issue 1234)

Asked and found: Gemini CLI is deprecated; Antigravity (`/Applications/Antigravity.app`,
`com.google.antigravity` 2.39.0) puts no command on PATH and its folders do not exist until the
first run. Its docs (antigravity.google/docs/mcp) and the installed app's text, read 2026-12-08,
give the global MCP config as `~/.gemini/config/mcp_config.json` (top-level `mcpServers`; a stdio
entry has `command` and `args`; a remote one uses `serverUrl`) and skills in
`~/.gemini/config/skills/`. One user report says `env` is not passed through, so the entry keeps
everything in `command` and `args`.
Decided and built: a new agent `antigravity`, found by the app bundle (`hasApp`, which
`grokBuildOnly` now shares) or an `antigravity`, `agy` or `antigravity-cli` command. With identity
on it takes the same stdio proxy entry as Cursor through `registerProxy`, `writeProxy`,
`proxyEntry` and `jsonAgent`, after the same MCP handshake proof; `proxyEntry` also reads
`serverUrl`. Gemini CLI stays for those who still have it. Test: `TestSetupAntigravity`.
Not verified live: the app has not been opened here, so the file path is from the docs, not from
a first run; with identity off the plain entry (`serverUrl` and `headers`) is written from the
docs' remote format and its `headers` key is unconfirmed.

## 2026-12-16: the node's own agent list (issue 1719, study 0115)

Since #1701 a member reads only what the share list shares unless the caller is on the
node's own socket. The agent credential of this ADR reaches a containerized gateway through
its published port, so it is no local caller and `source_list_repositories` was refused.
`ahto mcp-headers` now records the credential it makes a session for in the node's own
agent list (`local-agents` in the authority folder, `identity.LocalAgents`), after the
owner's sign-in on this machine; a credential found in the log and on that list reads as a
local caller does, reads only, on this node only. The list is not in the membership log,
which every node replays; another node that does not list the credential keeps the share
list rule. A credential the key file's name replaces is dropped from the list.
`ahto setup --helper-prefix "docker exec <c>"` now writes `docker exec -u ahto <c> ahto
mcp-headers ...` (and the same for the stdio proxy) when the prefix names no user, since an
exec runs as the image's default user, which may not be the gateway's; ahto (uid 10001) owns
the authority folder, and its mode stays owner-only. An entry written earlier without `-u` is
kept as another command (checkHelper).

## 2026-12-16: the proxy keeps a pane connected through a gateway restart (issue 1726)

Ahto Term runs `ahto mcp-proxy` as the MCP command of each pane instead of building its own
relay, so the one proxy has to survive what a relay would: a gateway in Docker is swapped
(its keys are inside the container, so a proxy on the host cannot sign in by itself), and
`docker exec -i ahto ahto mcp-proxy` dies with it. Decided and built, in `cli/mcpproxy.go`
(the relay of one message) and `cli/mcpproxy_relay.go` (the state around it):

- `--headers-helper '<cmd>'` makes the headers by running `<cmd>` (for example `docker exec -u
  ahto <c> ahto mcp-headers --listen ...`) at start and on every sign-in again. The string is
  split into words (`splitCommand`: quotes and backslashes, no expansion) and run with no
  shell, as setup's prefix is; a `docker`/`podman exec` with no user gets `-u ahto` through
  `asGatewayUserArgs`, the word-list form of the existing `asGatewayUser` (setup now calls it
  too). The output is read into memory; stderr is dropped; an error names the command and its
  exit code, never its output.
- Re-sign: 401, 403, 404 (the answer for a session the gateway does not know) and the HTTP-200
  unauthenticated tool result each drop the headers and the session and repeat the call once.
- A gateway that does not answer (connection refused, a cut connection, a 502 or 503 from a proxy
  in front of it, a helper that fails) is waited for: the call is retried with `src/retry` (the
  repo's one backoff: 250 ms doubling to 5 s, jittered, 10 tries) for at most 20 s, then it gets
  one JSON-RPC error naming the gateway, since when, why, and that the proxy keeps trying. A
  `tools/call` that may have reached the gateway before it went away (a cut connection, not a
  refused one) is not repeated, since it may have run; its error says so.
- Started while the gateway is down, `initialize` is answered by the proxy (the client's
  protocol version, `tools.listChanged` true), `tools/list` from the last list the proxy saw
  (`$XDG_DATA_HOME/ahto/mcp-proxy/tools-<hash of url, helper and role>.json`, the tool result
  only, 0600, no header in it; written atomically by `lakedir.WriteAtomic`), and a notification
  is dropped. A goroutine then retries the gateway in the background (10 minutes, same backoff)
  and sends `notifications/tools/list_changed` when its tools differ from the cached list.
- `--client <label>` is sent as the `User-Agent` (`ahto-mcp-proxy/<label>`), the field the
  gateway's call log already groups a stateless HTTP client by and shows as its client
  (`protocol.sessionOf`), so no gateway change was needed. It is also in the status file.
- `--status-file <path>` holds `{url, state, since, why, last_ok, pid, client}`, state one of
  `up`, `down`, `signing-in`; it is rewritten atomically only when the state or reason changes,
  and removed at exit (and on SIGINT/SIGTERM). A killed proxy leaves it, with its pid.
- The headers are held in `mcpProxy.hdr` only. The `?tools=` of `--url` is sent as written.
- Hot path: the steady-state call adds one clock read, one mutex and no allocation (benchmark in
  the PR). Not done: `--headers-helper` for any MCP url (item 9 of the issue, later).

## 2026-12-29: a connected proxy lives through sign-in being turned on

Diagram: art-ec27bcab69979abbc07c (artifacts/diagrams/connected-proxy-when-sign-in-comes-on.json)

**Found**, tried on a throwaway gateway with the program of 0.2.18: a proxy connected while sign-in is off, then a network with sign-in is
founded and the gateway restarted. Every call of that proxy was refused from then on with "this machine has no network key to sign in with". A proxy
started after the change worked. The proxy had read the settings once, at its start, when they named no network.

**Built.** It reads them again for each sign-in, with `reloadSettings`, as the gateway does. Settings that do not load leave the last ones. A sign-in
happens at the start and after a refusal, not at each call. `TestMCPProxyReadsTheSettingsAgain`; in the same live run the first call after the change is answered.

**Not solved.** With sign-in off `ahto setup` writes a plain HTTP entry with the write token for a client that takes one. Such a connection
stays refused until setup has run again and the client has connected again. The proxy works with sign-in off as well, so setup could
write it from the start; that belongs to the step that turns sign-in on with the first key (RFC 0059).

## 2026-12-17: an MCP request with a dead session is a 401

A client that fetches its headers from a command (Claude Code's `headersHelper`) runs the command
again on HTTP 401 and not on a tool error in a 200, so a session the gateway no longer holds kept
failing every call that needs one. `viewHandler` now asks `Options.SessionError`
(`identity.Service.SessionError`) for a request that carries a session and answers 401 with
`WWW-Authenticate: Ahto-Session realm="ahto"` when the session is unknown, ended, idle out or of a
revoked credential. A request with no session is unchanged. Adding a credential never ends a
session; revoking one does. Study 0113.

On a public gateway a dead session header now gets the 401 as well, where it used to be served as a
visitor's reads; a request with no session header is still a visitor. Refreshing the header (the
helper does it on the 401) or dropping it recovers the visitor's access.

## 2026-12-18: a gateway in a container is set up from the host with the owner key file (study 0124)

A machine with `identity.owner_key_file` and no network key, next to a gateway that runs elsewhere
on its loopback (a container), used to fail with "asks for a sign-in, and this machine has no
network key". The rule stays: an agent never carries the owner's rights. The owner key is used only
to sign in once and invite the agent's own key.

- `ahto setup --identity on` (role member unless `--agent-role` says otherwise) with no
  `--helper-prefix`, no network key here, a loopback gateway and `identity.owner_key_file` set:
  signs in with the owner key over HTTP, invites a key for the role's grants (the invite of
  `admitKey`, one minute), joins with a new key and keeps it 0600 in the config folder as
  `<host>.key` (`<host>.<role>.key` for another role) with its `.peer` and `.session`, the files
  `ahto identity join` keeps. The owner key is not copied, kept or used again.
- The helper written is the same `ahto mcp-headers --listen <addr> --member` (or `--grants`); with
  no network key `mcpHeaders` signs in with that kept key's session, signing in again when the
  gateway ended it. `mcp-proxy` goes through `mcpHeaders`, so it does too. `mcp-headers --url`
  keeps working for the member key.
- A key the gateway refuses (an owner removed it) is a plain error naming the file and is not
  admitted again; an owner key that is no admin of the network, or is refused, is a plain error
  and no key is kept; `--agent-role owner` is never admitted here.
- The error without any of this names both ways: the host with `identity.owner_key_file`, and
  `--helper-prefix "docker exec <container>"`.

## Amendment 2026-12-18: the owner key is given once, and only to a pinned gateway

- The owner key is taken as `ahto setup --identity on --owner-key <file>`: read for the admission
  only, never written to the settings. `identity.owner_key_file` still works when it is set already
  but is not advised. The docs and the no-sign-in error advise keeping that key off the agent user's
  disk (removable media or another OS user).
- The gateway is pinned from outside its listener before the owner key signs: `--gateway-peer`
  (setting `identity.gateway_peer`; `ahto p2p id --network <n>` where the gateway runs) and
  `--gateway-network` (`identity.gateway_network`; `ahto p2p network --network <n>`). Both go to
  `SignInHTTP`, which checks the challenge before signing; without them setup refuses and says how
  to get them. The audience the listener reports is no longer trusted: it would let whatever holds
  the loopback port pass the challenge to another gateway of the network and get an owner session
  there. The agent key's `.peer` pin is the given peer id.
- The owner session is signed out right after the invite.
- A join that succeeded keeps the agent key when the first sign-in or the session save fails (the
  gateway holds its credential); the message says to run setup again. The key is removed only when
  the join itself failed.

## Amendment 2026-12-18 (b): the peer id pins the gateway; the network pin is optional

- `--gateway-peer` alone is enough. The challenge names the gateway's own peer id as its audience,
  and `SignInHTTP` refuses any other audience before the owner key signs, so a listener that
  passes the challenge on to another gateway gets no signature. `--gateway-network`
  (`identity.gateway_network`) stays as an extra pin and is checked exactly as before
  (`ErrOtherNetwork`).
- Without the network pin, setup says which network fingerprint the challenge named
  (`SignInHTTPNetwork`; public, never a key or a session).
- Trade-off: two gateways that share one node key file have one peer id, so with no network pin the
  owner's signature for one can be passed on to the other. Node key files are not shared between
  gateways or networks (docs/identity.md); where they might be, pin the network too.
- `ahto p2p network` prints `sign-in fingerprint:` (the identity log's genesis, which the challenge
  names) beside the membership log's `fingerprint:`. The two differ, and the 0.2.8 pin took the
  wrong one. A member node that did not found the network has no genesis file and says so.

## 29 December 2026: the proxy keeps a sign-in until it has a new one

Diagram: art-d5eb7d09e820f22e2401 (artifacts/diagrams/proxy-keeps-sign-in.json)

**Found.** `ahto mcp-proxy` threw its sign-in away at the first refusal and at each try while the gateway was down,
and only then asked for a new one. When that failed (a program too old for the gateway, a key that is not there),
a session the gateway still knew was gone, and every later call of the agent failed with it. Seen on 29 December
after the restart of a real gateway.

**Decided.** The sign-in in use is replaced by a new one and never by nothing. After a refusal the proxy signs in
anew once, as before; if that fails, the caller gets the reason, and the next call goes out with the sign-in it had.
A gateway that comes back after a restart is asked with it too: sessions outlive a restart, and one that does not
know it refuses, which leads to the new sign-in. The MCP session id is still dropped, as it belongs to one run.

**Built.** `exchange` in `cli/mcpproxy.go`, the two waiting loops in `cli/mcpproxy_relay.go`, one sentence in
`docs/mcp.md`. No more work per call: one more test of a flag. `TestMCPProxyKeepsAGoodSession` has a refusal by
status, one inside the answer and a restart; all three fail without the change.

## 29 December 2026: setup without skills, and a removal that takes back what setup wrote

**2026-12-29, after 0.2.19: a dry run signs in nowhere.** `ahto setup --dry-run` runs no headers helper that an entry has, and it does not start Claude Code:
`claude mcp get` connects to the server. It reads the entry from Claude Code's own files (the folder's, the project's `.mcp.json`, the person's) and says that the helper was not tried. A
file it cannot read is an error. Of several `.mcp.json` the nearest that names ahto counts. One that the person has not approved yet counts here, and not for Claude Code. An entry for
one folder is looked up under the root of its repository, where Claude Code keeps it, for a linked worktree the main repository's (`git.MainRoot`; the bare folder when that is bare), by its real path. Before, a run from a folder below the root or through a link did
not see somebody else's headers helper there and replaced it. Tests: `TestSetupDryRunSignsInNowhere`, `TestSetupDryRunSaysAFileItCannotRead`,
`TestSetupDryRunPassesAProjectFileWithoutAhto`, `TestSetupLocalEntryFromEveryWayIn`, `TestMainRoot`.

Diagram: art-f78571f5faa4a089dd3f (artifacts/diagrams/ahto-setup-takes-back-what-it-wrote.json)

**Asked.** An app that connects the agents through `ahto setup` and brings its own skills needs two things: a run that
copies no skill, and a way back that takes out exactly what setup wrote and leaves the rest.

**Found.** Setup copied the skill always, and nothing took an entry or a skill out again. Only the tap had a way back
(`--tap=false`). An entry can be compared with what setup writes, but a person may have changed it since, and that has
to stay. The releases v0.1.5 to v0.2.18 shipped four versions of the one skill file.

**Decided.** `--skills=false` copies none. `--remove` takes back, with `--agent` and `--dry-run` as for setup. Setup now
keeps the SHA-256 of each entry (as the agent's own config holds it, right after it was written) and of each skill file
in `~/.config/ahto/setup.json`. A hash and not the text, as an entry carries the write token. `--remove` takes out what
still has that hash; anything else is left and named. For what an older version wrote there is no record: an entry goes
when it has exactly the form setup writes, with no key more, and a skill file when it is one of the four released ones.
That list is closed. The removal asks no gateway, so it works while none runs.

A key that setup admitted to a network is not removed: it is a membership, not a setting of the agent.

**Built.** `cli/setup_remove.go`, and in `cli/setup.go` one reader for the `ahto` entry of every agent (`entry`), which the
proxy check and the helper check now use too. Tests in `cli/setup_remove_test.go`: the home folder after setup and
`--remove` equals the one before, with and without sign-in.

**2026-12-29, after 0.2.19: the servers alone.** `--remove --skills=false` takes out the agents' `ahto` servers and leaves the skills and the tap's
addresses. Asked for by the terminal app: its switch turns the agents on with `--skills=false`, and turning them off took a skill the person had copied by hand and the
tap's address with it. The two flags were refused together. Test: `TestSetupRemoveServersOnly`.
