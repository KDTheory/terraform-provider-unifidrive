# A new, empty shared drive. With a single storage pool, the pool is chosen
# automatically.
resource "unifidrive_shared_drive" "media" {
  name = "media"
}

# With several storage pools, choose one.
resource "unifidrive_shared_drive" "projects" {
  name            = "projects"
  storage_pool_id = "00000000-0000-0000-0000-000000000000"
}

# Renaming changes the NFS export path and breaks mounts: it must be allowed
# explicitly.
resource "unifidrive_shared_drive" "archive" {
  name         = "archive_2026"
  allow_rename = true
}
