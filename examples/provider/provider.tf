terraform {
  required_providers {
    unifidrive = {
      source = "kdtheory/unifidrive"
    }
  }
}

# Recommended: give the credentials in the environment
#   UNIFIDRIVE_URL=https://192.0.2.10
#   UNIFIDRIVE_USERNAME=terraform
#   UNIFIDRIVE_PASSWORD=...
provider "unifidrive" {}

# Or explicitly. Never write the password in a .tf file.
provider "unifidrive" {
  alias        = "explicit"
  url          = "https://192.0.2.10"
  username     = "terraform"
  password     = var.unifidrive_password
  ca_cert_file = "${path.module}/unifi-ca.pem"
}

variable "unifidrive_password" {
  type      = string
  sensitive = true
}
