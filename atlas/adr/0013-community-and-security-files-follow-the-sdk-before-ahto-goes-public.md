---
kind: adr
number: 13
title: Community and security files follow the sdk before ahto goes public
status: accepted
date: 2026-11-27
public: false
summary: "Before the repository goes public it gets the community and security files that inorbithr/sdk has (Dependabot, issue and pull request templates, CONTRIBUTING, CODE_OF_CONDUCT, SUPPORT, a rewritten SECURITY, zizmor, dependency review and OpenSSF Scorecard), adapted to one Go binary with a web app, and the last internal references leave the text."
---

## Context

ahto is about to become a public repository. On 2026-11-27 the repository had a
`SECURITY.md`, `CODEOWNERS`, `ci.yml` and `ci-image.yml`, and none of the files a public
project needs for outside contributors and security reports. The organization's public
repository `inorbithr/sdk` already has them; its files were read on 2026-11-27 with
`gh api repos/inorbithr/sdk/contents/<path>`.

What was found on 2026-11-27:

- **Repository settings.** The allowed actions are GitHub's own plus `jdx/mise-action`,
  three `docker/*` actions, `zizmorcore/zizmor-action`, `ossf/scorecard-action` and
  `dependabot/fetch-metadata`, and every action must be pinned to a full commit SHA. Secret
  scanning and push protection are on. Private vulnerability reporting cannot be read or
  turned on while the repository is private (the API answers 404).
- **Duplicates.** The old `SECURITY.md` repeated the token rule of
  [docs/security.md](../../docs/security.md#how-ahto-keeps-itself-safe) and the `.env` rule
  of [docs/adapters.md](../../docs/adapters.md). The sdk's `gitleaks` job would repeat the
  `secrets` task that `mise run check` already runs in `ci.yml`.
- **Internal references.** `atlas/` and eight Go comments named the private repository where
  MCP plays and retests are written down; PRD 0002 named the sessions that built the backend;
  `coordination.toml` held an internal plan id. ADR 0007 had left these out of its cleanup.

## Decided

1. **Copy the sdk where it fits, and say so.** Each new file is modelled on the sdk's, and the
   workflows copy its SHA pins exactly, with the version in a comment.
2. **Dependabot** (`.github/dependabot.yml`): weekly, grouped (minor and patch in one pull
   request, majors in another), a 7-day cooldown, for the actions, the Go modules, the web
   app (the npm ecosystem reads `pnpm-lock.yaml`) and the CI image's base (`ci/Dockerfile`).
   The tools in `mise.toml` keep moving by hand with `mise lock`. Nothing merges itself.
   One version is ignored by name (added 2026-12-23): go-libp2p's tag v6.0.23 of 2018, the only tag
   above its real v0 releases. It does not resolve, Dependabot took it for the newest, and the weekly
   Go run failed on 2026-12-14 and 2026-12-21 without offering v0.53.0 or later. An ignore rule also
   holds back security updates, so the range is v6 only.
3. **Templates.** A bug form that asks for `ahto version`, a feature form, no blank issues, a
   link that sends vulnerabilities to private reporting, and a pull request checklist that
   names `mise run check` and the generated directories.
4. **CONTRIBUTING, SUPPORT, CODE_OF_CONDUCT.** CONTRIBUTING links to
   [docs/development.md](../../docs/development.md), ADR 0006, ADR 0008 and `AGENTS.md`
   instead of repeating them. SUPPORT holds the version and system policy: only the latest
   release receives fixes, and until the first release that is `main`. The code of conduct is
   the sdk's Contributor Covenant 2.1, word for word.
5. **SECURITY.md** follows the sdk: scope, private reporting through the Security tab, the
   sdk's response targets, coordinated disclosure within 90 days, safe harbour, and the
   supported version from SUPPORT. How ahto protects itself while it runs stays in
   `docs/security.md` and is linked.
6. **Workflows.** `security.yml` runs zizmor and dependency review, and `scorecard.yml` runs
   OpenSSF Scorecard, all with `permissions: {}` at the top and each job asking only for what
   it uses. The jobs skip while the repository is private, because code scanning needs it
   public (or GitHub Advanced Security).
7. **Left out of the sdk's files:** the `gitleaks` job (already in `mise run check`), the
   CodeQL job (ahto's Go build needs cgo and DuckDB, and the sdk's matrix is for its seven
   languages; it can be added once the repository is public), the sdk's merge queue trigger
   (ahto has no merge queue), the sdk's EU Cyber Resilience Act and runner sections of its
   security policy, `GOVERNANCE.md` and the sdk's own release and SDK workflows.
8. **`.editorconfig` and `.gitattributes`** come from the sdk, cut to ahto's languages. The
   generated `src/pb/ahto/`, `src/pb/descriptor.binpb` and `ui/app/src/gen/` are marked
   `linguist-generated`. No tracked file had CRLF line endings, so `eol=lf` changes nothing.
9. **Text pass.** Each mention of the private repository now says what was found and on
   which date ("an MCP retest, 2026-11-27"). Session names became "the backend".
   `coordination.toml` is removed; no tracked file read it.

## Consequences

- After the repository goes public, turn on private vulnerability reporting
  (Settings, Code security) so the link in `SECURITY.md` and the issue chooser works.
- The first runs of zizmor, dependency review and Scorecard happen after the switch; until
  then those jobs show as skipped.
- A new internal reference in a document or a comment is caught by the search in ADR 0007's
  consequences.

## History

- 2026-11-27: written and accepted with the files it describes.
