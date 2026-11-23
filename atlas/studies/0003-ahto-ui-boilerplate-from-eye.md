---
kind: study
number: 3
title: ahto UI boilerplate from eye
status: done
date: 2026-11-23
public: false
summary: "ahto now has a UI in ui/app that copies eye's shell (Frame, sidebar with reorder and undo, Simple and Developer modes) with placeholder pages, started with `mise run ui:dev` or `mise run dev:all` and proxied to the gateway through /api."
---

## The question

The owner, 2026-11-23: "deeply research eye's ui and layout. We need to clone it and create clean boilerplate
that we can start via mise and stuff, we need to add it." eye is at `~/development/projects/eye`.

So: what is eye's UI shell, which parts of it are the shell and which are eye's own pages, and what is the
smallest faithful copy that runs in ahto through mise and talks to the gateway?

## What we believed

That eye's shell is mostly `@inorbithr/ui` (the sdk's Frame) with a little glue, and that the copy would be
a few files. It is more than that: the sidebar rows, the reorderable nav and Developer mode live in eye, not
in the sdk, so they had to be copied as files.

## Method

Read eye's `ui/app` on 2026-11-23 (in slices; `src/app.tsx` is 968 lines):

- `ui/app/package.json`, `pnpm-workspace.yaml`, `tsconfig.json`, `vite.config.ts`, `index.html`: the
  toolchain and the `@inorbithr/ui` pin, `github:inorbithr/sdk#92464e85&path:/ui`, resolved in eye's
  `pnpm-lock.yaml` to commit `92464e851c0b1b139db2ab382ca242e53222b982`.
- `src/main.tsx`: StrictMode, `NotificationsProvider` around `App`, the sdk's `ContextMenuHost`, the dark
  class following `prefers-color-scheme`.
- `src/app.tsx`: `useRoute` (a hash router, `#/<page>?query`, no library), `useSidebar` (the sdk's
  `parseFrame` kept in localStorage), the `PAGES` table with `fit` (self, wide, full), the `NAV` spec,
  `SIMPLE`, `DevSwitch`, `DevPill`, the Simple top bar (lines 622 to 772) and the Developer Frame (774 to 968).
- `src/sidebar.tsx`: ContextCard, Filter, moveFocus, SectionHeader, Row (drag, context menu, keyboard
  reorder), FooterButtons, StatusSwitch, UserCard. Its header says it is a copy of the Mac app's sidebar.
- `src/nav.tsx` and `src/nav-layout.ts`: the sidebar order (sections, pin, move, hide, undo note) and its
  pure layout functions; `test/nav-layout.test.ts` tests the latter.
- `src/devmode.ts` (from the Mac app's devmode.ts), `src/parts.tsx`, `src/pages.tsx` (ActionsSlot,
  useActions, useNow), `src/notifications.tsx` (one list, `count(page)`, NotifyBell), `src/format.ts`,
  `src/grid.ts` (`writeSafe`, `Store`), `src/local.ts`, `src/styles.css`.
- The sdk frame imports eye uses: `@inorbithr/ui/frame/frame`, `/frame/sidebar-frame`, `/frame/cn`,
  `/frame/context-menu`, `/frame/context-menu-core`, `/frame/tokens.css`.

Checked the gateway on 2026-11-23: it has no `/api` prefix (REST owns `/`), it accepts only a loopback
Host and Origin, and it answers `GET /healthz`, `GET /readyz`, `GET /v1/base/info` and
`GET /v1/base/services`. `gh repo view inorbithr/sdk` says PUBLIC, so a public clone of ahto can install
the pinned `@inorbithr/ui`. `gh repo view 0x19/ahto` says PRIVATE, although the brief called ahto public.

## Result

### What was copied

Into `ui/app/`, each file's header says where it came from:

| ahto file | from eye | changes |
|---|---|---|
| `package.json`, `pnpm-workspace.yaml`, `tsconfig.json`, `index.html` | same files | name `ahto-ui`, title `ahto`, tsconfig includes `test` and node types |
| `vite.config.ts` | same file | port 8081, strictPort, `/api` proxied to 127.0.0.1:8080 with the prefix removed, `changeOrigin` on |
| `pnpm-lock.yaml` | eye's lockfile, then pruned by `pnpm install` | pnpm cannot resolve the short commit `92464e85` from a fresh tree; eye's lockfile holds the full one |
| `src/sidebar.tsx` | `src/sidebar.tsx` | eye's mark replaced by `AhtoMark` |
| `src/nav.tsx` | `src/nav.tsx` | none |
| `src/nav-layout.ts`, `test/nav-layout.test.ts` | same files | sections Pinned, Gateway, Examples, More; key `ahto.nav.v1`; test page ids renamed |
| `src/devmode.ts` | `src/devmode.ts` | key `ahto.devmode` |
| `src/local.ts` | `src/local.ts` and `writeSafe`/`Store` from `src/grid.ts` | the storage helpers in one file |
| `src/styles.css` | `src/styles.css` | kept the base layer, orbit-spin, step-in, reduced motion and the `.iohr-ctx` menu; dropped eye's mesh, eye-in, eye-orbit and card-in |
| `src/parts.tsx` | `src/parts.tsx` | EYEBROW, headerButton, Pill, Switch, Note, PageHead, Card, PageBoundary; PageBoundary uses a plain button |
| `src/pages.tsx` | `src/pages.tsx` | only ActionsSlot, useActions, useNow |
| `src/notifications.tsx` | `src/notifications.tsx` | the one source is the gateway (`gatewayNeeds`), polled every 10 s |
| `src/api.ts` | `call` and `useLoad` from `src/api.ts` | cut down: no live topics |
| `src/format.ts` | `initials` from `src/format.ts` | plus `agoText` |
| `src/main.tsx` | `src/main.tsx` | none beyond imports |
| `src/app.tsx` | `src/app.tsx` | the shell only, see below |

New for ahto: `src/brand.tsx` and `public/favicon.svg` (an "A" with the amber dot), `src/views/*.tsx`,
`test/format.test.ts`, `.gitignore` (node_modules, dist, tsbuildinfo).

`src/app.tsx` keeps eye's routing, PAGES with fit, NAV, Simple mode (segmented top bar with the amber
hairline, status pill, bell, Help, Developer pill, the "is a Developer page" line) and Developer mode
(Frame with ContextCard, Filter with ⌘K, sections with drop zones, the undo note, Settings and Help in the
footer, a StatusSwitch and a UserCard). The status pill and the StatusSwitch show the gateway instead of
eye's live stream and InOrbit.

Pages, all placeholders: Home (health, version, environment and the backends through `/api`; when the
gateway does not answer it says "The gateway is unreachable ... Is `mise run dev` running?"), Services (the
backends table, so the Gateway section is not empty), Self, Wide and Full (one per fit mode), Settings
(Developer mode, reset the layout keys) and Help (the tasks and ports).

### What was left out, and why

eye's own pages and everything they need: Discover, Scouts, You, crawlers, sources, runs, workers, schemas,
steer, agents, roles, connections, skills, Welcome and setup, the InOrbit banner and sign-in, the live
stream (`useLive`), Discover's folded addresses, `UNDER`, eye's brand file and its mesh animations. They
are eye's product, not the shell. The bell sits only in Simple mode, as in eye.

### Versions and ports

node 24 (24.21.0 installed), pnpm 12.9.1, Vite 6.4.5, React 19.3.0, Tailwind 4.1.11 with
`@tailwindcss/vite`, TypeScript 5.8.3, `@vitejs/plugin-react` 4.7.0, lucide-react 1.54.0, `@types/node`
22.20.5, `@inorbithr/ui` at sdk commit `92464e85`. The UI listens on 127.0.0.1:8081 (`AHTO_UI_PORT`) and
proxies `/api` to http://127.0.0.1:8080 (`AHTO_API`).

`pnpm` is listed before `node` in mise.toml's `[tools]`: mise puts the first tool first on PATH, and this
Mac's node 24.21.0 carries its own global pnpm 12.6.0, which won otherwise.

### How to run it

From the repository root:

- `mise run ui:setup`: `pnpm install --frozen-lockfile` in ui/app.
- `mise run ui:dev`: the UI on 8081; start the gateway with `mise run dev`.
- `mise run dev:all`: both together.
- `mise run ui:check`: `tsc --noEmit` and `node --test test/*.test.ts`.
- `mise run ui:build`: typecheck and build `ui/app/dist`.

### Runs, 2026-11-23

- `mise run ui:setup`: "Done in 12ms using pnpm v12.9.1".
- `mise run ui:check`: typecheck clean; "tests 8, pass 8, fail 0" (6 nav-layout, 2 format).
- `mise run ui:build`: "1942 modules transformed", index js 325.20 kB (97.69 kB gzip), css 44.47 kB,
  "built in 824ms".
- `mise run ui:dev` with `mise run dev`: `GET /` 200 with `<title>ahto</title>`; `GET /api/healthz` 200
  `{"status":"ok"}`; `GET /api/v1/base/info` 200 `{"version":"dev","environment":"development"}`;
  `GET /api/v1/base/services` 200 with the `base` backend ready.
- `mise run dev:all`: `GET /api/healthz` on 8081 gave 200 `{"status":"ok"}`. Both were stopped afterwards.
- `mise lock`: added node 24.21.0 and pnpm 12.9.1 entries only (80 lines added, none removed).

No browser check was made.

## What it means

ahto has a UI to build pages on: add a view in `src/views/`, a row in `PAGES`, and its id in `NAV` (or
`SIMPLE`).

Duplicates found (not fixed; eye was not edited):

- The sidebar (`sidebar.tsx`, `nav.tsx`, `nav-layout.ts`, `devmode.ts`) now exists three times: the Mac
  app, eye and ahto. The sdk's frame has no sidebar rows. It is the next candidate to move into
  `@inorbithr/ui`.
- `.iohr-ctx` menu CSS is copied from the Mac's index.css into eye and now ahto, because the sdk's menu
  leaves its surface to the app.
- `writeSafe` and `localStore` exist only in eye (in two files there); ahto keeps them in one.
- `PageBoundary`, `Switch` and `call`/`useLoad` exist only in eye; ahto carries cut-down copies.

Not done:

- The gateway does not serve the built UI. It has no `/api` mount and REST owns `/`, so serving `dist`
  needs a `/api` mount for the API or a UI mount such as `/ui/`. No Go code was changed.
- `ui:check` is not part of `mise run check`; adding it means editing that task, which another session
  has open changes around.
- No browser or screenshot check, and no CI job for the UI.
- mise.toml's UI hunks are not committed: the file holds another session's uncommitted changes.
