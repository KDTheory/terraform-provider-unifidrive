# Terraform Provider for UniFi Drive

[![Tests](https://github.com/KDTheory/terraform-provider-unifidrive/actions/workflows/test.yml/badge.svg)](https://github.com/KDTheory/terraform-provider-unifidrive/actions/workflows/test.yml)
[![Security](https://github.com/KDTheory/terraform-provider-unifidrive/actions/workflows/security.yml/badge.svg)](https://github.com/KDTheory/terraform-provider-unifidrive/actions/workflows/security.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/KDTheory/terraform-provider-unifidrive)](https://goreportcard.com/report/github.com/KDTheory/terraform-provider-unifidrive)
[![GitHub release](https://img.shields.io/github/v/release/KDTheory/terraform-provider-unifidrive)](https://github.com/KDTheory/terraform-provider-unifidrive/releases/latest)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

A Terraform provider to manage **shared drives** and **NFS client
access** of the UniFi Drive application on a UniFi NAS (UNAS).

> [!WARNING]
> **This provider uses the private, undocumented API of UniFi Drive.**
> Ubiquiti does not publish or support this API. It was read from the Drive
> web application and has only been tested on **UniFi OS 6.0.20** (Drive web
> application 4.6.4) on a UNAS Pro. Any firmware or Drive update can change
> the API and break this provider without notice. Always read the plan before
> you apply it, and keep backups of your data.

This project is not affiliated with, endorsed by, or associated with
Ubiquiti Inc. "UniFi" is a trademark of Ubiquiti Inc.

## What it does

| Kind | Name | Purpose |
|---|---|---|
| Resource | `unifidrive_shared_drive` | Create an empty shared drive, import an existing one, rename it (opt-in). |
| Resource | `unifidrive_nfs_clients` | Manage the **whole** NFS client list (clients, permissions, async). |
| Data source | `unifidrive_drives` | List the drives (id, name, type, status, pool, encryption). |
| Data source | `unifidrive_nfs_clients` | Read the current NFS client list. |

## Safety by design

The provider protects your data first:

- **No deletion, ever.** Removing a `unifidrive_shared_drive` block only
  removes it from the Terraform state. Deleting a shared drive deletes its
  data: do it yourself in the UniFi Drive web application.
- **Rename is opt-in.** A rename also changes the NFS export path and breaks
  existing mounts. It is refused at plan time unless `allow_rename = true`.
- **The NFS list is replaced as a whole** by the NAS on each write. The
  provider reads the NAS during the plan, and refuses any plan that would
  remove a client that exists on the NAS but is missing from your code.
- **The NFS "Isolated" mode is never sent.** On a shared drive, this mode is
  permanent. The provider copies the current state of each drive and never
  changes it.
- **Strict name rules.** Shared drive names are checked at plan time with the
  same rules as the Drive web application (no hyphen, no space, 63 bytes at
  most, no reserved system name).
- Only the fields the provider manages are sent (allow list). The password
  never appears in errors or logs.

## Requirements

- [Terraform](https://developer.hashicorp.com/terraform/downloads) >= 1.11
  ([OpenTofu](https://opentofu.org/) is expected to work, but is not tested)
- A UniFi NAS with the UniFi Drive application (tested: UNAS Pro, UniFi OS
  6.0.20)
- A **local** UniFi OS account with the Drive admin role only, **without MFA**
  (the API key of UniFi OS is not accepted by Drive)
- [Go](https://go.dev/doc/install) (see `go.mod`) to build from source

## Installation

The provider is not yet published on a registry. Build it from source:

```shell
git clone https://github.com/KDTheory/terraform-provider-unifidrive.git
cd terraform-provider-unifidrive
go install .
```

Then point Terraform to the binary with a
[development override](https://developer.hashicorp.com/terraform/cli/config/config-file#development-overrides-for-provider-developers)
in your CLI configuration (for example `~/.terraformrc`):

```hcl
provider_installation {
  dev_overrides {
    "registry.terraform.io/kdtheory/unifidrive" = "/path/to/your/go/bin"
  }
  direct {}
}
```

## Quick start

```hcl
terraform {
  required_providers {
    unifidrive = {
      source = "kdtheory/unifidrive"
    }
  }
}

# Credentials come from the environment:
#   UNIFIDRIVE_URL, UNIFIDRIVE_USERNAME, UNIFIDRIVE_PASSWORD
provider "unifidrive" {}

resource "unifidrive_shared_drive" "media" {
  name = "media"
}

data "unifidrive_drives" "all" {}
```

More examples are in [`examples/`](examples/), and the full reference is in
[`docs/`](docs/).

## Importing existing drives and NFS clients

Start by importing what already exists. The first plan must be empty.

```hcl
import {
  to = unifidrive_shared_drive.media
  id = "00000000-0000-0000-0000-000000000000" # from data.unifidrive_drives
}

import {
  to = unifidrive_nfs_clients.all
  id = "nfs"
}
```

## Compatibility

| Component | Tested version |
|---|---|
| UniFi OS | 6.0.20 |
| UniFi Drive web application | 4.6.4 |
| Hardware | UNAS Pro |
| Terraform | 1.11, 1.13, 1.14 (CI) |
| OpenTofu | not tested |

Other versions may work, but are not tested. Please open an issue with your
versions if something breaks.

## Limitations

- Shared drives only. The personal drive of a user is refused.
- No quota, encryption, member or group management: a new shared drive is
  empty, with no quota, no encryption and no member.
- The storage pool of a shared drive cannot change after creation.
- The NFS `no_root_squash` setting is not configurable (it would make the
  drive "Isolated" for ever).
- SMB, snapshots and replication are not supported.
- One session at a time: calls to the NAS are serialized.

## Development

```shell
make build      # build the provider
make test       # unit tests with the race detector (fake NAS, no hardware)
make lint       # golangci-lint
make generate   # format examples and regenerate docs/ with tfplugindocs
make testacc    # acceptance tests against a real NAS (TF_ACC=1, read-only)
```

See [CONTRIBUTING.md](CONTRIBUTING.md). To report a vulnerability, see
[SECURITY.md](.github/SECURITY.md).

## License

[MIT](LICENSE)
