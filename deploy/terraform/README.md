# deploy/terraform

Makes the server ahto runs on: one cloud server, a firewall that lets in 22, 80 and 443 (what
`ufw` allows in the Ansible role), and an SSH key. It stops there. What runs on the
server is `deploy/ansible` (role `ahto`), which `scripts/demo-server.sh` runs.

```
modules/server/        provider-agnostic: validated inputs, the cloud-init text, no cloud resource
providers/hetzner/     the Hetzner Cloud implementation (server, firewall, key)
examples/hetzner/      a root you can plan and apply; the only place with a provider block
```

## Use it (Hetzner)

```sh
export HCLOUD_TOKEN=...          # a project API token; never put it in a file in the repo
cd deploy/terraform/examples/hetzner
cp terraform.tfvars.example terraform.tfvars   # your public key; git ignores this file
terraform init && terraform plan
terraform apply
terraform output -raw ansible_inventory > ../../../ansible/inventory.ini   # git ignores it
```

State is local and never committed. For a team, add a `backend` block in your own root.

## Inputs of `providers/hetzner`

| Name | Default | Meaning |
| --- | --- | --- |
| `name` | `ahto` | host name, and the prefix of the firewall and key |
| `server_type` | `cx43` | 8 vCPU, 16 GB RAM; the demo unit allows 10G |
| `location` | `fsn1` | Hetzner location |
| `image` | `ubuntu-24.04` | the script and the role are written for Ubuntu |
| `ssh_public_keys` | none | public keys that may log in (required) |
| `ports` | `[22, 80, 443]` | TCP ports the firewall lets in |
| `allowed_cidrs` | the whole internet | source ranges, on every port |
| `bootstrap` | `ansible` | `ansible`: cloud-init installs python3 only. `apt`: also installs the ahto package from `https://lake.ahto.dev/apt` |
| `labels` | `{}` | extra labels |

## Outputs

`address` (public IPv4), `user` (the SSH login), `ansible_inventory` (an INI inventory for
`deploy/ansible`).

## Add a provider

1. Make `providers/<name>/`. Call `../../modules/server` for `user_data` and `ports`.
2. Keep the contract names: inputs `name`, `ssh_public_keys`, `ports`, `bootstrap` (add
   `server_type`, `location`, `image` as the cloud calls them); outputs `address`, `user`,
   `ansible_inventory`.
3. Open exactly the ports in `module.server.ports` on the provider's firewall.
4. Pin the provider in `versions.tf` to the latest release that day.
5. Add `examples/<name>/` and run `mise run deploy:terraform`. It formats, validates and lints
   every directory it finds, so there is nothing to register.

## Checks

`mise run deploy:terraform` runs `terraform fmt -check`, `init -backend=false`, `validate` and
`tflint` on every directory. To see what the example would create without an account, use a
64 character dummy token and no refresh:

```sh
HCLOUD_TOKEN=$(printf 'x%.0s' $(seq 64)) terraform plan -refresh=false \
  -var 'ssh_public_keys=["ssh-ed25519 AAAAEXAMPLEONLY you@example.org"]'
```

It shows the server, the firewall (22, 80, 443) and the key: 3 to add.
