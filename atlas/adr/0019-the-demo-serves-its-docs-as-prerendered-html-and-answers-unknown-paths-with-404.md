---
kind: adr
number: 19
title: The demo serves its docs as prerendered HTML and answers unknown paths with 404
status: accepted
date: 2026-11-30
public: false
summary: "The docs search engines index live on demo.ahto.dev, written by the UI build as one HTML file per page next to the app (src/seo.ts), not as a second docs site on ahto.dev. The demo's Caddy stops sending every path to the app: an unknown path or a .html address is a 404 with its own page."
---

## Context

PRD 0003 put the docs in the app at `/docs` and planned static HTML docs on ahto.dev "later", for search. On
2026-11-30 the owner asked for the demo to be production-ready and in a sitemap before the first sitemap
submission. The demo answered every path with the empty app page and a 200 (RFC 0025, Found).

## Decision

- The demo's own build writes each docs page as HTML, from the same pages the app shows (`src/seo.ts`). The
  canonical address of a docs page is `https://demo.ahto.dev/docs/<slug>`.
- ahto.dev keeps linking to the demo's docs and does not copy them.
- The demo's Caddy serves a file that exists, the app at `/`, a docs page by its slug, and a 404 page for
  everything else. A `.html` address is a 404 so each page has one address.

## Why

- One copy of the text, one build, and the page a person reads is the page a search engine reads.
- A second site would need its own Markdown rendering, nav and deploy, and would drift from the app's docs.
- A soft 404 (every path answering 200) wastes crawl budget and gets reported in Search Console.

## Consequences

- The demo's Caddyfile changes reach the server only when `scripts/demo-server.sh` runs again (study 0007).
- The app's script still starts on these pages and replaces the HTML: a small flash on load (RFC 0025).
- A link to a removed docs page is a 404, not the app's start page.
