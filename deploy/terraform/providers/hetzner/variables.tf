# The same inputs as every provider directory (see ../../README.md), then the ones only
# Hetzner has. The first block is the contract: keep the names when you add a provider.

variable "name" {
  description = "Server name, and the prefix of the firewall and key."
  type        = string
  default     = "ahto"
}

variable "server_type" {
  description = "Hetzner server type. The demo's unit allows 10G of memory, so 16 GB of RAM is the smallest comfortable size."
  type        = string
  default     = "cx43"
}

variable "location" {
  description = "Hetzner location: fsn1, nbg1, hel1, ash, hil, sin."
  type        = string
  default     = "fsn1"
}

variable "image" {
  description = "OS image. scripts/demo-server.sh and the Ansible role are written for Ubuntu."
  type        = string
  default     = "ubuntu-24.04"
}

variable "ssh_public_keys" {
  description = "Public keys allowed to log in."
  type        = list(string)
}

variable "ports" {
  description = "TCP ports the firewall lets in."
  type        = list(number)
  default     = [22, 80, 443]
}

variable "bootstrap" {
  description = "ansible (python3 only, the role does the rest) or apt (also installs the ahto package)."
  type        = string
  default     = "ansible"
}

variable "allowed_cidrs" {
  description = "Source ranges the firewall accepts on every port. The default is the whole internet, as ufw is in scripts/demo-server.sh; narrow it for a private server."
  type        = list(string)
  default     = ["0.0.0.0/0", "::/0"]
}

variable "labels" {
  description = "Labels put on every resource."
  type        = map(string)
  default     = {}
}
