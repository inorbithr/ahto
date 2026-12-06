# The provider-agnostic part: what the server should be told on first boot, and the
# contract every provider directory fills. It creates no cloud resource, so it needs no
# provider. A provider (providers/<name>) calls it for user_data and the ports.

locals {
  cloud_init = templatefile("${path.module}/templates/cloud-init.yaml.tftpl", {
    hostname       = var.name
    ssh_keys       = var.ssh_public_keys
    install_apt    = var.bootstrap == "apt"
    apt_repository = var.apt_repository
  })
}
