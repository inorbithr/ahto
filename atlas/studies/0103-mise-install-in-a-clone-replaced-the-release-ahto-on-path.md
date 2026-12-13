---
kind: study
number: 103
title: mise install in a clone replaced the release ahto on PATH
status: built
date: 2026-12-13
public: true
summary: "The mise postinstall hook installed each clone's dist/ahto over ~/.local/bin/ahto, so a dirty source build sat over a released one; the hook now only builds, installing is explicit and never replaces a release or package-managed ahto without --force, and doctor and version warn."
---

# What was asked

Issue 1642: `mise install` in any ahto clone silently replaced the release `ahto` on PATH.

# What broke, and why

`mise.toml` ran `scripts/install.sh` as the postinstall hook (`postinstall = "[ -n \"${CI:-}\" ] || scripts/install.sh"`). The script built that clone's `dist/ahto` and ran `scripts/get.sh --binary`, which moves it over `~/.local/bin/ahto` with no question. ADR 0008 chose this so a fresh clone needed only `mise install`; it did not foresee many clones and worktrees on one machine.

# Evidence

On a maintainer's Mac on 2026-12-13 the `ahto` on PATH was a dirty `v0.2.2` source build while `v0.2.4` was released. `ahto update` refused ("a build from source"), so it stayed stale until `ahto update --force`. A Homebrew `v0.2.0` sat behind it on PATH, shadowed and stale. Nothing said which binary ran.

# What changed

- The hook builds `dist/ahto` and stops. Installing is explicit: `mise run install:global`, `scripts/install.sh --global`, or `AHTO_INSTALL=1`. `AHTO_BIN_DIR` only picks the directory: it is also `scripts/get.sh`'s variable, so one exported in a profile must not switch installing on.
- When asked, `install.sh` calls the new hidden `ahto install-check <path>`, which refuses a release (`upgrade.IsRelease`) and a package-managed copy (`upgrade.PackageManaged`), the two tests `ahto upgrade` already uses (`upgrade.NotOurs`). `--force` or `AHTO_INSTALL_FORCE=1` overrides by name. A missing file or an earlier dev build is replaced.
- `ahto doctor` has an "ahto on PATH" check: a warning for a source build, and one naming every ahto on PATH with its version when there are several (path lookups and `--version` only; no brew or docker).
- `ahto version` prints one warning line on stderr for a source build, only on a terminal and not with `-o json`.
- ADR 0008 item 5 is amended; the comments in `mise.toml` and the README-level docs say `mise install` builds only.

# Review round 2

An independent read found three faults in the first version, fixed in the same PR: `upgrade.IsRelease` did not know RFC 0054's edge release (`vX.Y.Z-edge.N`), so an edge release read as a build from source; an unreadable version ("unknown") was treated as replaceable, so the gate failed open (it now refuses, naming the path); and `AHTO_BIN_DIR` alone switched installing on (it is `scripts/get.sh`'s variable too; now it only picks the directory). Also: `ahto version` tests stderr, not stdout; `BinaryVersion` has a wait delay, a 4 KB read cap and strips control characters; a refusal exits 1; a directory target is refused; `upgrade.resolve` is `datadir.Real`.

# What is not proven

- No machine was repaired by script. The run on a real Mac with Homebrew and a release on PATH is not done; the tests use fixture binaries and a fake PATH.
- `mise install` itself was not run end to end (it would have installed tools); the hook line is covered by reading `mise.toml` and by the script test.
- Windows PATH lookup (`ahto.exe`) is untested.
