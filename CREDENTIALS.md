# Credentials inventory

Names and facts only. No value is written here, and none may be: GitHub does not give a secret
back, so the only way to use one is to run the work where it is stored. A test
(`src/upgrade/credentials_test.go`) keeps this file equal to the workflows: it fails when a
workflow reads a `secrets.X` or `vars.X` that has no row below, and when a row below is read by
no workflow (unless its "Used by" cell starts with `outside workflows`).

Rule for agents (also in `AGENTS.md`): before any step that needs a credential, read this file.
If the credential is listed, run the work where it lives (a workflow step in the environment that
holds it, or a manual `workflow_dispatch` job). Never ask the maintainer to re-enter or paste a
value that exists. A credential that exists nowhere is one ask, and the ask says where it will be
stored.

"Last set" is the date `gh secret list` or `gh variable list` showed on 2026-12-08 (names and
dates only; nothing else is readable). Sources are the issue comments named in each row.

## Secrets and variables the workflows read

The `release` environment is on the repository `inorbithr/ahto`, with a deployment rule for `v*`
tags ([#597](https://github.com/inorbithr/ahto/issues/597), 2026-12-03). The jobs `image`,
`bundle`, `tap` and `apt` of `.github/workflows/release.yml` run in it. A rehearsal
(`workflow_dispatch`) does not reach it: those jobs run only on a tag push.

The manual "ops check" (`.github/workflows/ops-check.yml`, #1227) also runs in it, by hand:
`gh workflow run ops-check.yml --ref main`. It no longer reads the bucket's lifecycle rules (the publish token may not; the step says so in the summary), runs `ahto bundle
probe` and `ahto doctor` of a release against the real bucket, and checks that `AHTO_TAP_TOKEN` itself has Contents write on
the tap: a ref create at an all-zero sha, which GitHub refuses with 422 "Object does not exist" only when the token may write (403 or 404 means it may not), so nothing is written to the tap (#1273). The bundle probe does write: it uploads about
20 MiB under `probe-<random>/` in the bucket, which the probe deletes at the end (the lifecycle rule `expire-bundle-probe-objects` removes any it could not delete after a day). Answers go to the run's step summary, never a value.
The environment's deployment rule lists only the tag `v*` (read 2026-12-08), so the owner must add the
branch `main` to the environment's deployment rules before the first run, or GitHub refuses the job.

Only the owner rotates or sets a secret. No agent deletes, replaces, rotates or sets one; the
Rotate column is the owner's procedure.

| Name | Kind | Lives in | Used by | May do | Last set | Rotate |
|---|---|---|---|---|---|---|
| `AHTO_PUBLISH_R2_API_TOKEN` | secret | `release` environment only (the repository-level copy was deleted 2026-12-08, #597) | release.yml jobs `bundle` and `apt` (publish steps and `ahto doctor`); ops-check.yml (`ahto bundle probe`, `ahto doctor`; no longer a lifecycle read) | Cloudflare R2 API token with Object Read and Write on the bucket `ahto-lake`. Publish, apt upload and the probe sign S3 requests with the token's own key pair: access key id is the key id below, secret access key is the SHA-256 hex of this value, computed at run time and never printed or stored (2026-12-08, #897). A lifecycle read needs Workers R2 Storage Write, which this token does not have: `ahto doctor`'s lifecycle read (`src/objstore/lifecycle.go`) needs an admin credential and account id, so the workflows no longer run it (#1261) | 2026-12-06 | Create a new token in Cloudflare, set it with `gh secret set AHTO_PUBLISH_R2_API_TOKEN --env release` (prompt, never on the command line), then revoke the old one. The parent key id below changes with it |
| `AHTO_PUBLISH_R2_PARENT_KEY_ID` | secret | `release` environment only (the repository-level copy was deleted 2026-12-08, #597) | release.yml jobs `bundle` and `apt`; ops-check.yml | The token's id, which is its S3 access key id (shown by Cloudflare when the token is created) | 2026-12-06 | Set again together with the API token |
| `AHTO_PUBLISH_KEY` | secret | `release` environment | release.yml jobs `bundle` (`ahto bundle publish`) and `sign` (`ahto release sign`) | Signs the crawl bundle manifests (prefix `ahto/crawl-bundle/v1`) and, since RFC 0054, the release statement `RELEASE.txt` (prefix `ahto/release/v1`). Only read, never created or changed by a workflow. The key file is binary, so the secret holds it as one line of base64 (since #963, 2026-12-06) | 2026-12-06 | `AHTO_PUBLISH_KEY_FILE=<path> ahto bundle key` makes the file and prints the public half; put `base64 < <path>` in the secret and the public half in `AHTO_BUNDLE_KEY`. A new key ships in a release that carries its public half (RFC 0044, question 2) |
| `AHTO_APT_KEY` | secret | `release` environment | release.yml job `apt` (`scripts/apt.sh`, the step that signs the repository); ops-check.yml (apt dry run: sign and verify only) | Signs the APT `Release` files; `apt.sh` exports the public half as `ahto.gpg` | 2026-12-04 | Make a new armored secret key, set the secret, publish a release; clients must fetch the new `ahto.gpg` |
| `AHTO_TAP_TOKEN` | secret | `release` environment | release.yml job `tap` (`scripts/tap.sh`); ops-check.yml (push check) | Fine-grained token for the tap repository only: Contents and Pull requests read and write. It opens the formula pull request. v0.2.0 got HTTP 403 with the old token (#897, 2026-12-06); replaced 2026-12-07, and the next tag push proves it | 2026-12-07 | New fine-grained token on `inorbithr/homebrew-tap` with those two permissions, set it in the environment, delete the old one |
| `AHTO_GOOGLE_CLIENT_SECRET` | secret | Repository (not set yet; the owner sets it once the Google desktop app is registered) | release.yml build jobs (`scripts/build.sh` puts it into the binary with `-ldflags -X`; passed by name, never echoed; `-trimpath` keeps it out of the build info) | The client secret of ahto's own Google desktop app (RFC 0059, owner decision 2026-12-21). Google treats a desktop app's secret as not confidential, but it stays out of the repository and the logs. Unset, a release says `google secret: none` in `ahto version` and Google sign-in needs `identity.sso.google.client_secret_file`. Windows builds do not take it | not set | The owner makes a new secret in the Google Cloud console, sets it with `gh secret set AHTO_GOOGLE_CLIENT_SECRET` (prompt, never on the command line), deletes the old secret in the console, and the next release carries the new one |
| `GITHUB_TOKEN` | built-in | Every job (GitHub makes it per run) | `ci.yml`, `ci-image.yml`, `release.yml` (log in to ghcr.io, build secret) | What each job's `permissions:` block grants | per run | Does not rotate |
| `AHTO_BUNDLE_KEY` | variable | Repository | Every build of `release.yml` and `windows.yml`, and the ops-check.yml build (embedded by `scripts/build.sh`) | Public half of the publisher key (`ed25519:<base64>`); not secret. A released ahto trusts bundles and release statements signed by it. Two keys may be set, separated by a comma, while one is being replaced | 2026-12-06 | Replace when `AHTO_PUBLISH_KEY` is replaced |
| `AHTO_PUBLISH_S3_BUCKET` | variable | Repository | release.yml jobs `bundle` and `apt`; ops-check.yml | The bucket name, `ahto-lake` | 2026-12-03 | Does not rotate |
| `AHTO_PUBLISH_S3_ENDPOINT` | variable | Repository | release.yml jobs `bundle` and `apt`; ops-check.yml | The bucket's S3 address, shaped `https://<account-id>.eu.r2.cloudflarestorage.com` (EU jurisdiction); read the exact value with `gh variable list` | 2026-12-03 | Does not rotate |
| `AHTO_WINDOWS_SIGNING` | variable | Not set | `windows.yml` step "sign (skipped, no certificate yet)" | `yes` would turn on signing; the step fails until a real signtool step is wired in (#624) | never | See "Does not exist yet" |

## Outside resources

| Resource | Exact address or path | Notes |
|---|---|---|
| Bucket | `ahto-lake`, Cloudflare R2, EU jurisdiction | The release sends the non-secret setting `AHTO_PUBLISH_R2_JURISDICTION=eu` (a literal in the job env of release.yml `bundle` and `apt` and of ops-check.yml, not a variable) for `ahto doctor`'s lifecycle read; publish signs S3 requests against the `.eu.` endpoint and needs no header (#897). Every wrangler command needs `--jurisdiction eu`, for example `wrangler r2 bucket lifecycle set ahto-lake --jurisdiction eu --file scripts/r2-lifecycle.json`. Applied 2026-12-08 and read back: `abort-incomplete-multipart` (all keys, 3 days) and `expire-bundle-probe-objects` (prefix `objects/probe-`, 1 day); it replaced the default 7-day rule (#552, #613). `ahto doctor` reads the rules when the three R2 names above are in its environment |
| Public bundle and APT address | `https://lake.ahto.dev` (APT: `https://lake.ahto.dev/apt`, key `https://lake.ahto.dev/apt/ahto.gpg`) | Served from the bucket. `scripts/apt-probe.sh` checks it daily on the demo host; `--compare <second name>` checks that two names serve the same `InRelease`, `Release` and `ahto.gpg` bytes (RFC 0055 step (b)), and a redirect on an apt path fails it |
| Homebrew tap | `inorbithr/homebrew-tap`, file `Formula/ahto.rb` | Also holds the iohr formula; never touch that file. `scripts/tap.sh` opens a pull request; the 0.2.0 one was opened by hand (#897, 2026-12-07) |
| APT signing key | secret `AHTO_APT_KEY` (name only); public half `ahto.gpg` | See the table above |
| Publisher signing key | secret `AHTO_PUBLISH_KEY`; public half in `AHTO_BUNDLE_KEY` | See the table above |
| Release attestations | `gh attestation verify <file> --repo inorbithr/ahto` | Signed with the workflow's OIDC identity; no stored key |
| winget package repository | `microsoft/winget-pkgs` | The release writes a manifest artifact only; it submits nothing yet (#624) |
| Demo host | Named only as "the demo host"; its address stays with the maintainer session that deploys | Units written by `deploy/ansible/roles/ahto` (run with `scripts/demo-server.sh`): `ahto.service`, `ahto-advisories`, `ahto-speed`, `ahto-bench`, `ahto-bench-fresh`, `ahto-bundle`, `ahto-apt-probe`, `ahto-self-review` (each a `.service` and `.timer`), and `ahto-failed@.service`. Files: `/etc/ahto/ahto.yaml`, `/opt/ahto/src`, `/opt/ahto/ui`, `/usr/local/bin/ahto`, `/etc/caddy/Caddyfile`, `/etc/caddy/sites/`, `/srv/ahto-site` (`speed/`, `bench/` and `release/` are written on the host; never delete them), `/usr/share/keyrings/ahto-apt-probe.gpg` (the apt probe's pinned public key) |
| A maintainer's signed-in CLI | `gh` (repository and environment settings) and `wrangler` (bucket admin, Workers R2 Storage Write) on the maintainer's Mac | Bucket lifecycle rules were set this way on 2026-12-08. The bucket admin token is never the publisher's token. Neither CLI can read a stored secret back |

## If the publisher key leaks (RFC 0054)

(A planned change of key, with no leak, is different: set `AHTO_BUNDLE_KEY` to `ed25519:<new>,ed25519:<old>` for one release so builds trust both, and revoke nothing. The old key is dropped from the next release.)

`AHTO_PUBLISH_KEY` signs crawl bundles and release statements, so one leak is both. A pinned key cannot be replaced remotely: whoever holds the leaked key can sign a statement that every ahto trusting it accepts. The recovery is a new binary that reaches people by a route the leaked key does not control. No agent creates or rotates the key; the maintainer does.

1. Announce on the repository (a pinned issue and the security advisory) and stop the release workflow: remove the secret from the `release` environment.
2. Make the new key (`AHTO_PUBLISH_KEY_FILE=<path> ahto bundle key` prints its public half), store `base64 < <path>` as `AHTO_PUBLISH_KEY`, and set the variable `AHTO_BUNDLE_KEY` to the new public half alone. A leaked key is never listed as trusted, not even for one release.
3. Add the old key's id (the `key_id` in a `.sig` file, or `ahto release sign` output; 16 hex characters, read lower-case) to `revokedKeys` in `cli/release.go` in the same release. The one list applies to release statements and to crawl bundles, since one key signs both: a binary built with it refuses anything the old key signed, for either use.
4. Publish that release, signed with the new key. People who still run a build that trusts only the old key cannot upgrade to it by `ahto upgrade`: tell them to reinstall from the repository's `scripts/get.sh`, Homebrew or apt, and to check the file with `gh attestation verify <file> --repo inorbithr/ahto` (independent of the leaked key; on macOS, once the Developer ID of #1632 ships, with `codesign --verify` too).
5. Say in the announcement which releases were signed in the window of the leak.

## Does not exist yet, and who must make it

| Missing | Why it matters | Who | Source |
|---|---|---|---|
| Windows code-signing certificate, held as a `release` secret, and a signtool step in `windows.yml`; then the variable `AHTO_WINDOWS_SIGNING=yes` | The zip and MSI are unsigned, so Windows warns on first run | The owner buys the certificate and sets the secret; an agent wires the step | #624, 2026-12-04 |
| winget token: a token for a fork of `microsoft/winget-pkgs`, as a `release` secret | The release cannot open its manifest pull request | The owner makes the fork and the token | #624, 2026-12-04 |
| Scratch server token (a Hetzner project token for a throwaway server) | A live apply and destroy of the Terraform module and the Ansible role costs money | The owner decides and creates it; it is one ask that says it will be stored as a `release`-style environment secret of its own | #720, 2026-12-04 |
| Deployment rule for the branch `main` on the `release` environment | The ops-check workflow (built, #1227) cannot start from `main` until the rule exists; the environment lists only the tag `v*` | The owner adds it (repository Settings, Environments, release) | #1227, 2026-12-08 |

## Open facts that need a check, not a new value

- The R2 secrets in the `release` environment were refused with HTTP 403 for v0.2.0 (#897,
  2026-12-06), so the APT repository and the crawl bundle for v0.2.0 were not published. Fixed on
  2026-12-08: uploads sign S3 directly with the token's own key pair (#1266) and multipart parts
  carry Content-MD5 (#1268). v0.2.1 published the APT repository and the crawl bundle (release
  run https://github.com/inorbithr/ahto/actions/runs/48145402364), and the ops-check probe (#551)
  passes on main.
- The three repository-level copies of the R2 secrets were deleted on 2026-12-08 (#597); only the
  `release` environment holds them now (`gh secret list -R inorbithr/ahto` shows none at
  repository level). The old token's revocation is recorded on #597.

## The AHTO_ set the workflows read (after #1261, 2026-12-08)

Secrets: `AHTO_PUBLISH_R2_API_TOKEN`, `AHTO_PUBLISH_R2_PARENT_KEY_ID`, `AHTO_PUBLISH_KEY`, `AHTO_APT_KEY`, `AHTO_TAP_TOKEN`. Variables: `AHTO_PUBLISH_S3_BUCKET`, `AHTO_PUBLISH_S3_ENDPOINT`, `AHTO_BUNDLE_KEY`. The image job reads the built-in `GITHUB_TOKEN`. The bucket, endpoint and the literal jurisdiction `eu` sit once in each job's `env:` (`bundle`, `apt`, ops-check `check`); the two R2 secrets stay in the env of the steps that use them, because a job-level secret would reach `apt-get`, the crawl, `build.sh` and the actions. `ahto doctor`'s lifecycle read (`src/objstore/lifecycle.go`) needs an admin credential and the account id, which the workflows do not hold, so they do not run it.
