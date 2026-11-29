---
kind: study
number: 25
title: Hover cards, a selection toolbar and blame in the code view
status: done
date: 2026-11-28
public: false
summary: "What the code view can show when an engineer hovers a name or selects lines, measured against the gateway on src/base/base.go: eight helpers are served today, search is partial, name-only callers can be wrong; steps 1 (Blame and Heat), 2 (the name card on hover) and 3 (the selection toolbar) are built and previewed."
---

## The question

The owner asked on 2026-11-28 what the code view (for example
`#/code/<ahto>/blob/edb243b/src/base/base.go`) should do when an engineer selects text or hovers a name.
It should help in practice, using the data and functions ahto already has. They asked for a mock-up as an
artifact, opened in Vivaldi.

## What we believed

That hover cards would need new gateway work, and that blame was not served yet. The Blame button in
`ui/app/src/views/code-file.tsx:230` says GetBlame is not served, and so does the "Who last changed this
line" placeholder in `workbench.tsx:1182`.

## Method

- Called each candidate tool on the local gateway (`127.0.0.1:9090/mcp`) for ahto at commit `edb243b`,
  `src/base/base.go`, lines 78 to 130. Timed each call and kept the real answers.
- Built a mock-up from those answers: the file with hover cards on its names, a toolbar on a line or text
  selection, a blame gutter, and a panel for each action.
- Drove the mock-up in headless Chrome over CDP at 1280 px dark and 390 px light. Hover used real pointer
  moves, and word selection used a native double-click. The check covered every card kind, every toolbar
  action, line and shift-click selection, a selection outside any symbol, the blame click, page overflow
  and console errors.

## Result

| Helper | Trigger | Gateway call | Time | State |
|---|---|---|---|---|
| Who changed these lines | toolbar, Blame toggle | `source_get_blame` | 216 ms for 3 lines, 250 ms for 53 | served |
| Name card | hover, about 300 ms | `explain_symbol` and `source_get_syntax` | 183–744 ms; syntax 261 ms (49 KB) | served |
| Why this changed | toolbar | `source_get_commit` and `source_get_review` | 133–214 ms | served |
| History of the symbol | toolbar, card | `symbol_history` | 478–505 ms | served |
| Callers and tests | toolbar, card | `explain_symbol` | 183–744 ms | served |
| Impact and changed together | toolbar | `impact` (paths) | 724–1,123 ms | served |
| Search the word | toolbar on a word | `source_search` | 712 ms | partial |
| Who else imports this | card on a package name | `import_users` | 386 ms | served |
| Copy link | toolbar | none (`#L94-L96`) | 0 ms | exists |
| Similar code | not offered | `similar_code` | 750 ms | no value: for GetInfo it found only GetInfo |

Limits found:

- **Blame is served.** `source_get_blame` answers, so the "not served yet" text in `code-file.tsx:230`
  and `workbench.tsx:1182` is out of date.
- **Callers matched by name only can be wrong.** For `Service.Ping`, `explain_symbol` lists `OpenSQL` at
  `src/adapters/sql.go:68`, which is a database `s.Ping(ctx)`. For `Service.now`, `impact` lists
  `Lake.open` at `src/lake/layout.go:115`, which is `l.now()`. The card tags those rows "by name" and lists
  them after the calls resolved in the package.
- **The definition line is the doc comment.** GetInfo's definition is line 82, and its `func` is on 84.
  Ping is 77 against 78.
- **The standard library is outside the lake.** `Format`, `UTC` and `net.ParseIP` get a short card with
  a pkg.go.dev link. `explain_symbol` gives `Format` the resolution "none".
- **Search is partial.** `StartedAt` gives 14 code hits with `partial: true`, so the panel says it may be
  incomplete.
- **Reviews.** `source_get_review` answers null for `c676286`: the lake has no pull request for that commit.

The mock-up passed the check at both widths on 2026-11-28: 20 of 20 cards, all eight actions, line
selection, the no-symbol message, the blame click (lines 93–109, "Why this changed"), no page overflow and
0 console errors. Fixes made along the way: the line numbers and blame stay sticky when the code scrolls
sideways, the toolbar opens below the selection, and the phone blame column is 124 px with an ellipsis.

## What it means

- The helpers need no new gateway work. Calls take 130 ms to 1.1 s, so a card waits about 300 ms and
  cancels its call through `AbortSignal` when the pointer leaves (`callFunction` accepts one,
  `functions.ts:114`). Answers can be cached by commit, path and name for the session.
- One `impact` call per file gives all 14 symbols with signatures, so the first card can draw from it.
- `useAllowed(RPC.callFunction)` hides the function-based helpers on a gateway that refuses functions.
  The public demo denies only the write methods and allows `FunctionService.Call`, so the helpers show
  there too.
- Proposed build order (steps 1 and 2 are built; see "Step 1 built" and "Step 2 built" below): (1) blame, the button and the gutter; (2) the name card on hover;
  (3) the selection toolbar with Blame, Why, History, Callers and tests, and Copy link; (4) the Impact
  panel, then Search and Who else imports this; (5) Explain with an agent, shown only when an agent is on.
- The mock-up is a private artifact: https://claude.ai/artifact/Wg5XoLZtzhynQM8o1uXgNc

## Step 1 built: Blame and Heat in the code view (2026-11-28)

The owner approved the mock-up on 2026-11-28 ("i like this"), so step 1 was built in `ui/app`.

What was built:

- `src/source.ts` `getBlame(repo, commit, path)` reads `GET /v1/source/blame`. A cut answer
  (`truncated`, `next_start_line`) is read on to the end, each commit is kept once, and the result is
  cached per repository, commit and path. `src/api.ts` names `RPC.getBlame`.
- `src/blame.ts` lays the hunks out per line (`blameLines`), ranks commits by time for the Heat bar
  (`heatOf`, `heatTone`) and counts a selection's lines per commit, newest first (`blameRange`).
- `src/views/code-file.tsx` has two toggles beside Show changes. **Blame** adds a sticky gutter: a hunk's
  first line shows the short id (a link to the commit), the author and the date, its second line the
  subject. **Heat** adds a 3 px bar on the line numbers, faint for the oldest change and strong for the
  newest. Both stay on from file to file in the session. They are off, with the reason in the title, on a
  diff, on rendered Markdown ("press Source"), on a file with no lines, and on a gateway that denies
  GetBlame. A gateway that does not serve it says so in the status line.
- `src/views/workbench.tsx` fills the File inspector's line section: for the selected lines it lists the
  commits that last changed them, newest first, with how many of the lines each one wrote. This replaces
  the "not served yet" placeholder.
- Names only: the gutter, its titles and the inspector never show an author's email. On a public gateway
  the API already sends them empty.

Found while previewing, and fixed:

- The frame tokens (`@inorbithr/ui/frame/tokens.css`) have no `--tone-amber`, only blue, green, teal,
  violet, red and plain, plus `--brand-amber` and the status colours. The Heat bar and the inspector's
  newest-commit dot used `--tone-amber` and drew nothing. They now use `--brand-amber`, which the frame
  sets for light and dark. `function-designer.tsx` had the same undefined token on its "server would
  refuse this manifest" box, so that box drew no border or tint. It now uses `--warning`, like the other
  warnings in the app.
- The Blame and Heat buttons set `aria-pressed` but the shared button style has no pressed look. The two
  toggles now use `aria-pressed:bg-accent`, as the lake's filter chips do.
- At 390 px the 16 rem gutter covered most of the code. Below the `sm` breakpoint the gutter is 76 px
  and shows the short id only; the author, date and subject stay in its title. (The mock-up used 124 px
  with an ellipsis; the short id alone keeps more of the code on screen.)

Proof, 2026-11-28, headless Chrome over CDP on `#/code/ahto/blob/HEAD/ui/app/src/views/workbench.tsx#L1150-L1160`,
against a private gateway and a public one (`AHTO_PUBLIC=true`), at 1440 px light and dark and 390 px light:

- Both toggles press; the pressed Blame button's background is the accent colour.
- 544 gutter links (one per hunk) and 2,000 heat bars (the lines shown before "Show all").
- The inspector's "Lines 1150–1160" lists three commits newest first, for example "4 of 11 lines".
- 0 emails in the page text and 0 in title attributes on both gateways. The REST answer for lines 1–40
  carries 11 commits with an email on the private gateway and 0 on the public one.
- No horizontal page overflow. The gutter and line numbers stay put when the code scrolls sideways.
- README.md: Blame is off while rendered ("press Source") and on for the source.
- 0 console errors.
- `pnpm typecheck` passes; `pnpm test` passes 320 of 320, including five new tests in `test/blame.test.ts`
  (the per-line layout, missing lines, heat ranking, a selection's counts, and paging plus the cache
  against a fake fetch).

Not in this step: blame on a selection toolbar (step 3), and blame across renames beyond what git's own
answer gives (the title names the old path and line when they differ).

## Step 2 built: the name card (2026-11-28)

Asked: step 2 of the approved build order. When the pointer rests on a name in the code for about 300 ms,
a card says what the name is, where it is defined, who calls it, its tests, its last change and its owners.

What was built:

- `src/name-card.ts` holds the logic without React:
  - **Where the names are.** One `RunQuery` per file reads the lake's symbol tables for the file's blob:
    definitions by name, and references and calls by their whole span (`targetsSql`, which refuses
    anything but a blob id).
  - **Placing them on the page.** The parser's offsets are UTF-8 bytes. `utf16Offsets` turns them into
    the columns the page uses, so names after multibyte text line up. `placeTargets` puts each name on
    its line and resolves relative imports (`importedPath`). It leaves out names the card cannot help
    with. `targetAt` picks the narrowest name under the pointer.
  - **What the card says.** It comes from the `explain_symbol` function (`loadCard`, `cardOf`). A
    package outside the repository, such as `runtime` or `net`, gets a short card that links to its own
    docs, with no call (`askFor`). `goModule` reads `go.mod`'s module line once per commit, so the code
    can tell the repository's own packages from outside ones.
  - **Caching.** Names are kept per blob and path, and cards per commit, path, name and container, for
    the session. An aborted call or an error is not kept, so the next hover asks again.
- `src/views/name-card.tsx` (`useNameCard`) wires the card into the code view:
  - After 300 ms of rest it highlights the name with the CSS Custom Highlight API
    (`::highlight(ahto-name)` in `styles.css`) and opens the card.
  - It cancels the call through an `AbortSignal` when the pointer leaves. A click or tap pins the card,
    and Escape closes it.
  - It is on only when the gateway allows both `RunQuery` and `function.Call` (`useAllowed`).
- Callers matched by name only, with no resolved import behind them, are tagged "by name" and listed last,
  because a name match can be wrong.
- Other changes:
  - `src/api.ts` names `RPC.runQuery`.
  - `src/views/code-file.tsx` hands the code rows and the file's blob to the hook.

Found while building and previewing, and fixed:

- **A pointer already resting on a name got no card.** The names load after the file. When the pointer
  was already on a name before they arrived, no `pointermove` followed, so nothing opened. The hook now
  remembers the last pointer position and opens the card for it as soon as the names arrive.
- **The card ran off the screen.** It always opened below the name, so near the bottom of the window it
  ended at y = 1008 in a 900 px window. The placement is now `panelAt` in `src/hover-panel.ts`. It opens
  on the side with more room and is never taller than that side. A long card scrolls inside
  (`overflow-y-auto`, `overscroll-contain`), and a scroll inside a panel no longer closes it. The other
  three users of `useHoverPanel` (the activity month cells, the upkeep pill and the person card) share the
  fix.
- **Doc comments kept the source's line breaks.** `cardOf` now joins wrapped lines and keeps blank lines
  as paragraphs.
- **Slow lookups were the lake, not the UI.** The first card on a file took 5.9 s to 6.9 s, and one call
  timed out with a 504 at 12.9 s. The cause was 16,417 small files in the lake's `crawl_runs` table.
  - The ahto session's fix (b19e041, then 44faaa8; RFC 0004 has the proof) compacts a table that has
    more than 64 files averaging under 1 MB. `crawl_runs` went down to one file in 9.47 s.
  - On a gateway built from b19e041 the same lookups took 0.028 s to 0.109 s.
  - The UI has no workaround for this.

Proof, 2026-11-28:

- **Tests:** `pnpm typecheck` passes. `pnpm test` passes 333 of 333, with 13 new tests in
  `test/name-card.test.ts`:
  - offsets, imports, placement and the narrowest name;
  - the card's sections, with name-only callers last;
  - doc joining and panel placement;
  - outside packages, the module line, and caching that drops aborted and failed calls.
- **Why Docker:** headless Chrome and Vivaldi on this Mac hang on `http://127.0.0.1`, which is
  probably the macOS Local Network permission. That setting is the owner's, so it was left alone, and the
  preview ran Chromium in a throwaway Docker container instead (Playwright's image, reaching the Mac's UI
  ports through a small loopback forwarder, because the gateway checks the request's origin).
- **Setup:** two gateways, one private built from b19e041 and one public with `AHTO_PUBLIC=true`. Each
  was checked at 1440 px light and dark and at 390 px light. The results were the same on both:
  - The code on screen matches the raw file: 189 lines of `src/base/base.go` and 851 lines of
    `ui/app/src/views/code-file.tsx`, with 0 mismatches.
  - Hovering `GetInfo` shows its definition card, with the doc comment as one paragraph. Hovering
    `Version` (from `runtime`) shows the outside-package card. Hovering `getFile` (a TypeScript import)
    shows the card for the definition in `source.ts`.
  - A click pins the card ("About GOOS") when the pointer leaves, and Escape closes it.
  - The card fits the window at every width: at 1440 px [487, 16, 847, 443], and at 390 px
    [16, 442, 374, 884], above the name. A wheel over the card scrolls it (scrollTop 90) and leaves it
    open.
  - The same check covered the other panels:
    - The upkeep pill fits at 1440 and 390 px.
    - The activity month cell and the person card fit at 1440 px.
    - At 390 px the month cell fits. The overview shows no person names at that width (the inspector
      and the "knows it best" column are hidden), so there is no person card to check there.
  - 0 emails in the page text and title attributes, no horizontal page overflow, and 0 console errors.
- `~/.inorbit/bin/keel-check` exits 0.

Left as it is: the card's location names the first line of the symbol's range, which for a Go function
with a doc comment is the comment's first line, not the `func` line.

## Step 3 built: the selection toolbar (2026-11-29)

Asked: step 3 of the approved build order. When an engineer selects lines in the code, a bar under them offers
Blame, Why (the commit and its review), History (symbol_history), Callers & tests (explain_symbol), and a link
pinned to the commit.

What was built:

- `src/selection-bar.ts` holds the logic without React:
  - **Which lines.** `selectedLines` orders the selection's two ends and refuses an end outside the code.
  - **Which definition.** One `RunQuery` per blob reads its definitions and their lines from the lake's
    `symbols` table (`spansSql`, which refuses anything but an object id). `loadSpans` keeps them for the
    session, because a blob never changes, and keeps no failure. `enclosing` picks the narrowest definition
    that covers every selected line, among the kinds that have a history (a field or a local does not).
  - **History.** `loadHistory` calls `symbol_history` for that definition at the commit. `historyOf` reads
    its rows by column name, names only.
  - **The link.** `pinnedLink` names the commit, not the branch, so the link shows the same lines after the
    branch moves.
- `src/views/selection-bar.tsx` (`useSelectionBar`) wires the bar into the code view:
  - The bar sits under the last selected line. A press on it keeps the page's selection.
  - An open panel keeps its lines when the selection goes. It closes on a press outside, on Escape or on a
    scroll, and it is placed by `panelAt`, like the name card.
  - **Blame** is the line blame that step 1 put in the workbench's inspector. It moved here as `LineBlame`, so
    both places use one component.
  - **Why** is the newest commit that wrote any of the lines: `getCommit` for its message (the first
    paragraph, cut to about three lines) and `getReview` for its pull request. It says "No pull request in
    the lake" when there is none.
  - **Callers & tests** is the definition's name card (`NameCard` from step 2, now exported).
  - Each button shows only when the gateway allows what it calls (`useAllowed`). History and Callers show
    only when a definition covers the lines, while the definitions are read ("Reading this file's
    definitions…"), and after a failed read, which the panel says, with "Try again".
- `dayText` (a date written as "Nov 27, 2026") lived in `workbench.tsx` and was imported from there by nine
  other views. It is now in `src/format.ts` with the other formatters, and every view imports it from there.

Found while building and previewing, and fixed:

- **History and Callers were dead while the definitions loaded.** The spans query took 7.7 s on the local
  gateway, and the buttons were disabled until then. They now open at once and say that the definitions are
  being read.
- **A failed spans read left the panel empty.** A 504 from the gateway's query timeout now says "Couldn't read
  this file's definitions: the query ran past its timeout. Try again", and Try again reads again.
- **The pinned link did not open when only its hash changed.** The browser kept the page. Links that go
  elsewhere in the code now add a unique `?n=` so the route reloads.
- **The page was 425 px wide on a 390 px phone.** This was on main before this step, not caused by the bar:
  - The workbench's top bar was 425 px, because the Reload button and the "updated" note took a word each.
    On a phone they now show the icon alone (`max-sm:sr-only`, so a screen reader still hears the word), in
    `src/pages.tsx` and `src/views/code.tsx`.
  - The code file's controls row was 413 px. On a phone the open files and the controls are now two rows,
    each scrolling sideways (`src/views/code-file.tsx`). From `sm` up they share one row as before.

Proof, 2026-11-29:

- **Tests:** `tsc --noEmit` passes. `node --test` passes 345 of 345, with 9 new tests in
  `test/selection-bar.test.ts`: the SQL guard, reading spans, the narrowest definition, the pinned link, the
  selection's ends, history rows and their words, one read per blob with no kept failure, and the
  symbol_history call and its error.
- **Setup:** Chromium in a throwaway Docker container, as in step 2, against two gateways: a private one and a
  public one (`public: true`). Lines 12–14 of `src/query/changes.go` were selected, at 1440 px light and dark
  and at 390 px light.
- **Results, the same on both gateways:**
  - Blame: one commit (73d7c8a, Nov 27, 2026, with the author's name) wrote 3 of the 3 lines.
  - Why: that commit's message, and "No pull request in the lake".
  - History: `Repo.ChangesQuery`, method, lines 9–43, added in 73d7c8a.
  - Callers & tests: the card for `src/query/changes.go:9`.
  - Copy link: the button says "Copied", and the clipboard holds the address pinned to the full commit with
    `#L12-14`.
  - With no selection there is no bar. The bar and every panel sit inside the window. The page is as wide as
    the window (1440 and 390 px).
  - 0 emails in the page.
- **Under load the gateway's query timeout showed, and the panel handled it.** The Mac's load average was 36.66
  during the public run:
  - Five `/api/v1/source/query` calls answered 504. These were the 5 console errors on that run; the private
    run had 0.
  - In the dark 1440 px run, History first said the definitions could not be read; Try again then showed the
    history.
  - In the phone run, Callers & tests failed twice, the second time after Try again. The panel said so each
    time.
  - The demo answers the same query in about 0.4 s. The local timeout under load is the gateway's to look at,
    and was sent to the ahto session; the UI has no workaround for it.
- `~/.inorbit/bin/keel-check` exits 0.

Left as it is:

- The probe still lists the controls row's last button as reaching 413 px on a phone. That row now scrolls
  sideways inside itself, so it no longer widens the page.
- A selection inside a definition with no history (a field, or code outside any definition) shows Blame, Why
  and Copy link only.
