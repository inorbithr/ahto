# deploy/ansible

The `ahto` role sets a server up: the `ahto` user, the config at `/etc/ahto/ahto.yaml`, the
systemd units and timers, Caddy and ufw. The defaults equal the read-only demo. Running it twice
changes nothing.

The role is the one description of what a demo server runs. `scripts/demo-server.sh <user@host>`
is a thin wrapper that runs it from your machine over ssh (`DOMAIN=...` sets `ahto_domain`).
Nothing is installed on the server for it; it needs ssh and python3 only.

```
playbooks/ahto.yml            hosts: ahto, role: ahto
roles/ahto/defaults/          every variable, with the demo values
roles/ahto/tasks/             main (order), binary, users, render (the templates)
roles/ahto/templates/         units, timers, Caddyfile, ahto.yaml
tests/render-caddy.yml          renders the Caddyfile, asserts Caddy sets the client address itself (study 0123)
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
| `ahto_monitors`, `ahto_monitors_allow_private` | the demo's four checks, `true` | the `monitors:` section of `ahto.yaml`; `[]` for none (no section); `private: true` on an item reaches a loopback target |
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
| `ahto_p2p_relay`, `ahto_p2p_network` | `{}`, `{}` | the p2p relay section of `ahto.yaml` and the host's own network keys (below); empty: no `p2p:` section |
| `ahto_ufw_extra` | `[]` | ports ufw opens besides SSH, 80 and 443: items `{port, proto}`, plain `allow`; used when `ahto_manage_firewall` is `true` |
| `ahto_manage_packages`, `_caddy`, `_firewall`, `_services` | `true` | turn a part off when something else owns it |

### A p2p relay node

`vars/demo-relay.yml` holds what is the same on every relay host: `ahto_ufw_extra` (4100 on tcp and udp)
and `ahto_p2p_relay` (the `p2p:` settings of `docs/p2p.md`, "A demo organization", step 3, with the one
network's `listen`). What belongs to one host stays outside the repo, in a second extra-vars file that
sets only `ahto_p2p_network`, which the role merges into that network. The operator keeps that file at a path
of their choosing outside the repo (below, `<host file>` is `~/<private dir>/demo-relay-host.yml`). It holds only
the network id, the CA public key and the announce addresses, no secrets. Rebuilding the host means running
`demo-server.sh` again with both files.

```yaml
# <host file>
ahto_p2p_network:
  id: demo
  ca: ed25519:...
  announce: ["/ip4/203.0.113.10/udp/4100/quic-v1", "/ip4/203.0.113.10/tcp/4100"]
```

```bash
DOMAIN=<the demo domain> scripts/demo-server.sh root@<host> -e @vars/demo-relay.yml -e @<host file>
```

A host that was set up another way (its `ahto.yaml` has hand-tuned values the template lacks) gets only the relay with
the tag `ahto_relay`; a normal run skips it:

```bash
DOMAIN=<the demo domain> scripts/demo-server.sh root@<host> -e @vars/demo-relay.yml -e @<host file> --tags ahto_relay
```

It first makes the node's key for the network, once, with `ahto p2p init --network <id>` as the `ahto` user (the
unit's own user and environment, so the key lands where the service looks; the task is skipped when the key file
exists) and prints the node's peer ID in the run output: give it to the CA owner, who admits it (`docs/p2p.md`,
"A demo organization", step 2). ahto does not start p2p on a network it has no key for. The run never prints the
key. It opens 4100 in ufw, backs up `/etc/ahto/ahto.yaml`, adds or updates one marked `p2p:` block at the end of it
(every other line stays byte for byte), checks (on the controller) that the file parses and has one top-level `p2p:`, restarts
ahto only if the file changed and waits for `/healthz` (`ahto_relay_health_retries` x `ahto_relay_health_delay`).
If ahto does not answer, the backup is put back, ahto is restarted and the run fails. A hand-written top-level `p2p:`
key outside the block is refused. `tests/relay-only.yml` checks this on a scratch file.

A new relay node takes two runs, because a node with an empty log refuses every peer and a log cannot be
published to it until it lists the node:

1. Run 1 (the command above) makes the key, prints the peer ID and turns p2p on. ahto starts with a key and
   no log; it refuses peers.
2. The network's CA owner admits the ID: `ahto p2p admit ... --role relay --role bootstrap`.
3. Export `<id>.members` from the CA machine (the CA-signed log; public data, no secret).
4. Run 2 with `-e ahto_relay_members_file=<path to <id>.members>` added. The file is copied as the `ahto` user,
   mode 0640, next to the key, and ahto restarts if it changed. It is backed up and, like the config, put back if
   `/healthz` does not answer.

`demo-server.sh` changes into `deploy/ansible` before it runs ansible, so the repo's file is `@vars/demo-relay.yml`
(a `deploy/ansible/...` path would not be found) and the host file's path must be absolute.

`203.0.113.10` is a documentation address; use the host's own. Without `ahto_p2p_relay` the rendered
`ahto.yaml` has no `p2p:` section (`tests/render-p2p.yml` checks both cases; `mise run deploy:ansible` runs it).
Do not set `ahto_config_overrides` in two `-e` files: the second replaces the first (extra-vars do not merge).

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
