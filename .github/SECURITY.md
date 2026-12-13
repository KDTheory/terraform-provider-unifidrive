# Security Policy

## Supported versions

| Version | Supported |
|---|---|
| Latest release | Yes |
| Older releases | No |

## Reporting a vulnerability

**Please do not report security vulnerabilities in public issues, discussions
or pull requests.**

Use GitHub's private vulnerability reporting instead:

1. Go to the [Security advisories](https://github.com/KDTheory/terraform-provider-unifidrive/security/advisories/new) page.
2. Give a short title and a detailed description.
3. Include the steps to reproduce, the impact, and your UniFi OS and Drive
   versions.

Reports are handled by the maintainer, [@KDTheory](https://github.com/KDTheory).
You can expect an acknowledgment within 7 days. A fix is released as soon as
possible, and you are credited if you wish.

## Scope

In scope: the provider code, its handling of credentials, and anything that
could make the provider delete or expose data on the NAS.

Out of scope: vulnerabilities in UniFi OS or UniFi Drive themselves. Report
those to Ubiquiti.

## Good practice for users

- Use a dedicated local UniFi OS account with the Drive admin role only.
- Pass the password with the `UNIFIDRIVE_PASSWORD` environment variable, never
  in a `.tf` file.
- Prefer `ca_cert_file` over `insecure_skip_verify`.
- Treat your Terraform state as sensitive.
