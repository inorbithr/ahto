---
kind: rfc
number: 54
title: How ahto installs, updates, runs as a service and is signed on macOS
status: accepted
date: 2026-12-13
public: true
summary: "ahto gets one install, one signed release, one update path and one per-user background service on macOS, so a terminal app such as Ahto Term can bring ahto in without owning it: a signed release statement (tag, channel, issued-at, file hashes) the binary checks before it replaces itself, with a key-revocation path, `ahto upgrade` with stable and edge channels and no silent downgrade, `ahto version -o json` with fields appended, `ahto service install|start|stop|status|uninstall` as a LaunchAgent that never replaces an existing Docker, Homebrew or manual install, an installer that can write the PATH and completions on request, and an offline copy another product can carry and verify. Four checksum routines and two installers fold into one each. The maintainer decided on 2026-12-13: releases are signed with the existing AHTO_PUBLISH_KEY under the domain prefix ahto/release/v1, and the other six choices as recommended. Docs only; no code in this PR."
---

# How ahto installs, updates, runs as a service and is signed on macOS

Docs only. This RFC is the design; each chunk in "The later pull requests" is its own PR.
Nobody creates, replaces or rotates a key because of this document.

## Problem

A terminal app, Ahto Term, wants to ship beside ahto: install Term and you have a working
`ahto`, but the two stay independent products. The maintainer decided on 2026-12-13 (R1 to
R6, in plain words):

- **R1** `ahto` is on the PATH of every terminal, one copy per Mac, shared by people, agents
  and scripts.
- **R2** ahto updates on its own channel (`stable` for customers, `edge` for the maintainer's
  daily use), independent of Term. Term supports a range of ahto versions.
- **R3** Installing Term gets a working ahto through ahto's own official installer, or a
  verified offline copy of the release, with no second manual step.
- **R4** The gateway service belongs to ahto and runs when Term is closed.
- **R5** Existing setups (a Docker container, Homebrew, a manual install) keep working and are
  never replaced.
- **R6** Official Term never silently trusts an unofficial ahto. ahto stays open source and
  self-built gateways stay allowed; safety comes from layers, not from a lock-in.

Term's side is written in its own study (Term PRD 0008, section 10, "Asks for the ahto
team"). This RFC answers the asks that belong to ahto and says which later PR covers each.
Today ahto cannot meet R1 to R4 and R6: it has an installer and an updater, but no signature
anyone can pin, no channel, no service and no way to tell what build is running.

## What exists today

Read on 2026-12-13 at main fa766fde (release v0.2.4).

| Area | Today | Where |
| --- | --- | --- |
| Installer | `scripts/get.sh`: per user, no sudo, default `~/.local/bin/ahto`, archive checked against `SHA256SUMS`, runs `ahto version` and `ahto doctor`, `--from <dir\|url>` and `--binary` for an offline copy, `--dry-run` | scripts/get.sh:1-36, :53, :113-116, :130-143 |
| PATH | A hint only, per `$SHELL` (zsh, bash, fish); nothing is written | scripts/get.sh:298-311 |
| Completions | None (`ahto completion` is not a command) | cli/ |
| Update | `ahto upgrade` (alias `update`): `--check`, `--version vX.Y.Z` (an older one is accepted), `--from`, `--force`; sha256 only; atomic rename; source and package-managed builds refused without `--force` | cli/upgrade.go:32-53, :108-110; src/upgrade/upgrade.go:134 (Latest), :173 (Install), :357, :391 (sumFor) |
| Channels | None: "latest" is GitHub's latest, which leaves prereleases out | src/upgrade/upgrade.go:134 |
| Version | `ahto version -o json` is a JSON array of `{name, version}` (ahto, go, git, duckdb, lake schema, platform, cgo). No channel, build identity or capability level | cli/version.go:17-70 |
| Service | None. `ahto serve --background` and `--stop` (pid file, no restart on crash); in-place restart by re-exec that notices launchd through `XPC_SERVICE_NAME` | cli/serve_background.go:24-25; cli/serve_restart.go:98-110; ADR 0069 |
| Plist writer | `scripts/speed-mac-install.sh` writes the nightly speed job as `dev.ahto.speed`: the only plist writer in the repository | scripts/speed-mac-install.sh:16-59 |
| macOS signing | Ad hoc only (`codesign --sign -`), no hardened runtime, no notarization | scripts/build.sh:104-107, :123-124; ADR 0008 |
| Release integrity | `SHA256SUMS`, build provenance attestations for every file (`gh attestation verify <file> --repo inorbithr/ahto`); no detached signature on any release file | .github/workflows/release.yml:204-210, :331; CREDENTIALS.md:58 |
| Keys | `AHTO_PUBLISH_KEY` (ed25519) signs crawl-bundle manifests, its public half `AHTO_BUNDLE_KEY` is compiled into builds; `AHTO_APT_KEY` (gpg) signs the APT `Release` | CREDENTIALS.md:40-44; scripts/build.sh:53-63; RFC 0044 "Signing" |
| Homebrew | Formula `ahto` in the tap, opened as a pull request by `scripts/tap.sh`; no `service do` block, no cask | scripts/formula.sh, scripts/tap.sh |

Developer ID signing and notarization need the maintainer's Developer ID Application certificate in
the protected `release` environment; that is the decision in #1632, and nothing here assumes it.

## Documents this RFC amends

It extends these; none is contradicted.

- **ADR 0008 (one binary).** Keeps one binary and the install layout. Amends its statement that
  macOS builds are ad hoc signed and not notarized, which it defers: the decision for a Developer ID is issue #1632 and stays the
  maintainer's. This RFC only designs what ahto does once a signature exists.
- **ADR 0018 (`ahto upgrade`).** Keeps the command and its steps. Adds what its Consequences
  section says is missing: a check of who signed the release (not only a sum), channels, and
  refusal of a downgrade. Folds `get.sh` and `src/upgrade` (see "Folding the duplicates").
- **ADR 0069 (restart by re-exec).** Used as it is: after an upgrade the service restarts with
  the same re-exec, under launchd the supervisor keeps tracking the one process.
- **RFC 0044 (signed crawl bundles).** Reuses its ed25519 primitives and the `cli/publisherKey`
  code; adds no third key scheme. Its "which key" language (a publisher key held by InOrbit)
  is the context for open decision 1 below.
- **Issue #597** (the `release` environment): signing runs only in it, on a `v*` tag.
  **Issue #1632** (Developer ID and notarization): unchanged, still the maintainer's call; this
  RFC depends on it for chunk 2 only. **Issue #1633** (one build route for macOS and Linux):
  chunk 1 below is its natural moment, and the signing step must live in that one route.

## Design

### 1. Release signature

Every release publishes, besides `SHA256SUMS`, a small signed statement, `RELEASE.txt`, and its
detached signature `RELEASE.txt.sig`. Signing the bytes of `SHA256SUMS` alone would prove only
that a file was once published: it carries no tag, channel or date, so an old validly signed
file could be replayed as the newest through a mirror, `--from` or `AHTO_DOWNLOAD_URL`, and an
`edge` file could pass for a `stable` one. The statement closes that. It is plain text, one
`key: value` line each, in this order:

```
tag: v0.3.0
channel: stable
issued-at: 2026-12-20T09:00:00Z
sums-sha256: <sha256 of the exact SHA256SUMS bytes>
binary-sha256 darwin-arm64: <sha256 of the unpacked ahto binary>
binary-sha256 linux-amd64: <...>
```

(one `binary-sha256` line per platform). `SHA256SUMS` still lists every archive and script, so one
signature covers them all. The `binary-sha256` lines let `ahto upgrade` check the unpacked
binary, not only the archive (section 2). The public key is compiled into the binary (the way
`AHTO_BUNDLE_KEY` is today), so `ahto upgrade` verifies without a key server.

**Domain separation.** The signed bytes are the prefix `ahto/release/v1` and a newline, then the
statement. RFC 0044 signs crawl-bundle manifests over their own prefix (`ahto/crawl-bundle/v1`);
`ahto/p2p-invite/v1` (RFC 0034) is another. A release verifier accepts only its prefix, and the
bundle and invite verifiers accept only theirs, so a signature made for one can never verify as
another, whichever key option of decision 1 is chosen. This matters most if `AHTO_PUBLISH_KEY`
signs releases: without the prefix, option A would not be safe.

**What `ahto upgrade` refuses** (all before anything on disk is replaced):

- a statement whose tag differs from the release asked for (`--version`, or the newest the
  channel's listing named), or whose channel differs from the requested channel: a swapped or
  mislabeled file is a failure, not a downgrade or a surprise `edge` install;
- a statement whose `issued-at` is older than the one compiled into the running binary (a
  monotonic floor, so a mirror cannot serve an older signed release as newest), or, when asked
  for the newest, older than a validity window (proposed 90 days, so a frozen mirror is
  reported as stale, not as "up to date");
- a `SHA256SUMS` whose hash is not `sums-sha256`.

**A leaked or retired key.** The binary carries the accepted public keys (the current one and,
for one release, the next, as RFC 0044 says for the bundle key) and a **revoked list** of key
ids. A statement signed by a revoked key is refused with a message that says so. A pinned key
cannot be replaced remotely: whoever holds a leaked private key can sign a statement that every
binary still trusting that key accepts, including one that lifts the floor above. So the
recovery is a new binary that reaches people by a route the leaked key does not control:
`get.sh` from the repository, Homebrew or apt, or the copy a product carries; that binary
trusts the new key and lists the old as revoked. Until then two checks stay independent of the
leaked key, and `ahto upgrade` runs both when they exist: the GitHub build provenance
attestation of the file (`gh attestation verify`, a manual step today) and, on macOS once issue
#1632 ships, the Developer ID signature of the new binary (`codesign --verify` against the
designated requirement below). The revocation runbook (who announces, how the key is replaced)
is part of PR 1 and of CREDENTIALS.md; nothing here creates or rotates a key.

Which key signs this file is **open decision 1**.

Separately, the macOS binaries get a Developer ID signature with the hardened runtime, and are
notarized (issue #1632). That is the layer Gatekeeper, System Settings (Login Items shows the
signer) and Term read. It is a different thing from the file signature: the Developer ID one
proves "Apple knows who signed this binary"; the sums signature proves "this file belongs to
this release, as listed by the people who publish ahto". Both exist, the second works for Linux
and for a binary fetched without Apple's help.

What Term needs from the first layer (Term PRD 0008 ask 1): the Team ID, an identifier and a
designated requirement. Proposed, not decided:

```
anchor apple generic
  and certificate 1[field.1.2.840.113635.100.6.2.6]
  and certificate leaf[field.1.2.840.113635.100.6.1.13]
  and certificate leaf[subject.OU] = "<TEAM_ID>"
  and identifier "hr.inorbit.ahto"
```

A bare Mach-O file has no bundle id, so the identifier is given when signing
(`codesign --options runtime --timestamp -i hr.inorbit.ahto`). The identifier is open decision 7.
The two OIDs make the requirement match Developer ID Application certificates only, not an
Apple Development certificate of the same team. A bare executable cannot be stapled; Gatekeeper
looks the ticket up online. Whether DuckDB and the query worker run under the hardened runtime
without an entitlement is **not proven** (see "What is not verified").

### 2. Upgrade and channels

`ahto upgrade` keeps its steps and gains the order the maintainer asked for:

1. Resolve the release for the channel (below), or the one given by `--version`.
2. Download `RELEASE.txt`, `RELEASE.txt.sig` and `SHA256SUMS`; **verify the signature first**
   (prefix, key, revoked list), then the statement's tag, channel and issued-at (section 1),
   then the sums hash, then the archive's sum, **all before anything on disk is replaced**.
3. Unpack to a temporary file in the target's directory and, before running anything, hash it and
   compare it with the statement's `binary-sha256` for this platform. Only then run it with
   `--version` and confirm the version it prints is the wanted one (as today).
4. Just before the rename, hash the unpacked file a second time against the same
   `binary-sha256` (a file swapped in the temporary directory after step 3 fails here). Keep the previous binary as `ahto.previous` beside it (one generation) **with
   the statement and signature it was installed under** (`ahto.previous.release` and
   `ahto.previous.release.sig`), then rename the new file over the target. A failure at any
   step leaves the running binary untouched.
   `ahto upgrade --rollback` does not trust the name `ahto.previous`, which is user-writable: it
   verifies the kept signature (and the revoked list), hashes `ahto.previous` against its
   `binary-sha256`, and only then renames it back, printing both versions. A rollback is an
   explicit downgrade, so it is exempt from the downgrade refusal but not from the signature.
   Without a kept statement (a binary from before this RFC) it refuses and says to reinstall
   with `ahto upgrade --version ... --allow-downgrade`.
5. If an `ahto service` is installed, say "restart with `ahto service restart`" (or restart it
   when `update.auto` is on and the service was started by `ahto service`); the restart is the
   re-exec of ADR 0069 and drains calls in flight. Steps 1 to 4 and this message ship in PR 1,
   before PR 5 creates the service; PR 4 (channels, `update.auto`) depends on PR 1.

**No downgrade.** A target older than the running version is refused with a message that names
both. The escape for a bad release is explicit: `ahto upgrade --version vX.Y.Z --allow-downgrade`
(spelling is open decision 3), which prints what it is doing
and still verifies the signature, tag and channel (a downgrade is the one place an older release
is wanted, so the explicit flag is the only way past the `issued-at` floor). `--force` keeps its present meaning (replace a source or
package-managed build; reinstall the same version) and does not allow a downgrade.

**Channels.** Two: `stable` (the default; the newest non-prerelease release, today's behavior)
and `edge` (the newest release including prereleases). The channel is the setting
`update.channel`, overridden by `ahto upgrade --channel`. Where `edge` builds come from (tagged
prereleases `vX.Y.Z-edge.N` or a rolling tag) and the names themselves are **open decision 2**.
The statement's `channel` must equal the requested one, so an `edge` file never installs on
`stable`. The channel a binary was installed from is recorded in its version output (next
section). The check that a package manager owns the binary reuses `PackageManaged` in
`src/upgrade/owner.go` (one detector, also used by `ahto service`); the passive update notice in
`src/base/update.go` (`Latest`) must honour the channel and the downgrade rule, so a gateway on
`stable` never advertises an `edge` build or an older tag. A
channel change is never silent and never a downgrade.

`ahto upgrade --check -o json` returns the same fields for tools (running version, newest on
the channel, whether an upgrade is allowed, reason if refused).

### 3. `ahto version -o json`: fields appended

Today the output is a JSON array of `{name, version}`; consumers (get.sh, `src/upgrade`, Term)
parse it. Changing it to an object would break them. New information is appended as more array
elements, in the same shape, after the existing ones, so an old reader that looks entries up by
`name` is unaffected:

| name | meaning |
| --- | --- |
| `channel` | `stable`, `edge` or `source` (compile-time, set by the release build) |
| `installed-by` | `script`, `homebrew`, `apt`, `container`, `source` (best effort, from compile-time data and the binary's own path through `PackageManaged`; no `brew` or `docker` call, so `version` stays fast and offline) |
| `build` | commit, and `ci` or `local` |
| `signer` | the Developer ID Team ID the binary is signed with, or `none` |
| `api-level` | one integer, raised when Term-visible behavior changes |
| `capabilities` | a comma-separated list, for example `service,upgrade-channels,path-install` |

Term reads `api-level` and `capabilities` and enables only what they allow (Term PRD 0008 ask 4).
The same values go into the base service's `GetInfo` so a running gateway can be asked the same
question over its API. The written range rule between a client and a gateway is part of chunk 3.

### 4. `ahto service`

`ahto service install|start|stop|status|uninstall` (and `restart`, `logs`, which Term asks for
and which cost one line each over `launchctl`). On macOS `install` writes a per-user
LaunchAgent, never a LaunchDaemon, so there is no admin password:

- Label: **proposed `dev.ahto.gateway`**, consistent with the existing `dev.ahto.speed` and
  with Term's PRD. A second one for a development gateway with `--name dev` (`dev.ahto.gateway.dev`). `--name` must match `^[a-z0-9-]+$`; anything else
  is refused before a path or label is built (no `/`, `..` or XML in a plist).
- File: `~/Library/LaunchAgents/dev.ahto.gateway.plist`, absolute paths only (launchd does not
  expand `~`). `ProgramArguments` is the installed `ahto serve --listen 127.0.0.1:<port>`;
  `KeepAlive` is `SuccessfulExit: false` (restart on a crash, stay stopped after a clean stop);
  `ThrottleInterval` 30; `RunAtLoad` true; `StandardOutPath` and `StandardErrorPath` in the
  state folder (`~/.local/state/ahto/`), the same place `serve --background` writes its log.
- The plist points at the user-writable `~/.local/bin/ahto`, so anything running as the same
  user can swap the binary and persist across logins. That is accepted: the same user can
  already edit the plist and the shell profiles; the service adds no privilege. The log folder
  is `0700` and the files `0600`, rotated by size (proposed 10 MB, three files). The job
  inherits launchd's minimal environment plus an explicit list written into the plist (`HOME`,
  `PATH`, the ahto variables the person set); no secret is copied in.
- A loopback gateway without sign-in is accepted until the unix-socket RFC (ask 2) lands.
- `install` bootstraps with `launchctl bootstrap gui/<uid>` (if it fails, the plist written a
  moment before is removed, so no half install is left); `start` and `stop` use `kickstart`
  and `bootout`; `status` prints the label, loaded or not, the pid, the port and whether
  `/healthz` answers. All output has `-o json`.
- It runs at login and with no Term open (R4).

**It never replaces an existing setup (R5).** Before writing anything, `install` runs these
checks and refuses with a message naming what it found and the command to manage that setup:

| Existing setup | How it is detected | Refusal says |
| --- | --- | --- |
| Something already listens on the port | a connect to the port, then `/healthz` to say whether it is ahto | what holds the port, and to pick another with `--port` or stop that one |
| Homebrew | the running binary's real path is under a Homebrew prefix (`/opt/homebrew`, `/usr/local/Cellar`, `/home/linuxbrew`), or `brew services list` shows `ahto` | use `brew services start ahto` |
| A Docker container | `docker ps -a --filter name=^ahto$` answers a running or stopped container named `ahto` (skipped silently if `docker` is absent or does not answer within one second) | the container manages itself; show its restart policy, never touch it |
| A binary elsewhere on PATH | `ahto` found on PATH that is not the one being installed from | name both paths; install continues only with `--yes` and writes the absolute path of the one chosen, so the two never alternate |
| A plist of the same label not written by `ahto service` | the plist lacks the marker key `AhtoManagedBy` | leave it alone |

Every check reads state only. A refusal exits non-zero with a stable code, so Term can show the
right sentence.

**`uninstall` removes only what `install` created:** the plist it wrote, found only when the
marker key, the label and the exact `ProgramArguments` all match what `install` would write (a
foreign plist that copies the marker is left alone), and the two log files. It never removes data (`~/.local/share/ahto`), configuration
(`~/.config/ahto`), keys, the binary or the PATH block. A broader `ahto uninstall [--purge]`
(Term PRD 0008 ask 7) is out of scope here.

Linux gets a systemd user unit by the same commands in a later PR; the detection table above
applies with `systemctl --user` and the distribution package in place of Homebrew. Homebrew
and apt are detected with `PackageManaged` (`src/upgrade/owner.go`), not a second list of paths.

### 5. Installer, PATH and completions

`get.sh` keeps being the entry point (per user, no sudo). Added:

- `--path` : on request only, writes one marked, reversible block that **prepends**
  `~/.local/bin` (so the official copy wins over a stale one later on PATH; the service table
  names any other `ahto`): for zsh to `~/.zshenv` (read by every zsh, including non-interactive
  scripts and Term's shells, which a login-only file would miss), for
  bash to `~/.bash_profile` and `~/.bashrc`, for fish a new `~/.config/fish/conf.d/ahto.fish`.
  The same logic is the command `ahto path install|uninstall` (Term PRD 0008 ask 6), so the
  script calls the binary after the binary is in place and there is one implementation. Nothing
  is written without the flag or the command; the default stays today's hint.
- `ahto completion zsh|bash|fish`, printed to stdout, plus a marked block installed by
  `ahto path install` into a completions folder it creates.
- `--from <dir>` stays the offline form and now also takes the signature file (see 6).

### 6. The offline copy another product carries

A product that ships ahto (Term) carries the release files exactly as published: the archive for
its architecture, `RELEASE.txt`, `RELEASE.txt.sig`, `SHA256SUMS` and `get.sh`. It never runs from
there; it runs `sh get.sh --from <folder> --bin-dir ~/.local/bin`.

**Where the first signature check happens (one rule).** Plain `sh` has no verified way to check
ed25519 on macOS (the system `openssl` is LibreSSL; see "What is not verified"), so `get.sh`
carries no key and does not verify the signature. It checks the archive's sum against
`SHA256SUMS` (a short sh routine, held equal to the Go one by a test) and installs. The first
signature check is made by Go code, `ahto upgrade --verify-only` on the release files. What
protects the first install is therefore:

- online: TLS to the release host and GitHub, plus the attestation a person can check by hand
  (`gh attestation verify`). Plainly: the first online install is "TLS plus GitHub only";
- offline: the carrying product's own trust. Term is Developer ID signed and notarized, and it
  can verify `RELEASE.txt.sig` with the public key it pins before it calls `get.sh`, or run
  `ahto upgrade --verify-only --from <folder>` with a copy of ahto it already trusts. `get.sh`
  accepts `--verify-with <ahto>` for that and refuses to install when the check fails.

Every step after the first install (each `ahto upgrade`) is verified by the binary, as section 2
says. A binary installed by `get.sh` without `--verify-with` has not had its signature checked,
and this RFC does not claim it. The carried copy is a snapshot; after the install `ahto upgrade`
takes over on the person's own channel (R2, R3). Which architectures it carries, and whether it
installs the carried version or asks for the newest online, are **open decisions 5 and 6**.
Install only when no `ahto` answers (R5); otherwise Term offers nothing that replaces.

### Folding the duplicates

- **Checksum verification is written in four places:** `scripts/get.sh:266` (`verify`),
  `src/upgrade/upgrade.go:391` (`sumFor`), `scripts/verify-release.sh` (with
  `scripts/verify-sums.sh`) and `scripts/release-sums.sh`. Target: `src/upgrade` is the one
  implementation of "find the line, compare the hash, check the signature and the statement".
  `get.sh` keeps one short sh routine for the sum of the first archive only (it cannot verify a
  signature, section 6), with a test that keeps it equal to the Go one, as `assets_test.go` does
  for the asset table; every later step calls the binary, and `--verify-with` lets a trusted
  `ahto` check the files before the install. `release-sums.sh` writes the sums, and the same step writes `RELEASE.txt`;
  `verify-release.sh` and `verify-sums.sh` stay the CI-side readers but call the same
  `ahto upgrade --verify-only` command in place of re-implementing the match once the signed
  release exists.
- **`get.sh` and `src/upgrade` do the same steps** (ADR 0018 admits it). Target: `get.sh` is
  the bootstrap that places a first verified binary and then delegates, so every later step
  (PATH, completions, the service) is a command of the binary, not more shell.
- **`scripts/speed-mac-install.sh` is the only plist writer.** `ahto service` absorbs its plist
  code into one Go function (a template with a label, arguments, schedule or keep-alive); the
  speed script then calls `ahto service install --name speed ...` or is replaced by it. No
  second plist writer is added.
- **Scope of the checksum folding:** `SHA256SUMS-light` (the sums of the light assets, written
  by the same step and read by `get.sh`) is in and gets the same statement. `get.ps1` and
  `winget.sh` are out of this RFC (Windows is not a Term target); they keep their sum check and
  are named in PR 7 as the next folds once the Go verifier is the one reader.
- **Key schemes:** no third. Whichever key is chosen reuses the ed25519 code of `cli/publisherKey`.

## Term PRD 0008 asks, mapped

| Term PRD 0008 ask | Covered by | Note |
| --- | --- | --- |
| 1 Developer ID, hardened runtime, notarized, entitlements proven | PR 2 (and issue #1632) | needs the maintainer's certificate; entitlements are a spike |
| 2 `serve --listen unix:<path>` | Planned, follow-up RFC | the design goal: with a Unix socket Term reads the peer's audit token and verifies the gateway process's code signature before it sends a session, where a lookup by pid on a loopback TCP port can race. This is the strongest local layer of R6 and is designed there, not here. Led by: the gateway maintainers. Not in the first PRs. The service takes `--listen` as written, so a later unix address works unchanged |
| 3 `ahto service ...` with detection and refusal | PR 5 | the table in design section 4 |
| 4 `GetInfo` and `ahto version -o json` fields, range rule | PR 3 | |
| 5 `ahto upgrade --channel`, `update.auto`, signature, downgrade refusal, `--check -o json` | PR 1 (signature, statement, downgrade, rollback, `--verify-only`, `--verify-with`) and PR 4 (channels, `--check`, auto) | PR 4 depends on PR 1 |
| 6 `ahto path install` and `ahto completion` | PR 6 | |
| 7 `ahto uninstall [--purge]` | Out of scope here | `service uninstall` is covered; a whole-product uninstall is its own PR; the layering argument does not apply (removal, not trust) |
| 8 Rate limits, anomaly signals | Planned, follow-up RFC | self-built gateways stay allowed, so safety comes from layers, and per-key rate limits and anomaly signals are one of them. Led by: the security maintainers, in a follow-up RFC |
| 9 Network policy fields | Out of scope | gateway work; the layering argument does not apply: these are policy fields of a network, not a check on whether Term trusts a gateway |
| 10 The network's root key | Planned, follow-up RFC | the goal is a network root key that is not a plain file on disk (for example in the Keychain or Secure Enclave); the same layering argument applies. Led by: the identity maintainers, in a follow-up RFC |
| 10 Quarantine a member | Planned, follow-up RFC | this is the recovery step: cut one key at once on every peer while an admin looks. Led by: the identity maintainers, in a follow-up RFC |
| 10 A signed, replicated audit record | Planned, follow-up RFC | the goal is that after an incident a changed gateway's account of what it did can be checked against copies it cannot rewrite. Led by: the security maintainers, in a follow-up RFC |
| 10 Key rotation commands | Planned, follow-up RFC | recovery isn't complete without them: a key that cannot be replaced cannot be recovered from. Led by: the identity maintainers, in a follow-up RFC |
| 10 Two-admin approval | Out of scope | an optional policy, not a layer of R6; a network can be safe without it |
| 11 Homebrew formula `service do` block agreeing with `ahto service` | PR 5 (the `scripts/formula.sh` part) | the formula owns its plist; `ahto service` refuses when Homebrew owns the service (table above) |
| 12 Schema safety on upgrade | Out of scope | its own design; the layering argument does not apply (data safety of an upgrade, not trust in a gateway) |
| 13 Git version in `ahto doctor -o json` | Out of scope | a small separate change; the layering argument does not apply (a diagnostic field, not a check) |
| 14 SBOM for binaries, reproducible build study | A study, and an SBOM step after PR 2 | not one of the seven PRs; named so it is not lost, not designed here |

### Layers of R6

R6 is met by layers, so no single check has to be perfect. The layers are grouped by phase:
prevention stops a bad gateway or binary from being trusted, detection notices one that got
through, recovery cuts it off and replaces what it held. What each covers and what delivers it:

| Phase | Layer | Covers | Delivered by |
| --- | --- | --- | --- |
| Prevention | Signed release sums and safe upgrade | a tampered or downgraded binary is not installed by `ahto upgrade` | PR 1 |
| Prevention | Developer ID signature, hardened runtime, notarization | Term can pin the Team ID and verify the binary's code signature on disk | PR 2 |
| Prevention | Version fields and capabilities | Term knows which build answers and enables only what it allows | PR 3 |
| Prevention | Service ownership checks | `ahto service` never takes over or replaces a foreign install | PR 5 |
| Prevention | Unix socket with a peer audit token (ask 2) | Term verifies the code signature of the process it talks to, not a pid that can race | follow-up RFC, gateway maintainers |
| Prevention | Protected network root key (ask 10) | the key a network trusts is not a plain file on disk | follow-up RFC, identity maintainers |
| Detection | Per-key rate limits and anomaly signals (ask 8) | an unofficial or misbehaving gateway or client is limited and noticed | follow-up RFC, security maintainers |
| Detection | Signed, replicated audit record (ask 10) | after an incident, a gateway's account of what it did can be checked against copies it cannot rewrite | follow-up RFC, security maintainers |
| Recovery | Quarantine a member (ask 10) | one key is cut at once on every peer while an admin looks | follow-up RFC, identity maintainers |
| Recovery | Key rotation commands (ask 10) | a key that was held by a bad gateway is replaced | follow-up RFC, identity maintainers |

The scope: PRs 1 to 6 cover the binary on disk. Tying the code signature to the process that
answers on a loopback port is the goal of the Unix socket follow-up; the detection and recovery
layers and the last two prevention layers are designed in their own RFCs, not here.

## The later pull requests, in order

Every PR states its hot path, a benchmark where it matters, and a failure-path test. None starts
before the maintainer accepts this RFC; PRs 1 and 2 also wait on the key decision. PR 4 and
PR 5 depend on PR 1.

1. **Signed statement and the safe upgrade** (also folds issue #1633's build route). Release
   writes and signs `RELEASE.txt` under the `ahto/release/v1` prefix; `ahto upgrade` verifies
   signature, tag, channel, issued-at, then sums, hashes the unpacked binary before the rename,
   keeps `ahto.previous` with its statement, refuses a downgrade; `--rollback` verifies;
   `--verify-only` and `--verify-with`; the revoked list and its runbook; the restart message of
   step 5. Hot path: a one-time sha256 over the archive (about 50 MB) plus one ed25519
   verification, done while the download streams; the benchmark compares the new upgrade with
   the present one and expects a difference below the noise of the download. Failure tests: bad
   signature, truncated download, tampered sums, **replay** of an older signed release,
   **channel swap** (an `edge` statement on `stable`), tag mismatch, old and new key both
   accepted for one release, a revoked key refused, **wrong prefix** (a bundle signature
   presented as a release one, and the reverse), a **swapped temporary file** (changed after the
   `--version` run, caught by the hash before the rename), downgrade without the flag, rollback
   after a failed `--version` run, rollback of a tampered `ahto.previous`.
2. **Developer ID signing and notarization** (issue #1632; the maintainer's secrets). Hot path:
   none at run time; build time only. Benchmark: a startup time check (`ahto version`,
   `ahto serve` to `/healthz`) before and after hardened runtime, to show no regression.
   Failure tests: the signature check in the smoke step fails on an unsigned binary; the gate
   skips (not fails) when secrets are absent; a missing entitlement for DuckDB or the query
   worker is caught by a query in the smoke step.
3. **Version fields and capabilities** (`ahto version -o json` appended, `GetInfo`, the range
   rule). Hot path: none (a handful of strings, no `brew` or `docker` call). Failure test: an
   old reader's golden test on the array shape; unknown `capabilities` ignored.
4. **Channels and `update.auto`** (depends on PR 1; also the channel and downgrade rules in
   `src/base/update.go`). Hot path: one extra HTTP request to list releases for `edge`; the
   benchmark counts requests and bytes against `stable`. Failure tests: wrong channel (an `edge`
   tag on `stable`), a replayed statement for the channel, a channel switch that would
   downgrade, a rate-limited release listing, the passive notice never naming an `edge` build on
   `stable`.
5. **`ahto service`** (macOS first; its restart step uses PR 1) with the plist writer folded
   from the speed script, and the Homebrew formula `service do` block. Hot path: none in the
   gateway; `status` is one `launchctl print` and one `/healthz`. Failure tests, one per row of
   the detection table: port taken, Homebrew binary, container named `ahto`, another `ahto` on
   PATH, a foreign plist; plus **`--name` injection** (`../x`, spaces, XML), **a failing
   `launchctl bootstrap` leaves no plist**, **a foreign plist carrying the marker** is not
   removed by `uninstall`; `uninstall` leaves data, config and keys (a test lists the tree
   before and after).
6. **`ahto path` and `ahto completion`, and `get.sh` delegation.** Hot path: shell startup. The
   block is two lines and the completion script is generated once and sourced from a file,
   never produced by running `ahto` at every shell start; a test times `zsh -i -c exit` with and
   without the block and expects no measurable difference. Failure tests: a profile file that
   is read-only, a marked block edited by hand, running twice, removal that leaves the rest of
   the file byte for byte, and `get.sh --verify-with` refusing on a bad signature.
7. **Cleanup of the duplicates** left after 1 to 6 (the CI-side checksum scripts call the one
   implementation; `speed-mac-install.sh` becomes a call; `get.ps1` and `winget.sh`). Hot path:
   none (CI and install time). Failure tests: the CI-side verify fails on a tampered sums file
   through the one implementation; the plist the speed job gets after the fold equals the one
   it had before, byte for byte.

## Alternatives considered

- **Term carries ahto inside its app and links it onto the PATH.** The maintainer rejected it:
  ahto would update only with Term and a symlink into `/usr/local/bin` needs an admin password.
- **A `.pkg` carrying both.** Only for managed fleets; not the default.
- **Verify only the Apple signature.** Does not cover Linux, and a binary signed by the right team
  can still be an old one; the signed sums say which release a file belongs to.
- **A launch daemon (system level).** Needs admin and runs for every user; the gateway is one
  person's.
- **SMAppService.** Needs an app bundle and attributes the item to that app; a legacy per-user
  LaunchAgent belongs to the CLI, as Homebrew's services do.

## Trade-offs

A second signature is one more thing to keep alive; in return a leaked hosting account or a
swapped release file cannot pass for a release, and an old signed one cannot pass for the newest. Refusing downgrades protects against a rollback
attack and costs a flag on the day a release is bad. Keeping the shell installer as a bootstrap
leaves a small duplicate of the verification, held equal by a test, because the first binary
cannot verify itself.

## Decided (2026-12-13)

The maintainer approved this RFC on 2026-12-13 with these answers to the open decisions below:

1. **Key:** release files are signed with the existing `AHTO_PUBLISH_KEY`, not a separate key. That
   is safe only with domain separation, so the release statement is signed under the prefix
   `ahto/release/v1`, distinct from `ahto/crawl-bundle/v1` and `ahto/p2p-invite/v1`, with the
   wrong-prefix tests in PR 1. The blast radius in the table below is accepted: a leak of this key
   could sign both crawl bundles and releases, so the leaked-key path (revoked list, a new binary by
   another route, the build attestation and later the Developer ID as independent checks) applies to
   both uses. No agent creates, replaces or rotates the key.
2. **Channels:** `stable` and `edge`, with edge as per-release prereleases `vX.Y.Z-edge.N`.
3. **Downgrade escape:** `--allow-downgrade`, no typed confirmation.
4. **Service:** off by default (the installer and Term offer it); port 8080 unless taken, then refuse and ask.
5. **Architectures Term carries:** arm64 only; Intel Macs fetch online.
6. **First install from Term:** the verified copy Term carries.
7. **Names:** codesign identifier `hr.inorbit.ahto`, LaunchAgent label `dev.ahto.gateway`. **Amended by RFC 0055 (2026-12-13):** the label is `hr.inorbit.ahto.gateway` (and `hr.inorbit.ahto.gateway.dev`); PR 5 uses it.

## Open decisions for the maintainer (as asked)

1. **Which key signs release files.** Not decided; nothing in this RFC creates a key.

   | | Sign with the existing `AHTO_PUBLISH_KEY` | A separate `AHTO_` release key (name to choose, for example `AHTO_RELEASE_KEY`) |
   | --- | --- | --- |
   | Blast radius | One key means two powers: signing crawl bundles and signing the binary people run. A leak lets an attacker do both | A leak of the bundle key cannot sign a binary; a leak of the release key cannot sign a bundle |
   | Where it lives | The `release` environment, in jobs `bundle` (and the new signing step); the bundle job also holds the R2 token | The `release` environment, in the signing step only, which holds no R2 token |
   | What a leak allows | Signed crawl results that a user's ahto trusts, and signed releases ahto upgrades to | Only signed releases |
   | Rotation | One rotation changes the compiled public half of both uses and ships in one release | Two independent rotations; the release key needs a binary that accepts old and new for one release, written in CREDENTIALS.md |
   | Cost | No new secret, no new row | One new secret and one new `AHTO_` variable for the public half; both get a row in CREDENTIALS.md |

   The credentials stay one consistent family named `AHTO_`. The Developer ID certificate and
   App Store Connect key (#1632) keep their own names and are not part of this choice.
   Recommended (the reviewer's recommendation): a separate release key, because the job that signs
   bundles also holds the storage token, so one leak there would otherwise also sign binaries. The
   single `AHTO_` family is kept by its name, and the maintainer creates and places the key.
2. **Channel names and where `edge` comes from** (`stable` and `edge` are proposed; a rolling tag
   versus per-release prereleases). Recommended: per-release prereleases `vX.Y.Z-edge.N`; each has its
   own signed statement and tag, and a rolling tag would defeat the tag check.
3. **The spelling of the downgrade escape** (`--allow-downgrade` proposed) and whether it needs a
   typed confirmation on a terminal. Recommended: `--allow-downgrade`, no typed confirmation (the
   message names both versions, and a script must be able to use it).
4. **Whether `ahto service` is on by default** after install (proposed: no; Term asks, the
   installer only offers it) and the **default port** (8080 is ahto's default; proposed: 8080 unless taken,
   then refuse and ask). Recommended as proposed.
5. **Which architectures Term carries** (arm64 only, about 51 MB, or both, about 56 MB more). Recommended: arm64 only; Intel Macs fetch online.
6. **Bundled copy versus newest online:** install the verified copy Term carries, or fetch the
   newest on the person's channel when online and use the carried copy as a fallback. Recommended: install the carried copy when offline or when none
   answers, then `ahto upgrade` on the person's channel; the first run then needs no network.
7. **The codesign identifier** (`hr.inorbit.ahto` proposed) and the label (`dev.ahto.gateway`
   proposed). Term pins the first, so it is decided before the first signed release.

## What is not verified

- Everything about Apple: that a Developer ID signature with the hardened runtime and no
  entitlement runs `ahto` including the DuckDB extension and the query worker (a JIT or
  library-validation entitlement may be needed); what `codesign -dr -` prints for a bare
  executable (the requirement above is written from Apple's documented OIDs, not from a
  signed ahto); that a notarization ticket for a bare binary is found online by Gatekeeper
  for a file fetched by `curl`; how System Settings shows the item for a per-user LaunchAgent of
  a bare binary. These need a spike on a real Mac with the certificate, after #1632.
- That `launchctl bootstrap` with a `~`-free plist behaves as Term's study states on the
  macOS versions supported; and `brew services list` output stability for detection.
- Timing of the signature check against a 50 MB download (a number expected, none measured).
- The Homebrew tap lags the release at the time of reading (formula at 0.2.3, release v0.2.4);
  the tap flow is a pull request and may be pending.

- Not verified by the supervisor's reviewer and not by this revision: the Apple-side facts above,
  whether the system `openssl` on macOS can verify a raw ed25519 signature (section 6 assumes it
  cannot, so `get.sh` carries no key), and ADR 0008's exact wording on notarization (it says
  "not notarized" and defers it; this RFC calls it a decision for #1632, not "optional").
- "What exists today" was read at fa766fde (v0.2.4); main was 5d71ab05 when this revision was
  written, and the table has not been re-read against it.

## Decision

Pending the maintainer's review. Nothing here is built.

## Status log

- 2026-12-13: opened as proposed with `iohr atlas new`; the problem is the maintainer's
  decision R1 to R6; sources are the repository at fa766fde and Term PRD 0008.
- 2026-12-13: revised after review: a signed statement with tag, channel and issued-at; one place
  for the first signature check; rollback verification; a revoked-key path; a release signature
  prefix; and the notes on service, PATH, version fields, folding scope and PR order.
- 2026-12-13: PR 1 built (branch `feat/signed-release`): `ahto release sign` and a `sign` job in
  `release.yml` (the `release` environment, the existing `AHTO_PUBLISH_KEY`, prefix
  `ahto/release/v1`, one signer in `src/internal/sign` shared with the bundles); `ahto upgrade`
  verifies prefix, key, revoked list, tag, channel, issued-at (floor = commit time of the build,
  90-day window for the newest), sums hash, archive sum and the unpacked binary twice, keeps
  `ahto.previous` with its statement, refuses a downgrade without `--allow-downgrade`, and adds
  `--rollback`, `--verify-only`, `--verify-with <ahto>`; the leaked-key runbook is in
  CREDENTIALS.md. Decided where the RFC was silent: a release without `RELEASE.txt` (v0.2.4 and
  older) is refused with a message, `--force` does not bypass the signature; a build without a
  compiled key cannot upgrade; `get.sh --verify-with` stays in PR 6. Benchmark in the PR body
  (about +60 ms on a 50 MB archive, loopback). Not proven live: a real signed release.
- 2026-12-13: PR 1 review round 2 (supervisor read of #1648). `ahto upgrade --rollback` is refused
  beside `--verify-only`, `--check`, `--version`, `--from` and `--verify-with`; a build with a key
  but no replay floor fails in `scripts/build.sh`, and a build that has none refuses a release
  unless `--allow-downgrade` is given; the one revoked list (`src/internal/sign`, ids lower-cased
  and checked as 16 hex characters) now applies to crawl bundles as well as releases, and the
  leaked-key runbook says one thing (a leaked key is never trusted, even for one release; the
  two-key overlap is for a planned change only); the old binary is kept before the last hash and
  the move, and restored if the move fails; `sign.Verify` refuses a domain without a final
  newline; the no-statement message no longer sends people to `get.sh`, which checks only the
  checksum until PR 6; a throwaway-key rehearsal of the signing runs in `workflow_dispatch`.
- 2026-12-13: PR 3 built (draft): `src/buildinfo` is the one place a binary's build data is read; `ahto version -o json` appends `channel`, `installed-by`, `build`, `signer`, `api-level` and `capabilities` after the old seven entries, and `GetInfo` fields 25 to 30 carry them (`buf breaking` passes). The range rule is in `docs/commands.md#ahto-version`. `capabilities` lists only what exists today (`upgrade`, `version-fields`); `service`, `upgrade-channels` and `path-install` are appended by their own PRs. Folded: `base.VCS`, the commit read in `base/update.go` and the cgo read in `cli/version.go` now come from `src/buildinfo`. The service label does not appear yet (PR 5 uses `hr.inorbit.ahto.gateway`, RFC 0055).
- 2026-12-13: PR 3 review round 2 (supervisor read of #1655). `GetInfo` and `ahto version` read the filesystem once per process (`sync.OnceValue`; `GetInfo` 1.17 us before PR 3 and round 1: 33 us, now 1.32 us). Capabilities are what the running binary registers (`buildinfo.Declare` from package `cli`; the light build does not link it, so it no longer says `upgrade`; `mise run build:light` guards the link). The channel is read from the version string with `upgrade.IsRelease`, so `ahto upgrade` and `channel` cannot disagree, and `scripts/build.sh` no longer stamps it. Container detection adds Podman and Kubernetes and comes after the release check; Windows looks for `ahto.exe`; a dirty build says `-dirty`.
- 2026-12-13: the `sign` job checks its own statement before upload. After `ahto release sign` it
  runs `scripts/verify-statement.sh` with the linux-amd64 binary it just built (that binary embeds
  `vars.AHTO_BUNDLE_KEY`): `ahto upgrade --verify-only --from dist --version <tag>`. A refusal fails
  the job with a message that the compiled public key and `AHTO_PUBLISH_KEY` are not one pair, so a
  mismatched pair is found before the release exists, not by the first person to run `ahto upgrade`.
  The private key file is removed before the check (it needs the public half only). `rehearse-sign`
  uses the same script for its good case and adds the wrong pair (a build trusting key A, a
  statement signed with key B, which must be refused with that message). Found while doing it:
  `scripts/actionlint.sh` hashed whatever `command -v jactionlint` found, which can be the mise
  shim; it now refuses a shim before hashing and hashes the resolved file
  (`scripts/actionlint-test.sh`). Not proven live: the `sign` job on a real tag.
- 2026-12-13: round 2 of the sign job's own check (supervisor audit). `verify-statement.sh` writes
  everything to stderr and says "not one pair" only for ahto's signature refusal ("is not from a key
  this ahto trusts", exit 1); any other failure prints ahto's message and "could not run to a
  verdict" (exit 2). `rehearse-sign` reads stderr alone, expects exit 1 and both texts.
  `AHTO_PUBLISH_KEY_FILE` is unset before the check. `TestVerifyOnlyWrongKey` (cli) proves the real
  `runUpgrade --verify-only` returns that refusal for a release signed with key A and trusted key B.
- 2026-12-16: capabilities now also follow the settings (`identity`, `p2p.phone`, `p2p.phone.agents`,
  `p2p.phone.terminals`), and the Rust SDK reads and writes the proto JSON: ADR 0082 holds the rule
  for when `api_level` rises. Built in the branch `feat/getinfo-api-level`.

### The config directory is private to the service 2026-12-21

Diagram: art-ba438fae885e18ea5a53

The deploy role makes `/etc/ahto` root:ahto 0750 and `/etc/ahto/ahto.yaml` root:ahto 0640, and the unit description is the variable `ahto_service_description` (Study 0139).

### Releases carry the third-party licence texts 2026-12-24

Diagram: art-9724075609bcc5f77820 (artifacts/diagrams/third-party-licence-texts-in-releases.json)

**Asked.** Every release brings the licence texts of the third-party parts inside it: each Go module linked into the program (name, version, licence, full text, any NOTICE), the source address of the MPL-2.0 modules at that version, a stop that names a module with no text, the vendored tree-sitter grammars, the npm packages in the web UI, DuckDB and the Go standard library. Every archive, the container images and the MSI hold `LICENSE`, `NOTICE` and this file.

**Found (2026-12-24, at b4906cae9).**
- No generator or list of licence texts existed. `NOTICE` names fonts and grammars by hand, `ui/app/public/font-licences.txt` holds the two font licences, and the release image has `sbom: true` (`.github/workflows/release.yml`), which is not the texts. Archives held the program alone (`scripts/build.sh`).
- `go list -deps` gives 179 modules for the full darwin/arm64 build, 180 for linux/amd64, 176 for windows/amd64; the light builds 36, 37 and 36. A list from `go.mod` would not fit any of them.
- `third_party/xid`, ahto's own stand-in for rs/xid ([ADR 0015](../adr/0015-clickhouse-without-the-xid-bundled-zone-database.md)), was the one linked module with no licence file.
- The pion modules keep texts in `LICENSES/`, gonum in `THIRD_PARTY_LICENSES/`.
- Two npm packages in the bundle publish no licence file: `@bufbuild/protobuf` and `react-compiler-runtime`.
- DuckDB comes as the `go.duckdb.org/libduckdb/<platform>` modules: MIT text and `provenance.json` with the DuckDB version (v2.0.1).
- musl 1.2.5 `COPYRIGHT`: <https://sources.debian.org/data/main/m/musl/1.2.5-3/COPYRIGHT> (the same bytes as the copy in zig 0.15.2). mimalloc: `LICENSE` of <https://github.com/microsoft/mimalloc> at v2.5.2. protobuf-es: <https://github.com/bufbuild/protobuf-es> at v2.17.0.

**Decided.**
- A Go program in the repository, `src/licences`, and no new tool or dependency (`golang.org/x/mod`, already direct, escapes the proxy addresses). It reads the built program's build information, lists its packages with the same platform and tags, and stops if the two module lists differ.
- MPL-2.0 is found in the text. The source address is the module proxy's zip of that version, which is what the build downloads.
- A part whose root has no licence text stops the run and is named; a NOTICE or PATENTS file alone does not count.
- The web build writes `npm-licences.json` from the modules that reach the bundle (and the CSS a source stylesheet imports), so no step reads `node_modules` at release time.
- Texts that no package or module brings are kept in `third_party/licences/` with their sources in its `README`.
- `scripts/build.sh` writes the file per built program, so each archive's file fits its program. The Dockerfile writes its own for the images built from source.

**Built.** `src/licences`; `npmLicences` in `ui/app/vite.config.ts`; `third_party/licences/`, `third_party/xid/LICENSE`; `scripts/build.sh` (three files into each archive), `scripts/deb.sh` (`/usr/share/doc/ahto`), `scripts/msi.sh` and `scripts/ahto.wxs`, `scripts/ahto.rb.in`, `deploy/docker/Dockerfile`, `NOTICE`. No hot path: release tooling only.

**Measured.** Full darwin/arm64 build: 179 modules listed, 179 `dep` lines in `go version -m`; 5 grammars, 49 npm packages, 884 KB (about 72 KB compressed with `LICENSE` and `NOTICE`). Light linux/amd64: 37 and 37, 209 KB. On the released v0.2.12 programs (same `go.mod`), with the web list of this tree: linux/amd64 180 and 180, windows/amd64 176 and 176. `go test ./src/licences` removes a module's text and sees the run stop with its name.

**Not proven.**
- No docker build, MSI build, `.deb` build, `brew install` or build on Windows was run; no release workflow ran.
- Not covered: the third-party code inside the DuckDB library (its module brings DuckDB's licence only), libstdc++ and libgcc, and the MinGW runtime of the Windows build.
- The musl and mimalloc versions of the build image were not read from the image.
- Whether these contents meet each licence's terms is not judged here; this records what the file holds.

## 29 December 2026: an upgrade answers the sum of the program

Diagram: art-a15927acbf7ff1bd43c6 (artifacts/diagrams/upgrade-says-the-sum.json)

**Asked.** A setup that runs `ahto upgrade` and then starts the program wants to be sure that it starts exactly the
file the upgrade checked. The JSON answer had the version only, and a version is what the program says of itself.

**Decided.** `ahto upgrade -o json` and `--rollback -o json` answer `binary_sha256`: the sum of the program from the
signed statement, against which the file was checked before it was put in place. It is not computed from the file
after the move, as a file changed in between would then be reported as right. An answer that put nothing in place has no such field.

**Built.** `Installed` in `src/upgrade/upgrade.go`, `upgradeResult` in `cli/upgrade.go`, `docs/getting-started.md`.
No hot path: a command a person or a setup runs. `cli/upgrade_test.go` compares the answer with the file in place
after an install and after a rollback.

**Not proven.** No upgrade from a published release: the field is there from the first release that holds this change.
