# Sign-in, people and recovery

On a members network, people sign in to the gateway with a device key or a passkey, and every call is checked against a signed membership log.

This page covers the part of [networking](networking.md) that is about people: who may sign in,
how to bring someone in, and how a network is recovered. It is built and has tests; the commands and calls below come from the code and its protocol file, and the sign-in flow was not run end to end for this page. The design is
[RFC 0014](../atlas/rfc/0014-enterprise-identity-and-membership-log-v2.md).

## A public node

A node run with `public: true` that turns sign-in on keeps three rules (RFC 0059, section 14):

- It refuses to start unless the network with `authority.member: true` is one this node founded: the CA key file for the network (`<id>.ca.key` in `p2p.dir`) must exist and match the network's `ca`. A bootstrap or relay entry of someone else's network (id, `ca`, announce, listen) holds no such key and is refused. It also refuses a network that is the same as another of its `p2p.networks` (same `id` or `ca`). Give the node a network of its own for sign-in; it may still belong to others as a relay or bootstrap member.
- The `P2PService`, `PhoneLinkService` and picture rpcs stay out of its catalog with sign-in on, as they do with it off, and the debugger stays denied except `GetNodeStats` for an admin. Use the CLI on the machine for peer administration. With `protocol.allow_remote` and no `public`, they stay out only while sign-in is off.
- Its session cookie is `HttpOnly`, `SameSite=Strict` and `Secure`, a write with the cookie must come from the node's own origin, sign-in starts, finishes and invite redemptions are rate limited per client address (so a stranger cannot drain the bucket for the owner), and the admin listener is never started.

The reverse proxy in front of a public node must send `X-Forwarded-For` (or `CF-Connecting-IP` / `X-Real-IP`), or be listed in `protocol.trusted_proxies`. Without it the gateway sees a request from this machine: the session cookie is not marked `Secure` and every visitor shares one rate-limit key. The deploy check for a node with sign-in on verifies that `Set-Cookie` carries `Secure` through the real proxy.

A web server that serves the page itself, as files, must send the two headers that ahto sends with it, so that no other page can show it in a frame: `Content-Security-Policy: frame-ancestors 'self'` and `X-Frame-Options: SAMEORIGIN`. One that only passes the requests on to ahto needs nothing for that.

The proxy must also decide the client address itself. The gateway trusts `CF-Connecting-IP`, then `X-Real-IP`, from a proxy on this machine, so a request that reaches the proxy directly (around Cloudflare) could forge either and get a fresh rate-limit bucket every time, which voids the visitor limits, the sign-in throttle and the tester tier. The demo's Caddyfile (`deploy/ansible/roles/ahto/templates/Caddyfile.j2`) trusts only Cloudflare's published ranges (the role variable `ahto_cloudflare_ranges`, with its source and date) as proxies, so Caddy's `{client_ip}` is the real client for a request through Cloudflare and the socket peer for any other. It then overwrites `CF-Connecting-IP`, `X-Real-IP` and `X-Forwarded-For` with `{client_ip}` before ahto sees the request; a client-sent value is never passed on. `scripts/deploy-check.sh ansible` renders the file and asserts all three overwrites (`deploy/ansible/tests/render-caddy.yml`). A proxy of your own needs the same rule: set the address headers from the socket, never pass them on.

After a deploy, run `scripts/demo-header-check.sh https://<origin>` from outside. It sends probes without and then with a different forged `CF-Connecting-IP`, `X-Real-IP` and `X-Forwarded-For` each, and fails unless both runs hit 429 after the same number of answers (one bucket). Only the route's success code (`EXPECT`, default 200) counts as an answer; each run prints its status-code histogram with the split of its 429s, and only the gateway's own 429 counts (its problem body naming `too many requests from this client` or `too many sign-in starts`; a 429 from an edge or CDN in front of it is "other" and ends the run "nothing proven"), a third run forges only `CF-Connecting-IP` to name the header that changes the bucket, and a run answered with other statuses ends "nothing proven" (exit 2) instead of passing or failing. It also fails on any `Set-Cookie` without `Secure` and `HttpOnly`; a sign-in start sets no cookie, so the flags of the session cookie itself are covered by the gateway's tests, not by this script. Last it compares the Cloudflare ranges the Ansible role trusts with the lists Cloudflare publishes: a difference fails and is printed.

### Turn it on at an existing public host

A host whose `ahto.yaml` is hand tuned gets sign-in with one opt-in deploy run that changes only what sign-in needs
(`deploy/ansible/README.md`, "Sign-in on an existing public host"):

```sh
DOMAIN=<the demo domain> scripts/demo-server.sh root@<host> --tags ahto_identity \
  -e '{"ahto_identity_shares": ["github.com/acme/*"]}'
```

It backs up `ahto.yaml` and the Caddyfile, installs the Caddyfile above (validated first), makes the node's own network once
with `ahto p2p init` and `ahto p2p ca init` as the service user (the CA key is made on the host and never leaves it), adds that
network (`authority.member: true`, the `share` list) to the `p2p:` block and `protocol.limits.tester` to `protocol:`, restarts
ahto and checks from the host that an identity call with no session answers 401 (with sign-in off the route is 404) and that
`ahto identity status` shows the node key signing in. If anything fails, both files are put back and ahto is restarted on them.
It reads `ahto version` first and refuses a binary older than `ahto_identity_min_version`, and after the restart it also
checks, with no session, that `/v1/identity/persons` is refused, that `/v1/source/repositories` still answers 200 with every
shared repository and one source read answers 200, and that the proxy path answers the same 401.
A second run changes nothing. The tuned keys of `ahto.yaml` stay byte for byte; the run refuses a file with its own `p2p:`
outside the relay run's block, a `protocol.limits:` without `tester`, or a network of the same id with another `ca`.

**The first admin and tester invites.** `ahto ui` mints no one-time code on this host: a gateway with `protocol.allow_remote`
mints none (`cli/settings.go:399`, `src/identity/service.go:511`), and that is by design. The founder is the node key, an owner
with the admin role (`p2p ca init`, `cli/p2p_members.go:568`). The owner gets in with an admin invite, made by the node key over
loopback and kept in a root file no agent reads:

```sh
DOMAIN=<the demo domain> scripts/demo-server.sh root@<host> --tags ahto_identity_admin_invite
```

The step (`deploy/ansible/roles/ahto/tasks/identity_admin_invite.yml`) signs the node key in on the host, makes a one-use invite
for the admin role with a one-hour `ttl`, writes the token from curl straight to `/root/ahto-admin-invite.token` (0600), signs
the session out and deletes its file; no result, log or `-vvv` output holds the token, and the run prints only the expiry and
the path. The owner then: (1) `ssh <host> sudo cat /root/ahto-admin-invite.token` and `sudo rm /root/ahto-admin-invite.token*`;
(2) opens `https://<domain>/#invite=<token>` and registers a passkey (that person is an admin); (3) as that admin makes tester
invites with `POST /v1/identity/invites` ([Give a tester a key](#give-a-tester-a-key)), where the token is shown only to them.
Only invites for roles are made this way; no code path lets a remote caller mint a code or an invite.

## When it applies

Sign-in is on when both of these hold:

- the network is a members network (it has a `ca`);
- this node is a member of the network's authority group (`authority.member: true`).

Where the caller is does not turn it off. A gateway on `127.0.0.1` asks every call for a
session too: without one the call is refused with `unauthenticated` ("sign in first"). Only
the sign-in calls themselves, `initialize` and `tools/list` over MCP, and the public reads of
a gateway in public mode need none. What differs for a caller on this machine is that it needs
no lease from the authority, and that `ahto ui` can hand out a one-time code. A node that is not
in the authority group, or a network with no `ca`, has no sign-in, and a gateway on `127.0.0.1`
then has no sign-in (a write needs the write token); that is how the [getting started](getting-started.md)
setup works. Passwords and accounts at another provider
are not offered: identity is key-based only.

## The authority group

The people, credentials and grants live in a membership log, version 2. A small group of nodes
(3 or 5 is the design) agrees on each new entry with Raft, so the network
keeps working while one of them is down, and nobody can rewrite the log alone. Each member of
the group says so in its config, with the peer IDs of the first voters, the same list on each:

```yaml
p2p:
  enabled: true
  networks:
    - id: acme
      ca: ed25519:...
      authority:
        member: true
        voters: ["12D3KooW...", "12D3KooW...", "12D3KooW..."]
        # dir: acme.authority      # Raft's files and the sessions, in p2p.dir
```

A member entry is expected to carry the `ca` that `ahto p2p ca init` printed. Without it the node still starts, logs one warning per network at start, and trusts the first founding record it sees.

`voters` is read once, when the group starts in an empty folder. If it is left out, the group is
this node alone. Only a voter holds a lease. A member that is in the log but not in `voters` signs and answers no
lease renewals, so it never serves a remote call, however well it reaches the authority. Its
remote calls answer "this node is not an authority voter" and name `authority.voters`; list its
peer ID there when the network is founded, or call a voter. A voter that cannot reach the
authority answers "the network authority is not reachable" instead. The authority status says
the same: `lease_state` is `NOT_VOTER` on a node outside `authority.voters` (not `RECONNECTING`,
because it never holds a lease and will not reconnect), and `ahto p2p status` prints a line
that names `authority.voters`. `NOT_VOTER` is a new value of the `LeaseState` enum; clients
that predate it read it as an unknown number, which proto3 enums allow. A network at log version 1 (the `p2p admit` log in [networking](networking.md))
keeps working as it is; v2 is what `authority.member` turns on.

### Checkpoints

A new member can start from a CA-signed checkpoint entry instead of replaying the whole log.
Only a process that holds the CA key can sign one, so the key stays off the other members.
Run the node that has the key (the file `p2p ca init` made, in `p2p.dir`) with
`authority.checkpoint_every: 1000`. While it leads the group it appends a checkpoint once
every 1000 entries since the last. Zero, the default, never does.

```sh
ahto p2p ca checkpoint    # sign one now, on a node run this way
```

The command asks the running gateway, as the owner or an admin. A node without the CA key
refuses it.

To keep the CA key off every gateway, sign offline. The key file stays on one machine that
runs no gateway:

```sh
ahto p2p ca checkpoint --draft > draft          # on any gateway: an unsigned checkpoint
ahto p2p ca checkpoint --sign draft > signed    # on the CA machine, from the key file
ahto p2p ca checkpoint --submit signed          # on the gateway: it commits the entry
```

`--sign` needs the config and the CA key file, not a gateway. It signs only a checkpoint
draft made for that key. A draft goes stale when another entry lands first; the gateway then
answers that it must be taken again.

## Sign in

`ahto ui` is the first sign-in. On the machine that runs the node, it signs a challenge with the
node's own key and prints a one-time code, good for five minutes, from this machine only:

```sh
ahto ui
```

Open the web UI and enter the code; you are the network's owner. A newer code replaces the last.

```mermaid
sequenceDiagram
    participant Y as You
    participant C as ahto ui
    participant G as Gateway
    participant W as Web UI
    Y->>C: run it on the node
    C->>G: signed challenge
    G-->>C: one-time code
    C-->>Y: code and address
    Y->>W: enter the code
    W->>G: sign in with code
    G-->>W: owner session
```
A gateway with `protocol.allow_remote` set mints none, so on one of those, sign in with a
device key or a passkey you added earlier.

To sign a phone in, list the https origin it opens in `protocol.origins` and run
`ahto ui --phone` in a terminal. It makes a member invite that works once for ten minutes and
prints a QR of its link (`<origin>/#invite=<token>`). The phone opens the link, accepts the
invite and registers a passkey at that origin. The one-time code is never minted or redeemed
for a remote client. With no https origin listed, or with output that is not a terminal, the
command refuses and makes no invite.

How long a session lasts depends on the network's session profile, part of its policy
(`GET /v1/identity/policy`):

- **personal** (the default): each call keeps the session alive, and it ends after 30 days
  without use. The policy can set a different idle limit.
- **enterprise**: after an hour without use, the session refuses calls until the same device
  key or passkey signs in again (`POST /v1/identity/signin`). That keeps the session. Either
  way it ends 24 hours after sign-in.

When a session ends, the gateway's log says why in one info line, `identity: session ended`, with the
`session` id and the `credential` id (never the session's secret) and a `reason`: `signed_out`, `revoked`,
`credential_removed`, `person_removed`, `person_suspended`, `rekey`, `idle`, `life`, `not_delivered` or
`one_part` (a browser's session from before 0.2.16: sign in once more).

**Which address.** A gateway on `127.0.0.1` holds `::1` at the same port too, so `localhost` reaches it either
way. If another program is on that address, `ahto serve` does not start and says so.

**How a session is sent.** A program gets one secret, in the `ahto_session` cookie of the answer (the
`ahto-session` header over gRPC), and sends it back in that cookie or the `ahto-session` header. A web
page gets the secret in two parts: the first in a cookie named after the
gateway's port, which no script can read, the second in the answer (`session.page_secret`), which the
page keeps in its own storage and sends in the `ahto-page` header, or on a WebSocket as the
subprotocol `ahto-page.<part>` beside `ahto` (`mqtt` on `/mqtt`). A page's call needs both. A caller is
a page when it sends `Origin`, `Sec-Fetch-Site` or `ahto-page` (`new` before the first sign-in).

A coding agent signs in the same way: `ahto mcp-headers` signs in with the node's key, so by default
the session carries the owner's rights, and prints the session as a header for the agent's MCP
connection (`ahto setup` wires it for Claude Code, see
[the gateway](mcp.md#when-the-gateway-has-sign-in-on)); the other agents go through
`ahto mcp-proxy`. `--member` (or `--grants member`) signs in with an agent credential of its own
instead, a member who only reads; `--grants tasks` adds `tasks.write` and `--grants source` adds
`source.write`. `ahto setup` is the one that defaults to a member: its `--agent-role` is `member`
unless you pass another, and `--agent-role owner` is the node's key.

### Add a device key to the owner

`ahto identity add-key` adds a key made in another app, such as the terminal app, as a credential of
this node's owner, so that app signs in as the owner with its own key (RFC 0047). It runs where the
gateway and its key are: on this machine, or `docker exec ahto ahto identity add-key ...`. Two steps:

```
ahto identity add-key --begin
# fingerprint: <network fingerprint>   nonce: <64 hex>   expires: <time>
# the app signs SHA-256("ahto-poc" || fingerprint bytes || nonce || key id) with the new key, and
# shows the key's fingerprint and a code (10 hex characters, xxxxx-xxxxx)
ahto identity add-key --finish --key <key id hex> --signature <hex> --nonce <hex> --code <code>
```

The key id is the key type byte (`01` Ed25519, `02` P-256 as the 65-byte uncompressed point, `03`
ML-DSA-65) then the raw public key. A P-256 signature is `r || s`, 64 bytes. `--finish` prints the
key's fingerprint, never the code: it adds the key only when `--code`, read from the app's screen, is
the code it computes for that key and nonce, so the owner sees it is the same key and the same
challenge. A mismatch prints the fingerprint and "code does not match", nothing more; if the command
printed the code, a pasted key swapped for another would show the code of the swapped key and the
owner would type it. `--begin` and `--finish` both refuse a gateway that is not on this machine. The
command signs in as the owner over loopback with the node key, as `ahto ui` does, so it needs the node
key file readable by the OS user, and it ends that owner session when it finishes, whether the add
worked or not. The nonce lives five minutes and works once. A key that is already a credential, of
anyone, is refused, and so is a signature that does not prove the key. The add is in the audit log as
`credential.add` (key id and person, nothing secret).

Pass the values in a file or on stdin, not as arguments: `--from <file>` (or `--from -`) reads
`key: <hex>`, `signature: <hex>`, `nonce: <hex>`, `code: <code>` and `label: <name>` lines, and a flag
overrides its line. Arguments are visible to every user on the machine in the process list. Someone who
sees them within the five minutes could bind the app's key to their own person first, since the key
and signature are not secret, which denies the owner the add. It does not give them the owner's
access: the code and the node key are still needed.

**After this, the app's key is a permanent admin credential of the owner's person, until it is
revoked.** It signs in as the owner and carries every grant the owner has, with no expiry. To take it
back, revoke the credential as an admin: `POST /v1/identity/revoke` with the credential's id (the key
id in hex; `GET /v1/identity/credentials` lists them), which signs out its sessions and stops it
signing in.

### Turn sign-in on with your own key

`ahto identity first-key` turns sign-in on for a network that takes invites, with your key as the owner's, while the gateway
runs. It is for an app that keeps your key, such as the terminal app, and runs where the gateway and its key are, as `add-key` does.

```
ahto identity first-key --begin
# network, peer, fingerprint, state: none, nonce: <64 hex>, expires: <time>
ahto identity first-key --finish --from <file>
# key: <fingerprint>, state: on, sign_in_fingerprint, keys
```

The app signs six lines with one line feed between them and none at the end: `ahto/first-key/v1`, the network, the peer ID, the
fingerprint, the nonce and the key id, both in lower-case hex. The key id and the forms of a signature are those of `add-key`, and
so are the file's lines `key`, `signature`, `nonce` and `code`. The nonce lives five minutes and works once; a second `--begin`
ends the one before. `--network` names the network when more than one takes invites.

**From then on every call needs a session.** Run `ahto setup` again for the agents of that machine.

When the start fails, the gateway goes on without sign-in and `--begin` says `waiting` with the key that is there. The same key
may try again. When that key is gone, `--discard` sets the unfinished start aside, on disk under another name, and another key
can begin. A network whose sign-in was ever on takes no first key: set `authority.member` to turn it on again.

### Locked out of the CLI

Every `ahto` command that talks to a gateway on this machine (`ahto ui`, `ahto p2p status`,
`ahto identity add-key`, the agent and MCP header commands) signs in as the owner with this node's
key, as a credential in the membership log. If that credential is revoked, each of them is refused
with "the signature does not sign this challenge with a live credential". A revoked key can never be
bound again, so the node key cannot come back; the way in is another key.

Since this fix the gateway refuses to revoke its own node key (`Revoke` answers FAILED_PRECONDITION,
reason `own_node_key`; revoke the person or rotate the node instead), and `GetInfo` names it in
`node_credential_id` so a client can mark it "this gateway's key". A node whose key was revoked
earlier, or by a gateway from before the guard, is recovered like this:

1. **Read the cause.** When the node's log is on this machine, the refusal says it: "this node's key
   was revoked at entry N on <time>; set identity.owner_key_file to another bound key". Only the
   command line says it; the gateway's own refusal is one text for every cause.
2. **Make a key and print its proof**, on the machine of the gateway:

   ```
   ahto identity add-key --new-key ~/.config/ahto/owner.key
   ```

   It makes an Ed25519 key file (mode 0600, the node key's format; an existing file is reused) and
   prints one block. The private key is never printed. The block is `name: value` lines, every value
   lowercase hex except `expires`, `owner_key_file` and the last line (a hint):

   ```
   credential_id: <66 hex: the type byte 01, then the 32-byte public key>
   nonce: <64 hex>
   signature: <128 hex: Ed25519 over SHA-256(PossessionText), 64 bytes>
   network_fingerprint: <hex>
   expires: <RFC 3339, five minutes from now>
   owner_key_file: <absolute path>
   ```

   `signature` is the possession proof of RFC 0014: Ed25519 over `SHA-256("ahto-poc" || fingerprint
   bytes || nonce || credential_id)` (`identity.PossessionText`). The nonce comes from
   `CreateSignInChallenge`, lives five minutes and works once. Run the command again for a fresh one.
3. **Bind it with an admin client that is still signed in** (the terminal app with its own device
   key, or any admin credential). The client signs in again so the sign-in is under five minutes
   old, then calls `AddCredential` (`POST /v1/identity/credentials`) with exactly those three
   values: `nonce`, and `credential.device_key` with `key_type` = 1 (Ed25519), `public_key` =
   `credential_id` without its first byte, and `signature` (bytes are base64 in JSON). The new key is
   a credential of the person that client signed in as, with their grants.
4. **Tell the command line to use it.** Set `identity.owner_key_file` (`AHTO_IDENTITY_OWNER_KEY_FILE`)
   to the file. `ahto ui`, `p2p status`, `identity add-key` and the rest sign in with it from then on;
   empty, the node key signs in.

If no admin credential is left at all, the network is recovered by its guardians (see Recovery).
Keep the key file as private as the node key: it signs in as the owner.

### Agents on a machine without the gateway's key

When the gateway runs in a container, this machine has no network key. Give `ahto setup --identity on`
an admin key of that network once, and name the gateway from outside the port it listens on:

```
ahto setup --identity on --owner-key <admin key file> --gateway-peer <peer id>
```

The peer id is what `ahto p2p id --network <n>` prints where the gateway runs (`identity.gateway_peer`
sets it in the settings). The owner key signs only for a gateway whose sign-in challenge names that peer,
so whatever else holds the port cannot pass the owner's signature on to another gateway; without it,
setup refuses and says how to get it. `--gateway-network <fingerprint>` (`identity.gateway_network`) is
optional and also pins the network: use the `sign-in fingerprint:` line of `ahto p2p network --network <n>`
(the `fingerprint:` line above it is the older membership log's and never matches a sign-in challenge).
Without the network pin, setup prints the network fingerprint it signed into, so you can compare it. A
node that did not found the network keeps no genesis file, so its `p2p network` says the sign-in
fingerprint is not kept there; read it from that line of setup instead. Setup then signs in once,
invites a key of the agent's own (member unless `--agent-role` says otherwise), signs the owner session
out and keeps the agent key 0600 in the config folder, like `ahto identity join`, with the pinned peer
id beside it. If the gateway took the key but its first sign-in failed, the key is kept and running
setup again signs in with it.

The peer pin is what binds the gateway. Do not share a node key file between gateways or networks: two
gateways that hold the same key have the same peer id, so with a shared key and no network pin the
owner's signature for one can be passed on to the other. Pin the network as well when keys may be shared.

Run setup only while the gateway's container is up and holds its port: check `ahto p2p id` there first. The pin stops a pass-on to another gateway, but not to the pinned gateway itself when something else holds the port and that gateway is reachable by another route.

The Claude Code helper (`ahto mcp-headers`) and `ahto mcp-proxy` then sign in with the agent key, never
with the owner key, so an agent carries the agent role's rights and not the owner's. The owner key is
read for that one step and never written to the settings: do not keep it where the agent user can read
it. Put it on removable media or under another OS user, and take it away after setup.
(`identity.owner_key_file` still works as the source of the key when it is set already, but setting it
for this is not advised.) A key the gateway removed is not admitted again; delete its file to admit a
new one.

### Is my sign-in working

```
ahto identity status            # one line per sign-in path, the lines `ahto doctor` prints
ahto identity status -o json    # the same, for a script or an agent
ahto identity status --helper-prefix "docker exec ahto"   # also a container's ahto
```

It lists every way this machine signs in: the command line (`identity.owner_key_file`, else the
node key), a container's ahto, each Claude Code MCP entry and relay that points at ahto. It reads
this machine's keys and its copy of the membership log; it asks the gateway nothing, so it runs
offline. It never prints a key, only the fingerprint. It exits non-zero when a path is refused.
`ahto doctor` prints the same lines in its sign-in section, from the same code.

When a path's key is revoked (or is the node key), the `fix` is the setup line that moves it to an
agent key. For a Claude Code MCP entry it is `ahto setup --identity on --agent claude --agent-role
<role> --mcp-url <the entry's address>`: the role is the entry's own, and `tasks` for an entry that
signs in as the owner. It adds `--gateway-peer PEER_ID` when no agent key for that role is kept on
this machine (replace `PEER_ID` with what `ahto p2p id --network <network>` prints where the gateway
runs). For the container CLI and the other paths the role is `member` unless the path has one.

The JSON is a list, one object per path, in the order `doctor` prints them. The shape is stable;
fields are only added.

| field | meaning |
| --- | --- |
| `name` | the path, as `doctor` names it (`sign-in: host CLI`, `sign-in: MCP entry ahto (user) <url>`, ...) |
| `level` | `ok`, `warn` or `error`, as `doctor` |
| `message` | the text line, as `doctor` prints it |
| `key.fingerprint` | the key's fingerprint (absent when there is no key) |
| `key.source` | what names the key: `the node key`, `identity.owner_key_file`, `agent credential <role>`, `no network key here (...)`, `a fixed header` |
| `key.node_key` | present and true when it is the gateway's own node key |
| `key.state` | `live`, `revoked`, `unknown` (the log is not on that machine) or `none` |
| `key.revoked_at`, `key.revoked_time` | the log entry that revoked it and its time (RFC 3339, UTC); only when revoked |
| `key.file` | an agent credential's key file path, never its content |
| `works` | `true` the path works, `false` it is refused, `null` not known from here |
| `reason` | why, when it is not a plain yes: `revoked`, `unverified` (the log is not on that machine, so only the gateway knows), `no_key` (no network key here), `not_made` (an agent credential not made yet), `node_key` (works, but an agent should not use it), `helper_refused` and `helper_failed` (the entry's own helper), `unreadable` (the container's ahto could not be asked), `fixed_header` (no sign-in) |
| `fix` | what to run, when something is wrong |

A revoked owner key reads `works: false`, `reason: revoked`, its `revoked_at` and `revoked_time`,
and a `fix` that points at the way back in above. A credential's `purpose` is not part of this
yet (RFC 0047, 2026-12-17 note).

## Bring someone in

An admin creates an invite; the person accepts it with their own device key or a passkey and
becomes a member. The calls are on the gateway's REST API under `/v1/identity`:

| Call | What it does |
|---|---|
| `POST /v1/identity/invites`, `GET /v1/identity/invites` | make an invite (7 days by default, up to 30; `access_ttl` ends the roles after the join, see [Give a tester a key](#give-a-tester-a-key)), list invites |
| `POST /v1/identity/invites/peek` | the invite page checks a token without spending it (no session; see [Share a link](#share-a-link)) |
| `POST /v1/identity/invites/accept` | the invited person accepts |
| `GET /v1/identity/persons`, `/persons/{id}` | list people (admins see everyone, others see themselves) |
| `POST /v1/identity/roles/grant`, `/roles/revoke` | give or take the role `admin` or `member`, or grants by name (see [Grants](#grants)), network-wide or on a resource pattern |
| `POST /v1/identity/revoke` | sign out a person, a credential or a workload |
| `POST /v1/identity/credentials`, `GET` the same | add a device key or passkey, list them |
| `POST /v1/identity/workloads`, `GET` the same | admit a machine (a build server, a service) by peer id with no role until granted, with one or several transport roles (`transport_roles`) or change them (`replace`), list machines with all their roles (admins only) |
| `GET`, `POST /v1/identity/policy` | the network's session policy |
| `GET /v1/identity/session`, `/sessions`; `POST /sessions/revoke`, `/signout` | your sessions |
| `GET /v1/identity/authority` | whether the group has a leader and is reachable |

The network keeps at least one admin: the last one cannot be taken away. Every call is checked
against the log and is denied unless a rule allows it. The full request and response shapes are
in `proto/ahto/identity/v1/identity.proto`.

### Give a node several roles

A node's transport roles say what it does on the network: `member` (it holds the network's repositories), `bootstrap` (others start from it), `relay` (others reserve a circuit on it) and `client` (a phone that only dials out). A node may hold several, and a public relay node needs `relay` beside `member` and `bootstrap`. `AdmitWorkload` takes `transport_roles`, a list (the older single `transport_role` still works and is added to it; with neither the node is a member), and `client` is refused beside another role. On the machine the gateway runs on, `ahto identity admit-workload <peer id> --name edge --role bootstrap --role relay --role member` admits the node with all three, and `ListWorkloads` names every role it holds.

The log refuses an admit of a peer that is live, so the roles of a node that is admitted change with `replace`: `ahto identity admit-workload <peer id> --role relay --role member --replace` (or `replace: true` in the call) writes the revoke of the node's admission and then an admit with the new roles, under the same name (a name in the call renames it) and expiry, as one call that only an admin makes. The two entries are separate commits: if the second fails, the answer says the node is revoked and not admitted now, and the same call without `replace` admits it again. The node's role grants are written again after the admit (if one fails, the error names the grants not restored; give them with `GrantRole`). Other peers see a brief revoke, so live connections to that node may drop.

## Sign in with Google or GitHub

An admin turns a provider on by writing the network's sign-in rules; the node also needs that
provider's client secret (`identity.sso.google.client_secret_file`, `identity.sso.github.client_secret_file`).
Both are needed: a provider with rules but no secret, or a secret but no rules, answers `provider_not_enabled`.
GitHub is the exception: it needs no secret (see [GitHub by a code](#github-by-a-code)).

| Call | What it does |
|---|---|
| `GET /v1/identity/signin-rules` | the rules in force (empty when none were set) and, per provider, whether this node holds its secret |
| `POST /v1/identity/signin-rules` | replace the whole rule set (no merge). Admins only. One signed log entry; refused when a rule grants `network.admin` or another gated grant, names an unknown grant or provider, has no client id, or sets `check_every` under 5 minutes. With a holder set it needs the holders' approval (`needs_approval`) |
| `GET /v1/identity/signin-requests` | newcomers waiting for an admin (rules with `admit_by_hand`), oldest first, paged. Admins only |
| `POST /v1/identity/signin-requests/decide` | `{id, approve}`: an approval lets the newcomer's sign-in go on to bind their device key; a denial refuses it. A request waits 24 hours and is kept in memory, so a restart drops it |

`GetInfo` lists `identity.sign_in.google` and `identity.sign_in.github` in its capabilities while that
provider can sign people in (secret mounted and rules enabling it); it follows the rules without a restart.
Not proven live here: a real Google or GitHub sign-in against a network whose rules were written by these calls.

### GitHub by a code

GitHub signs a person in with its device flow (RFC 8628, GitHub's "Authorizing OAuth apps" docs): no client
secret and no return address, so it works on a fresh Mac with nothing set up. It is used when the node has a
GitHub client id and no GitHub client secret, or when `identity.sso.github.device` is `true`.

1. `StartProviderSignIn` for GitHub answers a `device` block instead of a browser address:
   `user_code`, `verification_uri`, `expires_in` (seconds) and `interval` (seconds). `authorization_url` and
   `begin_url` stay empty. The person types `user_code` at `verification_uri` (github.com/login/device).
2. The gateway polls GitHub in the background, no faster than `interval`, and 5 seconds slower for good after
   each `slow_down`. It stops when the person cancels or the sign-in expires (10 minutes at most).
3. `WatchSignIn` moves to `STATE_BIND_DEVICE` when the code is accepted and the account passes the rules.
   A person who refuses at GitHub ends it with `STATE_REFUSED` and `code_refused`; a code that runs out with
   `state_expired`. The account is the numeric id, and only a verified primary email counts (RFC 0059, 4.6).
4. GitHub's device code and the access token stay inside the gateway: they are not in any answer, log line or
   error. The token is kept sealed for the hourly check, as in the code flow.

A GitHub app needs "Enable Device Flow" ticked in its settings.

### The apps ahto ships

A release carries ahto's own Google and GitHub apps, so a person signs in without registering anything. The
public client ids are compiled in; `identity.sso.google.client_id` and `identity.sso.github.client_id` (or
`AHTO_IDENTITY_SSO_GOOGLE_CLIENT_ID`, `AHTO_IDENTITY_SSO_GITHUB_CLIENT_ID`) replace them, and a client id in
the network's rules wins over both. Google's desktop-app secret is added to the release at build time and is
never in the repository; `identity.sso.google.client_secret_file` replaces it. `ahto version` shows
`sso   google secret: built in`, `file` or `none` and never the secret. A build from source has no built-in app
or secret: set the client ids and the secret file, or GitHub's id alone.

What the project owner registers, once: a Google OAuth client of type "Desktop app" (its id goes in the
build, its secret in the release secret `AHTO_GOOGLE_CLIENT_SECRET`, see development.md), and a GitHub OAuth
app with Device Flow enabled (its id goes in the build). Nobody copies these secrets anywhere else.

### A network founded on this node

On a node that founded its network (it holds the CA key, or the founding log names its key as the guardian) and
holds a provider's client secret, the first start writes the network's first sign-in rules for you, once, as the
same signed entry `POST /v1/identity/signin-rules` writes. They turn on every provider whose public client id
`identity.sso.google.client_id` or `identity.sso.github.client_id` sets, and they set `admit_by_hand` and
`founder_signs_in_first`:

- the **first** provider sign-in started from this machine's browser binds the founder, the person of the node's own
  admin key, with the roles that person already holds (never more), and a device key as for anyone else;
- **every sign-in after it** goes to `GET /v1/identity/signin-requests` for an admin to approve, whatever the
  account's domain or organisation (these rules name none);
- the waiting list holds at most 64 requests (the next newcomer is refused `join_requests_full`) and one request per
  account: a second sign-in of the same account replaces the first, whose watch ends `superseded`;
- **who may claim:** only the node's own console: a caller on this machine's socket that also sends, in the
  `Ahto-Write` header, the token `ahto write-token` prints (the gateway's `protocol.write_token` or `AHTO_WRITE_TOKEN`
  when one is set, otherwise the token kept under the data dir). The gateway reads it once at start; it gates no write,
  so a gateway with sign-in on and no `allow_remote` still needs no header for its writes. While no account is linked
  yet, a caller on the socket without the token is refused first with `write_token_required` and nothing is stored;
  after the first link, off the socket, and for the phone, a sign-in is ordinary and waits like any newcomer. If the
  token cannot be kept under the data dir the founder claim is refused the same way: set `protocol.write_token` or
  `AHTO_WRITE_TOKEN`. Forward the gateway's HTTP port only on 127.0.0.1: a gateway without `allow_remote` treats every
  caller that arrives from loopback as on this machine, and a forwarder looks the same. On a host with several users,
  any local user who can read the token can claim the founder until the first sign-in is made, so sign in at once after
  founding;
- the claim is open only while no account is linked to anyone. A sign-in started off this machine, or for the phone, never
  claims it. Rules an admin writes later replace these, and the node never writes them again.

Until a node has an identity service (before a network is founded on it, or before the gateway restarts after it),
an identity call answers `400` (`failed_precondition`) with the reason `identity_off` (no network founded here) or `restart_required` (a
network with `authority.member` is saved; restart the gateway) instead of "no route".

### Cancel a sign-in

`POST /v1/identity/provider/signins/{sign_in_id}/cancel` with `{completion_key}` (the key `StartProviderSignIn` gave
the app that started it) ends a sign-in the person walked away from: its state, begin address, binding token and
waiting request are spent, and a watch on it ends with the reason `cancelled`. Cancelling again is fine; any other
caller, or a wrong key, is refused with `PERMISSION_DENIED`, an unknown id with `NOT_FOUND`.

### The begin address

`begin_url` is made from the address the caller reached the gateway on: its port when the host is `127.0.0.1`,
`localhost` or `[::1]` (so a published port such as `127.0.0.1:8088` works from the host), always as
`http://127.0.0.1:<port>/signin/begin/...`, and the provider's return address uses the same port. `X-Forwarded-Host` counts only
with `protocol.allow_remote` and a peer on this machine or in `protocol.trusted_proxies`. Any other host gives the
gateway's own port. The begin and callback routes answer only a browser whose socket reaches the gateway
from this machine. A gateway in a container sees the bridge as its peer, so it answers them only when
`protocol.sign_in_peers` (env `AHTO_PROTOCOL_SIGN_IN_PEERS`, off by default, needs `protocol.allow_remote`) lists that
bridge gateway address (one address, such as `172.17.0.1`; a range is refused at start (`protocol.sign_in_peers` names the entry), because it would admit every container on the bridge) and the request has a loopback Host and Origin and no forwarding header. Publish the port on
`127.0.0.1` only. The setting opens these two routes and nothing else: such a caller is not loopback, never claims
the founder, and a sign-in still needs the begin nonce, the cookie, the state and the PKCE verifier. Without it, use
the app's own listener and `CompleteSignIn` (the `callback_port` form).

## Share a link

An invite is shared as `https://<origin>/invite#<token>`. The token is in the fragment, so a browser never
sends it and no server log holds it; the older `/#invite=<token>` still works and moves to this form in the
browser. The page says who invited the person, what they get (read only, the tester rate, how long the access
lasts, when the link ends), how to install `ahto`, the one join command with a Copy button, and a passkey
join. A used, expired or withdrawn link says so (a used one names the kind of device, never an address).

A read-only invite (the role member) is a link that works once for 72 hours and gives 90 days of access from
the join when the request names neither `ttl` nor `access_ttl`; other invites keep 7 days and no end. The
maximums are 30 days to use it and a year of access.

`CreateInvite` also takes `display_name` (the sender, shown on the page), `invitee_name` and `invitee_email`
(shown to admins in the list only) and `require_code`. With `require_code` the answer holds a 6-digit `code`,
once, to send by another channel; the node keeps only a salted hash, a join must give it, and five wrong tries
burn the invite. The invite's log entry carries only a needs-a-code flag, so a node that did not make the invite (or lost its record) refuses it with "use the gateway that made this invite". The answer also holds the `link`. `ListInvites` shows each invite's `phase` (sent, used,
expired, revoked, burned, resting while its maker is suspended), when and from what it was used, and whether the person is still in force. `Revoke` of
a person closes their sessions and open connections and answers `closed_sessions` and `closed_connections`, and lists what is still admitted (`staying_workloads`, phones
first, each with who admitted it) so that you can revoke that person's phone too. Revoking a person's last key only signs them out: with a linked
Google or GitHub account they sign in again, so revoke the person to end their access. An
unused invite is revoked by `invite_id`. The node writes `invite.used`, `invite.refused`, `invite.code_wrong`
and `invite.burned` to its audit journal for the sender's client to show (ADR 0092). What the node keeps about an invite beside the log (the sender, the invitee's name and email, the device) is dropped seven days after the invite ends and when the person who used it is removed. Peeks and joins are limited per client address on every node.

## Give a tester a key

A tester is a person who may read what a visitor may and nothing else, with ten times the visitor's rate
limits on a gateway that sets them (PRD 0017, ADR 0090). It is the `member` role (the grant `read`) alone, with
an access that ends. Nothing else is new: the same invite, the same `POST /v1/identity/invites/accept` and the
same revoke as in [Bring someone in](#bring-someone-in). `scripts/tester-live.sh` runs this whole path against a
scratch public gateway; the commands below are its own.

**The gateway sets the tier.** Without it a read-only member is limited like any client. On the demo:

```yaml
protocol:
  limits:
    tester: {requests: {per_second: 200, burst: 2000}, calls: {per_second: 200, burst: 2000}}
```

A field left out is ten times the client's (20 per second, burst 200). The limit on all clients together
(`protocol.limits.global`) still caps the calls, and a tester's counted per person: all their keys share one
bucket, and never the address. A query's time (`lake.limits.query_time`, 10 seconds) and the queries at once
(`lake.limits.query_running`, 4) are shared with every visitor and are not raised.

**Admin: make the invite.** Identity on. `ttl` is how long the invite can be used (up to 30 days; the default
is 7) and `access_ttl` how long the roles last after the person joins (up to a year; unset is for ever):

```sh
curl -sS -X POST "$ORIGIN/v1/identity/invites" -H "ahto-session: $ADMIN_SESSION" \
  -H 'content-type: application/json' \
  -d '{"role":"ROLE_MEMBER","ttl":"2592000s","access_ttl":"2592000s"}'
```

The answer holds the `token`, shown once, and the invite's `expires_at`. The invite works once. Send the token.

**Tester: join with a device key and sign in.** Only the released `ahto` binary is needed, not Go or the repo.
Use only the `https` URL the admin sent: the command refuses plain `http` to another machine (the invite and the
secret would cross the network in clear); `--insecure-http` lifts that for a lab only. Two lines are the whole
setup:

```sh
ahto identity join --url "$ORIGIN" --invite "$TOKEN"
claude mcp add ahto -- ahto mcp-proxy --url "$ORIGIN/mcp"
```

`join` makes `~/.config/ahto` (mode 0700; it refuses a symlink or a folder others can write) and, for this
gateway, the key `<host>.key` (0600, never printed) with the gateway's peer id in `<host>.key.peer` (0600), and
redeems the invite over REST with proof that the key is yours. It signs in and keeps the session secret in
`<host>.session` (0600, written atomically); the secret is printed only with `--print`. When the invite came with a
6-digit code, `join` asks for it on the terminal without echo and retries; `--code -` reads it from stdin for a
script, and `--code <digits>` works but is visible in shell history and `ps`. The code is never printed or logged. An existing key is
refused, and `--force` deletes it and its `.peer` and makes new ones. `ahto mcp-proxy --url` reads the kept session
and, when the gateway ends it, signs in again with the key. `ahto mcp-headers --url "$ORIGIN"` prints it as the
`ahto-session` header JSON (the same check and sign-in again), and `ahto identity session --url "$ORIGIN"` prints
the bare secret for a header; none of them needs `cat` or a secret in shell history. Sign in again by hand with
`ahto identity login --url "$ORIGIN"`. The host in the key's name is lowercased and a default port is left out, so
`https://Demo.Example` and `https://demo.example:443` find one key. `join --force` removes the kept session with
the key and its `.peer`.

Two limits. The kept session is sent to the gateway before any check of its peer id: over `https` the certificate
covers that, but over plain `http` to a loopback gateway a local process listening on that port could receive it
(a pin proves nothing there, as a peer id is public). On Windows, and anywhere the owner of a file cannot be read,
the default folder and the kept session are refused with "no owner check on this platform yet; pass --key and
--print"; the explicit form below keeps working.

The advanced form names the key itself, which is not kept beside a session: `ahto identity join --url "$ORIGIN"
--invite "$TOKEN" --key ~/.config/ahto/tester.key` prints the secret on stdout (everything else goes to stderr),
and `ahto identity login --url "$ORIGIN" --key ~/.config/ahto/tester.key` does the same later (`umask 077` first
if you redirect it into a file). The gateway's peer id is trusted on first use and remembered in `<key>.peer`:
`login` then signs in only at that gateway and refuses another unless `--peer <id>` or `--force` says otherwise
(`--peer <id>` at join pins it up front, before the invite is spent). A browser passkey is another way to sign in,
but it gives a cookie, not a header secret: for the `ahto-session` header use the key.

Never paste the secret into a chat or a shared config. The REST example below reads it with
`SESSION=$(ahto identity session --url "$ORIGIN")`.

A browser can instead open `$ORIGIN/#invite=<token>` and register a passkey. A session lasts as the network's
policy says; `ahto identity login` signs in again with the key file.

**REST.** The secret in a header on every call:

```sh
curl -sS "$ORIGIN/v1/source/repositories" -H "ahto-session: $SESSION"
```

**MCP.** The same header on the `/mcp` connection. Claude Code:

```sh
claude mcp add --transport http ahto "$ORIGIN/mcp" --header "ahto-session: $SESSION"
```

A client that cannot take a header runs `ahto mcp-proxy --url "$ORIGIN/mcp"` (the line above), which uses the
session kept by `join`; `--headers-helper` is for a command of your own that prints the headers
([the MCP guide](mcp.md#when-the-gateway-has-sign-in-on)).

**Command line.** `ahto mcp-headers` and `ahto setup` sign in as the owner of a gateway on the same machine; for
a gateway on another machine use `ahto mcp-headers --url`, `ahto mcp-proxy --url` or REST and MCP above.

**What a tester can do.** Read what the node shares (its share list and `never_share` hold for them as for any
member; on the demo, the public repositories) and see their own person and sessions, no one else's. They cannot
write, add a repository, start an agent, make an invite or grant a role: those calls answer `needs ...; you hold
read`. A tester may add a key of their own (`AddCredential`); a second key joins the same person, so it gets no
second bucket and no new end date.

**When it ends.** The role is a grant with an expiry, counted from the join. After `access_ttl` the person
still exists and their keys still sign in, but they hold nothing: every call is refused with `needs read; you
hold nothing`, and the rate limit is the visitor's. A revoke does it at once: `POST /v1/identity/revoke` with the
person (or the credential id) signs out its sessions and stops the key; an invite not yet used is revoked the
same way. A suspended or revoked person is refused with 401, and a request that still sends their old session
header is limited as a visitor, by address. A WebSocket asks again for each call, so an open socket loses the tester
rate when the tester ends.


## Temporary tester link (demo)

**Temporary.** Until the signed-in area (the ahto.dev account) ships, testers can open `https://<demo domain>/tester`,
pass a password and use the demo at the tester rate (`protocol.limits.tester`, ten times a visitor's by default), with
no key and no invite. The signed-in area replaces this link and it is then removed (`ahto_tester_link: false`).
It is off unless the host sets `ahto_tester_link: true` (`deploy/ansible/README.md`, "Temporary tester link").

How it works, and why it cannot be forged:

1. Caddy asks `/tester` for basic auth (user `tester`, a random password made on the host, kept only as a bcrypt hash in
   a file that Caddy imports). On success it sets the cookie `ahto_tester` (`Secure; HttpOnly; SameSite=Strict`, 7 days) whose value is a
   random shared secret in a root-owned file, and redirects to `/`.
2. Caddy removes `X-Ahto-Tester` from every client's request. For the `/api` proxy it sets that header from the cookie's value.
   An MCP client has no cookie, so `/api/mcp` also takes the same user and password as basic auth: Caddy checks them, sets the
   header itself and removes the password before ahto sees the request. A wrong password gets 401, no password is a visitor, and
   a `Bearer` login passes through unchanged.
3. The gateway (`protocol.limits.tester_proxy`) accepts the header only from a loopback peer and only when it equals the same
   secret (constant-time compare). Then the request is limited at the tester rates, per client address. A request with a wrong or
   no secret, or from another peer, is limited as a visitor. The secret is never logged and the header is dropped after the check.

The tester rate is the only thing the link gives: it is not a sign-in, grants no role and reads only what a visitor reads.
Anyone holding the password (or the cookie) has it, so share it like a password and rotate it (delete
`/etc/ahto/tester-link.secret` on the host and run the step again) when a tester should lose access.

## Grants

A role is a set of grants (RFC 0047). The log keeps them as bits of the grant entry, so old
logs read the same and `admin` and `member` keep their meaning:

| Grant | What it lets a credential call |
|---|---|
| `network.admin` | everything; the role `admin` |
| `read` | every read, and its own sessions and credentials; the role `member` |
| `network.read` | the four P2P listing calls: `ListNetworks`, `GetSelf`, `ListPeers`, `ListMembers` (see below) |
| `phone.link` | the `PhoneLinkService` calls, such as `PublishItems`, `WatchLink` and `ListPhones`, and the two picture calls `Make` and `Check` (see below; the full list is in [grants.md](grants.md)) |
| `tasks.write` | the task writes: add, update, move, set state, link and unlink, comment |
| `source.write` | adding and syncing repositories, sync schedules, adding a function, the advisory and version syncs (see below) |
| `runs.dispatch` | starting agent runs and calling a wasm function; reading the runs it started (see below) |

`network.read` is a read grant of its own, not part of `read`: `GetSelf` and `ListPeers` show peer and listen addresses, which say where a node is. It meets only those four calls (or `network.admin`); every P2P call that changes anything, `WatchPeers`, and `GetMemberAt` stay admin only. `--agent-role network` gives `read` and `network.read`. A node older than this one reads the bit as no grant and not admin, so the credential holds only `read` there.

`phone.link` is for the terminal app on the owner's own machine: it meets the `PhoneLinkService` calls and `PictureService.Make` and `Check`, which work only on the text they are given and keep nothing, and nothing in `P2PService`, so it cannot invite, admit or revoke anyone. With it the app still draws a picture while its owner is signed out. An agent credential may hold it (only `network.admin` is refused to one). `--agent-role phone` gives `read` and `phone.link`; the terminal app asks for it at sign-in with `--grants phone` (or the list `read,phone.link`). Allowed writes of it are journaled like the other write grants. Pairing a phone (`CreateInvite`, `AdmitMember`) stays `network.admin`.

A write grant does not include `read`: give both for an agent that reads and moves tasks.
Removing a task tree (`RemoveTask`) and importing an export (`Import`) stay admin only.
Removing a repository or a function stays admin only.

`runs.dispatch` starts an agent run (`AgentService`: `Run`, `Ask`, and the list of agents) and calls a wasm function; a
built-in function needs `read` only. A holder who is not an admin reads the runs it started and no others
(`ListRuns`, `GetRun`, `ListRunEvents`); a run another person started is `NOT_FOUND` to it. `Dispatch`, the call a
peer makes with the node's key, stays admin only. No `--agent-role` preset gives `runs.dispatch` yet (RFC 0047, D4); name it in a
list (`--agent-role read,runs.dispatch`) or grant it to a person. It is network-wide: a glob is refused. A run spends the
owner's subscription or key, so give it with care.

`source.write` reaches further than it looks: `AddRepository` takes any git URL or a folder on the
server, and adding a function takes a fetch URL. A holder can make the node fetch from an address
it chooses and replace a function other callers run, so give it to an agent whose owner accepts
that. Two guards stay in force under the grant: a folder on the server is refused while the gateway
accepts remote clients (`protocol.allow_remote`), and a function's fetch follows no redirect to
another host. A grant on a repository glob holds for the calls that name a repository (sync, schedule),
not for adding one.

`tasks.write` can be given on a repository: with `resource` set to a glob of repository
identity keys, it covers the tasks of the matching repositories only. A write counts when every
task it touches (the task named, the one it moves to, its parent, the repository it sets) belongs
to a repository the glob matches; the task's repository is read from the task, not from the
request. A task with no repository, or one that is unknown, needs the network-wide grant.

A grant can end: `ttl` on `/roles/grant` (up to 365 days, never for `network.admin`) gives it an
`expires_at`, and the grant stops counting then, on every node, with no revoke. The first such
grant writes `KindMinReader 7` to the log, so a node older than that authorizes nothing until it
is upgraded (never more than the grant gave).

Give an agent's person task writes with `POST /v1/identity/roles/grant` and
`{"principal_id": "...", "grants": ["read", "tasks.write"]}`, or invite it with the same
`grants` on `POST /v1/identity/invites`. `role` and `grants` together give both. Take a grant
back with `/roles/revoke`: by an entry's id (a grant's, or the join that admitted the person with an
invite's roles, which `ListPersons` shows as a grant), or by `{"principal_id": "...", "grants":
["tasks.write"]}`, which takes the grant from every entry that gives it and grants again what else
that entry gave. The first ungrant of a join writes `KindMinReader 6` to the log: a node older than
that then authorizes nothing, until it is upgraded (never more than the grant gave).

Every rpc declares the grant it needs, and [grants.md](grants.md) lists them all (generated from the protos).

A refusal names what the call needed and what you hold, for example
`needs tasks.write; you hold read`. Over MCP, a signed-in agent's tool list leaves out the task
writes it may not call, and each such tool names its need in `_meta` (`"ahto/needs":
"tasks.write"`); a call by name is still refused. Every allowed task write is noted in the
node's audit journal as `call.write`, with the person, the credential and the rpc, never the
arguments.

## Audit

Every entry of the log is an audit event: who, what, when. Admins read them with
`GET /v1/identity/audit`, or stream them with `/v1/identity/audit/export`. To have a log shipper
pick them up, set a folder; the node writes one file per UTC day there, one JSON object a line,
and removes files older than `retention` (default one year, at least 24 hours):

```yaml
      audit:
        dir: audit            # in p2p.dir unless absolute
        retention: 8760h
```

## Recovery

If the authority group is lost, the network is recovered by guardians: keys held by people you
trust, of which a threshold must sign. Nothing here changes the network until enough of them sign.

```sh
ahto p2p guardian list                       # guardians, threshold, last rehearsal, open requests
ahto p2p guardian set <key[=label]>...       # ask for a new guardian set; each new key signs it too
ahto p2p guardian rehearse                   # practice a recovery with a throwaway key; changes nothing
ahto p2p guardian sign <request id>          # sign an open request with this node's key
ahto p2p guardian cancel <request id>        # cancel an open request
```

`ahto p2p guardian list -o json` includes `payload` for each open request: the request bytes in
base64. These are the bytes `ahto p2p guardian sign` signs, so a guardian on another device can check them.

A key is 64 hex digits of an Ed25519 key or a peer ID. A request stays open for 7 days. A
guardian who cannot reach a gateway can give `sign --payload <hex> --print` and send the
signature on.

A new set must be one recovery can use: with n keys and k signers, k is below n and 2k - n is
above 1, so 3 of 4 is the smallest set. `guardian set` refuses a weaker one, and a guardian's
`guardian sign` refuses to sign it, so a weak change cannot complete while the guardians
agree. The log itself still takes any set with k above half of n, so every version replays
the same entries and a log written before the rule loads as before. When a node loads or
applies a log whose guardian set cannot recover, it warns in its log with k of n and says to
rotate the set with `ahto p2p guardian set`. The first set (set when the network is made) is
not held to the rule.

Rehearse the recovery once after you set the guardians, and again when they change.

## Replace the CA key

If the CA key may have leaked, the guardians replace it. The new key is made on a machine of
its own; the old key is never needed, and a CA key held offline stays offline.

```
ahto p2p ca rekey --new-key new-ca.key              # open the request (the file is made if absent)
ahto p2p guardian sign <request id>                 # each guardian signs, k of n as for any change
ahto p2p ca rekey --new-key new-ca.key --prove      # the new key proves it holds the key; the CA changes
ahto p2p ca rekey --new-key new-ca.key --redelegate # the new CA delegates this node's admin key again
ahto p2p ca rekey                                   # the CA in force, the open request, the ended admin keys
```

If no admin can act, the guardians do it with no admin session. Each uses its own key file:

```
ahto p2p ca rekey --guardian-key guardian.key --new-key new-ca.key   # one guardian opens it
ahto p2p ca rekey --guardian-key guardian.key                        # each guardian signs
ahto p2p ca rekey --new-key new-ca.key --prove                       # the new key proves itself
```

The gateway checks the guardians' own signatures, not a sign-in, so a leaked CA key or an admin
cannot stop it, and an admin cannot cancel a rekey a guardian opened. The log must already
hold minimum reader 4, which an admin's first open writes, so open once as an admin at upgrade
time. A request lasts until its expiry; each guardian may open one per rotation, so if one runs
out unsigned another guardian opens the next. The log takes no entry dated more than five
minutes past the gateway's clock, so the CA key cannot date an entry ahead to run a request out.

The signing of the proof and of each delegation happens in the command, from the key file,
with no gateway holding the key. The rekey ends every admin key the old CA delegated, and every
sign-in made before it: sign in again after `--prove`. Add more admin keys with
`--redelegate --admin <key>`. The first rekey raises the log's minimum reader to 4, so nodes
older than that stop following the log until they are updated.

`mise run rekey:live` runs the whole rekey across three real nodes on loopback (a guardian set,
a follower killed during the rekey, the old sessions and admin keys refused on every node, a
write after `--redelegate`, an entry dated too far ahead refused). It is opt-in; it stops every
process it starts and removes its temp dir.

Members the leaked CA admitted before the rekey stay in the log. Revoke each one you do not
trust with the usual revoke.

## Not built yet

- Sign-in on a network that is not a members network.
- Passwords: not planned. Sign-in with Google or GitHub is built, see [Sign in with Google or GitHub](#sign-in-with-google-or-github); the built-in ahto apps for a fresh Mac and GitHub's device code flow are not built yet (RFC 0059, 2026-12-21).
