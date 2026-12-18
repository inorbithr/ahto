---
kind: study
number: 106
title: What ahto's terminal output already has, what is still plain, and how to give it the look of a good CLI without a new dependency
status: built
date: 2026-12-13
public: true
summary: "RFC 0044 already built a renderer in src/ui (steps, marks, spinner, count bar, plain and JSON modes, NO_COLOR). Only the crawl, the advisory sync and the agent run use it. Upgrade, update and doctor print a bare table, and nothing shows bytes. This study lists every printer, the duplicates, the conventions taken from the iohr CLI and from gh, docker and goreleaser, and decides to extend src/ui with a byte unit, a styled table header and a summary line, with no new dependency."
---

# What was asked

Owner, 2026-12-13: make the CLI look more attractive, with progress bars and the like, taking
the design of the InOrbit SDK's `iohr` CLI as the reference. Issue 1644. This study is step 1,
written before any code.

# What exists (read 2026-12-13, ahto main at 4944868)

## The renderer (RFC 0044, merged as PR 530)

`src/ui` is built on `golang.org/x/term` only (about 800 lines with tests):

- `Mode`: Auto, Plain, Fancy, JSON. `Colors(tty, env)` is the one colour rule: a terminal,
  `NO_COLOR` empty, `TERM` neither unset nor `dumb`. `--progress=auto|plain|json` (and
  `AHTO_PROGRESS`) sets it in `cli/cli.go`, which wraps the root error writer in one Renderer.
- `Renderer`: `Step`, `Result(status, text)` with the marks check, warning, cross, `Styled`,
  `Status` (one live line, log lines go above it), a Braille spinner, a cell bar for counts,
  an ANSI-256 palette (the `inorbit` theme: amber accent, green, yellow, red, grey).
- `Tracker` (`track.go`): one live line per phase, a spinner, a bar and `done/total pct` once
  a phase has a total; the phase ends as a line with its mark and time. Plain says one line at
  the start and end of a phase and at most one a minute between; JSON writes the versioned
  `Event` lines.
- `Event` (`event.go`) is the contract, fields only added. It has `bytes`, but nothing reads it.

## Who uses it

| Place | How |
|---|---|
| `cli/progress.go` crawlView | `Tracker` for the crawl stages |
| `cli/security.go` advisory sync | `Result` and `Status` |
| `cli/agent.go` `printEvent` | `Styled` |
| `cli/setup.go`, `cli/bench.go` | `Confirm` and a few lines |
| `src/logger` | follows the renderer's mode for the log colour |

## What is still plain

Every command that prints records goes through `printRecords` to `records.Write`, which is
stdlib only on purpose (the small front binary prints `files` with it). It draws no style.

- `ahto upgrade` (alias `update`): `runUpgrade` downloads an archive of about 80 MB through
  `upgrade.Client.fetch`, which is `io.Copy` into a hash and a file with no report. It then
  prints a five-column table (`CURRENT LATEST UPGRADED PATH NOTE`). The person sees nothing
  during the download.
- `ahto doctor`: a three-column table (`CHECK RESULT DETAIL`); the level is a word.
- Every other table: the same plain header.
- Warnings and errors: errors come back as `error: ...` from `main`, warnings are ad-hoc
  strings (`security.go` writes `warning: ...` into a cell, doctor has a level).

Colour: `fatih/color` is in go.mod as an indirect dependency of something else and no code
of ahto imports it. Nothing but `src/ui` and the logger colours output.

## Duplicates found

1. Three tab-aligned table writers beside `records.WriteTable`: `text/tabwriter` in
   `cli/node.go` (`printNodeStats`), `cli/p2p_members.go` (members table),
   `src/bench/history` (compare, diagnose, report) and `src/perf/span.go`. The first two are
   plain left-aligned tables of the same shape as `records.Table` and fold into it. The bench
   and perf ones right-align numbers (`tabwriter.AlignRight`), which `records` does not do;
   they are left as they are and listed as a follow-up.
2. Two byte formatters would appear if the bar had its own. `perf.ByteSize` already exists;
   the bar uses it.
3. `stdoutIsTerminal` in `cli/ui.go` (a `ModeCharDevice` test) and `ui.Terminal` (a real
   `term.IsTerminal` test) answer the same question; `ui.Terminal` is the right one
   (`/dev/null` is a character device). `canOpenBrowser` is the only caller of the first, and
   it keeps its meaning for the browser check, so it is left and listed.
4. `ui.Tracker.counts` and the plain `say` line format counts by hand; with a byte unit the
   formatting lives in one function.

# The reference: the iohr CLI (read 2026-12-13, read-only)

Conventions taken, described without copying text:

- Results go to stdout as an aligned table or with `--json`; notes for a person go to stderr,
  so a pipe stays clean.
- A table is columns padded to their widest cell, two spaces between, the last column not
  padded, no borders, no box characters.
- Fancy output is a pure function of: a terminal on that stream, not json, `NO_COLOR` empty,
  `TERM` not `dumb`. When false, every call prints a plain line and a decoration prints
  nothing.
- Plain words in messages: what failed, then what to do; numbers carry their unit; no emoji.
- One progress event shape on stderr, fields only added.

ahto already follows all of it. What ahto adopts newly: a table header that is dim on a
terminal, a one-line summary with a mark for a command that did one thing, and bytes as a
progress unit.

# What other Go CLIs do (read 2026-12-13)

- GitHub CLI (`cli/cli`, `pkg/iostreams`): colour and the spinner depend on the stream being a
  terminal, stdout and stderr are asked separately, a spinner runs only when stderr is a
  terminal. Tables print a header in a muted colour only on a terminal.
- Docker CLI and the engine's progress stream: a pull shows one line per layer with current
  and total bytes and a bar, redrawn in place, and plain lines when there is no terminal.
- GoReleaser (`caarlos0/log`, `lipgloss` in `go.mod`): one line per step with an indent and a
  bullet, details muted, colour only on a terminal.
- no-color.org: any non-empty `NO_COLOR` turns colour off.

All four agree on one line per step, marks, a bar with bytes for downloads, and colour on a
terminal only. None of them needs more than ANSI codes and the terminal width.

# Decision

1. **No new dependency.** `src/ui` already draws what a bar needs (cells, spinner, width cut,
   palette). `fatih/color`, `lipgloss` and a progress-bar library would add a second colour
   rule beside `ui.Colors`. Nothing is added.
2. **Extend `src/ui`, do not add a second helper.**
   - `Event.Unit` (`"bytes"`, added field, `omitempty`): when set, `Done` and `Total` are bytes.
     `Tracker` draws `12.4 MiB / 82 MiB  15%  9.1 MiB/s  eta 8s` on the live line and
     `82 MiB` on the end line; Plain says the same without the bar. JSON carries the field.
   - `Renderer.Summary(status, text)`: the closing line with a mark (a name for what `Result`
     already does, with no indent) so a command can say what it did.
   - A styled table header: `records.Table.HeaderStyle`, applied after padding, nil by
     default, so the off-terminal path costs one nil check per cell of the header.
3. **Where.** `ahto upgrade`/`update`: download (bytes), verify, unpack, check, replace as
   phases of one `Tracker`, then on a terminal a summary line in place of the table. `ahto
   doctor`: on a terminal one marked line per check. Every table: a muted header on a
   terminal. The crawl view already uses the Tracker and gets the byte unit for free where a
   stage reports bytes.
4. **Rules the tests keep.** Output with `-o json`, `csv`, `jsonl`, or to a pipe, a file,
   `NO_COLOR` or `TERM=dumb` is byte-identical to before (golden tests). Bar maths for 0,
   partial, full and unknown total. A run that fails ends its phase with a cross.
5. **Perf.** `printRecords` gains one comparison; `Tracker.draw` already runs every 120 ms and
   is not on a data path. The download hashes through the same `io.MultiWriter`; the counting
   writer adds one atomic add per read (32 KiB). Numbers are in the PR.

# What was built (2026-12-13, issue 1644)

- `ui.Event.Unit`, `ui.Transfer` (percent, bytes, rate, eta), a bar that survives a zero total,
  `Renderer.Summary` and `Renderer.Paint`; `perf.ByteSize` is the one byte formatter.
- `records.Table.HeaderStyle`; `printRecords` sets it through `fancyOut` only for text output on a
  terminal that takes colour. The nil path measured the same as before (1.48 ms per op both
  ways, one allocation); a first version that took a style argument in the row writer cost 15%
  and was changed to style the header apart.
- `upgrade.Client.Report`, called per step and per 50 ms of download; nil costs nothing.
- `ahto upgrade`/`update` and `ahto doctor` on a terminal: steps and summary lines. Off a
  terminal, with NO_COLOR, TERM=dumb, `-o json|jsonl|csv`: the bytes of before (a pipe capture
  matched apart from the path width).
- Duplicate folded: the members table of `ahto p2p show` now uses the shared table.

# Round 2: review of the first push (2026-12-13)

An independent read of the PR at its first head found three faults and seven notes. All are
fixed in the same pull request:

- `ahto upgrade --check` on a terminal now says the newest release in its head line
  ("ahto v0.1.9 (latest v0.2.0): ..."), which the table it replaced had in its LATEST column.
- Windows: the renderer decides in one place (`ui.New`, through `takesEscapes`) whether a
  terminal takes escape codes. On a Windows console it first switches virtual terminal
  processing on (`golang.org/x/sys/windows`, already a direct dependency) and stays Plain when
  the console refuses. Everywhere else the answer is yes. This also makes the crawl view safe
  on a legacy console.
- `upgradeClient` draws only for `-o text`; its end is deferred, so a panic or a cancel still
  ends the live line; the download clock starts at the archive, not at SHA256SUMS; byte
  percentages are clamped like `Transfer`.
- One terminal detector: `stdoutIsTerminal` (a character-device test that counted /dev/null)
  is gone; the phone sign-in and the browser check use `ui.Terminal`.
- `ui.Clean` drops control characters, bidi overrides and bad bytes and turns a tab or newline
  into a space. The doctor and the upgrade summary on a terminal print version strings, paths
  and check messages through it; the members table cleans names (an admin sets them with
  `p2p admit --name`). Off a terminal the bytes stay as they were.
- Tests added for each point, a plural fix ("1 check passed") and a benchmark of the download
  copy: 64 MiB hashed through `io.MultiWriter`, main 24.1 to 26.1 ms, branch without a reporter
  23.7 to 26.1 ms, with a reporter 24.3 to 26.4 ms (five runs each, same machine).

# Not decided here

a theme switch for light
terminals, and the right-aligned numeric tables of bench and perf.
