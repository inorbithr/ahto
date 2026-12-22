---
kind: adr
number: 90
title: A read-only person is a tester, counted per person at ten times the visitor limits, on a gateway that sets it
status: accepted
date: 2026-12-17
public: true
summary: "protocol.limits.tester (off unless set; unset fields are ten times requests and calls) applies to a signed-in person whose network-wide roles are read and at most network.read, chosen by Options.Tester and counted per person; an invite can end the roles after the join (access_ttl, a timed grant); query time and places are not raised."
---

## Context

An outside tester needs a personal credential for the public demo with higher limits than a visitor, which
an admin can revoke (PRD 0017). Limits were per address (RFC 0032), so a tester behind a shared address
shared a visitor's budget. A role for it already exists: `member` is the grant `read`.

## Decision

1. No new role and no new token. A tester is a signed-in person whose live credential holds `read`, at most
   `network.read`, network-wide (`identity.readOnly`). Admin, any write grant and a scoped grant are not.
2. The tier is opt-in per gateway: `protocol.limits.tester` unset means off, and a read-only member is
   limited as a client is. A gateway that sets any of its fields (the demo) turns it on; a field left out is
   ten times the client's, and it is off when the client's is off.
3. `protocol.Options.Tester(caller)` names the person, `""` for anyone else. The guard asks it once per HTTP
   request, only for a limited client that sent a session, and keeps the answer in the visit, so the request
   limit, the call limit and a WebSocket's calls use it. A WebSocket that began as a tester's asks again
   for each call, so a revoked or ended tester loses the rate on an open socket. A visitor with no session
   pays one nil check. The bucket is the person's: all their keys share it, and it is never the address.
   `protocol.limits.global` still caps all calls together.
4. The roles can end. `CreateInvite.access_ttl` (up to a year, not for network.admin) puts the seconds in the
   high 32 bits of the invite entry's arg, behind minimum reader 7; the join then gives the roles as a
   grant that expires that long after the join (the timed grant of RFC 0047, `roleGrant.exp`), so the log
   gains no person expiry. After it the person and their keys stay, hold nothing, are refused every call
   (PermissionDenied, "you hold nothing"), and are limited as a visitor. A revoke ends the session at once
   (Unauthenticated). A second key of the person, however it is added, shares the same grant and end.
5. The default invite life stays 7 days; a tester invite names `ttl` 30 days and `access_ttl` 30 days.
6. `lake.limits.query_time` and `query_running` are not raised: they are one shared bound on the host's
   memory, not a per-person rate.

## Alternatives

- A new `tester` grant bit: needs a proto need value, a reader fence and a table row for no new right.
- Counting by address with a higher rate: a tester behind a shared address still shares it, and a visitor
  behind the tester's address would get the higher rate.
- Counting per credential: a person's second key would be a second bucket; refusing `AddCredential` to
  testers would break the member's own key management.
- Raising the query places per person: the places are one channel for the host; a per-person share is a
  design of its own (follow-up).

## Consequences

On a gateway that sets the tier, every read-only member is counted as a tester. A reader older than 7
refuses an invite with `access_ttl`; the log is fenced first, as a grant with an expiry already does. MQTT
calls keep the client rate. A tester reads only what the node shares: a remote member names a shared
repository, it does not list all of them.

## Note, 2026-12-21: a temporary tester link

A second, temporary way to the tester rate, for testers without a key: `protocol.limits.tester_proxy` lets Caddy vouch, with a
shared secret from a loopback peer, for a visitor who passed a password at `/tester`; counted per client address, off by default.
It is removed when the signed-in area ships. See RFC 0032 (update 2026-12-21).

Diagram: art-4bcbc7a3d18c1b369c57

## Note, 2026-12-21: the tester link tag sets the proxy on an existing host

`--tags ahto_tester_link` first only wrote the Caddy side: the tag did not reach the template task, so ahto did not trust the header. It now
adds or removes its own marked block of `protocol.limits.tester_proxy` in the existing `ahto.yaml` (`tasks/tester_link_config.yml`), under the one
`limits:` mapping (a duplicate key stops ahto), and checks that the file parses with one `protocol.limits`. The identity and p2p blocks are not touched.
Tested by `deploy/ansible/tests/tester-link-config.yml`.

Diagram: art-4bcbc7a3d18c1b369c57

## Note, 2026-12-22: the tester login also works for an MCP client

**Asked.** Testers want the tester rate from an MCP client. The link only gave it to a browser, because it lives in a cookie.

**Found.** `/tester` sets a cookie and redirects, which an MCP client does not follow or keep. MCP clients can send a fixed
`Authorization` header. ahto itself knows no basic auth, so a password passed on to it would be refused or logged by mistake.

**Decided.** Caddy takes the same user and password as basic auth on `/api/mcp` only. A right login gets the tester header from
the secret file, and the password is removed before the request reaches ahto. A wrong one gets 401. No login stays a visitor and
a `Bearer` login passes through as before, because the match is on `Authorization: Basic` alone. The user and the hash live in
one file, `/etc/caddy/tester-link.users` (root:caddy 0640), imported by both logins, so another site block on the host can use
the same login. The rate is still counted per client address, and a client's own `X-Ahto-Tester` is still replaced.

**Built.** `templates/Caddyfile.j2` (one shared snippet for the proxy headers), `tasks/tester_link.yml`. Tested by
`deploy/ansible/tests/render-caddy.yml` (a real Caddy in a container: right, wrong and no login) and
`TestTesterLinkBehindCaddy` in `src/protocol/limit_test.go` (real Caddy in front of the real limiter).

Diagram: art-4cb844998e8b1c859464 (artifacts/diagrams/install-page-for-invited-testers-ahto-dev-download.json)

## Note, 2026-12-18: the tester path with the ahto binary alone (issue 1820)

The first tester path (PR 1818) redeemed an invite with `go run ./scripts/rekey-live join`, which needs Go and
the repo. The join and the sign-in are now `ahto identity join --url --invite --key` and `ahto identity login
--url --key` (cli/identity_join.go), built on `identity.JoinHTTP`, `AudienceHTTP`, `SignPossession` and
`SignInHTTP` (src/identity/client.go); the `join` mode of `rekey-live` is gone, so there is one implementation.
Hardening after the red team (same day): plain http to another machine is refused (`--insecure-http` for a lab;
`identity.GatewayBase`); calls never follow a redirect, so an invite token or session header is not resent to
another host (`noRedirect`); `--peer` is checked against the challenge before the key signs and the invite is
spent; the audience is kept in `<key>.peer` (0600, written like the key, refused if others can write it) so
`login` signs in only at the gateway the key joined unless `--peer` or `--force`.
The secret goes to stdout alone, the key file is written 0600 and is never overwritten without `--force`, and the
gateway's peer id is trusted on first use unless `--peer` pins it. `scripts/tester-live.sh` drives the path with
the CLI. Not done: a session kept in a file for `ahto mcp-headers --url` and `ahto mcp-proxy` (a follow-up); the
header secret is what a tester passes today. A browser passkey still gives a cookie, not a header secret.

## Note, 2026-12-18: defaults, so a tester runs one join line (issue 1826)

The tester's steps were `umask 077; mkdir -p ~/.config/ahto`, a join with `--key` and the secret redirected into
a file, then `cat` of that file into an MCP header. Now `ahto identity join --url --invite` alone makes the folder
(0700; a symlink, a foreign owner or a folder group or others can write is refused: `identity.EnsurePrivateDir`),
uses `<config>/ahto/<host>.key` (`identity.DefaultKeyFile`, the port after an underscore) and keeps the session in
`<host>.session` beside it (`identity.SaveSession`, atomic, 0600, read back by `LoadSession`, which refuses a loose
file); the secret is printed only with `--print`. `login` takes the same defaults. An explicit `--key` behaves as
before: the secret goes to stdout and no session is kept. `ahto identity session --url` prints the kept secret.
`ahto mcp-proxy --url` and `ahto mcp-headers --url` use the kept session when a key for that host exists: a
session the gateway answers 401, 403 or 404 for is replaced by signing in again with the key at the peer pinned in
`<key>.peer` (`remoteHeaders`, one sign-in path shared with join and login); a gateway that does not answer keeps
the session. The config folder is one helper, `identity.ConfigHome`, which the settings file now uses too. Plain
http to another machine and redirects stay refused (the proxy sets no redirect following in this mode).
`ahto identity join --code <6 digits>` sends the invite's optional second factor in the accept body as `code`
(omitted when empty; added to the JSON in `identity.JoinHTTP` until the proto field lands with the invite-sharing
work), and keeps it out of output and errors. When the gateway refuses an accept for want of it (400, "code"), `join` asks on
the terminal without echo and retries; `--code -` reads stdin; a digits value is visible in history and `ps`.

Follow-ups of the same day. The key's name lowercases the host and drops the scheme's own port, and `join
--force` removes the kept session with the key and `.peer`. `remoteHeaders` sends the kept session before any
pin check: over https the certificate covers it; over plain http to a loopback gateway a local process on that
port could receive it, and checking the peer first would not help (a peer id is public, so any process can
repeat it), so it is written down rather than checked. Where the owner of a file cannot be read (not unix,
`ownerCheckKnown`), `EnsurePrivateDir` and `LoadSession` refuse with "no owner check on this platform yet; pass
--key and --print", like the same rule elsewhere; an explicit `--key` keeps working.
