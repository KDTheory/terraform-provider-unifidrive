package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func hclDrive(name string) string {
	return `
resource "unifidrive_shared_drive" "media" {
  name = "` + name + `"
}
`
}

func hclDriveRenamable(name string) string {
	return `
resource "unifidrive_shared_drive" "media" {
  name         = "` + name + `"
  allow_rename = true
}
`
}

// driveWrites: exactly these renames, and no other write.
func driveWrites(f *fakeNAS, renames ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.Join(f.renames, ",") != strings.Join(renames, ",") {
			return fmt.Errorf("renames %v, expected %v", f.renames, renames)
		}
		if len(f.others) != 0 || len(f.patches) != 0 || len(f.created) != 0 {
			return fmt.Errorf("unexpected writes: %v, %d NFS PATCH, creations %v", f.others, len(f.patches), f.created)
		}
		return nil
	}
}

// createsOnly: exactly these creations, and no other write.
func createsOnly(f *fakeNAS, names ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.Join(f.created, ",") != strings.Join(names, ",") {
			return fmt.Errorf("creations %v, expected %v", f.created, names)
		}
		if len(f.others) != 0 || len(f.patches) != 0 || len(f.renames) != 0 {
			return fmt.Errorf("unexpected writes: %v, %d NFS PATCH, renames %v", f.others, len(f.patches), f.renames)
		}
		return nil
	}
}

func TestSharedDriveImportEmptyPlanAndDeleteWithoutWrite(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		CheckDestroy:             driveWrites(f),
		Steps: []resource.TestStep{
			{
				Config:             providerConfig(srv.URL) + hclDrive("Media"),
				ResourceName:       "unifidrive_shared_drive.media",
				ImportState:        true,
				ImportStateId:      "d-media",
				ImportStatePersist: true,
			},
			{
				Config:   providerConfig(srv.URL) + hclDrive("Media"),
				PlanOnly: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("unifidrive_shared_drive.media", "id", "d-media"),
					resource.TestCheckResourceAttr("unifidrive_shared_drive.media", "type", "shared"),
					resource.TestCheckResourceAttr("unifidrive_shared_drive.media", "nfs_isolated", "false"),
				),
			},
		},
	})
}

func TestSharedDriveRename(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		// A single rename (the apply); the final destroy writes nothing.
		CheckDestroy: driveWrites(f, "Media->Media_new"),
		Steps: []resource.TestStep{
			{
				Config:             providerConfig(srv.URL) + hclDrive("Media"),
				ResourceName:       "unifidrive_shared_drive.media",
				ImportState:        true,
				ImportStateId:      "d-media",
				ImportStatePersist: true,
			},
			{
				// Without allow_rename: rejected at plan time, nothing is sent.
				Config:      providerConfig(srv.URL) + hclDrive("Media_new"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Rename rejected[\s\S]*allow_rename = true`),
			},
			{
				Config: providerConfig(srv.URL) + hclDriveRenamable("Media_new"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("unifidrive_shared_drive.media", "name", "Media_new"),
					resource.TestCheckResourceAttr("unifidrive_shared_drive.media", "id", "d-media"),
					driveWrites(f, "Media->Media_new"),
				),
			},
			{Config: providerConfig(srv.URL) + hclDriveRenamable("Media_new"), PlanOnly: true},
		},
	})
}

// Creation: a single POST, pool chosen automatically, empty plan afterwards,
// and removing the resource writes nothing.
func TestSharedDriveCreate(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		CheckDestroy:             createsOnly(f, "projects"),
		Steps: []resource.TestStep{
			{
				Config: providerConfig(srv.URL) + hclDrive("projects"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("unifidrive_shared_drive.media", "id", "d-new-projects"),
					resource.TestCheckResourceAttr("unifidrive_shared_drive.media", "storage_pool_id", "pool-1"),
					resource.TestCheckResourceAttr("unifidrive_shared_drive.media", "nfs_isolated", "false"),
					resource.TestCheckResourceAttr("unifidrive_shared_drive.media", "allow_rename", "false"),
					createsOnly(f, "projects"),
				),
			},
			{Config: providerConfig(srv.URL) + hclDrive("projects"), PlanOnly: true},
		},
	})
}

func TestSharedDriveCreateRejected(t *testing.T) {
	f, srv := start(t)
	cases := []struct{ hcl, pattern string }{
		// Name already taken, case-insensitively: import it, do not create it.
		{hclDrive("media"), `Creation rejected[\s\S]*import\s+it\s+instead`},
		{`
resource "unifidrive_shared_drive" "media" {
  name            = "scratch"
  storage_pool_id = "pool-x"
}
`, `Creation rejected[\s\S]*unknown\s+pool`},
	}
	for _, tc := range cases {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: providerFactories(),
			Steps: []resource.TestStep{{
				Config:      providerConfig(srv.URL) + tc.hcl,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(tc.pattern),
			}},
		})
	}
	if err := driveWrites(f)(nil); err != nil {
		t.Fatal(err)
	}
}

func TestSharedDrivePoolChangeRejected(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		Steps: []resource.TestStep{
			{
				Config:             providerConfig(srv.URL) + hclDrive("Media"),
				ResourceName:       "unifidrive_shared_drive.media",
				ImportState:        true,
				ImportStateId:      "d-media",
				ImportStatePersist: true,
			},
			{
				Config: providerConfig(srv.URL) + `
resource "unifidrive_shared_drive" "media" {
  name            = "Media"
  storage_pool_id = "pool-2"
}
`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Storage pool change rejected`),
			},
		},
	})
	if err := driveWrites(f)(nil); err != nil {
		t.Fatal(err)
	}
}

func TestSharedDrivePersonalRejected(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		Steps: []resource.TestStep{{
			Config:        providerConfig(srv.URL) + hclDrive("jdoe"),
			ResourceName:  "unifidrive_shared_drive.media",
			ImportState:   true,
			ImportStateId: "d-personal",
			ExpectError:   regexp.MustCompile(`Not a shared drive`),
		}},
	})
	if err := driveWrites(f)(nil); err != nil {
		t.Fatal(err)
	}
}

func TestSharedDriveInvalidName(t *testing.T) {
	f, srv := start(t)
	for _, name := range []string{"..", " Media", "a?b"} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: providerFactories(),
			Steps: []resource.TestStep{{
				Config:      providerConfig(srv.URL) + hclDriveRenamable(name),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid shared drive name`),
			}},
		})
	}
	if err := driveWrites(f)(nil); err != nil {
		t.Fatal(err)
	}
}

// allow_rename true -> false: in-place change without any write.
func TestSharedDriveDisableAllowRenameWithoutWrite(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		CheckDestroy:             driveWrites(f),
		Steps: []resource.TestStep{
			{
				Config:             providerConfig(srv.URL) + hclDriveRenamable("Media"),
				ResourceName:       "unifidrive_shared_drive.media",
				ImportState:        true,
				ImportStateId:      "d-media",
				ImportStatePersist: true,
			},
			{Config: providerConfig(srv.URL) + hclDriveRenamable("Media")},
			{
				Config: providerConfig(srv.URL) + hclDrive("Media"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("unifidrive_shared_drive.media", "allow_rename", "false"),
					driveWrites(f),
				),
			},
			{Config: providerConfig(srv.URL) + hclDrive("Media"), PlanOnly: true},
		},
	})
}
