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

### Note

`get.sh` reads `AHTO_VERSION` to pick a release, and `scripts/version.sh` reads the same
name to stamp a build. A shell that set it for a build and then runs the installer installs
that version. Not changed now.
