# The outputs every provider directory has: address, user, ansible_inventory.

output "address" {
  description = "The server's public IPv4 address. The Ansible inventory and the DNS record use it."
  value       = hcloud_server.this.ipv4_address
}

output "user" {
  description = "The login Ansible uses."
  value       = module.server.ssh_user
}

output "ansible_inventory" {
  description = "An inventory for deploy/ansible: terraform output -raw ansible_inventory > inventory.ini (keep it out of git)."
  value       = "[ahto]\n${var.name} ansible_host=${hcloud_server.this.ipv4_address} ansible_user=${module.server.ssh_user}\n"
}
