package provider

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

const (
	testUsername = "terraform"
	testPassword = "test-secret"
)

// fakeNAS is a minimal stateful fake with the formats of a real NAS: PATCH
// replaces the NFS list, like on a real NAS. The client tests have the full
// fake server; this one only serves the provider tests.
type fakeNAS struct {
	t       *testing.T
	mu      sync.Mutex
	nfs     []fakeConn
	patches []string // raw bodies received
	drives  []map[string]any
	renames []string // "old->new"
	created []string // names of the drives created by POST /shared
	others  []string // any other write (method and path)
}

type fakeShare struct {
	ID           string `json:"id"`
	Permission   string `json:"permission"`
	NoRootSquash bool   `json:"noRootSquash"`
}

type fakeConn struct {
	Client       string      `json:"client"`
	Async        bool        `json:"async"`
	SharedDrives []fakeShare `json:"sharedDrives"`
}

const fakeDrives = `{"drives":[
  {"id":"d-personal","name":"jdoe","type":"personal","status":"active","quota":0,"protections":{"encryptionStatus":""}},
  {"id":"d-media","name":"Media","type":"shared","status":"active","nfsIsolated":false,"quota":0,"storagePoolId":"pool-1","dataSync":"standard","recordSize":"128K","compressionLevel":"lz4","deduplication":"off","protections":{"encryptionStatus":"unencrypted"}},
  {"id":"d-isolated","name":"Isolated","type":"shared","status":"active","nfsIsolated":true,"quota":0,"protections":{"encryptionStatus":"unencrypted"}},
  {"id":"d-backups","name":"backups","type":"shared","status":"active","nfsIsolated":false,"quota":500,"storagePoolId":"pool-1","protections":{"encryptionStatus":"unencrypted"}}]}`

func newFakeNAS(t *testing.T) *fakeNAS {
	var d struct {
		Drives []map[string]any `json:"drives"`
	}
	if err := json.Unmarshal([]byte(fakeDrives), &d); err != nil {
		t.Fatal(err)
	}
	return &fakeNAS{t: t, drives: d.Drives, nfs: []fakeConn{
		{Client: "192.0.2.10", Async: true, SharedDrives: []fakeShare{{ID: "d-media", Permission: "rw"}, {ID: "d-backups", Permission: "ro"}}},
		{Client: "192.0.2.20", SharedDrives: []fakeShare{{ID: "d-backups", Permission: "rw"}}},
	}}
}

func (f *fakeNAS) patchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.patches)
}

func (f *fakeNAS) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/api/auth/login" {
		var c map[string]any
		_ = json.NewDecoder(r.Body).Decode(&c)
		if c["username"] != testUsername || c["password"] != testPassword {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "TOKEN", Value: "s", Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
		w.Header().Set("X-CSRF-Token", "csrf")
		_, _ = io.WriteString(w, `{}`)
		return
	}
	if ck, _ := r.Cookie("TOKEN"); ck == nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/proxy/drive/api/v1")
	if strings.HasPrefix(path, "/shared/") && r.Method == http.MethodPatch {
		oldName := strings.TrimPrefix(path, "/shared/")
		var c map[string]any
		_ = json.NewDecoder(r.Body).Decode(&c)
		for _, d := range f.drives {
			if d["name"] == oldName && d["type"] == "shared" {
				newName, _ := c["name"].(string)
				d["name"] = newName
				f.renames = append(f.renames, oldName+"->"+newName)
				_, _ = io.WriteString(w, `{"err":null,"type":"single","data":null}`)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if path == "/shared" && r.Method == http.MethodPost {
		var c map[string]any
		_ = json.NewDecoder(r.Body).Decode(&c)
		name, _ := c["name"].(string)
		if c["security"] != "none" || c["quota"] != float64(-1) || c["storagePoolId"] != "pool-1" {
			f.t.Errorf("POST /shared: unexpected body %v", c)
		}
		f.drives = append(f.drives, map[string]any{"id": "d-new-" + name, "name": name, "type": "shared",
			"status": "active", "nfsIsolated": false, "quota": -1, "storagePoolId": "pool-1",
			"protections": map[string]any{"encryptionStatus": "unencrypted"}})
		f.created = append(f.created, name)
		_, _ = io.WriteString(w, `{"err":null,"type":"single","data":null}`)
		return
	}
	if r.Method != http.MethodGet && path != "/services/nfs/advanced-settings" {
		f.others = append(f.others, r.Method+" "+path)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	switch path {
	case "/drives":
		_ = json.NewEncoder(w).Encode(map[string]any{"drives": f.drives})
	case "/services/nfs/advanced-settings":
		if r.Method == http.MethodPatch {
			raw, _ := io.ReadAll(r.Body)
			f.patches = append(f.patches, string(raw))
			var n struct {
				Connections []fakeConn `json:"connections"`
			}
			if err := json.Unmarshal(raw, &n); err != nil || n.Connections == nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for _, c := range n.Connections {
				for _, p := range c.SharedDrives {
					if p.NoRootSquash && p.ID != "d-isolated" {
						f.t.Errorf("noRootSquash=true sent on %s (not isolated): PERMANENT switch", p.ID)
					}
				}
			}
			f.nfs = n.Connections
			_, _ = io.WriteString(w, `{"err":null,"type":"single","data":null}`)
			return
		}
		// GET: read-only fields, no noRootSquash, like a real NAS.
		cs := []map[string]any{}
		for _, c := range f.nfs {
			sd := []map[string]any{}
			for _, p := range c.SharedDrives {
				sd = append(sd, map[string]any{"id": p.ID, "name": "n-" + p.ID, "permission": p.Permission, "status": "active", "errorCodes": []string{}})
			}
			cs = append(cs, map[string]any{"client": c.Client, "async": c.Async, "sharedDrives": sd, "errorCodes": []string{}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"err": nil, "type": "single", "data": map[string]any{"connections": cs, "domainName": "x"}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func start(t *testing.T) (*fakeNAS, *httptest.Server) {
	f := newFakeNAS(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func providerFactories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"unifidrive": providerserver.NewProtocol6WithError(New("test")()),
	}
}

func providerConfig(url string) string {
	return `
provider "unifidrive" {
  url                  = "` + url + `"
  username             = "` + testUsername + `"
  password             = "` + testPassword + `"
  insecure_skip_verify = true
}
`
}

func TestDataSourcesReadOnly(t *testing.T) {
	f, srv := start(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		Steps: []resource.TestStep{{
			Config: providerConfig(srv.URL) + `
data "unifidrive_drives" "all" {}
data "unifidrive_nfs_clients" "all" {}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.unifidrive_drives.all", "drives.#", "4"),
				// sorted by name (byte order): Isolated, Media, backups, jdoe
				resource.TestCheckResourceAttr("data.unifidrive_drives.all", "drives.2.name", "backups"),
				resource.TestCheckResourceAttr("data.unifidrive_drives.all", "drives.0.nfs_isolated", "true"),
				resource.TestCheckResourceAttr("data.unifidrive_drives.all", "drives.2.quota", "500"),
				resource.TestCheckResourceAttr("data.unifidrive_drives.all", "drives.2.nfs_isolated", "false"),
				resource.TestCheckResourceAttr("data.unifidrive_drives.all", "drives.2.encryption_status", "unencrypted"),
				resource.TestCheckResourceAttr("data.unifidrive_drives.all", "drives.3.type", "personal"),
				resource.TestCheckNoResourceAttr("data.unifidrive_drives.all", "drives.3.nfs_isolated"),
				resource.TestCheckResourceAttr("data.unifidrive_nfs_clients.all", "clients.#", "2"),
				resource.TestCheckResourceAttr("data.unifidrive_nfs_clients.all", "clients.0.client", "192.0.2.10"),
				resource.TestCheckResourceAttr("data.unifidrive_nfs_clients.all", "clients.0.async", "true"),
				resource.TestCheckResourceAttr("data.unifidrive_nfs_clients.all", "clients.0.shares.#", "2"),
				resource.TestCheckResourceAttr("data.unifidrive_nfs_clients.all", "clients.0.shares.0.id", "d-backups"),
				resource.TestCheckResourceAttr("data.unifidrive_nfs_clients.all", "clients.0.shares.0.permission", "ro"),
				resource.TestCheckResourceAttr("data.unifidrive_nfs_clients.all", "clients.1.shares.0.name", "n-d-backups"),
			),
		}},
	})
	if f.patchCount() != 0 {
		t.Fatalf("a data source wrote: %d PATCH", f.patchCount())
	}
}

// The provider block may be empty: every setting comes from the environment.
func TestProviderConfigFromEnvironment(t *testing.T) {
	_, srv := start(t)
	t.Setenv(envURL, srv.URL)
	t.Setenv(envUsername, testUsername)
	t.Setenv(envPassword, testPassword)
	t.Setenv(envCACertFile, "")
	t.Setenv(envInsecureSkipVerify, "1")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		Steps: []resource.TestStep{{
			Config: `
provider "unifidrive" {}
data "unifidrive_drives" "all" {}
`,
			Check: resource.TestCheckResourceAttr("data.unifidrive_drives.all", "drives.#", "4"),
		}},
	})
}

func TestProviderConfigErrors(t *testing.T) {
	_, srv := start(t)
	t.Setenv(envURL, "")
	t.Setenv(envUsername, "")
	t.Setenv(envPassword, "")
	t.Setenv(envCACertFile, "")
	cases := []struct{ insecureEnv, hcl, want string }{
		{"", `provider "unifidrive" {}`, `Incomplete UniFi Drive configuration`},
		{"maybe", `provider "unifidrive" {}`, `Invalid environment variable`},
		{"", `
provider "unifidrive" {
  url          = "` + srv.URL + `"
  username     = "` + testUsername + `"
  password     = "` + testPassword + `"
  ca_cert_file = "/nonexistent/ca.pem"
}`, `Unreadable CA certificate`},
	}
	for _, tc := range cases {
		t.Setenv(envInsecureSkipVerify, tc.insecureEnv)
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: providerFactories(),
			Steps: []resource.TestStep{{
				Config:      tc.hcl + "\ndata \"unifidrive_drives\" \"all\" {}\n",
				ExpectError: regexp.MustCompile(tc.want),
			}},
		})
	}
}
