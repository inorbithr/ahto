---
kind: rfc
number: 34
title: Organizations on a node, and what a node shares with each
status: draft
date: 2026-12-01
public: false
summary: "An organization is an RFC 0008 network; nothing new is named. A node may now be in several networks at once, each with its own key, host and listen addresses, so the organizations cannot link it. What a node shares with a network is a list in that network's settings, `share`, with repository globs and read or run access. Nothing is shared by default, and settings, keys and local runs are never shareable. A read-only P2PService lists the networks and what this node shares in each, so a client can show Personal next to each organization; the client keeps the chosen network in its URL, never on the server. A node joins with a CA-signed invite whose fingerprint is checked out of band, then the existing admit. The demo gets an organization network that ahto deploys."
---

# Organizations on a node, and what a node shares with each

## Asked (owner, 2026-12-01)

"btw the demo p2p is bootstrap and I am thinking how can we create on that demo itself actual
ahto network and then have it connected to my local mac but (a) mac has some data I don't want
to share like some repos [...] that is private repos and things so when connected to ahto
network I should get some other view where I can switch between networks or pesonal stuff."

Then: "so basically like introducing organizations", and the screens go to the UI and site
session while this session builds the backend.

## What exists (read 2026-12-01, main at 3e48f9e)

- **An organization is already a network** (RFC 0008, Words): its own CA, membership log,
  protocols under `/ahto/<id>/`, and private DHT. `p2p.Network` in `src/p2p/settings.go` holds
  `id`, `ca`, `admission`, `key_file`, `psk_file`, `bootstrap`, `peers`, `authority` and
  `audit`.
- **One network per process.** `Settings.Validate` refuses a second one ("one network for
  now"), and `serveP2P` (`cli/p2p.go`) starts `Network("")`. The listen addresses are global
  (`p2p.listen`).
- **Keys are already per network** (`<id>.key`), so a node in two networks has two peer IDs.
- **Nothing but membership crosses the network yet.** The stream handlers are members, lease
  and cosign. Lake files, snapshot announcements and forwarded rpcs are RFC 0008 chunk 5,
  not built. The `rpcs.allow` list in RFC 0008's example config is not in the code.
- **No P2PService.** RFC 0008 planned `GetSelf`, `ListPeers`, `WatchPeers`, `ListMembers`
  and `GetNetwork`; none was in `proto/` when this was written. Since then `GetSelf`,
  `ListNetworks`, `ListPeers`, `WatchPeers` and `ListMembers` are built; `GetNetwork` is
  folded into `ListNetworks`.
- **Invites join a person, not a node.** `IdentityService.CreateInvite` and `AcceptInvite`
  add a person with a role to the identity log. They carry no CA, bootstrap or network id,
  and there is no `ahto p2p join`. The node invite below is a separate thing: it adds a
  network to a node, and the identity invite stays as it is.
- **Per-repository rules today:**
  - `GrantRole` scopes a role to repository globs (`Grant.scoped`, checked in
    `identity.Service.Authorize`, matching the glob with `repoglob` on the identity key of the
    repository the request resolves to);
  - `agents.dispatch.repos` globs (RFC 0030) say which repositories a peer may run agents on.
  Both are about people and runs on this node, not about what leaves it.
- **Repositories carry no owner, visibility or network** (`source.proto`, `Repository`). Since
  2026-12-16 a node can still name repositories that never leave it: the node-local `never_share`
  list (RFC 0062), asked inside `Shares.Allows`.
  `lake.locations` says where a repository's files live; it is not an access list.
- **The demo server runs `public: true`** with no `p2p` section (`scripts/demo-server.sh`).
  Public mode lets anyone read through the gateway without a session.

## Decision

1. **No new entity.** An organization is an RFC 0008 network. "Personal" is this node with no
   network chosen: everything on it, shared with nobody.
2. **Several networks per process.** Each network gets its own libp2p host, key and listen
   addresses. One process keeps one config, one gateway and one data directory. The two
   organizations still see two unrelated peer IDs.
3. **What a node shares is its own settings, per network.** A `share` list names repository
   globs and `read` or `run`. The default is empty: nothing is shared. The organization's CA
   cannot widen it; the log admits nodes, it does not reach into them.
4. **One check, used by every path that lets data out.** `p2p.Shares.Allows(network, repo,
   access)` is the only way announce, serve, fetch and dispatch decide. It takes no lock and
   allocates nothing.
5. **A read-only P2PService** reports networks, self and peers, and this node's shares per
   network. The chosen network is client state, carried in the URL. The server keeps no
   "current network".
6. **Joining is a signed invite plus the existing admit.** The invite carries the network id,
   the genesis entry of its membership log (which holds the CA public key), the bootstrap
   addresses and an expiry, signed by the CA. Admission follows from the CA: a network with
   one admits members. `ahto p2p join` refuses the invite unless the fingerprint given on the
   command line matches the log's.

Why per-node settings and not the log: what leaves a laptop is the laptop owner's decision.
A share in the organization's log would let whoever holds the CA key publish someone else's
private repository. The log may later narrow what members accept; it never widens what a node
gives.

Why several hosts and not one host in several networks: one host means one peer ID, which
links the node across organizations (RFC 0008, Identity). Separate processes would also work,
but they need a config, gateway and data directory each, and the Personal view would then
have to merge several gateways.

## Design

### Settings

```yaml
p2p:
  enabled: true
  networks:
    - id: ahto-demo
      ca: ed25519:BASE64...
      admission: members
      listen:                       # its own, required when there is more than one network
        - /ip4/0.0.0.0/udp/4101/quic-v1
        - /ip4/0.0.0.0/tcp/4101
      bootstrap:
        - /dns4/boot.example/udp/4100/quic-v1/p2p/12D3KooW...
      share:                        # nothing by default
        - repo: github.com/acme/*   # protocol.Policy glob, as in agents.dispatch.repos
          access: read              # read: list and fetch; run: also dispatch agents to it
    - id: acme
      ...
```

Validation adds, each naming the field:

- `networks` may hold more than one; with more than one, each sets `listen` (in server mode)
  and its own `announce` instead of the global one, and no address appears in two networks
  (port 0 excepted, since each listener picks its own);
- at most one network sets `authority.member` (the identity service follows one authority);
- a `share` entry has a `repo` glob that `repoglob.Valid` accepts (non-empty, no URL scheme,
  a valid pattern), and `access` is `read` or `run`;
- `Allows` answers only for repository identity keys, the `host/path` form `git.NormalizeURL`
  gives. An empty repository is refused. Settings, keys and runs are never repositories, so
  no glob reaches them.

`share` is reloaded on SIGHUP, as `peers` is. Removing an entry stops new reads and runs at
once. It cannot recall what members already fetched; the docs say so.

The glob check is one package, `src/internal/repoglob`, which `agents.dispatch.repos` now uses
too, so a glob means the same thing in both lists.

### The check

```go
// Shares is what this node gives each network: compiled from settings, swapped on reload.
type Shares struct{ ... }

// Allows reports whether network may have access to repo. Unknown network: false.
func (s *Shares) Allows(network, repo string, a Access) bool
```

- `run` implies `read`.
- A repository must also pass `agents.dispatch.repos` to run; a share does not bypass it.
- A node with `public: true` never returns through its public gateway anything it received
  from a network (chunk 5 tags such data with its network). This is the demo's rule: a member
  sharing into the demo organization does not make it public.

### API: `ahto.p2p.v1.P2PService`

Read-only, registered in the gateway like the others, so REST, gRPC and MCP all get it.
Access, as built:

- identity on: only a network admin (the same rule as `AgentService`); a member gets
  PERMISSION_DENIED;
- identity off: only a loopback caller;
- a public or remote-open gateway (`public: true`, or `protocol.allow_remote`) without
  identity denies `p2p.*` outright, as it does the settings writes.

| rpc | REST | Returns |
|---|---|---|
| `ListNetworks` | `GET /v1/p2p/networks` | per network, in config order: id, admission, CA, fingerprint, this node's peer ID, mode, reachability, live members (admitted, not revoked, not expired), connected peers, and this node's shares |
| `GetSelf(network)` | `GET /v1/p2p/networks/{network}/self` | peer ID, mode, listen addresses, the addresses given to others (announced, observed, relayed), AutoNAT reachability, routing table size, bootstrap peers and whether each is connected, log entries |
| `ListPeers(network)` | `GET /v1/p2p/networks/{network}/peers` | connected peers with name, addresses, direction and latency |
| `WatchPeers(network)` | `GET /v1/p2p/networks/{network}/peers/watch` | server stream: the connected peers, then the whole list again on each change (built 2026-12-02) |
| `ListMembers(network)` | `GET /v1/p2p/networks/{network}/members` | every member the log names, offline, revoked and expired too, with `live` and `connected` (built 2026-12-02) |

`GetSelf` and `ListPeers` answer INVALID_ARGUMENT for an empty network and NOT_FOUND for one
this node does not run. With p2p off, `ListNetworks` is empty.

`WatchPeers` and `ListMembers` were built on 2026-12-02 (RFC 0008, "Built: WatchPeers and
ListMembers"). Members' repositories appear in a
network view only once chunk 5 serves them; until then the view shows members and this node's
own shares, and says that members' repositories are not available yet.

### Join

1. An admin with the CA key runs `ahto p2p invite --network acme --ttl 24h` (at most 168h).
   The invite is one base64url line of JSON, signed by the CA over a domain prefix
   (`ahto/p2p-invite/v1`) so the signature cannot pass for a log entry's:
   - version and network id;
   - the log's genesis entry, which holds the CA public key;
   - bootstrap addresses (the network's, or `--bootstrap`);
   - expiry, to the second.
   It holds no private key. A network with a `psk_file` cannot be joined this way; the
   command says to copy the file out of band. A network with no bootstrap is refused.
2. The joiner runs `ahto p2p join <invite> --fingerprint <fingerprint>`. It checks the
   version, the signature, the expiry and that the fingerprint matches the log's (case and
   spaces ignored). It then adds the network to the saved settings file (the one
   `UpdateSettings` writes, `AHTO_SETTINGS_FILE` or `settings.yaml` in the user config
   directory) with no `share`, turns `p2p.enabled` on if it was off, writes the one-entry
   log and makes the network's key where `serve` looks, and prints the peer ID. It refuses
   a network the node is already in, and a config file that sets `p2p.networks` or
   `p2p.enabled` itself, since the saved file would then hide those; it prints the YAML to
   add there by hand. `--p2p-listen` sets the network's own listen for a server-mode node
   that is in another network already.
3. The admin runs the existing `ahto p2p admit <peer id>`, which signs the member into the
   log. The joiner's node finds the log from the bootstrap and connects.

The fingerprint is what makes it safe: anyone can sign an invite with some key, so the
joiner checks the key by a channel the invite did not come through. A second step stays
because admission needs the CA key, which RFC 0008 keeps offline.

### The demo organization

ahto deploys it; this session never touches the demo. The runbook goes in `docs/p2p.md`:

- make the CA offline with `ahto p2p ca init`, then `admit` the demo node;
- set the demo node to `mode: server`, `relay_service: true`, a public `announce`, and the
  network's `listen`;
- keep `public: true` for the site; the public-gateway rule above keeps shared data out of it;
- a Mac joins with the invite and fingerprint, behind NAT, through the relay or a punched
  hole.

## Chunks, each with its grouped tests

1. **Several networks and the share list.**
   - Build: `listen` and `share` per network, the validation above, `Shares` and its reload,
     `serveP2P` starting one node per network.
   - Tests:
     - two networks in one process, each reached by its own peer and not by the other's;
     - a node's two peer IDs differ;
     - each validation error names its field;
     - `Allows` for no shares, a glob, `run` implying `read`, an unknown network, and after a
       reload that removes an entry;
     - a benchmark showing `Allows` at 0 allocations.
   - **Built (2026-12-01):**
     - `Network.listen`, `announce` and `share`, the validation above, each error naming its
       field;
     - `p2p.Shares` with `Allows`: 0 allocations, no lock, swapped whole by `Set`;
     - `serveP2P` starts one node per network, and one SIGHUP reloads every network's peer
       list and membership log;
     - `src/internal/repoglob`, shared with agent dispatch.
   - **Moved to chunk 2:** compiling `Shares` in `serve` and swapping it on SIGHUP. Nothing
     reads it before P2PService, so wiring it now would be code with no caller.
2. **P2PService.** The proto, the service, gateway registration. Tests: `ListNetworks` over REST
   lists both networks and their shares; a member without admin is refused; loopback passes.
   The proto names then go to the UI session.
   - **Built (2026-12-01):**
     - `proto/ahto/p2p/v1/p2p.proto` and `p2p.Server`, registered as a gateway local service
       named `p2p`;
     - `serve` compiles `Shares` from settings and swaps it on SIGHUP with the peer lists;
     - the access rule above: admin only with identity, denied on a public or remote-open
       gateway without it;
     - "NAT state" in `GetSelf` is AutoNAT reachability plus the observed and relayed
       addresses; `members` counts live members, not log entries.
3. **Join.** `ahto p2p invite` and `ahto p2p join`. Tests: a good invite joins; a wrong
   fingerprint, a changed byte, an expired invite and a psk network are each refused; the
   settings file keeps its other keys.
   - **Built (2026-12-01):**
     - `cli/p2p_invite.go`: `ahto p2p invite` and `ahto p2p join` as described in Join;
     - `settings.WriteFile` is exported so join saves the way the settings service does
       (atomic replace, mode 0600);
     - the saved file keeps its other keys but loses its comments, as `UpdateSettings`
       already does, since it is rewritten from the parsed tree;
     - a first join with no saved file creates it.
4. **Docs and the demo runbook.** `docs/p2p.md`, and `docs/networking.md`, which still
   describes joining as if invites added nodes.
   - **Built (2026-12-01):**
     - `docs/p2p.md`: Personal and networks, `share`, the P2PService API and who may call it,
       invite and join, and the runbook for a demo organization behind NAT;
     - `docs/networking.md`: invite and join in the setup and the command table, the
       per-network `listen`, `announce` and `share` keys, and P2PService in place of "not
       built";
     - the README links the page.
5. **Enforcement where data leaves.** With RFC 0008 chunk 5: announce, serve, fetch and
   dispatch each call `Allows`. Each path gets a test that an unshared repository is refused.
   - Built so it cannot be skipped: `Allows` becomes one typed function that returns a
     grant value, and the code that sends repository bytes, an announcement or a dispatch
     takes that grant as an argument. A path that forgets the check does not compile.
   - One end-to-end test on top: with an empty share list, announce, serve, fetch and
     dispatch all refuse.
   - Until then `Allows` has no production caller; its doc comment says so (red-team
     study 0036, 2026-12-01).

## Risks

- **A glob shares more than meant.** `ahto p2p status` lists, per network, the repositories
  each glob matches today, so the owner sees what a glob covers before a member asks.
- **Shared once is shared.** Stopping a share does not delete members' copies. The docs and
  the API say so.
- **Several hosts cost ports and memory.** Each network costs one listener pair and its
  resource manager's share. Fine for a handful; `limits` stay per network.
- **The invite reveals bootstrap addresses.** It is not a secret, but it should travel like a
  private address list. It expires, and `join` does not log it.

## Not in this plan

- Members' repositories in a network view, and fetching them (RFC 0008 chunk 5).
- Links between organizations (RFC 0008 chunk 6).
- Organization-wide policy that narrows what members accept.
- Recalling shared copies.

## Update 2026-12-02: dispatch asks the share list

Found 2026-12-02: `Shares.Allows` had no production caller. A run dispatched here by a peer
was gated only by `agents.dispatch.repos`, so a `share` list that was shown in the API and
the UI was not enforced. The "no such path exists yet" note in `src/p2p/shares.go` was wrong
once dispatch existed (RFC 0030).

Decided: the accepting side enforces it. `agent.Server.Dispatch` refuses with
`PERMISSION_DENIED` unless `Shares.Allows(network, repo, AccessRun)`, after the
`agents.dispatch.repos` check and before any row, sandbox or fetch. The network is the one
whose membership log signs callers in, the network with `authority.member` (at most one per
node), so `DispatchOptions` carries that id and the one `Shares` instance that the P2PService
reports and SIGHUP swaps. A nil `Shares` shares nothing. The sending side is not changed: a
dispatch peer in `agents.dispatch.peers` is not tied to a network, so it cannot pick peers by
share, and the peer's refusal is the check.

Built: the check in `src/agent/dispatch.go`, `Server.Shares()` on the P2PService, the network id
on the CLI's member, and tests in `src/agent/dispatch_test.go` (`TestDispatchNeedsShare`) and
`src/p2p/shares_test.go`.

Proven live (2026-12-02, a Linux test host): two `ahto serve` gateways on one host, each with its
own port and data folder, one network (`proof`) with one genesis and CA, a root sandbox host
(`ahto sandbox host`) for the accepting node. The sender is the network's founder, so its node
key is the owner credential in the log both nodes hold; the accepting node holds the founding
log as a one-node authority group. The accepting node's `share` list was changed and reloaded
with SIGHUP between three dispatches of `ahto agent run claude --on box --provider firecracker`:
no share and a `read` share were both refused with `repository example.test/acme/demo is not
shared with network "proof" for run access (p2p.networks share)`, and a `run` share was
accepted (the run got an id on the peer; it then failed at the git fetch, because the repo was a
placeholder, which is after the gate). Limits of the run: both gateways on one host, so no
network between hosts; the accepting node is its own one-node authority group, not a Raft voter
of the sender's group; the model key was a placeholder and the run never reached the model.

## Update 2026-12-03: network screens, invite and join in the UI (issue 281)

Found 2026-12-03 (main at the branch point): the UI had no page for networks. The P2PService
was read only (list, self, peers, watch, members), so a screen could show a network but not
mint an invite or join one; both lived in the CLI (`cli/p2p_invite.go`). There were no other
copies of the invite or join logic to fold: the CLI was the only one.

Decided:
- One implementation. `p2pInvite` and `p2pJoin` now call `createInvite` and `joinNetwork`
  in `cli/p2p_invite.go`, and the gateway's `Ops` hooks (`src/p2p/service.go`, set in
  `cli/settings.go` by `p2pOps`) call the same two functions. REST, gRPC and MCP get
  `CreateInvite` (`POST /v1/p2p/networks/{network}/invites`) and `JoinNetwork`
  (`POST /v1/p2p/networks:join`), so an agent has what the UI has. `p2p` is admin only.
- Secrets. The invite and the grant key are never logged: the `secret` tool hint
  (`Secret` in `src/protocol/mcp.go`) makes the call log keep neither arguments nor result for these tools. The UI
  keeps them in one card's state, shows them once with a copy button, and never writes them to
  the address or localStorage. The CA key is not a REST argument: the service reads the node's
  own key file.
- A join through a running gateway cannot start the network: a gateway holds only the networks
  it started with. So `JoinNetwork` writes the saved settings and answers
  `restart_required`, and `saveNetwork` refuses a network id already in the saved settings
  (this also guards the CLI).
- Screens. `#/networks` lists Personal (admission `list` or open) and Organization
  (admission `members`) networks, and the Join card; `#/networks/<id>` shows self, shares,
  the peers (polled every five seconds, as the list is small), the members, and the Invite
  card. The network is in the address, per the Design above.

Built: the backend above with `TestP2PServiceInviteAndJoin` and `TestCallLogKeepsNoInvite`;
`ui/app/src/networks.ts` (typed REST and pure helpers), `views/networks.tsx`, the page in
`app.tsx`, and `test/networks.test.ts`.

Not built, from the issue: live peer updates over the WatchPeers stream (the page polls),
editing shares, and revoking members. Admitting, publishing and finishing a join are built (see
"A UI-only join" below).

### Review round 2026-12-03: create from the UI, secret RPCs, one key path

Found: no command added a network to the saved settings (`p2p init` only made the key), so
"create a Personal network" had nothing to reuse. Decided: `ahto p2p init --save` (with
`--p2p-listen`) adds the network through `createNetwork`, which `saveNetwork` and the new
`CreateNetwork` RPC (`POST /v1/p2p/networks`, MCP tool `p2p_create_network`) share, so the CLI,
REST and the Networks page's Create card are one path. It refuses an empty or taken id and
answers `restart_required`. A Personal network has `admission: list` and no CA.

The secret RPCs are one list now. `ToolHints` has a `secret` flag (`proto/ahto/base/v1/options.proto`),
set on `CreateInvite` and `JoinNetwork` in `p2p.proto`. `Secret(rpc)` in `src/protocol/mcp.go`, next
to `ReadOnly`, reads it, and the `identity_` prefix rule lives in that one function. `keyed()` in
`limit.go` (no Idempotency-Key replay store, which would keep the invite as its answer) and the call
log's `keepsNothing` (tool name mapped to its rpc through the catalog) both call it. Before, `secretRPCs`
(by method) and `keepsNothing` (by tool name) were two lists of the same RPCs. `TestKeyedSkipsSecretRPCs`
ranges over the catalog. `createInvite` reads the CA key path through the one `caKeyOr` helper that
`caKeyPath` also uses.

Round 2 also fixed: settings I/O failures reach the caller as FAILED_PRECONDITION, ALREADY_EXISTS or
INTERNAL (`p2p.Coded`), not INVALID_ARGUMENT; `editNetworks` holds a process lock so parallel creates
do not lose one; `createNetwork` makes the key before it saves the settings, so a key failure leaves no
network naming a missing key; the Created card hides the empty-list banner while it is open.

A UI-only join (2026-12-03). The one-time code is gone: the psk grant (issue 374) replaced it
and its code was removed. `CreateInvite` returns `needs_psk` (field 6) for a psk network;
`JoinNetwork` returns `grant_key` (field 7), the joiner's x25519 public key. The old code
fields stay reserved in the proto. Three more RPCs let a person with only the UI finish the
join, each the same function the CLI calls (`p2pOps` in `cli/p2p_invite.go`, `signEntry` and
`publishLog` in `cli/p2p_members.go`, `finishJoin` in `cli/p2p_grant.go`):

- `AdmitMember` (`POST /v1/p2p/networks/{network}/members`, admin, secret): signs the peer into
  the log; with a grant key it also returns the psk sealed to that node and bound to the admit
  entry. Needs the CA key on this node.
- `PublishLog` (`POST /v1/p2p/networks/{network}/log:publish`, admin): sends the log to the
  given peers; with none it uses the peers this node is connected to now (the CLI uses the
  bootstrap list). Reports ok or error per target.
- `FinishJoin` (`POST /v1/p2p/networks:finish-join`, secret): the joiner opens the grant and
  writes the psk file.

`AdmitMember` and `FinishJoin` carry grants, so the call log keeps neither arguments nor
results. The UI shows a grant once, with a copy button. A psk works over TCP only.

Proven live on 2026-12-03 with two isolated gateways on loopback: the joiner joined by REST,
the admin admitted it with the grant key, published the log, the joiner finished with the
grant and connected. UI: the Admit card on the network page, the Finish card on the list page.

Browser click-through (2026-12-03, 390x844 viewport, light and dark): invite, join, admit, publish,
finish, restart, connected, all through the UI. Finding: publishing right after an admit finds no
peer, because a psk joiner has no node until it finishes and restarts. The error now says so
("no peer to send the log to ... publish again once a member is connected"); pressing Publish
again in the same card after the joiner connected reported the joiner as received, and both
nodes then showed the same log length.

UI tests: `ui/app/test/networks-screens.test.ts` renders each screen (list, detail, create, invite,
join) through Vite's SSR loader and `react-dom/server`, so the page's own components are tested,
and checks each form's request through a fake fetch.

## Update 2026-12-14: a member's reads ask the share list

Decided: the same `Shares.Allows(network, repo, AccessRead)` is asked in the authorizer, once,
for a read that rests on the network-wide member role alone. Such a member reads the
repositories the node shares for reading, and a short table of node-level reads that carry no
repository data (`nodeReads` in `src/identity/authorize.go`: `Ping`, `GetInfo`,
`ListServices`, `WatchStatus`, `GetAuthorityStatus`). A call is allowed when every repository
it names (the `repo`, `repository` and `repository_id` fields and each entry of `repositories`)
resolves, through the `Resolve` hook the scoped roles already use, to one repository the node
shares; the fields are then pinned to the ids. Every other read is refused for such a member
with `PERMISSION_DENIED` until each service filters its answers to the shared set. Admins, a
caller on this machine's socket and a scoped member grant covering the repository are not held
to the list. The network is the one with `authority.member`, as for dispatch.

Built: `Service.Shares` and `Service.Network` (wired in `cli/settings.go` from the same
`Shares` the P2PService reports), `sharedRead` and `nodeReads` in `src/identity/authorize.go`,
and `TestMemberReadFollowsShares`.

Amendment 2026-12-16 (issue 1719): a credential on the node's own agent list
(`identity.LocalAgents`, a file of this node, not an entry of the membership log) is not held
to the share list for reads, as a caller on this machine is not. Other members keep the rule,
and so does the same credential on another node. See study 0115.

## Update 2026-12-16: a never-share list beats every share

A node may hold repositories that must stay on it (private code on the owner's own devices). A wide
`share` glob, a scoped grant, a remote admin and a bundle publish could have let one out. RFC 0062
adds the node-local `never_share` list. `Shares.Allows` returns false for a listed repository
before it reads any `share` entry, so no glob shares one; a `share` entry that names one outright
refuses the config. The rest of this document stands. See RFC 0062 and ADR 0084.

### Refusal reasons 2026-12-21

Diagram: art-ba438fae885e18ea5a53

A refused `CreateNetwork` or `JoinNetwork` carries an ErrorInfo reason (`settings_invalid`, `network_required`, `network_invalid`, `no_free_port`, `invite_invalid`, `join_conflict`, `join_write_failed`) set with `p2p.CodedReason`, listed in `docs/p2p.md`; the settings-check failure is FAILED_PRECONDITION. The call log line carries the reason, never the message (Study 0138).

### A network that takes invites 2026-12-21

Diagram: art-a5d45332a31b3916e92a

`CreateNetworkRequest.takes_invites` makes a network a phone can join. After the node key, `createNetwork` calls `initCA` (the one CA and genesis maker, shared with `ahto p2p ca init`): the CA key, then the membership log's genesis signed by it, then the saved settings with the `ca` line and the settings check. A failure at any step removes the CA key and log this call made (never ones that were there), so a failed create leaves no CA; the node key stays and the message says it will be reused. The response carries `takes_invites` and the `fingerprint`; `ListNetworks` and `GetSelf` already say whether this node holds the CA key (`Network.holds_ca_key`, `GetSelfResponse.holds_ca_key`), which a client gates "Add your phone" on. `ahto p2p init --save --invites` runs the same function.

A global `p2p.announce` and a second network: the check refuses a global announce with more than one network. Adding the second network to a saved file with a global announce and exactly one network is refused with `settings_invalid` (field `p2p.announce`) and ErrorInfo metadata `can_move_announce=true`; it is never moved on its own. `move_announce` on `CreateNetworkRequest` and `JoinNetworkRequest` (CLI `--move-announce`) moves the announce into the existing network's own entry, adds the new network, names the move in `moved_announce_to` and logs it at info. With two networks or more, or an announce set in a config file, the refusal carries no such offer. When no free port is found for a second network the answer is `no_free_port` (renamed from `no_free_listen`, which no release carried), naming the ports tried. Not a hot path: no bench.

## Update 2026-12-22: join takes the invite link

Diagram: art-eb9b6bb16154707b0d35 (artifacts/diagrams/p2p-join-invite-link.json)

Asked (issue 1950): a node on 0.2.9 refused `ahto p2p join` with the whole invite link that
Term shows (`illegal base64 at byte 4`) and took only the `i=` value out of it. People copy the
whole link.

Found (2026-12-22, main at 677afed85): ahto had no parser for the link. `invite.Open` reads the
bare token only. Term and the phone app each parse the link themselves, with the same two bases.
The web UI's `/invite#TOKEN` is a person's sign-in invite, another thing.

Decided: one Go parser, `invite.ReadLink`, beside the token decoder; `ahto p2p join` and the
`JoinNetwork` ops call it. It takes `ahto://join#` and `https://ahto.dev/join#` only, with no
query, `v=1`, `i`, `f` and `n` each at most once, values percent-decoded. A bare token is
passed through unchanged. The fingerprint is compared by one key (whitespace removed, lower
case), now also in `invite.Open`. A `--fingerprint` that differs from `f=` is refused before
anything is read or written. No error holds any part of what was pasted. The peer protocol's
invite field stays token only. The proto is unchanged: the command says which parts of the link
it used; the `JoinNetwork` response does not.

Consequence: with `f=` in the link, invite and fingerprint arrive by one channel, and the check
no longer guards against a swapped invite. That is the link's design; `docs/p2p.md` says so and
`--fingerprint` still gives the second channel.

Built: `src/p2p/invite/link.go`, `cli/p2p_invite.go`, `src/p2p/service.go` (the fingerprint
field may be empty when the invite is a link with `f=`). Not a hot path: no bench. Follow-up:
the web UI's join form still asks for the fingerprint apart.

