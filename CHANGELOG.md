# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

First public release, planned as 0.1.0.

### Added

- Resource `unifidrive_shared_drive`: create an empty shared drive, import an
  existing one, opt-in rename with `allow_rename`.
- Resource `unifidrive_nfs_clients`: manage the whole NFS client list, with a
  plan-time check that refuses to remove a client that exists on the NAS.
- Data sources `unifidrive_drives` and `unifidrive_nfs_clients`.
- Shared drive name validation with the rules of the Drive web application
  (no hyphen, no space, 63 bytes at most, reserved system names).
- NFS keys can reference a shared drive created in the same apply.

### Security

- Deletion of a shared drive is never sent to the NAS.
- The NFS "Isolated" mode is never sent.
- Only managed fields are sent to the API (allow list).

[Unreleased]: https://github.com/KDTheory/terraform-provider-unifidrive/commits/main
