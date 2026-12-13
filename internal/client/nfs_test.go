package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

var testDrives = []Drive{
	{ID: "d-backups", Name: "backups", Type: "shared", NFSIsolated: ptr(false)},
	{ID: "d-media", Name: "Media", Type: "shared", NFSIsolated: ptr(false)},
	{ID: "d-isolated", Name: "Isolated", Type: "shared", NFSIsolated: ptr(true)},
}

var testCurrent = NFSSettings{Connections: []NFSConnection{
	{Client: "192.0.2.20", SharedDrives: []NFSSharedDrive{{ID: "d-backups", Permission: "rw"}}},
	{Client: "192.0.2.10", SharedDrives: []NFSSharedDrive{{ID: "d-media", Permission: "rw"}}},
}}

func TestPlanRejectsUndeclaredClient(t *testing.T) {
	_, err := PlanNFS(testCurrent, testDrives, []DeclaredClient{
		{Client: "192.0.2.20", SharedDrives: map[string]string{"d-backups": "rw"}},
	})
	var e *NFSPlanError
	if !errors.As(err, &e) || !strings.Contains(err.Error(), "192.0.2.10") {
		t.Fatalf("expected a rejection for the forgotten client, got %v", err)
	}
}

func TestPlanRejectsUnknownDriveAndBadPermission(t *testing.T) {
	_, err := PlanNFS(testCurrent, testDrives, []DeclaredClient{
		{Client: "192.0.2.20", SharedDrives: map[string]string{"d-missing": "rw"}},
		{Client: "192.0.2.10", SharedDrives: map[string]string{"d-media": "write"}},
	})
	if err == nil || !strings.Contains(err.Error(), "d-missing") || !strings.Contains(err.Error(), `"write"`) {
		t.Fatalf("expected a rejection, got %v", err)
	}
}

func TestPlanRejectsDuplicateAndEmptyClient(t *testing.T) {
	_, err := PlanNFS(testCurrent, testDrives, []DeclaredClient{
		{Client: "192.0.2.20", SharedDrives: map[string]string{"d-backups": "rw"}},
		{Client: " 192.0.2.20 ", SharedDrives: map[string]string{"d-backups": "ro"}},
		{Client: "192.0.2.10", SharedDrives: map[string]string{"d-media": "rw"}},
		{Client: "  "},
	})
	if err == nil || !strings.Contains(err.Error(), "declared twice") || !strings.Contains(err.Error(), "empty client") {
		t.Fatalf("expected a rejection for the duplicate and the empty client, got %v", err)
	}
}

func TestPlanCopiesIsolationWithoutEverCreatingIt(t *testing.T) {
	plan, err := PlanNFS(testCurrent, testDrives, []DeclaredClient{
		{Client: "192.0.2.20", SharedDrives: map[string]string{"d-backups": "rw", "d-isolated": "ro"}},
		{Client: "192.0.2.10", SharedDrives: map[string]string{"d-media": "rw"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range plan.Connections {
		for _, p := range c.SharedDrives {
			if p.NoRootSquash != (p.ID == "d-isolated") {
				t.Fatalf("wrong noRootSquash for %s: %+v", p.ID, p)
			}
		}
	}
}

func TestIsolationLockBlocksForgedList(t *testing.T) {
	forged := NFSSettings{Connections: []NFSConnection{
		{Client: "192.0.2.20", SharedDrives: []NFSSharedDrive{{ID: "d-backups", Permission: "rw", NoRootSquash: true}}},
	}}
	err := CheckNoIsolation(NFSSettings{}, testDrives, forged)
	if err == nil || !strings.Contains(err.Error(), "PERMANENTLY") {
		t.Fatalf("expected a rejection, got %v", err)
	}
}

func TestApplyNFSRejectsForgottenClientWithoutSending(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	_, err := c.ApplyNFS(context.Background(), []DeclaredClient{
		{Client: "192.0.2.20", SharedDrives: map[string]string{"d-backups": "rw"}},
	})
	if err == nil || !strings.Contains(err.Error(), "192.0.2.10") {
		t.Fatalf("expected a rejection, got %v", err)
	}
	if len(f.patches) != 0 {
		t.Fatal("the PATCH was sent despite the forgotten client")
	}
}

func TestPatchAllowListOnly(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	payload, err := c.ApplyNFS(context.Background(), []DeclaredClient{
		{Client: "192.0.2.20", SharedDrives: map[string]string{"d-backups": "ro"}},
		{Client: "192.0.2.10", SharedDrives: map[string]string{"d-media": "rw", "d-isolated": "rw"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// outsideAllowList (fake server) already checked every key sent.
	b, _ := json.Marshal(payload)
	for _, forbidden := range []string{"name", "status", "errorCodes", "encryptionStatus", "nfsIsolated", "domainName"} {
		if strings.Contains(string(b), `"`+forbidden+`"`) {
			t.Fatalf("%s sent: %s", forbidden, b)
		}
	}
	if len(f.patches) != 1 {
		t.Fatalf("expected 1 PATCH, got %d", len(f.patches))
	}
}

func TestNFSReadWithoutNoRootSquashCopiesIsolation(t *testing.T) {
	_, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	payload, err := c.ApplyNFS(context.Background(), []DeclaredClient{
		{Client: "192.0.2.20", SharedDrives: map[string]string{"d-backups": "rw"}},
		{Client: "192.0.2.10", SharedDrives: map[string]string{"d-media": "rw", "d-isolated": "rw"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, conn := range payload.Connections {
		for _, p := range conn.SharedDrives {
			if p.NoRootSquash != (p.ID == "d-isolated") {
				t.Fatalf("wrong noRootSquash for %s: %v", p.ID, p.NoRootSquash)
			}
		}
	}
}

func TestPersonalOrStatelessDriveRejected(t *testing.T) {
	ds := []Drive{{ID: "d-personal", Type: "personal"}, {ID: "d-x", Type: "shared"}}
	_, err := PlanNFS(NFSSettings{}, ds, []DeclaredClient{
		{Client: "198.51.100.1", SharedDrives: map[string]string{"d-personal": "rw", "d-x": "ro"}},
	})
	if err == nil || !strings.Contains(err.Error(), "d-personal") || !strings.Contains(err.Error(), "d-x") {
		t.Fatalf("expected a rejection for both drives, got %v", err)
	}
}

func TestReadDrivesRealFormat(t *testing.T) {
	_, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	ds, err := c.ListDrives(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 5 || ds[4].NFSIsolated == nil || !*ds[4].NFSIsolated || ds[0].NFSIsolated != nil {
		t.Fatalf("read /drives: %+v", ds)
	}
}

func TestFailedReadNoPatch(t *testing.T) {
	failed := []string{"", "{}", `{"code":"X","message":"boom"}`, `{"err":null,"type":"single"}`, `{"err":null,"type":"single","data":null}`, `{"err":null,"type":"single","data":{}}`}
	for _, body := range failed {
		for _, target := range []string{"nfs", "drives"} {
			f, srv := newFake(t)
			b := body
			if target == "nfs" {
				f.nfsBody = &b
			} else {
				f.drivesBody = &b
			}
			c := newTestClient(t, srv, testPassword)
			_, err := c.ApplyNFS(context.Background(), []DeclaredClient{
				{Client: "192.0.2.20", SharedDrives: map[string]string{"d-backups": "rw"}},
			})
			if err == nil {
				t.Fatalf("%s, body %q: expected an error", target, body)
			}
			if len(f.patches) != 0 {
				t.Fatalf("%s, body %q: PATCH sent", target, body)
			}
		}
	}
}

func TestTrulyEmptyNFSListAccepted(t *testing.T) {
	f, srv := newFake(t)
	b := `{"err":null,"type":"single","data":{"connections":[]}}`
	f.nfsBody = &b
	c := newTestClient(t, srv, testPassword)
	n, err := c.ReadNFS(context.Background())
	if err != nil || n.Connections == nil || len(n.Connections) != 0 {
		t.Fatalf("an empty [] list must be accepted: %+v, %v", n, err)
	}
}
