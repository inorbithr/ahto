# A server for ahto on Hetzner Cloud. Set HCLOUD_TOKEN in the environment (a project API
# token with read and write rights); nothing secret lives in this directory.
provider "hcloud" {}

module "ahto" {
  source = "../../providers/hetzner"

  name            = var.name
  server_type     = var.server_type
  location        = var.location
  ssh_public_keys = var.ssh_public_keys
}

variable "name" {
  type    = string
  default = "ahto-demo"
}

variable "server_type" {
  type    = string
  default = "cx43"
}

variable "location" {
  type    = string
  default = "fsn1"
}

variable "ssh_public_keys" {
  description = "Public keys allowed to log in, for example [file(\"~/.ssh/id_ed25519.pub\")]"
  type        = list(string)
}

output "address" {
  value = module.ahto.address
}

output "ansible_inventory" {
  value = module.ahto.ansible_inventory
}
