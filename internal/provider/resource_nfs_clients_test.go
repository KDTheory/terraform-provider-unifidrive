package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The initial state of the fake NAS, written in HCL: importing it must give
// an empty plan.
const hclInitialState = `
resource "unifidrive_nfs_clients" "all" {
  clients = [
    { client = "192.0.2.10", async = true, shares = { "d-media" = "rw", "d-backups" = "ro" } },
    { client = "192.0.2.20", shares = { "d-backups" = "rw" } },
  ]
}
`

func patchCountIs(f *fakeNAS, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if n := f.patchCount(); n != want {
			return fmt.Errorf("%d PATCH sent, %d expected", n, want)
		}
		return nil
	}
}

func TestNFSImportThenEmptyPlanWithoutWrite(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		// The final destroy of the test must send nothing to the NAS.
		CheckDestroy: patchCountIs(f, 0),
		Steps: []resource.TestStep{
			{
				Config:             providerConfig(srv.URL) + hclInitialState,
				ResourceName:       "unifidrive_nfs_clients.all",
				ImportState:        true,
				ImportStateId:      "nfs",
				ImportStatePersist: true,
			},
			{
				// Empty plan expected: PlanOnly fails on any difference.
				Config:   providerConfig(srv.URL) + hclInitialState,
				PlanOnly: true,
			},
		},
	})
	if f.patchCount() != 0 {
		t.Fatalf("import or plan wrote: %d PATCH", f.patchCount())
	}
}

func TestNFSPlanRejectsForgottenClient(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		Steps: []resource.TestStep{{
			Config: providerConfig(srv.URL) + `
resource "unifidrive_nfs_clients" "all" {
  clients = [{ client = "192.0.2.20", shares = { "d-backups" = "rw" } }]
}
`,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`NFS plan rejected[\s\S]*192\.0\.2\.10[\s\S]*would\s+lose\s+its\s+access`),
		}},
	})
	if f.patchCount() != 0 {
		t.Fatalf("PATCH sent despite the rejection: %d", f.patchCount())
	}
}

func TestNFSUpdateCopiesIsolationAndDeleteWithoutWrite(t *testing.T) {
	f, srv := start(t)
	hcl := providerConfig(srv.URL) + `
resource "unifidrive_nfs_clients" "all" {
  clients = [
    { client = "192.0.2.10", async = true, shares = { "d-media" = "rw", "d-isolated" = "rw" } },
    { client = "192.0.2.20", shares = { "d-backups" = "ro" } },
  ]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		// A single PATCH (the apply); the destroy adds none.
		CheckDestroy: patchCountIs(f, 1),
		Steps: []resource.TestStep{
			{
				Config: hcl,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("unifidrive_nfs_clients.all", "id", "nfs"),
					resource.TestCheckResourceAttr("unifidrive_nfs_clients.all", "clients.#", "2"),
					resource.TestCheckTypeSetElemNestedAttrs("unifidrive_nfs_clients.all", "clients.*", map[string]string{
						"client": "192.0.2.20", "async": "false", "shares.d-backups": "ro",
					}),
					resource.TestCheckTypeSetElemNestedAttrs("unifidrive_nfs_clients.all", "clients.*", map[string]string{
						"client": "192.0.2.10", "shares.d-isolated": "rw", "shares.d-media": "rw",
					}),
					func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						if len(f.patches) != 1 {
							return fmt.Errorf("expected 1 PATCH, got %d", len(f.patches))
						}
						p := f.patches[0]
						// d-isolated is already isolated: noRootSquash copied as true; never elsewhere.
						if !strings.Contains(p, `{"id":"d-isolated","permission":"rw","noRootSquash":true}`) {
							return fmt.Errorf("isolation of d-isolated not copied: %s", p)
						}
						if strings.Count(p, `"noRootSquash":true`) != 1 {
							return fmt.Errorf("noRootSquash=true outside d-isolated: %s", p)
						}
						for _, forbidden := range []string{"name", "status", "errorCodes", "domainName", "nfsIsolated"} {
							if strings.Contains(p, `"`+forbidden+`"`) {
								return fmt.Errorf("%s sent: %s", forbidden, p)
							}
						}
						return nil
					},
				),
			},
			{Config: hcl, PlanOnly: true},
		},
	})
}

func TestNFSPersonalDriveAndBadPermissionRejected(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		Steps: []resource.TestStep{
			{
				Config: providerConfig(srv.URL) + `
resource "unifidrive_nfs_clients" "all" {
  clients = [
    { client = "192.0.2.10", async = true, shares = { "d-media" = "rw", "d-backups" = "ro", "d-personal" = "rw" } },
    { client = "192.0.2.20", shares = { "d-backups" = "rw" } },
  ]
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`NFS plan rejected[\s\S]*drive\s+d-personal\s+unknown`),
			},
			{
				Config: providerConfig(srv.URL) + `
resource "unifidrive_nfs_clients" "all" {
  clients = [
    { client = "192.0.2.10", async = true, shares = { "d-media" = "rx", "d-backups" = "ro" } },
    { client = "192.0.2.20", shares = { "d-backups" = "rw" } },
  ]
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid permission[\s\S]*rx\s+\(expected\s+rw\s+or\s+ro\)`),
			},
		},
	})
	if f.patchCount() != 0 {
		t.Fatalf("PATCH sent despite the rejection: %d", f.patchCount())
	}
}

func TestNFSInvalidClientRejected(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		Steps: []resource.TestStep{{
			Config: providerConfig(srv.URL) + `
resource "unifidrive_nfs_clients" "all" {
  clients = [{ client = "192.0.2.10 192.0.2.20", shares = { "d-media" = "rw" } }]
}
`,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Invalid client`),
		}},
	})
	if f.patchCount() != 0 {
		t.Fatalf("PATCH sent despite the rejection: %d", f.patchCount())
	}
}

func TestNFSImportInvalidID(t *testing.T) {
	_, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		Steps: []resource.TestStep{{
			Config:        providerConfig(srv.URL) + hclInitialState,
			ResourceName:  "unifidrive_nfs_clients.all",
			ImportState:   true,
			ImportStateId: "other",
			ExpectError:   regexp.MustCompile(`terraform import <address> nfs`),
		}},
	})
}

// Regression: a share key that references a unifidrive_shared_drive created
// in the same apply is unknown at plan time; the provider used to crash with
// "Value Conversion Error". It must plan, then write once at apply, with the
// real id.
func TestNFSShareKeyUnknownAtPlan(t *testing.T) {
	f, srv := start(t)
	hcl := providerConfig(srv.URL) + `
resource "unifidrive_shared_drive" "new" {
  name            = "projects"
  storage_pool_id = "pool-1"
}
resource "unifidrive_nfs_clients" "all" {
  clients = [
    { client = "192.0.2.10", async = true, shares = { "d-media" = "rw", "d-backups" = "ro" } },
    { client = "192.0.2.20", shares = { "d-backups" = "rw", (unifidrive_shared_drive.new.id) = "ro" } },
  ]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		CheckDestroy:             patchCountIs(f, 1),
		Steps: []resource.TestStep{
			{
				Config: hcl,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckTypeSetElemNestedAttrs("unifidrive_nfs_clients.all", "clients.*", map[string]string{
						"client": "192.0.2.20", "shares.d-backups": "rw", "shares.d-new-projects": "ro",
					}),
					func(*terraform.State) error {
						f.mu.Lock()
						defer f.mu.Unlock()
						if strings.Join(f.created, ",") != "projects" {
							return fmt.Errorf("creations: %v", f.created)
						}
						if len(f.patches) != 1 || !strings.Contains(f.patches[0], `{"id":"d-new-projects","permission":"ro","noRootSquash":false}`) {
							return fmt.Errorf("expected a PATCH with d-new-projects as ro: %v", f.patches)
						}
						if !strings.Contains(f.patches[0], `"client":"192.0.2.10"`) {
							return fmt.Errorf("client 192.0.2.10 missing from the PATCH: %s", f.patches[0])
						}
						return nil
					},
				),
			},
			{Config: hcl, PlanOnly: true},
		},
	})
}

// A forgotten client is still rejected when a key is unknown at plan time:
// the check then runs at apply, BEFORE any NFS write.
func TestNFSUnknownKeyForgottenClientRejectedAtApply(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		Steps: []resource.TestStep{{
			Config: providerConfig(srv.URL) + `
resource "unifidrive_shared_drive" "new" {
  name            = "projects"
  storage_pool_id = "pool-1"
}
resource "unifidrive_nfs_clients" "all" {
  clients = [{ client = "192.0.2.20", shares = { "d-backups" = "rw", (unifidrive_shared_drive.new.id) = "ro" } }]
}
`,
			ExpectError: regexp.MustCompile(`192\.0\.2\.10[\s\S]*would\s+lose\s+its\s+access`),
		}},
	})
	if f.patchCount() != 0 {
		t.Fatalf("NFS PATCH sent despite the forgotten client: %d", f.patchCount())
	}
}
