---
kind: rfc
number: 55
title: ahto moves to ahto.sh, and ahto.dev keeps answering
status: proposed
date: 2026-12-13
public: true
summary: "The project is written as ahto.sh (with demo.ahto.sh, and term.ahto.sh later), ahto.dev is never shut down, and the move goes in six small steps, each with a check and a rollback: both names serve the same thing, new builds accept both, the words change, Term and the phone app follow, and only at the end do old pages redirect, while install.sh, the demo API, the invite link and all of lake.ahto.dev are served for good because a released binary or a saved line depends on them; the demo host also needs a proper Kubernetes chart, which today costs a measured 6.4 seconds of downtime on every upgrade in CI. Docs only; no code, host, DNS, certificate, key or token changes in this PR."
---

# ahto moves to ahto.sh, and ahto.dev keeps answering

Docs only. This RFC is the plan. Nothing in it is done by writing it: no domain, DNS record,
certificate, key or token is created or changed, and no host is touched. Each step below is
its own pull request or its own owner-approved host change.

## Problem

The maintainer decided on 2026-12-13 that the project lives at `ahto.sh`, with `demo.ahto.sh`
for the demo and `term.ahto.sh` for Ahto Term later (noted here, not built). `ahto.dev` is
never shut down. In order: both names first serve the same thing; then the words change in the
public repositories, in Term and in the phone app; at the end, old `ahto.dev` links redirect to
`ahto.sh`. The demo host is becoming the first production host and should run from a proper
Kubernetes deployment.

The risk is that something already in people's hands names `ahto.dev`. Released binaries do not
call `ahto.dev` for updates or downloads (they use GitHub releases: `src/upgrade/upgrade.go:43-44`,
`src/base/update.go:23`), but four things do, and a redirect breaks two of them (below). This RFC
says which names must keep answering, in what order everything moves, and what the chart needs.

## Scope

**Changes:** the domain, and how the project is written (docs, README, atlas, help text,
manifests, the web UI's canonical addresses, Term's links, the phone app's links).

**Does not change:**

- the repository `inorbithr/ahto`;
- the Go module path;
- the binary and command name `ahto`;
- bundle ids and other identifiers built from `inorbit.hr` (`hr.inorbit.ahto`,
  `hr.inorbit.ahto.term`);
- the `ahto://` link scheme (it is not a domain).

"Rename the repository too" is an alternative, below, not part of this scope.

## What exists today

Read on 2026-12-13 at main 58f1de81 (release v0.2.4), by file and line, read-only. The inventories
are by three authors: the release and pipeline owner, the lead's own sweep of the repository and
Term's. Each line was re-read on `origin/main`.

### Baked in: in a release, a package or a saved command

| Item | Where | Survives a redirect? |
| --- | --- | --- |
| Default bundle host `https://lake.ahto.dev`, used by every released binary | `cli/bundle.go:42`; fetch uses `redirect.Policy{AnyHost: true}` and https only, `src/bundle/fetch.go:127` | A GET follows it, but the signed tree must be the same. Serve it for good. |
| APT source `https://lake.ahto.dev/apt` and key `lake.ahto.dev/apt/ahto.gpg` | `docs/getting-started.md:64-65`, `deploy/ansible/roles/ahto/defaults/main.yml:22`, `deploy/terraform/modules/server/variables.tf:53`, `scripts/apt-probe.sh:20`, `.github/workflows/release.yml:772` | Only https to https with the `Release` file unchanged. Serve it for good. |
| Install one-liner `curl -fsSL https://ahto.dev/install.sh \| sh`, shown in every UI and README | `ui/app/src/off.tsx:14`, `docs/getting-started.md:33`, `README.md` | `-L` follows, but a saved line without `-L` does not. Serve it for good. |
| Bench default `https://demo.ahto.dev/api/mcp` (a POST) | `src/bench/history/claudecode.go:50` (main only, not yet in v0.2.4) | A POST does not survive 301 or 302. Serve it for good. |
| Homepage links: Homebrew, winget, deb, image label, chart home, `--help` | `scripts/ahto.rb.in:4`, `scripts/winget/locale.yaml.in:6,8`, `scripts/deb.sh:50`, `deploy/docker/Dockerfile:52`, `deploy/helm/ahto/Chart.yaml:8`, `cli/cli.go:98` | Browser links; yes. |
| The no-reply maintainer address on the ahto.dev domain in the `.deb` | `scripts/deb.sh:45` | Not fetched; harmless if unanswered. |

Checked and absent in this repository: an `ahto.dev` update-check endpoint, a relay or bootstrap
host (invites carry multiaddrs), a cookie domain, an OAuth redirect, an associated domain, and a
deep-link host. Passkeys bind to the page host (`src/identity/service.go:290`); the demo runs
with identity off, so none is bound to `demo.ahto.dev`, and a self-hosted gateway binds to its
own host.

### The invite link and Term

Term parses invite links and never opens one: `crates/ahto-core/src/network/api.rs:61`
(`LINK_BASES`: `ahto://join` and `https://ahto.dev/join`) and `link.rs:113,121` in
`inorbithr/term` (local main c5871e0 when read; Term has no public release, so nothing of its
own is baked in). It shows the install one-liner (`release.rs:141`) and links to
`demo.ahto.dev/docs` (`DocsRender.swift:719`). Links to `/join` are made by ahto and by the phone
app, and those are in people's hands.

### Words

About 260 occurrences in atlas, docs and `*.md`; `ui/app/src/seo.ts` (origin at `:12`, site at
`:13`, preview image at `:14`, plus lines 49, 77, 183 and 266), `openapi.ts:273`, `docs.tsx:3`,
`scripts/public-safety.sh:2,17,32`, `mise.toml:443`, deploy READMEs, `Caddyfile.j2:95`, and
tests in `ui/app/test/` and `src/bench/history/claudecode_test.go:335`. Not a domain, leave it:
`ahto.devmode` is a localStorage key (`ui/app/src/devmode.ts:5`).

### Identifiers

`dev.ahto.speed` (`scripts/speed-mac-install.sh:15`) is a LaunchAgent on a maintainer's Mac, not
on users' machines. `dev.ahto.gateway` is on paper only, in RFC 0054 (accepted 2026-12-13); no
code has it. It is built from the old domain, so it is the one identifier that must be decided
before it ships: after the first release that installs it, it is on users' machines for good.

## The table of old-host paths

Served for good means the old host keeps answering the request itself, now and after the last
step. Redirected means a 301 to the same path on the new host, only in step (f).

| Old host and path | What | Decision | Reason |
| --- | --- | --- | --- |
| `ahto.dev/install.sh` | Install script; the route itself redirects to the newest release's `get.sh` and lives outside this repository | **Served for good** | Saved lines without `-L` and the one-liner in released UIs and READMEs. |
| `ahto.dev/join` | Invite landing page and link base | **Served for good** | Invites already sent carry `https://ahto.dev/join`. New builds accept `https://ahto.sh/join` before any invite carries it; ahto and the phone app produce the new base only after that. |
| `demo.ahto.dev/api/*`, including `/api/mcp` and every POST or gRPC path | REST, MCP, `openapi.json`, `llms.txt`, `agent` | **Served for good** | A POST does not survive a 301 or 302, and a 308 may not be followed by an MCP client. The bench default is compiled into builds. |
| `demo.ahto.dev/api/healthz`, `/api/readyz`, `ahto.dev/healthz` (any `healthz`) | Probes | **Served for good** | Probes and monitors do not follow redirects. |
| `lake.ahto.dev/*` (bundles: `latest.json`, `manifest.json`, `manifest.sig`, objects; and `apt/`: `dists/stable/*`, `pool/`, `ahto.gpg`) | The public bucket | **Served for good**, same bucket, same signed tree, same key. `lake.ahto.sh` is added as a second name for the same content, never a redirect | Every released binary and every `apt` source line fetches it. |
| `ahto.dev/` and other pages (front page, `/speed/`, link preview image) | Marketing and the speed page | Redirected, 301, path kept | Browsers follow. |
| `demo.ahto.dev/` UI routes, `/docs/*`, `/llms.txt`, `/llms-full.txt`, `/sitemap.xml`, `/robots.txt` | UI and docs for people and crawlers | Redirected, 301, path kept | GET pages; the canonical address moves with `seo.ts`. |
| Anything under the old names not listed | | Redirected, 301, path kept | The default for a GET. |

`scripts/apt-probe.sh:39-40` fetches with `curl` and no `-L`, and `scripts/public-safety.sh`
checks the old names: both are fixed before step (b) so a probe never fails on an expected
redirect or misses a new name.

## Steps

Each is small and reversible. Nothing after (a) starts before the check of the step before it.

| Step | What | Check | Rollback |
| --- | --- | --- | --- |
| (a) | The owner registers `ahto.sh` and sets DNS for `ahto.sh`, `demo.ahto.sh` and `lake.ahto.sh`. | Each name resolves to the same address as its old name. | Remove the records. Nothing points at them yet. |
| (b) | The deployment answers under both names: the front page, the demo (with `/api` and `X-Forwarded-Prefix /api`), `install.sh`, and `lake` as a second name for the one bucket. Certificates for every name. First fix `scripts/apt-probe.sh` and `scripts/public-safety.sh` so they take both names. | A script fetches the same pages, the same API answers (`/api/healthz`, an MCP `initialize` POST), the install script and the bundle and apt files from both names and compares them **byte for byte**; `scripts/apt-probe.sh` and `scripts/public-safety.sh` pass for both. | Drop the new names from the config. The old names are untouched. |
| (c) | New builds accept both and prefer `ahto.sh`: bundle default (`cli/bundle.go:42`), the invite base (accept `https://ahto.sh/join` first, produce it only one release later), `--help` text (`cli/cli.go:98`), the install line, then the SEO origin in `ui/app/src/seo.ts` **last** (it bakes into every page head: canonical, JSON-LD). | Tests: a bundle fetch and an invite parse with each base; a build with the old default still fetches. The canonical address is only switched after (b) is verified live. | Revert the PR; the old names still work. |
| (d) | The words: docs, atlas, README, manifests (Homebrew, winget, deb, image label, chart home). Keep the old names in `scripts/public-safety.sh`. | `mise run docs:public`, `mise run lint`; a grep lists only the intended old-host rows. | Revert the PR. |
| (e) | Term and the phone app: accept `https://ahto.sh/join`, then show `ahto.sh` links and the install line. | Each app's own tests; an old invite and a new invite both parse. | Revert in each repository; Term has no public release. |
| (f) | Redirects on the old host for the rows marked redirected, only after one release that prefers `ahto.sh` has been out for the time chosen in decision 5. | `curl -sI` shows 301 with the same path for each redirected row, and the served-for-good rows still answer 200 on the old host. | Remove the redirect rules; the old host serves itself again at once. |

## Kubernetes

The demo host is becoming the first production host and should run from `deploy/helm/ahto`. What
the chart has today, read at 58f1de81, and what it lacks for this plan:

| Need | Today | To add |
| --- | --- | --- |
| Several names, each with TLS | Ingress hosts loop (`templates/ingress.yaml:21-34`) sends every host and path to the one Service port; TLS block at `:16-19`; off by default (`values.yaml:118-130`) | A list of names per purpose, and a certificate per name (cert-manager annotations and an example). |
| Old host: serve some paths, redirect the rest | None: one backend for all paths, no redirect | A `legacyHosts` value: per host, a list of paths served (the table above) and a permanent redirect with the path kept for everything else, off until step (f). Either Ingress annotations for the chosen controller or Gateway API `RequestRedirect`. |
| The `/api` prefix and `X-Forwarded-Prefix` | Caddy does it: `handle_path /api/*` and `header_up X-Forwarded-Prefix /api` (`deploy/ansible/roles/ahto/templates/Caddyfile.j2:5-8`) | The same behaviour in the ingress (strip `/api`, set the header), proved by the same `/api/openapi.json` and `/api/llms.txt` check. |
| A pinned image | `tag: ""` falls back to `appVersion` "latest" (`Chart.yaml:7`); a `digest` option exists (`values.yaml:10`) | The production values pin a tag or digest. |
| History and rollback | Not set | `revisionHistoryLimit`, and a rollback note: `helm rollback` and what it does to the volume. |
| Voluntary disruption | No PodDisruptionBudget | A PDB, which with one replica blocks a node drain: say so in the notes. |
| Probes and the rest | Startup and liveness on `/healthz`, readiness on `/readyz` (`deployment.yaml:95-109`); security context, resource requests present | No change. |

Cache headers, the prerendered docs and the 404 behaviour Caddy gives the static UI
(`Caddyfile.j2:36-85`) are not in the chart either; the chart serves them from the gateway, so
they need a check that the gateway answers the same bytes and headers (not proven here).

### The honest cost: downtime on every upgrade

The chart runs one replica with a ReadWriteOnce volume (`values.yaml:77-86`, 20Gi, kept on
uninstall) and strategy `Recreate` (`deployment.yaml:8-11`). The old pod must stop before the new
one can mount the volume, so **every upgrade is an outage**.

What was measured: the `helm-kind` workflow, on `main`, step `== upgrade` in the log of
`mise run helm:kind` (`scripts/deploy-check.sh:207-209`: `helm upgrade --set
podAnnotations.smoke=upgraded --wait --timeout 5m`, which replaces the pod). From the log line
`== upgrade` to `Release "ahto" has been upgraded`:

| Run | Date | Upgrade step |
| --- | --- | --- |
| 48704123325 (main) | 2026-12-11 | 6.4 s |
| 48698784964 (PR) | 2026-12-11 | 6.9 s |
| 48683139211 (main) | 2026-12-11 | 6.5 s |

**About 6.4 s, from `gh run view <id> --log` of run 48704123325**, the other two within half a
second. What this is: a kind cluster in CI on a GitHub runner with a small lake (41 commits),
measured as the time `helm upgrade --wait` took to return. It is **not** the real host, and it
is not a measured outage of clients (the following `/healthz` check at `03:15:16.21Z` answered
at once). A real lake takes longer to load heads before `/readyz` passes, so treat 6.4 s as a
floor, not a promise.

What would remove it:

- **Two replicas** behind a volume that allows it: ReadWriteMany storage, or the lake in an
  object store, so a rolling update keeps one pod up. Needs a check that two gateways can share
  the lake safely (not proven).
- **Blue/green with a second volume:** start the new release on its own volume with the lake
  restored, check it, switch the Service, keep the old one for a rollback. Costs double storage
  and a copy step.

Moving the demo from Caddy on the host to the chart is its **own step with its own owner
approval**; nothing on the host changes without it. It is not one of (a) to (f).

## Documents this RFC amends

- **RFC 0054** (install, update, service): its label `dev.ahto.gateway` (lines 240 and 491) and its
  open decision 7 (line 523). Decision 1 below replaces the label before its PR 5.
- **ADR 0008** (one binary): the public bundle and APT address `lake.ahto.dev` stays the
  address; `lake.ahto.sh` is a second name.
- **RFC 0044** (signed crawl bundles): the bundle default host; the signed tree is unchanged.
- **CREDENTIALS.md:54**: the public bundle and APT address row gains the second name when step (b)
  is done (a docs change in that step; the secret rows do not change).
- The atlas documents that name `ahto.dev` (study 0007 has the most): changed in step (d), not
  rewritten as history. A document keeps the date it was written.
- In `inorbithr/term`: ADR 0005, PRD 0005 and 0008, RFC 0010, study 0003 (its own repository, its
  own PR).

## Alternatives considered

- **Rename the repository, the module path and the binary as well.** Rejected: it breaks every
  `go install`, import, clone URL, Homebrew formula and README link and gains nothing for a
  domain move. Reconsider only if the owner asks, as its own RFC.
- **Redirect everything at once.** Rejected: it breaks `curl` without `-L`, MCP POSTs, the invite
  links already sent and every released binary's bundle fetch.
- **Shut ahto.dev down after a year.** Rejected by the owner: it is never shut down.
- **Move only the front page; leave the demo and lake on `.dev`.** Cheaper, but the project would
  have two domains for ever and the SEO origin would stay split.
- **Keep Caddy on the host for the second name and never move to Kubernetes.** The easiest step
  (b), but the owner wants the demo host to be the first production host on a chart.

## Trade-offs

- Serving four path groups on the old host for good means `ahto.dev` stays in the DNS, the
  certificates and the monitors for good. That is the price of not breaking anyone.
- Preferring `ahto.sh` only in new builds means old builds keep fetching from `lake.ahto.dev`:
  that is why that host is served, never redirected.
- One release between "accept both" and "produce the new link" delays the new invite base, but
  an invite made by a new build must not be refused by an old Term or phone app.
- One replica with `Recreate` is the simplest correct chart for a single-writer lake, and it
  costs an outage per upgrade. Removing it costs storage or a design change.

## Decisions for the owner, with a recommendation each

1. **The service label that replaces `dev.ahto.gateway`.** Recommended: `sh.ahto.gateway`
   (reverse of `ahto.sh`, same shape as before). Decide before RFC 0054 PR 5, which is the first to
   write it. The other choice is `hr.inorbit.ahto.gateway` (from the owner's own domain, never
   changes if the project moves again), which is also the form the bundle ids already use.
2. **Does lake get the second name now, or stay only on the old name?** Recommended: now, in step
   (b), as a second name for the same bucket, so new builds can default to it later. The old name
   is served for good either way.
3. **Certificates: issued automatically (as Caddy does today) or placed by hand?** Recommended:
   automatic, per name, from the chart's ingress. A hand-placed certificate is a secret to store
   and renew; if chosen, it is the owner's step, listed in `CREDENTIALS.md` first.
4. **Is downtime on upgrade accepted for now?** Recommended: yes, for the demo host's first
   chart deployment (about 6.4 s measured on kind, more on the real lake), with the note in the
   chart and one of the two fixes planned for when the host serves paying users.
5. **When may the redirect step (f) happen?** Recommended: not on a date, but after one release
   that prefers `ahto.sh` has been out for 8 weeks, and the served-for-good rows are in a monitor.
   A date or another number is the owner's to pick.

## Hands

The owner registers the domain, changes DNS and approves every host step, including moving the
demo from Caddy to the chart. No agent creates or changes a domain, a DNS record, a hand-placed
certificate, a key or a token. This document asks for none of them.

## Phone app (inventory pending)

TODO(supervisor): fill from the phone app's inventory (`inorbithr/ahto-mobile`). Until then, the
phone app is the least known part of this plan: it produces invite links, so the rule in step (c) (every app accepts `https://ahto.sh/join` before any invite carries it) depends on it.

## What is not verified

- **Who signs what in the bundle manifest, and whether a signed field names a host.** Read in
  `src/bundle/bundle.go`: `Manifest` and `Latest` carry `name`, `source`, hashes, counts and file
  paths, and the signature is ed25519 over a domain prefix and the document. No field named for a
  host was found, but no real published bundle was fetched from a second name, and the APT
  `Release` signature by `AHTO_APT_KEY` was not checked for a host. Step (b)'s byte-for-byte
  check is what proves it.
- **The `install.sh` route.** It is outside this repository (`docs/getting-started.md:37`), so its
  rules, redirect target and the apt source line it writes on users' machines were not read.
- **The phone app**, until its inventory is in.
- **The chart's behaviour with several hosts and a redirect:** nothing here was rendered or run;
  the table is a design.
- **Downtime on the real host and for real clients:** only the CI number above exists.
- **Two replicas sharing one lake** and a volume copy for blue/green: designs, not tests.
- **Term's lines** were read from a local checkout (c5871e0) the inventory named; they were not
  fetched again for this RFC.

## Decision

Pending the maintainer's review. Nothing here is built.

## Status log

- 2026-12-13: opened as proposed. Sources: the repository at 58f1de81, three inventories (release and
  pipeline, the repository, Term) and the helm-kind runs of 2026-12-11.
