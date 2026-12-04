variable "name" {
  description = "Server name. Providers use it as the host name and as the prefix of the other resources."
  type        = string
  default     = "ahto"

  validation {
    condition     = can(regex("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$", var.name))
    error_message = "name must be a valid host name label: lower case letters, digits and dashes."
  }
}

variable "ssh_user" {
  description = "The login Ansible uses. Cloud images give root a key; the role then creates the ahto service user itself."
  type        = string
  default     = "root"
}

variable "ports" {
  description = "TCP ports the firewall lets in. The default is what scripts/demo-server.sh opens with ufw: ssh, http, https."
  type        = list(number)
  default     = [22, 80, 443]

  validation {
    condition     = alltrue([for p in var.ports : p >= 1 && p <= 65535 && floor(p) == p])
    error_message = "every port must be a whole number from 1 to 65535."
  }
}

variable "ssh_public_keys" {
  description = "Public keys (the text of a .pub file) allowed to log in. Never a private key."
  type        = list(string)

  validation {
    condition     = length(var.ssh_public_keys) > 0 && alltrue([for k in var.ssh_public_keys : !strcontains(k, "PRIVATE KEY")])
    error_message = "give at least one public key, and never a private key."
  }
}

variable "bootstrap" {
  description = "What cloud-init does on first boot. ansible: only what Ansible needs (python3), the role does the rest. apt: also install the ahto package from the APT repository."
  type        = string
  default     = "ansible"

  validation {
    condition     = contains(["ansible", "apt"], var.bootstrap)
    error_message = "bootstrap is ansible or apt."
  }
}

variable "apt_repository" {
  description = "The ahto APT repository, used when bootstrap is apt (docs/getting-started.md). The key is fetched from the same place."
  type        = string
  default     = "https://lake.ahto.dev/apt"
}
