---
kind: rfc
number: 29
title: Agent dispatch to a peer, in a Firecracker sandbox
status: accepted
date: 2026-11-30
public: false
summary: "`ahto agent run claude --on <peer> --provider firecracker <repo> \"<task>\"` runs the agent on another peer of the network, inside a microVM there, and the caller's run table shows the run, its events and a patch summary. The caller's gateway signs in at the peer with its node key over the peer's gateway (the same path every remote call takes: identity.Authorize, membership log, admin role, authority lease) and calls AgentService.Dispatch. The peer checks the request, takes the run with a lease in its own table, fetches the repository by URL at a full commit, copies it into a fresh sandbox as a bundle, runs the CLI there with egress limited to the model API, streams the events back, copies the patch out and destroys the sandbox. The caller renews its row only while the peer answers, so a dead peer's run ends lost through ExpireEvery."
---

## Problem

An agent run today happens on the machine whose gateway takes the call, in a folder of that
machine, with the owner's credentials in reach of everything the CLI runs. A person on a laptop
wants to hand the same run to a Linux machine of the network that can start microVMs, watch it
from the laptop, and get a patch back. The laptop's working files (with their secrets) must not
travel, the Linux machine must not trust a caller it cannot verify, and the run must not be
able to reach anything but the model API.

## Design

### The shape

```
Mac: ahto agent run claude --on box --provider firecracker . "fix the typo"
  -> Mac gateway  AgentService.Run {name, prompt, on: box, provider, repo_url, commit}
       run table: Create (queued, base_commit) -> Assign(peer "box", lease)
       sign in at box with the node key, then AgentService.Dispatch (server stream)
  -> box gateway  identity.Authorize: session, live credential, admin, authority lease
       AgentService.Dispatch: the checks below, then its own run row (assigned, running)
       git fetch <repo_url> <commit> into a temporary folder, git bundle
       sandbox Create (egress: model API hosts) -> CopyIn bundle and prompt
       exec: git checkout in /work; exec: claude (credential in this exec's Env only)
       events stream back; exec: git diff of /work; CopyOut; Destroy
  <- accepted, events, heartbeats, patch, done
Mac: Start (running), events, Renew on every message, patch summary event, Finish or Fail
```

### Transport: the peer's own gateway

There is one way a gateway takes a call from another machine: its gRPC and REST port at
`protocol.listen`, with `protocol.allow_remote` on, behind `identity.Authorize`. A remote call
there waits for the authority lease (`errLease`, "remote calls wait for its lease"), needs a
session, a credential that is live in the membership log, and the admin role for anything in
`ahto.agent.v1.AgentService` (`adminOnly`). Dispatch uses exactly this path. No second
transport is added: there is no libp2p stream that carries rpcs between gateways today, and
the identity checks would have to be built again on one.

The caller's gateway signs in at the peer as its own node:

1. `IdentityService.CreateSignInChallenge` at the peer. The answer names the peer's network
   fingerprint (the hash of the membership log's genesis). The caller refuses a peer whose
   fingerprint is not its own network's, so a stranger's gateway at that address learns no
   signature of ours that it could replay at a real peer.
2. It signs `SignText(fingerprint, nonce, "")` with its node key (the key `ahto p2p` made,
   which is the node's credential in the log) and sends it to `VerifySignIn` as a
   `KeySignature`. The peer checks the credential is live in its copy of the log.
3. The session secret comes back in the `ahto-session` header and goes on the Dispatch call.

The same signing code serves `ahto ui` (which signs a one-time code request with the same
key over REST): `identity.SignKeyChallenge` is the one place that builds the signature.

### Which peer: names, not addresses

`--on box` names an entry of the caller's settings:

```yaml
agents:
  dispatch:
    peers:
      box: {url: https://box.example.net:7900, ca_file: /path/to/ca.pem}
```

The request carries the name only, never a URL. A REST or MCP client of the caller can thus
not point the caller's node key at an address of its choosing. `https` is required, with the
system roots or `ca_file`; plain `http` is allowed for a loopback address only.

### The peer's checks (Dispatch)

Authorize has already refused a caller with no session, a credential that is not in the log
or was revoked, a person who is not an admin, and any remote call while the authority lease
is not held. Dispatch then refuses, each with a status and a reason the caller records:

| Refusal | Status |
|---|---|
| The gateway is public, or `agents.dispatch.accept` is off | PERMISSION_DENIED |
| No person on the call (identity off): nobody was checked | PERMISSION_DENIED |
| `lease_until` has passed: the caller's lease expired before the peer could take it | FAILED_PRECONDITION |
| The provider is not one this peer has | FAILED_PRECONDITION |
| The agent is not one that runs in a sandbox (claude, for now) or is disabled | FAILED_PRECONDITION |
| `dir` is set: no host path crosses | INVALID_ARGUMENT |
| `on` is set: a peer does not relay | INVALID_ARGUMENT |
| `repo_url` is a local path or `file:` URL, a remote helper, or not https or ssh | INVALID_ARGUMENT |
| `repo_url` is not in `agents.dispatch.repos` (globs over the normalized URL; empty allows none) | PERMISSION_DENIED |
| `commit` is not a full 40 or 64 digit hex object name | INVALID_ARGUMENT |
| An egress host has a `*`, is an IP address, or is not a valid name | INVALID_ARGUMENT |

The caller makes the same request checks first, so most mistakes never leave the laptop, but
the peer's are the ones that count.

### The run on the peer

The peer records the run in its own table, assigned to itself with its own lease, so its
`ListRuns` shows what ran on it. Then:

- **Repository.** `git init` a temporary folder, `git fetch --depth 1 <repo_url> <commit>`
  and `git bundle create` of that commit. The bundle is the only repository data that enters
  the sandbox. Nothing the caller has on its disk (untracked files, `.env`, a dirty tree) can
  reach it: the caller names a commit, and the peer fetches what the remote has at that
  commit. The temporary folder is removed afterwards.
- **Sandbox.** `Provider.Create` with `Spec.Egress.Hosts` set to the agent's model API
  (`api.anthropic.com` for claude) plus the hosts the run names. Wildcards are refused, so a
  run can never widen the allow list to a whole domain. The gate reports every CONNECT it
  decides (a new `Gate.Decided` hook, passed through `sandbox.Egress.Report`); the hosts it
  allowed become "hosts contacted".
- **Checkout.** CopyIn puts the bundle and the prompt under `/tmp/ahto`. One exec, as the
  guest user, makes `/work` a repository, fetches the bundle and checks the commit out
  detached.
- **Agent.** One exec runs `claude -p --output-format stream-json ...` in `/work`, its
  stdin from the prompt file. The credential (`ANTHROPIC_API_KEY` in api_key mode,
  `CLAUDE_CODE_OAUTH_TOKEN` in subscription mode, from the peer's own settings or
  environment) is in that exec's `ExecRequest.Env` only. The guest keeps it in that process's
  memory; it is never in the image, the work disk, a file, an event or a log. The permission
  mode is `bypassPermissions`: the VM is the boundary, and the CLI runs as an unprivileged
  user there. The CLI's stdout is parsed by the same `claudeParser` a local run uses.
- **Patch.** One exec stages everything (`git add -A`) and writes
  `git diff --cached --binary <commit>` and the changed names to `/tmp/ahto`; CopyOut reads
  them. The patch summary is the changed files, the commands of the CLI's Bash tool calls,
  the hosts contacted and the SHA-256 of the diff.
- **End.** The sandbox is destroyed on every path, the run's row ends, and the stream ends
  with the done event.

A heartbeat goes on the stream every third of the lease while nothing else does, so the
caller can tell a slow agent from a dead peer.

### The run on the caller

`AgentService.Run` with `on` set records the run as every run is recorded (RFC 0024), with
three differences:

- The row is assigned to the peer's name, with the commit as `base_commit`.
- It is renewed only while the peer answers: every message, heartbeats too, marks the peer
  alive, and the lease ticker renews only then. When the stream breaks or falls silent past
  the lease, renewals stop, the row is left running, and `ExpireEvery` ends it **lost**. A
  peer that answers again too late cannot bring it back: Renew refuses an expired lease, and
  the caller then cancels the stream.
- A refusal from the peer moves the row back with `Refuse` (assigned to queued, with the
  reason), then to failed, since no other peer will take it.

The patch summary is a run event of kind `patch`. Its text lists files, commands, hosts and
the diff hash. The diff itself rides on the event in the Run stream (`Event.patch`, at most
16 MiB) so the CLI can write it to a file; it is not kept in the run table.

### Credentials never in run events

Run events already pass through `secscan.Redact` and `git.Redact` (RFC 0024). The peer also
scrubs the exact credential value from every event's text before it leaves (a CLI that echoes
its environment would otherwise carry it), and tests prove both for an Anthropic key and an
OAuth token.

### Settings

```yaml
agents:
  dispatch:
    peers: {box: {url: https://..., ca_file: ...}}   # caller side
    accept: false                                    # peer side: take dispatched runs
    repos: ["github.com/inorbithr/*"]                # peer side: what it may fetch
    firecracker: {jailer: ..., firecracker: ..., kernel: ..., rootfs: ..., base_dir: ...}
```

The firecracker provider is opened only when `accept` is on and its paths are set, and only
on Linux. Without `--on` nothing changes.

### Threat model

| Threat | Answer |
|---|---|
| A stranger on the network calls Dispatch | Authorize: no session, no credential in the log |
| A member who is not admin calls it | Authorize: `adminOnly` |
| A revoked device calls it | Authorize: the credential is not live in the log |
| A partitioned peer runs stale membership | Authorize: remote calls wait for the authority lease |
| A caller names a file on the peer | `dir` refused; `file:` and local paths refused; only https or ssh URLs |
| A caller names an internal git server | `agents.dispatch.repos` allow list; empty allows nothing |
| The repository at that URL moves | The peer checks out the full commit hash it was given |
| The agent exfiltrates over the network | Egress gate: model API only, no wildcards, public addresses only |
| The credential leaks into the run log | Redaction on every event, plus an exact-value scrub on the peer |
| The credential lands on disk | Only in one exec's environment; the root is read-only, /work holds the repo |
| A rogue gateway at a peer's address | Fingerprint check before signing; TLS required off loopback |
| The peer dies mid-run | No renewals, lease expires, ExpireEvery marks the run lost |

## Chunk 1 (2026-11-30)

### Asked

Make dispatch work end to end from a laptop to a Linux peer: `--on` and `--provider` on
`ahto agent run` and on RunRequest, the run row on the caller, the trust checks on the peer,
the Firecracker run with egress limited to the model API, the patch summary event and the
lost-on-expiry path. Stacked on #137 (run table in serve) and #140 (Firecracker sandbox).

### Found (code read 2026-11-30, branch merging #137 and #140 onto origin/main 51c7ea9)

- `src/identity/authorize.go`: `Authorize` refuses non-loopback calls while the authority
  lease is not held (`errLease`), requires a session and a live credential, and makes the
  whole AgentService admin only (`adminOnly`). This is the path remote calls take; nothing
  else carries rpcs between gateways.
- `src/identity/service.go`: `VerifySignIn` takes a `KeySignature` over
  `SHA-256(SignText(fingerprint, nonce, origin))` and checks the key is a live credential.
  `cli/ui.go` `mintCode` already signs such a challenge with the node key, over REST.
- `src/agent/service.go`: `refuse()` turns every call off while `protocol.allow_remote` is
  on, because there was no sign-in when it was written. With identity on there is one now.
- `src/agent/runs.go`: `begin` creates and assigns, `follow` starts, renews on a timer and
  ends the row. `src/runs` has `Refuse`, `Renew` (refuses an expired lease) and
  `ExpireEvery`.
- `src/sandbox`: `ExecRequest` has no stdin; `Env` is the whole environment. CopyIn and
  CopyOut move up to 64 MiB (`wire.MaxCopy`).
- `src/egress/gate.go`: decisions are logged through zerolog only; no structured hook.
- `scripts/sandbox-image.sh`: the guest has git and node; claude is added with
  `AHTO_SANDBOX_NPM`. `/tmp` and `/home` are tmpfs, `/work` is the ext4 work disk owned by the
  guest user.
- There was no `ahto agent` command in cli/ at all; the brief's "existing `ahto agent run`"
  does not exist. This chunk adds it.

### Sources

- Claude Code honors `HTTPS_PROXY` for all its traffic (docs.anthropic.com, "Enterprise
  network configuration", read 2026-11-30).
- `git fetch <url> <full sha>` works against servers that allow reachable or any SHA-1 in
  want; GitHub does (git-config `uploadpack.allowReachableSHA1InWant`, git 2.47 docs, read
  2026-11-30).
- `--permission-mode bypassPermissions` runs every tool without asking and is refused as root
  (Claude Code CLI reference, read 2026-11-30); the guest user is uid 1000.
