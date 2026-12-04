module "server" {
  source = "../../modules/server"

  name            = var.name
  ssh_public_keys = var.ssh_public_keys
  ports           = var.ports
  bootstrap       = var.bootstrap
}

locals {
  labels = merge({ app = "ahto" }, var.labels)
}

resource "hcloud_ssh_key" "this" {
  for_each = { for i, k in var.ssh_public_keys : tostring(i) => k }

  name       = "${var.name}-${each.key}"
  public_key = each.value
  labels     = local.labels
}

# The same openings as ufw in scripts/demo-server.sh: ssh, http, https, nothing else in.
resource "hcloud_firewall" "this" {
  name   = var.name
  labels = local.labels

  dynamic "rule" {
    for_each = toset(module.server.ports)

    content {
      description = "tcp ${rule.value}"
      direction   = "in"
      protocol    = "tcp"
      port        = tostring(rule.value)
      source_ips  = var.allowed_cidrs
    }
  }
}

resource "hcloud_server" "this" {
  name         = var.name
  server_type  = var.server_type
  location     = var.location
  image        = var.image
  ssh_keys     = [for k in hcloud_ssh_key.this : k.id]
  firewall_ids = [hcloud_firewall.this.id]
  user_data    = module.server.user_data
  labels       = local.labels

  public_net {
    ipv4_enabled = true
    ipv6_enabled = true
  }
}
