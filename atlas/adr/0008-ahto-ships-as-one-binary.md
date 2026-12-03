---
kind: adr
number: 8
title: ahto ships as one binary, and mise install builds and installs it
status: accepted
date: 2026-11-26
public: false
summary: "ahto is one cgo binary again: the ahto-engine split of study 0008 is folded back into entrypoint/main.go, which still answers a cached `files` listing before DuckDB opens. CI keeps a standard-library `ahto check` in entrypoint/check, and the mise postinstall hook builds dist/ahto and installs it as ~/.local/bin/ahto, so `mise install` is all a fresh clone needs."
---

## Asked

Owner, 2026-11-26, on the README quick start (`mise install && mise run build`, which wrote
`dist/ahto` and `dist/ahto-engine`): merge the engine into one binary if possible, and make
`mise install` all that is needed.

Owner, 2026-11-26, the same day: `mise install` should also install ahto on the system, so
`ahto` runs from any directory.

## Found

- Study 0008 (2026-11-25) split ahto into a front (`entrypoint/main.go`, standard library,
  `CGO_ENABLED=0`) and `ahto-engine` (`entrypoint/engine/main.go`, DuckDB and every command).
  The front answered a cached `files` listing in about 11 ms and `exec`'d the engine for
  everything else. Two files had to ship side by side, and every doc, script and deploy
  step carried both.
- The front had a second job since RFC 0015: CI built it in about 4 s with no module
  download to run `ahto check` and plan which caches a run needs.
- mise 2026.9.12 runs a `[hooks] postinstall` command after every `mise install`, also when
  every tool is already installed, with no experimental setting (tried in a scratch
  directory, 2026-11-26).
- On the owner's Mac `~/.local/bin` is on `PATH` and owned by the user; `/usr/local/bin` is
  owned by root, and a hook cannot ask for a sudo password. No `ahto` was on `PATH`.
- The only script named install, `scripts/speed-mac-install.sh`, installs a launchd job, not
  the binary, so there was nothing to extend.
- Measured on an M-series Mac, 2026-11-26, one binary of 143 MB: `ahto --version` 40 ms,
  a cached `ahto files --repo github.com/golang/example` 40 ms, `ahto query sql "select 1"`
  60 ms, `scripts/build.sh` 6 s with a warm Go cache.

## Decided

1. **One binary.** `entrypoint/main.go` is `ahto`: it tries the listing cache first (the
   same `parse`, `answer` and `cached` as the front, so DuckDB and the lake's views are not
   opened for a hit) and then calls `cli.Run` in process. `entrypoint/engine`,
   `exec_unix.go` and `exec_other.go` are gone. `scripts/build.sh` writes `dist/ahto`, or
   `dist/ahto-<os>-<arch>` per release target.
2. **`ahto check` for CI is its own small command**, `entrypoint/check`: package check and
   the standard library, built in seconds with `CGO_ENABLED=0`. CI runs it as
   `.cache/bin/ahto-check mtime|plan|run`. `ahto check` in the main binary is the same code
   (`cli/check.go`).
3. **`mise install` builds ahto.** `mise.toml` has `[hooks] postinstall` that runs
   `scripts/build.sh` unless `CI` is set. GitHub Actions sets `CI`; the CI image sets it
   on its `mise install`, which runs before the source is copied in.
   From the same day, the hook runs `scripts/install.sh` instead (see point 5).
4. **Deploy builds through `scripts/build.sh`** with `AHTO_VERSION` (the server copy has no
   `.git`), installs `dist/ahto` and removes the old `ahto-engine`. This removes the
   duplicate `go build` lines RFC 0015 listed.
5. **`mise install` installs ahto for the user.** `scripts/install.sh` runs
   `scripts/build.sh`, then copies `dist/ahto` to `$AHTO_BIN_DIR/ahto`, default
   `~/.local/bin/ahto` (the XDG user binary directory, no root needed). The copy is written
   under a temporary name and renamed over the old file, so a running ahto keeps its
   binary. It never uses sudo: a directory it cannot write is an error that names
   `AHTO_BIN_DIR`, and a directory not on `PATH` gets a note. `mise run install:global`
   runs the same script after a change; `mise run build` still only writes `dist/ahto`.
   The server keeps its own system-wide install step in `scripts/deploy.sh`.

## Cost

- A cached `files` listing takes about 40 ms instead of about 11 ms: the binary now loads
  DuckDB's code and runs every package's init before the cache answers. It still skips
  opening the lake, which is the larger part of a full listing.
- A C compiler is still needed (cgo for DuckDB and the tree-sitter grammars).
  `mise install` cannot install Xcode's command line tools or gcc.

## Proof (2026-11-26)

- `go vet ./entrypoint/... ./cli/...` and `go test ./entrypoint/...` with
  `-tags=duckdb_arrow` pass; `CGO_ENABLED=0 go build ./entrypoint/check` builds, and its
  `plan` lists 16 checks.
- `scripts/build.sh` wrote only `dist/ahto`; `dist/ahto --version` and a cached
  `dist/ahto files` ran.
- `scripts/dev-all.sh`, which still built `./entrypoint/engine`, failed for the owner after
  the folder was removed; it builds `./entrypoint` now.
- Install, 2026-11-26: `mise install` built and wrote `~/.local/bin/ahto`, and
  `ahto --version` ran from `PATH`. `AHTO_BIN_DIR=<scratch dir> mise run install:global`
  installed there and printed the PATH note. A read-only directory failed with the
  AHTO_BIN_DIR message. `CI=true mise install` installed nothing.

## Follow-up: "mise install does not quit" (2026-11-29)

- **Asked.** The owner reported that `mise install` in the checkout does not quit.
- **Found.**
  - On a copy of `main`, `mise install` exited 0 every time. With an empty Go build cache it
    took 57 s; with a warm cache, about 10 s. It behaved the same with and without a terminal.
  - Most of that time is the postinstall hook's `go build`, which printed nothing until it was
    done. On a loaded machine that silence looks like a hang.
  - The owner's checkout was 19 commits behind `main`, and `scripts/get.sh` was deleted in its
    working tree. Without get.sh, the hook builds `dist/ahto`, then fails with exit code 127.
    mise shows that as a warning and exits; it does not hang.
- **Decided.** `scripts/build.sh` prints a "building" line before `go build`, and the line
  says that a build with an empty cache takes a minute or more. Nothing else changes: the Go
  build cache already makes a second `mise install` quick.

## Follow-up: `ahto upgrade` and package managers (2026-12-03, issue #596)

- **Asked.** After `brew install` or `apt install` (#584, #586, PR #594), `ahto upgrade` would
  replace a file the package manager owns.
- **Found.** `cli/upgrade.go` resolved the running binary's path and installed over it, with
  one guard, a build from source, overridden by `--force`. Nothing looked at who owns the path.
- **Decided.** The same guard grows a second case, with the same override. `--force` already
  means "replace what the command would leave alone", so no new flag. The check is
  `upgrade.PackageManaged(exe, dpkgInfo)` in `src/upgrade/owner.go`: a `Cellar` directory in
  the resolved path means Homebrew (`brew upgrade ahto`); a line equal to the path in
  `/var/lib/dpkg/info/ahto.list` means apt (`sudo apt upgrade ahto`). The path is the one
  after symlinks, so Homebrew's `bin/ahto` link resolves into the Cellar. `--check` does not
  refuse; its note names the command. The dpkg directory is a parameter, so tests use a scratch
  directory.
- **Built.** The helper, a refusal in `runUpgrade` before any download, table tests for the
  path cases and for the three outcomes (refuse, check note, no manager), and the line in
  `docs/commands.md`.
- **Not proven.** A real brew or apt install (the packages are not released yet).

### Follow-up: tighter owner match (#606, 2026-12-03)

- **Asked.** Review of #601 found two gaps in `PackageManaged`.
- **Found.** Any path part named `Cellar` counted as Homebrew, so a script install below a
  user directory called `Cellar` was refused. On a usrmerge system a package listing
  `/bin/ahto` did not equal the resolved `/usr/bin/ahto`.
- **Decided.** Homebrew needs `Cellar/ahto/<version>/<file>`. The dpkg lines and the binary
  path are both compared after `filepath.EvalSymlinks` (a missing path stays as cleaned), in
  the one existing function, with no second matcher.
- **Built.** Table cases for a user `Cellar`, other formulae and a missing version part, and a
  temp-dir symlink test for the usrmerge layout. The test is renamed `TestUpgradePackageManaged`
  so `-run Upgrade` covers it.
- **Not proven.** A real brew or apt install.
