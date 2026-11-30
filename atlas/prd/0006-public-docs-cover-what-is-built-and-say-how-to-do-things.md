---
kind: prd
number: 6
title: "Public docs cover what is built and say how to do things"
status: draft
date: 2026-11-30
public: false
summary: "The docs at /docs missed the networking and p2p work, identity, agents, the debugger, checks and the build cache, and had few task-shaped recipes. This PRD lists what is documented, what is said to be not built, and how each page is kept true."
---

## Asked (owner, 2026-11-30)

"documentation needs to be updated as it lacks a lot of things like networking and p2p and to be
more clear how to do things".

## Problem

The public docs are `README.md` and `docs/*.md`, shown at /docs (PRD 0003). On 2026-11-30 they
said almost nothing about the peer-to-peer node beyond one configuration bullet, and nothing about
the identity and sign-in work, agents, the debugger, `ahto check` or `ahto cas`. A reader had no
page that said how to set up a network, and no page of recipes. Several pages opened with a
sentence under 70 characters, one with none (README "What you get"), so the page summary and the
search description were weak.

## Goals

- One page for each shipped feature that people can reach: networking, identity, agents,
  debugger, checks and the build cache.
- A page of task-shaped recipes, each with commands that were run and the output that came back.
- Each page says plainly what is not built, and nothing unbuilt is described as working.
- Every page opens with one plain sentence of 70 to 160 characters (the page summary).

## Found (read 2026-11-30, main at 51c7ea9)

| Feature | Built and reachable | Not built |
|---|---|---|
| Networks (RFC 0008) | `ahto p2p` init, id, ca, admit, revoke, network, publish, psk; list and members admission; private DHT; log sync between two nodes (run: log line "membership log updated entries=5") | Lake over P2P, links between organizations, `ahto p2p status`, a gateway p2p service, relay use and AutoNAT reporting |
| Identity (RFC 0014) | authority group, v2 log, sessions, invites, roles, audit export, guardians (`ahto p2p guardian`), `ahto ui`; REST under `/v1/identity` | not run end to end for the docs; RFC status is still "proposed" |
| CAS and build cache (RFC 0013) | `ahto cas gocacheprog` (run: 0 hits then 28 hits) | peer fetch (its phases 2 to 5) |
| Checks (RFC 0015) | `ahto check plan`, `run`, `key` (run) | `check mtime` not run |
| Debugger (RFC 0021, PRD 0005) | OTLP/HTTP ingest, `/v1/debug/*`, crash reports and code mapping (run: one span in, read back) | probes |
| Agents (RFC 0016) | REST `/v1/agents`; refused on a public or remote gateway | any CLI; egress proxy, workspace bundle and run table have no command or API |
| Tasks (RFC 0020) | `ahto task` (run) | already documented in the gateway page |

A list-mode two-node run showed no connection log, so the docs say a list network shows a wrong
list only as a node that finds nobody.

## Decisions

- New pages `networking`, `identity`, `agents`, `debugger`, `checks` and `how-to` in `docs/`;
  they appear at /docs with no change to the app, since the app reads every `docs/*.md`.
- Existing pages were extended, not rewritten: README (feature bullets and the More table),
  getting started (the crawl output now has the RUN column), configuration (`agents`, `debug`),
  commands (`p2p guardian`, `--otlp-listen`), development (layout rows).
- Outputs in the docs come from a build of main at 51c7ea9 run on 2026-11-30 in scratch folders;
  where a page repeats something not run, the page says so.
- Nothing names the private repository or the preview host; `scripts/docs-public.sh` passes.

## Duplicates found

- Public-mode and no-sign-in wording repeats on getting started, gateway, security and now identity.
  Folded 2026-11-30: identity's "When it applies" is the one place that says when sign-in is on;
  getting started and gateway link to it. Security keeps its own line on `allow_remote` and
  `public`, which is about exposure, not sign-in.
- The p2p settings were in configuration (one bullet) and now in networking; configuration links to it.
- Task commands are in commands, gateway and now how-to (the recipe is short and links back).
  Checked 2026-11-30 and kept: commands lists the subcommands, gateway describes the service, and
  how-to is a worked recipe. They do not repeat each other's text.
- The "Agents in this repository" section of the gateway page and the new agents page share a name
  but not a subject; each now links to the other.

## Success

- `cd ui/app && pnpm test && pnpm build` pass with the new pages.
- Every page's summary is 70 to 160 characters, except the overview (README intro), whose first
  paragraph is the slogan "Every commit, queryable." (24); changing it is for the owner of the
  docs page code.

## Status log

- 2026-11-30: pages written and checked against a local build; PR open.
- 2026-11-30: #122 merged (b59a5b0). Of its four unverified claims, three hold against the code on
  main: `ahto check mtime` (`src/check/main.go`), list-mode peers (`src/p2p/settings.go`) and agents
  over REST (`proto/ahto/agent/v1/agent.proto`). The fourth was wrong: identity said a device key
  renews a session by itself and a passkey session lasts 24 hours. Session length follows the
  network's session profile (`src/identity/store.go`, `service.go` `limits()`): personal ends after
  30 days idle (the policy can change it), and enterprise asks the same key to sign in again after an hour idle
  and ends 24 hours after sign-in. Fixed in the follow-up, along with the duplicate folding above.
