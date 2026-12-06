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
