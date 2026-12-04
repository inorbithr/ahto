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
| 7 | #702 ahto-light build | no duckdb-go in `go list -deps`; same answers as full build on a real crawl; benchmark and MCP smoke against main |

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

- 2026-12-04, #699 Helm chart: `deploy/helm/ahto` built (Deployment with strategy Recreate and one replica, ConfigMap for `ahto.yaml`, PVC kept on uninstall, Service, optional Ingress, ServiceAccount, `helm test` pod, `values.schema.json`). Probes use the existing `/healthz` and `/readyz` (`src/protocol/http.go`), so no endpoint was added. Image, user (uid 10001), port, `/data` volume and entrypoint are read from the Docker issue's branch (`feat/docker-image`, `deploy/docker/Dockerfile`). Checked here with `mise run helm:check` (`helm lint` plus `helm template`, default and three `ci/*-values.yaml`); no cluster was started, so the install, upgrade and uninstall proof on kind or k3d and the CI job are follow-ups.
