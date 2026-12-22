---
kind: adr
number: 5
title: Public mode is decided from GetInfo and private links never ship in the bundle
status: accepted
date: 2026-11-26
public: false
summary: "The UI learns whether a server is public only from GetInfo.public, and private values (repository URLs, hosts, emails) are never in UI source, because anything in source ships in the bundle."
---

## Context

- The owner's rule: nothing private may show on the public demo.
- The server enforces public mode:
  - `GetInfo` empties `listen` (RFC 0002, 2026-11-25);
  - `GET /v1/base/update` answers 403 (e6186c4);
  - settings saves are refused (RFC 0011).
- The UI still leaked, in two ways (Study 0017):
  - a `REPO` constant linked the private repository and was compiled into the bundle;
  - About asked for the update check that the public server refuses.

## Decision

1. The UI decides "public" from `GetInfo.public` only. A view that behaves differently on a public server waits for `GetInfo`, then branches.
2. Private values never go into UI source: no repository URLs, hosts or emails. Hiding them behind a public check is not enough, because a constant ships in the bundle either way. A private server that needs such a value gets it from the gateway at run time.

## Consequences

- Easier: one source of truth for public mode, and the server already owns it. Checking a build is a plain text search of `dist/` for `0x19`, `pages.dev` and `@`.
- Harder: a view that needs to know whether the server is public renders a waiting state until `GetInfo` answers.
- Links that private users found handy, such as the repository link on About, are gone. If they come back, the gateway serves them, never the bundle.

## Status log

- 2026-11-26: opened and accepted with PR #13 (Study 0017; PRD 0002, chunks 70 and 71).
- 2026-12-08: the same rule holds for the data a public gateway answers (issue 1292). Unauthenticated `GET /api/v1/settings` listed server paths (lake.dir, p2p.dir, tasks.path, debug.path, runs.path, lake.webhook.secret_file), the listen address and the names of the files, variables and commands that hold tokens. `internal/hidden.OnPublic` is now the one rule for what a public gateway blanks for a caller who is not an admin; `GetInfo` (protocol.listen) and the settings list both call it. A settings row stays, its values blank and `locked_reason` "hidden on a public server"; an admin with sign-in on still sees the values. `scripts/public-safety.sh` fetches `/api/v1/settings` and fails on an absolute path or a listen address. Packages changed: src/internal/hidden, src/settings, src/base, cli.
- 2026-12-08: only a network-wide admin sees the hidden values (issue 1294, found in the review of #1293). The settings admin check read the caller's held grants, which include repository-scoped roles, so an admin of one repository saw server paths on a public gateway. `cli.adminFrom` now builds the check on `identity.Service.Standing` (admin network-wide) and requires a signed-in person, because Standing reports admin with no person when identity is off, which must not count on a public gateway. No change to the identity package. Test: `TestSettingsAdminIsNetworkWideOnly` (network admin, repository-scoped admin, identity off, no session). Packages changed: cli.

## 2026-12-22: a public server may have identity on (invite links on the demo)

Diagram: art-a4c8a9a06f69c46620cc

- Found: the sign-in gate (`ui/app/src/views/signin.tsx`) took `GetInfo.public` as "no identity service" and never read the session. The public demo has identity on (`identity/session` answers 401 "sign in first"), so every invite link showed "This gateway has no sign-in" and testers could not accept an invite in the browser. The server side already allows both (`identity.Service.Public` throttles sign-in steps and opens only the read surface).
- Decided: "public" still comes only from `GetInfo.public` and still keeps the private values out, but it no longer decides identity. The gate reads the session once on a public server too: 404 or unimplemented is off, a session is signed in, and a 401 is "identity on, no session". On a public server a 401 does not put a sign-in wall in front of the public surface (anyone may read it); only `/invite` shows the invite page. Identity off on a public server still shows the plain no-sign-in page on `/invite`.
- Other places checked: the other `info.public` uses in ui/app (about, tasks, settings, debugger, networks, notifications) are about what the server shows, not about identity; `showSignInOff` keeps saying nothing on a public server. In src the `Public` flag only throttles and limits reads. No duplicate to fold.
- Proof: gate tests for public with no identity (404), public with identity on (401, plain page, `/invite#TOKEN`, bare `/invite`).

