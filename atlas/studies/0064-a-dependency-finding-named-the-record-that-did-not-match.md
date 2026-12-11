# A dependency finding named the record that did not match

- Date: 2026-12-09
- Issues: #1390, #1389
- Fix: PR #1395

## What was asked

The owner looked at ahto's own security page on the demo (github.com/inorbithr/ahto at d3f74c91) and doubted the libp2p kad-dht advisory: ahto pins github.com/libp2p/go-libp2p-kad-dht v0.43.1, and the advisory the page named did not seem to cover that version.

## What was found

The advisory has two records in OSV, aliases of each other and of CVE-2023-26248 (read from api.osv.dev on 2026-12-09):

| Record | Published | Modified | Range for go-libp2p-kad-dht |
|---|---|---|---|
| GHSA-mqr9-hjr8-2m9w | 2024-10-25 | 2026-09-10 | introduced 0, last_affected 0.20.0 |
| GO-2024-3218 | 2024-12-12 | 2026-07-01 | introduced 0, no end |

ahto folds alias records (`foldAliases`) and counts a hit on either record, which is right under the OSV schema: by GO-2024-3218 every version is affected, so v0.43.1 matches. The version matcher (`src/deps/version.go` `Affected`) handles `last_affected` correctly; the GHSA record alone would not match 0.43.1. govulncheck on origin/main d3f74c91 (2026-12-09) reports the same advisory, with call stacks into kad-dht from `src/p2p/dht.go`.

The page named only the first id of the alias group, GHSA-mqr9-hjr8-2m9w, whose range ends at 0.20.0, while the match came from GO-2024-3218. That made a correct match look false. It misled the owner, and it misled the review too: the first reading on 2026-12-09 called it a false match and asked for a matcher fix, before the GO record was checked. That first reading is the evidence of the confusion the page caused.

The finding stays not-affected on the page for a different reason, recorded in ADR 0016: ahto's DHT keeps no provider or value records (`DisableProviders`, `DisableValues`), so the vulnerable path is not used.

## What was decided

Keep the matcher. Make the finding say which record matched and show every alias record with its range, so a reader sees why a version matched. Name both ids in the VEX not-affected evidence, and guard the two DHT options the evidence depends on with a test.

## What was built (PR #1395)

- `Finding.Records` with each alias record's id, range and whether it matched (`src/query/vulnerable.go` `matchRecords`); proto `Finding.records` and message `FindingRecord`; SDKs and the UI's generated types regenerated.
- `.ahto/security.vex.yaml` names GO-2024-3218 and the guard test.
- `TestDHTKeepsNoProviderOrValueRecords` fails if `DisableProviders` or `DisableValues` is removed.
- The page shows the new field once the UI change lands (the UI half of #1390).

## 2026-12-11: GO-2026-7051 and GO-2026-7052: exposure of v0.2.2 and the demo

### What was asked

Whether the v0.2.2 release and the public demo are exposed to the two Go advisories that govulncheck reported on 2026-12-10 and 2026-12-11, and whether that needs an emergency release.

### What was found

Sources, all read on 2026-12-11: the advisory pages on pkg.go.dev/vuln, the code at tag v0.2.2 and at origin/main, and `govulncheck -tags duckdb_arrow -show traces ./...` run with go1.27.4 on the v0.2.2 tag in a scratch worktree. The live demo and its host were not touched.

The advisories:

- GO-2026-7051: Unicode-to-ASCII hostname conversion did not limit DNS label size. Affected: `golang.org/x/net/idna` (fixed in v0.64.0) and, in the standard library, the HTTP client side (`Client.Do`, `Transport.RoundTrip`, `Request.Write`, the http2 client) (fixed in go1.27.5). The trigger is an outbound request to a long invalid non-ASCII host name. The HTTP server does not run this on an incoming Host header.
- GO-2026-7052: inefficient trailer handling in the http2 server (`x/net/http2` before v0.64.0, the `net/http` copy before go1.27.5) and in `httputil.ReverseProxy`, where a backend that sends a very large number of trailers causes excessive resource use.

Build state: v0.2.2 and the demo were built with go1.27.4 and `golang.org/x/net` v0.63.0, so both are in the affected ranges. main moved to go1.27.5 and `golang.org/x/net` v0.65.0 in #1477 (ADR 0016 as that PR cites it).

GO-2026-7051, reached on a public gateway: no. The path is outbound only, and no anonymous visitor chooses a host the gateway dials.

- The govulncheck callers are `src/git/redirect.go:51` (`SameHostURL`) and `:105` (`probeClient`), reached from `src/crawl/plan.go:129` (add, sync, scheduled sync), `src/depwatch/apply.go:532` and `src/depwatch/tools.go:85`.
- Add and sync by URL are refused on the demo by the deploy role: `deploy/ansible/roles/ahto/defaults/main.yml:27-34` (`ahto_rpcs_deny`: `source.AddRepository`, `source.SyncRepository`, `source.RemoveRepository`, `source.SetSyncSchedule`, `function.Add`, `function.Remove`, `security.SyncAdvisories`), rendered as `protocol.rpcs.deny` by `templates/ahto.yaml.j2:6-7`. Denied rpcs do not exist on any surface.
- Redirects to another host are refused before a request is sent (`src/git/redirect.go:46-58`), so a sync dials the host the owner stored.
- Agents are refused on a public gateway (`src/agent/service.go:88`); the agent MCP client at `src/agent/mcp.go:50` is therefore not reachable.
- The GitHub hook (`src/source/hook.go`) needs a valid HMAC signature and only syncs repositories the lake already holds.
- The CLI sign-in client (`src/identity/client.go:166`) dials an address the operator typed.

GO-2026-7052, reached on a public gateway: no.

- The only `ReverseProxy` is the agent egress, `src/egress/egress.go:161` (and `passthrough.go`). It is off when the gateway is public, and its upstream is a model API the owner configured.
- No handler copies or writes trailers from request data. gRPC trailers are a few fixed fields per call, so a client cannot make ahto emit thousands.
- The listener accepts HTTP/1, HTTP/2 and unencrypted HTTP/2 (h2c) on one port (`src/protocol/server.go:31`). The demo binds loopback behind its proxy (`deploy/ansible/roles/ahto/defaults/main.yml:8`), so h2c is reachable from the host only; visitors reach the proxy, which opens its own upstream connection.
- The govulncheck traces into `net/http/internal/http2` pass through generic frames and are over-approximations, not a real path.

What an attacker would need: for 7051, a way to add or sync a repository or add a function by URL (denied on the demo), or the webhook secret plus a repository whose stored URL has a hostile host. For 7052, control of the upstream behind a `ReverseProxy`, or a handler that writes attacker-sized trailers. Neither exists on the public surface.

Effect if reached: CPU only, for the length of one conversion (7051) or quadratic CPU in trailer handling (7052). No memory growth, no data exposure, no crash.

Caveat: the live `/etc/ahto/ahto.yaml` was not read. The 7051 verdict rests on the deploy role's deny list being what the demo runs. One request to `/api/openapi.json` showing `x-served` false for `source.AddRepository` would confirm it.

### What was decided

No emergency release for these two. They ship in 0.2.3, which carries the go1.27.5 and `golang.org/x/net` v0.65.0 bump already on main. Self-hosted gateways that allow writes by URL are affected in the way described above until they update.

### What was built

Nothing in code. This section records the study; the fix is #1477.
