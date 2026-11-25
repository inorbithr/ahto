---
kind: study
number: 11
title: A deploy breaks tabs opened before it
status: done
date: 2026-11-25
public: false
summary: "A tab opened before a deploy failed to load lazily loaded pages, such as file history, because their old chunks were gone. The UI now reloads into the new build once a minute at most, and otherwise shows an \"ahto was updated\" card with a Reload button."
---

## The question

On 2026-11-25 the owner opened `#/code/github.com%2Fnodejs%2Fnode/commits/HEAD/src/aliased_buffer.h` on the public demo. The page showed: "Failed to fetch dynamically imported module …code-history-CMQMA_38.js". Why, and how does the UI stop showing it?

## What we believed

We thought the history page itself was broken.

## Method

- Read how the page loads. `HistoryView` and `CommitView` are `lazy(() => import("./code-history.tsx"))` in `ui/app/src/views/code.tsx`. Security, Query, the canvas and the lenses load the same way.
- Wrote `stale-check.mjs` in the session scratchpad. It:
  - serves a production build;
  - opens it in headless Chrome;
  - "deploys" under the open tab by renaming every chunk, so the old files are gone and the index points to the new ones;
  - opens the history route.
- Ran it on main's code (control) and on the fix.

## Result

The page was fine; the tab's build was gone:

- A deploy replaces `assets/` with new hashed names.
- A tab opened earlier still asks for the old name of a chunk it has not loaded yet.
- The server says 404, the import fails, and `PageBoundary` showed the raw error.

The demo's server side now keeps old chunks for a while (the ahto agent's deploy commit "keep old UI chunks, 404 for missing assets, cache headers"). That narrows the window but cannot close it. The UI now handles it too:

- `ui/app/src/new-build.ts`:
  - `isStaleBuild(err)` recognises the message in Chrome, Safari and Firefox.
  - `reloadForNewBuild()` reloads at most once a minute. It keeps the time in sessionStorage under `ahto:new-build-reload`, so a server that is really down does not loop.
- `main.tsx` listens for Vite's `vite:preloadError` and reloads. The hash route is kept, so the person lands on the page they asked for.
- When the reload is refused, `PageBoundary` (`parts.tsx`) shows "ahto was updated" with a Reload button instead of the raw error. Refused means it already reloaded within the minute, or storage is blocked.

Evidence:

| Run | Reloads | Ends on | Page shows |
|---|---|---|---|
| Control (origin/main 718dbb1) | 0 | the old build | "Failed to fetch dynamically imported module" |
| Fix | 1 | the new build, same route | the history page; no page errors |

- `test/new-build.test.ts` has 3 cases:
  - the three browsers' messages are recognised and an unrelated error is not;
  - a second reload within a minute is refused;
  - blocked storage refuses the reload.
- tsc passes. 251/251 UI tests pass.

## What it means

Any lazily loaded page is exposed to a deploy. New lazy pages need nothing extra: the listener in `main.tsx` covers them all. Recorded in PRD 0002, chunk 65.
