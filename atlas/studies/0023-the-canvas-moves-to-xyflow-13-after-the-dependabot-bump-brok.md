---
kind: study
number: 23
title: The canvas moves to xyflow 13 after the Dependabot bump broke the UI build
status: done
date: 2026-11-28
public: false
summary: "PR #43 moved the UI to @xyflow/react 13, TypeScript 7 and Vite 8 without touching the canvas, so main's UI build failed; three API moves in canvas.tsx fix it, and the canvas behaves the same as on 12."
---

## The question

Main's UI build broke after PR #43 (Dependabot's ui-major group, merged as `47d9d72`). It moved
`@xyflow/react` from 12.12.0 to 13.0.2, `typescript` from 5.8.3 to 7.0.2, `vite` from 6.4.5 to 8.3.8,
`@vitejs/plugin-react` from 4.7.0 to 6.3.0 and `@types/node` from 22 to 26. What must change for the
canvas to build again, and does it behave as it did on 12?

## What we believed

That only the canvas would break, because it is the one view on xyflow, and that TypeScript 7 and
Vite 8 would build the rest unchanged.

## Method

- `npx tsc --noEmit` on origin/main at `14c898c` (2026-11-28), in a scratch copy of `ui/app` with
  main's package files installed.
- Read `@xyflow/react` 13.0.2's and `@xyflow/system` 1.0.0's type definitions for the removed exports.
- After the fix: `npx tsc --noEmit`, `npm test` and `pnpm run build`.
- Preview on Vite :8098 against the demo's API, golang/go `src/fmt` canvas, headless Chrome, driven by
  CDP mouse events. At 1280 px (dark) and 390 px (light): pick the Pointer tool, drag a file card by
  160, 90, click it, read the helper, check for sideways scroll and console errors. The same plan was
  run on demo.ahto.dev, which still served the 12.12.0 build, as the baseline.

## Result

- Before the fix, `tsc` failed with 5 errors, all in `src/views/canvas.tsx`. 13.0.2 no longer exports
  `applyNodeChanges`, `useStore` or the `NodeChange[]` shape of `onNodesChange`:
  - `onNodesChange` now receives a `NodeChangeset`, a class with `toArray()` and `applyTo(nodes)`.
  - The one store hook is split into `useViewportStore`, `useNodesStore`, `useEdgesStore` and others.
    The pane's `width` and `height` are on `useViewportStore`.
- Nothing else in the UI broke on TypeScript 7 or Vite 8.
- After the fix: `tsc` is clean, `npm test` passes 308 of 308, and `pnpm run build` passes
  (2362 modules).
- Preview, 15 cards on the board, no console errors at either width:

  | Case | 12.12.0 (demo) | 13.0.2 (Vite :8098) |
  |---|---|---|
  | Drag a card, 1280 px | moved, translate(16px, 324px) to translate(248px, 455px) | the same |
  | Helper after a click, 1280 px | sheet, 580 px, pane 596 × 676 | the same |
  | Drag a card, 390 px | | moved |
  | Helper after a click, 390 px | | sheet, 278 px |
  | Sideways scroll | none | none |

## What it means

- The canvas keeps only position and size changes, as before: it builds a new `NodeChangeset` from the
  filtered `toArray()` and applies it.
- The helper reads the pane's size from `useViewportStore`, and the numbers match 12's.
- The live demo was deployed from the package files before PR #43, so it still runs 12.12.0. With this
  fix on main, the ahto session can deploy main's own package files.
- A Dependabot major group that touches `@xyflow/react` needs the canvas migrated in the same PR.
- CI could not have caught it. PR #43's `check` job passed in 1m26s. Its list (fmt, tidy, mod, proto,
  vet, lint, test, vuln, build, docs:public) has no UI step, and the job sets
  `MISE_DISABLE_TOOLS=node,pnpm`, so CI never type-checks or builds `ui/app` (run 46123579285,
  2026-11-28). A UI typecheck and build in CI belong to the engine's side (`ci/checks.json` and
  `.github/`), so this is handed to the ahto session.
