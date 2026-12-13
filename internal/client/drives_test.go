package client

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestRenameSharedDrive(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	ctx := context.Background()
	// Name with a space: addressed by name in the URL, so it must be escaped.
	if err := c.RenameSharedDrive(ctx, "d-docs", "Docs"); err != nil {
		t.Fatal(err)
	}
	if err := c.RenameSharedDrive(ctx, "d-media", "Media_new"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.renames, ",") != "My Docs->Docs,Media->Media_new" {
		t.Fatalf("renames: %v", f.renames)
	}
	// Same name: nothing is sent.
	if err := c.RenameSharedDrive(ctx, "d-media", "Media_new"); err != nil || len(f.renames) != 2 {
		t.Fatalf("useless rename sent: %v %v", err, f.renames)
	}
}

func TestRenameSharedDriveRejected(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	ctx := context.Background()
	cases := []struct{ id, name, want string }{
		{"d-personal", "X", "not a shared drive"},
		{"d-media", "BACKUPS", "already exists"},
		{"d-media", " ", "invalid"},
		{"d-media", "a/b", "invalid"},
		{"d-media", "..", "invalid"},
		{"d-media", ".", "invalid"},
		{"d-media", " X", "invalid"},
		{"d-media", "X ", "invalid"},
		{"d-media", "a%2f", "invalid"},
		{"d-media", "a?b", "invalid"},
		{"d-media", "a#b", "invalid"},
		{"d-media", "a\nb", "invalid"},
		{"d-media", "my-share", "'-' forbidden"},
		{"d-media", "a b", "space"},
		{"d-media", ".cache", "dot"},
		{"d-media", "ROOT", "reserved"},
		{"d-media", "unifi-drive", "forbidden"},
		{"d-media", strings.Repeat("a", 64), "bytes"},
	}
	for _, tc := range cases {
		err := c.RenameSharedDrive(ctx, tc.id, tc.name)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s -> %q: expected rejection %q, got %v", tc.id, tc.name, tc.want, err)
		}
	}
	if err := c.RenameSharedDrive(ctx, "d-unknown", "X"); !errors.Is(err, ErrDriveNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if len(f.renames) != 0 {
		t.Fatalf("rename sent despite the rejection: %v", f.renames)
	}
}

func TestCreateSharedDrive(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	d, err := c.CreateSharedDrive(context.Background(), "projects", "")
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "d-new-projects" || d.Type != "shared" {
		t.Fatalf("drive read back: %+v", d)
	}
	if len(f.creates) != 1 {
		t.Fatalf("%d POST, expected 1", len(f.creates))
	}
	got := f.creates[0]
	want := map[string]any{
		"name": "projects", "storagePoolId": "pool-1", "quota": float64(-1),
		"members": []any{}, "groups": []any{}, "security": "none",
		"dataSync": "standard", "recordSize": "128K", "compressionLevel": "lz4", "deduplication": "off",
		"sambaRecycleEnabled": false, "isDuplicate": false,
	}
	if len(got) != len(want) {
		t.Fatalf("POST keys: %v", got)
	}
	for k, v := range want {
		if fmt.Sprint(got[k]) != fmt.Sprint(v) {
			t.Fatalf("POST %s = %v, expected %v", k, got[k], v)
		}
	}
}

func TestCreateSharedDriveRejected(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	ctx := context.Background()
	cases := []struct{ name, pool, want string }{
		{"media", "", "already exists"},
		{"..", "", "invalid"},
		{"scratch", "pool-x", "unknown pool"},
	}
	for _, tc := range cases {
		if _, err := c.CreateSharedDrive(ctx, tc.name, tc.pool); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%q/%q: expected rejection %q, got %v", tc.name, tc.pool, tc.want, err)
		}
	}
	if len(f.creates) != 0 {
		t.Fatalf("POST sent despite the rejection: %v", f.creates)
	}
}

func TestPlanCreateSharedDriveSeveralPools(t *testing.T) {
	ds := []Drive{
		{ID: "a", Name: "A", Type: "shared", StoragePoolID: "p1"},
		{ID: "b", Name: "B", Type: "shared", StoragePoolID: "p2"},
	}
	if _, _, err := PlanCreateSharedDrive(ds, "C", ""); err == nil || !strings.Contains(err.Error(), "set storage_pool_id") {
		t.Fatalf("expected a rejection, got %v", err)
	}
	if p, m, err := PlanCreateSharedDrive(ds, "C", "p2"); err != nil || p != "p2" || m.ID != "b" {
		t.Fatalf("expected p2: %v %v %v", p, m, err)
	}
}

// A 400 without an {err} envelope keeps its body in the error.
func TestCreateSharedDrive400KeepsBody(t *testing.T) {
	_, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	_, err := c.CreateSharedDrive(context.Background(), "reject_400", "")
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") || !strings.Contains(err.Error(), "invalid shared drive name") {
		t.Fatalf("expected the 400 body in the error, got %v", err)
	}
}

func TestErrorExcerptIsTruncated(t *testing.T) {
	long := strings.Repeat("x", 2*errorExcerptLen)
	if got := excerpt([]byte(long), errorExcerptLen); len(got) != errorExcerptLen {
		t.Fatalf("excerpt length %d, expected %d", len(got), errorExcerptLen)
	}
	if got := excerpt([]byte("a\n  b"), errorExcerptLen); got != "a b" {
		t.Fatalf("excerpt not on one line: %q", got)
	}
}

func TestDriveByName(t *testing.T) {
	_, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	ctx := context.Background()
	d, err := c.DriveByName(ctx, "Media")
	if err != nil || d.ID != "d-media" {
		t.Fatalf("expected d-media, got %+v, %v", d, err)
	}
	if _, err := c.DriveByName(ctx, "missing"); err == nil || !strings.Contains(err.Error(), "no drive named") {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestValidNames(t *testing.T) {
	for _, n := range []string{"projects", "Media", "media", "backups", "scratch", "a.b", strings.Repeat("a", 63)} {
		if err := ValidateSharedDriveName(n); err != nil {
			t.Fatalf("%q rejected: %v", n, err)
		}
	}
}
