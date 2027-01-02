# Organizations on a node

One ahto node can be in several organizations at once, and still keep work of its own. Each
organization is its own closed network. Nothing on the node goes to a network unless the
node's settings share it.

This page covers running several networks, the `share` list, the read-only API that reports
them, joining a network from an invite, and the runbook for a demo organization. How a single
network works (keys, the CA, the membership log, admit and revoke) is in
[Networking and peers](networking.md). The design is in
[RFC 0034](../atlas/rfc/0034-organizations-on-a-node.md).

## Personal and networks

Personal is everything on the node that no network sees: your repositories, your lake, your
settings. It is not a network and needs no config. A network is an entry under
`p2p.networks`. Being in a network does not move anything out of Personal.

Each network gets its own libp2p host and its own key, so the node has a different peer ID in
each one, and two organizations cannot tell that they share a node. With more than one
network, each network in server mode needs its own `listen`, and the global `announce` is
refused; put `announce` on each network instead:

```yaml
p2p:
  enabled: true
  networks:
    - id: acme
      ca: ed25519:4cEDhM12KuTNTD0Hi81HC3G21cklJ88sxj8HmD6KkaE=
      bootstrap: ["/ip4/203.0.113.10/udp/4100/quic-v1/p2p/12D3KooWCA7V..."]
      listen: ["/ip4/0.0.0.0/udp/4100/quic-v1", "/ip4/0.0.0.0/tcp/4100"]
      share:
        - repo: github.com/acme/*
          access: read
    - id: beta
      ca: ed25519:Vb0lq1J8Xb0b7mN1cQ2y9uG5yQe3m1tE6rQ8cP3kZfA=
      bootstrap: ["/ip4/198.51.100.7/udp/4200/quic-v1/p2p/12D3KooWQeoc..."]
      listen: ["/ip4/0.0.0.0/udp/4200/quic-v1", "/ip4/0.0.0.0/tcp/4200"]
```

A program that embeds the node can hand it the key from memory with `p2p.NewWithKey` instead of the key file (Ed25519 only; the file is not read, made or written). The phone uses it to keep the key wrapped by the secure hardware.

A network that sets no `listen` or `announce` uses the global ones, so a config with one
network works as before. An address may not appear in two networks; port 0 may, since each
listener picks its own port. At most one network may set `authority.member`. One SIGHUP
reloads every network's peer list, membership log and shares.

`p2p.enabled` applies at once when it is saved through `POST /v1/settings` or the web app: off
ends the calls in flight (up to 5 seconds), closes every network's node and its ports, and keeps
the networks, keys and logs; on starts them again as the same peers. A start that fails leaves
the saved file as it was. It is one switch for all networks: making or joining a network while it
is off starts the saved ones too, and the answer names them (`also_started`). With a saved network
that carries sign-in (`authority.member`) the switch waits for a restart, and the answer names the
key under `restart`; that network cannot be left while the gateway runs (`sign_in_network`).

A network that cannot start, for example because its port is taken, is not made or joined: the call
answers `network_not_started` with the cause, and the saved file and the key folder are as before.
Networking goes on for all saved networks or for none: when one does not start, nothing is saved and
the same reason answers. `failed_network` in the error's metadata is the id of the one that failed.

The phone link has its own switch, `p2p.phone.enabled`, which stays as it is while networking is off;
the link runs when both are on. It, `phone.agents`, `phone.terminals`, `phone.requests` and
`phone.views` apply at once too. Off ends the phones' streams, every shared terminal and every view. A call to it then answers
`phone_link_disabled`, or `networking_off` when only networking is off.

## Share

`share` lists what the node offers one network. It is empty by default, so a node that joins
a network shares nothing until you add an entry.

| Key | What it is |
|---|---|
| `repo` | a glob over repository keys (`host/path`), the same globs as `agents.dispatch.repos` ([agents](agents.md)) |
| `access` | `read`: the network may list and fetch the repository. `run`: it may also send work to run on it, which also needs the repository in `agents.dispatch.repos`; a dispatched run is refused without both |

`run` includes `read`. A repository that matches no entry is not shared, and a repository
shared with acme is not shared with beta. Edit the list and send SIGHUP, or restart, to apply
it.

A repository on the node's `never_share` list ([private repositories](private-repositories.md)) is
never shared: it beats every `share` glob, however wide, and a `share` entry that names one outright
stops the node starting.

What `share` does today: the node loads it, validates it (each error names the field, such
as `p2p.networks[0].share[1].access`), reports it through the API below, and enforces it in two
places: a run another peer dispatches here and a member's reads. The node takes that run only when the repository is
in `agents.dispatch.repos` and the share list of the network that signed the caller in gives it
`run` access. The network is the one with `authority.member` set, since its membership log is
what signs callers in. Otherwise the call fails with `PERMISSION_DENIED`, naming the repository
and the network, before any row or sandbox is made. A node with no share list, or whose list
holds only `read` for the repository, takes no dispatched run. A reload (SIGHUP) applies to the
next call.

The gate fails closed. A node with no `authority.member` has no network to ask, so every
dispatched run is denied, and an empty share list denies every one too.

The second place is a member's reads. A person who is a member of the network (the member role,
network-wide) reads the repositories the share list of that network gives `read` (or `run`), plus
a short list of node-level reads that carry no repository data (`Ping`, `GetInfo`,
`ListServices`, `WatchStatus` and `GetAuthorityStatus`). The check runs on every call, for a
signed-in caller that reaches the gateway from another machine:

- a call that names repositories (`repo`, `repository`, `repository_id`, or every entry of
  `repositories`) is allowed when each name resolves to one repository and each is shared;
  otherwise it is refused with `PERMISSION_DENIED`, "this repository is not shared with your
  network";
- every other read is refused for a member until each service filters its answers to the shared
  set; a member reads a shared repository by name;
- not held to the list: an admin, a caller on this machine's own socket (loopback, the node's
  owner at `ahto ui`), and a member role scoped to a repository glob, which is an explicit grant
  for those repositories.

A node with no `authority.member`
has no sign-in, so there is no member to hold to the list.

Nothing else leaves the node through a network yet except membership, so nothing else asks the
share list. The sending side does not check it: a node that dispatches a run learns from the
peer's refusal. When repositories and lake data go over the network
([RFC 0008](../atlas/rfc/0008-p2p-networks-per-organization.md) chunk 5), each of those paths
asks the same check before it sends anything.

Removing an entry stops later sharing. It cannot take back what a peer already fetched.

## The P2PService API

`ahto.p2p.v1.P2PService` is served on the gateway over REST, gRPC and MCP. Its reads change nothing; its two writes, `CreateInvite` and `JoinNetwork`, run the same code as `ahto p2p invite` and `ahto p2p join`. It is admin only, so with identity off it answers on the loopback address alone. Field
names in JSON are the proto's, in snake_case (`peer_id`, `log_entries`).

| REST | What it returns |
|---|---|
| `GET /v1/p2p/networks` | every network the node runs (`running`), in config order, then the saved ones it does not run: its id, admission, CA and fingerprint, this node's peer ID in it, mode, reachability, live members, connected peers, and its shares |
| `GET /v1/p2p/networks/{network}/self` | this node in one network: peer ID, mode, listen addresses, the addresses it gives others, reachability from AutoNAT, routing table size, each bootstrap peer and whether it is connected, and the number of log entries; for a relay client also its `relay_addresses` (empty when no relay holds a reservation for it) |
| `GET /v1/p2p/networks/{network}/peers` | the peers connected in one network: peer ID, name, addresses, direction and latency |
| `GET /v1/p2p/networks/{network}/peers/watch` | `WatchPeers`: a server-sent event stream of the connected peers. The first message is the list, then the whole list again each time a peer joins or leaves or changes its name, addresses or direction (latency alone sends nothing). The node compares once a second; the stream ends when you disconnect |
| `GET /v1/p2p/networks/{network}/members` | `ListMembers`: every member the membership log names, revoked and expired ones too, by name then peer ID: peer ID, name, roles, expiry, `revoked`, `live` and whether it is `connected` now. A member that is offline is listed, with `last_seen`, when its last connection to this node ended; the time is kept over a restart, and is unset when this node knows of no connection to the member, so unset does not mean never. Empty for a network that does not admit by log |
| `GET /v1/p2p/networks/{network}/members/{peer_id}/at?at=<time>` | whether the peer was a live member of the network at that time, as the membership log stood then: found, live, revoked, name and expiry. A later revoke does not show. It is how `ahto node stats verify` checks a stats document's key |
| `POST /v1/p2p/networks` | `CreateNetwork`: body `{network, listen, takes_invites, move_announce, identity_authority}`. Makes a Personal network (admitted by a list of peers, no CA) the way `ahto p2p init --save` does: writes this node's key for it and adds it to the saved settings. With `takes_invites` it also makes the network's CA key and the membership log's genesis and saves the `ca` line (`ahto p2p init --save --invites`), so `CreateInvite` works at once. This node is signed into the log as the network's first member, so relays and other members let it in. A failure removes the CA key and log it made, and the message says when the node key was kept. With `takes_invites` and `identity_authority` (off by default) the network also becomes the identity authority: `authority.member` is saved and the founding log is written (what `ahto p2p ca init` does for an authority member), so after the restart the identity service runs and the founder signs in (RFC 0059). Only one saved network may be the authority: when another is, or `takes_invites` is off, the network is made as without the flag and the response says `identity_authority: false` with `identity_authority_reason` (`authority_exists:<network>` or `needs_takes_invites`); two creates asking for the authority at once: the second is refused with `authority_exists` (FAILED_PRECONDITION); a failure removes the founding folder this call made with the CA key and log. `ListNetworks` and `GetSelf` say whether this node holds the CA key (`holds_ca_key`). A global `p2p.announce` with exactly one network saved is refused (`settings_invalid`, field `p2p.announce`, ErrorInfo metadata `can_move_announce=true`); with `move_announce` (`--move-announce`) it moves into that network's own entry and the response names it in `moved_announce_to`; with two networks or more it is refused without the offer. A name already in use is refused (ALREADY_EXISTS). Refusals carry an ErrorInfo reason: `network_required` and `network_invalid` (INVALID_ARGUMENT), `settings_invalid` (FAILED_PRECONDITION: the settings with the new network do not load; the message names the field), `no_free_port` (FAILED_PRECONDITION). When another saved network already listens on `p2p.listen`, a body with no `listen` gets a free TCP and QUIC port of its own, written to the saved file. Returns `network`, `peer_id`, `settings` (the file written), `restart_required: true`, `takes_invites`, `fingerprint` (with `takes_invites`), `moved_announce_to`, `identity_authority` and `identity_authority_reason`. The MCP tool is `p2p_create_network` |
| `POST /v1/p2p/first-key:begin`, `:finish`, `:discard` | `BeginFirstKey`, `FinishFirstKey`, `DiscardFirstKey`: the calls behind `ahto identity first-key` ([identity](identity.md#turn-sign-in-on-with-your-own-key)). Only for a program on the gateway's machine; a web page is refused (`not_this_machine`) |
| `POST /v1/p2p/networks/{network}/invites` | `CreateInvite`: body `{ttl_seconds, bootstrap}` (`ttl_seconds` 0 takes the default, 24 hours, 1 hour for a network with a psk, at most 168 hours). Returns `network`, `invite`, `fingerprint`, `expires` and `needs_psk`, true for a psk network (the joiner then sends back a grant key). The CA key is read from the node's own key file; REST takes no `--ca-key`. Send the fingerprint to the invitee apart from the invite. `host_only` is true when no address in the invite can be dialed from another host (loopback, link-local, or an address that exists only inside the gateway's container): the invite is valid, but a phone or another computer cannot use it. Give `bootstrap` an address they can reach, or set `announce` |
| `POST /v1/p2p/networks:join` | `JoinNetwork`: body `{invite, fingerprint, listen, move_announce}` (`move_announce` as for `CreateNetwork`; the response names the move in `moved_announce_to`). On a psk network with no `listen`, the saved network gets TCP-only listen addresses (a psk works over TCP only). Checks the signature, expiry and fingerprint, then writes the saved settings, the log's genesis entry and the node key. Returns `network`, `fingerprint`, `peer_id` (give it to the admin to admit), `grant_key` (for a psk network: the admin's `admit --grant` takes it), `invite_id`, `settings` (the file written) and `restart_required: true`: a running gateway holds only the networks it started with, so a network already in the saved settings is refused. Refusals carry an ErrorInfo reason: `invite_invalid` (INVALID_ARGUMENT: the invite does not read, verify, or has expired), `join_conflict` (FAILED_PRECONDITION: the network is in the settings with another CA or fingerprint, or this node joined it already), `settings_invalid`, `no_free_port` (FAILED_PRECONDITION), `join_write_failed` (INTERNAL). The MCP tools are `p2p_create_invite` and `p2p_join_network` |
| `POST /v1/p2p/networks/{network}/join:announce` | `AnnounceJoin` (admin): body `{invite, name, device_kind}`, after `JoinNetwork` has saved the network and the gateway runs it (`restart_required` false). Sends this node's join request to the admin the invite names, through the same join protocol a phone uses, and returns `compare_code` (six digits) and `admin_peer_id`. It tries at most four of the invite's addresses, within 30 seconds in all. The admin sees the request in `ListJoinRequests` and `WatchJoinRequests` with the same `compare_code`, the name and the `device_kind` (a desktop client sends `DEVICE_KIND_COMPUTER`). It admits nothing. Typed refusals (ErrorInfo reason): `invite_unknown`, `invite_expired`, `invite_revoked`, `join_name_refused` (INVALID_ARGUMENT); `already_member` (ALREADY_EXISTS); `network_not_running` with metadata `restart_required` (FAILED_PRECONDITION: JoinNetwork saved the network and the reload failed, so restart the gateway and call again); `admin_unreachable` (UNAVAILABLE); `join_rate_limited`, `join_requests_full` (RESOURCE_EXHAUSTED). The MCP tool is `p2p_announce_join` |
| `POST /v1/p2p/networks/{network}/join-requests/{peer_id}:decline` | `DeclineJoinRequest` (admin): body `{}`. Declines a waiting join request: signs the revoke entry for `peer_id` into the log (what `ahto p2p revoke` signs), drops the request and reloads the log, so the joiner's next `GetJoinStatus` reads `DECLINED`. Returns `peer_id` and `entry_index`. Typed refusals (ErrorInfo reason): `join_request_unknown` (NOT_FOUND); `already_member`, `not_admin` (FAILED_PRECONDITION). The MCP tool is `p2p_decline_join_request` |
| `GET /v1/p2p/networks/{network}/join-status` | `GetJoinStatus` (admin): where this node's last join request stands: `state` `JOIN_STATE_PENDING`, `ADMITTED` (this node's log names it live), `DECLINED` (the admin's log revoked it) or `EXPIRED` (the admin no longer lists it and the invite is over); unspecified when none was sent. With the `compare_code`, `admin_peer_id`, `announced` and `checked`. While pending it asks the admin on a fresh pairing connection at most once per 10 seconds (its own limit on the admin, apart from announces) and answers the last result in between; the admin's wire answer is never admitted (only the joiner's own log says that); a peer revoked or expired before reads declined; it needs the invite to be live on the admin, so a declined answer reaches only a joiner that asks before the invite ends |

| `POST /v1/p2p/networks/{network}/members` | `AdmitMember` (admin): body `{peer_id, name, roles, invite_id, expires, grant_key, grant_ttl_seconds, signing_key}`. `roles` is member, bootstrap, relay or client (empty is member); `expires` is when the membership ends (unset is never); `signing_key` is the phone's answer key from the join request (optional). Signs the peer into the log with the CA key on this node, the same as `ahto p2p admit`. A join request of that peer that waits under another invite than `invite_id` refuses the admit (FAILED_PRECONDITION `join_request_unknown`). With a `grant_key` it also returns `grant`, the psk sealed to that node and bound to the admit entry (`grant_ttl_seconds` 0 takes 24 hours). The MCP tool is `p2p_admit_member` |
| `POST /v1/p2p/networks/{network}/members/{peer_id}:revoke` | `RevokeMember` (admin, destructive): body `{}`. Removes a live member: signs the revoke entry for `peer_id` into the log (what `ahto p2p revoke` signs) and reloads the log in the running node, with no signal and no restart. The node closes the member's connections, refuses new ones and sends the entry to the members connected now; the others get it when they next connect. The member stays in `ListMembers` as `revoked`, and `AdmitMember` lets it in again. Returns `peer_id` and `entry_index`. Typed refusals (ErrorInfo reason): `member_unknown` (NOT_FOUND: never admitted, expired or revoked already); `own_node`, `identity_member` (the identity log admits this peer: revoke it there), `not_admin` (FAILED_PRECONDITION). The MCP tool is `p2p_revoke_member` |
| `POST /v1/p2p/networks/{network}/log:publish` | `PublishLog` (admin): body `{to}`, a list of multiaddresses; empty means the peers this node is connected to now. Returns `targets` (`peer_id`, `ok`, `error`), `log_entries`, `head` and `fingerprint`. The MCP tool is `p2p_publish_log` |
| `POST /v1/p2p/networks:finish-join` | `FinishJoin`: body `{grant}`. Opens the grant with this node's grant key and writes the psk file; returns `network` and `psk_file`. The MCP tool is `p2p_finish_join` |
| `POST /v1/p2p/networks/{network}/invites/{invite_id}:revoke` | `RevokeInvite` (admin): body `{expires}` optional. `AdmitMember` on this node then refuses an admit under that invite id (FAILED_PRECONDITION `invite_revoked`). The id is kept in `<id>.revoked` beside the log until `expires` or 168 hours; at most 4096 (RESOURCE_EXHAUSTED `revoked_invites_full`); a malformed id is INVALID_ARGUMENT `invite_unknown`. A delegated admin node does not see it |
| `POST /v1/p2p/networks/{network}:leave` | `LeaveNetwork` (admin, destructive): body `{confirm_peer_id, force, confirm_ca_fingerprint}`. Saves the settings without the network, stops its node (the last network too, which also saves `p2p.enabled: false`), then deletes its key, log, psk, revoked, last-seen and addresses files (regular files under `p2p.dir` only; a link or a path outside is refused with `path_refused`; a file another network names too is kept). `confirm_peer_id` must be this node's peer id; a node that holds the CA key (`<id>.ca.key`) is refused (`last_ca_holder`) unless `force` and the network's fingerprint are given. The MCP tools are `p2p_revoke_invite` and `p2p_leave_network` |
| `POST /v1/p2p/networks/{network}/bootstrap` | `SetNetworkBootstrap` (admin): body `{add, remove}`, lists of multiaddresses each ending in `/p2p/<peer id>`. Changes only that network's `bootstrap` in the saved settings file (the edit `CreateNetwork` and `LeaveNetwork` use; the other networks and keys are written back as read). Adding an address the network holds is a no-op; removing one it does not hold is refused (`bootstrap_not_found`, NOT_FOUND); an address that does not parse, does not end in `/p2p/<id>` or is this node's own peer id in the network is refused (`bootstrap_invalid`, INVALID_ARGUMENT); a network the saved file does not hold is NOT_FOUND; settings that would not load are refused (`settings_invalid`). Returns `network`, `bootstrap` (the list after the call), `settings` and `restart_required: true`: a reload does not restart a node for a changed list, so restart `ahto serve`. The MCP tool is `p2p_set_network_bootstrap` |

`confirm_peer_id` and the CA fingerprint are public values (the peer id is in `GetSelf`, the fingerprint in `ahto p2p status`): they stop a mistyped call from deleting the wrong network, they are not a secret and not an authenticator. What keeps a caller out of `RevokeInvite` and `LeaveNetwork` is the admin need (NEED_ADMIN) that every call to them passes. No leave deletes a file another saved network names: a `key_file` or `psk_file` two networks share, or a `key_file` named like another network's log, is kept. The call succeeds, deletes the rest, and the gateway logs one line per kept file (kind, name and the network that names it); the other network keeps starting. A gateway whose networks share a file starts as before and logs one warning at start naming the shared field. Only a file outside `p2p.dir`, a link or a non-regular file is refused with `path_refused`.

The invite and the grant key are secrets. The gateway's call log keeps neither the arguments nor the answer of `p2p_create_invite`, `p2p_announce_join`, `p2p_join_network`, `p2p_admit_member` and `p2p_finish_join`, and the UI's Networks page (`#/networks`, `#/networks/<id>`) shows them once, with a copy button, and keeps them nowhere.

`members` counts live members (admitted, not revoked, not expired), not log entries.
`reachability` is `unknown` until AutoNAT has an answer, then `public` or `private`. An empty
`{network}` is `INVALID_ARGUMENT` and one the node does not run is `NOT_FOUND`. With p2p off,
the list is empty.

The service shows addresses and peer IDs, so who may call it is narrow:

- with sign-in on ([identity](identity.md)), only an admin; a member gets `PERMISSION_DENIED`;
- with sign-in off, only a caller on loopback;
- a gateway with `public: true` or `protocol.allow_remote` and no sign-in does not serve it at
  all on its main port; with `allow_remote` it serves it on the loopback-only admin listener
  (`protocol.admin_listen`, see "Status on the command line").

On the node itself:

```sh
curl -s http://127.0.0.1:8080/v1/p2p/networks
```

### Bootstrap peers of a saved network

`ahto p2p bootstrap add --network <id> <multiaddr>...` and `ahto p2p bootstrap remove --network <id> <multiaddr>...`
change one network's `bootstrap` in the saved settings file, without rewriting the rest of `p2p.networks`; they run the
same function as `SetNetworkBootstrap`. Give every address of a relay or bootstrap server, for example its TCP and its
QUIC one (`/ip4/<ip>/tcp/4100/p2p/<id>` and `/ip4/<ip>/udp/4100/quic-v1/p2p/<id>`). Restart `ahto serve` after.

## Status on the command line

`ahto p2p status` asks the running gateway (`--listen host:port`, else `protocol.listen`) for
the same three calls and prints, per network, this node's peer ID, mode, reachability,
admission, live members, shares, and then the peers connected now with name, direction,
latency and address:

```text
NETWORK  PEER ID          MODE    REACHABILITY  ADMISSION  MEMBERS  PEERS  SHARES
acme     12D3KooWKbWS...  server  unknown       list       0        1      github.com/acme/* (read)
beta     12D3KooWPfhQ...  server  unknown       list       0        0      -

NETWORK  PEER             NAME      DIRECTION  LATENCY  ADDRESS
acme     12D3KooWHTeF...  laptop-1  inbound    -        /ip4/127.0.0.1/tcp/65255
```

`--network <id>` shows one network, and `-o json` gives each network with its `self` and `peers`
as the API returns them. It prints no key. With p2p off it prints `p2p is off` and exits 0. It
follows the API's access rules above, so with sign-in on it needs an admin.

The container image sets `protocol.allow_remote`, so with no sign-in the main port does not
serve `P2PService`: a proxy or a port mapping on the same machine makes remote callers look like
loopback, so no caller is exempt without sign-in
([RFC 0014](../atlas/rfc/0014-enterprise-identity-and-membership-log-v2.md)). The image therefore
also sets `protocol.admin_listen` to `127.0.0.1:8081`: an admin listener inside the container that
serves `P2PService` and nothing else. `ahto p2p status` with no `--listen` asks it first when
`protocol.allow_remote` is set, so `docker exec` and `kubectl exec` work as they are:

```sh
docker exec ahto ahto p2p status
```

The admin listener binds only a loopback address (any other value fails the config check), is not
in `EXPOSE`, the compose file or the Helm chart (no containerPort, no Service port), and exists only
with `allow_remote`, no sign-in and no `public`. Only a process in the container's network
namespace reaches it, the same people who can run `docker exec`. With sign-in on, it is not started
and the command asks the main port as an admin. Set `protocol.admin_listen: off` to run none; then
the command says `the peer probably does not serve the P2P status calls` and keeps the gateway's
own Unimplemented text after it (an older gateway or a `protocol.rpcs.deny` entry gives the same
status). Then turn on sign-in ([identity](identity.md)) or read membership from the log with
`ahto p2p network`; that reads the file and shows members, not live connections. Do not run a
proxy or a sidecar in the container that forwards to `127.0.0.1:8081`: that would make it
reachable.

For a pod that runs sidecars you do not fully trust, set `protocol.write_token` (or
`AHTO_PROTOCOL_WRITE_TOKEN`, from a Secret in the chart's `extraEnvFrom`). The admin listener then
asks for it in the `Ahto-Write` header on every write (create network, invite, admit, join); reads
such as `p2p status` need none. `ahto p2p status` in the container sends it from the same setting;
any other client that writes through the admin listener must send it too.
Nothing is minted: with `allow_remote` an unset token keeps the loopback boundary alone, as before.
It is the one write token of the gateway (see [gateway](gateway.md)), not a second mechanism.

## Invite and join

Joining used to mean copying the network id, the CA key and the bootstrap addresses into the
new node's config by hand. An invite carries them, signed by the CA, and a fingerprint sent
apart lets the new node check it.

```mermaid
sequenceDiagram
    participant N as New node
    participant A as Admin
    participant B as Bootstrap peers
    A->>N: invite, signed by the CA
    A->>N: fingerprint, apart
    Note over N: checks the invite
    N-->>A: its peer ID
    Note over A: p2p admit signs it in
    A->>B: p2p publish, the log
```

**1. On the machine with the CA key**, after `ahto p2p ca init` (and `ahto p2p admit --self`, if that
machine's own node is in the network):

```sh
ahto p2p invite --network acme
```

```text
invite: eyJ2IjoxLCJuZXR3b3JrIjoiYWNtZSIs...
fingerprint: sha256:9f2c... (send it apart from the invite, by another channel)
expires: 2026-12-02T09:00:00Z

On the new node: ahto p2p join <invite> --fingerprint <fingerprint>
It prints its peer ID; then here: ahto p2p admit <peer id> --network acme --name <label>, and ahto p2p publish.
```

The invite holds the network id, the log's first entry with the CA key, the bootstrap
addresses and an expiry. `--ttl` sets how long it is valid: 24h by default, 168h at most.
`--bootstrap` replaces the network's bootstrap list and can repeat. `--ca-key` reads the CA key
from another file. Invite refuses a network with no bootstrap peers, a network with no membership log yet, and a CA key that
does not match the log.

Send the invite one way, and the fingerprint another: a chat message and a phone call, say.

**A network with a pre-shared key.** The same command works, but the invite holds no key and
no code: a node needs the psk before it can connect at all, so the key travels by hand, after
the admin admits the node, sealed to that node alone. Its bootstrap addresses must be tcp.

1. On the new node, `ahto p2p join <invite> --fingerprint <fingerprint>` prints the peer ID, the
   invite id and a `grant key:` line. It makes the node key and, beside it, an X25519 key that
   never leaves the node (`<p2p.dir>/<id>.key.x25519`, mode 0600); the grant key is its public
   half.
2. On the admin, `ahto p2p admit <peer id> --network acme --invite <invite id> --grant <grant key>`
   admits the node and prints `grant: <text>`. The grant is the psk sealed to the grant key
   (X25519, HKDF-SHA256, AES-256-GCM) and signed by the CA. It names the network and the peer,
   the index and hash of the admit entry it follows, and a deadline, and all of them are inside
   the seal. The deadline is 24 hours by default; `--grant-ttl` sets it, at most 168 hours. A bad
   grant key or a missing psk file stops the admit before it signs anything.
3. On the new node, `ahto p2p join --grant <text>` checks the CA's signature against the CA this
   node joined with, that the grant names this node and has not expired, and opens it with this
   node's X25519 key. If the node's membership log has reached the admit entry, that entry must be
   the one the grant names and the peer must not have been revoked since, or the grant is refused.
   A node whose log has not reached it yet (it holds only the genesis) cannot check; that gives it
   nothing a revoke does not already block, because the psk is not what keeps a revoked node out:
   every other node refuses a revoked peer at the connection, psk or not (see below). It writes the psk to `<p2p.dir>/<id>.psk` (mode 0600, never replacing a file). `join` saved
   `psk_file` in the settings already. Restart `ahto serve`.

A grant opens on the node it was sealed to and on no other: another node's key, another peer ID,
another network, an expired grant and a changed byte are each refused, with an error that does not show the key.
The grant itself is safe to send over any channel, so the admin can paste it in a chat. Wrapping
fixes who can obtain the psk; it does not make the psk per node. One psk serves the whole
network, so a node that holds it can copy it, and removing one node means rotating the psk for
all. An invite from before grants, which carried the psk sealed under a code, is refused with an
error that names this flow. The key shows in no list, status or get response and in no log.

**2. On the new node:**

```sh
ahto p2p join eyJ2IjoxLCJuZXR3b3JrIjoiYWNtZSIs... --fingerprint sha256:9f2c...
```

```text
network: acme
fingerprint: sha256:9f2c...
peer id: 12D3KooWQeoc...
settings: /home/you/.config/ahto/settings.yaml

Send the peer ID to the network's admin: ahto p2p admit 12D3KooWQeoc... --network acme --name <label>, then ahto p2p publish.
Restart ahto serve to start the network. Until the admin admits this node, its peers refuse it.
```

**Or paste the whole invite link.** An app that shows the invite as a link gives the invite and
the fingerprint in one piece. `join` and `JoinNetwork` take it as it is (quote it in a shell):

```sh
ahto p2p join 'ahto://join#v=1&i=eyJ2IjoxLCJuZXR3b3JrIjoiYWNtZSIs...&f=9f2c...&n=acme'
```

```text
from the link: the invite and the fingerprint
network: acme
...
```

The link starts with `ahto://join#` or `https://ahto.dev/join#`; any other address, and one
with a query, is refused. After the `#`: `v=1`, `i=` (the invite), `f=` (the fingerprint, hex,
optional) and `n=` (a name, not used: the network's name is the one the signed invite holds).
Values may be percent-encoded. A link with a key twice, another key or another version is
refused. A link without `f=` needs `--fingerprint` (the `fingerprint` field); given both,
the two must be the same or nothing happens. The link is as secret as the invite, and no error
or log repeats it.

A link with `f=` sends the fingerprint the same way as the invite, so it no longer guards
against someone who can change what you are sent. When that matters, compare the fingerprint
the link holds, or give `--fingerprint`, with one the admin tells you by another channel.

Join checks the invite's version, the CA's signature, the expiry, and that the fingerprint
matches (case and spaces do not matter). A changed byte, an expired invite or a different
fingerprint is refused and nothing is written. Then it:

- adds the network (`id`, `ca`, `fingerprint`, `bootstrap`, and `listen` from `--p2p-listen`) to
  `p2p.networks` in the saved settings file, with no `share`, and sets `p2p.enabled: true`;
- writes the membership log's first entry and this node's key where `serve` finds them;
- prints the peer ID.

The saved settings file is `AHTO_SETTINGS_FILE`, or `settings.yaml` in the user config
directory; a first join creates it. Its other keys are kept, but not its comments. If a config
file already sets `p2p.networks`, join refuses, since the saved file would hide those networks,
and prints the YAML to add there by hand. Give `--p2p-listen` when the node is in server mode
and already in another network.

The saved `fingerprint` pins the network: every time the node loads its membership log,
from the file or from a peer, it refuses a genesis entry that does not hash to it, even one
the CA signed. A network added to the settings by hand may set `fingerprint` too (the value
`ahto p2p network` prints); without it only the CA key is checked.

If the join stops after the settings write (a crash, a full disk), the node has the network
and no log or key. Run `ahto p2p join` again with the same invite (or a new one for the
same network): it sees the network in the settings, checks the invite's CA and fingerprint
against it, writes the missing log and key, and leaves the settings as they are. It keeps a
log file that already holds entries. If the settings hold no `fingerprint` for the network (a
half join from before the pin), join saves the invite's, after the CA check, so the node
pins its genesis from then on. A network that has both a log and a key is joined, and
join refuses it.

**3. Back on the CA machine**, admit the peer ID and publish the log:

```sh
ahto p2p admit 12D3KooWQeoc... --network acme --name laptop
ahto p2p publish --network acme
```

An invite lets a node find the network, not enter it. Until the admit reaches the network's
peers, they refuse the new node.

## A revoked peer is told

A node that cuts a revoked peer first sends it the CA-signed revoke entry on `/ahto/<network>/revoked/1.0.0`, over the connection the peer already has, waits at most 2 seconds and then closes (RFC 0051, "A revoked peer learns why"). In that window the peer is sent nothing else: the membership sync, the phone stream and the authority group's lease, co-sign and raft streams all refuse it, because the node's own policy no longer allows it.

Rule for clients: the notice is a hint, not a verdict. An old CA-signed revoke still verifies on a phone that was admitted again but has not synced the re-admit yet, so a receiver must re-sync the membership log before it logs out or wipes anything, and must never delete or replace a key on the notice alone.

## Running a member in Kubernetes (or behind NAT)

A pod knows only its pod address (a private one) and loopback. A member outside the cluster
that learns only those cannot dial it, and a loopback address it learns is its own. So:

- **Say which address others can dial.** Set `announce` on the network (or `p2p.announce`): the
  Service's LoadBalancer address, or a node address with the NodePort. With `announce` set, the
  node advertises only those addresses, never its pod address. In the Helm chart set
  `p2p.announceHost` (an IP or a DNS name; `p2p.announcePort` when a NodePort differs from
  `p2p.port`) or the full multiaddrs in `p2p.announce`; the chart writes them to
  `config.p2p.announce`. Use `p2p.service.type: LoadBalancer` or `NodePort` so the port is open.
  A LoadBalancer address exists only after the Service does, so install, read
  `kubectl get svc <name>-p2p`, then `helm upgrade --set p2p.announceHost=<address>`.
- **Without `announce`** a node with a public or private LAN address advertises those and keeps
  its loopback addresses to itself. A node whose only address is private still works for members
  on the same network. When every address is loopback, link-local or the container's own private
  address, and the network has no relay, the node logs a warning at start that names `announce`. A container on the
  host's own network gets the warning too; announcing the address silences it.
- **A node never dials loopback or link-local addresses learned from another peer, nor its own
  addresses** (an address you set yourself, such as a bootstrap `/ip4/127.0.0.1/...`, is always
  dialed, so two nodes on one host or a published container port still work), and does not store them in `<id>.addrs`. (A node that listens on loopback only,
  such as a test or a laptop with no other address, may still dial loopback ports.)
- **Finding out.** `ahto p2p status` prints a line when this node advertises only private
  addresses, and one per member it knows no dialable address for. In the API, `GetSelf` has
  `is_member` (this node is a live member of the log) and `holds_ca_key` (it founds the network and serves join), also on each `ListNetworks` entry, so a client tells a founder from a node waiting to be admitted; it has
  `private_only` and `ListMembers` has `no_dialable_address` on each member. `GetSelf` also has `relay_client` (this node asks relays for a reservation) and `relay_addresses` (the circuit addresses the relays holding one give it); each `bootstrap` entry has `addrs`, its configured addresses ending in `/p2p/<id>`. `ahto p2p status` prints the relay addresses, or `no relay reservation`. A relay client says in its log, once per change, `p2p: relay reservation held`, `lost` (with the likeliest reason) or `refused` (with the relay's status, for example `PERMISSION_DENIED`). The log says
  `p2p: member not reached ... no dialable address known` once instead of a list of dials. The
  member that is outside the cluster can still reach the pod when the pod dials it (the link is
  two-way once open); the network only splits when that dial fails, so announce an address.

## A demo organization

A public demo node can be the bootstrap and relay of a demo organization that a laptop joins
from behind NAT. Only the demo's operator deploys this; the steps are:

1. **Make the CA offline.** On a machine that is not the demo node, set up the network and run
   `ahto p2p ca init`. Keep `<id>.ca.key` there.
2. **Make the demo node's key** with `ahto p2p init --network <id>` on the demo node, and
   `admit` its peer ID with `--role bootstrap --role relay` on the CA machine (add `--role member`
   when the node also holds repositories: a node admitted as relay and bootstrap only is a live
   member of the network and no member node). On a v2 network the admin calls `AdmitWorkload` with
   `transport_roles` (`ahto identity admit-workload <peer id> --name <label> --role bootstrap --role relay --role member`
   on the gateway's machine), and changes the roles of a node that is admitted with `--replace`
   ([identity](identity.md), "Give a node several roles"). A new node must
   be seeded by copy: a node with an empty log refuses every peer, so `publish --to` it is
   refused ("this node is not on its list") until the node holds a log that lists it. Copy the
   network's `<id>.members` (the CA-signed log, public data) into the node's p2p directory and
   restart ahto.
   The relay-only deploy run (`--tags ahto_relay`) does both halves, in two runs: run 1 makes the
   key (as the `ahto` user, once), prints the peer ID and turns p2p on (ahto starts with a key and
   no log, and refuses peers); the CA owner admits that ID; run 2 with
   `-e ahto_relay_members_file=<path to <id>.members>` copies the log next to the key (mode 0640)
   and restarts ahto.
3. **Configure the demo node:**

   ```yaml
   public: true
   p2p:
     enabled: true
     mode: server
     nat:
       relay_service: always
       relay_limits: {member_session: true}
     networks:
       - id: demo
         ca: ed25519:...
         listen: ["/ip4/0.0.0.0/udp/4100/quic-v1", "/ip4/0.0.0.0/tcp/4100"]
         announce: ["/ip4/203.0.113.10/udp/4100/quic-v1", "/ip4/203.0.113.10/tcp/4100"]
   ```

   The deploy role does both. `deploy/ansible/vars/demo-relay.yml` holds the shared part (UDP and TCP 4100,
   plain allow, no `limit`, and the `p2p:` settings above); the network id, CA key and announce addresses go in an
   extra-vars file kept outside the repo, at a path the operator chooses (for example `~/<private dir>/demo-relay-host.yml`), as `ahto_p2p_network`; it holds only those three, no secrets. Run `scripts/demo-server.sh root@<host> -e
   @vars/demo-relay.yml -e @<host file>` (the script runs in `deploy/ansible`, so the repo file is `@vars/...`; the host file's path must be absolute) (`deploy/ansible/README.md`); rebuilding the host is the same command again. On a host that was set up another way, `DOMAIN=<the demo domain> scripts/demo-server.sh root@<host> -e @vars/demo-relay.yml -e @<host file> --tags ahto_relay` adds only the relay (the `p2p:` block of its `ahto.yaml`, and the firewall rule) and keeps the rest of its config. Without them the role opens
   only SSH, 80 and 443 and writes no `p2p:` section. Keep `public: true` for the site: a public gateway without
   sign-in does not serve P2PService, and the demo node shares nothing.
   To turn sign-in on at that host later, `--tags ahto_identity` ([identity](identity.md), "Turn it on at an existing public host")
   adds the node's own network, kept apart from the `demo` network it relays for, to the same `p2p:` block; a later
   `--tags ahto_relay` run keeps it.
4. **Invite a laptop.** On the CA machine, `ahto p2p invite --network demo --bootstrap
   /ip4/203.0.113.10/udp/4100/quic-v1/p2p/<demo peer id>`. The laptop runs `ahto p2p join`,
   the CA machine admits the peer ID it prints and publishes, and the laptop restarts
   `ahto serve`.
5. **Behind NAT** the laptop reaches the demo node directly. To reach the other members
   through the demo node's relay, both sides turn on `nat.relay_client` (the laptop holds a
   reservation on the demo node, because the log gives the demo node the `relay` role; a member
   that dials it through a circuit sets the same key). Without that key nobody holds a
   reservation and a member behind a router is reached only by a punched hole or not at all.
   `GET /v1/p2p/networks/demo/self` on the laptop shows its reachability and whether the
   bootstrap peer is connected.

### Strangers and the inbound slots

A client that starts a connection and stops holds one of the node's inbound slots (128 on a small
host, scaled with memory) until its handshake times out: about 4 seconds over QUIC, 15 over TCP.
Three limits bound that, in the order they act:

1. **Per source address, before the handshake.** go-libp2p opens a connection scope when a QUIC
   packet arrives, before any TLS work. `limits.max_conns_per_ip` (default 8; one address for IPv4,
   a /56 for IPv6) caps a source, and a built-in rate limit of its own (a burst of 16, then one new
   connection every 5 seconds) refuses more. A source that has already
   opened half the cap (4) is asked to prove its address first (QUIC Retry), so a spoofed address
   cannot spend another host's share. Loopback is not
   limited. `limits.max_conn_rate` is a separate limit that runs only for TCP.
2. **A lane for members, by source address.** The peer ID is learned in the handshake, so nothing
   before it says who is a member. The node therefore remembers the source address of every current
   member's inbound connection (`limits.member_lane_sources`, default 1024 (0 means the default), only -1 turns the lane off; one member keeps at most 6 addresses, its own oldest going first;
   the address seen least recently goes first when the table is full; IPv4 per address, IPv6 per
   /64; never a relayed or loopback address) and lets that address use go-libp2p's second pool of
   slots when the first is full. The second pool has its own fixed size (`limits.max_peers` inbound
   connections, 128 handshakes at once), not go-libp2p's memory-scaled default. An address stays
   after its member disconnects, which is when it is needed, and goes when the log no longer
   allows every member seen on it; a restart empties the lane until members connect again. A member who connected from an address before is let in
   from it while strangers from many addresses fill the general pool. A member on an address the node
   has not seen, such as a phone that changed network, waits for the general pool. A stranger on
   the same address (a shared NAT) shares the lane, under the same per-address cap.
3. **The handshake timeout** ends every stranger's handshake; the node returns to its baseline
   goroutine count a few seconds after they stop.

What none of them does: tell a member from a stranger on an address the node has not seen. A load
spread over enough addresses to fill the general pool (16 at the default cap) refuses a first-time
member, a phone on a new network and any member in the first seconds after a restart until the
strangers time out. A stranger on an address that once hosted a member (a carrier NAT) shares that
lane, and a packet with the spoofed source address of a known member can use that member's share of the lane. A member that rotates its IPv6 /64 loses only its own oldest addresses. The
lane adds no capacity. Measured numbers: study 0095.

### Relay settings

All off by default; with them off a node behaves exactly as before.

| Key | What it does |
|---|---|
| `nat.relay_service` | `true` starts the relay hop once AutoNAT says the node is public (go-libp2p's rule); `always` starts it at once, for a VM with an open firewall that AutoNAT cannot confirm. Bootstrap and relay nodes only. |
| `nat.relay_client` | a server that is not publicly reachable keeps a reservation on the network's relays (live members with the `relay` role); a client mode node holds none but may dial through a circuit. Needs `nat.autonat`. |
| `nat.reachability` | `auto` (default) lets AutoNAT say whether the node is public, as go-libp2p does; a `relay_client` still looks for a relay while AutoNAT has no answer (a node in a container behind NAT with a peer or two stays `unknown`), and stops once AutoNAT says `public`; `private` says the node is behind NAT at once, so a `relay_client` reserves on a member relay without waiting for AutoNAT; `public` says it is dialable, so it never reserves. A wrong value costs: `public` behind NAT means no reservation and an unreachable node; `private` on a reachable node means peers are relayed when a direct connection would work, which adds relay load and latency. Does not change `relay_service`, which starts the hop on its own; `public` with `relay_service: true` starts the hop at once, so it needs `relay_limits.member_session: true` (refused otherwise, like `always`). |
| `phone.enabled` | off. Serves `PhoneLinkService` (`phonelink_*` tools, `/v1/phone/...`) to the terminal app on this machine: it publishes items for the paired phone and reads the phone's signed answers back, all on loopback (RFC 0052). Needs `p2p.enabled`. Every method needs the grant `phone.link` (or a network admin) while sign-in is on and a loopback caller with the write token while it is off; a public or remote-open gateway without sign-in leaves it out. The phone stream (`/ahto/<network-id>/phone/1.0.0`) is served by the same setting: only a live member the app has paired may open it, frames are at most 128 KiB, answers at most 10 per second per stream; detail, terminal, push-token, attestation and sign-in frames at most 1000 per second (burst 1000) and any frame at most 1100 per second: a detail over the rate gets a `rate_limited` reply and the stream stays up (a terminal-open, push-token, attestation or sign-in frame over the rate is dropped silently, the stream also stays up, bounded by the same 1000 per second), a detail reply that finds the phone's 32-frame out queue full drops the phone like a missed items update, so it redials and asks again, and more than 1000 refusals within 5 seconds reset it (RFC 0052, 2026-12-21); a network a hot Reload starts gets it without a restart. The relay addresses handed to a paired phone are logged as a count only, once per change: `p2p: phone relay addresses` with `network`, `count`, `before`, `relays` (relay members known) and `skipped` (relays that gave no address a phone can dial). |
| `phone.agents` | off. Lets the terminal app publish its agents table and one status value to the phones it paired (`PublishAgents`, `PublishStatus`; RFC 0052 step 8). Names and projects are the person's data: they go only to the paired phones, are held in memory until the publisher's `WatchLink` ends, and are never logged. Needs `phone.enabled`. |
| `phone.push.enabled`, `phone.push.key_file`, `phone.push.key_id`, `phone.push.team_id`, `phone.push.topic` | off. Sends one generic APNs alert (`Ahto: a question is waiting`, sound, time-sensitive, collapse id `ahto-ask`, nothing of the item) to a paired phone that is not connected when an item new to the table is published; at most one per phone a minute. The phone sends its token on its link (`PhonePushToken`, field 14: 1 to 100 bytes, environment `production` or `development`); the gateway keeps it per paired phone in `<p2p.dir>/<network>.phone-push.json` (mode 0600), replaces it on each send, drops it when the phone is unpaired or APNs answers 410 or `BadDeviceToken`, and never logs it. `key_file` is the `.p8` from the Apple developer account, a path in `p2p.dir` unless absolute (for example `AuthKey_<KEYID>.p8`); `key_id` is its id, `team_id` the team, `topic` the app's bundle id (placeholders here: `<KEYID>`, `<TEAMID>`, `<bundle id>`). Needs `phone.enabled`. Enabled with a missing field or an unreadable key, the gateway logs one error naming the path and runs with the push off. Sends go through a queue of 64 and never hold up publishing; a full queue drops the push and counts it. RFC 0052 step 10; the wake through the bootstrap (RFC 0048) stays the later design. |
| `phone.attest`, `phone.attest_app_id` | `warn` (effective only with an app id; empty id leaves it off). App Attest for the phone link (RFC 0052): the gateway sends each phone stream a 32 byte challenge (`PhoneAttestChallenge`, field 15), the phone answers with Apple's attestation of its key (`PhoneAttest`, field 16) and adds an assertion (`PhoneAnswer.assertion`, field 7) to each answer. `off` sends nothing and checks nothing; `warn` checks, logs the peer id and a reason and counts a failure, and accepts the answer; `require` refuses an answer without a valid assertion (`attest_required`, `attest_invalid`). `attest_app_id` is `<team id>.<bundle id>`. The gateway keeps each phone's attested key, key id, environment and counter in `<p2p.dir>/<network>.phone-attest.json` (mode 0600), and drops it when the phone is unpaired. Needs `phone.enabled`. A phone paired before this release has no admitted signing key on the gateway and attests after it pairs again. |
| `phone.terminals` | off. Lets the terminal app share terminal tabs read-only with the phones it paired (`PublishShares`, `PushTerminalFrame`; RFC 0052 step 9). Only the app that watches the link publishes; only a paired phone gets the list and the frames of a tab the app shared; the phone can open and close a view; the view itself is output only. Typing and starting work are a separate, signed request behind `phone.requests` (next row), never a frame of the view. Nothing is stored: a frame is queued for one phone (at most 2 queued per phone; a slower phone ends with `SLOW`), at most 2 views per phone and 8 per network, 16 KiB per frame, 64 KiB/s per view (16 KiB/s relayed). Output is never logged. Needs `phone.enabled`. |
| `phone.views` | on, unlike the switches beside it. Lets the terminal app offer views, such as a discussion with an agent or the tasks, to the paired phones it names (`PublishViews`, `PushViewPart`; [RFC 0074](../atlas/rfc/0074-views-on-the-phones-the-app-names.md)). By itself it sends nothing: nothing leaves the Mac until the app names a phone. The list goes only to the phones named in the same call, no phones means nobody, and any other phone gets the same answer (`UNSHARED`) as for a view that does not exist. At most 128 views for 32 phones, 3 open requests per phone and 16 per network, 16 KiB per part, 64 KiB/s per request (16 KiB/s relayed), 2 parts queued per phone. Nothing is stored and nothing of a view is logged. The list ends with the app's `WatchLink`, and a phone that is unpaired leaves it. Taking views back needs no right to change settings: publish an empty list. `false` forbids views for every app: the calls answer `FAILED_PRECONDITION` with the setting's name. Does nothing while `phone.enabled` is off. |
| `phone.requests` | off. Lets the paired phone's signed request to start work reach the terminal app (RFC 0052 section "The phone may start work on the Mac"): start a workflow, open a new agent tab, or send one line of text (at most 1 KiB) to a shared terminal or an agent, each after Face ID on the phone and signed by the phone's answer key under its own domain (`ahto-phone-request-v1`). Needs `phone.enabled`. It is the gateway's second lock; the terminal app has its own off-by-default switch and the app's switch is the one that counts. The frames are on the phone stream, field numbers 17, 18 and 19 of `PhoneFrame`: `PhoneRequest` (phone to gateway), `PhoneRequestResult` (gateway to phone: one result, or two for a queued line) and `PhoneOffers` (gateway to phone, the last value, on connect and on every change; always empty while the switch is off). The app hears a request as a `RequestReceived` event of `WatchLink` (the phone's own bytes, untouched), answers it with `ResolvePhoneRequest` and publishes what it allows with `PublishOffers`. The gateway only relays and holds no key: with the switch off it answers `gateway_off` and forwards nothing; it refuses a request whose signed `expires_at` is past (`expired`) or more than 60 s ahead or missing (`bad_request`; a pre-filter, the app checks again), a request over 4 KiB or with text over 1 KiB (`too_large`), a missing, repeated or long id (`bad_request`), more than 10 a second per phone over all its streams (`rate_limited`, burst 20), a full app queue or more than 8 requests open at the app for one phone (`busy`) and no watching app (`no_app`); it keeps the last result per phone and request id (a `QUEUED` one stays open until its second result or 11 minutes) so a retry gets it and the app is not told twice, and drops a result for a request that is not open. The terminal app verifies the signature (`VerifyPhoneRequest`), the nonce, the expiry, the offered ids, its caps and the locked Mac, and decides; `PhoneSession.SendRequest` is the phone's call, its results come from `Recv`. The phone can pick only what the Mac offers (workflow, tool and project ids, never a path or a command). |
| `nat.relay_limits.member_session` | with `relay_service`: only live members of the log may reserve (not a `client`) or open a circuit, and the limits below take member-session values. Needs a members network. |
| `nat.relay_limits.reservations`, `reservation_ttl`, `circuits_per_peer`, `duration`, `bytes`, `buffer_size` | `32`, `1h`, `4`, `10m`, `64 MiB` each way, `2048`; set only with `member_session`. |

A relayed connection carries the membership sync (the node opens its streams with
`network.WithAllowLimitedConn`), not bulk transfers. A node reached only through a relay stays
out of the DHT routing table. Revoking a member, or changing its role to `client`, closes its
reservation and circuits at the next enforce (a log change runs one at once; a timer runs one otherwise). `relay_service:
always` is refused without `relay_limits.member_session: true`.
The relay sees which members talk, when and how many bytes, not the content: the circuit is
encrypted end to end. Worst case on a relay is reservations times circuits per peer times
bytes each way; read that before turning `always` on.

The laptop's own repositories stay in Personal: the demo network's entry has no `share`.

#### Operator notes

- **`member_session` is the access check.** With `relay_service: true` and no
  `relay_limits.member_session`, the hop keeps go-libp2p's defaults and no member check: a
  peer the gater lets connect (a pinned non-member bootstrap peer, for one) can reserve and
  open circuits. `always` without `member_session` is refused at settings validation. The demo
  node must run with `member_session: true`.
- **Circuits per peer.** go-libp2p caps the circuits a peer may hold at 4 (`circuits_per_peer`),
  counted for the peer as source and as destination. A live member can open 4 circuits to one
  victim member and keep them for the circuit duration (10 minutes), so other members cannot
  reach that victim through this relay meanwhile. It costs the attacker 4 circuits and no
  more than the byte limit; there is no code to stop it in this step. Mitigations to weigh
  later: a per-destination cap in the ACL, a shorter duration, or a second relay
  (a node keeps reservations on 2 relays).

## Not built yet

- Enforcing `share` on the paths that move repositories and lake data over the network
  ([design](../atlas/rfc/0008-p2p-networks-per-organization.md), chunk 5). Dispatched runs are enforced.
