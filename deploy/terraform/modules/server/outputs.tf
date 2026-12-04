output "user_data" {
  description = "The cloud-init document for the server's first boot. Pass it as the provider's user data."
  value       = local.cloud_init
}

output "ports" {
  description = "The TCP ports the firewall lets in."
  value       = var.ports
}

output "ssh_user" {
  description = "The login Ansible uses."
  value       = var.ssh_user
}
