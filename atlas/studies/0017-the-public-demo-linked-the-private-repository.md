---
kind: study
number: 17
title: The public demo linked the private repository
status: done
date: 2026-11-26
public: false
summary: "The public demo's About page linked the private repository and shipped its URL in the JS bundle, and it offered an update check the public server refuses; both are gone from the UI (PR #13)."
---

## The question

Why did the public demo show and ship a link to the private repository, and why did its About page offer an update check that a public server refuses?

## What we believed

That public mode hid everything private. It did on the server side: `GetInfo` empties `listen` (RFC 0002, addition of 2026-11-25), and since e6186c4 the server refuses `GET /v1/base/update` with 403. But the UI had its own copy of private facts.

## Method

Read on 2026-11-26:
- the live demo page, its main bundle and both of its chunks;
- `ui/app/src/views/about.tsx` at a48f593;
- the gateway's answers for `/v1/base/info` and `/v1/base/update` on the demo.

Then I ran the fix in headless Chrome, twice:
- on a local Vite against the demo API (public);
- against a private stand-in gateway (`public: false`).

## Result

- **The link.** `about.tsx` had a `REPO` constant, the GitHub URL of the private repository, which the "Links and licences" card used. A constant is compiled into the bundle, so the URL shipped to every visitor no matter what the page rendered.
- **The update check.** About ran the update check on every open and always showed "Check for updates". On the public server, that request gets a 403.
- **The cause.** The UI made both choices on its own and never asked the server whether it was public. `GetInfo` already said so: `public: true`.
- **The fix, PR #13.**
  - The `REPO` constant and the link are gone. The card is now "Docs and licences", in plain text.
  - About waits for `GetInfo`. When `public` is true it sends no update request, hides the button, and says the server is public and read-only.
- **Tested.**
  - tsc 0; 259/259 UI tests.
  - Headless Chrome against the demo API (public): no button, no `/base/update` request, and no `0x19` in the page.
  - Against the private stand-in: one update check, and "Up to date".
  - A clean build of ec2c38a: 61 files, with no `0x19`, preview links or emails.
  - The live demo after the owner's UI deploy at about 10:00 UTC: the bundle and its 2 chunks are clean.

## What it means

- Hiding something behind a public-mode check isn't enough when its value is compiled into the bundle. A private value must never be in UI source at all.
- Whether a server is public is read from `GetInfo.public` and nowhere else.
- ADR 0005 records both rules.
- PRD 0002, chunks 70 and 71, describes the change.
