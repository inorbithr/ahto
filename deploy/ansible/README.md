# deploy/ansible

The `ahto` role sets a server up the way `scripts/demo-server.sh` does: the `ahto` user, the
config at `/etc/ahto/ahto.yaml`, the systemd units and timers, Caddy and ufw. The defaults equal
the read-only demo. Running it twice changes nothing.

Source of truth: `scripts/demo-server.sh`. The role mirrors it; it does not replace it yet. The
script also says so in its header.

```
playbooks/ahto.yml            hosts: ahto, role: ahto
roles/ahto/defaults/          every variable, with the demo values
roles/ahto/tasks/             main (order), binary, users, render (the three templates)
roles/ahto/templates/         units, timers, Caddyfile, ahto.yaml, copied from the script
tests/render.yml              renders the templates into a scratch directory (used by the drift check)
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
| `ahto_listen` | `127.0.0.1:8080` | where ahto listens; only Caddy reaches it |
| `ahto_read_only` | `true` | denies every rpc in `ahto_rpcs_deny` (adding and removing repositories, syncs) |
| `ahto_rpcs_deny` | the demo's list | rpcs denied when read-only |
| `ahto_memory_max`, `ahto_cpu_weight`, `ahto_query_memory` | `10G`, `50`, `4GB` | limits of `ahto.service` and DuckDB |
| `ahto_advisories_memory_max`, `ahto_speed_memory_max`, `ahto_bundle_memory_max` | `3G`, `5G`, `3G` | limits of the timer jobs |
| `ahto_config_overrides` | `{}` | merged over `ahto_config_base` (nested dicts merge, lists are replaced) |
| `ahto_binary_source` | `existing` | `existing` (already at `ahto_bin`), `apt`, `release` or `path` |
| `ahto_version`, `ahto_release_url` | `latest`, GitHub releases | for `release`; the archive is checked against `SHA256SUMS` |
| `ahto_binary_path` | empty | for `path`: a file on the machine running Ansible |
| `ahto_apt_url` | `https://lake.ahto.dev/apt` | for `apt` |
| `ahto_timers_enabled` | advisories, speed, bundle | which timers run |
| `ahto_caddy_repo`, `ahto_caddy_repo_url`, `ahto_caddy_repo_key_url` | `false`, the vendor's repository | `true` adds the vendor's Caddy APT repository (signed key) before `caddy` is installed |
| `ahto_manage_packages`, `_caddy`, `_firewall`, `_services` | `true` | turn a part off when something else owns it |

Secrets are never in the role. Environment files (`/etc/ahto/publish.env` for the bundle job,
`/etc/ahto/alert.env`, optional, for failure alerts) are yours to create on the host.

## Keep the role and the script in step

`scripts/demo-server.sh` is the source of truth. After you change a unit, the Caddyfile or the
config in the script:

1. Copy the change into the matching file in `roles/ahto/templates/`. Parameterise only what a
   variable needs (memory, cpu weight, domain).
2. Run `mise run deploy:ansible`. Its drift check renders the role with the defaults (with and
   without a domain) and compares the units and the Caddyfile byte for byte with the script's
   text, and `ahto.yaml` as parsed YAML. A difference fails with the file name.

## Add a variable

1. Add it to `roles/ahto/defaults/main.yml` with a comment and the demo value.
2. Use it in a template or task. If the default changes what the script writes, the drift check
   fails until the script and the template agree.
3. Add a row to the table above.

## Add a role or a playbook

Make `roles/<name>/` with `defaults`, `tasks`, `handlers`, `meta` and a playbook in `playbooks/`.
`mise run deploy:ansible` lints everything under `playbooks`, `roles` and `tests` (yamllint and
ansible-lint, production profile), so there is nothing to register. Pin any new collection in
`requirements.yml` to the latest release that day.

## Checks

- `mise run deploy:ansible`: yamllint, ansible-lint, syntax check and the drift check. Needs no
  server and no network beyond installing the pinned tools. CI runs it.
- `scripts/deploy-check.sh ansible-docker`: converges the role in one throwaway Ubuntu 24.04
  container with systemd (a stub binary, no real ahto), checks `/api/healthz` through Caddy, a
  second run with `changed=0` and `--check` with no change, then removes the container. Needs
  docker and network. CI runs it in `.github/workflows/ansible-converge.yml` (path-filtered,
  not a required check; ci.yml's image has no docker).

Caddy: the Caddyfile uses `handle_errors`, so it needs a recent Caddy. Ubuntu 24.04's package
(2.6.2) rejects it. Set `ahto_caddy_repo: true` and the role adds the vendor's APT repository
before it installs `caddy` (the container check does this, so it covers the task).
