---
kind: rfc
number: 54
title: How ahto installs, updates, runs as a service and is signed on macOS
status: proposed
date: 2026-12-13
public: true
summary: "ahto gets one install, one signed release, one update path and one per-user background service on macOS, so a terminal app such as Ahto Term can bring ahto in without owning it: a release signature the binary checks before it replaces itself, `ahto upgrade` with stable and edge channels and no silent downgrade, `ahto version -o json` with fields appended, `ahto service install|start|stop|status|uninstall` as a LaunchAgent that never replaces an existing Docker, Homebrew or manual install, an installer that can write the PATH and completions on request, and an offline copy another product can carry and verify. Four checksum routines and two installers fold into one each. Which key signs releases, the channel names and the default port are open for the maintainer. Docs only; no code in this PR."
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

The Team ID `L4THFYF78N` appears in ahto-mobile's release scripts (lib.sh:81); no Developer ID
Application identity exists on the maintainer's Mac today (2026-12-13), so notarization cannot be
run from there.

## Documents this RFC amends

It extends these; none is contradicted.

- **ADR 0008 (one binary).** Keeps one binary and the install layout. Amends its statement that
  macOS notarization is optional: the decision for a Developer ID is issue #1632 and stays the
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

Every release publishes, besides `SHA256SUMS`, a detached signature `SHA256SUMS.sig` made over
the exact bytes of `SHA256SUMS`. Signing the one sums file covers every archive and script it
lists and costs one signature per release. The public key is compiled into the binary (the way
`AHTO_BUNDLE_KEY` is today), so `ahto upgrade` can verify without a network call to a key server.
Rotation ships as a binary that accepts the old and the new key for one release, as RFC 0044
already says for the bundle key.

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
  and certificate leaf[subject.OU] = "L4THFYF78N"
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
2. Download `SHA256SUMS` and `SHA256SUMS.sig`; **verify the signature first**, then the
   archive's sum, **both before anything on disk is replaced**.
3. Unpack to a temporary file in the target's directory; run it with `--version`; confirm the
   version it prints is the wanted one (as today).
4. Keep the previous binary as `ahto.previous` beside it (one generation), then rename the new
   file over the target. `ahto upgrade --rollback` renames it back. A failure at any step leaves
   the running binary untouched.
5. If an `ahto service` is installed, say "restart with `ahto service restart`" (or restart it
   when `update.auto` is on and the service was started by `ahto service`); the restart is the
   re-exec of ADR 0069 and drains calls in flight.

**No downgrade.** A target older than the running version is refused with a message that names
both. The escape for a bad release is explicit: `ahto upgrade --version vX.Y.Z --allow-downgrade`
(spelling is open decision 3), which prints what it is doing
and still verifies the signature. `--force` keeps its present meaning (replace a source or
package-managed build; reinstall the same version) and does not allow a downgrade.

**Channels.** Two: `stable` (the default; the newest non-prerelease release, today's behavior)
and `edge` (the newest release including prereleases). The channel is the setting
`update.channel`, overridden by `ahto upgrade --channel`. Where `edge` builds come from (tagged
prereleases `vX.Y.Z-edge.N` or a rolling tag) and the names themselves are **open decision 2**.
The channel a binary was installed from is recorded in its version output (next section). A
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
| `channel` | `stable`, `edge` or `source` |
| `installed-by` | `script`, `homebrew`, `apt`, `container`, `source` (best effort) |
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
  with Term's PRD. A second one for a development gateway with `--name dev` (`dev.ahto.gateway.dev`).
- File: `~/Library/LaunchAgents/dev.ahto.gateway.plist`, absolute paths only (launchd does not
  expand `~`). `ProgramArguments` is the installed `ahto serve --listen 127.0.0.1:<port>`;
  `KeepAlive` is `SuccessfulExit: false` (restart on a crash, stay stopped after a clean stop);
  `ThrottleInterval` 30; `RunAtLoad` true; `StandardOutPath` and `StandardErrorPath` in the
  state folder (`~/.local/state/ahto/`), the same place `serve --background` writes its log.
- `install` bootstraps with `launchctl bootstrap gui/<uid>`; `start` and `stop` use `kickstart`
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

**`uninstall` removes only what `install` created:** the plist it wrote (found by the marker
key) and the two log files. It never removes data (`~/.local/share/ahto`), configuration
(`~/.config/ahto`), keys, the binary or the PATH block. A broader `ahto uninstall [--purge]`
(Term PRD 0008 ask 7) is out of scope here.

Linux gets a systemd user unit by the same commands in a later PR; the detection table above
applies with `systemctl --user` and the distribution package in place of Homebrew.

### 5. Installer, PATH and completions

`get.sh` keeps being the entry point (per user, no sudo). Added:

- `--path` : on request only, writes one marked, reversible block: for zsh to `~/.zshenv`, for
  bash to `~/.bash_profile` and `~/.bashrc`, for fish a new `~/.config/fish/conf.d/ahto.fish`.
  The same logic is the command `ahto path install|uninstall` (Term PRD 0008 ask 6), so the
  script calls the binary after the binary is in place and there is one implementation. Nothing
  is written without the flag or the command; the default stays today's hint.
- `ahto completion zsh|bash|fish`, printed to stdout, plus a marked block installed by
  `ahto path install` into a completions folder it creates.
- `--from <dir>` stays the offline form and now also takes the signature file (see 6).

### 6. The offline copy another product carries

A product that ships ahto (Term) carries the release files exactly as published: the archive for
its architecture, `SHA256SUMS`, `SHA256SUMS.sig` and `get.sh`. It never runs from there; it runs
`sh get.sh --from <folder> --bin-dir ~/.local/bin`, which verifies the signature and the sum
before it installs, the same checks as `ahto upgrade`. The carried copy is a snapshot; after the
install `ahto upgrade` takes over on the person's own channel (R2, R3). Which architectures it
carries, and whether it installs the carried version or asks for the newest online, are **open
decisions 5 and 6**. Install only when no `ahto` answers (R5); otherwise Term offers nothing
that replaces.

### Folding the duplicates

- **Checksum verification is written in four places:** `scripts/get.sh:266` (`verify`),
  `src/upgrade/upgrade.go:391` (`sumFor`), `scripts/verify-release.sh` (with
  `scripts/verify-sums.sh`) and `scripts/release-sums.sh`. Target: `src/upgrade` is the one
  implementation of "find the line, compare the hash, check the signature". `get.sh` calls
  `ahto upgrade --from` once a verified binary exists (it must verify the first binary itself:
  a short, tested sh routine stays, with a test that keeps it equal to the Go one, as
  `assets_test.go` does for the asset table). `release-sums.sh` writes the file;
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
- **Key schemes:** no third. Whichever key is chosen reuses the ed25519 code of `cli/publisherKey`.

## Term PRD 0008 asks, mapped

| Term PRD 0008 ask | Covered by | Note |
| --- | --- | --- |
| 1 Developer ID, hardened runtime, notarized, entitlements proven | PR 2 (and issue #1632) | needs the maintainer's certificate; entitlements are a spike |
| 2 `serve --listen unix:<path>` | Planned, follow-up RFC | with a Unix socket Term reads the peer's audit token and verifies the gateway process's code signature soundly before it sends a session; on a loopback TCP port it can only look the process up by pid, which races. This is the strongest local layer of R6; without it the main check of R6 stays on the weak path. Led by: the gateway maintainers. Not in the first PRs. The service takes `--listen` as written, so a later unix address works unchanged |
| 3 `ahto service ...` with detection and refusal | PR 5 | the table in design section 4 |
| 4 `GetInfo` and `ahto version -o json` fields, range rule | PR 3 | |
| 5 `ahto upgrade --channel`, `update.auto`, signature, downgrade refusal, `--check -o json` | PR 1 (signature, downgrade) and PR 4 (channels, `--check`, auto) | |
| 6 `ahto path install` and `ahto completion` | PR 6 | |
| 7 `ahto uninstall [--purge]` | Out of scope here | `service uninstall` is covered; a whole-product uninstall is its own PR; the layering argument does not apply (removal, not trust) |
| 8 Rate limits, anomaly signals | Planned, follow-up RFC | self-built gateways stay allowed, so safety comes from layers, and per-key rate limits and anomaly signals are one of them. Led by: the security maintainers, in a follow-up RFC |
| 9 Network policy fields | Out of scope | gateway work; the layering argument does not apply: these are policy fields of a network, not a check on whether Term trusts a gateway |
| 10 The network's root key | Planned, follow-up RFC | the root key is a plain file on disk today; the same layering argument applies, so protect it, for example with the Keychain or Secure Enclave. Led by: the identity maintainers, in a follow-up RFC |
| 10 Quarantine a member | Planned, follow-up RFC | this is the recovery step: cut one key at once on every peer while an admin looks. Led by: the identity maintainers, in a follow-up RFC |
| 10 A signed, replicated audit record | Planned, follow-up RFC | today each gateway can rewrite its own journal, so after an incident a changed gateway's account of what it did can't be trusted. Led by: the security maintainers, in a follow-up RFC |
| 10 Key rotation commands | Planned, follow-up RFC | recovery isn't complete without them: a key that cannot be replaced cannot be recovered from. Led by: the identity maintainers, in a follow-up RFC |
| 10 Two-admin approval | Out of scope | an optional policy, not a layer of R6; a network can be safe without it |
| 11 Homebrew formula `service do` block agreeing with `ahto service` | PR 5 | the formula owns its plist; `ahto service` refuses when Homebrew owns the service (table above) |
| 12 Schema safety on upgrade | Out of scope | its own design; the layering argument does not apply (data safety of an upgrade, not trust in a gateway) |
| 13 Git version in `ahto doctor -o json` | Out of scope | a small separate change; the layering argument does not apply (a diagnostic field, not a check) |
| 14 SBOM for binaries, reproducible build study | PR 2 follow-up (SBOM) and a study | not designed here |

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

The gap: PRs 1 to 6 cover the binary on disk. Until the Unix socket follow-up, nothing ties the
code signature to the process that answers on a loopback port, so Term's check of a running
gateway stays on the weak path (a lookup by pid). The detection and recovery layers, and the
last two prevention layers, are not designed here.

## The later pull requests, in order

Every PR states its hot path, a benchmark where it matters, and a failure-path test. None starts
before the maintainer accepts this RFC; PRs 1 and 2 also wait on the key decision.

1. **Signed sums and the safe upgrade** (also folds issue #1633's build route). Release signs
   `SHA256SUMS`; `ahto upgrade` verifies signature then sum before replacing, keeps
   `ahto.previous`, refuses a downgrade, `--rollback`. Hot path: a one-time sha256 over the
   archive (about 50 MB) plus one ed25519 verification, done while the download streams; the
   benchmark compares the new upgrade with the present one and expects a difference below the
   noise of the download. Failure tests: bad signature, truncated download, tampered sums,
   downgrade without the flag, rollback after a failed `--version` run.
2. **Developer ID signing and notarization** (issue #1632; the maintainer's secrets). Hot path:
   none at run time; build time only. Benchmark: not needed; a startup time check
   (`ahto version`, `ahto serve` to `/healthz`) before and after hardened runtime to show no
   regression. Failure tests: the signature check in the smoke step fails on an unsigned binary;
   the gate skips (not fails) when secrets are absent.
3. **Version fields and capabilities** (`ahto version -o json` appended, `GetInfo`, the range
   rule). Hot path: none (a handful of strings). Failure test: an old reader's golden test on
   the array shape; unknown `capabilities` ignored.
4. **Channels and `update.auto`.** Hot path: one extra HTTP request to list releases for
   `edge`; the benchmark counts requests and bytes against `stable`. Failure tests: wrong
   channel (an `edge` tag on `stable`), a channel switch that would downgrade, a rate-limited
   release listing.
5. **`ahto service`** (macOS first) with the plist writer folded from the speed script.
   Hot path: none in the gateway; `status` is one `launchctl print` and one `/healthz`. Failure
   tests, one per row of the detection table: port taken, Homebrew binary, container named
   `ahto`, another `ahto` on PATH, a foreign plist; `uninstall` leaves data, config and keys
   (a test lists the tree before and after).
6. **`ahto path` and `ahto completion`, and `get.sh` delegation.** Failure tests: a
   profile file that is read-only, a marked block edited by hand, running twice, removal that
   leaves the rest of the file byte for byte.
7. **Cleanup of the duplicates** left after 1 to 6 (the CI-side checksum scripts call the one
   implementation; `speed-mac-install.sh` becomes a call).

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
swapped release file cannot pass for a release. Refusing downgrades protects against a rollback
attack and costs a flag on the day a release is bad. Keeping the shell installer as a bootstrap
leaves a small duplicate of the verification, held equal by a test, because the first binary
cannot verify itself.

## Open decisions for the maintainer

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
2. **Channel names and where `edge` comes from** (`stable` and `edge` are proposed; a rolling tag
   versus per-release prereleases).
3. **The spelling of the downgrade escape** (`--allow-downgrade` proposed) and whether it needs a
   typed confirmation on a terminal.
4. **Whether `ahto service` is on by default** after install (proposed: no; Term asks, the
   installer only offers it) and the **default port** (8080 is ahto's default; the maintainer's
   container uses another; proposed: 8080 unless taken, then refuse and ask).
5. **Which architectures Term carries** (arm64 only, about 51 MB, or both, about 56 MB more).
6. **Bundled copy versus newest online:** install the verified copy Term carries, or fetch the
   newest on the person's channel when online and use the carried copy as a fallback.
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

## Decision

Pending the maintainer's review. Nothing here is built.

## Status log

- 2026-12-13: opened as proposed with `iohr atlas new`; the problem is the maintainer's
  decision R1 to R6; sources are the repository at fa766fde and Term PRD 0008.
