---
kind: study
number: 54
title: The docs read in the order a reader needs, and the MCP page is checked against the registry
status: done
date: 2026-12-06
public: false
summary: "The Docs pages on the demo had two start guides (Getting started and Quick start), no page for the MCP server (its text sat in the middle of the gateway page), a nav that did not follow a reader, one stale command and several bare RFC numbers. There is now one start path, a docs/mcp.md page with a test that fails when it and the tool registry disagree, and a nav of Start, MCP and APIs, Core features, Configuration, Operations and Development."
---

## What was asked

Go through the Docs on the demo (`/docs`) after the many changes of the last weeks. The
owner found the guides confusing (Getting started and Quick start), could not find a page
on how the MCP server works, and could not find what the core features are and what each
does.

## What was found

Read on origin/main at 58d0cd5b and on the live demo, 2026-12-06.

- Two start guides. The README's Quick start and `docs/getting-started.md` both held the
  install, package-manager and Windows text; the README's agent list and the guide's list
  differed (neither named Grok Build). The demo showed both as pages.
- No MCP page. The MCP server was about 280 lines under "gateway" (`docs/gateway.md`, the
  tools, the default list, how answers are cut, prompts, transports, the write token).
  Nothing said in one place what the tool families are or what the 16 core tools do.
- Nav. Groups did not follow a reader (install, then configuration before the features).
- Stale: `docs/debugger.md` named `ahto debug logs`, which is not a command; the tool is
  `debug_list_logs`. `mise.toml` `mcp:add` omitted Grok Build.
- Bare RFC and ADR numbers in reader text in `agents`, `configuration`, `development`,
  `p2p` and `debugger`.
- Duplicates: install text (README and getting-started); `serve -b` and first-sync text
  (getting-started, `commands.md`, `security.md`); agent setup (getting-started, README,
  gateway); the MCP text (gateway only, but also pointed at from five other pages).
- Links: every README and `docs/*.md` link and anchor was checked with a script after the
  change; the build itself does not fail on an unresolvable link, it keeps only the text.
- The phone "horizontal menu" complaint did not reproduce: on the demo the docs menu is a
  vertical drawer, and the built pages have no horizontal overflow at 390 px
  (`scrollWidth` 390; code blocks scroll inside their box).

## What was decided

- One start path: `getting-started.md` (install, add a repository, open the web app,
  connect a coding agent, a first question). The README keeps its short block and points
  to it. `quick-start` is skipped as a page; `/docs/quick-start` still opens Getting
  started.
- The MCP content moves to `docs/mcp.md`, with a how-it-works section, the tool families,
  the 16 core tools and what each does, then the reference. `gateway.md` keeps a pointer.
- Nav (the single `LAYOUT` table in `ui/app/src/docs-data.ts`): Start, MCP and APIs, Core
  features, Configuration, Operations, Development.
- The MCP page is a contract: a test fails when it and the registry disagree, so the page
  cannot go stale unnoticed.

## What was built

- `docs/mcp.md` (new); `docs/getting-started.md` rewritten; `docs/gateway.md` trimmed;
  inbound links fixed in `agents`, `commands`, `development`, `how-to`, `identity`.
- `src/protocol/mcpviews.go`: `CoreToolNames()`.
- `cli/docs_test.go`: `TestMCPDocMatchesRegistry` checks that the core table equals
  `CoreToolNames`, that the page says "16 core tools", that the family table names the
  registry's groups, and that every `group_method` name on the page is a real tool. A
  mutation (drop a row) made it fail.
- `ui/app/src/docs-data.ts`, `ui/app/src/views/docs.tsx`, `ui/app/test/docs-data.test.ts`:
  new groups and order, old slug alias, README "More" table follows the layout (tested).
- Wording: RFC and ADR numbers linked; `ahto debug logs` replaced; Grok Build added to
  `mise.toml`.

## Not proven

The live demo shows the old pages until the next deploy. The MCP page was not run against
a running gateway (the gateway tool was unreachable in this session); its tool names are
checked against the registry built in the test, not against a live `tools/list`.
