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
ansible-galaxy collection install --no-deps -r requirements.yml   # needs git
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
| `ahto_service_description` | `ahto gateway` | the `Description=` of `ahto.service`; `vars/demo-relay.yml` sets `ahto gateway (read-only demo)` |
| `ahto_memory_max`, `ahto_cpu_weight`, `ahto_query_memory` | `10G`, `50`, `4GB` | limits of `ahto.service` and DuckDB |
| `ahto_advisories_memory_max`, `ahto_speed_memory_max`, `ahto_bundle_memory_max` | `3G`, `5G`, `3G` | limits of the timer jobs |
| `ahto_monitors`, `ahto_monitors_allow_private` | the demo's four checks, `true` | the `monitors:` section of `ahto.yaml`; `[]` for none (no section); `private: true` on an item reaches a loopback target |
| `ahto_config_overrides` | `{}` | merged over `ahto_config_base` (nested dicts merge, lists are replaced) |
| `ahto_binary_source` | `existing` | `existing` (already at `ahto_bin`), `apt`, `release` or `path` |
| `ahto_version`, `ahto_release_url` | `latest`, GitHub releases | for `release`; the archive is checked against `SHA256SUMS` |
| `ahto_binary_path` | empty | for `path`: a file on the machine running Ansible |
| `ahto_apt_url` | `https://lake.ahto.dev/apt` | for `apt` |
| `ahto_timers_enabled` | advisories, speed, bundle, health-probe | which timers run; `ahto-health-probe.timer` (every 5 min) runs `scripts/health-probe.sh` and alerts through `ahto-failed@`; the role installs both scripts in `/opt/ahto/src/scripts`, and `ahto-speed` is skipped on a host without the checkout |
| `ahto_bench_enabled` | `false` | the nightly agent benchmark timer (`ahto-bench.timer`, 04:30 UTC, after speed); the unit is always written, the timer runs only when `true` |
| `ahto_bench_claude_bin`, `ahto_bench_bin`, `ahto_bench_env_file` | `/usr/local/bin/claude`, `/usr/local/bin/bench`, `/etc/ahto/bench.env` | the service starts only when all three exist; the env file holds the claude CLI's credentials and is yours to create |
| `ahto_bench_max_usd`, `ahto_bench_seeds`, `ahto_bench_parallel`, `ahto_bench_only` | `3.5`, `3`, `4`, `lookup,cross_repo` | the bench's dollar cap per night, seeds, runs at once and task families |
| `ahto_bench_max_age_min` | `2160` | `ahto-bench-fresh.timer` (every 6 h, on with the bench timer) fails, and so alerts through `ahto-failed@`, when `bench/latest.json` is older than this many minutes |
| `ahto_bench_memory_max`, `ahto_bench_lake`, `ahto_bench_mcp` | `3G`, the demo's lake, the demo's MCP | limit and inputs of the bench job |
| `ahto_caddy_repo`, `ahto_caddy_repo_url`, `ahto_caddy_repo_key_url` | `false`, the vendor's repository | `true` adds the vendor's Caddy APT repository (signed key) before `caddy` is installed |
| `ahto_identity_shares`, `ahto_identity_tester`, `ahto_identity_network_id` | `[]` (required), 200/s burst 2000, `identity` | the identity-only run (tag `ahto_identity`, below) |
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

### Sign-in on an existing public host

A host whose `ahto.yaml` is hand tuned gets sign-in with one opt-in run, the tag `ahto_identity` (it carries `never`, so a
normal run and the relay run skip it). It follows the relay run's pattern: a backup first, an edit of managed blocks only,
a check on the controller, a restart, `/healthz`, and the old files back on any failure.

```bash
DOMAIN=<the demo domain> scripts/demo-server.sh root@<host> --tags ahto_identity \
  -e '{"ahto_identity_shares": ["github.com/acme/*"]}'
```

`ahto_identity_shares` is required (the run fails with no entry): the repository globs a tester may read, shared read-only
(`docs/p2p.md`, "Share"). `ahto_identity_tester` (default `requests` and `calls` 200 a second, burst 2000, ADR 0090),
`ahto_identity_network_id` (default `identity`) and `ahto_identity_listen` (loopback `4101`, never opened in ufw) can be
set the same way. In order, after copying `ahto.yaml` and the Caddyfile to `<file>.ahto_identity-<time>.bak`:

1. **Caddy.** `Caddyfile.j2` (with the trusted proxies and `header_up` of the client address) is rendered to a temp file,
   checked with `caddy validate`, installed, and caddy is reloaded. The rest of the role does not run.
2. **The node's own identity network**, with the ahto CLI as the `ahto` user (the unit's environment): `p2p init` for the node
   key and `p2p ca init` for the CA key and the log's first entry, each once and only when the key file is not there. The keys
   are made on the host and stay there; the run never copies, reads or prints one. A network of that id in `ahto.yaml` with
   another `ca` stops the run.
3. **`ahto.yaml`.** The network (`ca`, `authority: {member: true, voters: [<this node>]}`, `share`) goes into the managed
   `p2p:` block at the end of the file, which keeps every network the block already holds (the relay's), and
   `protocol.limits.tester` into a second managed block under `protocol:`. Every other byte stays as it was; the check
   compares the file without the two blocks to the original. The run requires `public: true`, `protocol.allow_remote: true`,
   a block-style `protocol:` with no `limits:` of its own yet (or one that already has `tester`), and no `p2p:` outside the
   relay's block; it refuses otherwise and edits nothing. `p2p ca init` then runs again to found the authority group.
4. **Restart and check.** ahto restarts only when something changed and the run waits for `/healthz`
   (`ahto_relay_health_retries` x `ahto_relay_health_delay`). Then, from the host, `GET /v1/identity/authority` must answer
   401 `unauthenticated` (with sign-in off the route does not exist, 404) and `ahto identity status` must show the node key
   signs in. ahto checks its settings as it starts (`publicAuthority`, `docs/identity.md` "A public node"): a public node
   whose sign-in network is not one it founded does not start, so a gateway that answers has passed it.
5. **Summary**: the network id, CA and deployed ahto version, the tester tier and the number of shared globs.

Before anything changes the run reads `ahto version` as the service user and refuses a binary older than
`ahto_identity_min_version` (default `v0.2.6-20`, the first line with the public-node authority check #1816,
member-only repositories #1813, the tester tier #1818 and the raw/arrow authorize fix). It also makes the node's keys
and reads the network of that id first, so a refused run (a share glob that would share everything: `*`, `**`, a leading
`*`, or no `host/path`; a network of the same id that is not this node's own) changes no file and reloads and restarts
nothing. After the restart the host asks, with no session: `/v1/identity/authority` and `/v1/identity/persons` answer 401,
`/v1/p2p/networks` is refused, `/v1/source/repositories` answers 200 and lists every shared repository (an anonymous visitor
still reads at visitor limits), one source read answers 200, and through the proxy (`curl --resolve <domain>:443:127.0.0.1
https://<domain>/api/v1/identity/authority`; the Caddyfile sends `/api/*` to ahto) the same 401 comes back. Last, one POST to `/v1/identity/invites/peek` with no session and an invented 43-character token (never logged) must answer
4xx `no such invite`, like any unknown invite, with no field that names a person; a 5xx or a named person fails the run. A failure rolls back.
`--check` is a dry run: it reads the version and the node's public values, reports what it would change and changes, restarts and sends
nothing (the post-checks, the peek and the restore are skipped). The demo Caddyfile serves the app at exactly `/invite` (the invite
link `<origin>/invite#TOKEN`); `/invite/x` and every other path but the listed ones stay 404.
The failure message names the first failing task and its message. If the run is cut off mid-block (a lost SSH session), put
the files back by hand: `cp /etc/ahto/ahto.yaml.ahto_identity-<stamp>.bak /etc/ahto/ahto.yaml`, the same for
`/etc/caddy/Caddyfile`, then `systemctl reload caddy; systemctl restart ahto`.

If any step fails, `ahto.yaml` and the Caddyfile are put back from their backups, caddy is reloaded, ahto is restarted on them
and the run fails with that said. The key files stay (the next run finds them, and a run never makes a key twice). A second
run changes nothing, restarts nothing and leaves no backup. If the host also has the relay block, run the relay tag again
whenever you like: it keeps the identity network. Afterwards the first admin comes from the invite step below, and
`scripts/demo-header-check.sh https://<origin>` from outside checks that the proxy decides the client address and that the
role's Cloudflare ranges are still the published ones.
`tests/identity-only.yml` checks this on scratch files with stubbed binaries (`scripts/deploy-check.sh ansible`).

#### The first admin and tester invites (the owner's steps)

`ahto ui` cannot print a one-time code on this host: a gateway with `protocol.allow_remote` mints none (`cli/settings.go:399`
sets `Remote`; `src/identity/service.go:511` and `:540` refuse; `cli/ui.go` says so), and that stays. The founder is the node
key: `p2p ca init` makes it the owner, a person with the admin role (`cli/p2p_members.go:568`). The way in is an invite for
the admin role (`CreateInvite`, admin only, `src/identity/invites.go:115`; an admin invite takes no `access_ttl` but its own
`ttl` applies), which the node key may make over loopback, as `scripts/tester-live.sh` does. The opt-in tag
`ahto_identity_admin_invite` (`tasks/identity_admin_invite.yml`) does it so that nobody who runs the playbook sees the token:

```bash
DOMAIN=<the demo domain> scripts/demo-server.sh root@<host> --tags ahto_identity_admin_invite
```

One shell step on the host, as root with `umask 077`: `ahto mcp-headers` signs the node key in as the service user (the
session stays in a shell variable and goes to curl on stdin, never in an argument), `POST /v1/identity/invites` makes an invite
with `ROLE_ADMIN`, one use and `ahto_identity_admin_invite_ttl` (default `3600s`), and curl writes the answer to a 0600 file;
the token goes to `ahto_identity_admin_invite_file` (default `/root/ahto-admin-invite.token`, root, 0600) and its expiry to
`<file>.expires`. The step has `no_log` and no `register`, so the token is in no result, callback or `-vvv` log. The same step
then signs the session out (`POST /v1/identity/signout`, `src/identity/sessions.go:150`), checks that the session is refused
(401), and deletes the session file `ahto mcp-headers` kept (`mcp-session`). The run shows the expiry and the file's path,
never its content. `tests/identity-admin-invite.yml` greps the `-vvv` log for the token and the session, checks the modes,
the request (admin, `3600s`) and the sign-out. Then the owner, alone:

1. `ssh <host> sudo cat /root/ahto-admin-invite.token`, then `ssh <host> sudo rm /root/ahto-admin-invite.token*`.
2. Open `https://<domain>/#invite=<token>` in their own browser and register a passkey: that person is an admin.
3. As that admin, make tester invites from their own machine (the call is `POST /v1/identity/invites` with the admin
   session, `docs/identity.md`, "Give a tester a key"); the token is shown only there.

An agent never holds, moves or sees the node key, the CA key, the session or a token. An unused invite expires after the hour; run the step again for a new one. If the step fails after the invite was made, an admin invite may be live until its ttl ends: delete `/root/ahto-admin-invite.token*` and run the step again. The node key's own session is the host's, so another tool that shares the
`mcp-session` file on that host (an agent helper) signs in again by itself after the run.

Secrets are never in the role. Environment files (`/etc/ahto/publish.env` for the bundle job,
`/etc/ahto/alert.env`, optional, for failure alerts) are yours to create on the host.

### Temporary tester link

TEMPORARY: until the signed-in area replaces it. With `ahto_tester_link: true` (default false) the role adds `<domain>/tester`:
a basic-auth password (user `tester`), then the tester rates (`protocol.limits.tester`, per client address) for that browser.
The same user and password work on `<domain>/api/mcp` as basic auth, for an MCP client that has no browser cookie.
Needs Caddy 2.8 or newer (`basic_auth`; the vendor repository, `ahto_caddy_repo: true`). Design: `docs/identity.md`, "Temporary
tester link (demo)".

```bash
DOMAIN=<the demo domain> scripts/demo-server.sh root@<host> -e ahto_tester_link=true --tags ahto_tester_link
```

The tag `ahto_tester_link` (`tasks/tester_link.yml`) makes, on the host and only when the secret file is missing, a random
secret (`/etc/ahto/tester-link.secret`, root:ahto 0640, and a copy for Caddy at `/etc/caddy/tester-link.secret`, root:caddy 0640)
and a random password, whose bcrypt hash (`caddy hash-password`, fed on stdin) goes to `/etc/caddy/tester-link.hash` and, with the user name, to `/etc/caddy/tester-link.users` (root:caddy 0640), the file Caddy imports for both logins, and whose plain
text goes to `/root/ahto-tester-link.password` (root 0600). The step has `no_log` and no `register`; the run shows only paths. It then
adds the setting to the existing `ahto.yaml` (`tasks/tester_link_config.yml`) and writes the Caddyfile, reloads Caddy and restarts ahto when they changed. The
setting is a block of its own (marker `ANSIBLE MANAGED tester proxy (ahto_tester_link)`) under the one `protocol.limits`, inside the identity
run's block when that is there, and nothing else in the file is touched, so the identity and p2p blocks stay and sign-in stays on. Where it goes is decided from the parsed file, never by a bare `limits:` line (every host has `lake.limits`): before the identity block's end marker, or under `protocol:` with its own `limits:`; a `protocol.limits` of anyone else's stops the run before it writes (add the setting by hand). The write is checked by a parse that refuses a repeated key. A setting the file
already has (from the template on a fresh host, or by hand) is kept and none is written twice. `-e ahto_tester_link=false` removes only that block. An
identity run that rewrites its own block drops the lines inside it: run the tester link step again after it. `--tags ahto_config` re-renders the whole
file from the template and so replaces the identity and p2p blocks on an existing host; use `ahto_tester_link` alone there. An agent
never sees the password. The owner, alone:

1. `ssh <host> sudo cat /root/ahto-tester-link.password` (the file holds the user and the password), then `ssh <host> sudo rm /root/ahto-tester-link.password`.
2. Give testers `https://<domain>/tester`, the username `tester` and the password. They land in the normal UI at the tester rate; the browser keeps the cookie for 7 days.
   An MCP client uses `https://<domain>/api/mcp` with the same user and password as basic auth; without them it is a visitor, with a wrong password it gets 401.
3. To rotate: `ssh <host> sudo rm /etc/ahto/tester-link.secret`, run the step again (new password file, new users file). Every tester is signed out and must use the new password.
4. To remove: run with `-e ahto_tester_link=false`; the route, the setting and all five files go.

Every tester holds the shared secret: the cookie value is visible in their browser's devtools, so treat the password as shared and rotate it when a tester should lose access.

Keep `ahto_tester_link: true` in the host's vars for every later run, or a run without it removes the link.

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
`requirements.yml` to the commit of its latest release that day. It comes from its own repository, so
that no deploy waits for galaxy.ansible.com. `--no-deps` keeps `ansible-galaxy` from asking there: when
a collection needs another one, add that one too.

## Checks

- `mise run deploy:ansible`: yamllint, ansible-lint and the syntax check. Needs no
  server and no network beyond installing the pinned tools. CI runs it.
- `mise run deploy:converge` (`scripts/deploy-check.sh ansible-docker`): converges the role in one throwaway Ubuntu 24.04
  container with systemd (a stub binary, no real ahto), checks `/api/healthz` through Caddy, a
  second run with `changed=0` and `--check` with no change, then removes the container. Needs
  docker and network. CI runs it in `.github/workflows/ansible-converge.yml` (path-filtered,
  not a required check; ci.yml's image has no docker).
- `mise run deploy:cloudflare` (`scripts/deploy-check.sh cloudflare-ranges`): compares `ahto_cloudflare_ranges` with the
  lists Cloudflare publishes and names every range to add or remove (exit 1); a list it cannot read is exit 2, never a
  pass. When it fails, edit the list in `roles/ahto/defaults/main.yml` and deploy again. Needs network. CI runs it in the
  same workflow when the role changes and on the first of each month.

Caddy: the Caddyfile uses `handle_errors`, so it needs a recent Caddy. Ubuntu 24.04's package
(2.6.2) rejects it. Set `ahto_caddy_repo: true` and the role adds the vendor's APT repository
before it installs `caddy` (the container check does this, so it covers the task).

## Who reads /etc/ahto

`/etc/ahto` is `root:ahto` mode `0750` and `/etc/ahto/ahto.yaml` is `root:ahto` mode `0640` (it was `0755` and `0644`): only root and the `ahto` group read the config, and the group is the service user's, made before the files. The service and the timer jobs that read the config run as `ahto`; `ahto-bundle` runs as `ahto-publish` with `SupplementaryGroups=ahto`; systemd reads the `EnvironmentFile=`s (`publish.env`, `alert.env`) as root; the apt probe and the health probe and failure alert run as a `DynamicUser` that cannot enter the directory, so the probe's pinned public key is `ahto_apt_probe_key` (`/usr/share/keyrings/ahto-apt-probe.gpg`, root 0644), and a copy at the old `/etc/ahto/apt/ahto.gpg` is moved there by the role. Files you put in `/etc/ahto` yourself (`webhook.secret`, a CA, keys, `bench.env`) keep the mode you give them; the role does not change them. A secret the service reads must be readable by group `ahto` (for example `root:ahto 0640`). The lake, `/var/lib/ahto/lake`, is `ahto:ahto` mode `0750` (it was `0755`): the service writes it and `ahto-bundle` reads it through the group. A host set up earlier gets the new modes on its next run.
