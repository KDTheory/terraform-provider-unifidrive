data "unifidrive_nfs_clients" "current" {}

output "nfs_clients" {
  value = [for c in data.unifidrive_nfs_clients.current.clients : c.client]
}
