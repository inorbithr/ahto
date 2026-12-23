# ahto design tokens: the shared values

Decided 2026-12-22. Every surface keeps its own file in its own language, and each repository has one test that
checks its file against the values in this table. When a value changes, this table changes first, then each
surface's file and test, in one pull request per repository.

Surfaces: **web** is the ahto.dev site and the gateway UI (`ui/app`); **Term** is Ahto Term, the desktop app.

In this repository the file is `ui/app/src/tokens.css` and the test is `ui/app/test/design-tokens.test.ts`: it
reads the rows below, renders the CSS variables to hex (the neutrals are written in oklch) and fails when a
colour differs by more than 1 unit per channel. The decision is recorded in atlas study 0003.

## Shared by all three

| Token | Light | Dark | Use |
|---|---|---|---|
| amber | #ff9e1b | #ff9e1b | the mark's dot, live dots, strokes, step numbers, the site's focus outline. Never body text on light. |
| amber-ink | #9A5600 | #ff9e1b | amber used as text (labels, links, numbers). 5.67:1 on white, 5.43:1 on #FBFAF7. |
| green (live) | #22c55e | #22c55e | live / ok dots |

CSS variables in `ui/app`: amber is `--brand-amber`, amber-ink is `--amber-ink` (Tailwind `text-amber-ink`), green
(live) is `--live` (`bg-live`).

## Web only (site and ui/app)

| Token | Light | Dark |
|---|---|---|
| bg | #ffffff | #0a0a0a |
| ink | #0a0a0a | #fafafa |
| ink-2 | #404040 | #d4d4d4 |
| ink-3 | #737373 | #a3a3a3 |
| line | #e5e5e5 | #262626 |
| panel | #fafafa | #121212 |
| accent | none: buttons are neutral, amber only for marks | |
| focus | 2px amber outline, offset 3px (site); ui/app keeps its ring | |
| text font | Inter Variable, self-hosted (`@fontsource-variable/inter`) | |
| mono font | Geist Mono Variable, self-hosted (`@fontsource-variable/geist-mono`) | |

ui/app's neutrals are written in oklch (oklch .145 is #0a0a0a and so on); they may stay oklch as long as the check
confirms they render to these hex values within 1 unit per channel. The table's names are these variables in
`ui/app`: bg is `--background`, ink is `--foreground`, ink-2 is `--ink-2`, ink-3 is `--muted-foreground`, line is
`--border` (through `--line`) and panel is `--sidebar` (through `--panel`).

## Term only

| Token | Light | Dark |
|---|---|---|
| surface | #FBFAF7 | #131417 |
| chrome | #EFEDE8 | #1C1D21 |
| text | #2A2B2F | #DAD8D2 |
| focus / primary (blue, the Mac convention) | #2F64B5 | #3D6DB8 |
| ahto (amber-ink) | #9A5600 | #FF9E1B |
| text font | system font | |
| mono font | SF Mono (monospacedSystemFont) | |

## The mark

Open A `M6 25 16 6l10 19`, bar `M10.5 17.5h11`, stroke 2.4, round caps and joins, amber dot r 2.6 at (16, 17.5), in
a 32 box. One file per repository, and every copy reads it:

- the site: `public/favicon.svg` is the one file; the header, footer, compare renderer, OG card, OG icon and tour
  include or read it.
- ahto: one file, `ui/app/public/favicon.svg`. `ui/app/src/brand.tsx` reads its paths, stroke width and dot
  from it (`?raw` import), and `docs/images/logo.svg` is a copy that the test checks byte for byte.
  `docs/images/picture.mjs`, which draws the pictures at the top of the README, reads that copy.
- Term: one drawing (`AhtoMark`); the start page's quarter turn and the panel mark call it with a rotation.
