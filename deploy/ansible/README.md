# deploy/ansible

The `ahto` role sets a server up: the `ahto` user, the config at `/etc/ahto/ahto.yaml`, the
systemd units and timers, Caddy and ufw. The defaults equal the read-only demo. Running it twice
changes nothing.

The role is the one description of what a demo server runs. `scripts/demo-server.sh <user@host>`
is a thin wrapper that runs it from your machine over ssh (`DOMAIN=...` sets `ahto_domain`; several names separated by commas set `ahto_domains`).
Nothing is installed on the server for it; it needs ssh and python3 only.

```
playbooks/ahto.yml            hosts: ahto, role: ahto
roles/ahto/defaults/          every variable, with the demo values
roles/ahto/tasks/             main (order), binary, users, render (the templates)
roles/ahto/templates/         units, timers, Caddyfile, ahto.yaml
tests/stub-ahto.py            a stand-in binary that answers /healthz (used by the container check)
inventory.example.ini         placeholder host; keep your real inventory out of git
```

## Use it

```sh
cd deploy/ansible
ansible-galaxy collection install -r requirements.yml
cp inventory.example.ini inventory.ini      # your host; git ignores this file
ansible-playbook -i inventory.ini playbooks/ahto.yml -e ahto_domain=demo.example.org
```

`deploy/terraform` can write the inventory (`terraform output -raw ansible_inventory`).
Add `--check --diff` to see what would change.

The default `ahto_binary_source` is `existing`: the role expects the binary that
`scripts/deploy.sh` leaves on the server. On a fresh server, such as one `deploy/terraform`
just made, set it to `apt`, `release` or `path`, for example `-e ahto_binary_source=apt`.

## Variables

All are in `roles/ahto/defaults/main.yml`.

| Name | Default | Meaning |
| --- | --- | --- |
| `ahto_domain` | empty | Caddy serves this name with a certificate on 443; empty means plain `:80` |
| `ahto_domains` | `[]` | more names for the same site; with `ahto_domain` they are listed on the one Caddy site block (each gets its own certificate, the same routes), and a name given twice is listed once |
| `ahto_listen` | `127.0.0.1:8080` | where ahto listens; only Caddy reaches it |
| `ahto_read_only` | `true` | denies every rpc in `ahto_rpcs_deny` (adding and removing repositories, syncs) |
| `ahto_rpcs_deny` | the demo's list | rpcs denied when read-only |
| `ahto_memory_max`, `ahto_cpu_weight`, `ahto_query_memory` | `10G`, `50`, `4GB` | limits of `ahto.service` and DuckDB |
| `ahto_advisories_memory_max`, `ahto_speed_memory_max`, `ahto_bundle_memory_max` | `3G`, `5G`, `3G` | limits of the timer jobs |
| `ahto_monitors`, `ahto_monitors_allow_private` | the demo's five checks, `true` | the `monitors:` section of `ahto.yaml`; `[]` for none (no section); `private: true` on an item reaches a loopback target |
| `ahto_config_overrides` | `{}` | merged over `ahto_config_base` (nested dicts merge, lists are replaced) |
| `ahto_binary_source` | `existing` | `existing` (already at `ahto_bin`), `apt`, `release` or `path` |
| `ahto_version`, `ahto_release_url` | `latest`, GitHub releases | for `release`; the archive is checked against `SHA256SUMS` |
| `ahto_binary_path` | empty | for `path`: a file on the machine running Ansible |
| `ahto_apt_url` | `https://lake.ahto.dev/apt` | for `apt` |
| `ahto_timers_enabled` | advisories, speed, bundle, health-probe | which timers run; `ahto-health-probe.timer` (every 5 min) runs `scripts/health-probe.sh` and alerts through `ahto-failed@` |
| `ahto_bench_enabled` | `false` | the nightly agent benchmark timer (`ahto-bench.timer`, 04:30 UTC, after speed); the unit is always written, the timer runs only when `true` |
| `ahto_bench_claude_bin`, `ahto_bench_bin`, `ahto_bench_env_file` | `/usr/local/bin/claude`, `/usr/local/bin/bench`, `/etc/ahto/bench.env` | the service starts only when all three exist; the env file holds the claude CLI's credentials and is yours to create |
| `ahto_bench_max_usd`, `ahto_bench_seeds`, `ahto_bench_parallel`, `ahto_bench_only` | `3.5`, `3`, `4`, `lookup,cross_repo` | the bench's dollar cap per night, seeds, runs at once and task families |
| `ahto_bench_max_age_min` | `2160` | `ahto-bench-fresh.timer` (every 6 h, on with the bench timer) fails, and so alerts through `ahto-failed@`, when `bench/latest.json` is older than this many minutes |
| `ahto_bench_memory_max`, `ahto_bench_lake`, `ahto_bench_mcp` | `3G`, the demo's lake, the demo's MCP | limit and inputs of the bench job |
| `ahto_caddy_repo`, `ahto_caddy_repo_url`, `ahto_caddy_repo_key_url` | `false`, the vendor's repository | `true` adds the vendor's Caddy APT repository (signed key) before `caddy` is installed |
| `ahto_manage_packages`, `_caddy`, `_firewall`, `_services` | `true` | turn a part off when something else owns it |

Secrets are never in the role. Environment files (`/etc/ahto/publish.env` for the bundle job,
`/etc/ahto/alert.env`, optional, for failure alerts) are yours to create on the host.

## Change what a server runs

Edit the unit, the Caddyfile or the config in `roles/ahto/templates/` (or a variable in
`defaults/main.yml`). Run `mise run deploy:ansible` and the container converge below, then
`scripts/demo-server.sh <user@host> --check --diff` to see what the change does to a host.

## Add a variable

1. Add it to `roles/ahto/defaults/main.yml` with a comment and the demo value.
2. Use it in a template or task. A default must keep the demo as it runs; set a different value
   for another host with `-e`.
3. Add a row to the table above.

## Add a role or a playbook

Make `roles/<name>/` with `defaults`, `tasks`, `handlers`, `meta` and a playbook in `playbooks/`.
`mise run deploy:ansible` lints everything under `playbooks`, `roles` and `tests` (yamllint and
ansible-lint, production profile), so there is nothing to register. Pin any new collection in
`requirements.yml` to the latest release that day.

## Checks

- `mise run deploy:ansible`: yamllint, ansible-lint and the syntax check. Needs no
  server and no network beyond installing the pinned tools. CI runs it.
- `mise run deploy:converge` (`scripts/deploy-check.sh ansible-docker`): converges the role in one throwaway Ubuntu 24.04
  container with systemd (a stub binary, no real ahto), checks `/api/healthz` through Caddy, a
  second run with `changed=0` and `--check` with no change, then removes the container. Needs
  docker and network. CI runs it in `.github/workflows/ansible-converge.yml` (path-filtered,
  not a required check; ci.yml's image has no docker).

Caddy: the Caddyfile uses `handle_errors`, so it needs a recent Caddy. Ubuntu 24.04's package
(2.6.2) rejects it. Set `ahto_caddy_repo: true` and the role adds the vendor's APT repository
before it installs `caddy` (the container check does this, so it covers the task).
