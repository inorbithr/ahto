---
kind: rfc
number: 30
title: Agent dispatch to a peer, in a Firecracker sandbox
status: accepted
date: 2026-11-30
public: false
summary: "`ahto agent run claude --on <peer> --provider firecracker <repo> \"<task>\"` runs the agent on another peer of the network, inside a microVM there, and the caller's run table shows the run, its events and a patch summary. The caller's gateway signs in at the peer with its node key over the peer's gateway (the same path every remote call takes: identity.Authorize, membership log, admin role, authority lease) and calls AgentService.Dispatch. The peer checks the request, takes the run with a lease in its own table, fetches the repository by URL at a full commit, copies its tree into a fresh sandbox as a tar (git archive, no .git), runs the CLI there with egress limited to the model API, streams the events back, copies the patch out and destroys the sandbox. The caller renews its row only while the peer answers, so a dead peer's run ends lost through ExpireEvery."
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
       git fetch <repo_url> <commit> into a temporary mirror, git archive (tar)
       sandbox Create (egress: model API hosts) -> CopyIn tar and prompt
       exec: unpack in /work, base commit; exec: claude (a per-run token, never the credential)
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
   fingerprint (the hash of the membership log's genesis) and its `audience`, the peer id of
   the node that made the challenge. The caller refuses a peer whose fingerprint is not its
   own network's, or whose audience is not the `peer_id` it has for that peer name, before
   its key signs anything.
2. It signs `SignText(fingerprint, nonce, "", audience)` (context `ahto/signin/v2`) with its
   node key (the key `ahto p2p` made, which is the node's credential in the log) and sends it
   to `VerifySignIn` as a `KeySignature`. The peer checks the credential is live in its copy
   of the log, and refuses a signature over any audience but its own id. A member's gateway
   that relays another node's challenge thus gets a signature that only that node takes,
   and only for a session there that the relay never sees.
3. The session secret comes back in the `ahto-session` header and goes on the Dispatch call.

The same signing code serves `ahto ui` (which signs a one-time code request with the same
key over REST): `identity.SignKeyChallenge` is the one place that builds the signature.

### Which peer: names, not addresses

`--on box` names an entry of the caller's settings:

```yaml
agents:
  dispatch:
    peers:
      box: {url: https://box.example.net:7900, peer_id: 12D3KooW..., ca_file: /path/to/ca.pem}
```

`peer_id` is required: it is what `ahto p2p id` prints on that peer, and the sign-in is bound
to it.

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
| `lease_until` is further out than this peer's own lease, plus 10 s for clock skew | INVALID_ARGUMENT |
| The provider is not one this peer has | FAILED_PRECONDITION |
| The agent is not one that runs in a sandbox (claude, for now) or is disabled | FAILED_PRECONDITION |
| `dir` is set: no host path crosses | INVALID_ARGUMENT |
| `on` is set: a peer does not relay | INVALID_ARGUMENT |
| `repo_url` is a local path or `file:` URL, a remote helper, or not https or ssh | INVALID_ARGUMENT |
| `repo_url` is not in `agents.dispatch.repos` (globs over the normalized URL; empty allows none) | PERMISSION_DENIED |
| `commit` is not a full 40 or 64 digit hex object name | INVALID_ARGUMENT |
| An egress host has a `*`, is an IP address, or is not a valid name | INVALID_ARGUMENT |
| An egress host is not the model API and not in `agents.dispatch.egress_hosts` (empty allows the model API only) | PERMISSION_DENIED |
| `caller_run_id` is over 64 characters or not plain text | INVALID_ARGUMENT |
| A run with the same `caller_run_id` of the same caller is still running here | ALREADY_EXISTS |
| `agents.dispatch.max_runs` dispatched runs are running (0 means 2) | RESOURCE_EXHAUSTED |

All of these come before the peer fetches anything or starts a sandbox. While the run goes
on, each heartbeat asks `identity.Recheck` again: a caller whose session ended, whose
credential was revoked or who is no longer admin is stopped with PERMISSION_DENIED.

The caller makes the same request checks first, so most mistakes never leave the laptop, but
the peer's are the ones that count.

### The run on the peer

The peer records the run in its own table, assigned to itself with its own lease, so its
`ListRuns` shows what ran on it. Then:

- **Repository.** A temporary bare mirror, `git fetch --depth 1 <repo_url> <commit>` (the
  git package's `FetchCommit`, with local paths refused, redirects off and the mirror's disk
  capped at `fetchMax`, twice `wire.MaxCopy`) and `git archive --format=tar` of
  that commit, with `export-ignore` and `export-subst` turned off so the tree is whole. The
  tar, with no `.git`, is the only repository data that enters the sandbox. Nothing the caller has on its disk (untracked files, `.env`, a dirty tree) can
  reach it: the caller names a commit, and the peer fetches what the remote has at that
  commit. The temporary folder is removed afterwards.
- **Sandbox.** `Provider.Create` with `Spec.Egress.Hosts` set to the agent's model API
  (`api.anthropic.com` for claude) plus the hosts the run names. Wildcards are refused, so a
  run can never widen the allow list to a whole domain. The gate reports every CONNECT it
  decides (a new `Gate.Decided` hook, passed through `sandbox.Egress.Report`); the hosts it
  allowed become "hosts contacted".
- **Checkout.** CopyIn puts the tar and the prompt in the guest's `/tmp`. One exec, as the
  guest user, unpacks the tar in `/work`, makes it a repository and commits the tree as the
  base the diff is taken against.
- **Agent.** One exec runs `claude -p --output-format stream-json ...` in `/work`, its
  stdin from the prompt file. The credential (an API key in api_key mode, the OAuth token
  of `claude setup-token` in subscription mode, from the peer's own settings or
  environment) never enters the VM. The peer starts a model API route for the run
  (`egress.NewHandler`, the same handler `egress.Start` serves) and hands it to the gate as
  `Gate.Route`: the gate sends every plain, non-CONNECT request to it. The route checks a
  random per-run token, forwards only to the model API under `/v1/`, and sets the real
  credential there (`x-api-key`, or `Authorization: Bearer` for a subscription). The exec
  gets `ANTHROPIC_BASE_URL=http://127.0.0.1:3128` (the gate's address in the guest), the
  run token in `ANTHROPIC_API_KEY` or `CLAUDE_CODE_OAUTH_TOKEN`, and
  `NO_PROXY=127.0.0.1,localhost` so the CLI talks to that address directly instead of
  through CONNECT. The token is worthless anywhere else: only this run's route takes it,
  and the route is closed when the run ends. In subscription mode the CLI's calls outside
  `/v1/` (its profile lookups) get 403; the run needs only `/v1/messages`. The permission
  mode is `bypassPermissions`: the VM is the boundary, and the CLI runs as an unprivileged
  user there. The CLI's stdout is parsed by the same `claudeParser` a local run uses.
- **Patch.** One exec stages everything (`git add -A`) and writes
  `git diff --cached --binary <base>` and the changed names to the guest's `/tmp`; CopyOut
  reads them. The diff is against the base even when the agent committed. The patch summary is the changed files, the commands of the CLI's Bash tool calls,
  the hosts contacted and the SHA-256 of the diff.
- **End.** The sandbox is destroyed on every path, the run's row ends, and the stream ends
  with the done event.

A heartbeat goes on the stream every third of the lease, and at least every 30 s, while
nothing else does, so the caller can tell a slow agent from a dead peer. The lease is the
caller's, so the peer refuses one longer than its own: a caller cannot space the heartbeats,
and with them the rechecks of its rights, as far apart as it likes.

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
scrubs the exact credential value from every event's text, tool input and tool output
before it leaves (a CLI that echoes its environment would otherwise carry it), and tests
prove both for an Anthropic key and an OAuth token. In the diff only the credential's exact
value is masked: a wider redaction would change lines the patch needs to apply. Since the
credential stays on the host (see "Agent" above), the scrub and the mask are a second line:
the VM has nothing to echo but the run token.

### Settings

```yaml
agents:
  dispatch:
    peers: {box: {url: https://..., ca_file: ...}}   # caller side
    accept: false                                    # peer side: take dispatched runs
    repos: ["github.com/inorbithr/*"]                # peer side: what it may fetch
    egress_hosts: ["proxy.golang.org"]               # peer side: hosts a run may add
    max_runs: 2                                      # peer side: runs at once (0 means 2)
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
| The agent exfiltrates over the network | Egress gate: the model API plus the peer's own `egress_hosts`, no wildcards, public addresses only; the caller cannot add a host the peer did not list |
| Who can read the credential | Nothing in the VM: it stays in the peer's gateway, and the gate's route adds it to requests on the host. The agent and the repository's code can read only the run token, which only that run's route accepts, only for the model API, and only while the run lasts |
| The credential leaks into the run log | It is not in the VM to leak; redaction on every event and an exact-value scrub on the peer stay as a second line |
| The credential lands on disk | Not in the VM at all; the root is read-only, /work holds the repo |
| A rogue gateway at a peer's address | Fingerprint and audience checks before signing; TLS required off loopback |
| A member's gateway relays another node's sign-in challenge | The signature names the audience (`ahto/signin/v2`); the caller signs only for its configured `peer_id`, and a node refuses any other audience |
| A remote admin starts an agent on the gateway's host, outside a sandbox | `Run` without `on` answers a caller on this machine only while `protocol.allow_remote` is set |
| Many runs, or one run's fetch, fill the peer | `max_runs`, a live duplicate `caller_run_id` refused, the fetch capped on disk at `fetchMax` |
| The git remote redirects the fetch elsewhere | `http.followRedirects=false` on the dispatch fetch |
| The repository's `.claude/settings.json` runs hooks or sets the environment | In the VM the CLI reads user settings only (`--setting-sources user`), and the guest's user settings are empty |
| The repository's `.mcp.json` starts an MCP server | `--strict-mcp-config` with no `--mcp-config`, on top of `--setting-sources user`: each one alone already keeps it out |
| A caller asks for a very long lease to space the rechecks | The peer refuses a lease past its own; heartbeats and rechecks come at least every 30 s |
| Peer text carries terminal escapes or bidi controls | The CLI strips control and bidi characters from every peer string it prints |
| A tampered or swapped patch is applied | `--patch` and `--apply` check the diff's SHA-256 and the base commit before writing |
| Huge file, command or host lists | Each list is cut at `MaxListed` (commands at 200) and `Patch.lists_cut` says so |
| The caller is revoked or demoted mid-run | `identity.Recheck` at each heartbeat stops the run |
| The peer dies mid-run | No renewals, lease expires, ExpireEvery marks the run lost |

## Chunk 1 (2026-11-30)

### Asked

Make dispatch work end to end from a laptop to a Linux peer: `--on` and `--provider` on
`ahto agent run` and on RunRequest, the run row on the caller, the trust checks on the peer,
the Firecracker run with egress limited to the model API, the patch summary event and the
lost-on-expiry path. Stacked on #137 (run table in serve). It was first stacked on #140
(Firecracker sandbox) too; #140 is merged into main since, and the branch merged main.

### Found (code read 2026-11-30, branch merging #137 and #140 onto origin/main 51c7ea9)

- `src/identity/authorize.go`: `Authorize` refuses non-loopback calls while the authority
  lease is not held (`errLease`), requires a session and a live credential, and makes the
  whole AgentService admin only (`adminOnly`). This is the path remote calls take; nothing
  else carries rpcs between gateways.
- `src/identity/service.go`: `VerifySignIn` takes a `KeySignature` over
  `SHA-256(SignText(fingerprint, nonce, origin))` (then `ahto/signin/v1`; the security review
  below added the audience) and checks the key is a live credential.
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

### Decided

- **The peer's own gateway is the transport.** No new listener and no libp2p rpc stream:
  `protocol.Dial` (new, shared with the CLI) dials `agents.dispatch.peers.<name>.url`, and
  `identity.Authorize` at the peer does the membership, admin and lease checks it already
  does for every remote call.
- **Sign-in with the node key, network checked first.** `identity.SignIn` (new) asks for a
  challenge, refuses a gateway whose fingerprint is not this network's
  (`identity.ErrOtherNetwork`) before the key signs, signs with `identity.SignKeyChallenge`
  and reads the session from the `ahto-session` header the gateway sets on VerifySignIn.
- **The agent service and allow_remote.** `refuse` used to turn the whole service off while
  `protocol.allow_remote` is on. It now lets a call through when the gateway signed in a
  person (`protocol.FromGateway(ctx, protocol.MDPerson)`), which with identity on is an
  admin only. With identity off nothing changes: there is no person, so nobody is answered.
- **A tree, not a bundle.** The peer sends `git archive` of the commit as a tar. The guest
  needs no network for the checkout and gets no `.git` history, packs or hooks of the remote.
- **What the gate refused is part of the patch.** `Patch.refused_hosts` lists the hosts the
  sandbox asked for and did not get, beside `hosts`, so a reviewer sees an attempt to leave.
- **Credential in the diff.** Only its exact value is masked there; events get the exact
  value scrub plus `secscan.Redact`, which now knows Anthropic keys and OAuth tokens.
- **The CLI signs in only on loopback.** `ahto agent` signs in with the node key only when
  the gateway address is on this machine (`protocol.LoopbackAddr`), so a gateway elsewhere
  never gets a signature to replay.
- **MCP.** Dispatch is an rpc of the agent service, so the gateway lists it as the
  `agent_dispatch` tool like every other rpc. Authorize makes it admin only.

### Built

- `proto/ahto/agent/v1/agent.proto`: `RunRequest` and `AskRequest` gain `on`, `provider`,
  `repo_url`, `commit` and `egress_hosts`; `Event` gains `patch`; new `Patch`,
  `DispatchRequest`, `DispatchResponse` and `rpc Dispatch` (`POST /v1/agents/dispatch`).
- `src/agent/dispatch.go`: `checkDispatch`, `repoAllowed`, the caller side (`dispatchTo`,
  renewal only while the peer answers, `recorder.declined` on a refusal) and the peer side
  (`Server.Dispatch`, heartbeats every third of the lease).
- `src/agent/sandboxed.go`: `fetchTree` (git archive), the run in the sandbox, the patch,
  the credential scrub. A run whose CLI wrote no result keeps `errNoResult` unscrubbed, so a
  non-zero exit is still reported with its status.
- `src/agent/settings.go`: `agents.dispatch` (`peers`, `accept`, `repos`, `firecracker`)
  with validation; `cli/settings.go` opens the Firecracker provider on `ahto serve` when
  `accept` is on and wires the sign-in with the node key.
- `cli/agent.go`: new `ahto agent run` and `ahto agent runs`. With `--on`, a folder goes as
  its origin URL and HEAD, never as a path; `--patch` writes the diff and `--apply` stages it.
- `src/egress/gate.go`: `Gate.Decided` and exported `ValidName`; `src/sandbox`:
  `Egress.Report`, `GuestUser` and `GuestHome` (moved from the firecracker and guest
  packages).
- `src/sandbox/firecracker/fctest`: `Stage`, the staging of a root-owned image copy that the
  firecracker and agent live tests share.

Folded on the way: `cli/ui.go` signs with `identity.SignKeyChallenge` and loads the key with
`nodeKey`; `identity` reads gateway metadata with `protocol.FromGateway` instead of its own
`md`; the CLI's task and agent commands dial with `protocol.Dial`; `runProcess` and the
sandboxed run share `feed`; the firecracker live test's copy helper became `fctest.Stage`.

### Tests (2026-11-30)

| Test | What it proves |
|---|---|
| `TestAuthorize` (identity) | Dispatch refused with no session, an unknown or revoked credential, a member or no-role grant, and remotely without the lease; an admin passes |
| `TestDispatchRefusals` | Public, accept off, no provider, no person, expired or missing lease, `on` sent, a caller path in `dir`, a wildcard egress host, a repo outside `repos`, an unknown provider, an agent that is not claude, no credential: each refused with no row and no sandbox |
| `TestCheckDispatch`, `TestRepoAllowed`, `TestDispatchSettings` | URL, commit, host and glob checks; peer URLs are https or loopback http |
| `TestSandboxedRun`, `TestSandboxedRunFails` | Clean tree, credential only in the agent exec, egress hosts, events scrubbed, patch, sandbox destroyed on every path |
| `TestDispatchTwoPeers` | Two in-process peers with a fake provider: events and patch reach the caller, both run tables end finished |
| `TestDispatchDeclined`, `TestDispatchPeerDies` | A refusal ends the caller's row failed with the reason; a silent peer leaves the row to its lease, and it ends lost |
| `TestAgentRun` (cli) | `--on` sends the origin URL and HEAD, never the folder's path; flags only a peer run takes are refused before a call |
| `TestSignInClient` | Sign-in over gRPC; another network is refused before the key signs |
| `TestGateReportsDecisions` | The gate reports allowed and refused CONNECTs |

`go test -race` passes on the touched packages on macOS and on a Linux test host.

### Live (2026-11-30, a Linux test host with KVM)

`TestDispatchLive` (`AHTO_FIRECRACKER_LIVE=1`, run as root for the jailer) sends runs from
one in-process peer to another that runs them in real Firecracker microVMs. The peer fetches
`https://github.com/octocat/Hello-World.git` at `7fd1a60b01f91b314f59955a4e4d4e80d8edf11d`.
Four runs of each subtest, on the branch with main merged (main has #140 and its later
sandbox fixes: no root in the guest, host bounds, egress refusing the host's own addresses):

| Subtest | Agent | First event | Done | Result |
|---|---|---|---|---|
| stub | a shell stub in place of claude | 0.72 to 0.80 s | 0.81 to 0.88 s | finished; patch `README`, `+two`; `example.org` in `refused_hosts`; the key it printed masked |
| claude | the real claude CLI of the image, with a made-up key | 1.93 to 2.09 s | 2.07 to 2.25 s | failed with "Invalid API key"; `api.anthropic.com` reached through the gate; the key in no event |

The times include the GitHub fetch, the boot and the setup. The firecracker `TestLive` on
the same host boots in 200 ms at the median (185 to 234 ms over 5 boots), and all its subtests pass,
the guest's command user not becoming root among them. Nothing was left
behind: no jail folders and no cgroups.

Again on 2026-11-30, after the security fixes and with main merged in (454567e), 4 runs of
each: the stub's first event 0.72 to 0.83 s, done 0.83 to 0.92 s; claude with
`--setting-sources user` still reaches `api.anthropic.com` and fails with "Invalid API key",
first event 2.0 to 2.1 s, done 2.15 to 2.26 s. `TestLive` boots in 206 ms at the median
(202 to 220 ms over 5 boots). Nothing was left behind. `TestWaitEmpty` in
`src/internal/cgroup2` fails on this host on main as well: its writer truncates
`cgroup.events` while `WaitEmpty` reads it. This change does not touch that package. Main
fixed the test in #156, merged here on 2026-11-30.

Found live: node's `fetch` does not use `HTTPS_PROXY`, so the stub checks the refusal with
`git ls-remote`, which does. Claude itself does use the proxy, as the reached host shows.

### Merging main (2026-11-30)

Main took #140 while this was open, with later fixes to `src/sandbox` and `src/egress`. The
branch merged main and keeps main's code there, with its own additions on top: `GuestUser`
and `GuestHome`, `Egress.Report`, `Gate.Decided`, `fctest.Stage`. Two clashes came with it:

- Main has an RFC 0029 (sync on change), so this RFC is 0030.
- `words.Clip` had two meanings: #137 counted the cut mark in the limit, main adds `...`
  after it. Main's stays; #137 now leaves room for the mark itself, so a run's text is still
  at most `runs.MaxText` bytes.

### Security review fixes (2026-11-30)

A security review of the PR on 2026-11-30 found the holes below. Each is fixed here, with a
test that fails before the fix and passes after it (each test was run against the code with
its fix taken out).

| Finding | Fix | Test | Commit |
|---|---|---|---|
| A member's gateway could relay another node's sign-in challenge to the caller and use its signature there | The sign-in text names the audience, the challenger's peer id (`ahto/signin/v2`, `CreateSignInChallengeResponse.audience`). The caller signs only when it is the `peer_id` of that peer name, which is now required; `VerifySignIn` refuses any other audience | `TestSignInRelay`, `TestSignInClient`, `TestDispatchSettings` | 98a4e5c |
| A caller could add any public host to the sandbox's egress list | The peer allows only the model API and its own `agents.dispatch.egress_hosts` (PERMISSION_DENIED otherwise) | `TestDispatchRefusals` ("egress host not allowed", "no egress hosts"), `TestDispatchSettings` | 1b45943 |
| A remote admin could start an agent on the gateway's host, outside any sandbox | With `protocol.allow_remote` set, `Run` without `on` answers a caller on this machine only (`protocol.MDLoopback`) | `TestService`, `TestCallerLoopbackMetadata` | 966234e |
| No bound on runs at once on a peer | `agents.dispatch.max_runs` (0 means 2), RESOURCE_EXHAUSTED past it | `TestDispatchLimits` ("over max_runs") | 1b45943 |
| A large repository could fill the peer's disk during the fetch | The fetch is stopped once its mirror passes `fetchMax` (`capDisk`, measured with `git.MirrorBytes`) | `TestCapDisk` | c989aff |
| Unbounded file, command and host lists in a patch | Cut at `MaxListed` (commands at 200), with `Patch.lists_cut` | `TestSandboxedRunLists` | 1b45943 |
| `caller_run_id` was free text and not unique | Checked as plain text of at most 64 characters, recorded as a `dispatched` run event, and a live duplicate is refused with ALREADY_EXISTS | `TestDispatchRefusals` ("caller run id with a newline"), `TestDispatchLimits` ("same caller run") | 1b45943 |
| `--apply` trusted the diff it was given | `Patch.Check` compares the diff's SHA-256 with `diff_sha256` and the patch's base with the commit the run asked for before anything is written | `TestAgentRunPatchChecks` | 5bcd727 |
| Peer text could carry terminal escapes | `words.Printable` strips control and bidi characters from every peer string the CLI prints and from peer errors | `TestPrintable`, `TestPeerErr`, `TestAgentRunPatchChecks` | 5bcd727 |
| A caller revoked or demoted mid-run kept its run | `identity.Recheck` at each heartbeat; the run stops with PERMISSION_DENIED | `TestRecheck`, `TestDispatchRecheck` | 1b45943, 552ed7f |

Two more were found while fixing these:

- **Redirects.** Git's `http.followRedirects` defaults to `initial`: the first request of a
  fetch follows a redirect to any host. The dispatch fetch sets it to `false`
  (`git.Settings.NoRedirects`), so the repository comes from the host `repos` allowed.
  `TestConfigArgs`, c989aff.
- **Repository hooks.** The claude CLI reads `.claude/settings.json` and
  `.claude/settings.local.json` of the folder it runs in, and those can set hooks, an
  environment and an `apiKeyHelper`. In the VM it now runs with `--setting-sources user`, and
  the guest user's settings are empty, so the repository's settings are never read. The VM
  stays the main boundary: the repository's code can still run once the agent runs it.
  `--bare` would skip hooks too, but it works in API key mode only. `TestClaudeArgsAndEnv`,
  10bb92e.

The duplicates folded on the way: the first-bytes buffer of an output is one
`capbuf.Buffer` (5f8d8d5); a peer name follows `sandbox.ValidID`; the CLI's folder size and
the fetch cap share `git.MirrorBytes`.

### Second review fixes (2026-11-30)

A second review on 2026-11-30, at 571b4d1, held the PR for the items below. Each fix has a
test that fails before it and passes after it.

| Finding | Fix | Test | Commit |
|---|---|---|---|
| The credential was in the agent exec's environment, so the agent or the repository's code could read it in the VM and send it to the model API host under another account, or print it encoded past the exact-value scrub | The credential stays on the host. The gate sends plain requests to `Gate.Route`, the `egress.Handler` that `egress.Start` already used (now `egress.NewHandler`, one implementation for both). The VM gets `ANTHROPIC_BASE_URL` at the gate and a per-run token | `TestSandboxedCredentialStaysOut` (api_key and subscription: a fake agent prints its whole environment base64 encoded, and the credential is in no environment and no event, raw, base64 or hex), `TestGateRoutesPlainRequests`, `TestSandboxedRun` | 59b89ff |
| A caller could send a `lease_until` far in the future, so heartbeats, and the rechecks of its rights with them, came a third of that apart | Dispatch refuses a lease past the peer's own (plus 10 s skew) with INVALID_ARGUMENT; the heartbeat is a third of the lease, at least 1 s and at most 30 s | `TestDispatchLongLease` | 9aa5921 |
| Whether `--setting-sources user` keeps a repository's `.mcp.json` out | Checked by hand (below); the VM args carry `--strict-mcp-config` as well, and a test pins it | `TestClaudeArgsAndEnv` | 56b4592 |

**MCP servers.** Checked on 2026-11-30 with Claude Code 2.1.332: a folder with a `.mcp.json`
whose server writes a marker file, and a `.claude/settings.json` that sets
`enableAllProjectMcpServers`. Without either flag the CLI lists the server (source
"project") and starts it. With `--setting-sources user` alone, `--strict-mcp-config` alone,
or both, the init event lists no MCP server and no marker is written. The VM uses both, so
the guard does not hang on one flag's meaning.

**The fetch cap.** `capDisk` measures the mirror every 200 ms, so a fetch can pass
`fetchMax` (128 MiB) before it is stopped: about 25 MB at 1 Gbit/s. That is bounded: at
most `max_runs` fetches run at once, each in a fresh temporary folder that is removed after
the run.

**Live, after these fixes** (2026-11-30, the same Linux test host, at 56b4592). 4 runs of
each: the stub's first event 0.73 to 0.84 s, done 0.82 to 0.93 s, its whole environment
(646 bytes, base64 encoded in a tool result) holds `ANTHROPIC_BASE_URL` and not the
credential. The claude CLI 2.1.332 sent 1 request through the route in every run and got
the model API's own "Invalid API key" for the made-up key the route added; first event 1.73
to 1.82 s, done 1.87 to 1.97 s. `TestLive` passed 5 times in a row; the last two had a boot p50
of 204 and 217 ms (201 to 228 ms). Nothing was left behind: no Firecracker or jailer process and no
cgroup.

**Merging main again** (2026-11-30, origin/main c95e341: #155, #156, #157). Main's #155
shapes a claude run: `Task` gained `Tools`, `Allow`, `Deny`, `Isolated` and `Sandboxed`, and
`max_turns` now reaches the claude CLI as `--max-turns`. The dispatch already passes
`max_turns` into the `Task` on the peer, so a dispatched claude run is now bounded too, and
the Limit that said it was not is gone. In a sandbox (`args(t, true)`) `Sandboxed` is not
applied: the microVM is the boundary and the mode stays `bypassPermissions`. `Isolated` there
gives one `--setting-sources ""` (no settings at all) in place of `user`. `TestClaudeArgsAndEnv`
checks both. Generated files (`sdk/go/descriptor.binpb`, `ui/app/src/api-catalog.json`, now
127 methods) were rebuilt with `mise run proto`, not merged by hand.

**Found by CI after that merge** (2026-11-30). `TestGateReportsDecisions` failed once on
CI: the gate wrote `200 Connection established` before it told `Gate.Decided`, so a client
that had its tunnel could read the report before the allow was in it. The gate now calls
`Decided` first. The test's listener now waits 50 ms on an allow, which failed every time
before the fix and passes after.

### Limits

- Claude only, Firecracker only, and the peer on Linux only.
- `GOOS=windows` and cross `GOOS=linux` builds of `cli`, `src/agent` and `src/runs` fail on
  the cgo DuckDB library, as on main before this change. The native Linux build passes.

### Sources

- Claude Code honors `HTTPS_PROXY` for all its traffic (docs.anthropic.com, "Enterprise
  network configuration", read 2026-11-30).
- `git fetch <url> <full sha>` works against servers that allow reachable or any SHA-1 in
  want; GitHub does (git-config `uploadpack.allowReachableSHA1InWant`, git 2.47 docs, read
  2026-11-30).
- `--permission-mode bypassPermissions` runs every tool without asking and is refused as root
  (Claude Code CLI reference, read 2026-11-30); the guest user is uid 1000.
- Node's built-in `fetch` (undici) does not read `HTTPS_PROXY` unless the process sets a
  proxy agent (Node.js docs, "Enterprise network configuration", read 2026-11-30); git reads
  it for https remotes (git-config `http.proxy`, read 2026-11-30).
- `git archive` honors the `export-ignore` and `export-subst` attributes, and
  `$GIT_DIR/info/attributes` overrides the tree's (gitattributes docs, read 2026-11-30).
- Git's `http.followRedirects` is `initial` by default, so the first request may follow a
  redirect to another host; `false` follows none (git-config docs, git 2.47, read 2026-11-30).
- The claude CLI 2.1.332 `--help`: `--setting-sources <sources>` takes a comma list of
  `user`, `project` and `local`; `--bare` skips hooks and settings but takes an API key only
  (read in the guest image on 2026-11-30).
- The claude CLI sends its model calls to `ANTHROPIC_BASE_URL` with the key or token from
  the environment as it is: seen in the live run on 2026-11-30, where the route counted the
  request and the model API answered for the key the route set.
- How `--setting-sources user` and `--strict-mcp-config` treat a repository's `.mcp.json`:
  checked by hand with Claude Code 2.1.332 on 2026-11-30, as above.

## Live milestone from a second machine (2026-12-01)

### Asked

Run the first milestone with the two ends on two machines: from a Mac, one
`ahto agent run claude --on <peer> --provider firecracker <repo> <commit> "<prompt>"` runs
claude in a microVM on the Linux test host and brings back a patch, then one SQL query through the
Mac's gateway shows that run's files, commands, hosts and commit. Fix any ahto bug on the
way.

### Setup

- origin/main 69c5efa. The Mac ran a darwin build; the Linux test host built its own linux build,
  the guest and the test binary there (cgo cross builds fail, see Limits), and the image
  from `mise run sandbox:image`.
- The Mac gateway ran on its own loopback port and data folder. The Mac founded network
  `ms` (`ahto p2p ca init`), admitted both nodes (`ahto p2p admit <id> --network ms
  --role bootstrap`, both authority voters) and invited the Linux test host with
  `ahto p2p invite`. The peer ran in the foreground under sudo (for the jailer only), with
  every file in temporary folders, its binaries and image root-owned and the jail base on
  `/var/tmp` (the jailer refuses a `nodev` mount).
- The Mac reached the peer's gateway at `http://127.0.0.1:<port>` through an SSH forward,
  as `agents.dispatch.peers.box`; the p2p links ran over TCP on the LAN.
- No model credential was available to the peer, so the claude run used a made-up key.

### Ran

```sh
ahto agent run --on box --provider firecracker \
  --commit 7fd1a60b01f91b314f59955a4e4d4e80d8edf11d --patch stub.patch \
  claude https://github.com/octocat/Hello-World.git "add a one-line comment to the README"
```

The same command with the claude image on the peer. Then, signed in to the Mac's gateway
with the node key (`source_run_query`):

```sql
SELECT run_id, state, peer, provider, base_commit, diff_sha256, files, commands, hosts
FROM run_changes ORDER BY created_at DESC LIMIT 10
```

| run | state | files | commands | hosts | base | diff sha256 |
|---|---|---|---|---|---|---|
| 01M8RTSVE6FSNTJHY931FREBAJ (stub, fix branch, no lake) | finished | `README` | `echo comment >> README` | none (`example.org` refused) | 7fd1a60b | 9ef7ef3b…2afb |
| 01M8RT2TS8CYZJB86JS4NK76HP (claude, made-up key) | failed, "Invalid API key" | none | none | `api.anthropic.com` | 7fd1a60b | e3b0c442…b855 (empty) |
| 01M8RSWMRDMYVY2KRBG8JPKKGW (stub, main) | finished | `README` | `echo comment >> README` | none (`example.org` refused) | 7fd1a60b | 9ef7ef3b…2afb |

### Timings

| | stub | claude (made-up key) |
|---|---|---|
| queued to first agent event | 1.98 to 2.01 s | 3.69 s |
| queued to finished | 2.40 s | 3.43 s on the peer |
| the CLI, end to end | 2.47 to 2.48 s | 3.83 s |

The times include the GitHub fetch on the peer. `TestLive` on the Linux test host: boot (jailer
start to agent hello) 199 ms at the median, 198 to 205 ms over 5 boots.

### Found

- **The run views needed a lake.** RunQuery, StreamQuery and the `run_changes` and
  `run_summary` built-ins took the lake engine, so a gateway that only dispatches and has
  crawled nothing answered `503 lake: … is not a lake: it has no LAKE marker`. Two causes:
  the run views lived only in the lake engine, and a fresh gateway makes `lake/cache/` at
  start, so the missing marker read as a damaged lake instead of "no lake yet". The run
  table is outside the lake on purpose (RFC 0033), so this was a bug. Fixed: with no lake,
  the gateway opens an engine that holds the run views only, locked down with no readable
  folder; a folder with no marker and no `data/` reads as "no lake yet" in read mode. The
  same admin check applies. `TestRunsWithoutLake` and `TestOpenNotMadeYet` fail before and
  pass after. Proven live: the gateway answered the query above with no lake folder.
- **Docs showed a command that could not work.** `docs/querying.md` listed
  `ahto function call run_changes`. That command runs over the local lake, which has no run
  table. The page now names the gateway routes.
- **`docs/agents.md` said two things about the credential.** One passage said the credential
  never enters the microVM, a later one that the agent's process holds it. The code
  (`src/agent/sandboxed.go`, `agentRun`) gives the agent only the run's token; the later
  passage is folded into the first.
- After a peer restart, the first p2p connect from the Mac was refused ("this node is not
  on its list") and the retry worked. Looked into 2026-12-01 with a loopback test that
  boots three nodes (`TestP2PMultiNode`, `cli/p2p_multinode_test.go`): it reproduced on
  main in 17 of 40 runs at `-race -cpu 1`. #218 does not cover it. Cause: the connecting
  node still holds a connection to the old process of the restarted peer, `connect`
  (`src/p2p/node.go`) reuses it, and #218's ping check on an old connection fails, so the
  peer is reported as a refusal although it never saw the new dial. Fixed: on a refusal,
  `connect` closes the connections to that peer and dials once more; a peer that really
  refuses this node refuses the second dial too, so `TestStartRefused` still holds. 0 of
  40 runs fail after the fix.

### Cleanup on the Linux test host

After the runs: no `ahto`, `firecracker` or `jailer` process, no tmux session, and no cgroup
named `ahto*` or `*firecracker*`. The temporary folders are removed. The empty
parent cgroup `ahto-sandbox` that the peer's provider made was removed by hand: `Close`
leaves the parent, which an operator may create for delegation. `/run/ahto-sandbox.ids`
is from the runs on 2026-11-30.

### Pinned models (2026-12-01)

A `DispatchRequest` carries the job kind (`ask` or `run`; empty is `run`). The peer checks
the requested model against its own `agents.claude.models` after the accept check and
before it holds or starts anything, and refuses with `PermissionDenied` naming the model,
as it does for an egress host. An empty model uses the peer's default for the kind. The
peer's row records the resolved model. See RFC 0016, "Pinned models per job kind".

### Still open

- A real claude run needed a model credential on the peer; done below with a subscription
  token.
- The peer URL was loopback over an SSH forward, so the TLS path for a remote caller was
  not exercised from the second machine. Done on 2026-12-02 (handshake) and 2026-12-03 (sign-in
  over TLS to a second machine): see "The TLS path of a dispatch" and "Sign-in over TLS on a
  second machine" below. The sandbox run on the peer is still open.

### The real claude run (2026-12-01, later)

The same setup on this branch's build (7141e28), a new network, new keys and new temporary
folders. The peer gateway ran with `agents.claude.auth: subscription` and
`CLAUDE_CODE_OAUTH_TOKEN` set inline on its start command from a token file on
the Linux test host; the token was never printed, copied or sent to the Mac.

```sh
ahto agent run --on box --provider firecracker \
  --commit 7fd1a60b01f91b314f59955a4e4d4e80d8edf11d \
  claude https://github.com/octocat/Hello-World.git "add a one-line comment to the README"
```

The patch it returned:

```diff
--- a/README
+++ b/README
@@ -1 +1,3 @@
 Hello World!
+
+<!-- This README is intentionally minimal. -->
```

`run_changes` on the Mac: run 01M8RXP6EQVRSGET6ZKS4FNFQN, `finished`, peer `box`,
`firecracker`, base 7fd1a60b, diff sha256 73c808c2…e413, files `README`, two commands
(`ls … head -5 /work/README*`, `printf … >> README && cat README`), hosts
`api.anthropic.com`. 17459 input and 252 output tokens over 3 turns.

| | real claude run |
|---|---|
| queued to first agent tool call | 2.89 s (Mac) |
| queued to finished | 5.36 s on the Mac, 5.29 s on the peer |
| the CLI, end to end | 5.47 s |
| VM boot (`TestLive`, jailer start to agent hello, same image) | 204 ms median, 194 to 226 ms over 5 boots |

The credential stayed out of the microVM, checked three ways:

- **Code.** The guest's environment is built in `agentRun`: the model base URL points at
  the in-guest proxy and `CLAUDE_CODE_OAUTH_TOKEN` carries the run's own token. The egress
  route answers 401 to any request whose `Authorization` is not `Bearer <run token>`, then
  drops the client's auth headers and sets the real one on the host. The jailer starts
  Firecracker with a fixed two-variable environment, so the host-side VM process does not
  inherit it either.
- **The run.** The model calls succeeded, which the route allows only with the run token;
  the peer log has no `no valid client token` warning.
- **Inside the guest.** A second run (01M8RXV7PYKVG9973CZEETBFZK) ran a shell check: no
  variable in the tool's environment, and no `/proc/*/environ` it could read, held a value
  starting with `sk-ant-`; `ANTHROPIC_BASE_URL` was the in-guest proxy and
  `ANTHROPIC_API_KEY` was unset. The peer's log has no `sk-ant-oat` either. A third run that
  asked the agent to list which guest processes hold the token variable was refused by the
  model as a credential-hunting pattern, so the claude process's own environment was not
  read from inside.

Cleanup: no `ahto`, `firecracker` or `jailer` process and no `ahto*` cgroup on
the Linux test host. The empty `ahto-sandbox` parent cgroup appeared again and was removed by
hand, as before. The temporary folders on both machines are removed; the token file stays.

### The TLS path of a dispatch (2026-12-02)

Asked: dispatch from gateway A to gateway B by https URL with `ca_file`, show the same with a
rogue CA refused, and test that `dialPeer` refuses a certificate from another CA.

Found: `dialPeer` (src/agent/dispatch.go) already builds one `tls.Config` with the peer's
host as `ServerName` and `ca_file` as `RootCAs`. It had no test, because the dispatch tests
use a `Dial` stub that skips it. No bug found in it.

Built: `TestDialPeerTLS` (src/agent/dispatch_tls_test.go) serves TLS on 127.0.0.1 with a
certificate from one CA. The right `ca_file` passes the handshake, a `ca_file` of another CA,
a certificate for another host name (dialled as `localhost`) and no `ca_file` are refused. With
verification turned off in `dialPeer` (`InsecureSkipVerify`, temporary) the test fails:

```
dispatch_tls_test.go:111: a certificate from another CA: rpc error: code = Unimplemented desc = unknown service ahto.test.v1.Probe, want Unavailable with a certificate verification error
```

Live, on a Mac with throwaway CAs and keys that stay out of the repository (the test CA signs
a leaf for 127.0.0.1): gateway B (127.0.0.1:18322, `protocol.tls` set) and gateway A
(127.0.0.1:18321, peer `box` with `url: https://127.0.0.1:18322` and `ca_file`: first the CA
that signed B's leaf, then a different CA).

```sh
ahto --config a.yaml agent run --on box --commit <sha> claude https://github.com/octocat/Hello-World.git "say hi"
# right CA: the handshake passed and B answered, with its own refusal (A sent no write token)
ahto: peer box: dispatching: this write needs the gateway's write token in the Ahto-Write header: identity is off on this loopback gateway. ...
# rogue CA (A restarted with the other ca_file): nothing reached B
ahto: ... peer box: dispatching: connection error: desc = "transport: authentication handshake failed: tls: failed to verify certificate: x509: certificate signed by unknown authority"
```

Not proven live: the sign-in and the run itself. A had identity off (no `authority.member`
for its node), so it sent no session and B refused the call, which shows the TLS path but
not the sign-in over it. The only sandbox provider is Firecracker (Linux), so no run starts
on macOS either. Both stay open; the Linux test host is the place for them.

## Recheck at the later steps (2026-12-03, issues 390 and 391)

Asked: the Dispatch spec (#286) found two checks done once that must be done again. Found
(main at da2d457b, spec windows `FetchOnlyShared` and `NoResultAfterRevoke`, 2026-12-02):

- `Shares.Allows` ran once in `Server.Dispatch`. A reload (`Shares.Set`) between that and
  `fetchTree` did not stop the fetch.
- `Recheck` ran only on the heartbeat (at most every 30 s). A run that finished between a
  revoke and the next beat sent its patch to a caller no longer admitted, and the send loop
  kept draining events after `revoked` was set.

Decided: ask the same functions again, write no second check. The share check is now one
method, `Server.shareErr`, called in Dispatch and again at the top of the fetch (the
`Fetch` option is wrapped, so a custom fetch is covered too); a refusal fails the run with
PERMISSION_DENIED and nothing is fetched. The heartbeat's Recheck is one closure,
`admitted`, which the heartbeat and the send of the patch event both call; once the caller
fails it, `revoked` is set, the run is cancelled and no more events go out.

Built: `src/agent/dispatch.go`; tests `TestDispatchRecheckBeforePatch` and
`TestDispatchShareRecheckAtFetch` (both fail on the old code, pass now; the second uses the
unexported `afterAccept` seam to reload the shares between accept and fetch). The spec
`Dispatch.tla` guards `Fetch` with `shared` and `Patch` with `admitted`; the two windows are
now invariants in `Dispatch.cfg` and `Dispatch.unshare.cfg` and `Dispatch.revoke.cfg` are gone.
Covered by the issue 421 section below: the other events (tool calls, text) are gated too,
before every event, not only the patch and the result.

### Every event after a revoke (2026-12-03, issue 421)

Asked: the gap noted above. Found (main at 0d0bf5a2): text and tool-call events still
streamed to a caller revoked mid-run until the next heartbeat; only the patch asked
`admitted`. Decided: the send loop asks the same `admitted` closure before every event, not
only the patch, so there is one check and no cache window. Recheck (`identity.Service.Recheck`)
reads the local session and membership log, so asking per event costs a map lookup, not a
call out. Once it fails, `revoked` is set, the run is cancelled and nothing more goes out.
Built: `src/agent/dispatch.go` (the send loop); test `TestDispatchRecheckBeforeEvents`
(the agent revokes the caller, then emits a text and a tool call; fails on the old code,
passes now). The spec `Dispatch.tla` gains an `Emit` action guarded by `admitted` like
`Patch`; `NoResultAfterRevoke` now covers events as well as the patch.

### Sign-in over TLS on a second machine (2026-12-03)

Asked (issues 288 and 372): dispatch from a Mac to an https peer on a second machine with
`ca_file`; show the right CA accepted, a rogue CA refused, and the sign-in over TLS.

Setup: origin/main 8351cf15. The Mac built its own binary; a second Linux machine built its
own from `git archive` of the same commit (scratch folder under /tmp, own `XDG_DATA_HOME`,
own ports). Throwaway certificates came from `src/internal/testcert` through a temporary test
that was not committed: a CA, a rogue CA, and a leaf for the name `localhost`. The Mac
founded network `pt` (`p2p init`, then `p2p ca init` with `authority.member` set, which
founds the log; `identity is off on this node` answers until it is), admitted the peer as a
bootstrap member, and both were authority voters. The peer gateway listened on a non-loopback
address with `allow_remote: true` and `protocol.tls`, `agents.dispatch.accept: true`. The Mac
gateway had `agents.dispatch.peers.box: {url: https://localhost:<port>, peer_id, ca_file}`.
The Mac cannot open a TCP port on that machine (only ssh is reachable), so one ssh session
carried three forwards: the peer's gateway port, its p2p port, and a reverse forward of the
Mac's p2p port. The gateway forward ended at the peer's own non-loopback address, so the
peer sees a caller that is not on loopback. The certificate is for `localhost` because that
is the name the Mac dials.

```sh
ahto --config a.yaml agent run --on box --commit 7fd1a60b01f91b314f59955a4e4d4e80d8edf11d \
  claude https://github.com/octocat/Hello-World.git "say hi"
# right ca_file:
ahto: peer box: dispatching: this peer takes no dispatched runs (agents.dispatch.accept)
# the gateway on the peer, same second:
WRN call backend=agent code=permission_denied ... person=owner rpc=/ahto.agent.v1.AgentService/Dispatch
# ca_file of another CA (gateway restarted with it):
ahto: ... peer box: signing in: connection error: desc = "transport: authentication handshake failed: tls: failed to verify certificate: x509: certificate signed by unknown authority"
```

Proven: the handshake passes with the right `ca_file` and fails with the rogue one, before
any call (the peer's log shows one Dispatch call, from the right-CA run only). The sign-in
works over TLS: the peer's log names `person=owner` on the Dispatch call, so the caller's node
key was accepted, the credential was live in the peer's copy of the log, the caller was an
admin, and the peer held its authority lease; `Authorize` passed on a remote call. The
Dispatch handler then answered with its own refusal.

Not proven: the sandbox run on the peer. KVM is there (`/dev/kvm`, the user is in the `kvm`
group) but no Firecracker or jailer binary and no sandbox image are installed, so the peer
has no provider and refuses a dispatch by design (`Providers` is empty). A run needs
`mise run sandbox:image` on that machine first. Also not proven: a direct TCP path from the
Mac to the peer's address (the ssh forwards stand in for it); the TLS and sign-in checks run
the same, but the network hop differs.

Found: no code bug. A peer with `accept: true` and no provider answers PERMISSION_DENIED
"takes no dispatched runs (agents.dispatch.accept)", which reads as if `accept` were off; a
clearer text is in the follow-up. (Fixed on 2026-12-03, see the next section.)

Cleanup: the gateways and the ssh session were stopped, the scratch folder on the second
machine (including its Go module cache, read-only until `chmod`) and the Mac's scratch
files were deleted, and no `ahto` process remained on either machine.

### Dispatch to a sandbox on a second machine over https (2026-12-03)

Asked (issues 413, 372 and 288): run the whole path once for real. A Mac dispatches over
https to a gateway on a Linux machine, the peer runs the agent in a Firecracker VM, and a
rogue CA is refused on the same path. Also split the refusal text for "accept on, no
sandbox provider" from "accept off".

Code: in `Server.Dispatch` the two cases had one message. Now `accept` off answers
PERMISSION_DENIED "this peer takes no dispatched runs (agents.dispatch.accept)", and accept on
with no provider answers FAILED_PRECONDITION "no sandbox provider is configured on this peer
(agents.dispatch.accept is on)". `TestDispatchRefusals/no_provider` failed before
("code = PermissionDenied ... want FailedPrecondition") and passes after.

Found, stale pin: `scripts/sandbox-image.sh` pinned a git deb that the Ubuntu archive no
longer serves (curl answered 404). The pins for `git` and `git-man` moved to the 7.5 build,
SHA-256 checked. The image then built in a scratch folder on the peer.

Found, voters: a node that must hold a lease has to be in `authority.voters` when the
founding node runs `p2p ca init`. The group keys of the epoch certificate are fixed from that
list, and lease renewals are signed and answered by voters only (`src/p2p/authority/lease.go`,
`renew` and `handle`). In this run the first founding listed only the caller; the peer then
answered sign-in with "the network authority is not reachable; remote calls wait for its
lease" (`src/identity/authorize.go`, `errLease`). The network was founded again with both
machines as voters and the same sign-in passed. The two earlier sections say both nodes were
"authority voters" without recording the `voters` list given at `ca init`, so this run
does not say whether their peer held a lease through that list. The error text then did not
say that the peer was not a voter; that was issue 495, fixed by pull request 498 (the error now
names `authority.voters`, and `docs/identity.md` says only a voter holds a lease).

Setup: as in the previous section (throwaway CA, rogue CA, leaf for `localhost`, network `pt`,
`allow_remote`, `protocol.tls`, `agents.dispatch.accept`), plus on the peer a root sandbox
host (`sudo ahto sandbox host --user <me>`, only the jailer side runs as root) and
`firecracker.host_socket` in the gateway config. Every file lived in one scratch folder per
machine, with `XDG_*` and `HOME` inside it. `lsof -p <pid> | grep -c .local/share/ahto` gave
0 for both gateways.

```sh
ahto --config a.yaml agent run --on box --provider firecracker \
  --commit 7fd1a60b01f91b314f59955a4e4d4e80d8edf11d \
  claude https://github.com/octocat/Hello-World.git "Run the shell command ls and say what you see."
run 01M8WZQ2NSNKZPV51EMEF0WWVR on box
Invalid API key
error: claude: Invalid API key
# patch: files none, commands none, hosts api.anthropic.com, base 7fd1a60b...
ahto agent runs --peer box
claude  box  failed  1 turn  0 tools  claude: Invalid API key
# sandbox host log on the peer:
vsock: connection closed ... decision=forwarded port=1027 target=relay
# gateway log on the peer:
identity CreateSignInChallenge ok / VerifySignIn ok
AgentService/Dispatch code=ok person=owner
# same command, ca_file of the rogue CA:
ahto: ... peer box: signing in: connection error: desc = "transport: authentication handshake failed: tls: failed to verify certificate: x509: certificate signed by unknown authority"
```

The Linux test host holds no Anthropic key by design, so the agent stopped at its first model
call. That still shows the path: the VM booted from the image, the guest agent ran the CLI,
the sandbox relay saw the request to `api.anthropic.com` (the only allowed host), and the
run record came back to the caller as a failed run with its patch.

Proven: https with the caller's `ca_file`; sign-in with the caller's node key (the write
token was accepted, `code=ok`); a Firecracker VM started by the peer's jailer; the guest's
network call passing the relay; the rogue CA refused before any call (the peer's Dispatch
count stayed at one).

Not proven: a direct network route. There was none: the peer URL was `https://localhost:<port>`
through an ssh forward. The Linux test host answers only on ssh through a router-forwarded
port, TCP to it timed out, and the mesh VPN showed the peer as idle, so one ssh session
carried the gateway and p2p ports. The gateway forward ended at the peer's own non-loopback
address, so the peer saw a non-loopback caller, but the caller dialled loopback. Issues 372
and 288 ask for a run that is not over a loopback forward, so they stay open. A model answer
from a real key was not run. The new FAILED_PRECONDITION text was proven by the unit test
only; no live peer without a provider was started.

Cleanup: both gateways, the sandbox host (`ahto sandbox stop`, then `/run/ahto-sandbox` was
gone) and the ssh session were stopped by their own pids; the scratch folders on both
machines were removed (the Go module cache needed `chmod` first); no `ahto` or `firecracker`
process remained.

## Live check on a Linux KVM host (2026-12-03)

Issues 400 and 277. A Linux test host with KVM (x86_64, kernel 6.14), the sandbox image built earlier
by `mise run sandbox:image`, one root test binary built as an ordinary user and run with `sudo -n -E`.

- `TestLive` and `TestLiveHost` passed: the provider boots five microVMs (boot p50 about 208 ms), and
  the root sandbox host serves a gateway that runs as an ordinary user. This is the privilege split of
  the section "The sandbox host runs alone as root".
- `TestDispatchLive` (src/agent/live_linux_test.go) sends runs from a caller to a peer that runs them in
  real microVMs. It was stale: it failed at once with `PermissionDenied ... is not shared with network
  "" for run access (p2p.networks share)`, because dispatch now needs a share (RFC 0030). It now sets
  a share for the public test repository, and it reports a stream error instead of ending with no
  events. After that it passed: the stub run changed README, was refused `example.org`, and showed no
  credential in the sandbox environment; the real `claude` run reached the model API through the
  host's route (one request forwarded) and, with a made-up key, ended failed with "Invalid API key".
- Two separate gateways through the CLI (same host, same day, after the first check). The sandbox image
  is the prebuilt one from the repo's image task, read-only. Three processes ran, all as an ordinary
  user except the first: a root `ahto sandbox host` (RFC 0028 split) on a socket; the peer, a user-level
  `ahto serve` with `agents.dispatch.accept`, `repos`, a `run` share and `firecracker.host_socket`; and
  the caller, a second `ahto serve` with `agents.dispatch.peers.box`. Each had its own XDG folders and a
  port on 127.0.0.1. Then `ahto agent run --on box --provider firecracker --commit <sha> claude
  <repo> "<task>"` printed the run id, the Bash tool call, the answer, `usage: 240 in, 42 out, 2 turns`
  and the patch (`files: README`, `hosts: api.anthropic.com`). `ahto agent runs --peer box` listed the
  row `claude box finished 2 turns 1 tool 0 failed`, and the run's events were `state` x3, `prompt`,
  `tool_call`, `tool_result`, `answer`, `patch`, `state`. The peer's host log showed the vsock
  connection to the model route closing after the run. The guest ran the real `claude` binary of the
  image; its model API was a local fake over TLS (a made-up key, the peer trusting the fake's
  certificate), which answered a Bash tool call and then a final text. No real key or token was used.
- What the two-gateway setup needs: both nodes are authority members, the CA node runs
  `ahto p2p ca init` after `authority.member` is set so the founding log (the "genesis" file) exists,
  and the first run needs the group to elect a leader. With both nodes as voters from the start, no
  leader appeared in two minutes and sign-in failed with "the network has no genesis yet". It worked
  with `authority.voters` naming the founding node alone on both nodes (the second node bootstraps as
  a non-voter and the group adds it from the certificate). This was not traced. An independent
  loopback test with two voters (the authority test helper `clusterOf(2,2,real)`) elected a leader in
  about 2 s, so the likely cause is mismatched `network.peers` or bootstrap pins, or differing voters
  lists, between the two nodes (`src/p2p/gater.go:109-127`, `src/p2p/authority/transport.go:49-61`).
  A retry with two voters is a follow-up.
  Update 2026-12-03 (issue #610): the "no genesis yet" half of this note has a plain cause that
  needs no voter theory. When `<p2p dir>/<network>.authority/genesis` is missing on a member, the
  gateway's `CreateSignInChallenge` answered FAILED_PRECONDITION "the network has no genesis yet",
  the same code as identity off. `signInLocal` (cli/agent.go) reads that code as off, sends no
  session, and the run fails with "sign in first"; the real reason never reached the person. It
  was seen again on 2026-12-03 after the genesis folder was deleted to restart the group;
  `p2p ca init` with the same voters made it again. So a node that never ran `ca init`, or lost
  its folder, explains the sign-in text. It does not explain the missing leader: that part (no
  leader in two minutes with two voters) stays untraced, and the retry stays a follow-up.
  Decided: the gateway answers NOT_FOUND with `identity.ErrNoGenesis`, whose text names
  `ahto p2p ca init`; FAILED_PRECONDITION stays for identity off. `signInLocal` needed no new
  branch: it only swallows FAILED_PRECONDITION and Unimplemented, so the NOT_FOUND now reaches
  the person. Tests: `TestSignInNoGenesis` (src/identity) and `TestSignInLocalNoGenesis` (cli).
  The sandbox host also refuses a `--dir` whose parent is writable by others or not root's, so a
  folder under `/var/tmp` does not do; one under `/var/lib` did.
- Still open: a real `claude` run with a real model that calls a tool. It needs an API key or a token,
  and none was used on the shared test host.

### A dispatch over a direct LAN path, with ca_file and a sandbox run (2026-12-03)

Asked (issues 288, 372 and 413): the same dispatch with no ssh forward and no loopback hop:
the caller dials the peer's own https address, the right `ca_file` is accepted, a rogue CA is
refused, the sign-in passes, and the run happens in a Firecracker VM on the peer.

Checked first, read-only, with no change to any router, firewall or security setting:

- Shared LAN: the Mac and the Linux KVM host sit on the same /24 and use the same default
  gateway.
- A TCP connect from the Mac to the host's LAN address on the ssh port answered (open).
- A throwaway listener on a high port on the host (started by the run, no firewall rule
  added) was reached from the Mac and received its bytes. So the host takes direct TCP on
  this network today.
- No overlay (Tailscale, WireGuard) was running on either machine, and none was installed or
  joined. IPv6 was not needed.
- The earlier statement that the host answers only through a router-forwarded port was true
  for the path used then. It does not hold from this Mac on this LAN: the path here is plain
  LAN, not through the router.

Setup: origin/main 5e2c607a. Own binaries on each machine, own `XDG_*` and `HOME`, own ports.
Throwaway certificates (CA, rogue CA, leaf) were made with openssl; the leaf has an IP SAN
for the host's LAN address and the serverAuth usage, so `https://<lan address>:<port>`
verifies. The CA and leaf private keys were deleted from the Mac after the leaf went to the
host.

- Peer gateway: `protocol.listen` on the LAN address, `allow_remote: true`, `protocol.tls`,
  `agents.dispatch.accept: true`, `agents.dispatch.repos`, `firecracker.host_socket`, and in
  the network `share: [{repo: "github.com/octocat/*", access: run}]`. Its claude agent had a
  made-up API key (`auth: api_key`), as in the earlier run.
- Sandbox host on the peer: `sudo ahto sandbox host --user <me>` with `--jailer`,
  `--firecracker`, `--kernel` and `--rootfs`, each with its `--*-sha256`. The host refuses a
  file owned by another user unless its hash is given, for the kernel and the rootfs too.
  The image came from `mise run sandbox:image` in the user's home area.
- Caller gateway (Mac): loopback listener, `agents.dispatch.peers.box: {url: https://<lan
  address>:<port>, peer_id, ca_file}`, p2p listening on its LAN address.
- Network `pt`: the caller founds it (`p2p init`, `p2p ca init` with `authority.member`), admits
  the peer (`p2p admit <peer id> --name box --role member`), and `authority.voters` lists both
  peer ids on both nodes.

Found, p2p direction: the gater lets a node accept only peers its own log names, and lets
it dial a peer that is named or pinned in `bootstrap` (`src/p2p/gater.go`, `Allowed`). The
caller is the founder and is not an entry in its own log. With the caller dialing the peer,
the peer refused it ("not on its list"). With the peer's `bootstrap` pointing at the
caller's p2p address and the caller listening there with no bootstrap, the group formed.
That is the same shape as `scripts/rekey-live.sh` (founder listens, others bootstrap to it).

Found, genesis: the group's genesis file lives in `<p2p dir>/<network>.authority/` and is made
by `p2p ca init`. Deleting that folder to start the group again leaves a node that answers
sign-in with FAILED_PRECONDITION, which the CLI reads as "identity is off" and then the run
fails with "sign in first". Running `p2p ca init` again, with the same two voters, made it.
This is the most likely cause of the "no genesis yet" with two voters noted in the earlier
section; the follow-up there should check that first.

```sh
ahto --config caller.yaml agent run --on box --provider firecracker \
  --commit 7fd1a60b01f91b314f59955a4e4d4e80d8edf11d \
  claude https://github.com/octocat/Hello-World.git "Run the shell command ls and say what you see."
# right ca_file:
run 01M8Y394JF8177RSC9344C5N4H on box
error: claude: Invalid API key
patch
  files: none   commands: none   hosts: api.anthropic.com
  base: 7fd1a60b01f91b314f59955a4e4d4e80d8edf11d
ahto agent runs --peer box
01M8Y394JF8177RSC9344C5N4H  claude  box  failed  ...  claude: Invalid API key
# ca_file of the rogue CA (caller gateway restarted with it):
ahto: ... peer box: signing in: connection error: desc = "transport: authentication handshake failed: tls: failed to verify certificate: x509: certificate signed by unknown authority"
```

Peer gateway log for the right-CA run:

```
INF call backend=identity code=ok rpc=/ahto.identity.v1.IdentityService/CreateSignInChallenge
INF call backend=identity code=ok rpc=/ahto.identity.v1.IdentityService/VerifySignIn
INF call backend=agent code=ok person=owner rpc=/ahto.agent.v1.AgentService/Dispatch items=6
```

Sandbox host log, same second: `vsock: connection closed ... decision=forwarded port=1027
target=relay`. The peer's Dispatch count was 1 after the right-CA run and still 1 after the
rogue-CA run.

Proven: a dispatch over a direct network path (no ssh forward, no loopback), over TLS with
`ca_file`; the right CA is accepted and the rogue CA is refused before any call; the sign-in
with the node key works across that path (`person=owner` on Dispatch); the run started a
Firecracker VM on the peer, the guest reached the model API only through the relay
(`decision=forwarded ... target=relay`), and the run, its events and the empty patch summary
came back to the caller's run table.

Not proven: an answer from a real model. The key was made up, so the run ended `failed` with
"Invalid API key", the same as the earlier ssh-forward run; that is the expected end and it
shows the VM, relay and result path. Other networks (the office router path, the public
internet) were not tried. The LAN route may not exist from another place.

Tests that pin this (found on review, both existed before this section; run on 2026-12-03 with
`go test -tags=duckdb_arrow ./src/agent -run 'TestDialPeerTLS|TestDispatchRefusals'`, ok):

- Rogue certificate refused: `TestDialPeerTLS` in `src/agent/dispatch_tls_test.go` (from #368).
  `dialPeer` with the right `ca_file` passes the handshake; a certificate from another CA, no
  `ca_file`, and a wrong host name each fail with "failed to verify certificate: x509:".
- The two refusal texts for a peer that takes no runs: `TestDispatchRefusals` in
  `src/agent/dispatch_test.go`. `accept` off answers PERMISSION_DENIED "takes no dispatched
  runs (agents.dispatch.accept)"; `accept` on with no provider answers FAILED_PRECONDITION "no
  sandbox provider is configured on this peer (agents.dispatch.accept is on)" (case `no provider`,
  code in `src/agent/dispatch.go`). The split was made earlier on 2026-12-03 (see the previous section),
  so no code change was needed here.

Cleanup: both gateways were killed and waited for, `ahto sandbox stop` ended the host and
`/run/ahto-sandbox` was gone, no `ahto`, `firecracker` or `jailer` process remained, the scratch
folder on the peer (image, Go cache, certificates) and the Mac's scratch files were deleted,
and the Mac's Go build cache was cleaned.

## A dispatched run on a model of the peer, and the host a run reached (2026-12-04, issues 767 and 768)

Asked: a peer with a local model (Ollama, loopback only) could not use it for a dispatched
run (#767); and a run whose `agents.claude.base_url` pointed elsewhere still reported
`api.anthropic.com` as reached and a Claude-priced cost (#768).

Found (main at 91c3aca9, 2026-12-04): the model route (`egress.NewHandler`) and
`httpsURL` in `src/agent/settings.go` both refused a non-https upstream; the gate and the
firecracker provider both refused an empty host list; `sandboxed.go` listed and reported the
constant `ModelAPIHost` whatever the route's upstream was; `claude.go` kept the CLI's
`total_cost_usd`. A test-only build in #767 had already shown that the data path (guest, vsock,
gate, route, local model) works.

Decided and why:

- One rule for a route's upstream, `egress.UpstreamURL`: https, or http to a loopback host
  (`loopback.Host`). `httpsURL` in settings calls it, so the config check and the route agree.
  The route runs on the host, so the loopback address is the peer's own.
- No new route and no new agent. The `claude` agent with a `base_url` is the way to run a local
  model in a sandbox; the `ollama` agent stays refused, with a message that says how.
- The gate lists the model host from `base_url` (`claudeAgent.modelHost`), not the constant.
  For a loopback model it lists nothing: the guest reaches the model through the route only.
  `Gate` and the firecracker provider accept an empty host list when a Route is set (a route
  alone, every tunnel refused); with neither they still refuse.
- The patch names `modelHost` when the route sent. The cost is dropped (zero) when the
  base URL is not the Anthropic API (`claudeParser.noCost`); the CLI's number is a guess there.

What the guest can reach, before and after (default `https://api.anthropic.com`: unchanged):

| `base_url` | Before | After |
|---|---|---|
| Anthropic API (default) | route to api.anthropic.com; tunnel to api.anthropic.com plus the run's egress hosts | same |
| https host X | route to X; tunnel to api.anthropic.com (unneeded) | route to X; tunnel to X plus the run's egress hosts; no tunnel to api.anthropic.com |
| http loopback | refused at start | route to the peer's loopback model; no model tunnel; only the run's egress hosts |

Loopback is reached from the host side of the route only. A guest CONNECT to 127.0.0.1 or to
any of the host's addresses is refused by the gate (`addrRefusal`); the guest's own 127.0.0.1
is the guest. The route still accepts only the per-run token and the `/v1/` prefix.

Built: `src/egress/egress.go`, `gate.go`, `src/sandbox/firecracker/provider.go`,
`src/agent/{claude,sandboxed,settings,dispatch}.go`, `docs/agents.md`.

Tests, run on a Linux test host 2026-12-04: `go test -tags=duckdb_arrow ./src/egress ./src/agent
./src/sandbox/...` ok, including `TestRouteLoopbackHTTP`, `TestGateWithOnlyARoute`,
`TestSandboxedRunLocalModel`, `TestClaudeCostOnlyForAnthropic`.

Proven live (KVM, real Firecracker, Ollama 0.40 with qwen3:1.7b on 127.0.0.1:11434): `go test
-run TestDispatchLive/local` with AHTO_FIRECRACKER_LIVE=1 and AHTO_LIVE_LOCAL_MODEL. Events
`text,usage,patch,done`, answer `pong`, state finished, patch hosts `[127.0.0.1]`, refused `[]`,
run done in 12 s. The first live try failed with "egress lists no host" in the provider, which
is why the provider check changed.

Not done: the caller's own `--egress-host` of `api.anthropic.com` is still allowed by
`Dispatch.egressAllowed` whatever the base URL (harmless, the guest holds no key). The same
"https, or http to loopback" rule is written in `src/upgrade/upgrade.go` and
`src/decide/settings.go` too; `UpstreamURL` could fold them in a later change.

## Update 2026-12-08: the timeout names itself, and a loopback test-peer recipe (issue 1243)

Asked: a trial of a local model on a CPU (about 10 tokens a second, 815 s for a small fix)
was killed at 601 s by the default `agents.claude.timeout` of 10 minutes, and nothing said why.
The docs had no recipe for a loopback test peer.

Found: the timeout is enforced in three places: `runProcess` (`process.go`, the CLI agents),
the chat agents (`chat.go`) and, in the sandbox, by the guest killing the command at
`ExecRequest.Timeout` (`sandboxed.go`). The first two already said "timed out after X" but not
which setting; the sandbox path reported only "claude exited with 137".

Decided: keep the 10 minute default and make every one of the three paths report the same
error, built by `timeoutError`, which names `agents.<name>.timeout`. A longer default for a
loopback `base_url` (`Config.Local`) was left out: GPU runs took 44 to 223 s, so only a CPU
model needs it, and a longer default would also hold a stuck run longer for every local user.
The message tells the person the one setting to change.

Built: `timeoutError` in `src/agent/process.go`; the sandbox path treats exit `wire.ExitKilled` (137) at or
past the timeout as a timeout; the recipe is in `docs/agents.md` ("Try it against a local model
on one machine"). Tests: `TestSandboxedRunTimeoutNamesSetting` (fails on main with "exited with
137") and the timeout check in `cli_test.go`.

Review fix: the first cut called any non-zero exit at or past the limit a timeout, but the host
clock starts before the guest's, so a real failure ending just before the limit could be
mislabelled. The guest kills only with SIGKILL (`pgroup.kill`, `cgroup.kill`), reported as
128+9 = 137, so only that code counts now (143 and 124 cannot come from this path).
Test: `TestSandboxedRunPlainFailureAtTimeoutIsNotTimeout` (exit 1 past the limit stays "exited with 1").

## Update 2026-12-08: ahto's MCP inside the sandbox (issue 1253, RFC only)

Asked: an agent run in the microVM cannot use ahto. The guest has only the vsock path of the
model traffic, and the run is given no MCP configuration, so the with-MCP arm of the agent
benchmark (issue 1220) cannot run there. The issue asks for the route, the guest's
authentication, the tools and repositories it may see, and the fit with the sandbox rules
above. RFC 0030 does not scope this out: it only keeps a repository's own `.mcp.json` out
(threat table, "`--strict-mcp-config` with no `--mcp-config`") and notes dispatch is itself an
MCP tool (chunk 1, "MCP"). So this extends 0030. Nothing is built by this update.

### Found (code read 2026-12-08 on origin/main 2cbfdcae)

- **The guest has one way out, and it already carries plain HTTP.** The guest agent listens on
  `wire.ProxyAddr` 127.0.0.1:3128 and splices each connection to host vsock port
  `wire.EgressPort` 1027 (`src/sandbox/guest/agent_linux.go:29`, `:57-82`;
  `src/sandbox/wire/wire.go:17-27`). The host's `vsock.Forwarder` hands that port to the
  sandbox's gate (`src/sandbox/firecracker/provider_linux.go:468-491`). The gate serves a
  CONNECT against its host list, and every other request with `Gate.Route`, one
  `http.Handler` (`src/egress/gate.go:54-59`, `:169-170`; `src/sandbox/sandbox.go:102-105`).
  The model API is that handler: `egress.NewHandler` with a per-run token the guest sends
  and a credential the guest never holds (`src/agent/sandboxed.go:105`, `:243-250`;
  `src/egress/egress.go:88-111`). `NewHandler` already accepts an `http://` upstream on
  loopback (`egress.go:90`), which is where the gateway's `/mcp` is.
- **The run gets no MCP config on purpose.** `claudeAgent.args(t, vm=true)` passes
  `--strict-mcp-config` and skips `--mcp-config` (`src/agent/claude.go:109-113`, `:129`,
  `:137`). `claudeMCP` already writes the `--mcp-config` JSON for a streamable-HTTP server
  with headers (`claude.go:182-203`).
- **How the host authenticates to the gateway today.** With identity on, `ahto mcp-headers`
  and `ahto mcp-proxy` use an agent credential: a device key admitted by the owner with
  `identity.AgentGrants` (`cli/mcpheaders.go:202-247`, `admitAgentKey` at `:251-275`;
  `src/identity/grants.go:89-120`), and they sign in only to a loopback gateway
  (`mcpheaders.go:203`). `ahto setup --agent` writes the entry per agent (`cli/setup.go:62-86`,
  helper and proxy commands at `:620-650`). The credential is network-wide for `read`.
- **Repository scope is not enforced by the MCP layer.** `/mcp?repo=<repo>` only fills in a
  missing `repo` argument; a call that names another repository keeps it
  (`src/protocol/mcpviews.go:303-320`; `docs/mcp.md:163-170`). The server does hold scoped
  grants: a role on a repository-key glob, met when a call carries a `repo` field that
  resolves to exactly one repository (`src/identity/authorize.go:129-147`;
  `src/identity/roles.go:117`). A call with no `repo` gets no scoped role, so with a scoped
  `read` only, repository-less tools (`source_list_repositories`, a `source_search` without
  `repo`) are refused. That fails closed.
- **The run's repository need not be in the lake.** A run is given one git URL and commit that
  `fetchTree` copies into the guest (`src/agent/sandboxed.go:95`, `:463`). The agent can use
  ahto on it only when the gateway already holds that repository.

### Proposed (owner to confirm the marked points)

1. **Route: a second handler on the same path, no new vsock port.** In the guest the MCP URL
   is `http://127.0.0.1:3128/ahto/mcp`. It rides the existing 3128 to 1027 splice. On the
   host the gate's `Route` becomes a small mux on the path: the model API route as now, and
   an MCP route built with `egress.NewHandler` (upstream the gateway's own loopback `/mcp`
   with `?repo=` and `?tools=`, `Prefix` `/ahto/`). It has its own per-run token, the same
   kind as the model route's. The guest changes nothing and the vsock forwarder keeps its
   one port. Default network exposure is unchanged: nothing listens on a new address.
2. **Auth: the guest holds only a route token; the host holds the ahto session.** The route
   drops the guest's auth headers and sets the gateway's header on the way out, as RFC 0022
   does for the model key. The session is an agent credential made by the existing
   `memberSession` and `admitAgentKey` path, not a new scheme. It never enters the guest, the
   events (the scrub list gains it) or the repository.
3. **Tools: the read tools of the run's repository, fixed by the host.** The route's upstream
   URL names `?tools=core` and `?repo=<the run's repository id>`. The tool list is the
   gateway's own, shaped by the credential (`Hide`, `shapeList`), so a read-only credential
   shows no write tool. Writes (`source_add_repository`, `task_*`) stay unavailable.
4. **Repositories: the run's one repository, enforced, not defaulted.** Two ways, by identity:
   - Identity on: the per-run credential is admitted with `read` on a glob that matches only
     the run's repository key (the scoped grant that exists today; `authorize.go` is not
     changed), and revoked when the run ends. A call naming another repository is refused by
     the server.
   - Identity off (the default for a local gateway): there is no session and no scope, so the
     only place to enforce it is the route. It needs a "pin" mode on the repo scope that
     overwrites the `repo` argument and refuses another, next to `scopeRepo` in
     `mcpviews.go`. Without it, `?repo=` is a hint and the guest could read every
     repository in the lake. **Until that exists the route stays off with identity off.**
5. **Config in the guest: `--mcp-config`, from the code that writes it today.** `args(t, vm)`
   adds `--mcp-config` built by `claudeMCP` for one `http` server named `ahto`, with the
   route's token as `Authorization`, only when a run asks for MCP. `--strict-mcp-config`
   stays, so a repository's `.mcp.json` is still ignored. The config goes through the same
   private file as other runs (`privateMCPConfig`, `claude.go:70-94`), never an argument or
   a log line. `ahto setup --agent` is not run in the guest: it is for a person's machine,
   and its `claude mcp add` needs a signed-in user.
6. **Sandbox rules.** The model route and the gate's host list are unchanged. The MCP route
   adds no host, and `GET`/`POST` on `/ahto/` reach only the gateway's `/mcp`. The agent gets
   what the run's repository holds in the lake and the answers can echo repository text, so
   the run's repository is as trusted as the lake's copy. Revoke of the caller or demote
   stops the run (`identity.Recheck`, unchanged) and now also drops the credential.

### Owner decisions needed before building

- **A. A per-run credential in the membership log.** Identity on needs a scoped agent
  credential made and revoked per run. That adds membership-log entries per run and a new
  kind of secret to hold on the host (a session, never in the guest). The alternative is one
  long-lived read credential scoped by a glob of all dispatchable repositories, which is
  weaker. Proposed: per run.
- **B. A pin mode in the MCP layer for identity off.** It is new enforcement outside
  `authorize.go`. Proposed: build it, and keep the route off until it exists.
- **C. Opt-in.** Proposed: off unless the run asks (`--mcp` on dispatch, a setting
  `agents.<name>.sandbox_mcp`), so no run sees ahto by default.

Not decided here, and kept apart: Go and Python in the guest root filesystem, so an agent can
run a project's tests (named in the issue as a separate, smaller change).

### Plan once A to C are answered

1. `egress`: a path mux for `Gate.Route` (one `http.Handler`, so a `ServeMux` of the two routes),
   test: model path keeps its token, `/ahto/` takes its own, a token for one fails on the
   other.
2. Per-run credential: reuse `memberSession` and `admitAgentKey` with a scoped grant; revoke
   on `Destroy`. Test with a scoped glob and another repository.
3. `args(vm)` plus `claudeMCP`: the config, behind the setting.
4. A live check on the build server only: a run that calls `source_list_history` on its
   repository and is refused on another; then the VM and gateway are stopped.
5. With 1220's with-MCP arm: run it against the result.

### Duplicates found while reading

- The `https`, or `http` to loopback, upstream rule exists in `src/egress/egress.go:90`
  (`loopback.HTTPSOrLocal`), `src/upgrade/upgrade.go` and `src/decide/settings.go` (already
  noted above); this route would be a fourth user of the first.
- Two writers of an agent's MCP entry: `claudeMCP` (`src/agent/claude.go:182`) for runs and
  `agentSetup.register` (`cli/setup.go:365`) for a person's machine. They share nothing, and
  this RFC reuses the first only.

### Owner decisions (2026-12-08) and chunk plan

The owner confirmed A, B and C as proposed: a per-run credential (A), a pin mode (B), opt-in
and off by default (C). Fixed rules for every chunk: reuse `egress.NewHandler`,
`memberSession` and `admitAgentKey` (`cli/mcpheaders.go`), `claudeMCP` (`src/agent/claude.go`)
and `scopeRepo`; the per-run credential is a new secret made at run start and revoked at run
end, and it never replaces, rotates or touches an existing key, token or secret; the route is
off unless a run asks; `authorize.go`, `ui/` and the SDK are not changed.

1. Pin mode (issue 1253, chunk 1). 2. Path mux for `Gate.Route` with the MCP route and its own
token. 3. Per-run credential, made and revoked per run. 4. `args(vm)` plus `claudeMCP` behind
`sandbox_mcp` / `--mcp`. 5. Live check on the build server. 6. The with-MCP arm of 1220.

Built (2026-12-08, chunk 1): `?pin=1` on `/mcp?repo=`. `scopeRepo(repo, pin)` in
`src/protocol/mcpviews.go` makes the view a read-only window on one repository: it refuses
another repository (name, id and identity key of one repository count as the same, through the
new `Options.ResolveRepo`, set from `source.ResolveRepo` in `cli/settings.go`), several
(`repositories`, refused by name), any tool with no repository argument (`source_list_repositories`,
`source_run_query`, `task_*`), every write tool, and `function_call` (a wasm function may query
the whole lake; the direct built-ins stay). Resources are held to the pin (`readFile` answers
not found for another repository; the schema resource is not offered). `pin` without `repo` is a
400. `describe_tools` stays. Tests: `TestScopeRepoPin`, `TestPinnedResources`,
`TestRequestView` and the pinned session in `TestMCPLinePages`. Documented in `docs/mcp.md`.
Review fix (same day): the first cut compared the literal string, left `resources/read`
unscoped (another repository's file was readable), and let writes and `function_call` through.
The route is still not built, so nothing in a sandbox changes.

Duplicate noted: `identity.Service.Resolve` (set from `src.ResolveRepo`) and
`protocol.Options.ResolveRepo` are the same hook set twice in `cli/settings.go`; fold them
when the per-run credential (chunk 3) touches both.

Built (2026-12-08, chunk 2): the egress side, off by default. `egress.Mux(def, "/ahto/", h)`
(`src/egress/egress.go`) serves a path under `/ahto/` with a second handler and every other
path with the model route, unchanged and with no path cleaning. The second handler sees the
path without `/ahto` and without the guest's query, so the guest cannot add to the upstream's
`?tools=core&repo=<run repo>&pin=1`. `sandboxRun.mcpBase` (the gateway's loopback base URL,
empty by default) builds it with `egress.NewHandler` in `mcpRoute` (`src/agent/sandboxed.go`)
with its own per-run token (`Authorization: Bearer`, scrubbed from events like the model
credential), `Prefix` `/mcp` and a new `Route.NoCredential` (http loopback upstream only, no
value; the guest's own auth headers are still dropped). The flag that sets `mcpBase` is chunk 4.
Until chunk 3 the route adds no ahto session, so the gateway treats the call as any loopback
call, and the route exists only when a run opted in. Nothing in the guest changes and there is
no new vsock port. Tests: `TestGateMuxTwoRoutes` (a token for one route fails on the other,
both ways; path and query as the upstream sees them), `TestNoCredentialRouteIsHTTPOnly`,
`TestSandboxedMCPRoute` (off by default; on, pinned to the run's repository). Also folded the
chunk 1 review nits: `docs/mcp.md` has one pin paragraph, and `function_call` on a pinned
view is refused with "can read every repository" (`pinRefusal`).

Built (2026-12-09, chunk 3): the per-run credential, still off by default (the flag that sets
`mcpBase` and `mcpCred` is chunk 4). `runCredential` (`cli/mcpheaders.go`) is the
`agent.RunCredential`: it admits a new device key through `admitAgentKey` (the invite can only
carry network-wide read), then as the owner takes network-wide read back (`RevokeRole`) and
grants read on the one repository's identity key (`GrantRole` with a resource glob), before the
session is handed on. The key lives in a throwaway folder; `revoke` ends the person it made
(`Revoke`) and removes the folder. It never touches the node key, any existing agent key,
session or token. With identity off, or no node key, it makes none (session `""`, the pin is
the only protection). `sandboxRun.run` calls it before the route is built and revokes with a
context that outlives the run, so a failed run revokes too; the session is on the scrub list
beside the two tokens. `egress.Route` got `Send` (the header the upstream gets the credential
in, `ahto-session`, while the guest sends its token in `Authorization`; the guest's own copy of
it is dropped) and `Path` (exact: only `/mcp`, so `/ahto/mcpx` and `/ahto/mcp/` are refused,
the chunk 2 review nit). The route has `Value` set when there is a credential, `NoCredential`
otherwise. `authorize.go` is unchanged. Folded: `identity.Service.Resolve` is now set from
`opts.ResolveRepo`, one hook in `cli/settings.go`. Tests: `TestRunCredential` (only the scoped
read, a different one per run, revoked on its own, owner session untouched, unknown repository
refused), `TestRunCredentialIdentityOff`, `TestSandboxedMCPCredentialRoute` (the route sends it,
the guest's session and Authorization are dropped, exact path), `TestSandboxedMCPCredentialLife`
(revoked on success and on a failed run, never given to the guest, none with MCP off).
Review fixes (2026-12-09, security hold on PR 1307): (1) an invite cannot carry a scoped
grant (it has no resource), so the key still joins with network-wide read; every failure after
the join now ends the person by its key (`revokeRunKey`: sign in with the run key, read its
person, revoke it), so a lost join answer, a failed sign-in, a failed session lookup or a
cancel mid-admit leaves no grant (cleanup runs on a context without the run's cancel). (2) Each
credential has a folder in `os.TempDir()/ahto-run-credentials` with its key and a lock held
while the run lives; before each new run a sweep revokes the person of every folder whose
lock is free (a killed gateway) and removes it. Only a person whose key sits in such a folder
is ever revoked. (3) The revoke has a 30 s bound and a failed one is logged (no secret in it)
and keeps its folder for the sweep. (4) `sandboxRun.run` has a pointer receiver, so the error
scrub in `sandboxed` sees the tokens and the session. (5) `runCredential` asks a
`(key, ok)` resolver, `ResolveRepo` answers `(id, key, ok)`: `repoKey` adapts it, for chunk 4
to use. Tests: `TestRunCredentialFailsClean`, `TestRunCredentialSweep`.

Second review fixes (2026-12-09, PR 1307): (1) `admitKey` with `keep` leaves the run key when the
join fails, so a join whose answer was lost is still found by its key and revoked
(`TestRunCredentialFailsClean`, case "the join's answer is lost after it happened"). (2) The
folders moved from the temp folder to `run-credentials` in the gateway's data folder, next to the
agent key, so a reboot or a temp cleaner keeps them; a different gateway has its own data folder.
Not done, and why: a label on the person in the membership log. `AcceptInvite` checks the display
name and the credential label and keeps neither ("a name is personal data the append-only log
could not erase"; `ListCredentials`: "the log keeps no label"), so no marker exists to sweep by.
Adding one is a log format change with a reader-version fence, a decision for the owner. Until
then a run credential whose key folder is deleted by hand leaks its scoped read person. (3)
`newRunKey` waits up to 5 s for its lock, so a sweep holding it for an instant does not fail a run.

Update 2026-12-09 (issue 1309, owner decision; refs 1253): the run credential lapses by itself.
Asked: if a run's revoke never comes (gateway killed, folder deleted by hand, see the open point
above) the scoped read person stays readable until a sweep finds it, and the folder-deleted case
never ends. Decided: no second mechanism; the scoped read grant is given with `ttl`, the expiring
grant of RFC 0047 D9 (#1249, reader 7). The first one writes `KindMinReader 7`, once. Lifetime
(`agent.RunCredentialTTL`) = the agent's own timeout (`Config.Timeout`, `DefaultTimeout` 10 min
when unset) + 2 x `setupTimeout` (5 min each: the credential is made before the unpack, and the
diff is collected after the run) + 5 min margin (`runCredentialMargin`, for clock skew between
nodes and the revoke). Default: 10 + 10 + 5 = 25 minutes; a run with `timeout: 30m` gets 45.
The sweep and the revoke at the run's end still end the person at once, so the ttl is only the
backstop. Only the scoped read grant expires: the person's join (network-wide read) is taken
back a moment later by the same call, and the person itself stays until the sweep, with no grant.
Built: `RunCredential` takes the ttl, `runCredential`/`scopeRead` pass it as `GrantRoleRequest.ttl`;
tests `TestRunCredentialExpires` (the grant shows its end, an expired grant gives no read, the
revoke ends it hours earlier) and the ttl row in `TestSandboxedMCPCredentialLife`.

Decision (2026-12-09, supervisor): the opt-in is AND, not OR. MCP is on only when the run asks
(`--mcp`, `RunRequest.mcp`, `AskRequest.mcp`) and the peer allows it (`agents.claude.sandbox_mcp`).
Run asks, peer off: refused `FAILED_PRECONDITION` before any sandbox, "the peer does not allow
ahto MCP for sandboxed runs (agents.claude.sandbox_mcp is off)". Peer allows, run does not ask:
no MCP, no error. Why: a peer's own default-off protects that peer from someone else's flag; with
OR, any caller could switch on a tool route at a peer that never agreed. The "run.Mcp ||
cfg.SandboxMCP" wording and the "setting gives every run MCP" test cases below are superseded.
Tests: `TestDispatchMCPOptIn` cases "off by default", "peer only", "run only", "both".

Built (2026-12-09, chunk 4): the opt-in that wires chunks 1 to 3, off by default. A run asks
with `ahto agent run --on <peer> --mcp` (new `mcp` field, 13, on `RunRequest` and `AskRequest`,
refused without `on`) or the peer's `agents.claude.sandbox_mcp` (a `Config` key beside
`sandbox` and `timeout`, claude only, refused on any other agent; the settings list shows it
as it lists every `Config` key). In `Server.Dispatch`, `run.Mcp || cfg.SandboxMCP` sets
`sandboxRun.mcpBase` and `mcpCred` from the new `DispatchOptions.MCPBase` and `MCPCredential`;
without a base the run is refused `FAILED_PRECONDITION` before any sandbox. `cli.sandboxMCP`
(`cli/mcpheaders.go`) makes both: the base is `http://<listen>` when the gateway is plain http on
a loopback address, and the credential dials the gateway per run and calls `runCredential`
through the `repoKey` adapter on `source.ResolveRepo`, closing the connection after the revoke.
In the guest, `agentRun` adds `--mcp-config` from `claudeMCP` with one server `ahto` at
`http://127.0.0.1:3128/ahto/mcp` and the route's token as `Authorization: Bearer`;
`--strict-mcp-config` is already in `args`. The ahto session stays on the host. Off, nothing
changes: no route, no credential, no config. Tests: `TestDispatchMCPOptIn` (off by default;
flag and setting each give a route, a credential for the run's repository revoked at the end,
and a guest config naming `/ahto/mcp`; identity off gives a route and no credential; the guest
never holds the session; no base refuses), `TestSandboxMCPSetting`, `TestSandboxMCPBase`.
Not folded, and why: `claudeMCP` and `agentSetup.register` (`cli/setup.go`) both write an MCP
entry for an agent, but `register` persists it in each agent's own config through that agent's
CLI (a `headersHelper` that signs in, per-agent file shapes), while `claudeMCP` is one
run-scoped JSON document with a static header; they share no output. `privateMCPConfig` (host
temp file, 0600) is not used either: the guest's argv is the guest's own and the token is the
route's, good for nothing after the run. Live check is chunk 5.

## Update 2026-12-10: early accepted event, watch by run id, cancel with a kept patch (study 0066, refs 1253)

Design only. No code, no proto change and no run in this section. Read at origin/main d8271963 (2026-12-10); open PR #1462 (ErrorInfo reasons, issue 1387) read the same day.

### What was asked

Study 0066 maps how a terminal program starts and watches an agent run in a peer's microVM. The terminal side answered (technical answers only): it speaks REST with server-sent events (HTTP/1.1, no gRPC, Connect or WebSocket library); it needs no PTY for a first version, only line events and a final patch; it runs on the Mac and always talks to a loopback gateway (a remote one through an ssh tunnel); a repository URL plus a commit is a good unit of work; a run must survive the terminal going away and a new connection must attach by run id and read events from a position; a stop must end as `cancelled` and keep the partial patch; MCP in the VM is useful but not first; whole messages are enough. It also wants an early `accepted` event with the run id, and usage events with tokens and cost. Three small changes follow, each its own later PR with tests, REST and SSE first-class in each: (A) an early state event, (B) a run that outlives its caller and `WatchRun`, (C) `CancelRun` with a kept patch.

### Found (code read 2026-12-10)

- The peer's `accepted` is read and dropped by the caller. `dispatchTo` reads the first `Dispatch` message and checks `GetAccepted()` (`src/agent/dispatch.go:253-258`), keeps only `model` (`:272`), and forwards later events only (`:300-324`). `Run` sends one message per agent event (`src/agent/service.go:200-209`), so the run id reaches the client with the first agent event, about 3 s in on the live run of 2026-12-01. The row id is known earlier: `begin` makes it before anything runs (`src/agent/runs.go:104-127`, called at `dispatch.go:198` and `service.go:176`). The peer sends `accepted` at `dispatch.go:459`.
- The run is bound to the request. `Run` makes `ctx` from `stream.Context()` (`service.go:201`). That `ctx` reaches the local agent (`service.go:184`) and `dispatchTo`, where the call to the peer runs on a child of it (`dispatch.go:214`), the emitter holds it (`:276`) and a caller that left ends the run (`:294-296`). `Ask` passes its request context the same way. On the peer, `Dispatch` makes its own `ctx` from the call's context (`dispatch.go:346`), so the caller's gateway closing the call stops the run there, which is wanted and stays.
- The run table keeps less than the stream shows. `follow` writes `prompt`, `tool_call`, `tool_result`, `answer`, `patch` and `refused_paths` (`runs.go:204-282`); it does not write `text` or `usage` events (the usage goes to the row's columns when the run ends, `runs.go:226`, `:269-276`). Each event's text is cut to 8 KiB (`src/runs/store.go:505-513`, `MaxText`). The patch is kept as a summary only: files, commands, hosts, the diff's hash; "the diff itself is not kept" (`src/runs/patch.go`). So a client that was not attached when the run ended can no longer get the diff, from any call.
- `ListRunEvents` is a poll (`runs.go:466-502`, `store.go:633-660`: default 100, at most 1000 per page). There is no stream of the table.
- Rights today: `GetRun` and `ListRunEvents` call `Refuse`, then `ownerOnly` (an admin, or identity off, reads every run; any other signed-in person reads the runs they started) and `readable`, which answers NOT_FOUND for a run another person started (`runs.go:368-396`, `:444-502`).
- The run's states are `queued, assigned, running, finished, failed, lost` with one transition table (`src/runs/state.go:11-49`); `Final()` is `finished`, `failed`, `lost`.
- Stop is the end of the call. On the caller `ctx` ends and the run ends `failed` with the context error (`dispatch.go:294-296`). On the peer the agent's `Exec` gets the cancelled context (`src/agent/sandboxed.go:367`), the guest kills the command's group when the host's request ends (`src/sandbox/guest/server.go:297-330`), and `run` returns at once: `agentRun` returns `ctx.Err()` (`sandboxed.go:381-382`) and `run` returns before the collect step (`:273-275`). So a stopped run loses its changes. The VM is destroyed by a deferred `Destroy` on a context that outlives the run, bounded to 30 s (`:236-238`); `Stop` is not used on this path.
- The `usage` event today: claude sends one, at the end, from the `result` line (`src/agent/claude.go:234-239`, `:273-275`: input plus cache-creation tokens, output, cache-read as `cached_tokens`, `total_cost_usd`, `num_turns`); the parser reads no per-message usage. Cost is 0 when the tokens were not Anthropic's (`claude.go:279-285`, `noCost`), and the proto says "0 otherwise" (`proto/ahto/agent/v1/agent.proto:349-361`). Chat agents send a usage event per round (`src/agent/chat.go:314-319`). The `Usage` message has fields 1 to 5 (`agent.proto:349`).
- Free proto field numbers, checked in `proto/ahto/agent/v1/agent.proto` at d8271963: `RunRequest` ends at 13 (`mcp`, `:205`), `RunResponse` at 2, `Event` at 7 (`patch`), `Patch` at 9 (`lists_cut`), `Usage` at 5, `Run` at 23. `AskRequest` ends at 13. The new messages take 1, 2.
- Reasons: #1462 (open) makes `protocol.ReasonStatus` (`src/protocol/reason.go`) the one builder of an `ErrorInfo` (domain `ahto`) detail, reasons read by a program from `details[0].reason` on REST, gRPC, Connect and MCP. On main the builder is `reasonStatus` in `src/source/source.go:1049`. The agent service sends no reason today.
- REST maps a server stream to SSE: `Content-Type: text/event-stream`, one `event: message` with the message as JSON in `data:` (`src/protocol/http.go:279-310`). It writes no `id:` line.

### The three changes

#### A. An early state event with the run id

Proposed. The caller sends one event as soon as the row exists, and the peer's `accepted` becomes a second one.

- Event kind `state` (an existing word in the table, so the client keeps one name), carrying a new `State` message in `Event.state = 8`:

```proto
// State is what a state event says: where the run is, before the agent has said anything.
message State {
  string state = 1;       // the run's state: queued, assigned, running, ... cancelled
  string phase = 2;       // starting, accepted, fetching, booting, running, collecting; free text for a client to show
  string peer = 3;        // the peer name, empty for a run here
  string model = 4;       // the model, when known
  string peer_run_id = 5; // the run's id in the peer's own table, once the peer took it
}
```

- Dispatched run, on the caller: the first message of the `Run` stream is `{event: {kind: state, state: {state: assigned, phase: starting, peer}}, run_id, seq}`, sent before the peer is dialled; the second is the same with `phase: accepted`, `model` and `peer_run_id` from the peer's `accepted` (`dispatch.go:256-270`). The peer's phases (fetch, boot, copy in, agent, collect) already exist as `Phases` (`sandboxed.go:93-112`); the peer forwards each as a `state` event on the `Dispatch` stream, and the caller passes it on. The first one needs no peer change. A peer that does not send phases (an older peer) leaves the caller with starting and accepted only, which is already the gain.
- Local (non-peer) run: the same first message, `{state: running, phase: starting, peer: ""}`, sent after `begin` and before `a.Run` (`service.go:176-184`), so every run starts with a state event and a client has one rule. With no run table (`begin` returns nil, `runs.go:104-107`) there is no id: the event carries `run_id: ""` and `state` empty, as `Run` does today for every message.
- The table keeps them: phase changes are `state` rows only for state changes (already written by `Transition`); phases are not rows (a phase is not a state, and it would double the rows of a short run). A watcher that attaches later sees the current state from `GetRun` and the next phases live.
- Proto: `Event.state = 8`; the `State` message. REST: unchanged, the event is the first `data:` line of `POST /v1/agents/{name}/runs`. Clients that ignore unknown kinds are not hurt: `kind` is a string and the field is new. Compatibility: `Ask` filters nothing new (it keeps every event but `delta`, `service.go:235`); it would also return the state events in `events`; `Ask` drops `state` events, so its output does not change (decided by the supervisor, 2026-12-10).
- Errors: none new.
- Tests: `TestRunFirstEventIsState` (local, with a table and without), `TestDispatchForwardsAccepted` (fixture peer: the second event carries `peer_run_id` and the model, and arrives before any agent event, with the fixture holding its first agent event back), `TestAskDropsState`, an SSE test that the first `data:` line of the REST call has `run_id`.
- The stale comment at `src/agent/dispatch.go:73` (it says OR where the code is AND, `dispatch.go:433-438`) is fixed in this PR (decided by the supervisor, 2026-12-10).
- Out of scope: a state event for every transition, peer phases for other providers, a change to `Dispatch`'s message shape (the peer's phases use `Event` inside `DispatchResponse.event`, field 4, already there).

#### B. A run that outlives its caller, and `WatchRun`

Proposed. Two parts: the run no longer ends with the request, and a new call reads the run's events from a position, as a stream.

**Decoupling.** Today the request's context is the run's context (found above). The change:

- A new `RunRequest.keep_running = 14` (bool, off by default). Off keeps today's rule: ending the call stops the run (the proto comment on `Run` says so, `agent.proto:39-40`, and `ahto agent run` relies on it with Ctrl-C). On, `start` runs the agent on `context.WithoutCancel(ctx)` with its own cancel function, kept in a registry on the server by run id (`activeRuns`, filled in `start` and `dispatchTo`, removed when the row ends). The run is bounded by what bounds it already: the agent's own timeout (`Config.Timeout`, default 10 min; `agent.go`), and for a dispatched run the lease and the peer's own limits. A detached run is not unbounded.
  - Cap on live detached runs (decided by the supervisor, 2026-12-10): a `keep_running` run is refused when the person already has `agents.max_detached_per_person` live detached runs (default 2) or the gateway has `agents.max_detached` (default 8), with RESOURCE_EXHAUSTED and the `ErrorInfo` reason `too_many_detached_runs` (the #1462 convention: domain `ahto`, read from `details[0].reason`; the metadata says which cap, `person` or `gateway`, its value and the current count; see the 2026-12-10 terminal additions, addition 4). The count is the `activeRuns` registry's entries with `keep_running` on. A run without `keep_running` is not counted: it ends with its call as today. The per-run bound is unchanged: the agent's timeout, `DefaultTimeout` = 10 min (`src/agent/settings.go:208-209`), applied to a sandboxed run in `src/agent/sandboxed.go:121-127`, so a detached run cannot live past it.
- The reader is optional. `follow` writes `out <- e` and waits on `ctx.Done()` if the reader is slow (`runs.go:233-238`); with a detached context that wait never ends. The delivery to the live reader becomes: the reader's context (the request's) decides; once it ends, `follow` stops sending and keeps recording. Recording is the source of truth for anyone who comes later.
- The table must then hold what the live stream shows, or a reattach would see less than the first connection did: `follow` also writes `text` and `usage` rows (new kinds in the `RunEvent` kind list, `agent.proto:416-436`), and a new `error` row. Each stays cut to 8 KiB (`MaxText`). A long answer is cut at 8 KiB on a reattach; the `done` event of the live stream keeps the full text. Whether to raise the cut for `text` and `answer` is left open (a per-kind limit is a store change; it is not needed for a first version, and the 8 KiB cut is stated in the call's comment).
  - The 8 KiB text cut stays for now (decided by the supervisor, 2026-12-10); the terminal's addition 1 (below) marks every cut row and keeps the full final answer, which changes the next sentence. `WatchRun`'s doc comment says a reattach may see cut text: the table's `text`, `answer` and `tool_call` rows are cut to `MaxText`, and only the first connection's `done` event holds the full answer.
- The diff is kept, in the caller's run table (decided by the supervisor, 2026-12-10). The run's `run_changes` row also keeps the diff, so a reattach after the end, and the partial patch of a cancelled run, are readable. It stores repository content in the caller's table, the content its caller already received once. The alternative (keep it only on the peer and fetch it through a new call) is dropped: it needs a peer that outlives the run and a second path to authorise.
  - Bound, in three parts, in the style of `runs.keep`: (a) retention is the table's existing `runs.keep` (`Keep`, default 30 days, `src/runs/store.go:40-50`): a diff goes with its run when the run is pruned. (b) A per-run cap `runs.max_diff_mib`, default 16 (the value of `MaxDiff`, `src/agent/sandboxed.go:47-49`); the peer's own cut stays, and this setting can only lower what the caller keeps: a larger diff is named by its hash and size as today, not stored. (c) A total `runs.diff_budget_mib`, default 512: when the stored diffs pass it, the oldest diffs are dropped first, while their rows (state, events, the patch summary) stay; a dropped diff reads as `diff_dropped` in the patch event, never as an error. 0 for either turns the diff off.
  - What it is at rest: repository content in the gateway's data folder (`runs/runs.duckdb`, `src/runs/store.go:27-29`), not a copy anywhere else. It is read under the run's rights, the same as `GetRun` (`Refuse`, `ownerOnly`, `readable`): the starter and an admin read it, anyone else gets NOT_FOUND. A public gateway keeps none, because agents are off there: `cli/settings.go:172` sets `SetPublic` on the agent service, and `Refuse` answers PERMISSION_DENIED on a public gateway (`src/agent/service.go:87-89`; `Dispatch` the same, `src/agent/dispatch.go:350-351`), so no run, and so no diff, is ever made.
- The row's `started_by` person is the starter (`begin`, `runs.go:113`); a detached run keeps it.

**WatchRun.** A server stream over the run table, replay then follow.

```proto
rpc WatchRun(WatchRunRequest) returns (stream RunResponse) {
  option (ahto.options.v1.needs) = NEED_RUNS_DISPATCH;
  option idempotency_level = NO_SIDE_EFFECTS;
  option (google.api.http) = {get: "/v1/agents/runs/{id}/watch"};
}
message WatchRunRequest {
  string id = 1 [(google.api.field_behavior) = REQUIRED];
  // Only the events with a seq above this one; 0 reads from the first.
  int64 after_seq = 2;
}
```

- The reply type is `RunResponse`, the same as `Run`, so a client has one reader. `RunResponse` gets `seq = 3` (int64): the run-table position of that event. `Run` sets it too (the recorder writes the row, then sends, so the number is the row's), which lets a client that was reading `Run` resume with `after_seq` = the last `seq` it saw.
- REST: `GET /v1/agents/runs/{id}/watch?after_seq=N`, answered as SSE like `Run`. The existing `GET /v1/agents/runs/{id}/events` (`ListRunEvents`, a JSON page) keeps its path; the new call takes `/watch` so the two do not collide. The SSE writer adds an `id: <seq>` line to each message, and a `Last-Event-ID` request header sets `after_seq` when the query has none, so a standard SSE client reconnects by itself. This is a small change in `src/protocol/http.go:279-310`, shared by every server stream, and the `id:` line is skipped for a message with no `seq` field.
- What a watcher gets, in `seq` order: the table's rows as events: `state` (from, to), `prompt`, `text`, `tool_call`, `tool_result`, `usage`, `patch` (with the diff, when kept), `answer`, `error`. Rows are the table's, so a `tool_call` carries the text the table kept (name and input, cut to 8 KiB), not the live event's structured `tool` field; a client that wants structure watches the first connection. Heartbeat: an SSE comment line every 15 s while the run lives, so a proxy does not close an idle call.
- After the end. A run in a final state replays every row after `after_seq` and then the stream ends (a clean end of stream). `after_seq` at or past the last row gives an empty stream that ends at once; that is not an error. A run that ends while a watcher is attached: the watcher gets the last rows, including the `state` row to `finished`, `failed`, `lost` or `cancelled`, then the stream ends. A watcher never has to guess the end: the final `state` row is the last message.
- Ordering and duplication. Rows have a strictly increasing `seq` per run, assigned in the insert (`store.go:317`, `:499`). Within one stream each row is sent once, in order. Across a reconnect the guarantee is the client's: it passes the last `seq` it processed and gets every later one, with no gap and no repeat; a client that passes an older one gets repeats, and `seq` lets it drop them. Live delivery is a table read woken by the recorder's write (an in-process signal per run, and a 1 s poll as a floor); the stream never skips a row because the table, not the wake-up, is read.
- Rights: the same as `GetRun`: `Refuse`, `ownerOnly`, `readable` (`runs.go:444-463`). An admin or a gateway with identity off watches any run; another signed-in person watches the runs they started; a run another person started, an unknown id and a run pruned past `Keep` all answer NOT_FOUND, so the answer does not say the run exists. The caller's rights are re-checked at each heartbeat (the `Dispatch` rule, `dispatch.go:346` and following), so a person whose standing is taken back stops receiving rows.
- Peers: a watcher talks to the gateway that holds the row, the terminal's loopback gateway. The caller's row follows the peer run, so no watcher reaches the peer.
- Errors (reasons follow #1462 once it merges; until then the PR uses the `reasonStatus` pattern of `src/source/source.go:1049`, and the agent PR waits for `protocol.ReasonStatus`): NOT_FOUND `run_not_found` (unknown, not readable, or pruned); INVALID_ARGUMENT `after_seq_negative` (`after_seq` below 0, as `ListRunEvents` refuses, `runs.go:475`); UNAVAILABLE `no_run_table` (the server keeps none; today this is the `table()` error, `runs.go:76`); PERMISSION_DENIED without a reason for the same cases `Run` refuses. `Run` with `keep_running` and no run table: FAILED_PRECONDITION `keep_running_needs_run_table`. A program tests the reason, never the message.
- MCP: `agent_run` is not a stream; no MCP tool is added. A tool `agent_watch_run` that returns a page of events is `ListRunEvents` again and is not proposed.
- Tests: decoupling (`TestKeepRunningSurvivesCaller`: the request context ends mid-run and the run finishes; the default still stops it), the registry entry removed on every end, a reader that leaves does not block `follow`; `WatchRun` (replay from 0 and from N, follows a live run to its final row, ends clean on a final run, empty past the last `seq`, `Last-Event-ID`); the row kinds `text`, `usage` and the kept diff (`TestRunKeepsDiff`, cut at `MaxDiff`, pruned with the run); rights (another person's run is NOT_FOUND, the starter and an admin read, identity off reads); an SSE test over REST with `id:` lines; a reattach test that runs the whole sequence on a dispatched fixture peer, start with `keep_running`, end the first connection, watch from the last `seq`, and get the patch.
- Out of scope: surviving a restart of the caller's gateway (the call to the peer ends, the peer stops the run, and the row ends `lost`; unchanged), a second watcher on the peer, raw stdout, a PTY, input to the agent, a bigger text cut.

#### C. `CancelRun` with a `cancelled` state that keeps the partial patch

Proposed.

```proto
rpc CancelRun(CancelRunRequest) returns (CancelRunResponse) {
  option (ahto.options.v1.needs) = NEED_RUNS_DISPATCH;
  option (google.api.http) = {post: "/v1/agents/runs/{id}/cancel"  body: "*"};
}
message CancelRunRequest  { string id = 1 [(google.api.field_behavior) = REQUIRED]; }
message CancelRunResponse { Run run = 1; }  // the row as it is when the request was taken (the terminal additions, addition 5, add `stopping`)

// the peer's side, called by the caller's gateway
rpc CancelDispatch(CancelDispatchRequest) returns (CancelDispatchResponse) {
  option (ahto.options.v1.needs) = NEED_ADMIN;
  option (google.api.http) = {post: "/v1/agents/dispatch/{run_id}/cancel"  body: "*"};
}
message CancelDispatchRequest  { string run_id = 1; string caller_run_id = 2; }
message CancelDispatchResponse {}
```

- State machine. A new final state `cancelled` in `src/runs/state.go`: moves `{Queued, Cancelled}`, `{Assigned, Cancelled}`, `{Running, Cancelled}`; added to `States` and `Final()`; the `Run.state` comment and the `ListRuns` state filter take it. Nothing leaves it, like the other final states. A finish that comes after a cancel is recorded as a `late_finish` row, the way a late finish after `lost` is (`runs.go:278`). There is no `cancelling` state: the request is a `cancel` row (an event kind, not a state) and the row stays `running` until the stop is done; a client sees `cancelled` through `WatchRun`. The DuckDB `state` column is text; the PR checks the schema and the UI's state lists (UI source is not touched by it; the UI shows an unknown state as text, to be checked in the PR).
- Where it runs. `CancelRun` is on the gateway that holds the row. It looks the run up in the `activeRuns` registry (from B; a run with `keep_running` off is in it too, for as long as its call lives). A run not in the registry and not final (its gateway restarted: the row is `lost` already at start, `reconcile.go`) is final or NOT_FOUND, never hung.
  - Local run: the registry's cancel ends the agent's context; the row goes to `cancelled`; there is no patch (a local run works in a folder, not a copy).
  - Peer run: the caller's gateway calls `CancelDispatch` at the peer with the peer's run id (from the accepted message, kept in the registry) and its own run id. The peer finds the live run by the key it already keeps (`hold`, `dispatch.go:556-575`: person plus caller run id, today a `map[string]bool`; it becomes a map to the run's stop function), and checks the person is the one that dispatched it. A different person is NOT_FOUND. Rights: `NEED_ADMIN`, as `Dispatch`.
  - The `Dispatch` stream stays open: the peer sends the partial `patch` event, then `cancelled` (a new `Event.kind`, `text` the reason), then `done`, and ends it. The caller treats `cancelled` like `error` is treated today (`dispatch.go:300-318` records `errText` and ends with the `done`), but moves the row `running` to `cancelled` with the usage it has and keeps the patch row (`runs.go:245-250`). If the peer does not answer `CancelDispatch` within a bound (proposal: 15 s), or the stream ends without a `cancelled` event, the caller closes the call, which stops the run on the peer and destroys the VM as today, and ends the row `cancelled` with a row "the partial patch was not kept: the peer did not answer". The run still ends `cancelled`, as the terminal asked, and says what it lost.
- On the peer, the partial diff. Today a cancelled context returns before the collect step (`sandboxed.go:273-275`, `:381-382`). The change gives `run` two contexts: the run's own (the caller's call and the lease) and a `stop` context used for the agent's `Exec` only (`:367`). A cancel request ends `stop`: the guest kills the agent's command, `Exec` returns, and `agentRun` returns the text so far, no error, and a `stopped` flag. `run` then runs the same collect step as for a finished run (`:279-326`: `git add -A`, `git diff --cached --binary` against the base, the file list, `CopyOut`) on the run's context, bounded by `setupTimeout` (`:59`), and marks the `Patch` with a new `partial = 10` (bool, `Patch`); the diff is scrubbed of the credential like any diff (`:321`). Only then does the deferred `Destroy` run (`:236-238`), so the diff is out before the VM goes. The VM is not shut down with `Stop`: the work copy is read with `Exec` and `CopyOut` while the guest runs, and `Destroy` kills what is left (`provider_linux.go:572-589`); `Stop` would only add time. If the collect fails (the guest is gone, or past `setupTimeout`), the run still ends `cancelled` and the error is in the `cancelled` event's text. If the run's own context ends first (the caller's gateway left) the old path holds: no patch, the VM destroyed.
- The agent stops mid-edit, so the diff may hold a half-written file; `partial` says so. The run's `edit_paths` check (`refusePaths`, `runs.go:289-300`) runs on it as on any patch.
- Idempotence. `CancelRun` on a run already `cancelled` returns it, OK. On a run already `finished`, `failed` or `lost` it returns the row unchanged, OK (no error: the client reads `state`, and a race with the end is not a failure). A second request while the stop is under way returns the row, OK, and does not call the peer twice (the registry marks the request taken). A cancel and the run's own end racing: the first transition wins; the row's `Transition` carries `From`, and a refused one is read as it is for a late finish (`runs.go:278`).
- Rights: `Refuse`, `ownerOnly` and `readable`, as `GetRun`: an admin or identity off cancels any run, a person cancels the runs they started, anyone else gets NOT_FOUND.
- REST: `POST /v1/agents/runs/{id}/cancel`, JSON in, JSON out, no stream. A client that holds the SSE connection of `Run` or `WatchRun` sees the `cancelled` row on it.
- Errors: NOT_FOUND `run_not_found` (as above); UNAVAILABLE `no_run_table`; the peer's `CancelDispatch`: NOT_FOUND `dispatch_not_found` (the peer holds no live run for that person and caller run id: already ended), PERMISSION_DENIED as `Dispatch`. The caller maps `dispatch_not_found` to "the run ended before the cancel": the row is read again and returned.
- Tests: state table (the new moves allowed, nothing leaves `cancelled`, `Final()`), `TestCancelLocalRun`, `TestCancelDispatchedRunKeepsPatch` on the fixture peer with a fixture sandbox whose agent has written a file (the patch has it and `partial` is set, the VM destroyed after the copy-out, the row `cancelled`), a collect that fails (cancelled, no patch, reason in the event), a peer that never answers (15 s bound shortened in the test; cancelled, "not kept" row), idempotence (twice; after finish; after cancelled), another person's run is NOT_FOUND, the race with a finishing run, and the old rule: a caller that ends its call without `CancelRun` and without `keep_running` still stops the run and it ends `failed` as today. The one live proof is a cancel in a real VM, in the same supervised run as chunk 5 of #1253 (study 0066 section 7, step 7); not run here.
- Out of scope: a pause or resume, input to the agent, a patch from a peer that has already lost its VM, a `cancelling` state, cancel by task rather than by run.

### Usage events with tokens and cost

Exists: one `usage` event per claude run, at the end (`claude.go:273-275`); a `usage` event per round for chat agents (`chat.go:314-319`); the run row's token, cost and turns columns, set when the run ends (`runs.go:269-276`; `Run` fields 17 to 21, `agent.proto:363-415`); `Usage` fields 1 to 5 with cost 0 when the CLI gives none.

Missing, for a terminal that wants a running total:

1. A sandboxed claude run reports usage once, at the end; during the run there is none, and a cancelled run (C) has none at all, because the CLI sends its `result` line at the end only. The parser reads the `result` line's usage (`claudeLine`, `claude.go:234-239`) and no message-level usage; whether the CLI's `assistant` lines carry per-message usage is not checked here and is the first thing the PR checks. If they do, the parser sums them and sends `usage` per message with a `final` flag; if they do not, a cancelled run keeps 0 tokens and the row says so.
2. A new `Usage.final = 6` (bool): true on the end-of-run total, false on a running total, so a client does not add them up. `Usage` today says "so far" (`agent.proto:349`), which a client cannot tell from "the total".
3. The table keeps the `usage` events (B) so a reattach sees them.
4. Cost: 0 means "the CLI gave none", and also "not Anthropic's tokens" (`noCost`). Add `Usage.cost_known = 7` (bool) so 0 and unknown are not the same. A price table in ahto is not proposed.
5. The peer's `usage` event already rides the `Dispatch` stream as an `Event`; the caller forwards it (`dispatch.go:300-324`, no filter). No change on the wire.

Tests: usage forwarded and stored, `final` set once at the end, `cost_known` false for a non-Anthropic route. This is a fourth small PR, after A to C, and it is not a blocker for them.

### Capping guests on a test host

What the root sandbox host does today to cap one VM (Linux, cgroup v2, `ahto sandbox host`, `src/sandbox/firecracker/host_linux.go`, run as root by `sudo`; the gateway is a user):

- Per VM, through the jailer's options (`src/sandbox/firecracker/jail_linux.go:170-181`): `memory.max` = the guest's memory plus 128 MiB, `cpu.max` = vCPUs x 100000 per 100000 (a hard share of whole CPUs), `pids.max` 64 (`:26-29`), `RLIMIT_FSIZE` at the work disk size, `no-file` 1024, a new PID namespace, one uid per VM (`UIDBase` 900000, `provider.go:24`), no network device (`vm.go:93-104` refuses any other device or machine shape).
- Defaults and bounds: 512 MiB, 1 vCPU, a 1024 MiB work disk (`provider.go:17-19`); at most 8192 MiB, 8 vCPUs and 16384 MiB (`:20-22`); at most 64 sandboxes (`:25`, `MaxSandboxes`). The agent run takes the defaults: `sandboxed.go:212` sets no size. The host also caps its own open connections (`host_linux.go:29`).
- Where the group sits: below `/sys/fs/cgroup`, as `ahto-sandbox` (`provider.go:46-48`, `:84-86`; `jail_linux.go:23-24`), one child per VM. It is not below a user's slice. Nothing in the code read sets a limit on the parent group, so 64 VMs of 512 MiB are 32 GiB of guest memory plus overhead with no total cap other than the machine's.

Why it sits outside `scripts/scratch-run.sh`'s memory scope: the script puts the command it runs in a user systemd scope (`MemoryMax`, no swap), or a cgroup v2 child, and says which in its summary line (`scripts/scratch-run.sh:28-33`). The sandbox host is started as root by its own `sudo` line and its jailer places each Firecracker process in `/sys/fs/cgroup/ahto-sandbox/<id>`, not in the scope. A peer gateway started inside the script is in the scope; the VMs it asks for are processes of the root host in another part of the tree, so their memory is charged to the VM's own group and not to the script's. The script's per-VM numbers hold (each VM is capped), but its total cap (for example 4 GB) does not count them, and its disk cap does not see the images and work disks the host writes under its own base directory unless the host is told to stage them in the script's folder (study 0066 section 7 says to). This is a reading of the code and the script; no host was touched.

Corrections to the numbers above, checked in the code on 2026-12-10: the per-VM cap is `memory.max` = guest MiB + 128 and `pids.max` 64 (`jail_linux.go:26-29`, `:176-178`); the default guest is 512 MiB (`provider.go:17`), the largest 8192 MiB (`:20`), and `DefaultMaxSandboxes` is 64 (`:25`), so 64 default VMs hold 32 GiB of guest memory plus 8 GiB of overhead (64 x 128 MiB) and the largest allowed guest is 8 GiB, with no parent limit. `ParentCgroup` (`provider.go:46-48`) only names the group; nothing sets `memory.max` or `pids.max` on it.

Decision (supervisor, 2026-12-10): this is a product gap, not a script gap, and it is closed before any real-VM run, in a new PR E (see the plan):
- The sandbox host sets `memory.max` and `pids.max` on the `ahto-sandbox` parent group at start, from new settings next to `parent_cgroup`: `agents.dispatch.firecracker.parent_memory_mib`, default 2048 (2 GiB), raised by config; and `agents.dispatch.firecracker.parent_pids`, default 256. The safe default is on without any setting; 0 is not "no cap" but the default.
- A `Create` that would not fit (the sum of the live guests' limits plus the new one's `memory.max` over `parent_memory_mib`, or the pids over `parent_pids`) is refused with RESOURCE_EXHAUSTED and the reason `sandbox_host_full` (`ErrorInfo`, #1462 convention), with the cap and what is in use in the metadata. It is not queued.
- `scripts/scratch-run.sh`'s header says the VMs are capped by that setting, not by the script: the script's scope covers the gateway process only.
- The supervised proof uses one VM of 512 MiB under a 1 GiB parent cap, and checks the cap by reading `memory.max` of the parent group and refusing a second VM that does not fit.
- Tracked as an issue (see the plan, PR E); no run with a real VM starts before E merges.

### Owner decisions still open (stated, not answered; the supervisor's decisions of 2026-12-10 above leave these two open)

1. How the terminal authenticates to its loopback gateway. Today a loopback gateway with identity off takes the write token in `ahto-write` (`src/protocol/principal.go:33-39`); with identity on, a device key signs in and the session goes in `ahto-session`. The terminal's answer is that this is not decided. The designs above work with either: rights are the existing `GetRun` rights. The choice changes only who `ownerOnly` finds (identity off: everyone reads every run).
2. Which model access a peer's run uses: the peer's own credential, the peer's own list of models, or a local model on the peer (`agents.claude.models`, RFC 0030 "A dispatched run on a model of the peer"). The terminal can only pick from the peer's list. This is the peer owner's decision, not a design point here.

### Plan, order and what each PR proves

Final order (supervisor, 2026-12-10): A, E, B1, B2, C, D.

1. A (small): `State` message, the two early events, `Ask` drops them, and the stale `dispatch.go:73` comment fixed. No storage change. Terminal additions (2026-12-10, below): none.
2. E (before any real-VM run): the parent cgroup cap. The sandbox host sets `memory.max` and `pids.max` on `ahto-sandbox` from `parent_memory_mib` (default 2048) and `parent_pids` (default 256), refuses a `Create` that would not fit with `sandbox_host_full` (lower case, the rule below), and the `scripts/scratch-run.sh` docs say the VMs are capped by that setting. Touches `src/sandbox/firecracker` only. Proof: one VM of 512 MiB under a 1 GiB parent cap.
3. B1: `keep_running` with the caps `too_many_detached_runs` (the limit and the count in its metadata, and in `ListRunsResponse.detached`), the `activeRuns` registry, the reader-optional `follow`, the `text`/`usage`/`error` rows, and the kept diff with `runs.max_diff_mib` and `runs.diff_budget_mib`. Terminal additions: `truncated` and `full_bytes` on every cut row, the full final answer kept whole under `runs.max_answer_kib` (default 256) and returned by `GetRun`, the diff returned by `GetRun`, and `Run.kept_until`.
4. B2: `WatchRun`, `seq` on `RunResponse`, SSE `id:` and `Last-Event-ID`, the heartbeat, and a doc comment that a reattach may see cut text (rows marked `truncated`). Terminal additions: a `ListRuns` state filter `live`, and a test that SSE works on plain HTTP/1.1 with no `Accept-Encoding` and with compression offered. Touches `src/protocol/http.go`, which every gateway links; the PR body says so, and the existing SSE tests run.
5. C: the `cancelled` state, `CancelRun`, `CancelDispatch`, the `stop` context and the partial collect. Terminal addition: `CancelRunResponse` carries the run's state after the call and `stopping`.
6. D: usage (`final`, `cost_known`, per-message sums if the CLI sends them). Terminal additions: none; the kept rows of B1 already include `usage`.

Each PR is generated with `mise run proto`, checked with `proto:check`, and changes docs/agents.md and the REST reference with the call. D comes after C and may move earlier after B1 only if the supervisor says so. B1, B2 and C need the reasons of #1462 merged; so does E for `sandbox_host_full`. Reasons are lower snake case (the rule in the 2026-12-10 terminal additions below).


### Duplicates and stale text found while reading

- `src/agent/dispatch.go:73` still says a run gets MCP "for MCP (the caller's mcp flag, or agents.claude.sandbox_mcp here)" and the #1313 body says OR; the decision of 2026-12-09 is AND (`dispatch.go:433-438`). Fixed inside PR A (decided 2026-12-10).
- The run table's `RunEvent.kind` comment (`agent.proto:421-422`) lists `usage`, but `follow` never writes one (`runs.go:204-282`); B1 makes the comment true.
- Two writers of "what the agent did": the run table's events and the agent tap (RFC 0045). `WatchRun` reads the table, so no third log is made.

### Update 2026-12-10, later: the terminal's six additions and lower-case reasons

Design only. No code, no proto change and no run. The terminal session's answer to the three changes above gave six additions; the supervisor accepted them as design input on 2026-12-10. Code read at origin/main ca692edb (2026-12-10). Each addition names the plan entry it lands in (A, E, B1, B2, C, D); the entries above are edited to point here. Where this subsection and an earlier sentence differ, this subsection wins.

#### Convention: every ErrorInfo reason is lower snake case

The reasons already shipping are lower snake case: `path_not_found`, `repository_not_found` (`src/source/missingpath_test.go:67`, `:142`) and `ambiguous` (`query.Ambiguous`, `src/source/source.go:1065`). The rule, stated once: every `ErrorInfo` reason ahto sends is lower snake case, in every service. The section above is changed to match: `too_many_detached_runs`, `run_not_found`, `no_run_table`, `sandbox_host_full`, `after_seq_negative`, `keep_running_needs_run_table`, `dispatch_not_found`. The sentence about #1462 no longer says "upper-case". A test per new reason in each PR reads `details[0].reason` and compares the lower-case word; whether #1462 should also test the rule for every reason it builds is for that PR.

#### Addition 1 (B1, B2): a cut row says so, and the full answer is kept

- Every kept row cut at 8 KiB (`MaxText`, `src/runs/store.go:505-513`) carries `truncated: true` and `full_bytes`, the byte length before the cut. Two new fields on `RunEvent`, and on the `Event` a watcher gets from the table. A row that was not cut has neither. A client no longer has to guess that 8192 bytes means a cut.
- `GetRun` returns the full final answer and the patch (the diff kept by B1). The answer is stored whole in the run row, not as an event row, under a stated bound: a new setting `runs.max_answer_kib`, default 256, in the style of `runs.max_diff_mib` (retention is the existing `runs.keep`). An answer over the bound is cut at the bound and marked `truncated` with its `full_bytes`; 0 turns the stored answer off, and `GetRun` then returns the 8 KiB row as today. New fields on `Run`: `answer`, `answer_truncated` and `answer_bytes`; the diff is a `patch_diff` field read under the same rights as `GetRun`.
- Tool results stay cut at 8 KiB, but marked as above. A tool result is raw material, often large, and a terminal that wants it watches the first connection.
- Alternative considered: `GET /v1/agents/runs/{id}/rows/{seq}` to fetch one row whole. Not now: it needs every kept row stored whole, which is the unbounded store the 8 KiB cut was meant to avoid, and a second path to authorise. The two things a terminal needs after a run, the answer and the diff, are bounded and kept; the marked cut tells the rest where it stopped. Revisit if a client asks for whole tool results.

#### Addition 2 (B2): SSE on plain HTTP/1.1, with no compression

What the gateway does today, read in the code:

- The REST stream handler (`src/protocol/http.go:265-300`) sets `Content-Type: text/event-stream` and `Cache-Control: no-cache`, writes `event:` and `data:` lines and flushes after each (`http.NewResponseController(w).Flush()`, `:282-290`). It never reads `Accept-Encoding` and never compresses; it does not use `Encode` or `Encoding`.
- Compression exists only on the Arrow answers: `Encoding(r)` reads `Accept-Encoding` (`src/protocol/encode.go:22-43`: zstd, else gzip, else none) and is called only from `src/protocol/arrowquery.go:74` and `src/source/arrow.go:107-108`. No middleware wraps the router, so a client that sends no `Accept-Encoding`, or `identity`, gets the stream as written; one that sends `gzip` gets the same bytes uncompressed.
- HTTP/1.1 is on: `ServeListener` sets `SetHTTP1(true)` next to HTTP/2 and h2c (`src/protocol/server.go:27-31`), and there is no write timeout, "a server-sent event stream stays open as long as its rpc" (`:26`). Over HTTP/1.1 an event stream with no `Content-Length` is sent chunked by the standard library, flushed per event.
- The existing test `src/protocol/protocol_test.go:207-219` reads a stream with Go's default client (HTTP/1.1 on a plain port) and checks `message,message,end`, but does not pin the request headers.

B2 adds a test: a raw HTTP/1.1 client with no `Accept-Encoding` reads a `WatchRun` stream event by event as each is flushed (not at the end), the response has no `Content-Encoding`, and a second request offering `Accept-Encoding: gzip, zstd` gets the same, uncompressed, stream. This pins the property the terminal depends on, so a later compression middleware cannot silently break it. No code change is expected beyond the `id:` line B2 already adds.

#### Addition 3 (B2): `ListRuns` with a `live` filter

Checked: `ListRuns` already filters by state. `ListRunsRequest.states` (`proto/ahto/agent/v1/agent.proto:440-441`) takes state names and `ListRuns` refuses a name that is not one of `runs.States` (`src/agent/runs.go:419-427`, filter built from `StartedBy`, `Agent`, `Peer`, `States`). It is already mine only by the existing rights: `ownerOnly` sets `StartedBy` for anyone but an admin or a gateway with identity off (`runs.go:402`, `:419`).

What is missing is a name for "every non-final state". B2 adds the value `live` to `states` (so a client does not list `queued`, `assigned` and `running` and break when a state is added): `live` expands to every state for which `Final()` is false (`src/runs/state.go`; `cancelled` joins the final ones in C). It can be combined with other names, and the rights do not change.

#### Addition 4 (B1): the detached-run limit, and where to read it

- Defaults stay: `agents.max_detached_per_person` 2, `agents.max_detached` 8.
- Where to expose the limit and the current count: a field on the `ListRuns` response, not on `GetInfo` or `/healthz`. Why: `GetInfo` (`proto/ahto/base/v1/base.proto:85`) and `/healthz` (`src/protocol/http.go:111`) belong to every gateway and know nothing of agents, and `/healthz` is for a process check; the limit and the count are agent facts under the agent's rights. `ListRuns` is already per person (`ownerOnly`), a terminal that asks "what is live" with the `live` filter gets the answer in the same call, and the count of the person's own detached runs leaks nothing of other people. New message `Detached { int32 mine = 1; int32 per_person_limit = 2; int32 gateway = 3; int32 gateway_limit = 4; }` as `ListRunsResponse.detached = 3`, always set, 0 limits meaning the setting turns detaching off. The gateway count is a bare number across people, no names or ids.
- The refusal carries the same facts: RESOURCE_EXHAUSTED with reason `too_many_detached_runs` and `ErrorInfo` metadata `cap` (`person` or `gateway`), `limit`, `count` and, for the other cap, `person_limit` and `person_count`, as strings.

#### Addition 5 (C): the answer of `CancelRun`

`CancelRunResponse` gains `bool stopping = 2`. `run` is the row after the call (its `state`), and `stopping` is true while the peer stop is under way: the row is still `running` and the partial collect has not ended. A client reads `state` and `stopping` together: `running` with `stopping: true` means wait; `cancelled` with `stopping: false` means done; a run that was already final comes back unchanged with `stopping: false`. This replaces "the row as it is when the request was taken". A second request while the stop is under way returns `stopping: true` as well, without a second peer call.

#### Addition 6 (B1): `kept_until` on every run row

`Run` gains `kept_until` (RFC 3339, UTC, field 24, after `failed_tool_calls` = 23), so a terminal knows how long it can reattach and read the answer and diff. It is the run's end time plus `runs.keep` (`Keep`, default 30 days, `src/runs/store.go:40-45`); a run that has not ended carries its start time plus `Keep`, replaced when it ends, so the field is never empty. Pruning runs every hour (`PruneEvery`), so a row can outlive `kept_until` by up to an hour. It is set by every call that returns a `Run`: `GetRun`, `ListRuns`, `Ask` and `CancelRun`.

#### What each addition lands in

| Addition | Plan entry | Proof in that PR |
| --- | --- | --- |
| 1 truncated rows, full answer | B1 (row fields, answer store, `GetRun`), B2 (watch rows marked) | a 20 KiB answer is cut in the row with `full_bytes`, whole in `GetRun`; over `runs.max_answer_kib` it is marked |
| 2 SSE on HTTP/1.1 | B2 | the raw-client test above |
| 3 `live` filter | B2 | `live` lists queued, assigned and running; another person's runs are not listed |
| 4 detached limit and count | B1 | refusal metadata and `ListRunsResponse.detached` agree |
| 5 `stopping` | C | `stopping` true mid-stop, false after |
| 6 `kept_until` | B1 | equals end plus `Keep`; live rows carry start plus `Keep` |

A and D take nothing new; E takes only the lower-case `sandbox_host_full`.

## Update 2026-12-11: the host's bounded stop, its disk bound and `sandbox exec` (refs 1253)

Asked: before the one supervised real-VM proof, close the gaps its run sheet (2026-12-10, from main
`79fc4dff`) found, so the proof runs only shipped code: a command that makes one guest, runs one
command and destroys it (the sheet used a ten-line Python client); a stop of the root host with a
stated bound; and a disk bound for the host's folder, which `scripts/scratch-run.sh` does not
count.

Found (code at main `34eb0350`, 2026-12-11): `Host.Serve` already stopped on SIGTERM and SIGINT
(the context of `ahto sandbox host`) and `Provider.Close` destroyed guests one after another with
no deadline over the whole stop. `Sweep` already killed and removed every cgroup and jail of an
earlier host and `StartHost` already replaced a stale socket and the staged copies; the gap was a
guest cgroup with a group below it, which `os.Remove` refuses. The base folder had no bound at all.

Decided and built:

- `ahto sandbox exec [--socket S] [--mem-mib N] [--timeout D] -- COMMAND...` (`cli/sandbox_exec.go`)
  is a client of the existing `Remote` provider (`NewRemote`, `Create`, `Exec`, `Destroy`): no new
  wire protocol. A refusal prints its reason and the text; the exit code is the command's. It is in
  the full build only: the light build (`ahto_light`, `src/light`) is a thin client of
  `ahto query-service` and has no `sandbox` command, and `cli` links DuckDB.
- Stop bound: `HostStopTimeout` = 30 s (`host_linux.go`). `shutdownWithin` runs the stop under it;
  past it the host kills the parent cgroup (`cgroup.kill`), answers the stop request with an error
  and exits non-zero. `Provider.Close` destroys guests in parallel, so many guests cost one kill
  wait, not one each. `cgroup2.Kill` removes the groups below a guest's group, deepest first.
- Disk bound: `--max-disk-mib` (`Config.MaxDiskMiB`, default 8192, at least 1024). `Create` refuses
  a sandbox when the folder's real blocks (hard links once, sparse as written) plus its whole work
  disk pass it, with `sandbox_disk_full` (`sandbox.ReasonDiskFull`, lower snake case through
  `protocol.ReasonStatus`). `sandbox.FullError` gained `Disk`; `sandbox.RefusalReason` replaces the
  one-reason test in the host's reply and in `hostFullStatus`. The check reads the folder before the
  slot is taken, so two creates at the same moment may both pass; the sandbox count bounds the excess.

Tests: `TestHostSignalDestroysEveryGuestWithinTheBound`, `TestHostStopGivesUpAtTheBound`,
`TestSweepRemovesWhatAKilledHostLeft`, `TestHostDiskFullReasonRoundTrip`,
`TestDirUsedMiBCountsBlocksOnceAndSparseAsWritten`, `TestProviderAdmitDisk`, `TestCheckDisk`,
`TestKillRemovesGroupsBelow`, `TestRunSandboxExec*`. Not run live: no real host, no real cgroupfs, no
SIGKILLed real host; the Linux-only tests ran in CI only.

Added 2026-12-11, same update: the live test `TestLiveHostParentCap`
(`src/sandbox/firecracker/live_host_cap_linux_test.go`), run by the CI job `firecracker root tests`
with the other root tests (the same `AHTO_FIRECRACKER_LIVE=1` gate, no workflow change). It starts
the root host with `--parent-memory-mib 1024` and the default parent pids, reads the parent
group's `memory.max` and `pids.max` back, makes a guest of 512 MiB through `Remote` (the client
`sandbox exec` uses) and runs a command in it, reads `memory.current` of the parent (above 0 and
within `memory.max`), checks that a second guest of 512 MiB is refused with `sandbox_host_full`
(2 x (512 + 128) MiB is over 1024), then sends SIGTERM to the host with the first guest alive and
checks that it stops within `HostStopTimeout` and leaves no guest group, parent group, folder or
VMM process. `TestLiveHost` and it share `liveHostOptions`.

Added 2026-12-11, same update: the live test `TestLiveHostKilledSweep`
(`src/sandbox/firecracker/live_host_kill_linux_test.go`) covers the SIGKILLed host. The host runs
as a child process (a copy of the test binary running `TestLiveHostKillChild`, so the kill does not
take the test with it) with one live guest held by the same user gateway as `TestLiveHostParentCap`
(`startLiveCapGateway`, now shared). The test records the VMM processes, kills the host with
SIGKILL, sets the parent group's `memory.max` and `pids.max` to `max`, starts a new host on the
same folder and parent group, and checks that the guest group, the jail folder and the VMM process
are gone and the parent limits are written again; then it stops the new host and checks nothing is
left. Open item: it is written and lint-clean but has not run yet, since no Linux test host with
KVM was available in this session; the first run is the CI job `firecracker root tests`. The CI
PASS loop in `sandbox.yml` does not name it, so it will not count until a separate workflow
change adds `TestLiveHostKilledSweep` and `TestLiveHostParentCap` to it.

### Update 2026-12-11: B1 hold fixes (PR 1472)

What was asked: a security read of B1 found its rights, caps, bounds and the old path sound
and held it on four points. Found: (1) `detach` used `context.WithoutCancel` and nothing
cancelled a kept run when the gateway closed, so agent processes and sandbox VMs were left to
process exit and the rows stayed `running` until the lease marked them lost; (2) five cases had
no test; (3) the retention of the answer and the diff, and the shared cap, were not said
plainly; (4) a backend that never closes its channel would keep the place for ever.

Decided and built: the detached counter keeps the cancel function of every kept run
(`src/agent/detached.go`); `Server.StopKept` (`src/agent/service.go`) cancels them all, refuses
new ones (`shutting_down`) and waits up to `KeptStopWait` = 30 seconds for each to end and write
its final state; `cli/settings.go` calls it before the run table closes. The wait is a bound, not
a promise: past it the rows fall back to the lease. `follow` stops reading the agent's channel
after the run's life, `RunCredentialTTL(agent timeout)`, ends the row `failed` and cancels the
backend, so the place is always given back (`Info.Timeout` carries the agent's timeout). Tests:
`TestStopKeptEndsLiveRuns`, `TestAdmitOneSlotLeft`, `TestSlotFreedAfterFailedKeptRun`,
`TestKeptRunEndsAtItsTimeLimit`, `TestKeptRunAnswerAndDiffAreThePersons`,
`TestMigration00016OnPopulatedTable` (up on a populated table, down, up), `TestCutIsOnARuneBoundary`.
The retention and cap facts are in docs/agents.md, section "A run that outlives its call".

### Update 2026-12-11: B2 built (watch a run and reattach)

What was asked: build B2 as the RFC says: `WatchRun`, `seq` on `RunResponse`, SSE `id:` and
`Last-Event-ID`, the heartbeat, cut rows marked, SSE on plain HTTP/1.1 with no compression
(addition 2) and the `live` filter (addition 3), on top of B1 (#1472, 870867a5).

Found (origin/main 54a60f0f, 2026-12-11): B1 already gave the store `Changed()` (a
`broadcast.Signal` woken by every write, `src/runs/store.go`), `Events(after, limit)` and the
`truncated`/`full_bytes` columns, so `WatchRun` is a read loop over them, the pattern of
`function.WatchRuns` (`src/function/service.go`): take the signal, read, send, wait. The
gateway's stream already rechecks grants every 30 s (`protocol.Stream.watch`); the REST SSE writer
(`src/protocol/http.go`) is the one writer every server stream uses and had no `id:`, no
`Last-Event-ID` and no keep-alive.

Built:
- `proto`: `rpc WatchRun` (`GET /v1/agents/runs/{id}/watch`), `WatchRunRequest`,
  `RunResponse.seq = 3`, `Event.truncated = 9` and `Event.full_bytes = 10`, the `live` name in
  `ListRunsRequest.states`. Generated with `mise run proto`.
- `src/agent/watch.go`: `WatchRun`. Per turn it takes `Changed()`, reads the run state, then the
  events after `after_seq`, sends them, and ends when the state read was final and all events
  are sent; the wait is the signal, a 1 s poll as a floor, and a 15 s beat that reads the
  caller's rights again (`ownerOnly`, `readable`, as `GetRun`). `Run` sets `seq` through
  `agent.Event.Seq`, filled by the recorder from the row it wrote.
- Reasons `run_not_found`, `no_run_table`, `after_seq_negative` (`src/agent/runs.go`, through
  `protocol.ReasonStatus`); `runErr` and `table()` now carry them for `GetRun`, `ListRuns` and
  `ListRunEvents` too (same status codes as before; one more detail).
- `src/protocol/http.go` (every gateway links it): an `id:` line on any message with a positive
  int64 `seq` field; `Last-Event-ID` fills `after_seq` for a server stream whose input has that
  field and whose query has none; a `: heartbeat` comment every 15 s on a quiet stream, from a
  reader goroutine so the wait never blocks the writer. No compression was added, and the
  stream stays chunked and flushed per event.
- `ListRuns` `states: ["live"]` expands to every state for which `Final()` is false.
- Docs: docs/agents.md, "Watching a run" and the REST table.

The RFC proposed no MCP tool for `WatchRun`; the gateway makes one for every rpc (`agent_watch_run`, a collected page like `function_watch_runs`), so there is one. The RFC has `WatchRun` reply with `RunResponse`; `buf lint` refuses a message shared by two rpcs and wants `WatchRunResponse`, so it has its own message with the same three fields (`event`, `run_id`, `seq`). The CI run of the first push failed on these two and on the rpc count in docs/gateway.md; fixed in a second push.

Choices where the RFC left room (smallest taken): the heartbeat comment is written by the
shared SSE writer, so `Run` and every other REST stream get it too, instead of an empty message
only `WatchRun` sends; a `patch` row is sent as its summary text, and the diff stays in `GetRun`
(the RFC's "with the diff, when kept" is not built: the row holds only the summary, and a second
path to the diff would duplicate `GetRun`); a state row's event is `state.state` = the `to` state
and `state.peer`.

Proof: `TestWatchRunReattach` (a watcher attached to a live run follows it to the final state
row; a late watcher after the caller left sees every row the first connection saw, with the same
seq; `after_seq` resumes without repeats; past the last row is an empty clean end; the cut answer
row is marked), `TestWatchRunRights` (another person and an unknown run are `run_not_found`,
negative `after_seq`, standing taken back ends the stream at the next beat), `TestListRunsLive`,
`TestWatchRunSSEPlainHTTP1` (raw HTTP/1.1, no `Accept-Encoding`: the prompt row arrives while the
run is still waiting for the model, no `Content-Encoding`, chunked; with `gzip, zstd` offered the
same uncompressed stream; `id:` lines; `Last-Event-ID` resumes and the query wins),
`TestStreamHeartbeat`. Not proven live: a reattach across a real peer dispatch in a VM, and a
proxy in front of the gateway.

### Update 2026-12-11: B2 security read, three answers (PR 1498)

Asked by the security read of B2: (1) headers went out only after the first answer, so a reattach to
a quiet live run sent no byte and a proxy with a header timeout cut it; (2) no bound on watchers;
(3) a failed `AddEvent` loses the event with only a log line.

Found (2026-12-11, `src/protocol/limit.go`, `invoke.go`): `admitCall` and `admitRequest` are token
buckets per client that count calls started, not streams held open, so they do not bound watchers
(each polls `Get` and `Events` every second). `AddEvent` takes the next seq inside the write
(`src/runs/store.go`), so a failed write takes no seq.

Decided and built: (1) the one SSE writer, `writeEvents` in `src/protocol/http.go`, waits up to
`openAfter` (2 s) for the first answer, so a call that fails at once keeps its plain status
(`run_not_found` stays 404); after that it sends the headers and `: open`, then heartbeats.
Proof: `TestStreamQuietBeforeFirstMessage`, with `TestStreamHeartbeat`. (2) `protocol.limits.streams`
(default 8): the open server streams one person, or one client with no person, holds; the next is
`RESOURCE_EXHAUSTED` with reason `too_many_streams`, and `Stream.Close` frees the slot. It covers
only the long-lived streams (see the 2026-12-11 note below). Proof: `TestStreamsPerPerson`. (3) Chosen: write it down
as a known limit (docs/agents.md). A gap event would need a seq reserved before the write, a change
to the store for a case that only happens when the database write itself fails, and `GetRun` keeps
the final answer. Not proven live: a real proxy in front of the gateway.

#### Addition (2026-12-11): the stream limit counts only long-lived streams

Found in the re-read of #1498: `protocol.limits.streams` counted every server stream, but the web app
reads through streaming calls (`source.proto` has eight, `StreamQuery` first) and a page opens many at
once; on a public gateway with sign-in off everyone behind one proxy shares one key, so page loads
could have become 429s. Chosen (option a): a new method option `(ahto.options.v1.long_lived)`
(`proto/ahto/options/v1/options.proto`, field 51002) marks the streams that stay open: `Run`, `WatchRun`,
`Dispatch`, `Watch`, `WatchStatus`, `WatchSnapshots`, `WatchSyncJobs`, `WatchRuns`, `WatchPeers`,
`WatchTasks`, `WatchAgentTraffic`. `invoke` takes a slot only for those (`LongLived`, `src/protocol/mcp.go`,
sharing `methodOptions` with `Needs`). A stream that ends by itself is bounded by the call limiter. Why an
option and not a name rule alone: the option is read from the descriptor, also of a backend served by
reflection; `TestLongLivedStreamsMarked` fails when a stream named `Watch*`, `Follow*` or `Tail*` lacks it.
Proof: `TestOnlyLongLivedStreamsCount` (a ninth short `StreamQuery` is served while eight watches are open;
the ninth watch is `too_many_streams`). Web app: no code reads `too_many_streams`; a watch
(`keepOpen`, `ui/app/src/watch.ts:43-70`) treats any failure as a drop and opens again after 1 s, 2 s ...
30 s, showing the error text and keeping the last state (`useWatch`, `watch.ts:100-110`).

Note (2026-12-11, read on origin/main 087c074c): one web app tab holds at most one long-lived watch. Each view
opens one stream and no view opens two: `ui/app/src/views/code.tsx:110` (`followLake`, `WatchSnapshots`),
`views/lake.tsx:474` (`connectSyncJobs`, `WatchSyncJobs`), `views/tasks.tsx:161` (`WatchTasks`),
`views/functions.tsx:547` (`connectRuns`, `WatchRuns`) and `views/agent-tap.tsx:126` (`connectTraffic`,
`WatchAgentTraffic`). So the default of 8 long-lived streams per person is eight tabs, not eight
streams of one page, and a person who also keeps `WatchRun` watchers open (B2) has room for them.

### Update 2026-12-11: C built (cancel a run and keep its partial patch)

What was asked: build part C as the RFC says: `CancelRun`, the `cancelled` state, `CancelDispatch`, the `stop`
context and the partial collect, with addition 5 (`stopping`), on top of B1 (#1472) and B2 (#1498). PRD 0007
(every rpc described the same way and the API covers the CLI: the new rpcs carry the shared comment style, the
REST route and an MCP tool), ADR 0074 (two ids, a caller's request key is never an operation's identity: the
write takes an `Idempotency-Key`; nothing in C uses a key as a run's identity).

Found (origin/main 087c074c, 2026-12-11): there was no registry of live runs by run id; B1 kept only a cancel
function per kept run (`detached.cancel`, for `StopKept`), and a run with `keep_running` off had no handle at all
but its call's context. The state column of `runs` has a CHECK that names the six states (migration 00004), and
DuckDB cannot change a CHECK. `runStates` in `src/source/runs.go` was a hand copy of `runs.States`.

Built:
- `proto`: `rpc CancelRun` (`POST /v1/agents/runs/{id}/cancel`), `CancelDispatch`
  (`POST /v1/agents/dispatch/{run_id}/cancel`, `NEED_ADMIN`), `Patch.partial = 10`, the `cancelled` event kind.
  Neither is long-lived and neither has `idempotency_level`, so `keyed` (`src/protocol/limit.go`) takes both: the
  gateway keeps their answers under an `Idempotency-Key` like every write (`TestCancelRunIsKeyed`).
- `src/runs`: state `cancelled`, final, with `{queued, assigned, running}` to it; nothing leaves it; `Prune`
  takes it like the other final states. Migration 00018 rebuilds `runs` without the CHECK (every column and row
  kept; its Down reads cancelled as failed and puts the CHECK back). `runStates` is now built from `runs.States`.
- `src/agent/cancel.go`: the registry `activeRuns` (every run, kept or not, by id; `Server.start` gives each run
  its own cancel and `recorder.hold` registers it, released with the run's place), `CancelRun`, `CancelDispatch`.
  `CancelRun` reads the row under `Refuse`, `ownerOnly` and `readable`; a final run is returned unchanged
  (`stopping` false); a non-final run this gateway does not hold is `run_not_found`; the first request takes the
  cancel (a `cancel` row), stops the run and answers `stopping` true; a second request stops nothing twice.
- Stopping reuses what was there. A local run: ending its context, the same context `StopKept` ends (no second
  cancel path). A run on a peer: `CancelDispatch` at the peer (bounded by `cancelBound`, 15 s); past the bound the
  caller ends the context, which closes the call and stops the run on the peer and destroys the sandbox as when a
  caller leaves, and the row says the patch was not kept. `dispatch_not_found` takes the cancel back.
- The end. `recorder.follow` is the one place a row ends: a cancel taken, or a `cancelled` event from the peer,
  makes the end `cancelled` (usage, answer and patch kept) in place of `failed` or `finished`; the client has a
  `cancelled` event before `done`; a finish after the row is cancelled is a `late_finish` row, as after `lost`; a
  run cancelled before the peer took it ends `cancelled`, not `failed`. A watcher's last row is the `state` row.
- The peer: `hold` keeps a stop function per dispatched run (`liveMu`, was a bool map), `CancelDispatch` finds it
  by person and caller run id. `sandboxRun.stop` ends the agent's `Exec` only; `run` then collects the diff as for
  a finished run, marks the `Patch` `partial`, sends `patch`, `cancelled`, `done`, and `Destroy` runs after the
  copy-out. A collect that fails sends only `cancelled` with the reason. The run's own context ending (the caller
  left) still kills the run with no patch.
- `ahto agent run` prints a `cancelled` event. No command to cancel was added: the RFC asks for none, and the
  call is on REST, gRPC and MCP (`agent_cancel_run`).

Proof (all with `-race`): `TestCancelLocalRun`, `TestCancelKeptRunAsAdmin`, `TestCancelRunNotHeld`,
`TestCancelDispatchedRunKeepsPatch` (partial patch and diff kept, sandbox order collect then destroy),
`TestCancelDispatchedCollectFails`, `TestCancelPeerNeverAnswers`, `TestCancelRaceWithTheEnd`,
`TestCancelBeforeAccepted`, `TestCallerLeavingStillFailsRun`, `TestCancelDispatchRights`,
`TestSandboxedStopAndLeave`, `TestCancelledIsFinal`, `TestMigration00018RunCancelled`, `TestCancelRunIsKeyed`.
Not proven live: a cancel in a real VM (step 7 of study 0066, chunk 5 of #1253). Not built: the web app's run
state lists (`ui/app/src/debug.ts` `RUN_STATES`) do not name `cancelled`; the UI is not touched here.

#### Update 2026-12-11: review points on C (stop in setup, collect bound, settled cancel)

A security read of C found no access hole and asked for five changes, built on the same PR:

- A stop during the setup. `sandboxRun.run` now ends the tree's making, the boot, the copy-in and the unpack on a context that the stop request ends (the same context the agent's command runs on), so a cancel is seen at once and not when the agent starts. A run stopped there ends `cancelled` with no patch (there is nothing to collect) and a `cancelled` event that says so; the sandbox is destroyed as always. Proof: `TestSandboxedStopDuringSetup` (boot, copy-in).
- A bound on the collect after a stop. A finished run's collect keeps `setupTimeout` (5 min). After a stop the whole collect step, its copy-outs included, is bound by `stoppedCollectTimeout` (30 s); a guest that stalls it no longer holds the run in `running` for 5 min while a second cancel can do nothing. Past the bound the run ends `cancelled` without the patch and the event says the patch was not kept. Proof: `TestSandboxedStopCollectBound`.
- One decision on the end. `liveRun.settle` reads the cancel under the run's lock and makes it final; `stop` takes the cancel back on `dispatch_not_found` only before that, and `request` takes nothing after a settle as not cancelled. The recorder settles once, at the `done` event or the end of the stream, and uses that one answer for the client's `cancelled` event, the row's state and the late-finish row, so a run is never finished in one place and cancelled in another. A run settled as cancelled while the peer answers `dispatch_not_found` stays cancelled (the cancel came while it was ending), with its answer kept. Proof: `TestLiveRunSettleClosesTheWindow`, `TestLiveRunLateRequest`, `TestCancelRacesNaturalFinish` (-race, -count=20).
- Tests added: `TestCancelTwice` (four at once, one ask to the peer, one `cancel` row), `TestCancelFinalRun` (finished, failed and cancelled runs come back unchanged, log unchanged), `TestCancelRacesNaturalFinish` (a cancel racing a local run's natural end lands on one consistent end).
- The migration test compares every column of six rows (one per state the old CHECK allows) before and after Up, then a seventh cancelled row through Down (which turns it into failed and changes nothing else) and Up again. `docs/agents.md` says that Down turns `cancelled` into `failed`.

### Update 2026-12-11: D built (usage events say whether they are final and whether the cost is known)

What was asked: part D as the RFC says (section "Usage events with tokens and cost"), on top of A, B1, B2 and C.
PRD 0007 (the API describes a field the same way everywhere), ADR 0074 (no key is an identity; nothing here uses one).

Found (2026-12-11), the first check of the PR. The CLI's `assistant` lines do carry per-message usage. No fixture
in the repo shows it (`cli_test.go`, `dispatch_test.go` have assistant lines with no `usage`), so the source is the
Claude Agent SDK's public cost-tracking page (code.claude.com/docs/en/agent-sdk/cost-tracking, read 2026-12-11):
each assistant message holds `message.id` and `message.usage`; parallel tool calls in one turn are several lines
with the same id and identical usage, to be counted once; the per-message `output_tokens` is a placeholder (the
count at `message_start`), and the real output total is only on the `result` line; `total_cost_usd` is a client-side
estimate. Not run against a real CLI here.

Decided and built:
- `claudeLine` reads `message.id` and `message.usage`. The parser counts each id once and sends a running `usage`
  event per new message (`final` false): input (with cache creation), cached and turns are sound; output is a lower
  bound (the placeholder). A cancelled run (C) therefore keeps its last running total in the row, with output
  understated, and no event says `final`; the price is unknown.
- `Usage.final = 6`: true on the end-of-run total (the `result` line; the chat agent's last round or failed round;
  codex's `turn.completed`), false on a running total. A later event replaces an earlier one.
- `Usage.cost_known = 7`: true only when the CLI gave `total_cost_usd` and the route is Anthropic's (`noCost` off).
  `total_cost_usd` is now read as a pointer so "absent" and 0 differ. Running totals and chat agents have it false.
  No price table.
- The run table already kept `usage` events (B1); the row text now starts with `running:` or `final:` and says
  `cost unknown`. The row's columns are set from the last usage the run had, so a cancelled run keeps its running total.
  `WatchRun` reads the same rows, so a reattach sees them. The peer's usage rides `Dispatch` as an `Event` and the
  caller forwards it with no filter; the test checks it end to end.
- Tests: `TestClaudeParserRunningUsage`, `TestDispatchUsageForwardedAndStored`, `TestCancelledRunKeepsRunningUsage`.
- UI check: `RUN_STATES` in `ui/app/src/debug.ts:988` still lists six states and lacks `cancelled` (not edited here).
- Duplicate found: `Usage` is converted by hand in `usagePB` and in the Dispatch reader (`service.go`), two copies of
  one mapping; both took the two fields here. A shared converter would remove the pair.

## Update 2026-12-11: the debugger names a cancelled run (part C, web UI)

Asked: since CancelRun (#1501) a run can end `cancelled`; the debugger must show it as cancelled, not as an unknown state.

Found (main `0cd79797`, `ui/app`): the run states are listed in one place, `RUN_STATES` in `src/debug.ts`, and worded by one function, `runStateText`; every page that shows a state (the Runs list, a run's page and its log, Home's runs panel) reads that function. They stopped at `lost`, so a `cancelled` run showed its raw word in lower case with a grey tone, and the Runs page had no view for it. A second list, `RUN_VIEWS` in `views/debugger.tsx`, repeated the four ends by hand and had no cancelled filter. `runOpen` is correct already (a cancelled run is not open). `src/runs/state.go` and the proto comment on `AgentRun.state` are the server's lists and already name `cancelled`.

Decided and built: `cancelled` joins `RUN_STATES` as the fourth end, `runStateText` words it "Cancelled" with the quiet tone (it is a choice, not a fault, so not the `bad` of failed nor the `warn` of lost), and `exitText` says "None: the run was cancelled before it ended." when no exit code was kept. `RUN_VIEWS` moves to `debug.ts` and is built from `RUN_STATES` and `runStateText`, so the Runs page gets a Cancelled view and a future end state needs one edit. Tests: `test/debug.test.ts` (the label and tone, `runOpen`, a label for every state, the view list, the exit text).

Not done: a cancel button. The page only reads runs; `CancelRun` (and its `stopping` answer) is called from the CLI and the API.

## Update 2026-12-11: CancelRun lost a race with the run's own end (part C)

Asked: `TestCancelLocalRun` (#1501) turned the check of an unrelated PR red (`cancel_test.go:88: NotFound: no run ...`).

Found (main `92570350`): `CancelRun` (src/agent/cancel.go) read the row, saw it not final, then looked the run up in the registry of live runs. A run that ends removes itself from the registry after it writes its final row, so a cancel that read the row just before the end and looked up just after it found no live run and answered NOT_FOUND for the caller's own run. This is a bug in the cancel path, not only in the test: a second cancel sent while the first one is stopping the run, or a cancel as the run ends by itself, got an error instead of the row. Reproduced under load (12 parallel `-race` copies, 25 runs each): 2 failures in 300 of `TestCancelLocalRun`, both at the second cancel; a new test that cancels from 8 callers while the run ends failed 12 times in 20.

Decided and built: when the registry has no live run, `CancelRun` reads the row again and answers a final row as it does for the first read; only a row that is still not final (a run another gateway holds, which the table marks lost when its lease runs out) stays NOT_FOUND. Test: `TestCancelRacingTheRunsEndAnswersTheRow`; after the change 0 failures in 300 and in 50 `-race` runs of the original test, 0 in 20 of the new one.

Not proven: a cancel on a live gateway under real load; no live data was read.

## Update 2026-12-11: the stored run carries cost_known (part D, gap left by #1510)

Asked: the Runs list and a run row showed $0 for an unknown price, because only `Usage` carried `cost_known`; the stored run kept `cost_usd` alone.

Found (main `0e442f4d`): `Run` (`agent.proto`) and the `runs` table had `cost_usd` and no flag; the one write path is `Store.Transition` in `src/runs/store.go` (the final usage from `src/agent/runs.go`); the one read path is `scanRun` (Get, List and the watch paths all use it); the `runs` and `run_changes` SQL tables (`src/runs/patch.go`) and the `run_summary` function (`src/source/runs.go`) list the columns by hand.

Decided and built: `bool cost_known = 30` on `Run` (an added field, not a breaking change); a `cost_known` column on `runs` (migration 00019); `runs.Usage.CostKnown` written with the final usage and read by `scanRun`, returned by `runPB` and exposed in `runs`, `run_changes` and `run_summary`. The honest default for a row from before the column: `cost_usd > 0` reads known, a cost of 0 or none reads unknown (never "free"); Down drops the column. The two hand conversions of `Usage` named above are folded into one `usageFromPB` beside `usagePB` in `src/agent/service.go`. Tests: `TestMigration00019RunCostKnown` (populated database, up and down), `TestUsageCostKnownStored`, `TestDispatchUsageForwardedAndStored` and `TestDispatchUnknownPriceStoredUnknown` (stored row, GetRun, ListRuns).

Not done: the web UI still prints the number; showing "unknown" for `cost_known` false follows in the UI lane.

## Update 2026-12-12: the debugger shows cost unknown (UI half of part D)

Asked: the debugger's run usage printed `$0.00` for a run whose price the gateway does not know; #1514 adds `bool cost_known = 30` to `Run`.

Found (main `b4541341`): the gateway marshals every REST answer with `transcode.ToJSON`, which uses `UseProtoNames` and `EmitUnpopulated` (`src/protocol/transcode/bind.go`), so a false `cost_known` is written as `false`; only the sparse MCP answers prune it, and a gateway without #1514 sends no field. The only print site of a cost is the run page's usage rows (`usageRows` in `ui/app/src/views/debugger.tsx`); the Runs list and Home show no cost.

Decided and built: one rule, `runCostKnown` in `ui/app/src/debug.ts`: known when `cost_known === true`; when the field is absent, known only if `cost_usd > 0`; otherwise unknown. `runUsage` carries it as `costKnown` and `costText` prints either the dollars or a muted "cost unknown". Test in `ui/app/test/debug.test.ts`.

Not proven: against a live gateway; the demo has no runs table.
