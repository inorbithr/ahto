---
kind: study
number: 25
title: Hover cards, a selection toolbar and blame in the code view
status: done
date: 2026-11-28
public: false
summary: "What the code view can show when an engineer hovers a name or selects lines, measured against the gateway on src/base/base.go: eight helpers are served today, search is partial, name-only callers can be wrong; step 1, Blame and Heat, is built and previewed."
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
- `useAllowed(RPC.callFunction)` hides the function-based helpers on a gateway that refuses functions,
  such as the public demo.
- Proposed build order (step 1 is built; see "Step 1 built" below): (1) blame, the button and the gutter; (2) the name card on hover;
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
