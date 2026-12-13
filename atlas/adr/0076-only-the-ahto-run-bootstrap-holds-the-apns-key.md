---
kind: adr
number: 76
title: Only the Ahto-run bootstrap holds the APNs key
status: proposed
date: 2026-12-13
public: false
summary: "The APNs token-auth key of the team that signs the ahto iPhone app lives only on the Ahto-run bootstrap, placed there by the owner. Gateways and user-run bootstraps never hold it; a user-run bootstrap may forward sealed wakes to the Ahto bootstrap when its user turns that on."
---

RFC 0048. Drafted by the mobile session on 2026-12-11, revised 2026-12-13.

## Context

APNs accepts a push only from a provider holding a key of the Apple developer team that signs the
app. Whoever holds it can push to every install of the app, so it cannot ship inside the app, a
gateway or a user-run bootstrap. It was decided on 2026-12-11 that the ahto bootstrap nodes send the
wake push, and narrowed the same day in review to the Ahto-run bootstrap only.

## Decision

- The key, its key id and the team id live only on the Ahto-run bootstrap, read from
  `AHTO_APNS_KEY_FILE`, `AHTO_APNS_KEY_ID` and `AHTO_APNS_TEAM_ID`.
- The owner places and rotates them. No agent reads, writes, rotates or copies them.
- A user-run bootstrap holds no APNs key. It forwards sealed `Wake` messages to the Ahto bootstrap
  only with `push.forward_to_ahto: true`, default false.
- Pushes carry no readable content (RFC 0048), so holding the key gives the power to wake, not to
  read.

## Alternatives rejected

- Key on every gateway: any member machine could push to every install.
- A separate push service outside ahto: a second system to run and secure, for one small protocol
  the bootstrap can carry.

## Consequences

- Push depends on the Ahto bootstrap being up; without it the phone syncs when opened.
- A user who wants no Ahto-run service at all builds the app under their own Apple team and runs
  their own bootstrap with their own key (documented later).
- Tests: the bootstrap refuses to start the push protocol without all three variables and answers
  `refused{push_disabled}`; no code path logs or returns the key.
