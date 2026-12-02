# Contributing

Thanks for helping. This page covers setup, the rules that keep ahto one small binary,
and how a change gets merged.

## Setup

1. Install [mise](https://mise.jdx.dev/getting-started.html) and a C compiler (ahto uses
   cgo for DuckDB and the parsers).
2. `mise install` in the repository root. It installs the pinned Go, Node, pnpm, buf and
   every linter, then builds ahto.
3. `mise run check` runs every check CI runs; `mise run ui:check` does the same for the web
   app. `mise tasks` lists the rest.

[docs/development.md](docs/development.md) has every task, the web app and the repository
layout.

## The rules that matter

- **One binary.** ahto ships as a single binary with no service around it
  ([ADR 0008](atlas/adr/0008-ahto-ships-as-one-binary.md)). A change that needs a server, an
  account or a download at run time needs a design document first.
- **Licences stay Apache-2.0 compatible.** ahto is Apache-2.0. A dependency under a copyleft
  licence goes behind a build tag and out of release builds, as the Noir grammar does
  ([ADR 0006](atlas/adr/0006-ahto-is-apache-2-0-noir-only-behind-a-build-tag.md)). New
  third-party code that is vendored is listed in [NOTICE](NOTICE).
- **Generated code is generated.** `sdk/go/` comes from `proto/` (`mise run proto`), `sdk/python/`,
  `sdk/rust/` and `sdk/ts/` from `mise run proto:sdk`, and
  `ui/app/src/gen/` from `mise run ui:proto`; never edit them by hand.
- **Docs move with the code.** A changed command, table, setting or MCP tool updates
  `docs/` in the same pull request. The web app's docs pages are built from those files.
- **Bigger changes start in `atlas/`.** Design documents (PRDs, RFCs, ADRs and studies)
  say what was asked, found, decided and built ([atlas/README.md](atlas/README.md)).
- **Dependencies stay current.** Dependabot groups the updates weekly and a maintainer
  merges them once CI passes ([dependabot.yml](.github/dependabot.yml)).

## Commits and pull requests

- Titles follow [Conventional Commits](https://www.conventionalcommits.org) with the area as
  scope: `feat(function): ...`, `fix(ui): ...`, `docs: ...`.
- Breaking changes use `!` (`feat(query)!: ...`) and explain the migration in the body.
- Keep a pull request to one change. CI must be green; the required check is `check`.
- The body keeps the template's sections. **Not proven live** says what only a unit test, a
  mock or another setup shows. **Follow-ups** links an issue for each piece of work left for
  later; work named only in a pull request's text gets lost. A known security hole is fixed in
  the pull request, never left as a follow-up.
- A pull request leaves draft only after a review by someone other than its author. A report
  that the work is done is checked against the diff, not taken on trust.
- By contributing, you agree that your contribution is licensed under the
  [Apache License 2.0](LICENSE), as its section 5 says.

## Using coding agents

The repository is set up for agents. [AGENTS.md](AGENTS.md) (read by most agents) and
`CLAUDE.md` (Claude Code) hold the same rules, and `.mcp.json` points agents at ahto's own
MCP server. Whatever tool you use, you are responsible for what you submit: run
`mise run check` and read the diff.

## Security

Do not report a vulnerability in an issue or a pull request. [SECURITY.md](SECURITY.md)
says how to report it privately.

## Code of conduct

This project follows the [Contributor Covenant](CODE_OF_CONDUCT.md).
