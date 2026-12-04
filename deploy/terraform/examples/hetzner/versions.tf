terraform {
  required_version = "~> 1.17"

  required_providers {
    hcloud = {
      source  = "hetznercloud/hcloud"
      version = "1.71.0"
    }
  }
}
