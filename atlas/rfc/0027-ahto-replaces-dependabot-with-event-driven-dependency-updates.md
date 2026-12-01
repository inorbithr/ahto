---
kind: rfc
number: 27
title: ahto replaces Dependabot with event-driven dependency updates
status: accepted
date: 2026-11-30
public: false
summary: "A plan to turn Dependabot off and let ahto keep dependencies current: watch the registries for new versions of only the packages the lake already knows, act the minute a version clears its cooldown (at once for a security fix), apply with each ecosystem's own tool in a scratch export, prove it with ahto check, and keep one rolling update pull request per repository instead of a pile of superseded ones. Built in five chunks, run beside Dependabot until the numbers show it is faster, then cut over."
---

## Problem

Asked (owner, 2026-11-30): "one of the things that I would really love to have is ability that
we can totally disable githubs dependabot and switch to our own, faster solution, can you build a
plan how we could be able to do it more efficiently and faster and more responsively then
dependabot?"

The ask is a plan. Nothing is built by this document.

## What was found (2026-11-30)

### How ahto uses Dependabot today

- `.github/dependabot.yml` has three ecosystems: GitHub Actions, Go modules and npm (`ui/app`,
  pnpm). Each runs weekly on Monday with a 7-day cooldown, grouped into one patch-and-minor
  pull request and one major pull request per ecosystem.
- The file says the tools in `mise.toml` (go, golangci-lint, gitleaks, buf, pnpm, node and the
  rest) are not covered and "move by hand". The same will be true of the buf remote plugin
  versions that the per-language SDKs pin in `proto/buf.gen.sdk.yaml` (pull request #126).
- Dependabot has opened 6 pull requests in ahto (#40 to #43 on 2026-11-27, #101 and #102 on
  2026-11-30). All 6 were merged, between 1 and 10 hours after they opened.
- #43, the ui-major group, broke main's UI build: it moved `@xyflow/react` to 13 without
  touching the canvas. The fix is recorded in
  `atlas/studies/0023-the-canvas-moves-to-xyflow-13-after-the-dependabot-bump-brok.md`.

### What it costs in a larger repository

A private monorepo of the same organization has 12 ecosystem entries in its Dependabot file.
Its Dependabot pull requests from 2026-10-05 to 2026-11-26, read with `gh pr list` on 2026-11-30:

| | Count |
|---|---|
| Opened | 183 |
| Merged | 100 (median 0.7 hours from open to merge) |
| Closed without merging | 73 (median 45 hours open; superseded or conflicting) |
| Still open | 10 (the oldest opened 2026-11-03, 27 days ago) |

By ecosystem: npm 115, cargo 19, GitHub Actions 15, docker 15, docker compose 10, pub 6,
rust toolchain 3.

So 40% of the pull requests are thrown away, each with a full CI run, and some stall for weeks
because one package in a group breaks the build and holds every other package in it.

### Dependabot's limits

From GitHub's options reference
(https://docs.github.com/en/code-security/reference/supply-chain-security/dependabot-options-reference,
read 2026-11-30):

- `schedule.interval` can be daily, weekly, monthly, quarterly, semiannually, yearly or cron.
  The time of a run is best effort.
- Version updates have a default cooldown of 3 days. ahto sets 7.

The rest follows from how it works:

- It polls on a schedule. A version that clears its 7-day cooldown on a Tuesday waits until the
  next Monday. From release to pull request, that is 7 to 14 days.
- It runs on GitHub's side and cannot run our checks before it opens a pull request. Each
  pull request runs the full CI.
- Pull requests that touch the same lockfile conflict with each other. Every merge forces a
  rebase of the rest, which is where the closed-unmerged pile comes from.
- A major update arrives as a version bump only. Someone has to adapt the code, as #43 showed.
- It does not know mise tools, buf plugins, or the generated code that depends on them.

### Registry feeds

- **Go:** the module index at `https://index.golang.org/index?since=<time>` lists every new
  module version in publish order. One request a minute catches every release.
- **npm:** GitHub's notice of 2025-02-27
  (https://github.blog/changelog/2025-02-27-changes-and-deprecation-notice-for-npm-replication-apis/,
  with a reminder on 2025-04-22)
  says that from 2025-05-29 only `_changes` and `_all_docs` on `replicate.npmjs.com` stay
  supported. Users reported outages during the move. Chunk 1 tests whether `_changes` is
  reliable today. The fallback is one conditional GET (with an ETag) per package name the lake
  knows.
- **crates.io** (sparse index), **PyPI**, **GitHub Actions** (`git ls-remote --tags`) and
  **Docker registries** (tag lists): a conditional GET per known name. There are a few hundred
  names, so this is cheap.

### What ahto already has

- `src/deps` reads 10 manifest and lockfile kinds into packages with OSV ecosystem names:
  go.mod, npm, yarn and pnpm locks, Cargo.lock, poetry, uv and Pipfile locks, requirements.txt,
  composer.lock and Gemfile.lock. It also compares versions the way each ecosystem does.
- `src/advisory` and the `advisories` table sync OSV, CISA KEV and EPSS into the lake
  (`atlas/rfc/0009`, step A). Step B matches them against each repository's dependencies.
- `src/syncer` keeps every repository's tip current on a schedule, so the lake already knows
  every dependency of every repository at its tip.
- `src/forge` is ahto's one GitHub REST client. It only reads today.
- `ahto check` (`atlas/rfc/0015`) keys each CI check on the files it reads. After an update,
  only the checks whose inputs changed run again.
- `src/agent` (`atlas/rfc/0016`) can run Claude, Codex and others on a task.
- The task tree (`atlas/rfc/0020`) can hold the work items.

## Goals and how they are measured

| | Dependabot today | Target |
|---|---|---|
| Patch or minor, from eligible to pull request | 0 to 7 days (next Monday) | under 15 minutes |
| Security fix, from the OSV entry to pull request | its own path, separate from version updates | under 15 minutes, with no cooldown |
| Pull requests closed without merging | 40% (183 opened, 73 closed) | 0: one rolling pull request per repository |
| Main broken by an update | happened (#43) | 0: nothing merges unless `check` passes |
| Covered | actions, gomod, npm | the same, plus mise tools, buf plugins, generated code and the Go toolchain line |
| CI per update | the full run, every time | only the checks whose inputs changed (`ahto check`) |

"Eligible" means published at least the cooldown ago. The cooldown stays: it is the defence
against a compromised release, and the speed comes from acting the minute it ends.

## Proposal

`ahto deps` on the command line and a `DepsService` in the gateway (REST, gRPC and MCP, like
every other service), backed by a job inside `ahto serve`.

```mermaid
flowchart LR
  F[Registry feeds and OSV] --> W[Watch: package_versions table]
  L[Lake: dependencies of every repository at its tip] --> P[Plan: candidates with eligible_at]
  W --> P
  C[Policy: deps.yaml or dependabot.yml] --> P
  P -->|timer at eligible_at| A[Apply: native tools in a scratch export]
  A --> K[ahto check: only the affected checks]
  K -->|pass| T[Rolling pull request per repository]
  K -->|fail| B[Split the batch: keep the rest, isolate the breaker]
  B --> A
  T -->|required check green| M[Squash-merge]
```

### A. Watch

- A new lake table, `package_versions`: ecosystem, name, version, published_at, yanked and
  source. It is filled from the feeds above, for the names that appear in the lake's dependency
  rows only.
- mise tools are read with `mise outdated --json`. The buf plugins pinned in the `buf.gen*.yaml`
  files are read from the Buf registry.
- A new advisory in the existing OSV sync is a watch event too.

### B. Plan

The plan is a query: the dependencies at each tip, joined to `package_versions` and to the
policy. It gives candidate updates, each with an `eligible_at` time:

- published_at plus the cooldown, for a normal update
- now, for an update that fixes an advisory the repository is exposed to

A timer fires at each `eligible_at`. Nothing waits for a weekly run.

The policy is a repository file, `.ahto/deps.yaml`. It covers the cooldown per ecosystem and
per package, groups, ignore rules, and which updates may merge on a green check. Until it
exists, `.github/dependabot.yml` is read as the policy, so moving over needs no new
configuration.

### C. Apply

- The work happens in a `git archive` export of the tip, never in a shared checkout.
- It runs each ecosystem's own tool, so lockfiles and checksums stay correct without our own
  lockfile writer:
  - `go get mod@v` and `go mod tidy`
  - `pnpm update --lockfile-only`
  - `cargo update -p`
  - `mise upgrade` and `mise lock`
- Then it regenerates what depends on the update, for example `mise run proto` after a buf
  plugin moves.
- No install scripts run (`--ignore-scripts`). No token is present in the export.
- Where the registry offers provenance, it is checked: npm attestations and Go's checksum
  database.

### D. Prove

- `ahto check` runs in the export. Only the checks whose inputs changed run.
- If the batch fails, it is split in halves until the package that breaks it is found. The rest
  ship. The breaker becomes its own item, and for a major it goes to step F.

### E. Ship

- **The branch:** one rolling branch per repository, `deps/train`, with one pull request. New
  updates arrive as new commits. When main moves, main is merged in, with conflicts listed by
  `git merge-tree` and lockfiles regenerated rather than merged by hand. Nothing is
  force-pushed.
- **The body:** a report, with a table of the updates, links to the release notes, and the OSV
  ids each one fixes.
- **The identity:** a GitHub App installation token. A pull request opened with a workflow's
  `GITHUB_TOKEN` does not start CI, and no personal token goes to a server. This is
  `src/forge`'s first write path.
- **Merging:** a squash-merge once the required `check` passes, when the policy allows it.
  - Patch and minor updates past their cooldown: yes.
  - Majors: not at first. They need a review until the numbers earn the trust.

### F. Majors

Each major gets its own pull request. An agent (`atlas/rfc/0016`) is given:

- the build and test errors
- the package's changelog
- the call sites from ahto's parse tables

It adapts the code. The same gate as step D applies. The fix in study 0023 is the first test
case: it must reproduce the three `canvas.tsx` changes from the `@xyflow/react` 13 errors.

### G. Security

- A new OSV advisory that matches a dependency at a tip (`atlas/rfc/0009`, step B) is applied
  at once, at the lowest fixed version, ahead of the train.
- For Go, govulncheck's call trace ranks whether the vulnerable code is reachable.

## Turning Dependabot off

1. **Shadow, two weeks per repository.** ahto runs in dry-run beside Dependabot and logs, for
   every update:
   - when it would have opened the pull request, against when Dependabot did
   - whether it picked the same versions
   - whether `check` passed
2. **Cutover per repository,** once the shadow numbers meet the goals table:
   - Delete `.github/dependabot.yml`. This ends version updates.
   - Turn off Dependabot security updates with
     `DELETE /repos/{owner}/{repo}/automated-security-fixes`. This is a repository setting
     change, so the owner says yes per repository.
   - Keep Dependabot alerts on at first as a free second source. Turn them off later with
     `DELETE /repos/{owner}/{repo}/vulnerability-alerts` if they add nothing.
   - Update `SECURITY.md`, `CONTRIBUTING.md` and `docs/how-to.md`, which name Dependabot today.
3. **Order:** ahto first, then the organization's other repositories, one at a time, each by
   the owner's choice.

## Chunks

Each chunk ships with its tests and a study of its measurements.

1. **Watch and plan, read-only.** The `package_versions` table, feeds for Go, npm, GitHub
   Actions and mise, and `ahto deps outdated` (CLI and RPC). The proof is a match with
   `go list -m -u all`, `pnpm outdated` and `mise outdated` on ahto. The shadow log starts.
2. **Apply and prove.** `ahto deps apply --dry-run` builds the train branch locally in an
   export, runs `ahto check`, and splits a failing batch.
3. **Ship.** The GitHub App writer in `src/forge` and the rolling pull request on ahto, with
   Dependabot still on.
4. **Security and majors.** The OSV trigger, and the agent that adapts majors, tested on the
   study 0023 case.
5. **Cutover.** ahto, then the other repositories.

## Alternatives considered

- **Keep Dependabot and tune it** (daily or cron schedule, a shorter cooldown). This is
  cheaper, but each run is still a poll on GitHub's side, every pull request still runs the
  full CI, the lockfile conflicts and superseded pull requests stay, and mise tools stay
  uncovered.
- **Self-hosted Renovate.** It is mature. It has a rolling dependency dashboard and supports
  more ecosystems. It still polls on a schedule, does not know the lake or `ahto check`, and is
  a second service to run. If chunks 1 and 2 cost much more than planned, it is the
  off-the-shelf fallback.
- **Our own lockfile writers.** Rejected: the native tools already do this correctly. We
  maintain the watch, plan and ship steps only.

## Trade-offs and risks

- Every ecosystem added is one feed and one apply command to keep working. The order follows
  usage: Go, npm and actions first. Cargo, Docker and pub come when the other repositories
  cut over.
- Merging on a green check trusts the tests. Majors stay reviewed. The cooldown and the
  provenance checks stay for supply-chain safety.
- The npm `_changes` feed had outages in 2025. The per-package fallback keeps updates moving
  without it.

## Decisions (owner, 2026-11-30)

1. **Scope:** ahto first, then every repository of the organization. The aim is a production
   system, not a prototype.
2. **Where it runs:** on the demo server, which already runs `ahto serve`. It runs as its own
   system user and unit (`ahto-deps`) with its own data directory, not inside the public
   gateway: the public gateway never serves `DepsService`. Only that user can read the App's
   private key (mode 0600).
3. **The GitHub App:** the owner creates it in the organization's settings. It is private, has
   no webhook, and is installed on the chosen repositories only. Permissions:

   | Permission | Access | Why |
   |---|---|---|
   | Metadata | read | required by GitHub |
   | Contents | write | push the `deps/*` branches |
   | Pull requests | write | open and update the rolling pull request, and merge it |
   | Workflows | write | push updates to the action pins in `.github/workflows` |
   | Checks | read | wait for the required `check` |
   | Actions | read | read a failed run's logs for the split |
   | Dependabot alerts | read | compare against Dependabot during the shadow run |

   It gets no administration permission. The cutover setting changes stay with the owner.
4. **Majors:** an agent-adapted major may merge once `check` passes and the owner has approved
   the pull request on GitHub. ahto waits for that approving review and does not ask anywhere
   else.
5. **Dependabot alerts:** they stay on until the shadow numbers show ahto is better. After that,
   they are turned off with the rest of Dependabot.

## Status log

- 2026-11-30: proposed. Plan only. Nothing is built.
- 2026-11-30: accepted with the owner's decisions above. Chunk 1 starts.
- 2026-11-30: chunk 1 built (watch and plan, read-only). The lake has two new tables:
  `package_versions` (what the registries list, replaced by each sync) and `deps_shadow` (the
  updates ahto would have proposed, appended). Readers: the Go module proxy (`@v/list` and
  `.info`) with the module index as a since-feed, the npm registry (one document per package,
  ETag cached), `git ls-remote --tags` for GitHub Actions, and `mise ls-remote --json` for mise
  tools. `mise outdated` was not used because it lists only installed tools (mise 2026.9.12,
  checked 2026-11-30). The advisory feed fetch and its ETag cache moved to
  `src/internal/httpcache`, so both syncs share them. The planner picks, per direct dependency,
  the newest version past its cooldown. The cooldown comes from `.ahto/deps.yaml`, else
  `.github/dependabot.yml`, else 7 days. A release with no date waits its cooldown from the sync
  that first saw it. A version that fixes an advisory affecting the one in use skips the
  cooldown. Surfaces: `ahto deps outdated [repo]`, `ahto deps sync [repo...]` and `DepsService`
  (`ListOutdated`, `SyncVersions`) over REST, gRPC and MCP. A sync is refused in public mode.
  Nothing is written to a repository yet.
- 2026-12-01: chunk 2 built (apply and prove, dry run). `ahto deps apply --dry-run [repo]` takes
  the planner's updates past their cooldown, holds majors as their own items, and builds the
  train in a scratch export of the repository's head, one commit per update. Go uses `go get`
  and `go mod tidy`. npm uses `pnpm update --lockfile-only --ignore-scripts` in the lockfile's
  folder. mise sets the version in `mise.toml` and runs `mise lock`. Actions move the `uses:`
  SHA pin to the new tag's commit and rewrite its version comment. Then `ahto check` runs only
  the checks whose inputs changed, and a failing batch is split in halves until the update that
  breaks it is found. `--each` tries every update alone first, `--keep` keeps the export,
  `--diff` prints the train. Nothing is pushed and no pull request is opened. Measured in study
  0034. Changes from section C:
  - **An alternates export, not `git archive`.** `workspace.Export` makes a Git repository that
    borrows the mirror's objects through `objects/info/alternates`, checked out at the head. It
    copies no objects and none of the mirror's config, and the train needs a repository to
    commit to, which an archive is not.
  - **`mise lock` only, not `mise upgrade`.** `mise upgrade` installs the tool and runs the
    repository's install hooks. `mise lock` resolves the new version's checksums and URLs
    without installing it. The version in `mise.toml` is set by ahto first.
  - **No regeneration step yet.** Nothing in ahto's checks needed one for this train. It comes
    when a buf plugin update needs `mise run proto`.
  - **Provenance checks are not in this chunk.** Go's checksum database is consulted by
    `go get` itself. npm attestations come with chunk 4.

  The tools run through `mise exec` with an environment from which every variable that looks
  like a token, secret, password or key is removed, plus `CI=true`, `GIT_TERMINAL_PROMPT=0` and
  `MISE_YES=1`. Git runs there without the global or system config. File edits are confined to
  the export with `os.OpenRoot`. It stays CLI only in this chunk: it runs for many minutes on
  every core, writes only a scratch folder, and has no job model yet for progress or cancel.
  An RPC that the public gateway must never serve would be one more surface to guard for no
  user. The RPC comes in chunk 3, when the `ahto-deps` unit runs the train on its own timer.

  Two chunk 1 bugs were found and fixed: `httpcache.Fetch` panicked on a nil client (`deps
  sync` without one), and the pnpm parser called a package direct by name only, so a transitive
  `typescript` 5.4.5 beside the project's own 7.0.2 was planned as an update, which pnpm would
  have applied as a downgrade. Open: the Go reader plans `go-libp2p` to `v6.0.23+incompatible`,
  an old pre-modules tag. It should skip `+incompatible` versions for a module with a `go.mod`.
