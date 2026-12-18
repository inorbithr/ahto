---
kind: study
number: 124
title: mcp-headers ignored identity.owner_key_file when the gateway runs in a container
status: done
date: 2026-12-18
public: true
summary: "On a Mac whose gateway runs in a container, the host has an owner key file and no network key. ahto mcp-headers on the host stopped with 'asks for a sign-in, and this machine has no network key', because only the node key and the in-container helper could sign an agent in. The host now admits an agent key of its own once, with the owner key file as the admin that invites it, and signs in with that key; the owner key never signs an agent in."
---

## What was asked

The SRE reported on 2026-12-18 that host `ahto mcp-headers --listen 127.0.0.1:8088` (v0.2.6) exited 1 although `identity.owner_key_file` named a live owner key (PRD 0017, RFC 0014, ADR 0062, ADR 0087). The container's node key had been revoked in the membership log.

## What was found

- `mcpHeaders` (cli/mcpheaders.go) signs an agent in through `memberSessionOf`, which returns no session when `nodeKey(cfg)` fails (no network on this machine), then `headersWith` finds identity on and returns `errNoSignIn`. `identity.owner_key_file` is read only by `ownerKey` (cli/ownerkey.go), which also needs the node key for the gateway's peer id, so it never helps here.
- The fix the message gave (`--helper-prefix "docker exec <container>"`) runs the helper where the node key is the revoked one, so it could not be followed after the revoke.
- Already present and reused: the kept remote session (`<host>.key`, `<host>.session`, `<host>.key.peer`, `remoteHeaders`, `signInRemote`, study 0113 and issue 1820), `identity.JoinHTTP`, `SignInHTTP`, `AudienceHTTP`, `lockAgentKey`, `AgentGrants.Role()` and the invite of `admitKey`.

## What was decided and built

Claude agents must not run with the owner's rights, so the owner key is not used as the agent's sign-in (the shortcut of pointing `ownerKey` at the file would have done that). Instead, `ahto setup --identity on` on a machine with no network key and a loopback gateway signs in once with `identity.owner_key_file` (over HTTP, peer id from the gateway), invites a key for the role of `--agent-role` (member by default), joins with a new key kept 0600 in the config folder with its peer pin and session, and stops using the owner key. `mcp-headers` and `mcp-proxy` (both go through `mcpHeaders`) with a role and no network key use that key's kept session, signing in again when the gateway ended it. Other roles keep their own file (`<host>.<role>.key`). Not admin, revoked owner key, a key the gateway removed, and no owner key file each get a plain reason; the removed key is never re-admitted. `--agent-role owner` is not admitted: with no network key it still fails with the message, which now names both ways.

## What stays unproven

Not run against a real container gateway. The tests use an in-process gateway with a second "container" node, with the host side holding only an owner key file. Whether a gateway in a container treats a member that reaches it through a published port as a local agent (the node's own agent list, study 0115) is not covered: that list lives with the node's files.
