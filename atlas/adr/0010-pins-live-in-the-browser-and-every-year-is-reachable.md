---
kind: adr
number: 10
title: Pins live in the browser and every year is reachable
status: accepted
date: 2026-11-27
public: false
summary: "Repositories are pinned to Home in the browser's storage (like the theme), so pinning works on a read-only gateway, and the code overview shows five year chips plus an Earlier select that lists every year with commits."
---

## Context

- The owner, 2026-11-27, on `#/home`: "not able to pin repositories here". Home showed the first three
  repositories the lake listed, and nothing could change which.
- The overview's year chips stopped at four years ("All time 2026 2025 2024"). The owner: "repositories
  can have more date so fix this". golang/go has commits in every year from 2008, plus four in 1972,
  1974 and 1988 (Study 0021).

## Decision

- **Pins live in the browser.** `ui/app/src/pins.ts` keeps an ordered list of repository names under
  `localStorage["ahto.pins"]`. It works the way `devmode.ts` does: one value, its listeners, and
  `usePins` built on `useSyncExternalStore`.
  - Pins are not stored on the gateway, so pinning works on the public demo, which is read-only, and
    no change to the engine is needed.
  - Home shows the pinned repositories first, in pin order, then fills up to three with the rest
    (`homeRepos`).
  - Settings' "Reset layout" clears the pins, as it clears the other layout keys.
- **Every year is reachable.** The overview shows "All time" and the five newest years as chips. Every
  earlier year that has commits is listed in an "Earlier years" select, newest first.

## Consequences

- Pins do not follow a person from one browser to another. If that is ever wanted, a server-side store
  can take over without changing `usePins`.
- A pin of a repository the lake no longer lists is left out of Home, but kept in storage.
- The row of year chips stays short at phone width (checked at 390 px). No year is hidden.
