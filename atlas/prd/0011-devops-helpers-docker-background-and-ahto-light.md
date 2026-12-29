---
kind: prd
number: 11
title: DevOps helpers, a Docker image, serve --background and ahto-light
status: draft
date: 2026-12-04
public: false
summary: "Terraform, Ansible and Helm helpers under deploy/, a Docker image, ahto serve --background, and ahto-light (no embedded DuckDB, a query service in its own image) as an option for advanced users."
---

# PRD 0011: DevOps helpers, a Docker image, serve --background and ahto-light

Study: atlas/studies/0052-reaching-duckdb-over-the-network-for-ahto-light.md

## What was asked (owner, 2026-12-04)

1. DevOps helpers in the repo that other engineers can add to: Terraform modules and Ansible roles and playbooks for deploying ahto.
2. A Docker image for ahto.
3. `ahto serve --background` (`-b`): serve detaches.
4. "ahto-light": a build without embedded DuckDB. It reaches DuckDB through a separate service in its own Docker image that we build. It is a faster option for advanced users.
5. Added later the same day: Kubernetes helpers and a Helm chart, and later the DuckDB service in the chart.

## What exists today (checked 2026-12-04, origin/main 84ab5320)

| Piece | Where | State |
| --- | --- | --- |
| Docker | `ci/Dockerfile` | The CI build image (about 9.4 GB, see #691). Not a product image. |
| Docker | `compose.yaml`, `scripts/compose-env.sh` | Only the adapter test servers (databases and brokers for tests). Not ahto. |
| Docker | `.dockerignore` | Exists for the CI image. |
| Server deploy | `scripts/demo-server.sh` | The one real recipe: user `ahto`, `/var/lib/ahto`, `/etc/ahto/ahto.yaml`, systemd `ahto.service` (MemoryMax=10G, ProtectSystem=strict, UMask=0027) and timers, Caddy on 80/443, ufw (22, 80, 443), gateway on 127.0.0.1:8080. |
| Server deploy | `scripts/deploy.sh` | rsync source to the server, build, install `/usr/local/bin/ahto`, restart. |
| Packaging | `scripts/build.sh`, `scripts/deb.sh`, #578 | Static musl release binary (151 to 176 MB), .deb. #578 (open) owns size and install paths. |
| serve | `cli/` serve command | Foreground only. No detach, no pid file. |
| Health | `src/protocol/http.go` | `/healthz` and `/readyz`. |
| Kubernetes | none | No k8s, helm, kustomize, terraform or ansible file anywhere in the repo (grepped by name and extension). |
| Issues | open and closed, searched 2026-12-04 | No issue for any of the five asks. Related: #578, #691, #289 (closed, query worker), #295 (closed, `ahto query`). |

## Decisions

1. One home: everything lives under `deploy/`.
   - `deploy/terraform/` (`modules/`, `providers/hetzner/`, `examples/`)
   - `deploy/ansible/` (`roles/ahto/`, `playbooks/`)
   - `deploy/helm/ahto/`
   - `deploy/README.md`: how to add a module, role or template, and the rules below.
2. Rules for every helper: no address, token, key or state file in the repo; versions pinned and latest on the day of the PR; each helper has a CI check (`mise run deploy:*`).
3. One implementation per thing. The Ansible role mirrors `scripts/demo-server.sh`; when it passes the same checks the script calls the role or is removed. The Docker image is built from the release archive, not a second build. The Helm chart and the DuckDB service image use that image.
4. Terraform targets Hetzner Cloud first (what the demo runs on), with a provider-agnostic input and output layout so another provider is one new directory.
5. `serve -b` reuses the existing serve startup and signal code. Linux and macOS first.
6. ahto-light follows study 0052, option C: an ahto-owned Arrow Flight SQL service (`ahto query-service`) over `src/query`, a build tag `ahto_light` with no cgo and no duckdb-go, in two steps (client SQL through a pluggable worker first, then an interface extracted from `query.Engine`). It is an option for advanced users, never the default, and is not called faster until it is measured (round trips on chatty `source_*` paths are the risk). Quack is watched, not used (beta, DuckDB clients only).

## Plan and acceptance

Acceptance criteria are in each issue; this table is the summary.

| # | Issue | Proof |
| --- | --- | --- |
| 1 | #696 Terraform module (Hetzner, provider-agnostic) | fmt, validate, tflint in CI; plan with dummy token; one real apply and destroy |
| 2 | #697 Ansible role mirroring demo-server.sh | ansible-lint, yamllint, molecule converge plus idempotence plus `/healthz` |
| 3 | #698 Docker image (another worker builds it) | `docker run` answers `/healthz`; non-root; read-only rootfs; amd64 and arm64 |
| 4 | #700 `serve --background` (another worker builds it) | detach, pid and log file, already-running, failed-start tests |
| 5 | #699 Helm chart `deploy/helm/ahto` | `helm lint`, `helm template` and schema check in CI; kind or k3d install smoke |
| 6 | #701 `ahto query-service` and its image | Go Flight SQL client returns the same rows as `ahto query`; spike numbers on the build server |
| 7 | #702 ahto-light build | no duckdb-go in `go list -deps`; same answers as full build on a real crawl; benchmark and MCP smoke against main. Done 2026-12-04 for `query` and `serve` (see the log); the rest of the commands are follow-ups. CI guard (`mise run build:light`, in `ci`) and light archives (`AHTO_LIGHT=1 scripts/build.sh`) done 2026-12-04; release upload and the query-service image: release.yml, 2026-12-05 (#861) |

Order: 3 and 4 first (others build them now), then 2 and 1, 5 after 3, 6 then 7. Items 6 and 7 touch query and the MCP, so the stability rule applies: speed benchmark against main and an MCP smoke run before merge.

Helm chart values: image, persistence volume for the data dir, service, optional ingress (off by default), resources, config, probes on `/healthz` and `/readyz`, non-root securityContext. Single replica (lake and store files are single-writer).

## Not in scope

- Building the Docker image and `serve -b` in this PR (other workers; the issues track them).
- Terraform for providers other than Hetzner, a managed Kubernetes cluster, multi-replica or HA ahto.
- Windows `serve -b`.
- Making ahto-light the default, or any speed claim before a measurement.
- Quack, MotherDuck or Postgres-wire fronts (see the study).
- Secrets management beyond optional env files.

## Status log

- 2026-12-04, #707 serve --background test on Windows: the Windows skip in `TestServeBackground` is gone (it still skips under `-short`). The `windows` workflow, which already builds with cgo and DuckDB on `windows-2025`, gains one step that runs the four background tests of `./cli` (detach flags, `processAlive`, `terminate`), and it now also runs for a PR that touches `cli/serve_background*`. No new job and no package split: `./cli` needs the same cgo build the job already has.
- 2026-12-04, #699 Helm chart: `deploy/helm/ahto` built (Deployment with strategy Recreate and one replica, ConfigMap for `ahto.yaml`, PVC kept on uninstall, Service, optional Ingress, ServiceAccount, `helm test` pod, `values.schema.json`). Probes use the existing `/healthz` and `/readyz` (`src/protocol/http.go`), so no endpoint was added. Image, user (uid 10001), port, `/data` volume and entrypoint are read from the Docker issue's branch (`feat/docker-image`, `deploy/docker/Dockerfile`). Checked here with `mise run helm:check` (`helm lint` plus `helm template`, default and three `ci/*-values.yaml`); no cluster was started, so the install, upgrade and uninstall proof on kind or k3d and the CI job are follow-ups.

- 2026-12-04, #845 ahto-light folds and checks (study 0052, last section): one `intParam`, `DurationParam` and `maxQueryBytes` in `selectlimits`; one text formatter `records.Cell` for both builds; `--limit` checked; a plain-text token warning; `ahto health` in the light build; env names pinned.

- 2026-12-04, #829 and #831 (item 4): `mise run build:light` builds the light binary with CGO_ENABLED=0 and fails on a duckdb module in `go list -deps` or the binary, and `ci` depends on it; `AHTO_LIGHT=1 scripts/build.sh` builds light archives (linux, darwin, windows; static, no CC) and `SHA256SUMS-light`. Light darwin/arm64: 27 MB (9.4 MB archive), `version` in 8.3 ms, against 153 MB and 52.9 ms for the full build. Release job and image: follow-up (needs `.github/`). Study 0052, "CI guard, release archives, size and start-up".
- 2026-12-05, #861 release upload and image (item 4): asked: the release job uploads the light archives and `SHA256SUMS-light`, and the query-service image (#701) is published. Found: release.yml already has one build matrix, one `publish` job and one `image` job (ghcr.io, `GITHUB_TOKEN`, `packages: write`, attestation), and `Dockerfile.query-service` is only a `FROM` of the ahto image plus an entrypoint, so it needs no new registry, secret or permission. Decided: extend, not add jobs. A separate `light` job runs `AHTO_LIGHT=1 scripts/build.sh` for its targets (the Linux amd64 runner also makes windows/amd64, as the light build needs no C compiler), checks each archive and runs its own `--version`, deletes the raw light binaries (only archives are assets) and uploads `light-*` artifacts, so a light failure never cancels the full legs. `publish` runs when the full builds passed even if `light` failed; the light release is all or none: only when every light leg succeeded does it download `light-*` and write `SHA256SUMS-light` (otherwise a warning and the full assets only), and keeps `SHA256SUMS` to the full assets (get.sh, get.ps1 and `ahto upgrade` stay on the full names). The `image` job builds the query-service image on the ahto image by digest for amd64 and arm64 (a copy, no emulation), pushes `ghcr.io/<owner>/ahto-query-service` with the same tags, checks `--version` on a local build before the push, then pushes, attests, pulls the pushed digest back and checks it. A post-publish `light-gate` job (skipped when the light assets were not attached) downloads `ahto-light-linux-amd64.tar.gz` from the release, verifies it against `SHA256SUMS-light` and runs `--version`. Proof (a shared build host, 2026-12-05): `AHTO_LIGHT=1 scripts/build.sh linux/amd64 windows/amd64` writes `ahto-light-linux-amd64.tar.gz`, `ahto-light-windows-amd64.zip` and `SHA256SUMS-light`, equal to what the workflow globs; `docker build -f deploy/docker/Dockerfile.query-service` builds with entrypoint `ahto query-service` and port 8815; actionlint finds nothing new (its one finding, the `$/` reusable-workflow path, is older). Not proven: the workflow runs on the next tag only.
- 2026-12-05, #883 and #884 release names and package visibility: asked: write the release asset names once, and make sure the first push of `ghcr.io/inorbithr/ahto-query-service` ends up public and linked to the repository. Found: `scripts/assets.txt` held the full names, while `build.sh` rebuilt the light prefix and sums names by hand, release.yml repeated the light globs in `light`, `publish` and `light-gate`, and the full-versus-light split lived inline in `publish`. Decided: `assets.txt` (and its verbatim copy in `get.sh`) gains `light_prefix`, `sums_name` and `light_sums_name` as plain literals (the file allows no substitution; `src/upgrade/assets_test.go` pins `light_prefix` to `asset_prefix` plus `-light`); `build.sh`, `verify-release.sh`, the `light` job and `light-gate` read them; the split moves into `scripts/release-sums.sh`, which `publish` runs. No asset is renamed. Proof: `scripts/release-sums-test.sh` (in `release:test`) replays the publish code as it was and checks the new script writes byte-identical `SHA256SUMS` and `SHA256SUMS-light` on a fake dist dir, and none for a failed light job. #884: the workflow token cannot set a package public, and the link to the repository comes from the `org.opencontainers.image.source` label that `deploy/docker/Dockerfile` already sets (the query-service image inherits it), so the fix is a monitor: the new `image-probe` job pulls both images by digest with no login and checks the label, and fails with the package name when either is wrong. The one-time switch to public stays an org-settings step for the owner.

### 2026-12-04: #696 Terraform module built

What was built: `deploy/terraform/` with `modules/server` (provider-agnostic inputs, validated; the
cloud-init text; no cloud resource), `providers/hetzner` (server, firewall 22/80/443 as ufw in
`scripts/demo-server.sh`, SSH key) and `examples/hetzner`. Outputs: `address`, `user`,
`ansible_inventory`. `deploy/README.md` holds the rules and how to add a helper;
`scripts/deploy-check.sh` and the `deploy:terraform` mise task run fmt, `init -backend=false`,
validate and tflint on every directory; `ci/checks.json` runs it.

Decisions and why:
- A Terraform module cannot be provider-agnostic in resources, so the shared part is the inputs,
  the cloud-init and the output contract, and each provider is a directory that follows it. A new
  provider is one new directory plus an example.
- Pinned on 2026-12-04: Terraform 1.17.3, hcloud provider 1.71.0 (registry), tflint 0.66.0.
  The lock file is committed for the example only.
- Default server type `cx43` (16 GB) because the demo unit allows `MemoryMax=10G`. No Hetzner data
  source is used, so a plan needs no account.
- cloud-init does the minimum (python3, a key, optionally the APT package); the Ansible role
  (#697) does the setup, so the script's steps are written once.
- Tools are pinned on the mise task, not in `[tools]`, so `mise install` stays light.

Proof (2026-12-04, Terraform 1.17.3, no cloud touched): `terraform fmt -check`, `init -backend=false`
and `validate` pass on all three directories; `terraform plan -refresh=false` with a dummy
64-character token shows 3 to add (server, firewall with ports 22, 80, 443, key); both bootstrap
modes render valid cloud-init. Not proven: tflint (its install failed in this session on a
signature check; CI runs it), a real apply and destroy.

### 2026-12-04: #705 log rotation and #706 --status
Asked: cap the `serve -b` log (#705) and add `serve --status` (#706). Both change `cli/serve_background.go`, so one PR.
Found: the log was opened append-only with no limit; `--stop` held the only pid-file lookup inline.
Decided: at each `-b` start, a log over 10 MiB moves to `serve-<port>.log.1` (one old file, replaced each time); no new dependency, no rotation while the server runs. `--status` shares one helper with `--stop` (`liveServeRecord`), prints PID, address, uptime (the age of the pid file, written at start) and lake, and returns the same "no background server" error (exit 1) when none.
Built: `rotateServeLog`, `serveStatus`, the `--status` flag, tests in `cli/serve_background_test.go`, docs in `docs/getting-started.md` and `docs/commands.md`.

### 2026-12-04: #697 Ansible role built

What was built: `deploy/ansible/` with the role `ahto` (user, `/etc/ahto/ahto.yaml`, units and
timers, Caddy, ufw), `playbooks/ahto.yml`, a README (variables, how to keep the role and the
script in step, how to add a variable, a role or a playbook), `scripts/deploy-check.sh ansible`
(yamllint, ansible-lint production profile, syntax check, drift check) and
`scripts/deploy-check.sh ansible-docker` (container converge). `mise run deploy:ansible` and a
`ci/checks.json` entry run the first. `scripts/demo-server.sh` got a header comment only; its
behaviour is unchanged.

Decisions and why:
- The script stays the source of truth. The templates were extracted verbatim from its heredocs
  and parameterised only for memory, cpu weight and the Caddy domain. The drift check compares
  units and Caddyfile byte for byte and `ahto.yaml` as parsed YAML.
- `tasks/render.yml` holds the three template tasks and uses an `ahto_root` prefix (empty on a
  server), so the drift check renders the real tasks into a scratch directory.
- `ahto.yaml` is layered: base, then the read-only `rpcs.deny`, then `ahto_config_overrides`.
- Binary source is one variable: `existing` (what `scripts/deploy.sh` leaves), `apt`
  (`deb822_repository`, the older `apt_repository` is deprecated), `release` (SHA256SUMS checked)
  or `path`.
- Pinned on 2026-12-04: ansible-core 2.22.1, ansible-lint 26.11.1, yamllint 1.38.0,
  community.general 14.1.0.
- 2026-12-29: community.general comes from its own repository, by the commit of 14.1.0, with
  `--no-deps`. galaxy.ansible.com had answered 503 for hours, and every change to the role waited for it.
  The role check passed while Galaxy was down. The one dependency left out is for inventory plugins.
  Diagram: art-12cad6cce3e371c9f71f (artifacts/diagrams/where-the-deploy-check-gets-its-ansible-collection.json)
- Finding: the script's Caddyfile needs a newer Caddy than Ubuntu 24.04's package (2.6.2 fails
  `caddy validate` on `handle_errors`). The container check uses the vendor repository (2.11.9).

Proof (2026-12-04, no cloud touched): the drift check passes, and fails by file name when a
timer template or a config key is changed. In one Ubuntu 24.04 container with systemd and a stub
binary: first converge ok, second run `changed=0`, `--check --diff` `changed=0`, `/healthz` 200
directly and through Caddy at `/api/healthz`, services and timers active, ufw with OpenSSH, 80
and 443, ownership and modes as the script sets them; a run with other values changed the config
and unit as expected. Not proven: the `apt` and `release` binary sources against real servers, a
real host, the real ahto binary. The PRD row mentions molecule; the proof is a one-off docker
script instead, and molecule is a follow-up. Update 2026-12-05 (#721): the script runs in CI
(`ansible-converge.yml`) and as `mise run deploy:converge`; molecule is not used (see the
demo-server study).

### 2026-12-04: #723 Caddy repository variable in the role

Asked (issue #723): the role installed the distro Caddy, which fails `caddy validate` on the
script's Caddyfile (`handle_errors`, Ubuntu 24.04 ships 2.6.2).

Built: `ahto_caddy_repo` (default `false`), `ahto_caddy_repo_url` and `ahto_caddy_repo_key_url`.
When true, a `deb822_repository` task (signed key, `install_python_debian`) adds the vendor's APT
repository before the packages are installed. Default is off so the demo host's behaviour is
unchanged. The container check no longer installs Caddy by hand: it passes
`-e ahto_caddy_repo=true`, so the converge now covers the task (the hand-written repository lines
in `scripts/deploy-check.sh` were a second implementation of the same thing and are gone). The
container's `ansible-core` is pinned to 2.21.7: 2.22.1 is the latest release but pip finds no 2.22
for the Python 3.12 of Ubuntu 24.04 (checked 2026-12-04), so 2.21.7 is the latest that installs.

Finding while proving it (2026-12-04): the first container run failed. The role's package task
keeps the apt index for an hour (`cache_valid_time`), so a repository added in the same run was
never read and apt installed Ubuntu's 2.6.2. The role now runs `apt update_cache` right after the
repository changes. Proof: in one Ubuntu 24.04 container the converge installs Caddy 2.11.9,
`/api/healthz` answers through it, the second run and `--check` report `changed=0`; yamllint,
ansible-lint (production profile), the syntax check and the drift check pass. The checks ran with
the pinned versions from pip because `mise run deploy:ansible` could not install `uv` on this
machine today (sigstore TUF fetch failed); CI runs the mise task. The converge failure output is
now printed (it was hidden). Not proven: the task on a real server, a non-arm64 container (this
run was arm64; the vendor repository serves amd64 too).

### 2026-12-04: #721 converge in CI

Asked: a molecule or CI converge for the Ansible role, preferring the existing
`scripts/deploy-check.sh ansible-docker` if cheaper. Decided: run that script, not molecule.
Molecule would add a config, a driver and a pinned dependency to reach the same one converge the
script already does (container, stub binary, healthz, idempotence, check mode). `ci.yml` runs
inside the CI image, which has no docker, so the converge is a workflow of its own,
`.github/workflows/ansible-converge.yml`, modelled on `tla.yml`: path-filtered (role, script,
demo script), not a required check, same pinned action commits. Lint and the drift check stay in
`ci/checks.json` (`deploy:ansible`). Built: the workflow, and the "not in CI" wording in the
script header and the role README is corrected. Proof: the script ran green locally (see #723);
the workflow's first run is on the PR. Not proven: a run on the hosted runner before the PR ran.

### 2026-12-05: #722 decided and built (the script runs the role)

Asked: make `scripts/demo-server.sh` call the role or remove it, so one description of a demo
server exists. The 2026-12-04 stop left four open choices; the owner's answers, with the reason:

1. **No new software on the public demo host.** The role runs from the operator machine:
   `ansible-playbook` over ssh. The host needs ssh and python3 only. Why: ansible-core from apt
   is old, pip or a venv adds a toolchain to a public host, and `-c local` on the host was the
   only alternative.
2. **Caddy source: unchanged.** `ahto_caddy_repo` stays `false` (the demo host already has a
   Caddy that accepts `handle_errors`); the wrapper passes nothing, so the package source does
   not change. A fresh Ubuntu 24.04 host needs `-e ahto_caddy_repo=true`, passed through the
   wrapper (`scripts/demo-server.sh root@host -e ahto_caddy_repo=true`); the container converge
   runs that way.
3. **Script or no script: a thin wrapper.** It is about 20 lines (inventory from `user@host`,
   `DOMAIN` as `ahto_domain`, extra arguments to ansible-playbook such as `--check --diff`).
   Removing it would have edited about 30 references (docs, atlas, terraform text, the
   documented one command); the wrapper keeps them true. It is the smaller change.
4. **ufw and the packages belong in the role.** They already are (`ahto_manage_firewall`,
   `ahto_packages`); a host that manages them elsewhere turns them off.

Built: the wrapper; the drift check (`ansible_drift` in `scripts/deploy-check.sh`),
`tests/render.yml` and the `ahto_root` prefix that only they used are gone; the role's comments
and `deploy/ansible/README.md` say the role is the source of truth. The role's own checks stay:
yamllint, ansible-lint, syntax check and the container converge of #769.

Proof that the demo does not change (2026-12-05, on the build host). The previous script was run
with every command stubbed and its `/etc` paths redirected, and the role's templates were
rendered with the demo's variables (no domain, and `ahto_domain=demo.example.org`). Result: 14
files each time, the same set. The 12 unit and timer files and the Caddyfile are byte-identical
for both domains; `ahto.yaml` is identical as parsed YAML. The role also writes a one-line
"Managed by Ansible" header and loses the script's comments in `ahto.yaml`; no value differs.
Steps that are not files, compared by reading: the user, the groups, the directories and modes
(`/var/lib/ahto/lake`, `/var/lib/ahto-speed`, `/srv/ahto-site/speed`, the 0700 publish home,
`g+rx` on `/var/lib/ahto`, `g+rX` on the lake), the three ufw rules and `ufw enable`, the
timers enabled (advisories, speed, bundle; apt-probe and self-review stay off), `caddy validate`
and caddy enabled all match. Two differences, both safe: the script restarted ahto and reloaded
caddy on every run, the role does so when a file changes (one restart on the first run, because
the `ahto.yaml` header differs); and the role refreshes the apt index (cache valid for an hour).
Nothing was run against the real demo host.

Not proven live: a run of the wrapper against the demo host. First run: use
`--check --diff` and read the diff before the real run.

### 2026-12-04: #722 held for a decision

Asked: make `scripts/demo-server.sh` call the role. Found: the issue does not settle whether the
demo host gets ansible-core, which Caddy source the demo uses, whether the script stays as a
wrapper, or whether ufw belongs in the role. Decided: stop and report, change nothing; the
questions are on the issue (comment of 2026-12-04). Cheapest path once decided: a wrapper that
runs `ansible-playbook -c local` with the demo's variables, then delete the heredocs and the drift
check, proven by the container converge and a diff of rendered files.

Helm P2P port (issue 738, 2026-12-04). Asked: the chart could not expose the P2P port or join a
network. Found: the Deployment had only the `http` port and the one Service was the gateway's.
Decided: a separate `<fullname>-p2p` Service (own type and annotations) so the gateway Service
stays ClusterIP; `p2p.enabled` opens TCP and UDP `p2p.port`; listen and announce stay in
`config.p2p` (one place for config, no second copy in values); joining is `ahto p2p join` in the
pod plus a restart, documented in the chart README. Built: values, schema, templates,
`ci/p2p-values.yaml` (picked up by `mise run helm:check`). Proof: helm lint and template with
the default values and the new values file. Not proven: a cluster, a LoadBalancer with both
protocols, a real join from an invite in a pod.

## Helm lint, template and a kind smoke in CI, 2026-12-04 (#711)

**Asked.** A CI job for deploy/helm/ahto: `mise run helm:check`, then a kind install with the #698 image, wait ready, query /healthz, `helm test`, upgrade, uninstall.

**Found.**
- `helm:check` existed as a mise task (#713) but no check in ci/checks.json ran it, so CI did not lint or render the chart.
- The #698 container image is built by the `image` job of release.yml from the release archives. The v0.1.8 release run has no such job and the ghcr package is not pullable anonymously (checked 2026-12-04), so a CI job cannot count on pulling it.
- Latest releases read 2026-12-04: kind v0.33.0, kubectl v1.37.3, helm v4.3.2 (already pinned), jdx/mise-action v5.5.0, actions/checkout v7.0.1.

**Decided.**
- Lint and template run as the `helm:check` entry of ci/checks.json, in the image job (helm is in `[tools]`, so the image carries it). The loop moved from the mise task into `scripts/deploy-check.sh helm`, next to the terraform and ansible modes; the task calls it.
- The kind smoke is a script mode, `scripts/deploy-check.sh helm-kind` (task `helm:kind`, kind and kubectl pinned on the task). It builds the image from deploy/docker/Dockerfile's `release` target over the latest release's Linux archive, checked against that release's SHA256SUMS, so no registry or secret is needed. It reaches /healthz through the API server's service proxy, so no port-forward is left behind.
- It runs in its own workflow, `.github/workflows/helm-kind.yml`, only when the chart, the Dockerfile, the script or the workflow change. It is not a required check. It does not run in the image job (no docker there) and never on a Mac.

**Built.** The two script modes, the `helm:kind` task, the `helm:check` check entry, the workflow, README lines.

**Proof (2026-12-04).** `mise run helm:check` passes on the Mac. `helm-kind` ran once on the dev server (docker, kind v0.33.0, kubectl v1.37.3, helm v4.3.2): install, /healthz through the Service, `helm test`, upgrade (revision 2), `helm test`, uninstall, claim kept; 2 m 24 s; the cluster, image and download were gone afterwards. It found a doc error: with release name `ahto` the Service and claim are named `ahto`, not `ahto-ahto`; the chart README was fixed.

**Not proven live.** The workflow itself on a GitHub runner (first run is the PR's own). The check entry in the CI image (the image must have been rebuilt since #713 added helm).
## Helm README install commands (issue 740, 2026-12-04)

Asked: the README's install block failed as written (a dogfood run on main 003127c4, chart
0.1.0).

Found: with the release named `ahto`, `ahto.fullname` in `templates/_helpers.tpl` is `ahto`
(the release name contains the chart name), so the Service is `svc/ahto`, not `svc/ahto-ahto`,
and the claim is `ahto`. `.github/workflows/release.yml` tags the image `${TAG#v}`, so the tag
has no `v`. No release had pushed an image, so the default tag (`appVersion` `latest`) cannot
pull. `helm template ahto deploy/helm/ahto` confirms every object is named `ahto`.

Decided: fix the commands, explain the naming rule in one paragraph, and add the local-build
path (`docker build`, `k3d image import` or `kind load docker-image`, `image.repository`,
`image.tag`, `image.pullPolicy=Never`). No template change.

Built: `deploy/helm/ahto/README.md`. `helm lint` and `helm template` pass. Not run: a cluster.

- 2026-12-04, #701 `ahto query-service` (item 4, step one of ahto-light): built `src/queryservice` (an Arrow Flight SQL server over the lake) and `cli/queryservice.go`. It reuses `query.OpenLakes`, `engine.LockDown` and `engine.SelectArrow` (the read-only check, the shadow, email hiding and the row limit are the gateway's, not a copy), the manifest poll of `source.refresh` (`source.PollInterval`, the same lake id and sequence test), `source.StatusOf` (the gateway's error to gRPC code map, now exported) and `loopback.Addr`. Auth is a bearer token compared in constant time, required on any non-loopback address; TLS by `--tls-cert` and `--tls-key` or a proxy. The image is `deploy/docker/Dockerfile.query-service` on top of the #709 image (same binary, same non-root user, same architectures); the Helm chart has an optional `queryService` Deployment and Service with its own pod labels. Proof: `cli/queryservice_test.go` starts it on a free port and a Go Flight SQL client gets the rows `ahto query sql -o csv` prints for a fixed set of statements; writes, multi statements, a missing table, a missing and a wrong token are refused; a new crawl shows within the poll; TLS and the health check in `src/queryservice`. Not built here: the worker process of `source/isolate.go` (operating-system time and memory caps per query) is not applied, so step one runs the engine in the service process with the engine's own limits (follow-up); publishing the image needs a `.github/` change (follow-up); the `ahto_light` client is #702. Numbers of the spike are in the PR.

- 2026-12-04, #702 ahto-light (item 4, step two): a build with the tag `ahto_light` has no cgo and no duckdb-go and reaches DuckDB through `ahto query-service`. Found first: the engine's API leaks driver types (`*sql.Rows`, the duckdb connector), so a stub of the adapter was not possible; the light build is its own small package, `src/light`, and an entrypoint `entrypoint/main_light.go`, and the default build is unchanged except for the build tag on `entrypoint/main.go` and its test. What the wire API allows is read-only SELECT, so the light build has `query sql`, `query file`, `serve` and `version`; every other command needs the lake in process and stays in the full build (follow-ups name the typed actions a later service version would need). `src/light` holds the narrow interfaces (`Selector`, `ArrowSelector`; `*query.Engine` satisfies both, checked by a test), the Flight SQL client (`light.Client`, the arrow-go `flightsql` client, bearer token, optional TLS and CA), the SourceService with `RunQuery` and `StreamQuery` over a `Selector` (so `source_run_query` and the Arrow route `/arrow/v1/<repo>/query` answer as in the full build, and the gateway of a light build allows only those rpcs plus the base service), and the command line. Reused, not copied: `protocol.New` and `ServeListener`, `records.Write`, the arrow-go client, `arrow.WriteIPC` and `arrow.ContentType`. Unified: the select row limits and timeouts (`query.SelectArgs` and its constants) moved to the pure package `src/internal/selectlimits`, which both the engine and the light service call; the bearer token reader of the query service moved to `light.Token`, which `cli/queryservice.go` now calls. Proof (a Linux test host, 2026-12-04): `go list -deps -tags ahto_light ./entrypoint` and `go version -m` show no duckdb module; `CGO_ENABLED=0` builds for linux amd64 and arm64, darwin amd64 and arm64 and windows amd64; sizes and start-up are in the PR; a light binary answers `query sql` and an MCP `tools/call source_run_query` against a running `ahto query-service` on a test lake, with the same rows as the full binary; a DROP and a missing token are refused with the service's codes. `cli/light_test.go` proves the same in the default build. Not built here: the typed actions for holders, heads and the stores, a CI job for the light build (needs `.github/`, follow-up), release archives and an image of the light build, per-query worker caps on the service (#701 follow-up). Study 0052 has the design note.

## Helm chart install proof on kind, with a crawl, 2026-12-04 (#712)

**Asked.** Install proof of `deploy/helm/ahto` on kind: install, wait ready, /healthz, `helm test`, upgrade, uninstall. Check that the read-only root filesystem and the `/tmp` emptyDir are enough for a crawl.

**Found.** #711 already added the repeatable proof (`scripts/deploy-check.sh helm-kind`, task `helm:kind`), so no second script was made. It had no crawl step. Run on the dev server (not a Mac) with docker, kind v0.33.0, kubectl v1.37.3, helm v4.3.2. The image was built from `deploy/docker/Dockerfile`'s `release` target over the v0.1.8 Linux archive (checksum verified), loaded with `kind load docker-image`; no ghcr image was pulled, because the registry path is #716's work.

A first run with the crawl step found a chart bug. `kubectl exec deploy/ahto -- ahto crawl ...` (the command in `NOTES.txt`) does not read `/etc/ahto/ahto.yaml`, so it wrote the lake to the CLI default (`/data/share/ahto/lake`) while `ahto serve` reads `lake.dir` = `/data/lake`. The crawl succeeded but the gateway never saw it.

**Decided.** Set `AHTO_CONFIG=/etc/ahto/ahto.yaml` in the container (`ahto --help` documents the variable), so every `ahto` process in the pod uses the same config as the gateway. One env entry in the Deployment; `extraEnv` is appended after it. The `NOTES.txt` command stays as it is.

**Built.** The env entry in `templates/deployment.yaml`; a `crawl_check` step in `helm-kind` (crawl a small public repo in the pod, then `ahto query sql "select count(*) from commits"`, then the restart count). `AHTO_CRAWL_URL` overrides the repo.

**Proof (2026-12-04, trimmed).**

```
== install        STATUS: deployed, REVISION: 1  (--wait 5m)
/healthz answers through the Service
helm test ahto-test: Phase Succeeded
== crawl in the pod (read-only root, /tmp emptyDir)
config loaded config_paths=["/etc/ahto/ahto.yaml"]
fetch, 171 objects, 36 commits, 84 trees, parse stage done
REPOSITORY                         STATUS     REFS  COMMITS  TREES  BLOBS
github.com/inorbithr/homebrew-tap  published  1     36       84     51
ahto query sql: commits = 36
0 restarts
== upgrade        REVISION: 2, /healthz answers, helm test Succeeded
== uninstall      the data claim was kept (resource policy), as documented
total 1m31s; cluster, image, download removed
```

The root filesystem is read-only and `/tmp` is an emptyDir, and the crawl (git fetch into the mirror, diff, parse, publish) needed nothing else: no write error, no restart. Everything ahto writes is under `/data` (HOME, XDG dirs) and `/tmp`. The crawl was small (36 commits); a big crawl may need more `/tmp` space (git scratch), so `resources` and a size limit on the `tmp` volume are for the operator to tune.

**Review fix (same day).** The first crawl check could not catch the bug: two CLI execs both fall back to the same default lake. `crawl_check` now judges from the gateway side: `/data/lake/manifest/current` must exist in the pod, the CLI default lake (`/data/share/ahto/lake`) must not, the commit count must be above 0 and the restart count 0. `extraEnv` may set `AHTO_CONFIG` itself (the chart then renders no default, so no duplicate key); `ci/extra-env-values.yaml` covers it and `helm:check` greps the rendered Deployment for exactly one `AHTO_CONFIG`. Re-run on the dev server: install, healthz, helm test, crawl (36 commits in the served lake, 0 restarts), upgrade, uninstall all passed. `helm-kind` needs pod egress to GitHub (the crawl clones over https).

**Not proven live.** A pull from ghcr (no image yet, #716). A large repository crawl. k3d (kind only).

**helm-kind finds the release without the API (#1353, 2026-12-09).** Asked: the `smoke` check failed with `curl: (22) ... 403` on a docs-only commit (run 48269075369). Found: `helm_kind` read the latest tag from `api.github.com/repos/inorbithr/ahto/releases/latest`, unauthenticated; GitHub limits that per runner IP (60 an hour, shared by every job on the runner). Decided: no token and no retry. The tag is read from the redirect of `https://github.com/inorbithr/ahto/releases/latest` (a web URL, not the REST API, so no API limit), and the downloads stay on the plain `releases/download/<tag>/` URLs. `AHTO_RELEASE` still overrides. Built: `latest_tag` in `scripts/deploy-check.sh`; no workflow change.

**Release-build decisions (2026-12-10 and 2026-12-11).**
- Go 1.27.5 and golang.org/x/net v0.65.0 (#1477, 2026-12-11): the vuln step failed on GO-2026-7052 (x/net and the standard library of go1.27.4); the same run listed GO-2026-7051 (stdlib and x/net) and other stdlib findings, all fixed in go1.27.5, so one bump clears them.
- mimalloc v2 with the Go 1.27.5 build image (#1484, 2026-12-11): the image's `mimalloc-dev` became mimalloc v3, whose option prefix the link guard does not find; the build pins `mimalloc2-dev` (details in ADR 0008).
- The tap formula states its version only for a pre-release (this PR, 2026-12-11): the line added for #1436 (#1437) made the v0.2.3 tap PR fail `brew style` and `brew audit` (details in ADR 0008).

## Licence texts in every release 2026-12-24

Asked: each release, full and light, brings the licence texts of the third-party parts inside it, and a missing text stops the release. Built: `THIRD_PARTY_LICENSES.txt`, made per built program, beside `LICENSE` and `NOTICE` in the archives, the MSI, the `.deb`, the Homebrew install and the container images. The light build's file lists its own 37 modules (linux/amd64), with no grammars and no npm packages. Findings, decisions, measurements and what is not proven: [RFC 0054](../rfc/0054-how-ahto-installs-updates-runs-as-a-service-and-is-signed-on.md).

Diagram: art-9724075609bcc5f77820 (artifacts/diagrams/third-party-licence-texts-in-releases.json)
