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

## Follow-up: the live check of 455207c (2026-11-29)

Asked: after the ahto session deployed 455207c (`v0.1.1-3-g455207c`) to the demo on 2026-11-29, run the
`ahto-public-safety` check on the live page.

Found:

- **Nothing private.** The page, its main bundle and the chunks it loads (128 files) were fetched and
  searched: no `0x19`, `pages.dev`, `ahto-site` or `peerd`, and no server address.
- **About and Settings in headless Chromium** (Playwright's image in Docker), at 1440 px:
  - no update button and no `/base/update` request;
  - no off-site link;
  - 0 emails and 0 addresses on the page;
  - every request stayed on `demo.ahto.dev`, and there were 0 console errors.
- **Two things read wrong to a visitor**, though neither leaked anything:
  - **The address.** "Reachable at" showed `http://` with nothing after it, because a public server
    empties `listen` in `GetInfo` (ADR 0005).
  - **The warning.** Settings opened with "Needs attention": the gateway takes calls from other machines
    over plain HTTP. A public server is open and read-only on purpose, and its visitor cannot change its
    config.
  - The About pane's blurb also said "this Mac" on a server.

Built (UI only):

- `about.tsx`: when `listen` is empty, the address reads "Not shown on a public server".
- `settings.tsx`: the plain-HTTP need is left out when `GetInfo.public` is true. A private gateway with
  `allow_remote` on and TLS off still gets it.
- `settings-data.ts`: the About blurb says "What is running here, and whether it is healthy."

Tested, 2026-11-29:

- `pnpm typecheck` passes, and `node --test` passes 333 of 333.
- Headless Chromium in Docker, against three local gateways:
  - **public, with `allow_remote` on:** the address reads "Not shown on a public server". No warning, no
    update button, no `/base/update` request, 0 emails.
  - **private, with `allow_remote` off:** the address is `http://127.0.0.1:9190`, and the update button is
    there.
  - **private, with `allow_remote` on:** the warning shows, as before.
  - 0 console errors on all three.

## 2026-12-01: a real person's name in a code comment

- **Found:** the public-safety sweep found a real person's full name in two UI files: the doc comment on `initials` in `ui/app/src/format.ts`, and the matching test in `ui/app/test/format.test.ts`. The repository is public, so the name shipped with the source. Neither file puts the name on a page.
- **Decided:** examples in source and tests use a well-known historical name, never a real contributor's.
- **Built:** both files use "Ada Lovelace", which is "AL". A search of `ui/app`, `src`, `docs` and `README.md` finds no other copy.
- **Tested:** `node --test test/format.test.ts` passes 10 of 10.

## 2026-12-01: every hit gets a verdict and a reason

- **Asked:** the public-safety check flagged the `sk-ant-…` placeholder of the Anthropic key field (PR #183) in the demo bundle `index-CGtUwRVr.js`, and failed. The owner asked for false positives to be handled sensibly: a real problem prints `HIT <check>: <file> <masked excerpt>` and fails the run; a likely false positive prints `ok? <check>: <file> <masked excerpt> (dismissed: <reason>)`, stays visible and does not fail it. The check should live in the repository, with no private string in it.
- **Found**, reading the check and the code on 2026-12-01:
  - The check was a local shell script outside the repository. Its secret regexes were a weaker copy of `src/secscan`'s rules: `sk-ant-[A-Za-z0-9_-]{20,}` matched the minified placeholder's neighbours, and it had no entropy floor or placeholder test. secscan already had both (`Entropy`, `placeholder`), but its `Scan` only returns kept secrets, so it could not say why it dropped one.
  - Its IPv4 allow list was a hand-written copy of the special ranges that `src/egress` already keeps for the egress gate (`blocked`, with a name per range).
  - It held the private patterns (the owner-name check, the private repository names, the old private id) inline, so it could not be committed.
  - The emails it found were printed masked as `x`, which hid which check matched and why.
- **Decided:**
  - The classification is Go, in secscan, so the published-page check, the lake's code scan (`src/query/codescan.go`), run logs and the agent sandbox share one set of rules. secscan gains `Candidates`, which reports each rule's matches with the reason a match was dropped, and `Public`, the published-page checks: home paths, IPv4 addresses, emails and the docs' `private:start` markers. Neither lets a secret leave the package: an excerpt is the first six characters and `…`.
  - A secret's prefix (`sk-ant-`, `ghp_`, `AKIA`, `xoxb-` and the others) with no rule match is still reported: dismissed when it is the prefix alone, a placeholder, repeated characters, under 20 characters or low entropy, and a `HIT` when 20 or more random characters follow, so a key the exact shapes miss is still caught.
  - Addresses are dismissed through `egress.Special`, the egress gate's own table: documentation, loopback, this network, reserved, multicast, benchmarking, protocol assignments and 6to4 relay. Private, shared and link-local addresses stay `HIT`s, because on a public page they point at someone's network.
  - Emails are dismissed when already masked, at an example domain, a GitHub noreply address, a `git@` remote, or a package version such as `react@18.2.0.js`.
  - The private patterns are a local file of `label<TAB>regex` lines (`AHTO_PUBLIC_SAFETY_PATTERNS`, else `~/.config/ahto/public-safety.patterns`), never committed; a match prints its label only, and a bad regex error names the line, not the expression.
  - In text, a dismissal repeated in one file is one line with "and N more in this file"; each `HIT` keeps its own line. The live run had 148 loopback lines before this.
  - Only "…" and "..." are new placeholder marks for `Scan` and `Redact`; nothing else they find changes.
- **Built:**
  - `src/secscan/candidates.go` (`Candidate`, `Candidates`), `src/secscan/public.go` (`Public`), a `prefix` per secret rule and `dismissal` in `secscan.go`; `egress.Special` in `src/egress/public.go`.
  - `ahto security scan [--public] [--patterns <file>] <path...>` in `cli/security_scan.go`: text, json, jsonl or csv, exit 1 on a `HIT`, local only (no lake), listed in PRD 0007's local-only row and in `docs/security.md`.
  - `scripts/public-safety.sh` (`mise run public-safety`): fetches each site's page, its scripts and styles, the sitemap's pages, robots.txt, the llms files and the demo's repositories API, read-only, and runs `ahto security scan --public --patterns` over them. Exit 0 clean, 1 on a `HIT`, 2 when it cannot check (no patterns file, an `ahto` without `security scan`, a site that does not answer).
  - Not folded: `src/query/workbench.go` has its own email pattern for hiding emails in query results. It hides rather than classifies, and `query` imports `secscan`, so sharing it would need a third package; left as is.
- **Proof, 2026-12-01:**
  - `go test` with `-tags=duckdb_arrow` passes for `src/secscan`, `src/egress` and `cli`. The fixtures hold a real-shaped fake key (`HIT`), `sk-ant-…` (`ok?`, placeholder), `sk-ant-...` and the bare prefix, low-entropy `ghp_` bodies, an AWS key id with no secret near it, a documentation and a loopback address, private and public addresses, a version number, a masked and an unmasked email, an example domain, a `git@` remote, `/Users/you` and a real-looking home path, a private marker and a private pattern. Every line is checked, and no fixture secret, name or address appears in the output.
  - `golangci-lint run ./...`: 0 issues.
  - The script against a local fixture site: the fake key, the unmasked email and the home path are 3 `HIT`s, exit 1; the placeholder, the documentation address and the masked email are `ok?`; with only those, exit 0; with no patterns file, exit 2.
  - The script against the live sites (demo: 37 files with 25 sitemap pages; ahto.dev: 7 files), with the local patterns file: 0 `HIT`, exit 0. The PR #183 placeholder now reads `ok? anthropic-key: index-CGtUwRVr.js:60 sk-ant… (dismissed: placeholder "…")`. The rest are loopback and documentation addresses in the docs pages, `/Users/you` and `/home/you`, a `git@github.com` remote, and `0.0.0.0`.
