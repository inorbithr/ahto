---
kind: study
number: 3
title: ahto UI boilerplate from the starter app
status: done
date: 2026-11-23
public: false
summary: "ahto now has a UI in ui/app that copies the starter app's shell (Frame, sidebar with reorder and undo, Simple and Developer modes) with placeholder pages, started with `mise run ui:dev` or `mise run dev:all` and proxied to the gateway through /api; on 2026-11-23 it gained the starter app's Settings layout over the gateway's live and default settings and an About page fed by an extended GetInfo."
---

## The question

The owner, 2026-11-23: research the starter app's UI and layout in depth, then clone it into a
clean boilerplate that starts through mise. The starter app is a private sibling checkout.

So: what is the starter app's UI shell, which parts of it are the shell and which are the starter app's own pages, and what is the
smallest faithful copy that runs in ahto through mise and talks to the gateway?

## What we believed

That the starter app's shell is mostly `@inorbithr/ui` (the sdk's Frame) with a little glue, and that the copy would be
a few files. It is more than that: the sidebar rows, the reorderable nav and Developer mode live in the starter app, not
in the sdk, so they had to be copied as files.

## Method

Read the starter app's `ui/app` on 2026-11-23 (in slices; `src/app.tsx` is 968 lines):

- `ui/app/package.json`, `pnpm-workspace.yaml`, `tsconfig.json`, `vite.config.ts`, `index.html`: the
  toolchain and the `@inorbithr/ui` pin, `github:inorbithr/sdk#92464e85&path:/ui`, resolved in the starter app's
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
- The sdk frame imports the starter app uses: `@inorbithr/ui/frame/frame`, `/frame/sidebar-frame`, `/frame/cn`,
  `/frame/context-menu`, `/frame/context-menu-core`, `/frame/tokens.css`.

Checked the gateway on 2026-11-23: it has no `/api` prefix (REST owns `/`), it accepts only a loopback
Host and Origin, and it answers `GET /healthz`, `GET /readyz`, `GET /v1/base/info` and
`GET /v1/base/services`. `gh repo view inorbithr/sdk` says PUBLIC, so a public clone of ahto can install
the pinned `@inorbithr/ui`. `gh repo view 0x19/ahto` says PRIVATE, although the brief called ahto public.

## Result

### What was copied

Into `ui/app/`, each file's header says where it came from:

| ahto file | from the starter app | changes |
|---|---|---|
| `package.json`, `pnpm-workspace.yaml`, `tsconfig.json`, `index.html` | same files | name `ahto-ui`, title `ahto`, tsconfig includes `test` and node types |
| `vite.config.ts` | same file | port 8081, strictPort, `/api` proxied to 127.0.0.1:8080 with the prefix removed, `changeOrigin` on |
| `pnpm-lock.yaml` | the starter app's lockfile, then pruned by `pnpm install` | pnpm cannot resolve the short commit `92464e85` from a fresh tree; the starter app's lockfile holds the full one |
| `src/sidebar.tsx` | `src/sidebar.tsx` | the starter app's mark replaced by `AhtoMark` |
| `src/nav.tsx` | `src/nav.tsx` | none |
| `src/nav-layout.ts`, `test/nav-layout.test.ts` | same files | sections Pinned, Gateway, Examples, More; key `ahto.nav.v1`; test page ids renamed |
| `src/devmode.ts` | `src/devmode.ts` | key `ahto.devmode` |
| `src/local.ts` | `src/local.ts` and `writeSafe`/`Store` from `src/grid.ts` | the storage helpers in one file |
| `src/styles.css` | `src/styles.css` | kept the base layer, orbit-spin, step-in, reduced motion and the `.iohr-ctx` menu; dropped the starter app's mesh, its two named animations and card-in |
| `src/parts.tsx` | `src/parts.tsx` | EYEBROW, headerButton, Pill, Switch, Note, PageHead, Card, PageBoundary; PageBoundary uses a plain button |
| `src/pages.tsx` | `src/pages.tsx` | only ActionsSlot, useActions, useNow |
| `src/notifications.tsx` | `src/notifications.tsx` | the one source is the gateway (`gatewayNeeds`), polled every 10 s |
| `src/api.ts` | `call` and `useLoad` from `src/api.ts` | cut down: no live topics |
| `src/format.ts` | `initials` from `src/format.ts` | plus `agoText` |
| `src/main.tsx` | `src/main.tsx` | none beyond imports |
| `src/app.tsx` | `src/app.tsx` | the shell only, see below |

New for ahto: `src/brand.tsx` and `public/favicon.svg` (an "A" with the amber dot), `src/views/*.tsx`,
`test/format.test.ts`, `.gitignore` (node_modules, dist, tsbuildinfo).

`src/app.tsx` keeps the starter app's routing, PAGES with fit, NAV, Simple mode (segmented top bar with the amber
hairline, status pill, bell, Help, Developer pill, the "is a Developer page" line) and Developer mode
(Frame with ContextCard, Filter with ⌘K, sections with drop zones, the undo note, Settings and Help in the
footer, a StatusSwitch and a UserCard). The status pill and the StatusSwitch show the gateway instead of
the starter app's live stream and InOrbit.

Pages, all placeholders: Home (health, version, environment and the backends through `/api`; when the
gateway does not answer it says "The gateway is unreachable ... Is `mise run dev` running?"), Services (the
backends table, so the Gateway section is not empty), Self, Wide and Full (one per fit mode), Settings
(Developer mode, reset the layout keys) and Help (the tasks and ports).

### What was left out, and why

The starter app's own pages (13 of them) and everything they need: its welcome and setup, the InOrbit
banner and sign-in, the live stream (`useLive`), its brand file and its mesh animations. They
are the starter app's product, not the shell. The bell sits only in Simple mode, as in the starter app.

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

Duplicates found (not fixed; the starter app was not edited):

- The sidebar (`sidebar.tsx`, `nav.tsx`, `nav-layout.ts`, `devmode.ts`) now exists three times: the Mac
  app, the starter app and ahto. The sdk's frame has no sidebar rows. It is the next candidate to move into
  `@inorbithr/ui`.
- `.iohr-ctx` menu CSS is copied from the Mac's index.css into the starter app and now ahto, because the sdk's menu
  leaves its surface to the app.
- `writeSafe` and `localStore` exist only in the starter app (in two files there); ahto keeps them in one.
- `PageBoundary`, `Switch` and `call`/`useLoad` exist only in the starter app; ahto carries cut-down copies.

Not done:

- The gateway does not serve the built UI. It has no `/api` mount and REST owns `/`, so serving `dist`
  needs a `/api` mount for the API or a UI mount such as `/ui/`. No Go code was changed.
- `ui:check` is not part of `mise run check`; adding it means editing that task, which another session
  has open changes around.
- No browser or screenshot check, and no CI job for the UI.
- mise.toml's UI hunks are not committed: the file holds another session's uncommitted changes.

## Second ask, 2026-11-23: Settings laid out as in the starter app, and an About page

The owner, 2026-11-23: the settings were not ported with the starter app's layout; port the
layout itself, and add an About page that shows information about the system.

### What was ported

`ui/app/src/views/settings.tsx` now follows the starter app's `ui/app/src/views/settings.tsx` (read 2026-11-23) with
its class strings kept: the command-bar search (`/` focuses it), the Needs attention strip at the top
(the starter app's `needs-you.tsx`, cut down, in `ui/app/src/needs-you.tsx`), the panes on the left (one scrolling
row on a phone), each setting as a row of label, help and control, an Info panel per setting (key,
default, choices, who uses it, whether the value is live, and how to change it), glass panels, the
amber dot on a pane and value that differ from the default, the file view, and the route
`#/settings?pane=<id>`. Panes: General, Gateway, Backends, Interface, Developer and About.

Left out, because ahto has nothing behind them: the starter app's own seven settings rows (its setup,
its InOrbit link and its product features).

The setting rows, search, file view and log defaults are plain data in `ui/app/src/settings-data.ts`,
tested by `ui/app/test/settings.test.ts`.

### Where each value comes from

- Live, from `GET /v1/base/info`: `env`, `protocol.listen`, `protocol.allow_remote`, whether TLS is on,
  and which surfaces are on with their paths.
- Live, from `GET /v1/base/services`: the backends and whether each is ready.
- Everything else (log level and format, adapter settings, timeouts, TLS file paths) shows the default
  from `src/config`, tagged "default", with the log values derived from the environment as
  `src/config` does (development: debug and console; test: warn and console; production: info and
  json). The gateway has no endpoint that returns the settings in effect, so these cannot be live yet.
- Every row is read-only. The Info panel says how to change it: the key in the config YAML or its
  `AHTO_*` variable, then restart the gateway. No write API was invented.
- The file view prints the rows as ahto's YAML (`ahto config` prints the same keys), with defaults
  marked `# default`. The starter app's file view is TOML because the starter app's config is; ahto's is YAML.
- Interface keeps the Developer mode switch and a Reset layout for the sidebar's local keys.
- A Needs attention item appears when the gateway allows remote callers without TLS.

### The About page

`#/about` (footer button, and linked from Help and the Settings About pane) shows the gateway's version,
environment, start time, commit and build time (from Go's `vcs.revision` and `vcs.time`, or "not
stamped by this build"), Go version, host OS/arch, listen address with http or https, who can reach
it, the surfaces with their paths, the backends with ready or not, the UI's own version and build time
(stamped by `vite.config.ts` through `define`, from `ui/app/package.json`, now `0.1.0`), and links to
the repository and `atlas/`. The card is `AboutCard` in `ui/app/src/views/about.tsx`, shared with the
Settings About pane.

### The Go change

`GetInfoResponse` in `proto/ahto/base/v1/base.proto` gained `go_version`, `os`, `arch`, `started_at`
(RFC 3339, UTC), `commit`, `build_time`, `listen`, `allow_remote`, `tls` and `surfaces` (a new
`Surface {name, path}` message). `src/base/base.go` fills them; `src/protocol/registry.go` passes the
start time, listen settings and the surface list (`surfaceList` in `src/protocol/surface.go`). Tests:
`TestGetInfoBuildAndRuntime` in `src/base/base_test.go` and a `/v1/base/info` row in
`src/protocol/protocol_test.go`.

### Runs, 2026-11-23 (second ask)

- `go test ./src/base/ ./src/protocol/...`: ok for base, protocol and protocol/transcode.
- `mise run ui:check`: typecheck clean; "tests 13, pass 13, fail 0".
- `mise run ui:build`: 1945 modules, index js 360.65 kB.
- Live: the gateway built from this tree on 127.0.0.1:18080 and the Vite dev server on 18081 (8080 and
  8081 were held by another session's servers). Through the proxy: `GET /` 200 text/html;
  `GET /api/healthz` 200 `{"status":"ok"}`; `GET /api/v1/base/info` 200 with
  `"go_version":"go1.27.4","os":"darwin","arch":"arm64","commit":"e9d02d7...","listen":"127.0.0.1:18080","allow_remote":false,"tls":false`
  and eight surfaces; `GET /api/v1/base/services` 200 with `base` ready. The new modules compiled (200).
  Both servers were stopped. `go build ./...` on the whole tree fails at that time in `src/lake` on
  another session's unfinished files, so the gateway was built with those files left out by an overlay.
- No browser or screenshot check: Playwright is not installed.

### Duplicates found

- `cli/version.go` and `GetInfo` in `src/base/base.go` both read `debug.ReadBuildInfo` and
  `runtime.Version`/`GOOS`/`GOARCH` (for different keys: CGO_ENABLED there, vcs.* here). Not folded:
  `cli/version.go` is another session's fresh work.
- The bell's `Need` type now has the starter app's shape (level, impact, act), so one list feeds the bell and the
  strip instead of two.
- The glass panel class, the field class, the status dot and the facts list now live once in
  `ui/app/src/parts.tsx`; the old Settings placeholder was replaced, not kept beside the new page.
- The starter app's `Button` is not in ahto: the file view uses ahto's `outlineButton` and the strip's action a local
  primary class.

### Not done

- No endpoint returns the settings in effect, so log, adapter and timeout values are defaults, not live.
- No way to change a setting from the UI.
- No screenshots.

## 2026-12-22: ahto's design system lives in ui/app

Diagram: art-591ab72caf08e4e67186 (artifacts/diagrams/ui-design-system.json)

### What was asked

The owner decided ahto's design system on 2026-12-22: its own tokens, fonts and mark, kept in this
repository. The values are in `docs/design-tokens.md`.

### What was found (ui/app at main, 2026-12-22)

- `@inorbithr/ui`, pinned to sdk commit `92464e85`, was used for two modules only, `frame/cn` and
  `frame/context-menu` (with `context-menu-core`), and for `frame/tokens.css`. The Frame and the
  sidebar of the first copy are gone from ahto.
- No ahto page opens the context menu: the app mounts `ContextMenuHost`, and draws the menu's
  keycaps (`Keys`) in every key hint.
- The mark was drawn twice in ui/app (`public/favicon.svg` and inline paths in `brand.tsx`);
  `docs/images/logo.svg` is a byte copy of the favicon.
- There was one `cn` helper (the kit's) and no local token file.

### What moved

- `ui/app/src/cn.ts`, `context-menu.tsx`, `context-menu-core.ts`: copied from the SDK (Apache-2.0,
  headers kept). The SDK was not changed.
- `ui/app/src/tokens.css`: the kit's tokens, trimmed to what ahto uses, set to the table. New:
  `--amber-ink` (amber text on light backgrounds), `--live`, `--ink-2`, `--panel`, `--line`.
- The dependency and its pin left `package.json`, the lockfile and `pnpm-workspace.yaml`.
- Inter Variable and Geist Mono Variable are npm packages built into the UI; no font is loaded from
  another host.
- `brand.tsx` reads `public/favicon.svg`.
- `ui/app/test/design-tokens.test.ts` compares `tokens.css` with the table, so drift fails CI.

### Why

ahto is public and its look should not depend on a pinned commit of another repository for two
helpers and a stylesheet. One token file with a test keeps the look and its documentation the same.

### Not done

- The context menu is kept although no page opens it; removing it, or giving pages a menu, is a
  later choice. Only its keycaps are in use.

The two fonts are under the SIL Open Font License 1.1: their copyright lines and the licence text ship in the
built UI (`ui/app/public/font-licences.txt`), and `NOTICE` names them.
