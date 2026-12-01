---
kind: study
number: 35
title: Shipping ahto through Homebrew and APT
status: done
date: 2026-12-01
public: false
summary: "What it takes to ship one ahto binary per target through Homebrew and APT the way the InOrbit SDK ships iohr (SDK ADR 0010), Windows left out. ahto already builds the four targets natively and attests them; the missing pieces are archives, SBOMs, a release gate, a Homebrew formula on the shared tap, .deb packages, an APT repo that can hold two products, and an ahto upgrade that defers to brew and apt. About two to four days of work, no new accounts unless macOS binaries are to be notarized. Six decisions are open for the owner."
---

## The question

Asked (owner, 2026-12-01): what would it take to start shipping one ahto binary to users,
most likely through APT and Homebrew, like the SDK ships its `iohr` CLI. Windows is out of
scope for now. Research only; building it comes later.

## How the SDK ships iohr

Read on 2026-12-01 from the SDK's `origin/main` (ff1ad48c), without changing it.

- The decision is SDK `docs/adr/0010-releasing-the-command-line.md:14-53`: its own
  workflows, not a release tool. release-please makes the tag (`iohr/vX.Y.Z`) and the release.
- Each target builds on its own runner (`.github/workflows/cli-build.yml:45-51`): Linux amd64
  and arm64 on `ubuntu-24.04(-arm)`, statically linked against musl in a pinned
  `rust:alpine` image (`cli/release/dist.sh:27,37-45`); macOS on `macos-15` and
  `macos-15-intel`. A pull request that changes the build runs the whole matrix.
- Assets (`dist.sh`): a `.tar.gz` per target with the binary, licence and completions, and a
  `.deb` from cargo-deb (`dist.sh:94`).
- The publish job (`release.yml:523-598`) runs in the environment `release-cli`, which needs a
  reviewer and runs from main only. It writes a CycloneDX SBOM per target
  (`mise.toml:507-519`) and `SHA256SUMS` (`mise.toml:522-526`), and attests the provenance and
  the SBOM of every file.
- macOS binaries are not signed or notarized until there is an Apple Developer ID; Homebrew
  and the install script do not quarantine them (ADR 0010:61-63).
- Homebrew (`release.yml:631-672`): `cli/release/formula.sh:13-61` writes a formula of
  prebuilt archives, `on_macos`/`on_linux` times arm/intel, each pinned by its `SHA256SUMS`
  line, no bottles. `cli/release/tap.sh` opens a pull request on the public
  `inorbithr/homebrew-tap` (`Formula/iohr.rb`) with a token minted from the
  `inorbithr-release` GitHub App and scoped to the tap. Users run `brew trust inorbithr/tap`
  once (`docs/releasing.md:97-99`).
- APT (`release.yml:715-756`): `cli/release/apt.sh` rebuilds the whole repository with
  reprepro on every release (suite `stable`, component `main`, amd64 and arm64,
  `apt.sh:38-57`), signs with a signing subkey only (the primary key stays offline,
  `apt.sh:35`; public key `cli/install/iohr.gpg`), and uploads to the Cloudflare R2 bucket
  served at `https://packages.inorbit.hr/apt`, pool first and `InRelease` last
  (`apt.sh:80-85`). Its `InRelease` answered 200 on 2026-12-01. Secrets: the APT signing key,
  its id and passphrase, and the R2 keys and endpoint (`docs/releasing.md:116`).
- `iohr upgrade` knows how it was installed (`cli/crates/iohr/src/commands/upgrade.rs:53-126,196-201`):
  a Cellar path or `HOMEBREW_PREFIX` runs `brew upgrade inorbithr/tap/iohr`; `/usr/bin/iohr`
  prints the apt command.

## What ahto has today

- **cgo is required.** `scripts/build.sh:33` builds with `CGO_ENABLED=1 -tags duckdb_arrow`
  (ADR 0003). `CGO_ENABLED=0 go build ./entrypoint` fails: DuckDB's per-platform libraries and
  tree-sitter need cgo. Only `entrypoint/check` and `entrypoint/guest` build without cgo. A
  cgo-free ahto would lose the lake and parsing, so it is not an option.
- **DuckDB links statically, glibc does not.** duckdb-go v2.20001.0 links prebuilt static
  libraries per platform (`go.mod:180-183`). On Linux the binary still links `libstdc++`,
  `libm` and `libdl` against glibc; there is no musl variant, so iohr's fully static Linux
  build does not carry over. Linux builds on Ubuntu 22.04 (`release.yml:11`), so a release
  needs glibc 2.35 or newer.
- **The UI is embedded** (`src/webui/webui.go:15`, `//go:embed all:dist`). The release builds
  it once and every target checks that its binary carries the entry chunk
  (`release.yml:27-52,95-100`).
- **Releases.** `release.yml` runs on a hand-pushed `v*` tag, with no environment or reviewer.
  It builds natively on `ubuntu-22.04`, `ubuntu-22.04-arm`, `macos-15` and `macos-15-intel`
  (`release.yml:65-68`), writes `SHA256SUMS` and attests provenance for the binaries
  (`release.yml:124-131`). v0.1.0 to v0.1.3 exist; v0.1.3 carries raw binaries
  `ahto-{darwin,linux}-{amd64,arm64}` of 153 to 178 MB, `get.sh` and `SHA256SUMS`. No
  archives, no SBOM, no signing. The binary is 156 MB raw, 49 MB gzipped, 33 MB with xz.
- **`ahto upgrade`** (`cli/upgrade.go:32-125`, `src/upgrade/upgrade.go`) takes the asset
  `ahto-<os>-<arch>` of the latest release, checks `SHA256SUMS` and runs
  `gh attestation verify` against the release workflow, then overwrites its own executable.
  It does not pin the source ref, and it would overwrite a brew or apt install.
- No user-facing launchd or systemd unit; data lives in `$XDG_DATA_HOME/ahto` on both systems.

## What it would take

Keep the native runners. Cross-compiling DuckDB's C++ with zig or osxcross risks libstdc++
mismatches and saves nothing, since the four runners already exist.

| Piece | Reuse from the SDK | New work in ahto | Secrets or accounts | Size |
|---|---|---|---|---|
| `.tar.gz` per target (binary, LICENSE, NOTICE) | `dist.sh:86-91` | Add beside the raw binaries, which v0.1.x `ahto upgrade` and `get.sh` still fetch | none | S |
| SBOM per target, attest every file | `mise.toml:507-519` | `cyclonedx-gomod app` per target plus the UI's npm SBOM. DuckDB's bundled C++ is not in a Go SBOM | none | S to M |
| Build matrix on pull requests that touch the build | `cli-build.yml` | Split `release.yml`'s build job into a reusable workflow | none | S |
| Release gate | the `release-cli` environment | An environment with a reviewer for the publishing jobs; release-please optional | none | S |
| Homebrew formula, prebuilt, no bottles | `formula.sh`, `tap.sh`, `inorbithr/homebrew-tap` | `Formula/ahto.rb`; a formula, not a cask, since ahto is a CLI | install the `inorbithr-release` App for ahto, give ahto its app id and key | M |
| `.deb` for amd64 and arm64 | cargo-deb's metadata shape | nfpm or `dpkg-deb`, `Depends: libc6 (>= 2.35), libstdc++6` | none | S to M |
| APT repository | `apt.sh`, `apt-sign.sh`, the R2 bucket | `apt.sh` rebuilds the index from one product's `.deb` files, so an ahto release would drop iohr and the other way round. It needs a builder that pulls the latest packages of both products, or a separate suite, component or path | the APT signing and R2 secrets in ahto, or a dispatch into the SDK's job | M |
| macOS notarization (optional) | none, the SDK ships unsigned | rcodesign or notarytool; a bare binary cannot be stapled | Apple Developer ID (99 USD a year), certificate, App Store Connect key | M |
| `ahto upgrade` and the update check defer to the package manager | `upgrade.rs:53-126,196-201` | Detect a Cellar path or `HOMEBREW_PREFIX`, and `/usr/bin/ahto`; run `brew upgrade` or print the apt command, never overwrite. Pin the source ref in the attestation check | none | S |
| Install docs | the SDK's install page | brew and apt lines in `README.md:31-45` and `docs/getting-started.md` | none | S |

Rough total: two to four days of work, most of it the APT rework and the release workflow.
Nothing needs a new account unless macOS binaries are notarized.

## Open decisions for the owner

1. Tap: the shared `inorbithr/tap` (`brew install inorbithr/tap/ahto`) or an ahto-only tap.
2. APT host: share `packages.inorbit.hr` and its key (needs the two-product rework), or a
   separate repository under ahto.dev with its own key.
3. macOS: sign and notarize, or ship unsigned like iohr.
4. Tags: hand-pushed as today, or release-please.
5. Linux floor: glibc 2.35 (no Debian 11 or Ubuntu 20.04), or build on an older image.
6. Assets: archives only, or archives plus the raw binaries for older `ahto upgrade` clients.

### Answers (owner, 2026-12-01)

1. Tap: the shared `inorbithr/tap`.
2. APT: share `packages.inorbit.hr`, so the two-product APT rework is in scope.
3. macOS: notarize; the owner has an Apple Developer account.
4. Tags: pushed by hand, by the owner or the ahto session, for now.
5. Linux floor: asked for a recommendation; see below.
6. Assets: `ahto upgrade` is still in development, so the release need not keep raw
   binaries for it. Archives only.

### Recommendation on the Linux floor

Build the Linux targets in a `manylinux_2_28` container (AlmaLinux 8, glibc 2.28, a current
gcc toolset) on the same native amd64 and arm64 runners, and link libstdc++ statically. The
2.35 floor of today leaves out RHEL and Rocky 9 and Amazon Linux 2023 (glibc 2.34) and
RHEL 8 (2.28), which are common server systems; Debian 12 (2.36) and Ubuntu 22.04 and later
are covered either way. Ubuntu 20.04 and Debian 11 are past standard support, so going below
2.28 is not worth it. First check, before switching: build in the container and read the
highest `GLIBC_` version the binary needs with `objdump -T`, since duckdb-go's prebuilt
static library may itself need newer symbols. If it does, keep 2.35 and say so in the
install docs. The `.deb` then declares `Depends: libc6 (>= 2.28)` and no libstdc++.

## Duplicates found

- `SHA256SUMS` is written twice: by `scripts/build.sh:56-72` (`mise run release`) and by
  `release.yml:124-128`; in CI each target's `build.sh` writes a one-line file that is
  thrown away.
- `scripts/get.sh` and `src/upgrade` with `cli/upgrade.go` do the same download, sum and
  attestation checks, in shell and in Go; their identity checks can drift.
- `mise run release` and the `release.yml` matrix are two multi-target build paths; the local
  one builds only this machine's target unless `CC` is set.

To fold when the release is built: one sums writer, and `get.sh` checking the same identity
the Go code checks.

## Not checked

- That `libstdc++` is the only runtime dependency beyond glibc on Linux; read from the cgo
  flags, not from `ldd` on a release binary.
- Whether the `inorbithr-release` App can already reach ahto's workflows.
