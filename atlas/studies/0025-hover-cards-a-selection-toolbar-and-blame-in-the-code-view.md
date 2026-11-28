---
kind: study
number: 25
title: Hover cards, a selection toolbar and blame in the code view
status: done
date: 2026-11-28
public: false
summary: "What the code view can show when an engineer hovers a name or selects lines, measured against the gateway on src/base/base.go: eight helpers are served today, search is partial, name-only callers can be wrong, and a proposed build order starts with blame."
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
- Proposed build order, not built yet: (1) blame, the button and the gutter; (2) the name card on hover;
  (3) the selection toolbar with Blame, Why, History, Callers and tests, and Copy link; (4) the Impact
  panel, then Search and Who else imports this; (5) Explain with an agent, shown only when an agent is on.
- The mock-up is a private artifact: https://claude.ai/artifact/Wg5XoLZtzhynQM8o1uXgNc
