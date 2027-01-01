---
kind: study
number: 20
title: The README and docs overhaul
status: done
date: 2026-11-26
public: false
summary: "The README was 375 lines and partly out of date; it is now a 124-line welcome with screenshots from ahto.dev, and the detail sits in eleven pages under docs/, which the web app also serves as its docs."
---

## What was asked

The owner, 2026-11-26: check every Markdown file, clean it, bring it in line with
production, make the README much smaller and welcoming, with images from the site, and put
the full documentation under `docs/`.

## What was found (2026-11-26)

- `README.md` was 375 lines: install, every command, the config file, the gateway, the
  lake, parsing and development, all in one page. Several parts no longer matched the code.
  - The parse and inspect help listed only some of the parsed languages; the code parses Go
    and sixteen tree-sitter languages, Noir with `-tags noir`.
  - The global flags and some security descriptions differed from `cli/` and `src/`.
- `README.md` and `docs/*.md` are not only GitHub pages. `ui/app/src/docs-data.ts` builds the
  web app's docs from them:
  - the README intro is the overview, each README `##` section a guide page, each docs file
    a reference page;
  - lines between `<!-- private:start -->` and `<!-- private:end -->` are dropped, and a kept
    line naming the repository or a `pages.dev` host fails the build;
  - images become their alt text, and two pages at one address fail the build.
- `SECURITY.md` still had a `CHANGE-ME` contact. `IO.md` described the starter template.
- The atlas starters (PRD 0001, ADR 0001, study 0001) still held the `iohr project init`
  stub text.
- `docs/adapters.md` matched the code (checked against `src/adapters/duckdb`, `mise.toml`,
  `compose.yaml` and `migrations/`), so it was left as it was.

## What was decided and why

- The README welcomes and points onwards: what ahto is, the tagline and promises from
  ahto.dev, the live demo, a quick start, what you get, languages, and a table of the docs
  pages. Everything else moves to `docs/`.
- Pictures and raw HTML in the README sit inside private blocks. They show on GitHub, and
  the web app, which would only keep their alt text, never sees them. The clone URL stays
  private for the same reason.
- README section names (Quick start, What you get, Languages, Licence) differ from every
  docs page name, so no two pages share an address.
- Screenshots are copies of ahto.dev's light and dark images, as WebP under
  `docs/images/` (860 KB in all), shown with `<picture>` so each theme gets its own.
- The atlas starters were filled in or marked superseded rather than deleted, so their
  numbers and Decisions ids stay valid.

## What was built

- `README.md`: 375 to 124 lines.
- New docs pages: `getting-started`, `querying`, `parsing`, `private-repositories`,
  `lake`, `configuration`, `commands`, `security`. Updated: `gateway`, `development`.
  Unchanged: `adapters`.
- `IO.md`, `SECURITY.md` (reports through the repository's security advisories) and
  `atlas/README.md` rewritten to match today.
- PRD 0001 (what ahto is for) and ADR 0001 (documents live in atlas) written and accepted;
  study 0001 marked superseded by studies 0005 and 0008.
- The parse and inspect help name every parsed language (`cli/parse.go`, `cli/inspect.go`).
- The skills `ahto-ship-change` and `ahto-public-safety` say how the README and docs feed
  the web app and how to keep them public-safe.

## Proof

- `node --test test/docs-data.test.ts` in `ui/app`: 7 of 7 pass.
- The private-block and leak rules of `docs-data.ts`, run over the new files: markers
  balanced, no kept line names the repository or `pages.dev`.
- Greps for emails, IP addresses, home paths and `pages.dev` over every changed file: none
  (only `git@github.com` as SSH syntax, and the skill that names the rule).
- `go vet` and `go test` for `cli`, `src/source` and `src/lake`, with the default
  `-tags=duckdb_arrow`: pass.

## Not done

- The web app's docs page order still comes from `REFERENCE` in `docs-data.ts`
  (`gateway`, `adapters`, `development` first). The UI session owns that file; the order
  that reads best for a new user was sent to it.

## Second pass (2026-11-27): the README setup and a sweep of atlas

### Asked

The owner, 2026-11-27: clean the README; `mise install` is now enough to set up; check the
tagline "Every commit, queryable. On your machine."; make sure a developer can follow and
read it; then go through every file in atlas, PRDs included, and remove anything that could
compromise us.

### Found

- The README quick start still listed separate build and install steps, although the
  `mise install` postinstall hook (`scripts/install.sh`) now builds `dist/ahto` and puts it
  in `~/.local/bin`. The tagline repeated "on your machine", which the intro already says.
- All 65 files under `atlas/` were read. Kinds of findings, no values repeated here: the
  name of a private sibling app (study 0003, also in its file name), a list of that app's
  private feature names, peer session ids, a CDN provider's header name, a server config
  path, a unit memory setting, an owner quote with slang, unwrapped long lines, and a
  spike `package.json` with the npm default licence instead of Apache-2.0.
- No emails, home paths, people's names, server addresses or hosting provider names were
  found. IP-like strings are a ClickHouse version and `127.0.0.0`; `pages.dev` appears only
  inside the public-safety check strings.

### Decided

- Neutralise names rather than delete records: the private app becomes "the starter app",
  its features are counted, not named. Study 0003 is renamed with `git mv`; nothing linked
  to the old name.
- Paraphrase quotes that carry slang, keep their date and who said it.
- Keep the dated 0x19 mentions from before 2026-11-27 and the safety-check strings
  (ADR 0007). History is not rewritten.
- Keep the `remote_id` and `remote_sha` front matter: they are the Decisions sync ids.
- Left as they are: "SDK ADR 0010" in RFC 0004 (a public pointer), the unnamed Rust
  codebase in RFC 0002, and the known overlaps between RFC 0010 and study 0008, RFC 0015 and
  ADR 0008, studies 0008 and 0009. PRD 0002 belongs to the UI session; its findings were
  sent there.

### Built

- README: tagline "Every commit, queryable.", an intro that says what ahto is in three
  sentences, the three prerequisites, and one code block that starts with `mise install`.
  `docs/getting-started.md` says the same.
- 26 atlas files edited (ADRs, PRD 0003, RFCs, the go-engineer role, spike 0006, studies),
  study 0003 renamed, the spike licence set to Apache-2.0.

### Proof

- Greps over `atlas/`, `README.md` and `docs/` for emails, home paths, the owner's name,
  `root@`, provider and CDN names, IP addresses and em dashes: only the allowed hits above.
- A whole-word grep of study 0003 for the private app's name: none.

## Third pass (2026-11-28): the README after the repository went public

### Asked

The owner: the README's "ahto is Git analytics" undersells it ("it's not just git
analytics"), and "Status: a private preview of the CLI" is no longer true now that the
repository is public. Small, precise tweaks.

### Found

- `git grep` on main (f518afe): "Git analytics" in README.md line 11 and IO.md line 5;
  "private preview" only in README.md line 27. docs/ has neither.
- "What you get" already lists four things beyond history: parsed code, risk from
  advisories, one port for people and agents, and the web app.
- Still true: there is no packaged release ("Quick start" says so), so commands, tables and
  settings can still change.

### Decided

- Call ahto "a code intelligence engine" and name in the intro what "What you get" lists:
  history as SQL tables, parsed code, advisories matched to its packages, and one local port.
- Keep the status line but make it true: open source, in active development, no release
  yet.
- Leave the private blocks as they are: the rule that the live demo and the site never name
  the repository still holds, and `docs:public` checks it.

### Built

- README.md: the intro (four sentences) and the status line.
- IO.md: the same name in its first line.

### Proof

- `scripts/docs-public.sh` passes on the edited README.md, and nothing else under README.md
  or docs/ says "Git analytics" or "private preview".

## Fourth pass (2026-11-28): the one-line install

### Asked

The owner: why does the README not have the `curl ... | sh` install line?

### Found (main 60b7a37, 2026-11-28)

- `scripts/get.sh` is the installer, built to be fetched and run in one line. It downloads
  from `https://github.com/<repo>/releases/latest/download`, checks `SHA256SUMS` and never
  uses sudo. `docs/development.md` documented it only from a checkout (`sh scripts/get.sh`).
- `.github/workflows/release.yml` publishes `get.sh`, the four binaries and `SHA256SUMS` on
  the GitHub release of each `v*` tag.
- `gh release list` shows no release, so the one line would answer 404 today. That is why
  the README only had the build from source.
- `docs/getting-started.md` still said "the source is not public yet".

### Decided

- Add the one line to the README quick start and to getting-started now, saying it works
  from the first release on, so nothing has to change when the first tag is pushed.
- Keep it in a private block: it names the repository, which the web app and `docs:public`
  refuse outside one. The web app's docs keep the build from source.
- Cutting the first release (a `v*` tag, which is immutable) stays the owner's call.

### Built

- README.md and docs/getting-started.md: the one-line install, and "for now" on the build
  from source. The stale "source is not public yet" is gone.

### Proof

- `scripts/docs-public.sh` passes on both files.

## Fifth pass (2026-11-28): the first release, v0.1.0

### Asked

The owner, 2026-11-28: `curl -fsSL .../releases/latest/download/get.sh | sh` fails with
"curl: (56) The requested URL returned error: 404"; "we need to fix it asap!"

### Found (main 4fe21fa, 2026-11-28)

- The repository has no `v*` tag and `gh release list` shows no release, so
  `releases/latest/download/get.sh` has nothing to serve. The fourth pass above said so.
  The installer and the README line are right; the release was never cut.
- `.github/workflows/release.yml` runs on a pushed `v*` tag. It builds the four targets
  on their own runners, checks that each binary says `ahto version <tag>`, writes
  `SHA256SUMS` over the binaries and `get.sh`, attests the binaries and creates the
  release. It had never run.
- The tag ruleset "release tags are immutable" blocks deleting, moving and force-updating
  a `v*` tag, with no bypass, and lets one be created. A failed release costs its version
  number, so the path was tried locally first.
- CI on 4fe21fa passed (ci, security, scorecard).

### Decided

- Cut v0.1.0, the version `docs/development.md` and `get.sh --help` already name, on
  main 4fe21fa. Only the owner pushes it (the guard blocks agent pushes), with a script
  that pushes the tag, waits for the release workflow and checks the install line.

### Proof before the tag

- From a clean `git archive` of 4fe21fa, `AHTO_VERSION=v0.1.0 scripts/build.sh darwin/arm64`
  built `dist/ahto-darwin-arm64`, which answers `ahto version v0.1.0`, the check the
  workflow makes.
- With `get.sh` and `SHA256SUMS` beside it as the workflow writes them,
  `sh dist/get.sh --from dist --bin-dir <scratch> --no-doctor` checked the binary against
  `SHA256SUMS` and installed it, and the installed `ahto --version` says v0.1.0.
- Linux amd64 builds on every demo deploy (study 0007). Linux arm64 and darwin amd64
  first build in the release run.

### Proof after the tag

The owner's script (2026-11-28) waits for the release run to pass, then runs
`curl -fsSL https://github.com/<repo>/releases/latest/download/get.sh | sh -s -- --dry-run`,
which must fetch the installer and name `ahto-<os>-<arch>` of v0.1.0, and lists the
release's assets: four binaries, `get.sh` and `SHA256SUMS`.

The script ran on 2026-11-28 and exited 0: v0.1.0 is tagged on 4fe21fa, the release run
passed, the release holds the four binaries, `get.sh` and `SHA256SUMS`, and the dry run of
the one line named `ahto-darwin-arm64` of v0.1.0.

### Note

`get.sh` reads `AHTO_VERSION` to pick a release, and `scripts/version.sh` reads the same
name to stamp a build. A shell that set it for a build and then runs the installer installs
that version. Not changed now.

## Sixth pass (2026-11-28): a nicer one-line install

### Asked

The owner ran the one line against v0.1.0. It printed the machine and the release URL,
then nothing while the 137 MB binary downloaded. They asked for a progress bar "and stuff".

### Found (main 8250b0e, 2026-11-28)

- `fetch` in `scripts/get.sh` called `curl -fsSL`, which hides all progress, and the rest
  of the script printed loose lines with no sense of steps.
- `ahto doctor` from the release binary printed a debug line above its table, because the
  default config logs at debug in development.
- `releases/latest/download/` is followed separately for the binary and for
  `SHA256SUMS`, so a release published between the two downloads could mix them.
- `scripts/install.sh` (the `mise install` hook) runs the same script with `--binary`, so
  its output changes too.
- A changed `get.sh` reaches the one line only through a new release: `release.yml` copies
  it into each release, and `latest/download/get.sh` serves the newest release's copy.

### Decided

- Progress from curl itself (`--progress-bar` on stderr, only when stderr is a terminal);
  wget gets `--show-progress` when its help lists it. No hand-drawn bar.
- Steps as `==>` lines and results as ` ok` or `  !` lines; colour only when stdout is a
  terminal, `NO_COLOR` is unset and `TERM` is not `dumb`. A pipe or a log gets the same
  lines without escape codes.
- A header says what will happen before anything does: machine, release, source, target.
- Resolve "the newest release" to its tag once (`curl --head`, the redirect target) and
  fetch both files from that tag. If that fails it falls back to `latest/download`.
- Doctor runs with `AHTO_LOG_LEVEL=warn` unless the caller set it, so only its table shows.
- The end says the installed version and where, then `ahto serve` and `ahto --help`.
- Ship it as v0.1.1, so the one line serves it.

### Built

- `scripts/get.sh`: the helpers `step`, `ok`, `note`, `fail`, `header`, `pretty`,
  `size_of`, `latest_version`, and `fetch` with progress; the flow above. Options and exit
  codes are unchanged.
- `docs/development.md`: one sentence on the progress bar and `NO_COLOR`.

### Proof (2026-11-28)

- `shellcheck -s sh scripts/get.sh`: clean.
- On a terminal, a real install of v0.1.0 from GitHub into a scratch directory: the bar
  moved (78 updates), "137 MB in 9 s", the `SHA256SUMS` check, the install, the PATH hint
  and doctor (git, lake and duckdb ok), ending "ahto v0.1.0 is installed at ...".
- Piped into a file, an install `--from` a local release: the same steps, no release line
  for a local source, no debug line, and no escape codes in the output.
- `--binary` as `scripts/install.sh` calls it: header, install, PATH hint, ending.
- A wrong sum in `SHA256SUMS`: exits non-zero with "does not match SHA256SUMS ... nothing
  was installed", and the target directory was not created.
- `--dry-run` and `--dry-run --version 0.1.0`: both resolve v0.1.0 and name the
  `download/v0.1.0/` URL.

### Released (2026-11-28)

- PR #59 merged as 9b2af24; tag `v0.1.1` on that commit. The release workflow built all four
  targets and published at 12:07:42Z with `ahto-darwin-amd64`, `ahto-darwin-arm64`,
  `ahto-linux-amd64`, `ahto-linux-arm64`, `get.sh` and `SHA256SUMS`.
- The one line (`releases/latest/download/get.sh`) serves the same file as `scripts/get.sh`
  on main.
- Its dry run shows the header (machine, release v0.1.1, from, into), the `==>` steps and
  "Dry run done.", pinned to `download/v0.1.1/`.

## Seventh pass (2026-11-28): the short install line

### Asked

Once `ahto.dev/install.sh` is live, make `curl -fsSL https://ahto.dev/install.sh | sh` the
Quick start install line, keep the long `releases/latest/download/get.sh` URL as the
alternative, and remove the leftover "no release yet" text now that v0.1.1 is out.

### Found (main cc409f0, 2026-11-28)

- ahto-site PR #16 (2f96bd2) went live at 12:50:56Z: `https://ahto.dev/install.sh` answers
  302 to `https://github.com/inorbithr/ahto/releases/latest/download/get.sh`, which answers
  200 when followed. The site's Caddy file now has that `redir` and `script-src 'self'`.
- `README.md` and `docs/getting-started.md` both still said "no release yet" and "From the
  first release on", and both kept the install line in a private block, because the long URL
  names the repository and `scripts/docs-public.sh` refuses that outside a private block.

### Decided

- The short line names no repository, so it is public: the docs in the web app show it too.
  The long URL stays as the alternative inside the private block.
- Building from source stays, as the other way in, without "for now".

### Built

- `README.md`: the status line drops "no release yet"; Quick start leads with the short line,
  then the long one as the alternative, then "To build ahto from source instead".
- `docs/getting-started.md`, Install: the same order and wording.

### Proof (2026-11-28)

- `scripts/docs-public.sh` passes on both files.
- `git grep -iE 'no release|release yet|first release|no packaged'` over `README.md` and
  `docs/` finds nothing.

## Eighth pass (2026-11-30): v0.1.2

### Asked

The owner, 2026-11-30: cut another release once the open work is ready, within 30 to 40
minutes.

### Found (2026-11-30, about 11:00 UTC)

- `main` was at 4f685dc, 36 commits after v0.1.1 (9b2af24), and its CI was green.
- Open PRs: #96 (p2p member dialing), #97 (debugger backend), #98 (study 0008 crawl),
  #99 (Debugger UI), #100 (p2p Start), #101 (actions bump), #102 (lucide-react bump) and
  #103 (identity persons, RFC 0014).
- No two of #96 to #99 and #101 to #103 change the same file. The `check` rule on `main` is
  not strict, so they can merge one after another without updating each branch.
- #100's check fails on `TestLeaseFailover` in `src/p2p/authority`. Its vulnerability step
  reports GO-2024-3218, but that ID is accepted by ADR 0016 and `scripts/vuln.sh` passes it.

### Decided

- v0.1.2 takes #98, #101, #102, #96, #103, #97 and #99, in that order. #99 needs #97's API.
- #100 waits for the next release, until its check is green.
- The tag goes on `main` only after `main`'s own CI run passes on the last merge. Tags are
  immutable, so a red `main` is never tagged.
- The merges are the owner's: the merge guard stops agents from merging. One script does
  it all: it waits for each PR's required check, merges it, waits for `main`'s CI run, tags
  v0.1.2 and watches the release workflow.

### Built (2026-11-30)

- #96 merged on its own at 11:16 UTC, before the script ran. Two PRs went green while the
  script was being written and joined it: #104 (credential proxy for the claude agent) and
  #105 (gateway sign-in in the web app).
- The owner's script merged #98, #101, #102, #103, #104, #97, #99 and #105 between 12:06
  and 12:08 UTC. `main` ended at 38c88d9; its CI run (`check`) passed in 9 min 20 s.
- v0.1.2 was tagged at 38c88d9. The release workflow ran from 12:17 to 12:26 UTC: four
  builds (linux/amd64 3 min 10 s, linux/arm64 2 min 6 s, darwin/arm64 3 min 14 s,
  darwin/amd64 7 min 11 s) and the publish job (39 s). The release was published at
  12:26:12 UTC.
- #100 (p2p Start) was left out: it conflicts with `main` and its check still fails. It
  waits for the next release.

### Proof (2026-11-30)

- The release carries `ahto-darwin-amd64`, `ahto-darwin-arm64`, `ahto-linux-amd64`,
  `ahto-linux-arm64`, `get.sh` and `SHA256SUMS`; it is not a draft.
- On the bench host (linux/amd64), `ahto-linux-amd64` passed `sha256sum -c` against
  `SHA256SUMS` and printed `ahto version v0.1.2`.
- On a Mac (darwin/arm64), `ahto-darwin-arm64` was installed by the new `ahto upgrade`
  (ADR 0018), its sha256 matched `SHA256SUMS`, and it printed `ahto version v0.1.2`.

## Fifth pass (2026-12-02): a problem statement and a social preview

### Found (main 66af442, 2026-12-02)

- The README opened by saying what ahto is, but never said what problem it solves. The
  feature list was in "What you get", after Quick start, so a first-time visitor had to
  work out why they would want it.
- The repository had no custom social preview (`usesCustomOpenGraphImage` was false), so a
  shared link showed GitHub's generic card.

### Decided

- Add one plain sentence on the problem and five short lines under the intro, condensed
  from the intro and "What you get" and linked to that section, so the long list is not
  repeated. Only lines 1 to 28 change, which keeps the change clear of edits to Quick start.
- Make the preview from the card that ahto.dev already uses: its page (`tools/og/card.html`
  in the site repository, rendered with headless Chrome) with the same mark, headline
  colours and fonts, at GitHub's recommended 1280 by 640, with the one-line description and
  the existing query screenshot from `docs/images/`.
- The image is kept in `docs/images/social-preview.png`. Uploading it in the repository
  settings is a separate step for the owner.

### Built

- `README.md`: the problem sentence and five feature lines.
- `docs/images/social-preview.png`: 1280 by 640 PNG, 160 KB, text inside a 40 px margin.

## Sixth pass (2026-12-02): the first screen says what ahto does for an agent

### Found (main 0ab08ce, 2026-12-02)

- The README's first screen (title to the "Quick start" heading) was 38 lines of what ahto
  is made of: an engine description, a feature list and a pointer to "What you get". It
  never showed an agent's question or answer, so a reader could not see what changes for
  an agent that today runs `git log` and `grep` itself. The whole file was 189 lines.
- Everything the long README sections said is already held by a page under `docs/`:
  the install guide and `ahto upgrade` ([getting-started](../../docs/getting-started.md)),
  every surface, path and port of the gateway ([gateway](../../docs/gateway.md)), `ahto setup`
  and its agents ([getting-started](../../docs/getting-started.md#connect-a-coding-agent)),
  and the Noir licence note ([parsing](../../docs/parsing.md)). No text had to move.
- The in-app docs are cut from the README: each `## ` heading is a page with a fixed slug in
  `ui/app/src/docs-data.ts` (`quick-start`, `what-you-get`, `the-api`, `languages`,
  `licence`), and `docs/parsing.md` links to `../README.md#languages`. Renaming or dropping
  one of those headings would change a published address.

### Decided

- The first screen is a title, a one-line problem, two lines on what ahto keeps, one worked
  MCP call with its measured time, one line on what it needs (nothing) and two links.
- Quick start, What you get, The API (which now opens with the agent endpoint and
  `ahto setup`), Languages, More and Licence keep their headings and so their addresses.
  Each section is cut to what a reader needs to start and links to the page that holds the
  rest.
- The example is a real call, not a mock-up: the numbers come from the measurement below,
  and the answer rows are cut from a real answer.

### Measured (2026-12-02)

Method: `ahto crawl https://github.com/golang/example` into a fresh lake (76 commits, 91
files parsed), `ahto serve --no-ui` on a loopback port, then `curl` (`time_total`) of the
MCP `tools/call` `function_call` with `name: explain_symbol` and `args.name` set to one
symbol, on an Apple M4 Pro, ahto v0.1.4-31-gc1e364c.

| Symbol | First call (ms) |
|---|---|
| `cleanListing` | 63 |
| `leadingTabs` | 88 |
| `queryHandler` | 71 |
| `addDocumentsHandler` | 55 |
| `include` | 59 |
| `ServeHTTP` | 79 |

The first call of a symbol runs the query (55 to 88 ms, median 67 ms). A repeat of the same
call for the same commit is answered from memory: five repeats of `cleanListing` took 1 to 7
ms. The README states the first-call range only. This is the method of study 0008 (a fresh
request, the process already running) on a small repository; it is not the `scripts/speed.sh`
golang/go benchmark and says nothing about a large history. The answer for `cleanListing`
had 22 rows: 1 definition, 1 doc, 1 caller, 5 callees, 7 history, 3 owners and 4 co-changes,
and no tests (the symbol has none).

### Built

- `README.md`: 189 lines to 175. The first screen (the lines before the "Quick start"
  heading) went from 38 lines to 51, because it now holds the example; most of the old 38
  were a feature list that "What you get" repeats. Section bodies, in lines: Quick start 33
  to 22, What you get 56 to 46 (including the private screenshot table), The API 17 to 15,
  Licence 11 to 7; Languages and More are unchanged.
- Checked: `scripts/docs-public.sh`, and that every link target and anchor in the README
  exists.
- The decision is recorded as ADR 0040.

## Seventh pass: Quick start shows what an engineer does first (2026-12-02)

### Why

Quick start ended in an SQL author count and `ahto serve`. It did not show connecting a
coding agent or any of what ahto answers, and the README had no map of the CLI.

### Changed

- Quick start: install, `ahto crawl`, `ahto setup`, then three engineer commands
  (`ahto function call explain_symbol name=cleanListing`, `ahto security posture`,
  `ahto history gotypes/weave.go`), then `ahto serve`. SQL is one sentence below it.
- New `### What the CLI covers` table (level 3, so it stays inside the Quick start page of the
  in-app docs; the level-2 headings and their addresses are unchanged, ADR 0040). Groups and
  wording come from `ahto --help` of `v0.1.4-55-ga05ed396`; every command in it is in that
  build. Notes taken from the docs, not from the README: agents are off by default and a run
  on a peer needs Linux and Firecracker (`docs/agents.md`); lake data does not move between
  peers yet (`docs/networking.md`). Neither doc says "experimental", so the README does not.
- "What you get" and "The API" became tables; the `ahto setup` block left "The API" (Quick
  start has it); "Languages" lost a sentence the table repeats. "One call, not ten" and the
  private blocks are unchanged (diffed).

### Measured (2026-12-02, Apple M-series laptop, ahto v0.1.4-55-ga05ed396, lake of golang/example)

| Command | Exit | Wall time |
|---|---|---|
| `ahto crawl https://github.com/golang/example` (fresh lake) | 0 | 3.07 s |
| `ahto setup --dry-run` | 0 | 1.30 s |
| `ahto function call explain_symbol name=cleanListing` | 0 | 0.23 to 0.28 s (24 lines) |
| `ahto security posture` | 0 | 0.76 to 1.05 s (16 lines) |
| `ahto history gotypes/weave.go` | 0 | 0.07 to 0.18 s (5 lines) |
| `ahto query sql "select count(*) from commits"` | 0 | prints 76 |

`ahto security findings` (2 lines) and `ahto function call hot_files limit=5` also ran; they
are not in the README. `ahto security scan .` fails on a directory with a dotted skill link,
so it is not shown.

| README.md | Before | After |
|---|---|---|
| Lines | 175 | 209 |
| Words (`wc -w`, private blocks included) | 980 | 1485 |
| Code fences (lines of three backticks) | 10 (5 blocks) | 8 (4 blocks) |

The README grew because the CLI table the pass asked for is about 25 lines and 450 words;
the other sections got shorter. Verified: `scripts/docs-public.sh` passes, every `docs/` and
`atlas/` link and anchor in the README resolves, `keel-check` exits 0.

### Duplicate found

`docs/commands.md` already lists every command by the same groups. The README table is a
shortened copy that links to it; if the two drift, `docs/commands.md` is the source.

## Eighth pass: `ahto -h` groups follow the workflow and setup comes first (2026-12-02)

### Why

`ahto -h` printed its command groups as Lake, Query, Serve, Setup, Tools: alphabetical,
because urfave/cli v3.14.0 sorts categories by name (`command_setup.go`) whatever order
`Commands` has. `ahto setup`, without which no coding agent sees ahto, sat in "Serve" after
`serve`, and "Setup" held doctor, version, config and upgrade, not `setup`. The README table
and `docs/commands.md` copied that order.

### Decided

- Seven groups in the order a person meets them: Start here (setup, crawl, serve), Ask the
  lake, Look after the lake, Gateway, Agents and peers, Look after ahto, Tools.
- ahto prints the groups in the order of their first command in `Commands`. urfave's named
  template `visibleCommandCategoryTemplate` cannot be redefined (it is parsed after the root
  template), so `wrapHelp` swaps the root template's reference to it for an inline copy that
  ranges over `groups`, a function that sorts `VisibleCategories()` by that position. No fork
  and no new dependency.
- Quick start runs `ahto setup` before `ahto crawl`, and the README table and
  `docs/commands.md` use the same seven groups with `setup` first. Anchors that named the old
  groups (`#query`, `#lake`, `#serve`) now name the new ones.

### Measured (2026-12-02, Apple M-series laptop)

| `ahto -h` | Before | After |
|---|---|---|
| Groups, in print order | Lake, Query, Serve, Setup, Tools | Start here, Ask the lake, Look after the lake, Gateway, Agents and peers, Look after ahto, Tools |
| Where `setup` is | 3rd group, after `serve` | first command of the first group |
| Lines over 100 columns | 1 (`write-token` usage, 104) | 0 |
| Wall time, 5 runs | 0.07, 0.03, 0.03, 0.03, 0.03 s | 0.03 s each |

### Found and fixed

`TestHelp` checked the width of every subcommand's help but not the root help, so the
104-column `write-token` line passed. The test now checks the root help the same way and
asserts the seven groups in order with `setup` first; it failed on the old usage line and
passes now. `go test ./cli/` passes, `scripts/docs-public.sh` passes.

## Ninth pass: a shorter CLI section and a tidier top (2026-12-03)

### Why

The `### What the CLI covers` table repeated what Quick start shows and what
`docs/commands.md` holds, the install-redirect note sat after it, the example was one dense
line of JSON, and the top ended in a tagline, a link line, a picture and the status line in
that order.

### Changed

- `README.md`: 214 to 177 lines. The CLI table is gone; Quick start keeps the short command
  list (comments aligned) and one sentence sending readers to `docs/commands.md`. "Start with
  `ahto setup`: without it your coding agents do not see ahto" is said once, there.
- Before the table went, every group and command in it was checked against
  `docs/commands.md`: all were there. The one note only the table had (agents are off by
  default and a run on a peer needs Linux and Firecracker) moved into the `agent run` row of
  `docs/commands.md`.
- The install-redirect note (`ahto.dev/install.sh` redirects to the newest release's
  `get.sh`) is dropped from the README: `docs/getting-started.md` already says it, inside a
  private block, in its Install section.
- "One call, not ten": the `function_call` JSON is pretty-printed (2 spaces, one key per
  line) and the answer block has aligned columns. No number or text of the answer changed.
- Order of the top: title, the two intro sentences, the one-liner and the demo and Quick
  start links, the picture, "One call, not ten", the status line, then Quick start. The
  level-2 headings are unchanged (ADR 0040); the in-app docs overview now holds the status
  line after the example.
- RFC 0001 named the removed table; that sentence now says it was removed.

### Proof

`scripts/docs-public.sh` passes; every relative link in `README.md` and `docs/commands.md`
resolves; the README renders through GitHub's markdown API with its tables and code blocks
intact.

### Follow-up, 2026-12-08: IO.md and AGENTS.md (issue 1235)

Asked: a reader of the public repository found `IO.md` confusing, most of all the "IO.md files"
section and the `?` and `??` commands, and the same text sat in `AGENTS.md`.

Found (git grep on main, ad1a5320): nothing in `scripts/`, `mise.toml`, `.github/`, `src/` or
the tests reads `IO.md` or the AGENTS.md section. `scripts/docs-public.sh` only strips private
blocks from `README.md` and `docs/`. The `<!-- iohr:memory -->` comment in `AGENTS.md` looks like
a marker the `iohr` tool (outside this repository) may use to find its block, so it stays with the
heading. The same `iohr atlas new` and `iohr sync` text is also in `atlas/README.md` and
`atlas/adr/0001`; those were left alone.

Decided: `IO.md` says what ahto is, how to build and test, where to read more, and one short
paragraph that `iohr` is optional. `AGENTS.md` keeps the `atlas/` front matter rule and one line
each for memory and roles; the `?` and `??` and context lines are gone. No private block was
needed: the paragraph names only a public tool and says it is optional.

Built: edits to `IO.md` and `AGENTS.md`. `grep -n '??' IO.md AGENTS.md` finds nothing.

### Follow-up, 2026-12-28: IO.md and inorbit.toml go

Asked: the owner, 2026-12-28: InOrbit is no longer used, so the two files are not needed any more.

Found (git grep on main, 6710ebad): no code, check, workflow or release step reads either file. `AGENTS.md`,
`atlas/README.md` and the two files in `atlas/roles/` still told a reader to run `iohr`. Each line of `IO.md` stands
elsewhere: what ahto is in `README.md`, the build and test tasks in `docs/development.md`, `AHTO_BIN_DIR` in
`docs/getting-started.md`, the rules in `AGENTS.md`. Only the paragraph about the tool itself has no other place.

Decided: both files go, with that paragraph. A new document is a copy of an older one with the next free number. These
stay: dated records, the `iohr.canvas` format (code and saved boards use it), the publisher name in the packages and
the licence lines, and the `.inorbit` lines in the ignore files, so that a local folder is never committed.

Built: the two files removed; `AGENTS.md`, `atlas/README.md` and the two role files without the tool.

## Tenth pass (2026-12-10): the README example re-measured on v0.2.2

### Asked

The owner, via the coordinator, 2026-12-10: the README said the "One call, not ten" example
was measured with v0.1.4-31-gc1e364c, but v0.2.2 is released. Re-measure it on the released
code, rewrite the section from the real answer, and read the whole README against v0.2.2.

### Found

- The README and ADR 0040 held the v0.1.4-31 numbers (55 to 88 ms, 22 rows in 7 sections).
  `docs/` held no copy of the answer (grep of `docs/` for `cleanListing` found only the
  Quick start line's command).
- In v0.2.2 `explain_symbol`, `explain_change`, `impact`, `relevant_tests` and `hot_files` are
  tools of their own in the default `/mcp` list (docs/mcp.md); `function_call` with the same
  name still answers the same rows.
- `ahto setup --help` lists Antigravity; the README, `docs/commands.md`, `docs/mcp.md` and
  `docs/getting-started.md` still named six agents.

### Measured (2026-12-10, a Mac, ahto v0.2.2)

Method, as in the sixth pass: a worktree at tag v0.2.2 (3adc7f9b), built with
`scripts/build.sh` (`ahto --version` printed `v0.2.2`, no `-dirty`); `ahto crawl
https://github.com/golang/example` into a fresh lake (1 ref, 76 commits, snapshot
480ac9e41e15); `ahto serve --no-ui` on a free loopback port, own data directory, query
memory 2GB and search memory 512MiB, OTLP and agent tap off; then `curl` (`time_total`) of
the MCP `tools/call` for six symbols, one first call each. The Mac was busy with other
sessions: load average 125 to 160 during the runs. Both runs below used a fresh gateway.

| Symbol | `function_call` first call (ms) | `explain_symbol` tool, first call (ms) |
|---|---|---|
| `cleanListing` | 187 | 219 |
| `leadingTabs` | 218 | 170 |
| `queryHandler` | 248 | 183 |
| `addDocumentsHandler` | 462 | 164 |
| `include` | 178 | 106 |
| `ServeHTTP` | 398 | 251 |

- `function_call`: 178 to 462 ms. The `explain_symbol` tool: 106 to 251 ms
  (load average 125 to 160). The answer's own `duration_ms` for `cleanListing` was 177 and 201. Five repeats of
  `cleanListing` took 1 to 3 ms in both runs.
- The old range (55 to 88 ms) was measured on an idle machine, so the two ranges are not a
  speed regression measurement; a run on an idle machine was not made.
- The answer for `cleanListing` has 22 rows in 7 sections: 1 definition, 1 doc, 1 caller,
  5 callees, 7 history, 3 owner, 4 co_change; no `test`, `reference` or `security` rows.
  The section names the code can return are `definition`, `doc`, `caller`, `callee`,
  `reference`, `test`, `history`, `owner`, `co_change` and `security`
  (`src/source/agenttools.go`); a cut answer ends in a `more` row (seen for `queryHandler`).
  Same 22 rows and 7 sections as v0.1.4-31, plus nothing new in the kinds.
- A second call, `relevant_tests` with `paths` `hello/reverse/reverse.go`: 2 rows
  (`ExampleString`, `TestString`, each with its `go test` command), 104 ms on a first call; for
  `slog-handler-guide/indenthandler3/indent_handler.go` 2 rows, 87 ms.

### Decided

- The README shows the direct `explain_symbol` tool, which is what an agent sees in the
  default list. It gives no v0.2.2 timing, because the run was at load average 125 to 160
  (coordinator, 2026-12-10); it keeps the v0.1.4-31 range and says so. One more example,
  `relevant_tests`, sits under it: it answers the next question an agent has (what to run),
  in two rows.
- Every row in the README is a row of the measured answer, with the history message cut to its
  subject; no row was written by hand.

### Built

- `README.md`: the section rewritten; the setup line names Antigravity. `docs/commands.md`,
  `docs/mcp.md` and `docs/getting-started.md`: the same agent list. ADR 0040: the new range.
- Checked, no change: the install line, the quick start commands (`ahto --help` of v0.2.2
  prints the same first steps), `security sync` and `posture`, `history`, `serve` address and
  `--stdio`, the API table paths against `docs/gateway.md`, the language table against
  `src/parse/languages.go`, every relative link and anchor, the eight screenshot files.

### Open

- Re-measure `explain_symbol` and `relevant_tests` on an idle machine with v0.2.2 and put the
  numbers back in the README (and ADR 0040).

## Eleventh pass (2026-12-23): a header that shows one real question, and the starter kit

Diagram: art-b0f7b959b402671aa667 (artifacts/diagrams/ahto-readme-how-its-top-is-made.json)

### Asked

The owner, 2026-12-23, about the top of the starter kit's README (the mark, a small tree, four steps): "this is
lovely. Can we do something like this for ahto main redme repo too?" And: "in ahto, add in readme mention about this at
the top somewhere so people can see it", which is the starter kit.

### Found (main 14ddada5, 2026-12-23)

- The top was the mark at 88 px, the heading, three sentences, a link line and the picture of the Linux kernel. The
  worked call ("One call, not ten") comes after the developer's note, so a reader scrolls to see what an agent gets.
- The web app cuts its docs from this file (`ui/app/src/docs-data.ts`), and `llms.txt` takes its title from the `# ahto`
  heading. Pictures belong in private blocks, which it drops.
- On github.com an image inside `<picture>` arrives wrapped in a link, and a script of the page puts it back. A headless
  Chrome on this repository's page showed the dark screenshots in dark, wide (1200) and narrow (390).
- `docs/design-tokens.md`: the mark has one drawing, and every copy reads it.

### The question, and where each word is from

ahto v0.2.11, the released darwin-arm64 binary, its sum checked; `ahto crawl https://github.com/golang/example` into a
fresh lake (76 commits, head 7f05d217867b, snapshot 480ac9e41e15); then MCP `tools/call` over `ahto serve --stdio`.

| Step in the picture | Call | From the answer |
|---|---|---|
| 1 The agent asks once | `explain_symbol`, `name: String` | 16 rows: 1 definition, 1 doc, 2 caller, 2 callee, 2 test, 1 history, 1 owner, 6 co_change |
| 2 Who needs it | the same answer | `caller hello/hello.go 68 main`; `test` `ExampleString` and `TestString` |
| 3 Why it is there | the same answer | `history`: Russ Cox, 1bcfdd08c558, 2023-07-28, "We want to revive golang.org/x/example as a test case for an experiment with a 'gonew' command." |
| 4 What to test | `relevant_tests`, `name: String` | `go test ./hello/reverse -run '^TestString$'`, and one command for `ExampleString` |

Checked against git in a clone: `git grep` finds the call in `hello/hello.go:68` (twice in one line, so two caller rows)
and the two tests; `git log` of `hello/reverse/reverse.go` has that one commit with that text. `commits`, `symbols` and
`calls` in the banner are tables of `ahto query tables`. "Code and history, one call away" is from the repository's
description on GitHub.

The older example still holds: `explain_symbol` for `cleanListing` answers the same 22 rows in 7 sections on v0.2.11.

### Decided

- `String` and not `cleanListing`: it is small, it has tests, and its commit says why it was written, so one symbol
  carries all four steps.
- No time in the pictures. None was measured for this pass.
- The heading `# ahto` stays, for `llms.txt` and the web docs. So the banner does not say the name a second time.
- The starter kit gets one sentence after the link line, outside the private blocks: people who read the web docs see it
  too. `llms.txt` lists only pages, so the kit is in `/docs/index.md` and `llms-full.txt`, not there.
- Drawn by a script, not by hand. `docs/images/picture.mjs` holds what every such picture shares (colours, cards, the
  list, the mark, which it reads from `logo.svg`), `docs/images/draw.mjs` holds what these say. The shared file is the
  starter kit's script, cut in two. It should live here, with the mark; the starter kit still has its own copy inside
  its `docs/img/draw.mjs` and should take this file next.

### Built

- `README.md`: the banner in place of the small centred mark, the four steps with a line that names the version and the
  repository, and the sentence about the starter kit. Nothing else moved; no sentence went. The developer's note is
  unchanged.
- `docs/images/`: `picture.mjs`, `draw.mjs`, and 8 SVG files (41 KB together): light and dark, wide and narrow.
- ADR 0040 and `docs/design-tokens.md`: one entry each.

### Proof

- `node docs/images/draw.mjs --check`: the files are what the script draws.
- Rendered with GitHub's Markdown service and its CSS at 1012 and 390 px, light and dark: looked at, nothing wider than
  the page.
- `scripts/docs-public.sh` passes. `splitDocs` over the real files: 30 pages, the overview is titled "ahto" and has the
  starter kit's sentence, and none of the pictures.
- `pnpm build` of `ui/app` with these files: `dist/llms.txt` opens with "# ahto", `dist/docs/index.md` and
  `dist/llms-full.txt` hold the sentence, and no picture or private marker is in `dist`. `pnpm test`: 921 of 921.

### Not shown

- The new pictures on github.com itself, above all the narrow ones: their rule joins the width and the colour scheme.
- A reader whose GitHub theme differs from the system's.
- Nothing in CI runs `draw.mjs --check` yet; adding it changes `ci/`, which needs a code owner.

## Twelfth pass (2026-12-28): the opening says what the agent gains

Diagram: art-eddd73bce3eeebe0329a (artifacts/diagrams/ahto-readme-opening-words.json)

### Asked

The owner, 2026-12-28, about the opening ("Your coding agent stops running `git log` and `grep` over and over."): it
"is great to a level but needs to be better". They then chose the new words as they stand in `README.md` now.

### Found (main 6710ebad, 2026-12-28)

- The old opening says what stops. The new one says what the agent has before it changes code: who uses it, who wrote it
  and why, which tests to run.
- "One call" was checked against real answers. `explain_symbol` for eight functions of this repository on the demo: where
  test files call the function, the answer has `test` rows (three of three: 1, 5 and 17 rows); where none does, it has
  none (five of five). One full answer (`SyncDir`) was read by part: callers, history with the commit's text, an owner.
- `relevant_tests` stays the second call: it follows the callers to tests that reach the function over other functions,
  and gives the command to run. The top picture shows it that way.
- The old words stand in one more place, the first line of `docs/mcp.md`. "Stops digging" stands only in the
  repository's description on GitHub.

### Decided

- The owner's words go in as they are. The developer's note, the banner and the pictures stay.
- The description on GitHub follows after the merge, in the same words: "Your coding agent knows the code before it
  changes it. Who uses it, who wrote it and why, which tests to run: one call over MCP or SQL. Local, open source, no
  cloud."
- `docs/mcp.md` keeps its line: it explains the server, and the new words were chosen for the README.

### Built

- `README.md`: the first two paragraphs under the heading. Nothing else moved.

### Not shown

- Whether readers understand the new opening faster than the old one; nobody was asked but the owner.

## Thirteenth pass (2026-12-29): the README example named the wrong owner

Diagram: art-7b4a594f9a6e5e07bf90 (artifacts/diagrams/what-counts-as-a-change-of-a-symbol.json)

**Found.** The example said that `cleanListing` has 3 owners and 7 history rows, the newest from
2025-09-15. `git log -L` finds no commit of 2025 that touches the function: those commits edited the
file above it, so it moved to another line. RFC 0042 has the cause and the repair.

**Changed.** The example is the answer of the repaired build on `golang/example` (76 commits,
2026-12-29): 12 rows in 7 sections, 1 definition, 1 doc, 1 caller, 5 callees, 1 history, 1 owner,
2 co_change. It says that a history starts where the file was added or moved to its path.

**Not shown.** The function was written in 2015 in `gotypes/weave.go`. ahto does not follow the move of
2023, so it names the person who moved the file. For the same reason the opening line says "who last
changed it" in place of "who wrote it" (decided by the owner, 2026-12-29). Since 2026-12-30 the text of the picture
and the skill for agents say it the same way.
