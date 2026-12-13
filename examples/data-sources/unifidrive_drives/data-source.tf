data "unifidrive_drives" "all" {}

# Ids of the shared drives, by name.
output "shared_drive_ids" {
  value = { for d in data.unifidrive_drives.all.drives : d.name => d.id if d.type == "shared" }
}
