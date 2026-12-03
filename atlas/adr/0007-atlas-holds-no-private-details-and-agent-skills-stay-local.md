---
kind: adr
number: 7
title: Atlas holds no private details, and agent skills stay local
status: accepted
date: 2026-11-26
public: false
summary: "Atlas documents record what was asked and decided without profanity, local session ids, home paths, private repositories or hosting details, and the agent skills in .claude are kept on each machine, out of git, because they describe a deploy that will change."
---

## Asked

Owner, 2026-11-26: go through every document in `atlas/` and remove anything that might be
sensitive, remove the swearing the owner's quotes carried, and keep `.claude` with its skills
only locally, because the deployment they describe will soon change to a production setup.

## Found (2026-11-26, `git ls-files atlas`, 60 files)

- **Profanity:** 4 lines, all owner quotes: RFC 0015 (1) and PRD 0002 (3).
- **Local agent session ids:** 9 lines in PRD 0002.
- **Home paths and private repositories:** paths under the home folder, and commits of the
  macOS app's private repository, in PRD 0002 and RFC 0006.
- **Hosting details:** the server provider, its firewall and the CDN's SSL setup, in
  studies 0007 and 0008 and PRD 0002.
- **Internal coordination wording:** the name of the internal tool that routes work, in RFC
  0004, RFC 0009 and spike 0006.
- **No emails, no real IP addresses and no secrets were found.** Every address-like match was
  loopback or a version number. Every `@` was a sample (`ann@example.com`), a package version,
  or a pattern such as `users.noreply.github.com`.
- **`.claude/skills` was tracked:** 4 skills (ci, deploy, public safety, shipping a change).
  `.claude` was already excluded from the `@go` inputs of `ci/checks.json`, so CI needs no
  change.

## Decided

1. **Owner quotes with profanity become paraphrases** that keep the meaning ("the owner said
   the select box looks bad"). They are no longer shown in quotation marks.
2. **Session ids, home paths, private repository names and their commits are replaced** with
   what they stand for: "the backend session", "the macOS app's source", "the brand's
   `tokens.json`".
3. **The server provider and the CDN are not named.** The facts that matter stay: the size of
   the server, the firewall, and the TLS setup.
4. **InOrbit and the public `@inorbithr/ui` package stay named.** ahto uses that brand and
   that package. `0x19` stays where it is the string the public-safety checks search for, or in
   records of what happened before 2026-11-27. On that date the repository moved to the
   `inorbithr` organization and the Go module path became `github.com/inorbithr/ahto`
   (ADR 0009). `iohr` stays where it names the public CLI that made the template.
5. **`.claude/` is in `.gitignore`.** The skills were removed from the index with
   `git rm --cached`, so each machine keeps its copy on disk.
6. **Git history is not rewritten.** Earlier commits still hold the old text. Removing it
   would need a force push, which the repository's rules forbid. If the repository becomes
   public, the owner decides whether to squash its history first.

## Consequences

- A new atlas document follows the same rules. Before a commit, search `atlas/` for swear
  words, session ids, home paths, emails, IP addresses and the provider names.

- `IO.md`, `inorbit.toml` and `AGENTS.md` sit outside `atlas/` and still
  name internal tools. They were not part of this cleanup. `coordination.toml` was removed on
  2026-11-27 (ADR 0013).

## History

- 2026-11-26: written and accepted. The cleanup was done in the same commit.
- 2026-11-27: decision 5 is narrowed by ADR 0012: the shared agent files (`settings.json` and
  the `ahto-mcp` skill) are committed; the deploy skills stay local.
- 2026-11-27: a second pass before the repository goes public (ADR 0013). The name of the
  internal private repository was replaced, in `atlas/` and in Go comments, by what was found
  and on which date; session names in PRD 0002 became "the backend"; `coordination.toml` was
  removed.

## Update 2026-12-03: `.inorbit/` stays local, and `canvas/` and `models/` leave the atlas

Asked: `.inorbit/` is a local folder for now, so it must not be in the repository, and the
atlas folders `canvas/` and `models/` should go, with the READMEs updated.

Found: 85 files of `.inorbit/` (memory notes and the space link) were tracked. `atlas/canvas/`
held one sample board and `atlas/models/` held only a README. No code under `src/` or `cli/`
reads either folder. The only links were in `atlas/README.md` and two sentences in RFC 0006.

Done: `.inorbit/` is untracked and `/.inorbit/` is in `.gitignore`, so a local copy is never
committed again. `atlas/canvas/` and `atlas/models/` are deleted. `atlas/README.md`,
`AGENTS.md`, `IO.md`, `inorbit.toml`, `.dockerignore`, `ci/checks.json` and RFC 0006 no longer
point at them. The old files stay in git history; nothing was rewritten.
