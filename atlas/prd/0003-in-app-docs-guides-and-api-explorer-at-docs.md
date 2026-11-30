---
kind: prd
number: 3
title: In-app docs, guides and API explorer at /docs
status: accepted
date: 2026-11-26
public: false
summary: "Every ahto build serves its own docs at /docs: the README and docs/*.md as guides and reference, an API explorer that sends real requests to the gateway it runs next to, and llms.txt plus Markdown pages for agents."
---

## Asked

The owner, 2026-11-26: serve something like developers.inorbit.hr on demo.ahto.dev/docs, so that people can
(a) read the docs, (b) follow the guides, and (c) use an explorer that sends a request and shows the response.
It has to work locally too, without going to ahto.dev, and agents need the full docs locally. Change ahto.dev
first, then build the UI. The owner also asked whether this is good for SEO.

## Problem

The docs were in the repository's README and `docs/*.md`, which people outside the repository can't read. The
API had only `openapi.json` and the gateway's `/agent` page, with no way to try a call from the app. Someone running
ahto locally, or an agent working beside it, had to read source files to learn the API.

## Users

- People trying the public demo who want to know what it does and how to call it.
- People running ahto on their own machine who need the guide for the build they have.
- Agents that need the whole API and the guides as text.

## Goals

- `/docs` on every build (demo and local) shows the guides and reference from the README and `docs/*.md` of that build.
- `/docs/api` lists every operation from the gateway's `openapi.json`. Each operation page has a form, a Send button,
  the answer (JSON, a Problem or an SSE stream), and the same call as curl, fetch, Go and JSON-RPC.
- Calls the gateway refuses (`info.denied_rpcs`, read-only mode) can't be sent, and the page says why.
- Agents get `/llms.txt`, `/llms-full.txt` and `/docs/<page>.md`.
- Nothing private reaches the public pages: no private blocks, no private repository name, no emails.

## Found

- developers.inorbit.hr (read 2026-11-26) is the owner's model: guides next to a reference where each operation
  can be tried from the page.
- The gateway already writes `openapi.json` with `servers: [{url: "/api"}]` and an `x-rpc` name per operation
  (`src/protocol/openapi.go`). It leaves out the rpcs the deployment denies; on the demo that is 8 rpcs
  (function Add, Call and Remove; security SyncAdvisories; source AddRepository, RemoveRepository, SetSyncSchedule
  and SyncRepository). The demo lists 48 operations across base, function, security, settings and source
  (checked against https://demo.ahto.dev/api on 2026-11-26).
- `/api/v1/base/info` returns `denied_rpcs`, which the app already reads to hide refused actions.
- The README marks lines that name the private repository with `<!-- private:start -->` and `<!-- private:end -->`
  (commit 1e9f2bc, 2026-11-26).
- The demo's Caddy answers every unknown path with `index.html` (`try_files {path} /index.html` in
  `scripts/demo-server.sh`). Caddy 2.6.2 on a local copy of that block served `/docs`, `/docs/` and `/docs/install/` as
  the app, but sent `.md` files with no Content-Type, and served a missing `.md` as `index.html` with 200.
- SEO: a page that is built in JavaScript on the demo is a weak signal for search engines. Static HTML at
  ahto.dev/docs, built from the same Markdown, would index better.

## Decisions

- The docs live at real paths (`/docs/...`) rather than in the app's hash routes, so a link, a search engine and
  an agent all see one address per page (`src/nav.ts`).
- Pages are built from the repository's own Markdown when the build runs (`ui/app/vite.config.ts`, `src/docs-data.ts`): the README
  becomes the overview plus one guide per section, and each `docs/*.md` becomes a reference page. There is no
  second copy of the text to keep current.
- Private blocks are stripped when the build runs. A marker that isn't on a line of its own, nests or isn't closed fails
  the build, and so does a kept line that names `0x19/` or `*.pages.dev`.
- The explorer reads the live `openapi.json`, so it always matches the gateway it runs next to. It calls the API
  from the page, on the same origin.
- SEO: keep `/docs` in the app for people using the app, and add static HTML docs on ahto.dev/docs later, built
  from the same Markdown. Agents use llms.txt and `/api/agent`.
- SEO, changed 2026-11-30 (RFC 0025): the static HTML is written on the demo itself, not on ahto.dev. Each docs
  page is built as its own HTML file with its head and text, next to the app, which takes over when it starts.
  demo.ahto.dev has a sitemap, robots.txt and a real 404, and the links between docs pages work again.
- ahto.dev links to the docs from the nav, the command cards, the call to action and the footer
  (PR #6 in the site's repository, merged). Deploy it only once the demo serves `/docs`.

## Built

- `ui/app/src/docs-data.ts`: splits the README and docs into pages, strips private blocks and checks them,
  rewrites links between pages, and writes llms.txt and llms-full.txt. Tests: `test/docs-data.test.ts`.
- `ui/app/vite.config.ts`: builds the Markdown pages and the llms files, and serves them from the dev server.
- `ui/app/src/openapi.ts`: operations from the spec, with their REST, rpc, JSON-RPC, MCP and gRPC names; URL and body
  building; and the four code samples. An unfilled path parameter stays as `{name}` in a sample.
  Tests: `test/openapi.test.ts`.
- `ui/app/src/views/docs.tsx`: the docs page, with a sidebar, search, guides and reference, previous and next
  links, and a link to each page's Markdown.
- `ui/app/src/views/docs-api.tsx`: the API index and the operation pages. Each has a form built from the schema,
  Send and Stop (Cmd+Enter sends), and the answer as status, time, size, a Problem box, JSON or SSE events
  (up to 500).
- `ui/app/src/nav.ts`: path routing for `/docs`. The top bar has a Docs button, and the About page's "Ways in" card
  links to the explorer.

Checked on 2026-11-26 against the public demo API:
- tsc is clean, 272 of 272 tests pass, and `vite build` works.
- Ping returned 200, a Watch stream gave 3 events and end, RunQuery showed a 400 Problem, and function/Get was
  held with "Fill in name."
- Pages were viewed in light and dark, at 1440 and 390 wide, with no horizontal scroll.
- The only email-like string is the sample remote `git@github.com:org/repo.git`.

## Out of scope

- Static HTML docs on ahto.dev/docs: not needed, the demo serves them (RFC 0025).
- Signing in or sending keys from the explorer: it calls the gateway as the page does.
- Docs for versions other than the one being served.

## Open

- The README's Install section ended at "Build it from source:" once the private block was stripped. The backend session
  added public `mise install`, `mise run build` and `ahto doctor` lines (its commit after 16fba1e). The fix is live on
  the demo; on 2026-11-26 the commit was waiting to be pushed to main.
- Caddy: `/docs/*.md` already goes out as `text/markdown` (the demo's Caddy types `.md` by itself). The 404 for a missing
  `/docs/*.md` or llms file is not live yet: on 2026-11-26 `/docs/nope.md` still returned `index.html` with 200. The backend
  session owns the server change.

## Success

- Every operation in the demo's `openapi.json` (48 on 2026-11-26) has a page at `/docs/api/...`, and each one that
  is allowed can be sent from it.
- Zero private strings in `dist/` (the `ahto-public-safety` greps) on every deploy.

## Status log

- 2026-11-26: opened with `iohr atlas new`.
- 2026-11-26: built and previewed. The site's PR #6 merged; the UI PR is open.
- 2026-11-26: UI PR #16 merged (16fba1e). The backend session deployed the demo with `UI=1` and deployed ahto.dev. Checked
  live on https://demo.ahto.dev:
  - `/docs`, `/docs/`, `/docs/api`, `/docs/install/` and `/docs/api/base/Ping` serve the app.
  - In headless Chrome, Send on Ping answered 200 in 115 ms. There was no horizontal scroll at 1440 or 390, in light
    or dark.
  - `/llms.txt` and `/llms-full.txt` are `text/plain`, and `/docs/install.md` is `text/markdown`.
  - The public-safety greps over the page, all 59 JS chunks and the served Markdown found no `0x19`, no `pages.dev`
    and no emails. The only matches were the sample `git@github.com:org/repo.git` and `/Users/you/...`.
  - ahto.dev links to `/docs`, `/docs/api`, `/docs/first-crawl` and `/docs/asking-questions` on the demo.
  - Still open: the 404 for a missing `.md` (see Open).

The explorer lists every method of the protos and marks the ones a gateway will not run: atlas/rfc/0026.

## 2026-11-30: README rewrite and docs grouped by task

**Asked** (owner): "Ahto's main README.md is outdated based on all the things and docs ... see what you are actually
writing and if text actually makes sense and on categories in the docs sort things better, it's bunch of pages but they
are not separated by the category efficiently."

**Found** (checked on 2026-11-30 against installed ahto v0.1.3, `ahto --help`, `ahto config` and a local `ahto serve`):

- The sidebar had two buckets, Guides and Reference (`ui/app/src/docs-data.ts`, `REFERENCE`/`START` lists), with 20
  pages in two long lists. A reader looking for "how do I sign in" or "how do I tune it" had no group to open.
- README claims out of date: the demo line gave a row count with no source; the new line states none (the figure in PRD 0001 is "2.19 billion rows in 34 tables", measured 2026-11-26); Quick start and What you get did not mention the
  API surfaces, agents, checks, the debugger or networking. The Languages table lived in `docs/parsing.md`.
- `docs/gateway.md` said there were two backends and `GetSyntax` took only `.go` files; a local serve shows 8 backends
  and 87 rpcs in `/readyz`, and `GetSyntax` reads any parsed language.
- `docs/agents.md` said the credential proxy had no use yet; `src/agent/cli.go` starts `egress.Start` when claude or
  codex run with `auth: api_key`. Workspace (RFC 0023) and runs (RFC 0024) are still unwired.
- `docs/development.md` listed `src/egress/` among the blocks with no command.

**Decided.** Seven task-based groups, one list (`LAYOUT` in `docs-data.ts`) that the sidebar, the `/docs` index, the
prerender's side nav and `llms.txt` all read, so they cannot drift. URLs do not change. A test fails when a README
section or docs file is missing from `LAYOUT`.

| Group | Pages |
|---|---|
| Start | overview, getting-started, quick-start, what-you-get, how-to |
| Use ahto | querying, parsing, languages, lake, commands |
| Agents and tools | agents, checks, debugger |
| API | the-api, gateway |
| Security and access | security, identity, private-repositories |
| Run and operate | configuration, networking, adapters |
| Project | development, licence |

**Built.** README rewritten (sections Quick start, What you get, The API, Languages, More, Licence); the Languages table
moved from `parsing.md` to the README and `parsing.md` links to it; the stale claims above fixed; the overview's "Read on"
cards are now one per group. Every page's description is 70 to 160 characters. `pnpm build` (with the NEVER_PUBLIC check)
and `pnpm test` (398 pass) were run in `ui/app`.
Review fixes (2026-11-30): `seo.ts` `sideNav` now orders groups by `GROUP_ORDER`; the README More table lists every page of
`LAYOUT` and a test fails when it drifts (`test/docs-data.test.ts`); `gateway.md` says `base` has six rpcs
(`proto/ahto/base/v1/base.proto`), identity adds a ninth backend and `debug.*` is denied when public or remote
(`cli/settings.go:129,161`); the README demo line says 34 tables (studies/0012). `pnpm build` and `pnpm test` (399 pass) ran.
`PAGE_ICON`/`GROUP_ICON` in `views/docs.tsx` stay hand-kept.
