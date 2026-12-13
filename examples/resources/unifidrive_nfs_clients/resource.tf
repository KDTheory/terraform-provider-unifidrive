# The WHOLE NFS client list of the NAS. A client that exists on the NAS but is
# missing here makes the plan fail: import the list first.
resource "unifidrive_nfs_clients" "all" {
  clients = [
    {
      client = "192.0.2.20"
      async  = true
      shares = {
        (unifidrive_shared_drive.media.id) = "rw"
      }
    },
    {
      client = "192.0.2.21"
      shares = {
        (unifidrive_shared_drive.media.id) = "ro"
      }
    },
  ]
}

resource "unifidrive_shared_drive" "media" {
  name = "media"
}
