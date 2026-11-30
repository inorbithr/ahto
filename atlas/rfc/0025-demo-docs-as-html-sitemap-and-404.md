---
kind: rfc
number: 25
title: The demo's docs as HTML, with a sitemap, robots.txt and a real 404
status: accepted
date: 2026-11-30
public: false
summary: "The UI build writes every docs page, the API explorer and a 404 page as their own HTML files, each with its title, description, canonical, preview tags and structured data, plus sitemap.xml and robots.txt for demo.ahto.dev (src/seo.ts). Caddy answers /docs/<slug> with its file, /docs/api/* with the explorer's, and anything unknown with a 404 instead of the app. Links between docs pages, plain text until now, are links again."
---

## Asked (2026-11-30)

The owner, after ahto.dev's own sitemap went in (ahto-site PR #18): "why is demo not in the sitemap ... we need
demo too, this needs to be production ready prior we go and submit the first sitemap". So demo.ahto.dev must be
something a search engine can read and index before either sitemap is sent to Google Search Console or Bing.

## Found (2026-11-30, origin/main 51c7ea9 and the live demo)

- Every address on the demo answered `index.html` with 200 (`try_files {path} /index.html` in
  `scripts/demo-server.sh`). `/docs/lake`, `/docs/nope` and `/anything` were the same empty page: one title
  ("ahto"), no description, no canonical, an empty `<div id="root">`. A crawler that does not run JavaScript saw no
  text at all, and one that does saw every unknown path as a real page (a soft 404).
- There was no sitemap.xml or robots.txt; both addresses answered the app.
- The links inside the docs text did not work. `views/docs.tsx` rendered pages through `<Markdown>` without a
  link resolver, so `renderMarkdown` dropped all 42 links between doc pages to plain text, on the live demo too.
  `docs-data.ts` already rewrote them to `/docs/<slug>`; only the resolver was missing.
- The docs and API explorer set the tab title only in JavaScript.
- PRD 0003 had planned static HTML docs on ahto.dev/docs "later". Writing them next to the app on the demo, from
  the same pages, needs no second site and no second copy of the text.

## Decided

- **One module writes what a crawler reads.** `ui/app/src/seo.ts` holds the heads (title, description,
  canonical, robots, icons, Open Graph, Twitter, JSON-LD) and the static page bodies. The same rules as ahto.dev
  (ahto-site, `src/seo`): titles of 60 characters or fewer, descriptions of 70 to 160, the JSON-LD's `<` escaped,
  and the product named by the same @ids (`https://ahto.dev/#software`, `#organization`) so the two sites read as
  one product. The preview image is ahto.dev's `og/ahto.png` (1200×630).
- **A file per page, built from `index.html`.** After Vite writes `index.html` (whose head now comes from
  `seo.ts` through a `<!-- seo: … -->` placeholder), the `ahto-docs` plugin writes `docs.html`,
  `docs/<slug>.html` for each page, `docs/api.html`, `404.html`, `sitemap.xml` and `robots.txt`. Each docs file
  has its own head and, inside `#root`, the page as plain HTML: the top bar, the grouped sidebar with the current
  page marked, the article and previous and next links. The app's script is kept, and `createRoot` replaces that
  HTML when it starts, so a person gets the app and a crawler gets the text. The 404 page has no app, no
  canonical, no structured data and `noindex`.
- **Descriptions** are a page's own first sentence when it is 70 characters or longer (cut at a word at 160),
  otherwise that sentence (or the title) followed by a fixed line about ahto. The overview has its own.
- **The sitemap** lists `/`, `/docs`, every docs page in the sidebar's order, and `/docs/api`. The explorer's
  operation pages are left out: they are forms over the live API and their text is the OpenAPI spec.
- **Caddy routes** (`scripts/demo-server.sh`, the last two handles):
  - `/docs` and `/docs/*`: `/docs/` redirects to `/docs` (308); a `.html` address is 404 (so there is one
    address per page); `/docs/api` and below get `docs/api.html`; `/docs/<slug>` gets `docs/<slug>.html` when it
    exists; anything else is 404.
  - Everything else: `/` is the app; a `.html` address other than `/index.html` is 404; a file that exists is
    served; anything else is 404 (no more fallback to the app).
  - `handle_errors 404` serves `404.html` with `Cache-Control: no-store` (error routes do not inherit the
    handle's headers, so it sets its own). The heredoc is unquoted, so the block holds no `$`.
- **Links in the docs**: `docLink` (`docs-data.ts`) is the resolver; `<Markdown>` takes an optional `link`
  and `views/docs.tsx` passes it. The same function renders the static pages, so the app and the HTML agree.
- **Titles**: `docTitle` in `docs-data.ts` is used by both the app (`document.title`) and `seo.ts`, and the
  group names (`GROUP_NAMES`) by both sidebars.

## Built (2026-11-30, branch feat/demo-seo)

- `ui/app/src/seo.ts` (new): heads, page bodies, `sitemap`, `robots`, `seoFiles`.
- `ui/app/vite.config.ts`: the placeholder in `transformIndexHtml` (the build fails if it is missing) and the
  files in `generateBundle` (order `post`, after `index.html` exists).
- `ui/app/index.html`: the title and icon link replaced by the placeholder.
- `ui/app/public/`: `favicon.ico` and `apple-touch-icon.png`, the same as ahto.dev's.
- `ui/app/src/docs-data.ts`: `GROUP_NAMES`, `docLink`, `docTitle`.
- `ui/app/src/markdown.tsx`, `ui/app/src/views/docs.tsx`: the link resolver and the shared title and group names.
- `ui/app/src/nav.ts`: the header comment says how the server answers `/docs` now.
- `scripts/demo-server.sh`: the routes above.
- `ui/app/test/seo.test.ts` (new, 8 tests) on the repository's real README and docs: the length rules and unique
  titles; descriptions and titles; escaping, canonical and JSON-LD types; the 404 page; every page written with
  links to every other and working links in the text; the sitemap and robots.txt; no private names; and, when
  `dist` exists, that the build wrote exactly what `seoFiles` gives.

### Checked (2026-11-30)

- `pnpm run build` is clean (tsc and Vite). `pnpm run test`: 387 of 387 pass. The build wrote 16 docs pages,
  `docs/api.html`, `404.html`, and a sitemap of 18 addresses.
- The Caddyfile from `demo-server.sh`, run with Caddy 2.11.8 over the built `dist` (the server runs 2.11.9),
  answered 19 of 19 addresses as intended: `/`, `/index.html`, `/docs`, `/docs/lake`, `/docs/api` and an
  operation page 200 with `no-cache`; `/docs/` 308; `/docs/lake.html`, `/docs.html`, `/docs/nope`, `/nope`,
  `/404.html` and `/assets/nope.js` 404 with `no-store` and the 404 page; `.md` as `text/markdown`;
  `sitemap.xml`, `robots.txt`, `llms.txt` and both icons 200.
- Screenshots in headless Chrome at 1440 wide: with the script removed the page shows the bar, sidebar and
  article; with it the app draws over it with the same page. At phone width headless Chrome lays out at 500 px
  at least, so the narrow check there is the app's own (PRD 0003, 390 wide), which replaces the HTML on load.

## Known limits

- **A flash on load.** `createRoot` throws the static HTML away and the app draws its own; on a slow device the
  page can blink once. Hydration would need the docs view rendered on the server; not worth it for now.
- **A local build carries the demo's canonical.** The Go binary embeds `ui/app/dist`, so `ahto serve` on a laptop
  serves pages whose canonical is `https://demo.ahto.dev/...`. That is harmless (nobody indexes a laptop) and
  points any copy at the public page.
- **The Caddyfile reaches the server by hand.** `deploy.sh` does not rewrite it (study 0007); the routes apply
  when `demo-server.sh` runs again with the `UI=1` deploy. Until then the old `try_files` keeps answering, which
  still serves the new files, just without the 404s.

## Not done

- Submitting the sitemaps of ahto.dev and demo.ahto.dev to Google Search Console and Bing: after this ships and is
  checked live without JavaScript.
- The docs pages the docs session is writing (networking, P2P, how-tos) join the sitemap by themselves; their
  titles and descriptions must pass `seo.test.ts`.
