# deploy: helpers for running ahto

Everything that deploys ahto outside a developer's machine lives here, one directory per
tool. They are small on purpose: each one mirrors something that already works
(the demo server is the reference setup; `scripts/demo-server.sh` runs the Ansible role against it) and none of them is a second copy of it.

| Directory | What it does | Check |
| --- | --- | --- |
| `terraform/` | one cloud server, a firewall and an SSH key (Hetzner first) | `mise run deploy:terraform` |
| `ansible/` | the `ahto` role: user, config, systemd, Caddy, ufw | `mise run deploy:ansible` |

## Rules for every helper

1. No address, token, key, password or state file in the repository. Tokens come from the
   environment, hosts from an inventory you keep out of git (`.gitignore` already does).
   Examples use placeholders only.
2. Versions are pinned (tools in `mise.toml`, providers and modules in the code), and set to
   the latest release on the day you add or change the helper.
3. One implementation per thing. Reuse what is in the repository (`scripts/`, `docs/`) and
   name the source of truth in both places when two files must agree.
4. Every helper has a README (what it does, inputs, how to extend it) and a check that needs
   no cloud account and no server.

## How to add a helper

1. Make `deploy/<tool>/` with a README.
2. Add a case to `scripts/deploy-check.sh` and a `deploy:<tool>` task to `mise.toml` (tools
   pinned on the task, so `mise install` stays light).
3. Add the check to `ci/checks.json` with `MISE_DISABLE_TOOLS= mise run deploy:<tool>`, as
   the `ui` check does.
4. Add a line to the table above and a line to the status log of `atlas/prd/0011-*`.

## One site under two names (RFC 0055)

While the site and the demo move from `ahto.dev` to `ahto.sh`, the demo answers under both
names from one Caddy site block (`deploy/ansible/roles/ahto/templates/Caddyfile.j2`): the same
`/api` prefix handling, docs, `llms.txt`, `openapi.json` and `healthz`, and a certificate per
name from Caddy's automatic HTTPS. `ahto.dev` keeps answering: nothing is redirected or switched
off, and `install.sh`, the demo API and `lake.ahto.dev` stay served for good.

Which name serves what: `demo.ahto.dev` and `demo.ahto.sh` are the role's one site block (the
demo app). `ahto.dev` and `ahto.sh` are the front page: their site blocks are files in
`/etc/caddy/sites/` on the host, written by the site's own repository and outside this one; the
role's Caddyfile only imports that directory. So `ahto.sh` is never in `DOMAIN` or `ahto_domains`.

The owner applies it once the DNS records for the new names exist. The role is what the live
demo runs (`scripts/demo-server.sh` has no Caddy block of its own, it runs the role), so from
the repository root:

```sh
DOMAIN=<the old demo name>,<the new demo name> scripts/demo-server.sh <user@host> --check --diff   # read what changes
DOMAIN=<the old demo name>,<the new demo name> scripts/demo-server.sh <user@host>                  # apply
```

Then check that the two names agree, once for the demo and once for the site (the site's own
repository serves the front page and lists both names itself):

```sh
scripts/sh-compare.sh <old demo name> <new demo name>
scripts/sh-compare.sh <old site name> <new site name>
```

It compares status and bytes of `/`, `/docs`, `/api/healthz`, `/api/openapi.json`,
`/install.sh` and `/llms.txt`, over https, and fails on any difference or redirect. For
Kubernetes, `ingress.hosts` in the Helm chart is a list: one entry per name
(`deploy/helm/ahto/ci/ingress-two-names-values.yaml`). Terraform has no site name to change.
