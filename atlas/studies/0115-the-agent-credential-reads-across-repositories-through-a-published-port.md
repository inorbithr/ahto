---
kind: study
number: 115
title: The agent credential reads across repositories through a published port
status: done
date: 2026-12-16
public: true
summary: "Since #1701 a member whose read rests on the network-wide member role reads only what the share list shares, unless the caller is on the node's own machine. The ADR 0062 agent credential reaches a containerized gateway through its published port, so the gateway saw no local caller and refused source_list_repositories (agent path run 49776387259). The node now keeps its own list of agent credentials in a file beside its files, outside the membership log; a credential on it reads as a local caller does, for reads, on that node only. Another node of the network that does not list it keeps the share-list rule."
---

## What was asked

Issue 1719: the agent path check fails on main after #1701. The agent's signed-in MCP
session was refused `source_list_repositories`.

## What was found (2026-12-16)

- The helper `setup` writes is `ahto mcp-headers --listen <addr> --member`: it signs in with
  the agent credential, a device key admitted as `read` (`cli/mcpheaders.go`, `memberSession`).
- The gateway runs in a container and the agent calls through the published port, so the
  socket peer is the container network's gateway address: `Caller.Loopback` and
  `SocketLocal` are false (`src/protocol/http.go`).
- In `authorize` (`src/identity/authorize.go`) the member branch refuses a `NEED_READ` call
  when `!own && !scopedMember && !c.IsLoopback() && !s.sharedRead(...)`; `ListRepositories`
  is in `spansRepos`, so `sharedRead` is false.
- A source address cannot be the signal, since any container on that network has it. Headers
  and the `ahto-loopback` metadata are built by the gateway from the Caller it derived
  (`Caller.outgoing`), never copied from a request (`TestForgedLoopbackHeaderIgnored`).
- The membership log is network-wide: every node replays the same entries
  (`src/p2p/logv2.go`). A grant written there for the agent credential would hold on every
  node, and on another node the credential is a remote member. A first version of this fix
  wrote such a grant and was withdrawn for that reason; it also wrote an entry at every
  sign-in.

## What was decided

Trust in an agent is a fact about this node, so it is kept in this node's own state:

1. `identity.LocalAgents` (`src/identity/localagents.go`) is a file, `local-agents` in the
   network's authority folder (`p2p.Settings.LocalAgentsPath`), one line per agent name with
   its credential. Nothing replicates it.
2. `ahto mcp-headers` (`memberSession` and `listLocalAgent`, `cli/mcpheaders.go`) adds the
   credential it makes a session for, under its key file's name, after the node owner's
   sign-in on this machine succeeded. A new credential under the same name replaces the old
   one. No gateway call adds to the list, so no remote, P2P or phone call can; only a
   process that can write the node's folder can. If the owner cannot sign in or the list
   cannot be written, the command says so and prints no session.
3. `authorize` consults the list only when it would refuse a member's read, after the
   credential was found in the log and after the idle check (`cur.cred`), so a revoked or
   removed credential ends first. `Reauthorize` and `MayListRepositories` use the same
   test. It covers reads: a write still needs its own grant.
4. The file is read only if it is a regular file, mode 0600 or tighter and readable, owned
   by the user the gateway runs as; a missing, unreadable, linked or open file trusts
   nobody. It is read again only when its size or time changed.

Not chosen: a grant in the log (above), the node's own sign-in counting as `own` (the helper
is a member credential), filtering `ListRepositories` (the other cross-repository reads the
skill examples call would still be refused), and the loopback flag (the gateway grants it
only to a socket on its own machine).

Where it runs: `ahto setup --helper-prefix "docker exec <c>"` writes `docker exec -u ahto <c>
ahto mcp-headers ...` (`asGatewayUser`, `cli/setup.go`; user ahto, uid 10001, as
`deploy/docker/Dockerfile` sets), so the helper runs inside the container as the user that owns
the gateway's files and writes the container's authority folder. `scripts/deploy-check.sh
agent-path` passes the same prefix. The folder stays owner-only: a user other than the
gateway's cannot write the list. On Windows `ownedByUs` is a no-op, and the protection rests on
the authority folder having an owner-only ACL. The list's reload key is size, modification
time, inode, device and change time, so a replacement of the same length is read; it is
written through a temporary file in the same folder, synced and renamed.

## What was built

`LocalAgents`, `SetLocalAgent`, `DropLocalAgent`, `Service.LocalAgents` wired in
`cli/identity.go`, and the tests `TestLocalAgentReadsOnThisNodeOnly` (listed agent allowed on
this node; the same credential on a second node over the same log refused; a remote member
and forged strings refused; writes refused; a revoked credential refused, also on an open
stream), `TestLocalAgentsFailClosed`, `TestLocalAgentReplacedCredentialDropped` and
`TestForgedLoopbackHeaderIgnored`.

## Not proven

An agent session kept from before this change is on no list until its session is replaced.
The Docker run is proven by CI (`agent-path`), not locally. The list is a file read through
a stat on each would-be refusal of a member read.

Read again on 2026-12-28 (main 733e71ab, #1722): the gateway's rpcs arrive over HTTP and MQTT only, none over P2P. So the
list needs no check of the way a call came in for P2P. Telling the published port of this machine from another machine
needs a setting for the whole gateway, which does not exist yet.
