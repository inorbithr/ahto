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

# Follow-up, 2026-12-22: a link the gateway does not know

Diagram: art-e3e508a057bdb8e5941f (artifacts/diagrams/invite-page-a-link-the-gateway-does-not-know.json)

**Asked.** An unknown link must show a closed message and no passkey button, and the button must not be pressable before the gateway has answered.

**Found (2026-12-22, code at 1cb46848).** `InvitePage` in `ui/app/src/views/signin.tsx` ignored every error of `PeekInvite`. A well-formed token the gateway does not know (a mistyped or cut link) therefore looked like a good invite: "You're invited", with a working "Create passkey" button, and the refusal came only after the person had made a passkey. The button was also on while the peek was still running. The server was right: `src/identity/invites.go` answers one NOT_FOUND for unknown and malformed tokens alike.

**Decided.** The page keeps how the peek ended: pending, unknown or settled. Only the gateway's own `not_found` closes the page. A network error, a rate limit or a gateway without the route still allows joining, since the accept call checks the token again; closing on those would lock out people with a good link. The peek is a POST and has no time limit of its own, so the page waits at most ten seconds before it turns the button on; an answer that comes later still applies, and can still close the page.

**Built.** `views/signin.tsx` (the `asked` state, the closed text, the heading, the ten second limit) and one test with nine cases in `test/outage.test.ts`: good, needs a code, unknown, used, expired, revoked, network error, rate limit, no such route; each runs with the answer before and after the limit. UI suite: 913 pass, 0 fail, 1 skipped. No server change. Not seen on the real demo yet.
