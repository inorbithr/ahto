---
kind: study
number: 62
title: Markdown from a repository cannot run script in the UI
status: built
date: 2026-12-09
public: true
summary: "The one place the UI puts repository text into the page as HTML (markdown.tsx line 185) gets it from a hand-written allowlist renderer; 82 hostile cases and a headless Chrome run on the demo's own README route show no script, handler or unsafe link survives, so nothing in the renderer changed and the cases are now tests."
---

Links: Issue 1389 (the question), PRD 0002 chunk 119 (the UI), RFC 0025 (docs prerender, same renderer), ADR 0005 (public mode), study 0036 (the gateway red team, which covers the write gate and not the page).

## Asked

Issue 1389: the demo crawls untrusted public repositories, so a README, a doc or any Markdown file there is attacker-controlled text. `ui/app/src/markdown.tsx` inserts the rendered HTML with `dangerouslySetInnerHTML`. Prove that no script can run from it, and fix whatever gets through.

## Found (read 2026-12-09 at main d3f74c91)

**The path from file text to `r.html`.**

| Step | Where | What it does to untrusted text |
|---|---|---|
| 1. Fetch | `source.ts` `getFile`, then `getText(rawUrl)` (line 686), shown by `views/code-file.tsx` line 642 `<Markdown text={d.text} at=...>` | Text only; a Markdown file is a `text/*` read. |
| 2. Render | `markdown.tsx` line 162 `renderMarkdown(text, link, {breaks, images})`, defined at `markdown-render.ts` line 602 | A hand-written renderer, not a library: no `marked`, `markdown-it`, `highlight.js` or `mermaid` is a dependency (`package.json`). Every byte of output is built by the renderer's own code. |
| 3. Block pass | `blocks` (line 408), `paragraph` (382), `list` (529) | Text goes to `inline`; an HTML block goes to `htmlBlock` (264); a line starting `<script`, `<style`, `<pre`, `<textarea` is read as a raw block (`HTML_RAW`, 352). |
| 4. Inline text | `inline` (281); `esc` (23) | Plain text is `esc`-aped (`& < > " '`). Code spans and `<kbd>` go through `esc`. Autolinks go through `external` (121), `esc`-aped. |
| 5. Raw HTML | `Raw.tag` (202), `TAG` regex (158), `attrsOf` (164) | The one pass-through, and an allowlist: 61 tags in `ALLOWED` (145); `DROPPED` (152: script, style, iframe, svg, math, object, textarea, template, ...) go with what they hold; `UNWRAPPED` (154: form, input, button, meta, link, base, embed, audio, video, ...) keep only their text; any other tag is `esc`-aped as text; comments are dropped. Attributes: only `id` (prefixed `user-content-`, `[\w.:-]{1,100}`), `title` (esc-aped), `align`, `dir`, `colspan`, `rowspan`, `start`, `type`, `value`, `open`, each value-checked. No `on*`, `style`, `class`, `src`, `srcset`, `formaction`. `escText` (161) escapes `<` and `>` in the text between tags. |
| 6. Links | `anchor` (126), `linkHtml` (135), `outward` (120) | `href` is written only for an in-page `#anchor` or app `#/route` pattern, `http(s)://`, `//host` (as https), or a relative path that `link()` resolves to an app route matching `^(#/|/(?!/)[A-Za-z0-9\-_.\/#]*$)`. Any other scheme (`javascript:`, `data:`, `vbscript:`, `file:`, and the same with case, tabs or entities, which `attrsOf` decodes first) fails all four tests and becomes the link's text. External links get `rel="noopener noreferrer nofollow"`. |
| 7. Images | `imageHtml` (104) | Never writes `<img src>`. A repository file is a `<span data-repo-image>` placeholder; an `http(s)` image is a `<span data-outside-image>` with a "Show image from host" button; anything else is its alt text. `width` and `height` pass only as `^\d{1,4}$`. |
| 8. Headings | `heading` (365) | The id is `slugify(title)` (`slug.ts`: `[a-z0-9-]` only) or the `{#id}` text through `/#([\w-]+)/`; written through `esc`. The `{#...}` text outside that is dropped. Title text in the contents is plain text read by React. |
| 9. Code fences | `fence` (584), `codeBlock` (578), `coloured` (574) | The info string is `esc`-aped in the label and in `class="language-..."`. Code text goes through `esc`. The only `style` is `pieceCss` (`code-highlight.ts` 92): a colour from the app's own table, not from the file. |
| 10. Mermaid | `fence` calls `mermaidFigure` (`diagram.ts` 166), `sequenceSvg` (110) | There is no Mermaid library, so there is no `securityLevel` to set, no `click` callback and no `link`. A fence the subset parser (`parseSequence`) does not accept (a `click` line, `graph`, `flowchart`) throws `DiagramError` and stays a code block. Every participant name and message goes through `diagram.ts` `esc` (87) into SVG text, `<title>` and `<desc>`; no attribute holds repository text. The `%%{init}%%` line is a comment and changes nothing. |
| 11. Sink | `markdown.tsx` line 185 | Inserts `r.html`. After the insert, `useImages` (91) and `draw` (75) set `img.src` from `rawHref(f.rawUrl)` (the gateway's own `/raw`) or from the `data-outside-image` value, which step 7 allowed only as `http(s)`, and only after a click, with `referrerPolicy=no-referrer`. `onArticleClick` (113) reads `a[href^='#']` and a `CSS.escape`d id. |

Front matter is not HTML: `FrontMatter` (`markdown.tsx` 54) puts each value in a React child, which escapes it.

**Every other HTML sink in `ui/app/src`.** `grep` for `dangerouslySetInnerHTML`, `innerHTML`, `outerHTML`, `insertAdjacentHTML` and `document.write` finds one, `markdown.tsx` 185. The other places that call `renderMarkdown` use its `toc` (plain text: `workbench-data.ts` 645, `docs-index.ts` 29, `views/docs.tsx` 455), or build the prerendered docs page from the project's own `docs/` (`seo.ts` 218 and 256, at build time, never from a repository). `Markdown` is called with repository text from `views/code-file.tsx` 642, `views/code-history.tsx` (commit messages, 296, 479, 798, 825) and with project-owned text elsewhere. All of them pass through the same function, so there is one sink and one sanitiser. Outside `src`, `atlas/spikes/0006-code-city/city2.html` uses `innerHTML` with numbers and constants; it is a static spike, not shipped.

**Existing sanitiser.** The renderer itself is the sanitiser (steps 4 to 10): an allowlist of tags and attributes, an escape helper (`esc`, `escText`), a URL scheme allowlist (`anchor`), and image placeholders. No DOMPurify, `sanitize-html`, `xss` or similar is in `package.json` or `pnpm-lock.yaml`; none is needed. **Duplicates found:** two small escape helpers, `esc` in `markdown-render.ts` 23 (escapes `'` too) and `esc` in `diagram.ts` 87 (no `'`). Both are used only inside double-quoted attributes or text, so the missing `'` is not exploitable, but they are the same thing twice; left for a follow-up since folding them changes no behaviour and touches the diagram file. The slug rule is already shared (`slug.ts`, used by `markdown-render.ts` and `docs-data.ts`).

## Proof

`ui/app/test/markdown-hostile.test.ts`, 82 tests, runs the real `renderMarkdown` on: script (plain, upper case, split, in a list, quote, table cell), `img onerror` and handlers on a, div, p, details, svg, input, video; `javascript:` links, mixed case, tab-split, entity-encoded (`jav&#x61;script:`, `&colon;`), angle-bracket and reference forms; `data:text/html` as Markdown and as `<a href>`, plain and base64; `svg` with script, onload, `a xlink:href`, `use`; `math`; `iframe` (src, srcdoc), `object`, `embed`, `form action`, `button formaction`, `meta refresh`, `base href`, `style` tag and attribute, `link`; comment break-outs; attribute break-outs in id, title, heading text, `{#id}`, code-fence info and `<pre class>`; Mermaid fences with `<img onerror>`, `<script>` and `</text>` labels, `click` callbacks, `javascript:` links and `securityLevel` init directives; front matter values. A checker reads the output as a browser tokenises it (quotes hide `>`) and fails on any tag outside the allowlist, any `on*` attribute, any `style` that is not a plain colour or min-width, any `href` that is not `http(s)`, `#` or `/path`, any `src`, and any `<script`. A last case renders every payload in one document, and one more keeps tables, highlighting, relative links, https links, image placeholders and a drawn diagram working.

All 82 pass on main d3f74c91 with no source change: the tests describe what the renderer already did.

Browser: headless Chrome against the Vite dev server (port 8295, `AHTO_API` the demo's API), the README read answered by a Playwright route with a hostile document holding the payloads above. `window.alert`, `confirm`, `prompt`, `console`, dialogs and a `window.__pwned` setter were hooked; a control (`innerHTML` with an `onerror`) set the hook, so it works. With the document rendered and every element hovered: 0 alerts, 0 hook hits, 0 dialogs, 0 `script`, `iframe`, `object`, `embed`, `form`, `style`, `meta` or `base` elements in the article, 0 `on*` attributes, 0 `img`, 0 `href` outside `http(s)`, `#` and `/`, no request to any third-party host. The table, the code blocks and the drawn diagram rendered. The Mermaid fences with a `click` line stayed code.

## Decided

No change to `markdown-render.ts`, `diagram.ts` or `markdown.tsx`: nothing got through, and a second sanitiser (DOMPurify) would be a second implementation of a rule the renderer already holds, and a lockfile change, for no gap. The tests are the guard: a later change that lets a tag, an attribute or a scheme through fails one of them. Do not add `mermaid` without `securityLevel: 'strict'` and a re-run of this file; the test "mermaid: the renderer never loads the Mermaid library" fails the day it is added so that someone reads this.

## Not shown

A run against the live demo's own bundle (the Vite dev server is the same source, not the deployed build); Safari and Firefox; the prerendered `/docs` HTML (project text, not repository text); the gateway's `/raw` response headers (a separate question: it serves the file as text, and `rawHref` is used only for images and Download).

- 2026-12-09: the HTML escaper is now single (issue 1394): `html-escape.ts` replaces the copies in `markdown-render.ts`, `diagram.ts` and `seo.ts`, and diagram text now escapes `'` too. PRD 0002 chunk 120.
