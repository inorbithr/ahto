---
kind: study
number: 20
title: The README and docs overhaul
status: done
date: 2026-11-26
public: false
summary: "The README was 375 lines and partly out of date; it is now a 124-line welcome with screenshots from ahto.dev, and the detail sits in eleven pages under docs/, which the web app also serves as its docs."
---

## What was asked

The owner, 2026-11-26: check every Markdown file, clean it, bring it in line with
production, make the README much smaller and welcoming, with images from the site, and put
the full documentation under `docs/`.

## What was found (2026-11-26)

- `README.md` was 375 lines: install, every command, the config file, the gateway, the
  lake, parsing and development, all in one page. Several parts no longer matched the code.
  - The parse and inspect help listed only some of the parsed languages; the code parses Go
    and sixteen tree-sitter languages, Noir with `-tags noir`.
  - The global flags and some security descriptions differed from `cli/` and `src/`.
- `README.md` and `docs/*.md` are not only GitHub pages. `ui/app/src/docs-data.ts` builds the
  web app's docs from them:
  - the README intro is the overview, each README `##` section a guide page, each docs file
    a reference page;
  - lines between `<!-- private:start -->` and `<!-- private:end -->` are dropped, and a kept
    line naming the repository or a `pages.dev` host fails the build;
  - images become their alt text, and two pages at one address fail the build.
- `SECURITY.md` still had a `CHANGE-ME` contact. `IO.md` described the starter template.
- The atlas starters (PRD 0001, ADR 0001, study 0001) still held the `iohr project init`
  stub text.
- `docs/adapters.md` matched the code (checked against `src/adapters/duckdb`, `mise.toml`,
  `compose.yaml` and `migrations/`), so it was left as it was.

## What was decided and why

- The README welcomes and points onwards: what ahto is, the tagline and promises from
  ahto.dev, the live demo, a quick start, what you get, languages, and a table of the docs
  pages. Everything else moves to `docs/`.
- Pictures and raw HTML in the README sit inside private blocks. They show on GitHub, and
  the web app, which would only keep their alt text, never sees them. The clone URL stays
  private for the same reason.
- README section names (Quick start, What you get, Languages, Licence) differ from every
  docs page name, so no two pages share an address.
- Screenshots are copies of ahto.dev's light and dark images, as WebP under
  `docs/images/` (860 KB in all), shown with `<picture>` so each theme gets its own.
- The atlas starters were filled in or marked superseded rather than deleted, so their
  numbers and Decisions ids stay valid.

## What was built

- `README.md`: 375 to 124 lines.
- New docs pages: `getting-started`, `querying`, `parsing`, `private-repositories`,
  `lake`, `configuration`, `commands`, `security`. Updated: `gateway`, `development`.
  Unchanged: `adapters`.
- `IO.md`, `SECURITY.md` (reports through the repository's security advisories) and
  `atlas/README.md` rewritten to match today.
- PRD 0001 (what ahto is for) and ADR 0001 (documents live in atlas) written and accepted;
  study 0001 marked superseded by studies 0005 and 0008.
- The parse and inspect help name every parsed language (`cli/parse.go`, `cli/inspect.go`).
- The skills `ahto-ship-change` and `ahto-public-safety` say how the README and docs feed
  the web app and how to keep them public-safe.

## Proof

- `node --test test/docs-data.test.ts` in `ui/app`: 7 of 7 pass.
- The private-block and leak rules of `docs-data.ts`, run over the new files: markers
  balanced, no kept line names the repository or `pages.dev`.
- Greps for emails, IP addresses, home paths and `pages.dev` over every changed file: none
  (only `git@github.com` as SSH syntax, and the skill that names the rule).
- `go vet` and `go test` for `cli`, `src/source` and `src/lake`, with the default
  `-tags=duckdb_arrow`: pass.

## Not done

- The web app's docs page order still comes from `REFERENCE` in `docs-data.ts`
  (`gateway`, `adapters`, `development` first). The UI session owns that file; the order
  that reads best for a new user was sent to it.
