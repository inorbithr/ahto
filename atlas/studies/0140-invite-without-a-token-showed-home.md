---
kind: study
number: 140
title: /invite without a token showed Home instead of asking for the invite
status: built
date: 2026-12-21
public: true
summary: "The gate showed the invite page only when a 43-character token was in the address; with none, /invite fell through to the app. It now shows the invite page in a needs-its-invite state with one paste field."
---

# What was asked

Diagram: art-f366a2b758c403b126e9

`/invite` with no token, or a malformed one, must stay on the invite page and ask for the invite (PRD 0017, RFC 0059 section 15).

# What was found

- `ui/app/src/identity.ts` `isInviteHash` is true for pathname `/invite`, so the router and nav skip it, but `inviteFromHash` reads only `#TOKEN` or `#invite=TOKEN` of 43 base64url characters.
- `ui/app/src/views/signin.tsx` `IdentityGate` rendered `InvitePage` only `state.kind === "signin" && invite`; with no token it rendered the sign-in page, or the children (Home) when the gateway had no identity service (observed on the live demo, 2026-12-21).

# What was decided

One view. `InvitePage` takes `token: string | null`; null renders the needs-its-invite state ("This link is missing its invite", "Open the full link you were sent, or paste it here.", one field). A paste is read by `inviteFromPaste` (full link, `#TOKEN` or bare token, same regex as `inviteFromHash`); a good one goes to the gate, which shows `InvitePage` for it and peeks as before. A bad one says so. Used, expired and withdrawn states are unchanged. With sign-in off, `/invite` and `/invite#TOKEN` both show the same plain "This gateway has no sign-in" page with "Go to the start page"; no sign-in state is made up for a pasted token. The paste error shows on paste, blur or at 43 characters, not per keystroke. A signed-in person on `/invite` is not stopped.

# What was built

`identity.ts` (`inviteFromPaste`), `views/signin.tsx` (gate branch, `InvitePage` null token), tests in `test/identity.test.ts` and `test/outage.test.ts`. Seen in headless Chrome against the Vite dev server with the gateway's identity routes stubbed (390 and 1280 wide, light and dark); not seen on the real demo.
