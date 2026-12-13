package client

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestReadWithSession(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	ctx := context.Background()

	ds, err := c.ListDrives(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 5 || ds[4].NFSIsolated == nil || !*ds[4].NFSIsolated {
		t.Fatalf("drives read: %+v", ds)
	}
	n, err := c.ReadNFS(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A real NAS does not return noRootSquash on read: always false here.
	if len(n.Connections) != 2 || n.Connections[1].SharedDrives[1].Name != "n-d-isolated" || n.Connections[1].SharedDrives[1].NoRootSquash {
		t.Fatalf("NFS read: %+v", n)
	}
	if f.logins != 1 {
		t.Fatalf("expected a single login, got %d", f.logins)
	}
}

func TestWrongPasswordDoesNotLeak(t *testing.T) {
	_, srv := newFake(t)
	c := newTestClient(t, srv, "wrong-password")
	_, err := c.ListDrives(context.Background())
	var e *APIError
	if !errors.As(err, &e) || e.Status != 401 || e.Path != "/api/auth/login" {
		t.Fatalf("expected a login error, got %v", err)
	}
	if strings.Contains(err.Error(), "wrong-password") {
		t.Fatal("the password appears in the error")
	}
}

func TestExpiredSessionLogsInAgainOnce(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	ctx := context.Background()
	if _, err := c.ListDrives(ctx); err != nil {
		t.Fatal(err)
	}
	f.expire = true
	if _, err := c.ListDrives(ctx); err != nil {
		t.Fatal(err)
	}
	if f.logins != 2 {
		t.Fatalf("expected 2 logins, got %d", f.logins)
	}
}

func TestExplicitLogin(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	if err := c.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListDrives(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.logins != 1 {
		t.Fatalf("expected 1 login, got %d", f.logins)
	}
}

func TestWriteFollowsRenewedCSRFToken(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	ctx := context.Background()
	current, err := c.ReadNFS(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(current.Connections) != 2 {
		t.Fatalf("read: %+v", current)
	}
	if _, err := c.ApplyNFS(ctx, []DeclaredClient{
		{Client: "192.0.2.20", SharedDrives: map[string]string{"d-backups": "rw"}},
		{Client: "192.0.2.10", SharedDrives: map[string]string{"d-media": "ro", "d-isolated": "rw"}},
	}); err != nil {
		t.Fatalf("write rejected (CSRF?): %v", err)
	}
	if len(f.patches) != 1 {
		t.Fatalf("expected 1 write, got %d", len(f.patches))
	}
	byID := map[string]NFSSharedDrive{}
	for _, p := range f.nfs.Connections[1].SharedDrives {
		byID[p.ID] = p
	}
	if byID["d-media"].Permission != "ro" {
		t.Fatalf("permission not written: %+v", f.nfs)
	}
	// The already isolated drive keeps noRootSquash = true (otherwise the NAS would change it).
	if !byID["d-isolated"].NoRootSquash || byID["d-media"].NoRootSquash {
		t.Fatalf("wrong noRootSquash: %+v", byID)
	}
}

func TestParallelCallsSingleSession(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, testPassword)
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.ListDrives(ctx); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if f.logins != 1 {
		t.Fatalf("expected 1 login for 10 parallel calls, got %d", f.logins)
	}
}

func TestHTTPSRequired(t *testing.T) {
	_, err := New(Config{URL: "http://192.0.2.10", Username: "u", Password: "p"})
	if err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("expected a rejection, got %v", err)
	}
}

func TestNewMissingSettings(t *testing.T) {
	cases := []struct {
		cfg  Config
		want string
	}{
		{Config{}, "missing URL"},
		{Config{URL: "https://192.0.2.10"}, "missing username or password"},
		{Config{URL: "https://192.0.2.10", Username: "u", Password: "p", CAPEM: []byte("not a certificate")}, "unreadable CA certificate"},
	}
	for _, tc := range cases {
		if _, err := New(tc.cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%+v: expected %q, got %v", tc.cfg, tc.want, err)
		}
	}
}

func TestWrongPasswordSingleAttemptEvenInParallel(t *testing.T) {
	f, srv := newFake(t)
	c := newTestClient(t, srv, "wrong-password")
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = c.ListDrives(context.Background())
		}()
	}
	wg.Wait()
	if _, err := c.ReadNFS(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
	if f.attempts != 1 {
		t.Fatalf("expected a single login attempt, got %d", f.attempts)
	}
}
