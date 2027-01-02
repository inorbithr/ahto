# Development

This page says how to build and test ahto, how to run its web app, and where each part of the code lives.

```sh
mise tasks              # list every task
mise run build          # dist/ahto, one binary
mise run install:global # dist/ahto, then ~/.local/bin/ahto; never over a release or a Homebrew ahto without --force (mise install only builds)
mise run test           # tests with the race detector
mise run check          # format, tidy, protos, vet, lint, tests, vulnerabilities, secrets
mise run ci             # check, then the build; the same thing the CI workflow runs
mise run proto          # regenerate sdk/go/ from proto/
mise run proto:sdk      # regenerate sdk/python, sdk/rust and sdk/ts (needs network access to buf.build)
mise run bench          # benchmarks with allocation counts
mise run bench:agent    # the agent built-ins against git: cold, cached and git ([design](../atlas/rfc/0042-agent-tools-round-2.md))
mise run compose:up     # local PostgreSQL and ClickHouse (see adapters.md)
mise run test:adapters  # adapter tests against them
mise run release        # dist/ahto-<os>-<arch>.tar.gz for linux and darwin, with SHA256SUMS
```

A test that needs a certificate uses `src/internal/testcert` (a CA, a leaf it signs, PEM files in a
directory) and does not build its own with `x509.CreateCertificate`.
`testCA` names a certificate authority only; the mesh CA key and log helper in `src/p2p` is `testMeshCA` (issue #381, 2026-12-02), so a search for `testCA` finds certificates only.

The engine uses cgo (`CGO_ENABLED=1`) for DuckDB and the tree-sitter grammars, so the
build needs a C compiler. A target that is not this machine needs a C cross-compiler in
`CC`, for example `CC="zig cc -target x86_64-linux-gnu" scripts/build.sh linux/amd64`;
without one the script stops with that hint. The `ahto` front binary uses the standard
library only and builds without cgo.

## Install from a release

`scripts/get.sh` is what `curl ... | sh` runs ([getting started](getting-started.md#install)):
it picks the archive for this machine, checks it against `SHA256SUMS`, unpacks it, puts the binary in `~/.local/bin`
without sudo, then runs `ahto version` and `ahto doctor`. `--setup` then runs `ahto setup`
([set up coding agents](mcp.md#more-about-ahto-setup)); `--claude` does the same for Claude
Code only. `--dry-run` says every step and changes nothing. On a terminal it draws a progress
bar for the download and colours its steps (`NO_COLOR=1` turns colour off); piped into a log it
writes the same steps as plain lines.

```sh
sh scripts/get.sh --dry-run --setup      # see what it would do
sh scripts/get.sh                        # the newest GitHub release
sh scripts/get.sh --version v0.1.0       # that release
sh scripts/get.sh --from dist            # the release `mise run release` wrote to dist/
sh scripts/get.sh --help                 # every option
```

The script runs the same when it is downloaded and piped to `sh -s -- <options>`; each
release carries it as `get.sh`. `scripts/install.sh` (`mise run install:global`) uses its
install step for `dist/ahto`.

## Releases

Pushing a tag `v*` runs `.github/workflows/release.yml`. It builds ahto for linux and darwin
on amd64 and arm64, each on its own runner (cgo needs a native build), checks that each
binary reports the tag, and publishes a GitHub release with one `ahto-<os>-<arch>.tar.gz`
archive per target (it holds `ahto`, `LICENSE`, `NOTICE` and `THIRD_PARTY_LICENSES.txt` under `ahto-<os>-<arch>/`), the raw `ahto-<os>-<arch>`
binaries beside them for a transition, `ahto-windows-amd64.zip` (`ahto.exe` inside; built on a
Windows runner by `.github/workflows/windows.yml`, which also runs on pull requests that touch
the Windows path), `SHA256SUMS` (all of them, `get.sh` and `get.ps1`), `get.sh`, `get.ps1` and a
build provenance attestation per file. Asset names and the archive layout are one file,
`scripts/assets.txt`; `build.sh` reads it, `get.sh` carries a copy, `get.ps1` names the Windows
pair, and a test keeps them equal to `upgrade.Asset`.

The Linux binaries are static: they build inside a pinned Alpine Go image with
`AHTO_STATIC=1 scripts/build.sh` and link against musl, so one file runs on any Linux, old
glibc and musl alike, with no minimum glibc. DuckDB's prebuilt libraries call four glibc-only
functions; `scripts/musl-shim.c` supplies them. The link sets an 8 MiB thread stack
(`AHTO_STACK_SIZE`, in bytes) as musl's 128 KiB default is small, and the release links
mimalloc (`AHTO_MALLOC_LIB`, `apk add mimalloc2-dev`) because musl's own malloc made a crawl 2.3
times slower than glibc ([ADR 0008](../atlas/adr/0008-ahto-ships-as-one-binary.md)). For a test on memory, a Mac can build
a Linux program itself ([study 0163](../atlas/studies/0163-a-linux-program-built-on-a-mac-for-tests.md)); it is never a release.
Each build installs its own archive with `scripts/get.sh` in a clean machine and runs it: Alpine
and Debian 12 for Linux, the macOS runner for macOS. A release published before this change
(v0.1.5 and earlier) carries only raw files. Those clients keep working because the raw files
stay published; a new `ahto upgrade --version v0.1.5` (or any release before the archives)
fails with "SHA256SUMS has no sum for ..." and a hint to use that release's `get.sh`.

`scripts/build.sh` writes `THIRD_PARTY_LICENSES.txt` for each program it builds, with
`go run ./src/licences`, and puts it into the archive; the Windows zip and MSI, the `.deb`, the
Homebrew formula and the container images carry the same file beside `LICENSE` and `NOTICE`. It
holds the licence and notice texts of the Go modules in the program (the list of
`go version -m`), the tree-sitter grammars, the npm packages in the web UI (the web build writes
`ui/app/dist/npm-licences.json`), the Go standard library and, in the static Linux programs, musl
and mimalloc. MPL-2.0 modules also name the address of their source at that version. A part with
no licence text stops the build and names it; a package that publishes none needs its project's
text in `third_party/licences/`.

Two things come before every tag (since 2026-12-06: v0.1.9 was tagged without them, its
macOS and light builds stamped `-dirty`, and nothing was published):

1. **The overview.** The commit has the release's highlights, `docs/releases/<tag>.md`.
   [Release highlights](#release-highlights) says what goes in it and which tags may go
   without it.
2. **A green rehearsal of that commit.** Run the release workflow by hand on `main` with the
   tag it will get. It runs every job that needs no secret the way the tag push will: the tag
   and overview check, the web app, every full and light build with its version check and
   install test, and the Windows build. Publish, the image, the bundle, winget, the tap and apt
   run only on a tag push, so the rehearsal reaches no secret. Tag only when every job of the
   rehearsal passed, and only the commit it ran on.

```sh
gh workflow run release.yml --ref main -f tag=v0.2.0   # the rehearsal; wait until it is green
git tag -a v0.2.0 -m "ahto v0.2.0" && git push origin v0.2.0
```

The rehearsal and the tag push run the same checks of the container image, listed in
`.github/actions/image-checks`; the tag's `image` job runs them before it logs in to the registry.
One of them walks a new agent's path against the image (`mise run agent:path`, which is
`scripts/deploy-check.sh agent-path`): a container with sign-in on, `ahto setup` with
`--helper-prefix`, the helper's session, every example of the installed skill, a restart and
`ahto task`. `agent-path.yml` runs the same on an image built from `main` every night. It needs
Docker, so run it on a Linux machine with `AHTO_IMAGE=<image> mise run agent:path`, not on a Mac.

After the release exists, the job `bundle` crawls ahto at the tag and runs `ahto bundle
publish` ([RFC 0044](../atlas/rfc/0044-cli-look-and-live-progress-and-downloadable-crawl-results.md)).
It needs the repository variables `AHTO_PUBLISH_S3_ENDPOINT` and `AHTO_PUBLISH_S3_BUCKET` and
the secrets `AHTO_PUBLISH_R2_API_TOKEN`,
`AHTO_PUBLISH_R2_PARENT_KEY_ID` and `AHTO_PUBLISH_KEY` in the `release` environment. Without
them the job logs that it skipped and ends green. `CREDENTIALS.md` in the repository root
is the one inventory: what each secret and variable is, where it lives, what it may do, when it
was last set and how to rotate it. A secret cannot be read back, so run checks that need one in
the workflow that holds it. `.github/workflows/ops-check.yml` is that workflow for the one-off checks (bucket lifecycle,
bundle probe and doctor, tap token: its own Contents write is proven by a ref create at an all-zero sha that GitHub must refuse, so nothing is written); run it with `gh workflow run ops-check.yml --ref main`. `-f build=true` builds ahto from the checked-out ref and runs the probe and doctor with that binary, so a fix is proven before its tag; `-f apt_dry=true` also builds the .deb, signs the apt repository and verifies it, uploading nothing.

An EU bucket needs two things (Cloudflare R2 docs, read 2026-12-08): `AHTO_PUBLISH_S3_ENDPOINT`
is the `https://<account>.eu.r2.cloudflarestorage.com` host, and `AHTO_PUBLISH_R2_JURISDICTION`
is `eu`, which `ahto doctor` sends as `cf-r2-jurisdiction` on its lifecycle read
(the release workflow sets it for the apt and bundle jobs). Publish itself signs S3 requests against the endpoint and sends no header. Unset, nothing is sent, the default
jurisdiction. `ahto bundle probe` proves publish works without a tag: it writes, reads and deletes under `objects/probe-<random>/`.
Publish signs with the R2 token's own S3 key pair (access key id = `AHTO_PUBLISH_R2_PARENT_KEY_ID`, secret = SHA-256 hex of `AHTO_PUBLISH_R2_API_TOKEN`; Cloudflare R2 docs, developers.cloudflare.com/r2/api/tokens/, read 2026-12-08), so the token must have Object Read and Write on the bucket. `AHTO_PUBLISH_R2_ACCOUNT_ID` is only read by `ahto doctor` in the environment of whoever runs it (no workflow sets it since #1261); its lifecycle read needs an admin credential, not the publisher token.

The signing key file is binary, so the secret holds it as base64. To make the pair: run
`AHTO_PUBLISH_KEY_FILE=<path> ahto bundle key`, which creates the file if it is missing and
prints the public half (`ed25519:<base64>`). Put `base64 < <path>` in the secret
`AHTO_PUBLISH_KEY` (on macOS pipe it to `pbcopy` so it is not printed). Put the public half in
the repository variable `AHTO_BUNDLE_KEY`; it is not secret. The release builds embed it
(`scripts/build.sh`), so a released `ahto bundle fetch` trusts the publisher with no `--key`.
Empty, the builds trust nothing by default.

### The Google sign-in secret

ahto's built-in Google app (a "Desktop app" client, atlas/rfc/0059) needs its client secret at run time, and
Google treats a desktop app's secret as not confidential, but the repository still never holds it. The release
builds add it: put it in the repository secret `AHTO_GOOGLE_CLIENT_SECRET` (Settings, Secrets and variables,
Actions; a repository secret, because the build jobs have no environment). The release workflow passes it to
the three steps that run `scripts/build.sh` (the macOS full build, the Linux build through
`scripts/build-linux.sh`, which hands it to the container by name, and the light build), and `build.sh` puts
it into the binary with `-ldflags -X` on the identity package's `builtInGoogleSecret`. The
script refuses a value with a character outside letters, digits, `-` and `_` without printing it, and no step
echoes it. Unset (a source build, a rehearsal without the secret, a pull request), the binary carries none and
Google sign-in needs `identity.sso.google.client_secret_file`. `ahto version` says which. The Windows build
(`windows.yml`, which also runs for pull requests) does not take the secret yet.

### Expire incomplete multipart uploads

A multipart upload that failed in transit is kept so the next run can resume it. One that is
never resumed keeps its parts, and they cost storage. The bucket should abort them after a few
days. Cloudflare R2 already does this after 7 days by default (Cloudflare docs, read
2026-12-03); the rule in `scripts/r2-lifecycle.json` makes it 3 days for every key in the
bucket. The owner applies it once, with a token that has the `Workers R2 Storage Write`
permission (never the publisher's token), from the repository root:

```sh
npx wrangler r2 bucket lifecycle set <bucket> --jurisdiction eu --file scripts/r2-lifecycle.json
```

The bucket `ahto-lake` is in the EU jurisdiction, so every wrangler command for it needs
`--jurisdiction eu` (drop the flag for a bucket in the default jurisdiction). `set` replaces all
lifecycle rules of the bucket. If the bucket has others, run
`npx wrangler r2 bucket lifecycle list <bucket> --jurisdiction eu` first and add them to the file.

Without npx, the file is the body of the Cloudflare API call. The token and the account id
come from the environment and are never printed:

```sh
curl -sS -X PUT -H "Authorization: Bearer $CLOUDFLARE_API_TOKEN" -H "Content-Type: application/json" \
  --data @scripts/r2-lifecycle.json \
  "https://api.cloudflare.com/client/v4/accounts/$CLOUDFLARE_ACCOUNT_ID/r2/buckets/<bucket>/lifecycle"
```

The file also holds a second rule, `expire-bundle-probe-objects`: it deletes keys under
`objects/probe-` one day after they are written. `ahto bundle probe` deletes its keys, and the rule is the backstop for a run that was cut short.
Applying the file once covers both rules.

It replaces all rules too. The same rule through the S3 API is `AbortIncompleteMultipartUpload`
with `DaysAfterInitiation` 3 and an empty prefix, for MinIO or S3.

`ahto doctor` checks it. When `AHTO_PUBLISH_R2_API_TOKEN`, `AHTO_PUBLISH_R2_ACCOUNT_ID` and
`AHTO_PUBLISH_S3_BUCKET` are set, it reads the rules with
`GET /accounts/{account}/r2/buckets/{bucket}/lifecycle` and warns when no enabled bucket-wide
rule aborts incomplete uploads within 7 days, or when the read is refused. The S3 API is not
used: the S3 key pair publish signs with cannot read bucket settings. The API reference
lists no permission for the read (read 2026-12-03). Setting rules needs `Workers R2 Storage
Write`, so give the publish token that, or accept the warning "cannot read the lifecycle".

### The write gate probe

A gateway on loopback with identity off asks for its write token on every write. The in-process
tests prove that; `mise run write-gate:probe` proves it on the built binary. It starts
`dist/ahto` as a throwaway gateway (identity off, a port of its own, a data dir of its own, an
environment with no `AHTO_*` variable), then sends a write with no token over REST (no
`Ahto-Write` header), `/ws` (no `auth` frame) and `/mqtt` (no header), and fails when any is
accepted. It also reads on each, so a gateway that is down or refuses everything does not pass.
It never reads the token the gateway mints, so it has none to send. It passes only against the gateway it started (it waits for that process to log that it listens, so a gateway already on the port cannot stand in), and with `CI` set a missing `AHTO_PROBE_BIN` fails instead of skipping. It runs as the
`write-gate:probe` check on every push to main and pull request, and as the `write gate probe`
job of the release, on the archive that was just published. By hand, against any binary:
`AHTO_PROBE_BIN=/path/to/ahto go test -run TestWriteGateProbe ./src/protocol`.

The remote debug intake (`debug.ingest`, [RFC 0021](../atlas/rfc/0021-debugger-backend-otlp-ingest-crashes-and-code-mapping.md))
has the same kind of monitor, `mise run ingest-gate:probe` (`TestIngestGateProbe`): it starts
`dist/ahto` with the intake on a port and token of its own and fails when a trace with no or a
wrong token is accepted, when the right token is refused, or when the intake answers a read.
It runs as the `ingest-gate:probe` check on every push to main and pull request.

### Release highlights

The notes of a release start with the highlights you write by hand and go on with the notes
GitHub generates from the merged pull requests. The highlights are the file
`docs/releases/<tag>.md` (for example `docs/releases/v0.1.5.md`) in the commit the tag points
at. Write it before you push the tag: say in a few plain sentences what a user gains or must
change, such as a new command or a breaking change. Start it at the text itself, without a
title, because the release already has one. A tag with no file fails the release's first job.

A pre-release tag (one with a `-`, `v0.2.1-rc.1`) with no file of its own uses its base
version's file, `docs/releases/v0.2.1.md`, with the line "This is a release candidate of v0.2.1."
on top (#1272). The first job, the rehearsal's too, checks that same file, so an rc rehearsal
and an rc release prove the highlights the final tag will use: write the final tag's file
before the rc. `scripts/release-notes.sh <tag>` picks the file (the copy with the extra line is
built under `$RUNNER_TEMP`, never in the checkout) and `scripts/release-notes-test.sh` proves it
(`mise run release:test`).

A pre-release tag (`v0.2.1-rc.1`) is published as a GitHub pre-release, never as "latest" (found
2026-12-08): `get.sh`, `ahto upgrade` and the next release's generated notes read the latest
release, so they keep the last stable one. The container image skips `:latest`, the MSI is skipped, and so are winget and the apt job: the apt repository has one suite, `stable`, so
a pre-release would replace the last final release for every `apt upgrade` (found 2026-12-10, #1438; v0.2.1-rc.1 and v0.2.2-rc.1 did).
The rc is still a trial, so the tap job
(a formula pull request nobody merges) and
the crawl bundle job run for it; the bundle job moves the signed `latest.json`, and the final
release's run moves it again.

The file is an overview, not a list of pull requests (GitHub adds that list below it, and the
file never carries a "What's Changed" list). Copy `docs/releases/TEMPLATE.md`; `docs/releases/v0.2.5.md`
is a finished one. The shape, so a reader sees the message in ten seconds:

1. `## ahto X.Y.Z`, then one **bold** line that says what a user gains and the one thing to read
   first, then a line on whether a data migration is needed.
2. `## Highlights`: four short sections at most (`###`, a few words each), every bullet one
   sentence that starts with a **bold lead**, and its pull requests.
3. `## Before you upgrade`: what may refuse something that worked before, a table of new settings
   (setting, what it does, its default), and the smaller changes.
4. `## Everything else`: everything that is left, one collapsible `<details>` block per area, and
   design documents (RFCs, studies, no code) in their own block grouped by area. Every pull
   request number of the release is kept somewhere in the file.

A paragraph is 3 sentences at most; put the rest in bullets. `scripts/release-overview-check.sh
<file>` fails a file with no bold summary, no `## Highlights`, no `## Before you upgrade`, a
"What's Changed" heading, a longer paragraph or a relative link (the release page has no folder to
resolve it from: write the full address at the tag); the first job of the release runs it on the file
the tag uses, the rehearsal's too, and `scripts/release-overview-check-test.sh` proves it
(`mise run release:test`). It checks the shape, not the facts: say what a user gains, not what
changed in the code. An older file (before v0.2.5) does not follow this shape.
Editing the file after the release is published changes nothing; edit the release on GitHub
instead. The generated notes start at the last published release, not at the previous tag, so
the pull requests of a tag whose build failed (and so has no release) are not lost.

<!-- private:start -->
```sh
gh attestation verify ahto-linux-amd64 --repo inorbithr/ahto   # check a downloaded binary
```
<!-- private:end -->


Protos live in `proto/` (buf). To add a package, add a file under `proto/` and run
`mise run proto` and `mise run proto:sdk`. The SDKs are in `sdk/`, one folder per language
(see [sdk/README.md](../sdk/README.md)).

## Live Firecracker tests

Five tests boot real microVMs and are skipped unless `AHTO_FIRECRACKER_LIVE=1`:
`TestLive`, `TestLiveHost`, `TestLiveHostParentCap` (the parent cgroup's caps, a refused
second guest and the host's SIGTERM stop) and `TestLiveHostKilledSweep` (a SIGKILLed host and the next start's sweep) in `src/sandbox/firecracker`, and `TestDispatchLive` in
`src/agent` (another package, so a `-run` on the first one skips it). They need a Linux host
with KVM, root and the image from `mise run sandbox:image`
([host requirements](agents.md#host-requirements)). Run all five with:

```sh
AHTO_SANDBOX_NPM=scripts/sandbox-npm mise run sandbox:image
mise run sandbox:live            # or: scripts/sandbox-live.sh <image-dir>
```

`sudo -E go test` does not work where Go comes from mise: `sudo` resets `PATH`, and a root
build would leave root-owned files in your build cache. The task builds both test binaries
as you and runs only them under `sudo`, each from its package folder. Without KVM, or off
Linux, it stops with one line that says so.

## The web app

The web app is in `ui/app` (React, Vite, pnpm). The gateway does not serve it; in
development Vite does, and sends `/api` to the gateway.

```sh
mise run ui:setup       # install its packages as pnpm-lock.yaml pins them, once
mise run dev:all        # the gateway on 127.0.0.1:8080, then the UI on 127.0.0.1:8081
mise run ui:dev         # the UI only, against a gateway already running (AHTO_UI_PORT, AHTO_API)
mise run ui:check       # its typecheck and tests
mise run ui:build       # build it into ui/app/dist
mise run ui:proto       # regenerate its TypeScript from proto/ahto/source (proto:check fails when src/gen is stale)
```

`mise run dev:all` and `mise run dev` start the gateway with memory limits
(`scripts/lib/dev-limits.sh`): `GOMEMLIMIT=2GiB`, `lake.limits.query_memory` 2GB and
`lake.limits.search_memory` 512MiB. A gateway with the server defaults, on a laptop whose
default lake holds very large repositories, reached 20 GB. The script prints one line with
the values it applied. To raise one, export it first, for example
`GOMEMLIMIT=6GiB AHTO_LAKE_LIMITS_QUERY_MEMORY=4GB mise run dev:all`; a value already in your
environment is kept. `mise run serve` and a plain `ahto serve` keep the defaults.

### Scratch runs

Every scratch run on a shared host (a Linux test host, a laptop) goes through
`scripts/scratch-run.sh`, which enforces the limits itself:

```sh
scripts/scratch-run.sh --dir ~/scratch/<task> [--disk 1.8G] [--mem 4G] [--time 15m] -- <command...>
```

The root sandbox host (`ahto sandbox host`) and its base folder are OUTSIDE this script. The
host runs as root, its guests run in the cgroup `ahto-sandbox` and not in the script's scope, and
its folder (`/var/lib/ahto-sandbox` by default) is not the script's folder, so neither the
script's memory limit nor its disk cap counts them. The host is bounded by its own flags:

| Flag of `ahto sandbox host` | Default | Bounds |
| --- | --- | --- |
| `--parent-memory-mib` | 2048 | memory of all guests together (refusal `sandbox_host_full`) |
| `--parent-pids` | 256 | processes of all guests together (refusal `sandbox_host_full`) |
| `--max-disk-mib` | 8192 | what the host's base folder may hold, staged images and work disks (refusal `sandbox_disk_full`) |
| `--max-sandboxes` | 64 | guests alive at once |
| `--exit-when-idle` | off | stops the host after this long with no guest and no connection |

The disk bound counts the blocks the base folder really holds (a sparse work disk counts what
was written, the kernel and image every jail links count once) plus the whole work disk of the
sandbox being made, and refuses it when the sum passes the flag. A host that is over its bound
refuses new guests; it does not delete any. Stop it with `sudo timeout -s TERM 10m ...`, `ahto
sandbox stop` or SIGTERM: it destroys every guest and exits within 30 seconds, and when it
cannot it kills every guest's processes and exits with an error, and the next start sweeps the
rest. A run on a shared host that starts the host must stop it again and prove, in its report,
that `/var/lib/ahto-sandbox`, `/run/ahto-sandbox` and `/sys/fs/cgroup/ahto-sandbox` are gone.

To prove one guest by hand without a gateway, use the client of the host's socket (the full
build; the light build has no `sandbox` command):

```sh
ahto sandbox exec --mem-mib 512 -- sh -c 'head -n1 /proc/meminfo; uname -r'
```

It creates one guest, runs the command as the guest's user, prints its output, destroys the
guest and exits with the command's exit code. A refusal prints its reason (`sandbox_host_full`
or `sandbox_disk_full`) and exits 1.

The defaults are the rule: at most 15 minutes, 1.8 GB of disk (the rule is 2 GB) and 4 GB of
memory. The script puts HOME, the Go caches, `TMPDIR` and the XDG folders inside the folder (the
real HOME stays in `SCRATCH_REAL_HOME`), so they count against the disk cap, and deletes the
folder at the end (also after a cap, Ctrl-C or a signal), including a read-only module cache.

- Disk is best effort. A watcher runs `du` every 0.5 s from the start and kills the run at the
  cap, so a fast writer overshoots by what it writes in one tick (the test measures and prints
  it). On Linux the command also gets `RLIMIT_FSIZE` (`ulimit -f`) at the cap, which bounds each
  single file, not the folder. `du` misses a file that was deleted but is still open, a
  subfolder it cannot read (chmod 000) and anything written outside the folder. A size-limited
  tmpfs, a loop mount or a quota would bound the folder for real, but they need root and are not
  used. The watcher also stops the run when free space falls under 10 GB.
- Memory: on Linux a kernel limit must hold, read back after it is set: a `systemd-run --user
  --scope` with `MemoryMax` and no swap, else a cgroup v2 child with `memory.max` (under its own cgroup or the parent's), else
  `ulimit -v`. If none holds the run fails with 75 unless `--mem-watch-only` is passed. The
  watcher also sums the resident memory of the process tree. On other systems that watcher is
  the only limit and a warning says so. The summary names the path: `mem=systemd-scope`,
  `cgroup-v2`, `ulimit-v` or `watch-only`. On the two cgroup paths the script reads
  `memory.events` (`oom_kill`) after the run and prints `kernel memory.events oom_kill=<n>` on
  stderr; above 0 the cap is `memory`, from the kernel, not inferred from status 137. A test
  sets `SCRATCH_RUN_NO_KERNEL_LIMIT=1` to make every probe fail, on any system, and reach exit 75.
- Processes: each tick records every descendant of the command. At the end the script stops the
  systemd scope, empties the cgroup, kills the process group, every recorded process and, on
  Linux, every process that carries the run's id in its environment, and waits until none is
  left before it deletes the folder. Without a cgroup (the Mac) a process that fully detaches
  between two ticks may escape; a process that clears its environment escapes the Linux scan.
- Safety: it refuses a symlink, a path ending in `.` or `..`, `/`, HOME, and any ancestor of HOME
  or of the current folder. `--reuse` takes only a folder that holds the marker file the script
  wrote. The delete never follows a symlink and stays on one filesystem.
- Summary: one line with the status, the cap that stopped it (none, disk, memory, time or
  signal), the memory path, the peaks, the duration, whether the folder is deleted and whether
  every process is gone. Exit 71, 72, 73 for disk, memory, time; 74 folder not deleted; 75 no
  kernel memory limit; 76 a `--keep` copy failed; 77 processes survived.

Keeping a result: `--keep <path in the folder> --keep-to <dir>` (a path inside the folder, no `..`
and no absolute path), for a successful run only; a failed copy fails the run. Binding a gateway
to loopback and turning p2p off stay the caller's job. `mise run scratch:run:test` proves it with
small limits (it writes under 400 MB in plain folders the script and the test delete; no capped
filesystem is used). The Linux kernel paths are proven by the `scratch-run` workflow
(`.github/workflows/scratch-run.yml`): one job takes `mem=systemd-scope` through a lingering user
manager, the other `mem=cgroup-v2` through a delegated scope, and in both the test fails unless the
kernel killed the memory test. The container job of `ci.yml` prints which path it took too. A fatal
error exits 2 before and after the run starts.

The docs pages of the web app are built from `README.md` and the files of `docs/`, so a
change here shows up there.

## Repository layout

| Path | What is there |
|---|---|
| `entrypoint/` | `main.go` of `ahto`, the one binary (answers a cached `files` listing before opening DuckDB, hands the rest to `cli`); `check/main.go`, `ahto check` alone for CI (standard library only) |
| `cli/` | The command line (urfave/cli v3): flags, config and logger wiring, commands |
| `src/crawl/`, `src/git/` | Crawling: ref selection, fetch and ingest, over the real `git` binary |
| `src/lake/` | The lake: Parquet tables, the manifest, the writer lock, the mirrors, the read models |
| `src/syncer/` | The steps after a crawl that `crawl` and `serve` share, and the periodic sync |
| `src/parse/` | The parsing tables, with `go/parser` and the tree-sitter grammars |
| `src/query/` | SQL over the lake with DuckDB, one view per table |
| `src/function/` | Functions over the lake: the built-ins and WebAssembly modules run by wazero |
| `src/advisory/`, `src/deps/`, `src/secscan/` | Security: the advisory feeds, manifests and lockfiles, and the code scan |
| `src/filelist/`, `src/filerole/`, `src/records/` | The `files` listing and its cache, file roles, and the output formats |
| `src/protocol/` | The gateway: catalog, surfaces, transcoding |
| `src/base/`, `src/source/`, `src/settings/` | The gateway's own services: base, the source service of the code browser, settings |
| `src/p2p/`, `src/identity/` | The peer-to-peer node, its membership log and authority group; sign-in and people on top of them |
| `src/agent/`, `src/debug/`, `src/task/` | The agents, debugger and task services of the gateway |
| `src/check/`, `src/cas/` | `ahto check` and the content-addressed store behind it |
| `src/egress/` | The credential proxy for agents that run with `auth: api_key` |
| `src/workspace/`, `src/runs/` | Building blocks for agents (patch workspace, run table), with no command or API yet |
| `src/adapters/` | Storage adapters: PostgreSQL, ClickHouse, DuckDB, Parquet |
| `src/config/`, `src/logger/`, `src/perf/` | Layered settings, zerolog, profiling |
| `src/internal/` | Small shared helpers (`digest`, `lru`); `testcert` makes throwaway CAs and leaf certificates and is for tests only |
| `sdk/go/` | Generated Go code and the embedded descriptor set |
| `sdk/python/`, `sdk/rust/`, `sdk/ts/` | Generated Python, Rust and TypeScript SDKs |
| `proto/` | Proto sources and buf configuration |
| `migrations/` | Schema migrations per adapter kind, embedded in the binary |
| `third_party/` | The vendored tree-sitter grammars, stand-in modules, and licence texts for parts that ship none |
| `examples/` | A WebAssembly function to start from |
| `ui/app/` | The web app |
| `docs/` | These docs; also the docs pages of the web app |
| `scripts/`, `mise.toml` | Build and dev scripts, pinned tools and tasks |
| `compose.yaml` | Local PostgreSQL and ClickHouse |
| `atlas/` | Design documents: what was asked, found, decided and built |

The design documents cover [how the project is built](../atlas/rfc/0001-how-ahto-is-built.md), [the gateway](../atlas/rfc/0002-protocol-gateway-and-base-protos.md),
[the adapters](../atlas/rfc/0003-storage-adapters.md), and [parsing and the lake](../atlas/rfc/0004-ahto-source-intelligence.md).
