---
kind: adr
number: 76
title: Only the Ahto-run bootstrap holds the APNs key
status: proposed
date: 2026-12-13
public: false
summary: "The APNs token-auth key of the team that signs the ahto iPhone app lives only on the Ahto-run push service host, placed there by the owner's own hand, never through CI or deploy tooling. Gateways and user-run bootstraps never hold it; a user-run bootstrap may forward sealed wakes when its user turns that on. Whoever holds the key and the device registry can push any visible text to every registered install; the owner revokes the key in Apple's portal and places a new one."
---

RFC 0048. Drafted by the mobile session on 2026-12-11, revised 2026-12-13, and revised again the
same day for the security review of #1643 (blast radius, revocation, custody).

## Context

APNs accepts a push only from a provider holding a key of the Apple developer team that signs the
app. Whoever holds it can push to every install of the app, so it cannot ship inside the app, a
gateway or a user-run bootstrap. It was decided on 2026-12-11 that the ahto bootstrap nodes send the
wake push, and narrowed the same day in review to the Ahto-run bootstrap only.

## Decision

- The key, its key id and the team id live only on the Ahto-run push service host (beside the
  Ahto-run bootstrap, outside every network), read from `AHTO_APNS_KEY_FILE`, `AHTO_APNS_KEY_ID`
  and `AHTO_APNS_TEAM_ID`.
- The owner places and rotates them. The key file reaches the host by the owner's own hand, file
  mode 0400, owned by the service's user. CI, images, deploy tooling and any secrets store an agent
  can read never carry it. No agent reads, writes, rotates or copies them.
- A user-run bootstrap holds no APNs key. It forwards sealed `Wake` messages to the Ahto bootstrap
  only with `push.forward_to_ahto: true`, default false.
- Pushes carry no readable content (RFC 0048), so holding the key gives the power to wake, not to
  read cards. It does give the power to show text: see "Blast radius".

## Blast radius

- **The key alone** can send any visible notification, with any text, to any install of the app
  whose APNs token the holder knows. Tokens are known only to Apple, the app and the service's
  registry, so the key alone reaches few phones.
- **The key and the registry together** (they are on the same host) can send any visible text to
  every registered install. It cannot read cards, answer items, or act on a phone: cards are sealed
  to each phone, a card not signed by a waker the phone listed keeps the fixed text, and the phone
  never acts on a notification (RFC 0048). A false text can still mislead a person into opening the
  app; the app shows only what the Mac sends over the phone link.
- **Host operator access** therefore equals this power. Who has a shell on the host is an owner
  question (RFC 0048, open question 5).

## Revocation

1. The owner revokes the key in Apple's developer portal (Certificates, Identifiers and Profiles,
   Keys). From then on APNs refuses it; push stops, phones sync on open.
2. The owner stops the push service, removes the old file, and places a new key file and key id by
   hand.
3. If the host itself was taken over, the owner also rotates the service's identity key and clears
   the registry; every phone registers again on its next open with a new install secret.
4. The project records the event in a study: when, what was exposed, which steps ran.

## Alternatives rejected

- Key on every gateway: any member machine could push to every install.
- A separate push service outside ahto: a second system to run and secure, for one small protocol
  the bootstrap can carry.

## Consequences

- Push depends on the Ahto bootstrap being up; without it the phone syncs when opened.
- A user who wants no Ahto-run service at all builds the app under their own Apple team and runs
  their own bootstrap with their own key (documented later).
- Key custody (who keeps the file and its one backup) and host operator access are owner questions
  in RFC 0048.
- Tests: the service refuses to start the push protocol without all three variables and answers
  `refused{push_disabled}`; no code path logs or returns the key; the release and deploy workflows
  contain no reference to `AHTO_APNS_KEY_FILE`'s contents (a CI check fails on a key in a workflow
  or image).
