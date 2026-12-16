---
kind: prd
number: 5
title: "Debugger: telemetry, crashes and probes without execution"
status: draft
date: 2026-11-30
public: false
summary: "A Debugger in ahto. It reads what running services send, OpenTelemetry traces and logs and Go panics, joins it to the code at the build that ran, and gives people a Debugger page and agents debug_* MCP tools. It never pauses or runs anything. It ships in chunks: telemetry and crashes first, then sign-in, then probes, then agent runs."
---

## Problem

ahto shows a repository's code and history. It knows nothing about the code when it runs.

When a service fails, an engineer has to work across several tools. The traces are in one place and the logs in another. The panic sits in a terminal. The code is at whatever commit the checkout happens to hold. Nothing joins a failing span or a crashing frame to the line, the commit and the history that ahto already has.

An agent has it worse. It can read the code through ahto, but it cannot see what the code did.

## Users

- **Engineers who run the services they work on.** They have OpenTelemetry, or they could add it in a few lines. They read panics on stderr, and they use GoLand or `dlv` when they have to.
- **Coding agents on ahto's MCP server.** Today they guess from the code alone.

## Goals

The design is study 0028 and its canvas (version 14). This PRD turns it into chunks that each ship on their own.

### Chunk 1: telemetry and crashes

- A service can send OTLP/HTTP traces and logs to ahto.
- The Debugger page lists the services that sent anything, with their builds.
- A trace opens as a waterfall with its logs. A span with `code.*` attributes opens the code at that line, at that build.
- A Go panic (sent, or found in an OTel exception event) shows as a crash.
  - Its goroutines are grouped by stack.
  - Each frame opens the code at its line.
  - Crashes are grouped by stack and build.
- Agents get the same data as `debug_*` MCP tools.
- Ingest and the whole service are refused in two cases:
  - on a public gateway;
  - when the gateway takes remote clients.

### Chunk 2: sign-in in the UI

- The page signs in with what the identity service offers: a one-time code, a passkey or a signed challenge.
- It shows who is signed in, signs out, and says when the session is reconnecting.
- Probes need this.

### Chunk 3: probes

- **Snapshot, logpoint and record**, with the limits from study 0028. A spike decides first how a Go line probe fires without a pause:
  - eBPF uprobes;
  - a Delve-based agent;
  - code the SDK places at build time.
- Every probe waits for a person and is audited.

### Chunk 4: agent runs

- Run events from a sandbox VM, once the host side is proven:
  - event order;
  - the exit nobody could explain;
  - the proxy and revoke.

## Out of scope

- Pausing a process, changing a variable, or running code, in any chunk.
- Metrics and Prometheus in chunk 1. They come after it.
- Profiles in chunk 1. pprof stays as it is until the Profiles tab is built.
- Any of this on the public demo.

## Success

Chunk 1 is done when all of these hold:

- An OTel-instrumented test service sends traces, logs and a panic to the dev gateway.
- On localhost:8081, the Debugger shows each one.
- Each one opens the code at the right line, at the commit the service was built from.
- A call to each `debug_*` tool returns the same data.
- A public gateway lists none of the tools and refuses every call.

## Decisions

| Decision | Why |
| --- | --- |
| OTLP/HTTP first, not gRPC | One listener and no new server stack. It takes protobuf and JSON. gRPC (4317) can come later on the same store. |
| Ingest listens on loopback by default, like `--pprof-listen` | There is no sign-in. Anything a service logs could land here. |
| The service is refused on a public gateway or one with `allow_remote` and no sign-in (2026-12-04: with sign-in, allow_remote opens reads to the signed-in roles, issue #780) | The same policy as the agent service (`src/agent/service.go:56`): no sign-in means no remote reader of telemetry. |
| The debug store sits beside the lake, not in it, with 7 days of retention | Telemetry is not history. The 7 days is the proposal from study 0028; it was not measured. |
| Tool names are `debug_*` | Tools come out of the catalog by service name. The `telemetry_*` names on the canvas fold into `debug_*`. |
| Sign-in is chunk 2, before probes | A probe sets something inside another process. That needs a person who is known. |
| Probes fire from sites the SDK compiles in, not from a debugger or eBPF | Study 0030 measured it. Delve stops the service about 2 ms on every hit, and killing it killed the service. eBPF uprobes cost about 1 µs a hit but need Linux and root. A compiled-in site costs about 2 ns when off and needs no rights, on macOS and Linux. eBPF stays a later Linux option. |
| Agent runs are a Debugger tab, not a page of their own | A run is something ahto ran and can go wrong in the same way a service does; people debugging look in one place. The task pages have no run view to extend. |

## Status log

- 2026-11-30: opened. Study 0028 is the design.
  - The demo was checked at 9ee0b00. `GET /api/v1/base/info` answers `public: true`, and the identity route answers 404. That is why there is no sign-in on the demo: public mode has none (RFC 0014), and the UI has no sign-in page yet. Chunk 2 adds the page.
- 2026-11-30: chunk 1 split.
  - **The ahto session:** the DebugService proto, the OTLP ingest, the store, the mapping, the policy, and the generated TS.
  - **The UI:** the Debugger page, and the test service in the scratchpad.
- 2026-11-30: chunk 1 UI built (`ui/app/src/debug.ts`, `ui/app/src/views/debugger.tsx`, the Debugger entry in the sidebar).
  - **What it shows:**
    - Overview: each service with its builds, traces, errors, logs and crashes, and whether OTLP ingest is on.
    - Traces: a filtered list, and a trace page with the waterfall, a span inspector and the trace's logs.
    - Logs: filtered by service, severity and text.
    - Crashes: grouped panics, a crash page with the crashing goroutine, the other goroutines grouped by stack, and the raw text.
    - Every frame and span with a code reference opens the code browser at the build's commit and line. A frame outside the lake stays grey text with no link.
  - **Paging:** lists page by `page_size` and `page_token` (ADR 0004).
  - **On a public gateway, or one with `allow_remote`:** the page says the Debugger is off and reads nothing. A gateway without the debug service gets a plain note, not an error.
  - **Verified (2026-11-30):** a gateway built from the ahto session's working tree on 127.0.0.1:8080, fed by a test service (3 traces, 5 logs, 1 panic at commit 9ee0b00) over OTLP/HTTP on 4318. Vite on 8082 pointed at it. Headless Chrome shots of the overview (light and dark), the traces, logs and crashes tabs, an error trace with the span inspector, a slow trace, and a crash on desktop and at phone width: no console errors, no sideways scroll. `npx tsc` clean, `npm test` 368 of 368 (the new helpers in `test/debug.test.ts`).
  - **Found and fixed while testing:**
    - Standard-library frames (`/usr/local/go/src/net/http/server.go`) mapped to a lake file of the same name (`src/protocol/server.go`). The ahto session fixed the mapping: GOROOT paths, module-cache paths and dotless package paths are not mapped. Checked again: the frame has no repository and shows its raw path.
    - The waterfall's time ticks wrapped ("1.40 s" on two lines), and long Go function names were cut at phone width. Ticks no longer wrap, and frames show the function without its module path, the full name on hover.
  - **Open:** the backend (DebugService, ingest, store, mapping) is the ahto session's PR #97; the UI PR merges after it. The CLI flag for the OTLP listener is the ahto session's.
- 2026-11-30: a failed read is a card, not a line of raw text.
  - **Found:** a second ahto on the same Mac held the debug store's lock. Every Debugger tab then printed the gateway's whole error: the store path, the DuckDB lock message and a temp folder path, as one grey line.
  - **Built:**
    - `readFailure` in `debug.ts` reads the gateway's error (the cases in `src/debug/service.go`) and gives a title and what to do:
      - another ahto holds the store, with its process id;
      - the store could not open;
      - the store is not open;
      - this gateway has no Debugger;
      - any other error.
    - `ErrorCard` in `parts.tsx` shows the title and what to do, folds the raw text under Details with a copy button, and has one action (Try again). The page error boundary now uses the same card, so a failure looks the same everywhere in ahto.
  - **Verified (2026-11-30):** headless Chrome against a gateway with the store lock held by another process. The card shows the plain title, no path outside Details, and Details folded. Try again sends a new request. The traces, logs and crashes tabs show the same card. Shots in light, dark and at phone width, with Details open and closed: no console errors, no sideways scroll. `npx tsc` clean, `npm test` 378 of 378 (`readFailure` in `test/debug.test.ts`).
  - **Open:** the gateway opens the store once, at start. After the other process lets go, this gateway needs a restart. A retry on open is the ahto session's.
- 2026-11-30: the store opens again on the next call, and the card says so.
  - **Found:** the backend now tries to open a store that did not open on the next call, at most once a second (#97, commit a449070, ADR 0017). Its errors changed wording: "the debug store is not open, the next call tries again: …", and a held file says "another process holds it". The card matched the old wording only: a store that failed to open would have shown "is not open", and both cards told people to restart the gateway.
  - **Built:** `readFailure` reads both wordings. The held-store and could-not-open cards now end with "then try again"; Try again is the way back, with no restart.
  - **Verified (2026-11-30):** `npx tsc` clean; `npm test` 378 of 378 in the shared tree, with both wordings in `test/debug.test.ts`.
- 2026-11-30: chunk 2, sign-in in the UI, is PR #105.
  - **Built:**
    - `ui/app/src/identity.ts`: typed calls to `/v1/identity/*`, and helpers for whether a gateway has identity (404 off, 401 sign in, 200 in), codes, device names and times.
    - `ui/app/src/views/signin.tsx`: the gate and the sign-in page (a one-time code from `ahto ui`, typed or opened as `/#CODE`, or a passkey), and the menu in the top bar (who is signed in, sessions with revoke, passkeys and keys, add a passkey, sign out).
    - `ui/app/src/api.ts`: a 401 outside `/v1/identity/` brings the sign-in page back.
  - **Verified (2026-11-30):**
    - On the commit alone: `npx tsc` clean, `npm test` 366 of 366, `vite build` with no repository or `pages.dev` string.
    - Against a gateway with identity on (127.0.0.1:8090), in headless Chrome with a virtual authenticator, 17 of 17 checks pass, among them: the code signs in once and leaves the address, a passkey is added and signs in, revoke, sign out, and a 401 brings sign-in back.
    - Against a gateway with identity off, in the production build: one session request (404) and nothing else from identity; no sign-in page and no menu. In `vite` dev the request runs twice, because of React's StrictMode.
  - **Not on the page:** sign-in with a signed challenge (a device key). The CLI does that.
- 2026-11-30: the top bar's right end is one menu.
  - **Found:** at the right of the top bar sat, one by one: Reload with its word, a lake "updated" chip, an "UP" chip, the bell, the account or "Sign-in is off" chip, Docs and Help. Seven controls of different shapes, too many to read at a glance.
  - **Built:**
    - `ui/app/src/top-menu.tsx`: one button at the right end, in both modes. It shows the person's avatar when signed in, else a menu icon. It carries a dot for the gateway (green up, red down), an amber count of what waits on the person, and a short amber ring when the lake moves, so nothing is lost by folding the rest in. A screen reader hears the same in the button's label and in a live region.
    - The panel holds, in order: the gateway's state (and when the lake was last updated), what waits on you, the account (or "Sign-in is off", which opens how to turn it on), then Docs and Help. The account and sign-in views open inside the panel with a Back row. Escape, a press outside, or following a link closes it; Escape gives the focus back to the button.
    - Only a gateway that is down shows outside the menu: a small "down" chip beside the button.
    - Reload is the icon alone. The old pieces were folded in, not kept beside: `LakeLive` became `useLakeMoved` (`views/code.tsx`), the bell's list is `NeedsList` (`notifications.tsx`), and the account menu's panels are `AccountPanel` and `SignInOffPanel` (`views/signin.tsx`). `GatewayStatus`, `NotifyBell` and `SessionChip` are gone. The rows use `MENU_ITEM` from `parts.tsx`, shared with the repository menu.
  - **Verified (2026-11-30):** headless Chrome, no console errors in any case.
    - Identity off, private gateway, light and dark, 1440 and 390 px: one button and none of the old chips; the panel shows the gateway up, "Nothing waits on you", "Sign-in is off", Docs and Help; it sits inside the window, with no sideways scroll. "Sign-in is off" opens how to turn it on, and Back returns. Escape closes and gives focus back; a press outside closes; Docs goes to `/docs` and Help to About, each closing the menu and marked as the current page.
    - A public gateway (`GetInfo.public` patched to true): no "Sign-in is off" row.
    - A gateway that does not answer (health patched to 502): the "down" chip shows, the button's label says "gateway down", and the panel says "Gateway down" and lists it under what waits on you. No sideways scroll at 390 px.
    - Identity on (127.0.0.1:8090), signed in with a one-time code: the button reads "Menu for" the person; the person's row opens the account view with sessions, add a passkey and sign out, in light and dark and at 390 px.
    - `npx tsc` clean; `npm test` 379 of 379.
  - **Changed the same day:** Reload is gone, the bell is back beside the menu, and the menu is shorter.
    - **Asked:** remove Reload everywhere, put the notifications bell in its place, take "Waiting on you" out of the menu, and stop the gateway row from taking room with "It answers on /api.".
    - **Found:** Reload had little left to do. The lake reads itself again when it moves (`useLakeMoved` calls `refreshSource`), and the Debugger's targets, traces, logs and crashes are read again every 15 seconds (`EVERY` in `views/debugger.tsx`). It was wired through `useReload`, `useCodeReload` and an `ActionsSlot` context into eleven calls on seven pages.
    - **Built:**
      - Reload is removed: the button and `useReload` (`pages.tsx`), `useCodeReload` (`views/code.tsx`), the `ActionsSlot` context and its providers (`app.tsx`), each page's call (home, lake, code, file, history, functions, the Debugger) and the unused `headerButton` style (`parts.tsx`).
      - `NotifyBell` (`notifications.tsx`) is back at the top right, left of the menu: a bell with an amber count, and a "Waiting on you" panel that lists `NeedsList`. Escape closes it and gives the focus back; a press outside or a page change closes it. A gateway that does not answer is one of the needs, so the bell counts it.
      - The menu holds no "Waiting on you" and no count. Its gateway section is one row: the dot, "Gateway up" (or down, or checking), and at the right "Lake updated HH:MM" when the lake has moved. Only a gateway that is down adds its error underneath. The "down" chip beside the button is gone: the menu's red dot, its label and the bell's count say it.
    - **Verified (2026-11-30):** headless Chrome against the running gateways, no console errors.
      - Identity off, private gateway, light and dark, 1440 and 390 px: no Reload in the header; the bell opens "Waiting on you", stays inside the window, and Escape closes it and focuses the bell; the menu reads "Gateway up · Sign-in is off · Docs · Help" with no "Waiting" and no "/api". The menu's earlier checks (sign-in view and Back, Escape, a press outside, Docs, Help) still pass.
      - No Reload on the lake, code, functions and the Debugger pages; each has the bell and the menu.
      - A public gateway: the menu reads "Gateway up · Docs · Help".
      - The gateway not answering: the menu's label says "gateway down" and its panel "Gateway down" with the error; the bell reads "1 waiting on you" and lists "The gateway is not answering"; no chip; no sideways scroll at 390 px.
      - Identity on, signed in with a one-time code: "Menu for" the person, and the account view, in light and dark and at 390 px.
      - `npx tsc` clean; `npm test` 379 of 379; `vite build` with no repository, `pages.dev` or personal address in `dist`.
  - **Changed the same day:** the Overview and the crash page follow the design's Main and Crash boards.
    - **Asked:** make the Debugger look like the design, and write its text for the engineers and agents who read it to act.
    - **Found:**
      - A repository synced from a folder on this machine showed its whole `file:` path as its name, which names a person's home folder. `shortName` (`views/workbench.tsx`) now shows only the folder's name for `file:` and absolute paths.
      - `funcText` kept the argument list a Go stack prints, so a crash read "Panic in cart.SplitShipments(...)". It drops `(...)`, `()` and `(0x1, 0x2)` now, with tests.
    - **Built (`views/debugger.tsx`, `debug.ts`):**
      - **Overview:** a header "Debugger · Debug running services without stopping them" with "Connect a service"; a card per target (service, build, language, last seen, a live dot inside 5 minutes); a dashed "Connect another service" card while there are fewer than four; "Recent" (crashes and failing traces, newest first, `recentOf`) beside "Ingest" (the OTLP/HTTP address and a snippet to copy); a table of builds per service (`buildsOf`); a "Read only." card that says what the Debugger never does; and a status line: targets, how many report now, where OTLP is received, and how many days are kept.
      - **Crash page:** the crashes of the range on the left; the panic at the top with Panic and Goroutines tabs. Panic shows the source lines around the crashing line from the lake (`excerptOf`), or says the build is not in the lake; then the stack with a Raw view. Goroutines groups them by stack (`groupMatches` filters by function, file or state) and opens a row to its frames. "Where it broke" on the right names the function, the place, the build and, for an index out of range, the index and the length (`outOfRange`).
      - At 390 px a stack row puts the place under the function so neither is cut.
    - **Left out, because the gateway does not send them yet:** how long each goroutine group waited, instances per target, what changed since the last good build, the cores and values of a crash, and the sources list. They are asked of the gateway.
    - **Verified (2026-11-30):** headless Chrome against the running gateway with a mapped crash (`src/source/service.go:96`, 4 goroutines in 3 groups) and an unmapped one, light and dark, 1440 and 390 px: no console errors, no sideways scroll, no local path or address on the page; the goroutines filter ("chan") and an opened row.
      - `npx tsc` clean; `npm test` 385 of 385; `vite build` with no repository, `pages.dev` or personal address in `dist`.
  - **Changed the same day:** how to connect a service, the page a public gateway shows, and the trace page.
    - **Asked:**
      - The Overview's connect panel had to show its snippets coloured, and say plainly how a Go panic reaches the Debugger.
      - The page a gateway shows with the Debugger off had to show what you get once ahto runs on your machine, with pictures and less text.
      - The trace page had to follow the design's telemetry board.
      - The builds table cut its last column.
    - **Found:**
      - otel-go records a recovered panic on its span with `span.End(trace.WithStackTrace(true))`. The gateway turns that exception event into a crash.
      - A process that dies before its spans are sent leaves only what it printed. `POST /v1/debug/crashes` and the `debug_report_crash` tool take that text.
      - `cn` (`@inorbithr/ui/frame/cn`) only joins class names; it does not merge them. A smaller size passed to `CopyButton` lost to the outlined button's `h-8 px-3 text-[13px]`. The Debugger's small copy button uses Tailwind's important modifier (`h-6!`) instead.
    - **Built (`views/debugger.tsx`, `debug.ts`):**
      - **Connect a service:** three numbered steps, each with a snippet coloured by the code highlighter (`CodeText`) and a copy button:
        1. The `OTEL_*` environment, with `service.version` set from `git rev-parse HEAD`.
        2. The Go line that records a panic on its span.
        3. Posting a panic's printed text with `jq` and `curl`, or with the MCP tool.
        - A line under the steps says why `service.version` matters: it is the commit every span and frame opens at.
      - **Off:** the page says how to run the Debugger yourself:
        - `ahto serve` on 127.0.0.1:8080, OTLP on 127.0.0.1:4318, and the install lines to copy.
        - One line on why it is off here: the gateway is public, or it takes clients from other machines, and traces can hold anything a service wrote.
        - Three drawn previews with a one-line caption each: a request's waterfall, a panic at its line, and logs beside the code.
      - **Builds running now:** the columns are Target, Running, Repository and Last seen. The repository name links to the code at that commit, which drops a column, and the table scrolls inside its card below 460 px.
      - **Trace page:**
        - On the left: the trace's services with their span counts, and how long data is kept.
        - The head: the root span's name and service, its build and start, and its error.
        - The trace card: the id with a copy button, the length, the span count, the start time, and the HTTP status with the error count (`httpStatusOf`).
        - The waterfall: Span, Service, a time scale and Time columns, with bars coloured by kind (`spanSort`: work inside, database, call out, error) and a legend when the trace has more than one kind.
        - "Logs with this trace id": each record names the span that wrote it and links to its file and line.
        - The OTLP status line.
        - The trace opens on the span where the error began (`focusOf`). That span's panel shows:
          - its status, service, kind, start, length and span id;
          - "Go deeper": the code at the build's commit and the function's place;
          - its attributes, events and logs.
    - **Verified (2026-11-30):** headless Chrome, light and dark, at 1440 and 390 px. No console errors and no sideways scroll in any of them:
      - against the dev gateway: the Overview with two builds (one in the lake, one not), and an OK trace (3 spans) and a failed one (404, 2 errors) where the full span id shows beside its copy button;
      - against a throwaway public gateway: the Off page.
      - `npx tsc` clean, `npm test` 396 of 396 and `vite build` clean, on a clean copy of `main` with the change applied. `dist` holds no repository name, no `pages.dev` host and no personal address.
- 2026-11-30: the UI change above (#124) merged as 5c7ce52 and went live on the demo at 14:42Z. The demo is a public gateway, so it shows the Off page.
- 2026-11-30: chunk 3 spike done; study 0030 is the record, with its scripts and raw output beside it.
  - **Asked:** how a probe on a Go line can fire without pausing the service.
  - **Found:** Delve's ptrace mode pauses about 2 ms on every hit and dropped the test service from millions of calls a second to a few hundred; Delve's eBPF mode does not run on arm64. eBPF uprobes cost about 1 µs a hit but need Linux and root, and a return probe crashed Go. A site compiled in by the SDK costs about 2 ns when off, and about 2 ns more when on if it captures typed values (capturing as `any` allocates).
  - **Decided:** probes are SDK sites first (see Decisions). The gateway keeps the limits from study 0028 and audits every step; a signed-in person approves each probe.
  - **Next:** the gateway side (probe table, the create, approve, list and remove calls, the poll the SDK reads, hits arriving as OTLP logs) goes to the ahto session. The UI side is picking a line in the code view, choosing snapshot, logpoint or record, the waiting-for-approval state, and the hits on the Debugger page.
- 2026-11-30: chunk 3 built: probes, end to end, in one PR (gateway, Go SDK, UI).
  - **Kinds:** snapshot (the values in scope) and logpoint (a message of up to 256 bytes). Record waits until snapshot and logpoint have been used; it needs a ring buffer on the service side that nothing has asked for yet. (Built 2026-12-02 without a ring buffer: the SDK follows the goroutine and sends each step as it runs; PRD 0002, chunk 91.)
  - **Limits** (`src/debug/probes.go`, the same numbers in `PROBE_LIMITS` in `ui/app/src/debug.ts`): 2 probes pending or live per build, 5 hits and the probe is done, 30 minutes to be approved and then 30 minutes live. A probe past its time is expired.
  - **Gateway:**
    - a `debug_probes` table (migration `00005_debug_probes.sql`), holding states pending, live, done, expired and removed; the store expires probes past their time before it reads or writes them;
    - `CreateProbe`, `ApproveProbe`, `ListProbes` and `RemoveProbe` (`POST/GET /v1/debug/probes`, `POST /v1/debug/probes/{id}:approve`, `DELETE /v1/debug/probes/{id}`);
    - `GET /v1/probes?service=&version=` on the OTLP listener, which the SDK polls; hits come back as OTLP logs and are counted against the probe.
  - **Who may do what:** `ApproveProbe` needs a browser Origin and a signed-in person when identity is on. It is denied on MCP (`cli/settings.go`), so an agent can ask for a probe and read its hits but never approve one. Create, approve (refused ones too) and remove are journaled as `debug.probe.create`, `debug.probe.approve` and `debug.probe.remove`: the debug service calls the hook `SetAudit` gives it, and `cli/settings.go` points that at the identity journal (`Service.Note` in `src/identity/journal.go`).
  - **Go SDK** (`sdk/go/probe`, written by hand): `probe.Start` polls the gateway for the build's probes; `Site(file, line)` is one line where a probe may be set; `On()` is one atomic load; `Hit(values...)` never blocks and drops when its queue is full (`Dropped` counts them). Values whose name looks like a secret (it contains password, token, secret, apikey, cookie, session, credential and the like) are sent as `[redacted]` (`sdk/go/probe/capture.go`). `sdk/README.md` shows how a service starts the agent and places a site.
  - **UI:**
    - the code view's Go files get **Add probe** on the selected line when the Debugger is on: kind, message, and the limits in words;
    - the Debugger page gets a **Probes** tab: each probe with its line, state, who asked and who approved, Approve and Remove, the time left, and its hits with their values.
  - **Fixes found on the way:**
    - The gateway did not forward the caller's metadata on every call, so the debug service could not see the browser's Origin. `Invoke` now forwards it whenever there is a caller (`src/protocol/invoke.go`).
    - A captured struct's int fields came back as quoted strings. `jsonValue` in `src/debug/otlp.go` now keeps JSON types at every depth; only NaN and infinity become text.
    - The tab row on the Debugger page drew a thick scrollbar at phone width and a vertical one beside it. `TabNav` in `parts.tsx` now scrolls sideways with no scrollbar, as the other sideways rows do.
    - The probes table's screen-reader-only header widened the page at 390 px; its card is now `relative`, so the header stays inside the card's scroll.
  - **Verified (2026-11-30):**
    - Live, against a throwaway gateway and a demo Go service using the SDK: probe `01M8Q605NATSVY0SXJ3MXYHQQY`, and then `01M8Q657HBV34KX3QZWMH0N2RQ`, went pending, then Approve, then live with "31 min left", then done at 5 of 5 hits. The API gave approve at 21:33:11Z and expiry at 22:03:11Z. A hit's struct showed `"Cents":1200` unquoted, and a field named `APIToken` as `[redacted]`.
    - Headless Chrome, light, dark and 390 px: no console errors, no sideways page scroll, no scrollbar under the tabs.
    - On a clean copy of `main` (a25bb10) with the change applied: `go vet` clean; `go test` passes for `src/debug`, `src/protocol`, `src/identity`, `cli`, `sdk/go/probe` and `entrypoint`; `tsc` clean; the UI tests show 416 pass, 0 fail of 417; `vite build` clean. `dist` holds no repository name, no `pages.dev` host and no address other than the `git@github.com` from the docs' ssh example.
  - **Left out:** the other generated TypeScript under `ui/app/src/gen` that main's protos would now change is not in this PR; it belongs with the change that touched those protos.
- 2026-11-30: chunk 4 started: agent runs in the Debugger (UI). This covers the host side, which the run table (RFC 0024) proves; runs that a sandbox VM sends are the next step.
  - **Asked:** let people and agents see every agent run ahto starts: its state, its steps, its exit and its events, live while it runs, and why it was lost or failed.
  - **Found (code read and gateway calls, 2026-11-30):**
    - The gateway already serves runs, admins only: `GET /v1/agents/runs?agent=&states=&page_size=&page_token=`, `GET /v1/agents/runs/{id}` and `GET /v1/agents/runs/{id}/events?after_seq=&limit=` (at most 1000 events a read), and the MCP tools `agent_list_runs`, `agent_get_run` and `agent_list_run_events`. No UI read them; the task pages have no run view either.
    - An exit code of -1 means the run ended with no exit status (`NoExitCode` in `src/runs`): an agent that talks HTTP, such as ollama, never starts a program.
    - The peer renews a run's lease every third of its length. When a lease runs out, the reconciler marks the run lost with "lease expired at …". At start, `ahto serve` marks lost the runs the last process left open, with "ahto restarted: the run was not running any more". A graceful stop, or the ollama ask's 30 s deadline, ends a run failed with "context canceled".
    - `cn` (`@inorbithr/ui/frame/cn`) joins class names and does not merge them, so `cn(FIELD_LG, "w-52")` kept `FIELD_LG`'s `w-full`: the Service select on Traces and Logs filled the row.
    - `listRuns` already names a function in `functions.ts`; the two live in different modules and are not imported together, so both keep their names.
  - **Built (`ui/app/src/debug.ts`, `ui/app/src/views/debugger.tsx`):**
    - A **Runs** tab (`#/debugger?tab=runs`): filters by agent and by view (All, Open, Finished, Failed, Lost; `&state=lost` in the address), pages with `page_token`, and reads again every 5 seconds while a run in the list is open, else every 15.
    - A **run page** (`#/debugger/run/<id>`): the state badge and the error in red; the facts (agent, peer, task, base commit, exit, how long it ran, and the lease while the run is open, the full time on hover); the time spent queued, assigned and running (`runSteps`); and the events, read page by page from `after_seq` and then followed while the run is open, with a note where the seq skips (`seqGaps`).
    - The exit reads as a person would say it (`exitText`): "Exit 0: the agent ended well.", "No exit status: the agent talks HTTP, never started a program, or was stopped first." for -1, "None: the run was lost before it ended." for a lost run.
    - The lease reads as the time left, or "ran out … ago: the run is about to be marked lost" (`leaseText`).
    - A failed read is the same card as the other tabs: `Failed` now takes a `read` function, and `runFailure` names the cases (no run table outside `ahto serve`, the table not open, agents off on a public gateway, runs for admins only).
    - The Service and Agent selects sit in a `w-52` wrapper span, so the width holds without merging classes.
  - **Verified (2026-11-30):** a scratch gateway built from main with agents on and ollama pointed at a fake model that answers, fails, waits or calls a tool; vite pointed at it.
    - A finished run read back exit 0 with its events in order: queued, assigned, running, prompt, usage, answer, finished. A failed one (the model answered 500) read back exit -1, "ollama: 500 Internal Server Error: model overloaded", and queued, assigned, running, prompt, failed. The REST ask offers the model no tools, so no tool-call event was seen live; the page names tool calls and results (`eventKindText`, `toolParts`, with tests) and shows any other kind by its own name.
    - A running run showed "Lease 1 min 57 s left" and "Running 2.61 s so far".
    - A lost run: a slow ask was started and the gateway's process killed with `kill -9`, then started again. Run `01M8Q9TQCN80M4NDXNH9BERGP1` read back "Lost" with "ahto restarted: the run was not running any more", "Exit: None: the run was lost before it ended.", and its last event "Running → Lost". The Lost view lists it with its reason. A graceful restart, tried first, gave failed with "context canceled", as the code says.
    - Headless Chrome, light and dark, 1440 and 390 px: no sideways scroll; the Traces filter row fits with the Service select at its width. The only console errors are the scratch lake's 404 and 503, which has no repositories.
    - `npx tsc` clean; `node --test test/*.test.ts` 425 of 425 (the run helpers in `test/debug.test.ts`); `vite build` clean; `dist` holds no repository name, no `pages.dev` host and no address other than the docs' `git@github.com` example.
    - Main then gained dispatch to a peer's sandbox (#151). It adds three event kinds: `dispatched` ("by <person>, caller run <id>"), `patch` (what the run changed) and `error`. The page names them "Dispatched", "Changes" and "Error". A dispatched event's person goes through `personText`, so an address shows only the part before the "@" (`eventText`, with tests). Checked again on the new main: `npx tsc` clean, 426 of 426 tests, `vite build` clean, and the same `dist` check.
- 2026-12-01: the Debugger's other pages take the canvas look the Overview already has.
  - **Asked:** Traces, Logs, Crashes, Probes, Runs and the trace, crash and run pages should look like the Debugger canvas: Traces, Logs and the trace page like its Telemetry frame, Crashes and the crash page like its Crash frame, Probes like its Probe frame, Runs and the run page like its Run frame. The Overview stays as it is.
  - **Found (screenshots of the running UI against the canvas, 2026-12-01):**
    - The list tabs were a narrow centered column: the tab row and a filter row on top, with the range, the service and the explanation all stacked in the center. The canvas puts the sources, the services and how long data is kept in a left panel, gives the page a title with a mono status line and the range at its top right, and lets the table use the full width.
    - The shell already has the pieces: `LeftPanel` in `workbench.tsx` (shown from `lg`), `TabNav`, `Seg`, `Dot` and `Pill` in `parts.tsx`. The trace page had its own service list in the left panel (`TraceSide`), the same thing the lists needed.
  - **Decided:** reuse the shell's left panel and the parts that exist; draw one left panel (`DebugSide`) for the lists and the trace page, and fold `TraceSide` into it; keep the controls the left panel replaces on screens narrower than `lg`, where the panel is hidden.
  - **Built (`ui/app/src/views/debugger.tsx` only):**
    - `Workspace`: the title (the tab's name, and "from <service>" when one is picked), a mono line with the services, the OTLP address and the days kept (Runs: "newest first · admins only"), the range at the top right on Traces, Logs and Crashes, then the underline tabs with their counts, then the page at full width.
    - `DebugSide` in the left panel: **Sources** (OTLP/HTTP with its state, address and what it takes; Crash reports with `POST /v1/debug/crashes`; a Connect link to the Overview's connect panel), **Services** (`SideList`: every service with a live dot and its build), and **Kept for** (traces, logs and crashes with the days `debug.retention_days` keeps them, and where to change it). Runs gets the same list for its agents.
    - Below `lg` the left panel is hidden, so the Service and Agent selects and the Intake text show there instead (`lg:hidden`). The range moved out of `Filters` into the title row.
    - The trace, crash and run pages now use the full width (`px-4 py-4`) rather than a centered column; the trace page's left panel is `DebugSide` with that trace's services.
  - **Verified (2026-12-01):** a scratch gateway built from main with OTLP on, three traces, five logs, one crash and agent runs from a fake model; vite on the change.
    - Headless Chrome, all seven pages in light, dark and at 390 px: no console errors, no sideways page scroll, every `/debug` request answered 200. Side by side with the canvas frames: the left panel, the title row, the tabs and the full-width table match.
    - `npx tsc` clean; `node --test test/*.test.ts` 425 pass, 0 fail, 1 skipped; `vite build` clean; `dist` holds no repository name, no `pages.dev` host and no address other than the docs' `git@github.com` example. `keel-check` exits 0.
- 2026-12-01: the span and crash inspectors read like the canvas, and a span's attributes no longer show the build machine's folders.
  - **Asked:** the inspectors and the crash page should look like the Debugger canvas's Telemetry and Crash frames.
  - **Found (the running UI against the canvas frames, 2026-12-01):**
    - The inspector heads ("Status", "Attributes", "Where it broke") were small uppercase eyebrows. The canvas writes them in sentence case in the text colour, and the crash inspector's title is "Inspector" in the same style.
    - The canvas's Attributes list has a fixed mono key column with each key cut to one line, and values that wrap. Ours let a long key widen the column, so values got squeezed.
    - OpenTelemetry SDKs record `code.file.path` as the absolute path on the machine that built or ran the service, so a test trace showed `/home/ci/work/ahto/src/...`. `exception.stacktrace` holds the same kind of paths. The span's own code reference already has the repository-relative path (`src/source/service.go`).
    - The crash page's panic was plain text. The canvas puts it in a red-tinted banner with a "panic" pill and the message in red mono.
  - **Decided:**
    - Make sentence-case heads a variant of the shared parts (`Sec sentence`, `InspectorHead sentence`), so other pages keep their eyebrows.
    - Make the fixed key column a variant of `Facts` (`keys`), not a new list.
    - Tidy paths in the UI (`attrRows` in `debug.ts`), because the data comes from the reporting service, not from ahto. The build folder is cut where `code.file.path` ends in the span's relative path. Any other folder on a build or run machine (`/home/`, `/Users/`, `/root/`, `/go/`, `C:\` and the like) shows only its last three segments after "…/". Keys that hold an address or a route (`url.*`, `http.*`, `server.*`, …) are left as they are, so `/v1/source/file` is never trimmed.
  - **Built:** `Sec` gets `sentence` (`views/workbench.tsx`). `InspectorHead` gets `sentence`, and without `onClose` it has no close button (`parts.tsx`, `INSPECTOR_TITLE`). `Facts` gets `keys`: an 8rem mono key column with the full key in its title, and values that wrap and keep line breaks. `attrRows` is in `debug.ts`, with a test in `test/debug.test.ts`. In `views/debugger.tsx`, the span inspector (Status, Go deeper, Attributes, Events, Logs from this span) and the crash inspector (Inspector, Where it broke, Next) use these. The panic header is now a tinted banner with `Pill square tone="bad"`.
  - **Verified (2026-12-01):** vite on the change, against a local gateway holding test traces and crashes.
    - Headless Chrome in light, dark and 390 px, on the error trace's `source.Resolve` span, every span of the `/v1/source/file` trace, and a crash: no console errors and no sideways scroll. The page text holds no `/home/`, `/Users/`, `/root/` or `file://`, though the raw trace answer has a `/home/` path. `code.file.path` reads `src/source/service.go` on one line.
    - `npx tsc -b` clean; `node --test test/*.test.ts` 441 pass, 0 fail, 1 skipped.
  - **Deployed (2026-12-01, about 03:20Z):** main d56e0f5 on the demo, version `v0.1.3-81-gd56e0f5`, `public` true. The page, `/api/v1/base/info` and the main bundle with the 16 files it loads hold no repository link, no `0x19` and no `pages.dev` host; the only email is `git@github.com` (docs example). About and Settings have no update button and send no `base/update` request. `#/debugger` and its traces, crashes and runs addresses show the public intro page, with no console errors and no sideways scroll.
- 2026-12-01: the agent run page reads like the canvas Run frame.
  - **Asked:** the agent run page should look like the Debugger canvas's Run frame, as the overview, trace and crash pages now do.
  - **Found (the running UI against the canvas Run frame, 2026-12-01):**
    - The run page was one column: the run's facts, then a list of events with their whole text.
    - The canvas has three panes: on the left the other runs, the run's facts and where its time went; in the middle a table of events (number, time into the run, type, what happened) with the picked row marked; on the right an inspector for the picked event.
    - The gateway numbers a run's events, and a number can be missing (the test run below has no #9). The old page did not say so.
  - **Decided:**
    - Reuse the trace page's parts: `LeftPanel`, `RightPanel`, `InspectorHead sentence`, `Facts keys`, `Sec sentence`, and `useHashQuery` for `?event=` (the picked event lives in the address, so a link opens it; `?event=none` closes the inspector).
    - Pick the last failed tool result by default, else the last event, because that is what a person opens a failed run for.
    - Mark the picked row with the theme's `warning` colour (a tint and a 3 px bar), which reads in light and dark.
    - Show a peer id cut to its last 8 characters with a Copy button; the full id is in its title.
  - **Built:** in `views/debugger.tsx`, `RunSide` (other runs, `RunFacts`, `RunTime`), `useRunEvents` (reads on from the last number while the run is live), `EventRow` and `EventDetail` (tool name and text, When, the raw row with Copy), `eventLine`, a "Missing #n" note for gaps, and sentence-case column heads. The panes go into the workbench's side slots, so they fold away at the same widths as on the trace page.
  - **Verified (2026-12-01):** vite on the change, rebased on main df23885, headless Chrome with the run API answered by a test run of 13 events and 5 runs (nothing of it ships).
    - 1440 px light and dark, 1100 px with `?event=5`, 390 px, and `?event=none`: 13 rows; event 11 (the failed Bash) picked by default and event 5 with `?event=5`; the inspector hidden at 1100 px, both side panes hidden at 390 px, and the inspector closed with `?event=none`; no console errors, no sideways scroll; the page text holds no `/home/`, `/Users/`, `/root/` or `file://`.
    - `npx tsc -b` clean; `node --test test/*.test.ts` 455 pass, 0 fail, 1 skipped; `vite build` output holds no repository link, `0x19` or `pages.dev`, and only the `git@github.com` email.
- 2026-12-01: adding a probe reads like the canvas Probe frame, and starts from the line's toolbar.
  - **Asked:** the code page's probe form should look like the Debugger canvas's Probe frame, as the overview, trace, crash and run pages now do.
  - **Found (the running UI against the canvas Probe frame, 2026-12-01):**
    - The form was a strip above the code: a Build select, Snapshot or Logpoint, and one sentence on the limits. It opened only from the toolbar's Add probe button.
    - The canvas puts the form in the right inspector with sections (What it does, Where, Keep, Masked before it leaves the service, Ends after) and the buttons at the foot, and puts Add probe in the selection bar that opens on a line.
    - The canvas also shows Recording probes, an "Only when" condition and a choice of instances. ahto's probes have none of these (`src/debug/probes.go` takes a service, version, file, line, kind and logpoint message), so the form leaves them out. (Recording probes built 2026-12-02, PRD 0002 chunk 91; the condition and the instances are still not built.)
    - The numbers the form shows come from the gateway and the Go probe SDK: `ProbeHits` 5, `ProbeTTL` 30 minutes (to wait for approval, then to stay live) and `ProbesPerBuild` 2 in `src/debug/probes.go`; `MaxDepth` 3, `MaxBytes` 16 KB, `MaxString` 256 and the 13 secret names in `sdk/go/probe/capture.go`.
    - On the local gateway, `main` resolved to a41a947 while local git's main was d56e0f5 at first; the "runs another commit" warning compares the build with the commit the page resolved, which is right.
  - **Decided:**
    - Reuse the shell's `RightPanel` (with a new `open`, so the form shows the panel even when the person had folded it) and `InspectorHead`, `Sec`, `Facts`; below `xl`, where the panel is hidden, the same form shows inline above the code.
    - Put Add probe in the selection bar for a single line only, since a probe sits on one line. It sets that line in the address and opens the same form as the toolbar button, so there is one form and one state.
    - Keep the limits and secret names as constants in `debug.ts` with a test that reads the Go sources, so a change there fails the UI tests rather than showing a stale number.
    - Say when the build runs the commit shown ("lands on line n as you see it"), or the commit with changes on top, as well as when it runs another commit.
  - **Built:** `PROBE_CAPTURE` and `PROBE_SECRETS` in `debug.ts`, with a test in `test/debug.test.ts`; `RightPanel open` in `views/workbench.tsx`; `ProbeForm` in `views/code-file.tsx` as the inspector (What it does, Where with the running build and the commit note, Keep, Masked chips, Ends after, Cancel and Ask for approval, and the note that nothing runs until a person approves it); `probe` on `useSelectionBar` in `views/selection-bar.tsx` with the Add probe button.
  - **Verified (2026-12-01):** vite on the change against the local gateway, headless Chrome with `/v1/debug/targets` answered by a test service `shop-api` with two builds (nothing of it ships), on `src/debug/probes.go` line 92.
    - The selection bar shows Blame, Why, History, Callers & tests, Copy link and Add probe; Add probe opens the form in the right panel (320 px) at 1440 px, inline at 1100 px and 390 px, in light and dark. The build at the page's commit reads "lands on line 92 as you see it"; the build at another commit shows the warning and a link to line 92 at that commit. No console errors, no sideways scroll, and the page text holds no `/home/`, `/Users/`, `/root/` or `file://`.
    - `npx tsc -b` clean; `node --test test/*.test.ts` 456 pass, 0 fail, 1 skipped; `vite build` output holds no repository link, `0x19` or `pages.dev`, and only the `git@github.com` email.
- 2026-12-01: a probe's hits have a page of their own that reads like the canvas Snapshot frame.
  - **Asked:** the Debugger's other pages should look like the canvas, as the overview, trace, crash, run and probe-form pages now do; next was the Snapshot frame.
  - **Found (the running UI against the canvas Snapshot frame, 2026-12-01):**
    - A probe's hits showed only as a list under the probe on the probes page: a hit number, a time and the values as text. No page showed one hit with the code it stopped on.
    - The canvas shows one hit per page: the code at the build that ran with the probe's line marked and the values written after it, a table of the hits, the picked hit's variables as a tree with masked and cut values marked, and the request's trace beside it.
    - The gateway has no call that reads one probe by id, so the page finds it in `ListProbes` (up to 20 pages of 500). `ListLogs` with `probe_id` answers the hits newest first, with the values as `var.*` attributes; lists and maps arrive as JSON, and `[redacted]` and `[cut]` (from `sdk/go/probe/capture.go`) can sit at any depth.
    - The canvas also shows a "Changed since the last good build" view and watches. ahto has neither, so the page leaves them out.
  - **Decided:**
    - One address per hit, `#/debugger/probe/<id>?hit=n`, with hit 1 the oldest, so a link names a hit that stays the same as new hits arrive. "Hit n" in the probes page's list links to it.
    - Reuse the shell's `LeftPanel`, `RightPanel`, `InspectorHead`, `Sec`, `Facts`, the crash page's `Excerpt` (with a `probe` flag for the header and the warning colour on the line) and `useHashQuery`, `useLoad` and `LIVE_EVERY`, so the page refreshes while the probe is live and stops when it has ended.
    - Show a masked value as "masked" with a lock, and a cut one as "cut (over the budget)", never the marker text, and count both for the hit.
  - **Built:** `probePageAt`, `valueTree`, `hitMarks`, `valueShort`, `PROBE_MASKED` and `PROBE_CUT` in `debug.ts`, with tests in `test/debug.test.ts`; in `views/debugger.tsx`, the `probe` route, `ProbeView` and `ProbeBody` (header, Earlier and Later hit, Open in the code browser, Copy link, the code at the build that ran with the values on the line, or a note when that build's code is not in the lake), `ProbeSide` (This hit and Probe facts), `HitTable`, `HitDetail` (Variables with Copy as JSON, or the log line for a logpoint, and the trace and span) and `ValueRow` (the tree).
  - **Verified (2026-12-01):** vite on the change, headless Chrome with the probes and logs calls answered by a test probe on `shop-api` with four hits (one with no trace) pointing at a real lake commit's `src/debug/probes.go` line 126 (nothing of it ships).
    - 1440 px light and dark: "Snapshot at probes.go:126", four rows, hit 4 picked, the values after line 126, both side panes. 1100 px: the inspector folds below the code. 390 px: both panes fold into cards. `?hit=2` picks hit 2 and its trace reads "—". A logpoint reads "Logpoint at …" with the log line in the inspector. No console errors, no sideways scroll, and the page text holds no `/home/`, `/Users/`, `/root/` or `file://`.
    - `npx tsc -b` clean; `node --test test/*.test.ts` 460 pass, 0 fail, 1 skipped; `vite build` output holds no repository link, `0x19` or `pages.dev`, and only the `git@github.com` email.
  - **Deployed:** f01bf08 on the demo at 04:07 UTC; the server reports `v0.1.3-91-gf01bf08`. The deploy is recorded in study 0007. Checked on the live demo on 2026-12-01:
    - `https://demo.ahto.dev/`, `/api/healthz` and `https://ahto.dev/` answer 200.
    - The page, its entry script `/assets/index-bP6t4QjL.js` and the 116 scripts and one stylesheet they load hold no `0x19` or `pages.dev`, and no link to the repository. The only email is `git@github.com`, a docs example. The only local paths are the `/Users/you/…` and `/home/you/…` examples in the add-repository form and the docs.
    - In headless Chrome, About and Settings show no update button and send no `base/update` request. `#/debugger` and `#/debugger/probe/x` show the public intro. None of the four pages logs a console error.
- 2026-12-01: two canvas frames are left unbuilt until the gateway has their data.
  - **Asked:** that the Debugger's pages look like the canvas, with real data only.
  - **Found (main at 6e8cbb6, 2026-12-01):**
    - **Step through a recording** steps through the values a record probe kept, line by line. The gateway refuses a record probe: `src/debug/service_probes.go` answers "kind record needs the build rewriter, which is not built yet". So there is no recording to step through. Chunk 3 plans record probes. (Built 2026-12-02, PRD 0002 chunk 91.)
    - **Agent session** lists the MCP calls an agent made in one session. The gateway keeps no such list: its MCP middleware in `src/protocol/mcp.go` only calls `refreshSoon`, and nothing under `src/protocol` stores or audits a tool call.
  - **Decided:** neither page is built. A page with no data behind it would show made-up rows. Each page is built when its data exists: record probes for the first, a stored log of each session's MCP calls for the second. Both are gateway work.
- 2026-12-01: the code browser's Explorer lists the open probes in the repository, as the canvas Probe frame does.
  - **Asked:** that the Debugger's pages look like the canvas, with real data only.
  - **Found (the canvas Probe frame against the running UI, 2026-12-01):**
    - The canvas puts a "Probes in this repository" list under the file tree: per probe, a kind mark (a dot for a snapshot, a diamond for a logpoint), the file and line in monospace, and a line saying the kind and what it caught ("snapshot · 12 of 20 hits", "logpoint · 38 lines"). The code browser showed no probes at all outside the Debugger.
    - `ListProbes` fills each probe's `code` with the lake repository its build maps to (`src/debug/service_probes.go`); `code.repository` is the same id the code browser's address carries, so the list needs no new call.
    - The Debugger reads its probes and runs lists again every 5 seconds, from a constant local to `views/debugger.tsx`; the Explorer list needs the same interval.
  - **Decided:**
    - Show only open probes (waiting for approval or live) whose line maps to the repository on the page, in the probes page's order. A probe waiting for approval says so instead of a count. Each row links to the probe's page, `#/debugger/probe/<id>`, with the full path and the service in its title.
    - Hide the list when there are none, on a public gateway, when debugging is off (`debugOff`), and when `ListProbes` is among the denied calls, so the browser never asks for what the server refuses.
    - Move `LIVE_EVERY` to `debug.ts`, so the Debugger and the Explorer share one refresh interval.
  - **Built:** `repoProbes` and `LIVE_EVERY` in `debug.ts`, with a test in `test/debug.test.ts`; `RepoProbes` and `RepoProbeList` in `views/workbench.tsx`, under the tree in the Explorer; `views/debugger.tsx` imports `LIVE_EVERY` instead of its own copy.
  - **Verified (2026-12-01):** vite on the change against a local gateway over a copy of the lake, headless Chrome with `ListProbes` answered by test probes (nothing of it ships): three open probes in `github.com/golang/example` (one waiting, one logpoint, one live snapshot), one ended, and one in another repository.
    - 1440 px light and dark, overview and file pages, and 1100 px: the list shows the three open probes under the tree, "main.go:61 / snapshot · waiting for approval", "reverse.go:9 / logpoint · 38 lines" and "hello.go:24 / snapshot · 12 of 20 hits", each linking to its probe page. 390 px: the Explorer folds away with the tree, as before.
    - No list with no probes, on a gateway answering `public`, or with `ListProbes` denied. No console errors, no sideways scroll, and the page text holds no `/home/`, `/Users/`, `/root/` or `file://`.
    - `npx tsc -b` clean; `node --test test/*.test.ts` 461 pass, 0 fail, 1 skipped; `vite build` output holds no repository link, `0x19` or `pages.dev`, and only the `git@github.com` email.
  - **Deployed:** 8267286 on the demo at 07:52 UTC; the server reports `v0.1.3-96-g8267286`. The deploy is recorded in study 0007. Checked on the live demo on 2026-12-01: in headless Chrome, light and dark, the golang/go code page shows no probe list (the demo is public) and sends no `ListProbes` request; no console errors, no sideways scroll, no local paths.
- 2026-12-01: the Explorer's probe list also matches a repository by its name.
  - **Asked:** that the Debugger's pages look like the canvas, with real data only.
  - **Found (main at 8267286, 2026-12-01):** the entry above is wrong that the code browser's address carries the repository id. The repository list and the code browser's own links put the repository's name in the address (`github.com/golang/go`; `lake-data.ts` sets `repo: r.name`). Only the Debugger's links (`codeHref` in `debug.ts`) put the id there. A probe carries the id (`code.repository`, "the lake's repository id" in `proto/ahto/debug/v1/debug.proto`). So on a page opened from the repository list, the list matched no probe. The preview missed it because it opened pages by id.
  - **Decided:** `repoProbes` takes every key the page's repository goes by: the address, and the id from the repository list when it has answered. No new call: the code page already loads that list.
  - **Built:** `repoProbes(ps, repo)` takes a list of keys in `debug.ts`; `views/workbench.tsx` passes `[repo, info?.id]`; `test/debug.test.ts` covers a page known by name and id, and one known only by name before the list answers.
  - **Verified (2026-12-01):** vite on the change against a local gateway over a copy of the lake, in headless Chrome, with `ListProbes` answered by the same test probes, which carry the id.
    - Opened by name (`#/code/github.com%2Fgolang%2Fexample`), light and dark, overview and a file page: the three rows, in order, each linking to its probe page. Opened by id: the same three rows.
    - No list with no probes, on a gateway answering `public`, or with `ListProbes` denied. No console errors, no sideways scroll, and the page text holds no `/home/`, `/Users/`, `/root/` or `file://`.
    - `npx tsc -b` clean; `node --test test/*.test.ts` 462 tests, 461 pass, 0 fail, 1 skipped.
  - **Deployed:** a6c3101 on the demo at 08:10 UTC; the server reports `v0.1.3-98-ga6c3101`. The deploy is recorded in study 0007. Checked on the live demo on 2026-12-01:
    - `https://demo.ahto.dev/`, `/api/healthz` and `https://ahto.dev/` answer 200.
    - The page, its entry script `/assets/index-D9qjVFJx.js` and the 24 files they load hold no `0x19` or `pages.dev`, and no link to the repository. The only email is `git@github.com`, a docs example. The only local paths are the `/Users/you/…` and `/home/you/…` examples.
    - In headless Chrome, the golang/go code page opened by name (light and dark) and by id shows no probe list (the demo is public) and sends no `ListProbes` request; no console errors, no sideways scroll, no local paths.
- 2026-12-01: "Changed since the last good build", the first of the four canvas parts still missing.
  - **Built:** each build in `ListTargets` now carries its counts of traces, errors, logs and crashes (`Build`
    fields 7 to 10). The store counts them in one query with `GROUPING SETS`.
  - On a crash or a probe hit, the Debugger names the build of the same service and repository that last ran
    clean, the commits since and the change near the line that broke. It shows the same on a phone.
  - The builds table has the columns Last good build, Changed since and What changed.
  - The details and the proof are in PRD 0002, chunk 88.
  - **Still missing from the canvas:** watches (the Snapshot and Recording frames), a log of each agent
    session's MCP calls, and recording probes with stepping through a recording.
- 2026-12-01: watches on a snapshot hit, the second of the four canvas parts.
  - **Built:** a snapshot hit has a Watches section: Go-like expressions worked out in the browser from the
    values the hit kept. Nothing runs in the service and no call is made. An answer that reads a masked or cut
    value, or a name that was not kept, says so. The first three watches are also columns of the Hits table.
  - Watches are kept per probe in the browser, at most 12. The details and the proof are in PRD 0002, chunk 89.
  - **Still missing from the canvas:** a log of each agent session's MCP calls, and recording probes with
    stepping through a recording (whose frame carries the same watches).
- 2026-12-02: a log of each agent session's MCP calls, the third of the four canvas parts.
  - **Built:** the Agents tab lists the agent sessions on this gateway, newest first, and opens one as a
    timeline of its MCP tool calls: the tool, the time, how long it took, what it was asked and what it
    answered. Two rpcs serve it: `debug.ListAgentSessions` and `debug.GetAgentSession`.
  - The log is in memory only (100 sessions, 1,000 calls), kept only on a loopback gateway, never offered as an
    MCP tool. Secret-looking values are masked before they are kept, and sign-in tools keep no text. The details
    and the proof are in PRD 0002, chunk 90.
  - **Still missing from the canvas:** recording probes with stepping through a recording (whose frame carries
    the same watches).
- 2026-12-02: record probes and stepping through a recording, the last of the four canvas parts.
  - **Built:** a probe can be a record probe. When its line runs, the Go probe SDK follows that goroutine and
    sends every probe site it runs while the call is on its stack as one step, with the values in scope and how
    deep below the recorded call it ran. The Debugger's recording page steps through a recording (Restart, Back,
    Step into, Step over, Step out, Run to line), marks the values that changed since the step before in the
    same call, shows the code at the build that ran with the step's values beside the line, and carries the
    snapshot watches per step.
  - **Limits:** 32 steps and 2 s a recording (`sdk/go/probe/record.go`), 64 steps over all of a probe's
    recordings (`RecordHits` in `src/debug/probes.go`), one recording at a time per agent. Migration
    `00010_record_probes.sql` widens the kind check on `debug_probes`.
  - A file at a repository's root now maps when the build's folder is named like the repository, so steps of
    such a service open in the code browser.
  - The details and the proof are in PRD 0002, chunk 91. With it, the four canvas parts missing on 2026-12-01
    are all built.
- 2026-12-02: what a live probe costs a busy service (issue 276), and the limits checked against it.
  - **Asked:** PR 157 and chunk 3 promised a measurement; none existed. A small bench with zero, one and two probes armed at a fixed request rate, the added latency (p50, p99) and CPU, one recorded run, and `PROBE_LIMITS` checked against it.
  - **Built:** `BenchmarkProbeOverhead` in `src/debug/probe_bench_test.go` and `mise run bench:probe` (next to `bench:mcp`; a Benchmark func, so `go test` does not run it). It runs the real Go probe SDK agent, polling and exporting over HTTP, in one service taking 1,000 requests a second for 5 s an arm. A request is a little CPU work and then two probe sites behind `On()`, as `sdk/README.md` shows. The gateway is a stub that answers the poll and drops the exports, so DuckDB work does not land on the service's CPU (a first version with the real store put 27 to 33 % CPU and 5 to 25 ms p99 on the service, all of it the store; `TestSDKProbe` already proves the real gateway answers the same way). No second harness was added; the bench reuses the SDK agent and the benchmark style of `bench:mcp`.
  - **Two kinds of arm.** `limit` is the product: a probe takes 5 hits and is done, and the bench asks for a new one every 50 ms, so a probe is armed for five requests at a time. `every` is the worst case the hit limit prevents: a probe that never finishes, so every request takes a hit at every armed site. "Hit" columns are the requests that took a hit; the others are all requests.
  - **Run** (2026-12-02, Apple M4 Pro, 14 cores, macOS arm64, Go 1.27.4, `-benchtime 1x -count 3`, median of the three; CPU is the whole process, so it includes the agent, the stub and the load generator):

    | Arm | Requests with a hit | p50, all requests | p99, all requests | p50, hit requests | p99, hit requests | CPU |
    |---|---|---|---|---|---|---|
    | limit, 0 probes | 0 | 18.9 us | 199 us | n/a | n/a | 5.6 % |
    | limit, 1 probe | about 495 of 5,000 | 19.9 us | 272 us | 48 us | 797 us | 6.3 % |
    | limit, 2 probes | about 500 of 5,000 | 22.6 us | 1,199 us | 74 us | 2,755 us | 6.8 % |
    | every, 1 probe | 5,000 | 49 us | 1,359 us | 49 us | 1,359 us | 10.0 % |
    | every, 2 probes | 5,000 | 58 us | 395 us | 58 us | 395 us | 13.1 % |

  - **Read:** a request does about 19 us of work here, so the numbers are the cost of a probe on a very short request. A hit adds about 30 us at p50 for one probe and 55 us for two (the capture, the call stack and the queue). While a probe is armed but nobody hits it, a request pays two atomic loads (study 0030 measured about 2 ns). The p99 columns move by a factor of three between runs (the three runs of limit, 2 probes gave 796, 1,199 and 1,199 us for all requests), so read them as "under a few milliseconds". No hit was dropped in any run (`dropped` was 0).
  - **Limits checked, none changed.** 5 hits is at most about 5 x 75 us = 0.4 ms of added work for a probe's whole life, and at 1,000 requests a second it was 6 to 7 % CPU against 5.6 % with none, with the polling included. Even the worst case with no hit limit, which `PROBE_LIMITS` rules out, cost 4 to 7.5 points of one core and kept p50 under 60 us. 2 probes per build is within that, and 30 minutes only bounds how long a probe can wait, since the hits end it first. The numbers do not argue for raising or lowering any of the four limits, so `src/debug/probes.go` and `PROBE_LIMITS` in `ui/app/src/debug.ts` stay as they are; the comment above the limits no longer says "not measured".
  - **Not measured:** record probes (64 steps, one recording at a time), a service on Linux, and a service whose hot path is long enough that a stack capture is not visible. Hits are sent from one goroutine per request; a service taking thousands of hits a second from one site is stopped by the 5-hit limit long before that.
- 2026-12-02: runs a sandbox VM sends, and a live check of a tool-calling run (issue #277, first chunk).
  - **Asked:** show the runs that a peer's sandbox VM ran in the Debugger, with the peer and state, and check a run that calls tools live.
  - **Found:**
    - A run dispatched to a peer is already one row in the caller's run table (RFC 0024, RFC 0030): `dispatchTo` in `src/agent/dispatch.go` makes it with `begin`, assigns it to the peer's name, and `follow` in `src/agent/runs.go` writes the peer's events (tool calls, tool results, usage, patch) to it. The peer's own table holds the same run with a `dispatched` event. So the Runs tab already lists sandbox runs with peer and state; the tab shows the Peer column.
    - The store could filter by peer (`runs.Filter.Peer`) but `ListRuns`, the REST route, the MCP tool and the CLI could not. A person or agent debugging one peer's sandbox had to page through every run.
  - **Decided:** add one optional `peer` field to `ListRunsRequest` (field 5). REST (`?peer=`), the MCP tool `agent_list_runs`, the gateway SDK and `ahto agent runs --peer` get it from the one proto field. No new store code and no parallel list.
  - **Built:** the `peer` field, its use in `ListRuns` (`src/agent/runs.go`), the `--peer` flag (`cli/agent.go`), a test in `TestRunsAreRecorded`, and the line in `docs/agents.md`.
- 2026-12-03: tool calls on the run row (issue #399, follows the usage columns of #277 / #401).
  - **Asked:** a run row had state, peer, usage and turns but no count of tool calls.
  - **Found:** the run recorder (`follow` in `src/agent/runs.go`) is the one place every run's tool_call and tool_result events pass, for local, dispatched and chat runs alike, and it already ends the row with usage. Counting there needs no second counter.
  - **Built:** `tool_calls` and `failed_tool_calls` on `Run` (proto fields 22 and 23), as columns of `runs` (migration 00011) beside `turns`. The recorder counts each tool_call event and each tool_result with `is_error`, and writes the counts with the usage when the run ends, even when the agent sent no usage event. They are in the `runs` and `run_changes` SQL views and the `run_summary` function, and `ahto agent runs` shows TURNS, TOOLS and FAILED.
  - **Not built:** the UI column (follow-up issue, area/ui). Rows made before the migration read 0.
  - **Verified (2026-12-02, macOS arm64):** a scratch gateway (own data dir, free port) with the `ollama` agent pointed at a fake OpenAI-style model that answers a tool call and then "Done.". `ahto agent run` showed `> ls {"dir":"."}`, the tool error and the answer. `GET /v1/agents/runs` listed the run as `finished`, agent `ollama`, model `m1`, 2 turns, 8 in and 3 out tokens. `?peer=<this peer>` returned 1 run, `?peer=elsewhere` returned 0. The events were 1 to 8: queued, assigned, running, prompt, tool_call, tool_result, answer, finished.
  - **Not verified:** a run on a real sandbox VM. Firecracker needs Linux with KVM; this Mac has neither. `TestSandboxedRun` and `TestDispatchTwoPeers` cover the host side with a fake sandbox. The Runs tab does not yet filter by peer, and the run row has no tool-call count (follow-up issues).
- 2026-12-03: a real sandbox VM run, checked live (issues #400 and #277).
  - **Asked:** list the runs a sandbox VM sends with `ahto agent runs --peer`, and check a run that calls tools, on a Linux KVM host.
  - **Found:** `TestDispatchLive` (the existing live test) was stale and failed on main: the dispatch share rule (RFC 0030) refused its repository with "is not shared with network". It also hid the stream error. The privilege split of RFC 0028 has merged (`ahto sandbox host`), The first live test ran both sides in one root process; a two-gateway run through the CLI followed (see the CLI bullet below).
  - **Built:** the live test gets its share and reports a stream error. It now also reads the run as the CLI and the Debugger do: `ListRuns` with `peer` set returns the run, `finished`, with 1 tool call, 0 failed, 1 input and 1 output token; `peer=elsewhere` returns none; `ListRunEvents` returns state, prompt, tool_call, tool_result, answer, patch; the peer's own table holds the same run with a `dispatched` event. No product code changed.
  - **Verified (2026-12-03, a Linux test host, x86_64, KVM):** `TestLive`, `TestLiveHost` and `TestDispatchLive` pass as root. The sandboxed stub agent's run: first event after about 0.8 s, done after 0.9 s; caller row `finished on linux, 1 tool calls, 1 in, 1 out`; caller events `state,state,state,prompt,tool_call,tool_result,tool_result,answer,patch,state`; peer events `state,state,dispatched,state,prompt,tool_call,tool_result,tool_result,answer,patch,state`. The real `claude` run, with a made-up key, reached the model API through the route and ended failed ("Invalid API key"), with a row on the peer.
  - **Verified through the CLI (2026-12-03, same host):** a user-level peer gateway backed by a root `ahto sandbox host`, plus a caller gateway; `ahto agent run --on box --provider firecracker ...` finished (`2 turns`, one Bash call, a README patch) and `ahto agent runs --peer box` listed `claude box finished` with 2 turns, 1 tool call, 0 failed. The caller's Debugger, Runs tab, shows the row with the peer `box`, state, model and tokens; the run page shows Turns 2, the tool_call and tool_result events and the peer. The model API there was a local fake with a made-up key, so no key or token was used. A browser screenshot was taken and kept out of the repository. The setup notes are in RFC 0030, "Live check on a Linux KVM host".
  - **Not verified:** a real `claude` run with a real model that calls a tool (it needs a key or token). The Runs table itself has no turns or tool-calls columns (the CLI table has); the run page shows turns and the tool events.
- 2026-12-02: the build rewriter, first chunk (issue 275, still open).
  - **Built:** `src/debug/rewrite` puts a guarded probe site before every statement of a Go file, on the same line, so
    no line moves, and returns the file's site table. `probe.SiteAt` in the SDK makes a site before the service starts
    its agent; `probe.Start` adopts it. Record probes follow these sites like hand-placed ones.
  - **Not built (follow-up issues):** the `-toolexec` wrapper (it must add the SDK to the importcfg), delivering the site
    table to the gateway so it refuses a probe on a line with no site, and capturing values with types.
  - The design and the reasons are in Study 0030, "The build rewriter, first chunk".
- 2026-12-03: the build rewriter, second chunk (issues 395, 396, 397; closes 275).
  - **Asked:** run the rewriter inside a real build, tell the gateway which lines have a site, and capture values with
    types so nothing escapes to the heap while a site is off.
  - **Built (395, the wrapper):** `entrypoint/probebuild` is a `-toolexec` wrapper: `go build -toolexec probebuild ./...`.
    It rewrites the packages of the main module (limit them with `AHTO_PROBE_PACKAGES`, a comma list of import path
    prefixes; `AHTO_PROBE_MODULE` names the module directory), writes the rewritten file to a temp dir under a
    `//line <path>:1` first line, and adds `sdk/go/probe` and `context` (with their export data from
    `go list -export -deps`, kept 60 s on disk) to the compile's and the link's `-importcfg`. For `compile` and `link`
    it changes the answer to `-V=full` (a devel line with a hash of the wrapper's rewriter version and config), so the
    build cache does not serve plain objects for a probe build. Site file names get the `-trimpath` mapping, so they are
    the names `runtime.Caller` reports. Vendor, the module cache, the SDK itself, test, generated and cgo files, and a
    package that fails to rewrite or type-check are compiled plain. A test builds a small app with the wrapper, with and
    without `-trimpath`, arms a probe and sees the hits; `go vet` and a second (cached) build pass.
  - **Built (396, the site table):** `probebuild publish -receiver <otlp address> -service S -version V [-trimpath]
    [packages]` lists the same packages, runs the rewriter and sends the table to `POST /v1/sites` of the gateway's
    OTLP receiver (loopback only, in batches of about 4,000 sites, a file never split). It is a command apart from the
    build on purpose: a build served from the cache runs no compile, so a table collected by the wrapper would have gaps.
    The gateway keeps one row per file of a build (`debug_sites`, migration 00012, pruned with the rest of the debug
    data). `CreateProbe` refuses a line with no site in a build that has a table, and says why and which lines are
    nearest; a build with no table (older, or made without the wrapper) is not checked. The new `GetProbeSites` RPC
    (`GET /v1/debug/probes/sites`) lists a file's probeable lines and their captured variables, so the code view can show
    them; the view itself is a follow-up.
  - **Built (397, typed capture):** with go/types the rewriter captures the parameters and locals in scope at a site:
    integers as `Int64`, floats as `Float`, bools as `Bool`, strings as `String`, and the length of a slice, map or
    channel as `name.len`. Pointers, structs, interfaces, funcs and errors are left out. At most 8 variables per site,
    innermost scope first. A function literal captures only its own scope; a shadowed predeclared name (a user `len`)
    turns that capture off; any type error means no capture. Every capture is a typed argument of `Hit`, so the
    values are not boxed unless the site is on. `TestSitesDoNotEscape` builds a file with and without sites with
    `-gcflags=-m` and fails on a new "moved to heap".
  - **Found while measuring:** the first full build failed on 4 files where every guard carried the function's own
    `ctx`, which left the `context` import unused. The rewritten file now declares `var _ _ahtocontext.Context`. A unit
    test on sample files did not hit this; a build of the whole gateway did.
  - **Measured (2026-12-03, Apple M4 Pro, other work running, so best of four runs):** a site before every statement in
    all of `src` (38,316 sites in 386 files, 8.1 MB of site table, made in 2 s):

    | | plain | with sites |
    | --- | --- | --- |
    | Gateway build, cold cache | 39 s | 55 s |
    | Gateway binary | 205.5 MB | 227.7 MB (+11 %) |
    | `identity` Authorize | 316 ns | 415 to 428 ns |
    | `identity` SessionGet | 11.7 ns | 28 to 33 ns |
    | `lake` SeenHas | 70 ns | 115 to 120 ns |

    Allocations did not change (0 B/op on Authorize). **Read:** a site at every statement costs a load and a branch per
    statement, which is large on loops of a few nanoseconds and invisible next to a request. That is why a build picks
    packages (`AHTO_PROBE_PACKAGES`) rather than everything. The numbers are from a laptop under load: treat them as a bound.
  - **Decided:** the table is sent by a command, not by the wrapper (cache hits); capture covers only plain values (a
    struct or pointer would need a copy or a pointer kept alive, which is the escape the issue forbids); a build with no
    table is not checked, so older builds and plain builds keep working.
  - **Not built (follow-up issues):** the code view marking probeable lines (UI), capturing errors and struct fields,
    a persistent export-data cache (the 60 s one is per machine and temp dir), and a change of the SDK source not
    invalidating the compile cache key.
  - **Built (434 and 433, 2026-12-03):** the wrapper's cache key now includes the SDK. **Found:** a rewritten package
    that does not import the SDK itself (most of a service) is keyed by cmd/go on its own files and imports, so after
    an SDK source change it stayed cached against the old SDK, and the link failed with `fingerprint mismatch:
    .../sdk/go/probe has X, import from .../lib expecting Y` (reproduced by the new test before the fix). **Decided:**
    `sdkHash` hashes the SDK package's `.go` files (not tests) plus the module's `go.mod` and `go.sum`; it goes into the
    `-V=full` line the wrapper prints (so every compile and link key changes) and into the export table key. The rewriter
    version went to 3. The 60 s temp-dir table became a persistent one under `$GOCACHE/ahtoprobe` (or the user cache
    dir `go-build/ahtoprobe`), keyed by Go version (from the tool path's `GOROOT/VERSION`), SDK hash, module root and
    build environment; there is no time limit, an entry whose export files are gone is listed again with `go list`.
    `AHTO_PROBE_CACHE` overrides the directory. **Proof:** `TestSDKChangeRecompilesWrappedPackage` (fails before, passes
    after) and `TestSDKExportsPersist` (second lookup answers with no `go`, a changed SDK file lists again).
    **Not covered:** `-overlay` edits of SDK files are not hashed (the hash reads the disk).
  - **Asked (432, 2026-12-03):** typed capture left errors, structs and other non-plain values out. Add errors
    (nil or message) and plain struct fields, without escapes or large cost.
  - **Found:** the SDK already reads values by reflection (`probe.Any`: depth 3, 64 items, 16 KB per hit, secret names
    redacted, `Error` called on errors), so no new capture path was needed. The rewriter was the gap: it never passed
    such values. A pointer or a slice inside an `any` makes what it points to escape to the heap, which is the cost the
    typed slots avoid.
  - **Built (432):** the site table and the typed capture now pick two more kinds. (1) A static type with `Error`
    (`error` or an interface that embeds it) goes in the new slot `probe.Err`, which reads the type and the `Error()`
    text at once (a panicking `Error` gives `[Error panicked]`), keeps nothing, and shows `nil` for a nil error. It is
    shown as `{"type":"*fmt.wrapError","error":"..."}`. (2) A struct that holds only numbers, bools, strings, arrays
    and structs of them (and `time.Time`) and is at most 1 KB goes in `probe.Any`, so its fields, unexported ones too,
    are read within the same depth, item and byte limits as any other value; a field whose name looks secret is
    redacted. A struct with a pointer, slice, map, interface or func is still left out, as is a pointer.
    `TestSitesDoNotEscape` now has a struct and an error parameter and still finds no new "moved to heap".
  - **Decided (432):** a struct is copied only when it is plain, because a copy of one that holds a pointer would move
    the pointee to the heap in every run. Pointers to structs, other interfaces and funcs stay out; they need a
    different mechanism (see the follow-up).
  - **Asked (468, 2026-12-03):** capture pointers, interfaces and funcs in probe sites, with no heap escape when the
    site is off.
  - **Found:** the guard already builds the values only inside `if site.On()`, but escape analysis ignores branches:
    a pointer that flows into `Hit`'s `...Var` (an `any` that is queued) escapes in every run. The fix is the
    callee, not the guard: a function whose parameter does not leak (checked by the compiler) lets the pointer stay
    on the stack.
  - **Built (468):** four slots in `sdk/go/probe/capture.go`, picked by `src/debug/rewrite/capture.go`. `probe.Ptr`
    (generic, `*T`) copies the pointee into an `Any` when it is plain and at most 1 KB, so `*T` itself does not
    escape; nil shows `nil`. `probe.Ref` shows any other pointer by type only (`*pkg.T` or `nil`). `probe.Type` shows
    an interface other than `error` by dynamic type or `nil`; `probe.Func` shows a func by type or `nil`.
    `TestSitesDoNotEscape` now has pointer, interface and func parameters and finds no new "moved to heap";
    `BenchmarkSiteOffPointers` shows 0 allocs/op with the site off.
  - **Decided (468):** a struct that holds a pointer, slice, map, interface or func is still left out, and so are
    the pointees of such pointers and the values inside an interface: copying them into an `any` leaks what they
    point to. They would need field-by-field slots from the rewriter (follow-up). A named pointer type is left out
    because `Ptr`'s `*T` cannot be inferred for it. `Ptr` reads shared memory when the site is on, so a concurrent
    writer shows up as a data race under `-race`; the same holds for any read of a shared value.
- 2026-12-03: cost of an off site (issue 435, follow-up of 397).
  - **Asked:** a site at every statement cost 30 to 65 percent on tiny hot functions (Authorize, SessionGet, SeenHas
    above). Consider a site filter (skip small leaf functions, or a package allowlist).
  - **Found:** `Site.On` made a nil check, then two atomic loads (the site's probe, then its agent) and, with an agent,
    a third for a recording. It was also too big to inline into the guarded function, so each statement paid a call
    and its register spills. Reading the code: a recording only begins from a site that has a probe set, so one
    counter of armed sites is enough to know that nothing at all is on.
  - **Decided:** fix the check, not the placement. A filter would make lines unprobeable (the site table would refuse
    a probe there), which is the product failing quietly in the functions people most want to look at. Instead `On` is
    now `if hot.Load() == 0 { return false }; return s.on()`: one load of a counter shared by all sites, and it
    inlines. `hot` counts the sites with a probe set; `arm` and the expiry in `Hit` keep it in step. It may count a
    site whose hits are used up until the next poll, never the other way round, so no armed site is missed.
    The placement stays as it was; a package filter is still `AHTO_PROBE_PACKAGES`.
  - **Built:** `sdk/go/probe/probe.go` (`hot`, `On`, `on`, `arm`, `Hit`), `TestArm` checks the counter returns to
    zero, `sdk/go/probe/site_bench_test.go` (`BenchmarkSitePlain`, `BenchmarkSiteOff`).
  - **Measured (2026-12-03, Apple M4 Pro, `go test -bench Site -count 6 ./sdk/go/probe`, both functions
    `//go:noinline`, a function of 4 statements with a guard before each, the way the rewriter writes it):**

    | | before | after |
    | --- | --- | --- |
    | plain function | 1.2 ns | 1.2 ns |
    | guarded function, all sites off | 5.0 ns (4.2x) | 1.77 ns (1.5x) |
    | cost per site | about 0.95 ns | about 0.14 ns |

    **Not re-measured:** Authorize, SessionGet and SeenHas on a full instrumented gateway build; the microbenchmark is
    the bound to expect, and the first one to rerun when a build with sites is next timed.
- 2026-12-04: debug reads under `allow_remote` open behind sign-in (issue #780); RFC 0021 has the detail.
- 2026-12-06: `debugService` marks the debug server with `protocol.allow_remote` on every path (it did on the closed
  path only), so the agent session log keeps its loopback-only rule there too (Chunk 4).
  `TestDebugReadsUnderAllowRemoteNeedSignIn` no longer marks the server itself and checks `ListAgentSessions` in all
  three cases.
- 2026-12-12: the probe list draws a window of its rows once it holds more than 60 (study 0073, "a windowed probe
  list", issue #1603). Up, Down, Page Up, Page Down, Home and End move through all rows with one tab stop, and a
  windowed table says its row count (`aria-rowcount`) and each row's place (`aria-rowindex`). The browser's find in
  page sees only the drawn rows; a "Filter probes" box over the whole loaded list (file:line, service, state,
  message, people; Escape clears it; it says "12 of 500") is the way to search all of them.
- 2026-12-12: the hit list of a probe's page is drawn as a window too once it holds more than 60 hits (study 0073, "the
  hit list windowed too", PR 9), with the same keys, row counts and one tab stop as the probe list. A "Filter hits" box
  (number, time, trace, shown values or log line, watch answers; Escape clears it; it says "110 of 500") searches all
  of them; the browser's find in page sees only the drawn rows. The probe and hit lists share one matcher, one box and
  one window hook.
