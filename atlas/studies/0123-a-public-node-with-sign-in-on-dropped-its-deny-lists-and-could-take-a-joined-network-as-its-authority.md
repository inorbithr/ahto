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

## Note 2026-12-18: an identity-only deploy run turns sign-in on without touching a tuned host's config

What was asked: a tagged, opt-in run for an existing public host, modelled on the relay-only run (`tasks/relay.yml`, tag `ahto_relay`), that turns sign-in on and leaves the hand-tuned `ahto.yaml` alone.

What was found (code at origin/main 5a27f6f2, read 2026-12-18): sign-in has no switch of its own; it is on when `p2p` runs a network whose `authority.member` this node holds, and `publicAuthority` (`cli/settings.go`) refuses to start a public node whose sign-in network it did not found (`holdsOwnCA`). The flow that makes such a network is the one `scripts/tester-live.sh` uses: `p2p init`, `p2p ca init` (prints the `ca`), config with `ca` and `authority`, `p2p ca init` again (founds the group). `ahto p2p status` is not served on a public node, so the checks from the host are: `GET /v1/identity/authority` with no session answers 401 `unauthenticated` with sign-in on and 404 with it off (both seen on a scratch gateway, 2026-12-18), and `ahto identity status -o json` shows `works: true` for the node key. A gateway that answers `/healthz` has passed `publicAuthority`, which runs as the settings load; ahto logs no line of its own for it.

Decided: `tasks/identity.yml` (tag `ahto_identity`, with `never`) extends the relay pattern. One implementation of the shared parts: `tasks/p2p_block.yml` (the one managed `p2p:` block, keeping the networks it already holds, so the relay run and the identity run compose), `tasks/verify.yml` (parse check, restart, `/healthz`), `tasks/restore.yml` (put files back, restart, reload caddy) and `tasks/service_home.yml`; `relay.yml` now uses all four. The Caddyfile is installed with the template module's `validate` (a temp file, then `caddy validate`). A `protocol.limits` block cannot be merged into a nested key by text, so the run adds `limits.tester` only under a `protocol:` that has no `limits:` yet and refuses otherwise.

Built: the run, `tests/identity-only.yml` (first run, second run changes nothing, empty shares fail, a failed health check restores both files, the tuned bytes stay, the relay block's network stays), the README and `docs/identity.md` sections.

Proof of the real thing (scratch container on a build host, own data dir, real ahto build and Caddy 2.11.8): see the PR.

Not proven: the run against the real demo host, a browser sign-in behind Cloudflare, the session cookie's flags from outside.

Added 2026-12-18 after review: the run reads `ahto version` and refuses a binary below `ahto_identity_min_version` (v0.2.6-20, which carries #1816, #1813, #1818 and the raw/arrow authorize fix); the network and keys are checked before any file changes; a visitor probe (`/v1/source/repositories` 200 with every shared repository, one source read 200), signed-out refusals and the same 401 through the proxy follow the restart. First admin: a gateway with `allow_remote` mints no one-time code (`src/identity/service.go:511`, `:540`), so the opt-in tag `ahto_identity_admin_invite` has the node key (the founder) make a one-use, one-hour admin invite over loopback and keep it in a root 0600 file; the session is signed out and its file deleted; the token appears in no output (tested with `-vvv`). Seen in a scratch lab: the real binary minted the admin invite (43 character token). Not proven: redeeming it and registering a passkey from a browser.


Added 2026-12-18 (invite link route, peek post-check, dry run): #1832 made the invite link `<origin>/invite#TOKEN`, but the demo Caddyfile answered every path but `/` with 404 (`Caddyfile.j2`, the catch-all), so the link and a reload on `/invite` were 404. The catch-all now rewrites exactly `/invite` to `/index.html` (`Cache-Control: no-cache`); `/invite/x`, `/invitex` and `/foo` stay 404. `tests/render-caddy.yml` serves the rendered file in a throwaway Caddy container and asks those paths (a control with the rewrite removed gives 404 on `/invite`). The identity run gets one more post-check: one POST to `/v1/identity/invites/peek` with no session and an invented 43-character token (never logged, `no_log`), which must answer 4xx with `no such invite` (`src/identity/invites.go` PeekInvite) and no field naming a person; a 5xx or a named person fails the run and restores both files. A `--check` run failed because the read-only `ahto version` task was skipped and a later `from_json` got empty input: the version read and the id/network reads now carry `check_mode: false` (reads only), the restart, the post-checks (including the peek) and the restore are skipped under `--check`, and a dry run changes nothing (`tests/identity-only.yml` runs a child `ansible-playbook --check` and compares the hash of every file before and after; a control that sets `check_mode: false` on the tester-tier write makes it fail). Not proven: the run against the real demo host.

Added 2026-12-19 (the header check counted every non-429 status as an answer): `scripts/demo-header-check.sh` took any status but 429 for an answer, so forged-header requests refused with a 4xx or 5xx before the limiter showed as a full run of answers and check (b) passed or failed on the wrong evidence. Now only `EXPECT` (default 200) counts; each run prints its status-code histogram; a run answered with other statuses ends "nothing proven" with exit 2; a third run forges only `CF-Connecting-IP` and the failure message names whether that header alone changes the bucket. Proven against three local loopback stubs (keyed by the socket peer: pass; keyed by `CF-Connecting-IP`: fail naming it; 403 for forged requests: nothing proven). Not proven: a run against a real public node.

## Note 2026-12-19: printing the settings needed the node's CA key (issue 1861)

What broke: `Settings.Validate` (`cli/settings.go`) joins the shape checks with `publicAuthority`, whose `holdsOwnCA` loads the CA key at `P2P.CAKeyPath`, a file in one user's data dir. The loader runs `Validate` for every command, so `ahto --config /etc/ahto/ahto.yaml config` run as root on a public sign-in host whose key sits in the service user's data dir failed with the "must be one this node founded" refusal, though `config` only prints.

Decided (code at origin/main 8a266ca4, 2026-12-19): one validator, no new flag. `Settings.ValidateContext(ctx)` carries the checks and `Validate()` calls it with a background context (every other caller, the settings service trace and `reloadSettings` included, keeps the full check). `config.Load` calls `ValidateContext(ctx)` when the type has it, else `Validate()`. `Before` marks the context of the first load as print-only when the command is `config` (`cmd.Args().First()`), and `publicAuthority` then leaves out only the `holdsOwnCA` test; the same-network shape check still runs. Every command that runs or changes the node (serve, p2p, setup, reload) is not marked, so the refusal is unchanged for them. `--version` is handled by the command line library before `Before` and loads no settings. Settings load is startup only; no hot path.

Proof: `TestConfigPrintSkipsCAKeyCheck` (`cli/publicidentity_test.go`): `config` with a public sign-in setting and no CA key prints and exits 0; `serve` with the same file refuses with the CA error; a twin network still refuses on `config`; a reload of a file that turned public refuses.

Not proven: a run as root on a real host.

Added 2026-12-19 (the header check counted any 429 as the gateway's, #1857): an edge or CDN rule keyed on the real client address could answer 429 first and stop all three runs at the same count, so the check passed without testing the proxy. What the gateway marks its own refusal with (read at origin/main 8a266ca4): no header of its own, only the problem body `{"code":"resource_exhausted","message":"too many requests from this client; try again in Ns"}` (`admitRequest`, `src/protocol/limit.go`) or `"too many sign-in starts; try again in N seconds"` (`throttled`, `src/identity/service.go`); `Retry-After` is standard and an edge sends it too, so it is not a mark. Now `scripts/demo-header-check.sh` counts a 429 as the gateway's only when its body matches one of those two; any other 429 is "other", ends the run "nothing proven" (exit 2), and every histogram line ends with `429 gateway xN, other xM`. `scripts/demo-header-check-test.sh` (mise task `demo:header:test`) proves it on a loopback stub: gateway-style 429 passes, sign-in-start body passes, an edge-style bare 429 with `Retry-After` is exit 2, a stub keyed on a forged header fails naming it (exit 1). Not proven: a run against a real public node; the check trusts the body, so an edge that copies the gateway's exact body would still count (it would have to know it). A server-side marker header would be sturdier and is left out of this change.

Added 2026-12-19 (the header check ran only until the first "nothing proven", and did not say who refused): `scripts/demo-header-check.sh` exited 2 right after a run that proved nothing, so a forged run refused by an edge (a 403 before the limiter) hid the CF-Connecting-IP-only run, the one that says which header matters. Now a "nothing proven" run records its verdict and the script goes on; the exit code is the worst of all runs (1 fail, then 2 nothing proven, then 0 pass), and a comparison is made only between runs that proved something. For the first answer of a run that is neither the success code nor 429 the script prints one `diag` line: status, Server header, cf-ray, cf-mitigated and the first 120 bytes of the body without control characters, so the reader can tell an edge refusal from the gateway's; Set-Cookie values are never printed. `MODE` (all, forged, cf, plain; plain always runs, it gives K) runs only some of the runs, and the N*3 bound in the header comment is stated per mode. Proof: `scripts/demo-header-check-test.sh` against its local stub (a stub that answers 403 with `Server: cloudflare` and a cf-ray to a forged X-Forwarded-For but passes a CF-Connecting-IP-only request: exit 2, the cf-only run ran, the diag line names server and cf-ray, no cookie value appears; MODE=cf exits 0 and runs no forged run). Not proven: a run against a real node behind an edge; what the demo's edge answers to the forged run is still unknown.

Added 2026-12-19 (the proxy's client-address rule, #1868): the client address is read from CF-Connecting-IP only (`client_ip_headers CF-Connecting-IP`, `trusted_proxies_strict` and the three `header_up` overwrites kept); a trusted peer that sends none is keyed on its own address. `TestProxyClientAddressRule` (`src/protocol/limit_test.go`) runs a real Caddy 2.11.8 with the global block and the `demo` snippet read from `Caddyfile.j2` in front of a gateway with a per-client bucket of 3 requests, and covers an untrusted peer, a trusted peer with the header, and a trusted peer without it (each: one bucket, 200 200 200 429). It skips where no working `caddy` is on PATH; `deploy/ansible/tests/render-caddy.yml` asserts the `client_ip_headers` line is exactly `client_ip_headers CF-Connecting-IP`. Not proven: a run behind the real CDN.

## Note 2026-12-22: the trusted Cloudflare ranges are checked against Cloudflare's lists (issue 1822)

What was asked: `ahto_cloudflare_ranges` is a copy of two public lists. If Cloudflare adds a range and the copy does not follow, everyone who comes through that range is keyed on the edge's address and shares one rate limit. Nothing noticed that.

What was found (read 2026-12-22): <https://www.cloudflare.com/ips-v4> has 15 ranges and <https://www.cloudflare.com/ips-v6> has 7, the same 22 as the role. No range is missing today.

What was decided: one subcommand, `scripts/deploy-check.sh cloudflare-ranges` (`mise run deploy:cloudflare`). Exit 0 is the same set, exit 1 names every range to add or remove, exit 2 is a list that could not be read, is empty or is not a list of ranges, so an outage never reads as a pass. It is not part of the required `deploy:ansible` check, because a pull request must not turn red over a change at Cloudflare. It does not edit the role: a person reads the difference and deploys.

What was built: `scripts/demo-header-check.sh` runs it last, as step (c), so the check after an identity-on deploy fails on a difference; `ansible-converge.yml` runs it on the first of each month and when the role changes. Proof: `scripts/deploy-check-test.sh` (the same lists, an added IPv4 and IPv6 range, a dropped range, an empty list, a web page, a missing list) and `scripts/demo-header-check-test.sh` (a run that passed fails on one more range, and proves nothing without a list), both on local files; one run against the live lists answered 22 ranges, the same. Not proven: the monthly run itself, and a header check against a real node with this step.

Diagram: art-160264d02991964bdae9 (artifacts/diagrams/cloudflare-ranges-check.json)

## Note 2026-12-22: every server that proxies to ahto must be strict (issue 1829)

What was asked: before the identity run reloads Caddy, it adapts the Caddyfile to JSON and checks that the client address cannot be forged. Does that check hold when the file has more than one server, and does it read only what it should?

What was found (read and run 2026-12-22): the check passed when any one server had `trusted_proxies` ranges and `trusted_proxies_strict`. A file can turn that on for one listener only (`servers :80 { … }`), and then a second listener with its own proxy to ahto passed unnoticed. The check and the three small Python readers of the admin invite step also ran `python3 -c`, which puts the working directory first in the module path, so a `json.py` lying there would be imported in place of the real one.

What was decided: the rule is per server. Each server that holds a reverse proxy to a loopback address must itself have the ranges and strict; a server without such a proxy is not judged, because other sites share the host. No proxy to ahto anywhere is still a failure. Python runs with `-I`, which leaves the working directory and the `PYTHON*` variables out.

What was built: the check in `tasks/identity.yml`, `-I` there and in `tasks/identity_admin_invite.yml`, and in `tests/identity-only.yml` a second server that proxies and is not strict (both files are put back), a second server without a proxy in every good configuration (accepted), and a stray `json.py` in the folder the check runs in.

Proof: both new cases fail on the old code ("the second server without trusted_proxies strict was not noticed", "the stray json module was imported") and pass on the new. With real Caddy 2.11.8 and the role's rendered Caddyfile plus a second listener:

| Second listener | Old check | New check |
|---|---|---|
| none | accepts | accepts |
| proxies to ahto, strict | accepts | accepts |
| proxies to ahto, not strict | accepts | refuses |
| no proxy to ahto, not strict | accepts | accepts |

Not proven: a run against a real host. The `-I` in the admin invite step has no case of its own with a stray module; its existing test passes.

Diagram: art-dc86f4bd05ee342ad37d (artifacts/diagrams/strict-on-every-server.json)
