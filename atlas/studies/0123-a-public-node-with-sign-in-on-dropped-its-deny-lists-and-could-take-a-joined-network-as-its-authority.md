# Study 0123: a public node with sign-in on dropped its deny lists and could take a joined network as its authority

Date: 2026-12-17. Refs: RFC 0059 section 14, issue #1811, ADR 0071.

## What broke

Found while preparing sign-in for the public demo, by reading the code at origin/main (2026-12-17):

- `cli/settings.go` (gateway): the P2P, phone-link and picture denies were added only when `m == nil` (sign-in off). With sign-in on, a public node listed peer IDs, addresses and members to any role holding a read.
- `cli/settings.go` (Validate): nothing refused `authority.member` on a network the node had only joined. Sign-in then follows that network's log, so its admins admin the node.
- `src/protocol/principal.go` (`setSession`): the cookie was Secure only when the hop to the node was TLS (`c.TLS`), so behind a TLS-ending proxy it was not Secure.
- `src/identity/service.go`: the key sign-in start, finish and the invite redemption had no bucket of their own.

## Why

Each rule was written for a node with sign-in off or on loopback; turning sign-in on at a public node was not a case anyone had run.

## Fix

`publicAuthority` in `Validate`, `denyP2P`, `Caller.remotePublic`, `Service.throttled`; tests per property (cli/publicidentity_test.go, src/identity/publicsafety_test.go, src/protocol/publicsession_test.go).

## Unproven

A real browser sign-in behind the demo's proxy; "joined" is read as "lists bootstrap peers" because relay is a node-wide setting.

## Note 2026-12-17: the proxy could be bypassed to forge the client address

`clientOf` (`src/protocol/limit.go`) takes `CF-Connecting-IP`, then `X-Real-IP`, from a loopback socket peer before the last `X-Forwarded-For` hop. The demo's Caddyfile passed the request's headers through, so a request that reached Caddy directly (around Cloudflare) could set either header and get a new rate-limit bucket per request: the visitor limits, the per-client sign-in throttle and the tester tier were then open to anyone who could reach the origin.

Fix: the Caddyfile trusts only Cloudflare's published ranges (`ahto_cloudflare_ranges`, read 2026-12-17 from cloudflare.com/ips-v4 and ips-v6) with `trusted_proxies_strict` and `client_ip_headers CF-Connecting-IP X-Forwarded-For`, and overwrites `CF-Connecting-IP`, `X-Real-IP` and `X-Forwarded-For` with `{client_ip}` in the reverse proxy. `deploy/ansible/tests/render-caddy.yml` asserts the render; `scripts/demo-header-check.sh` checks it from outside.

Proof (scratch ahto behind Caddy 2.11.8 on a build host, own data dir, loopback ports, request bucket 10 at once then 1 a second): the rendered Caddyfile, 40 probes without forged headers got 10 answers before the first 429, and 40 probes each with a different forged CF-Connecting-IP, X-Real-IP and X-Forwarded-For got 10 as well. The same Caddyfile with 127.0.0.1/32 added to the trusted ranges (a stand-in for a request arriving from Cloudflare) let the forged probes through: 40 of 40, so the check does catch a proxy that believes the headers. `caddy validate` accepts the render.

Not proven: the run through Cloudflare itself (the demo host was not touched); the session cookie's flags from outside (a sign-in finish needs an enrolled key). Seen on the way: a client that reaches ahto directly on loopback with no address header at all has no client key, so no request bucket applies; only a proxy that always sets the headers, as this one now does, keeps it bounded.
