package provider

import (
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccDrivesDataSource runs against a real NAS, read-only. It is skipped
// unless TF_ACC=1 and UNIFIDRIVE_URL (plus UNIFIDRIVE_USERNAME,
// UNIFIDRIVE_PASSWORD and, if needed, UNIFIDRIVE_CA_CERT_FILE or
// UNIFIDRIVE_INSECURE_SKIP_VERIFY) are set. It never writes to the NAS.
func TestAccDrivesDataSource(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test: set TF_ACC=1 to run it against a real NAS")
	}
	if os.Getenv(envURL) == "" {
		t.Skip("acceptance test: " + envURL + " is not set")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		Steps: []resource.TestStep{{
			Config: `
provider "unifidrive" {}
data "unifidrive_drives" "all" {}
`,
			Check: resource.TestCheckResourceAttrSet("data.unifidrive_drives.all", "drives.#"),
		}},
	})
}
