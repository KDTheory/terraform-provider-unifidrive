package client

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const (
	testUsername = "terraform"
	testPassword = "test-secret"
)

// fakeNAS mimics unifi-core + Drive, with the formats returned by a real NAS:
// /drives without envelope, read-only NFS fields, no noRootSquash on read.
// It requires the session and the CSRF token like a real NAS, and rejects
// API keys on Drive routes.
type fakeNAS struct {
	t        *testing.T
	mu       sync.Mutex
	drives   []Drive
	nfs      NFSSettings
	token    int // number of the current CSRF token
	session  string
	logins   int
	attempts int
	patches  []NFSSettings
	renames  []string // "old->new"
	creates  []map[string]any
	expire   bool // the next Drive request answers 401
	password string
	// raw body forced for GETs (simulates a failed read)
	nfsBody    *string
	drivesBody *string
}

func newFake(t *testing.T) (*fakeNAS, *httptest.Server) {
	f := &fakeNAS{t: t, password: testPassword,
		drives: []Drive{
			{ID: "d-personal", Name: "jdoe", Type: "personal", Status: "active"},
			{ID: "d-docs", Name: "My Docs", Type: "shared", Status: "active", NFSIsolated: ptr(false)},
			{ID: "d-backups", Name: "backups", Type: "shared", Status: "active", NFSIsolated: ptr(false)},
			{ID: "d-media", Name: "Media", Type: "shared", Status: "active", NFSIsolated: ptr(false),
				StoragePoolID: "pool-1", DataSync: "standard", RecordSize: "128K", CompressionLevel: "lz4", Deduplication: "off"},
			{ID: "d-isolated", Name: "Isolated", Type: "shared", Status: "active", NFSIsolated: ptr(true)},
		},
		nfs: NFSSettings{Connections: []NFSConnection{
			{Client: "192.0.2.20", SharedDrives: []NFSSharedDrive{{ID: "d-backups", Permission: "rw"}}},
			{Client: "192.0.2.10", SharedDrives: []NFSSharedDrive{{ID: "d-media", Permission: "rw"}, {ID: "d-isolated", Permission: "rw", NoRootSquash: true}}},
		}},
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func ptr(b bool) *bool { return &b }

// nfsView: the GET response of a real NAS, with its read-only fields and
// without noRootSquash.
func (f *fakeNAS) nfsView() map[string]any {
	cs := []map[string]any{}
	for _, c := range f.nfs.Connections {
		sd := []map[string]any{}
		for _, p := range c.SharedDrives {
			sd = append(sd, map[string]any{"id": p.ID, "name": "n-" + p.ID, "permission": p.Permission,
				"status": "active", "encryptionStatus": "unencrypted", "errorCodes": []string{}})
		}
		cs = append(cs, map[string]any{"client": c.Client, "async": c.Async, "sharedDrives": sd, "errorCodes": []string{}})
	}
	return map[string]any{"connections": cs, "domainName": "localdomain", "maxProtocolVersion": "4.2", "security": "sys"}
}

// PATCH allow list: any other field is a client bug.
var (
	allowedRoot       = map[string]bool{"connections": true}
	allowedConnection = map[string]bool{"client": true, "async": true, "sharedDrives": true}
	allowedDrive      = map[string]bool{"id": true, "permission": true, "noRootSquash": true}
)

func outsideAllowList(raw []byte) []string {
	var r map[string]json.RawMessage
	_ = json.Unmarshal(raw, &r)
	var extra []string
	for k := range r {
		if !allowedRoot[k] {
			extra = append(extra, k)
		}
	}
	var cs []map[string]json.RawMessage
	_ = json.Unmarshal(r["connections"], &cs)
	for _, c := range cs {
		for k := range c {
			if !allowedConnection[k] {
				extra = append(extra, k)
			}
		}
		var sd []map[string]json.RawMessage
		_ = json.Unmarshal(c["sharedDrives"], &sd)
		for _, p := range sd {
			for k := range p {
				if !allowedDrive[k] {
					extra = append(extra, k)
				}
			}
		}
	}
	return extra
}

func (f *fakeNAS) csrf() string { return "csrf-" + string(rune('a'+f.token%26)) }

func writeEnvelope(w http.ResponseWriter, code int, data any, err map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	env := map[string]any{"type": "single", "data": data, "err": nil}
	if err != nil {
		env["err"] = err
	}
	_ = json.NewEncoder(w).Encode(env)
}

func (f *fakeNAS) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/api/auth/login" {
		f.attempts++
		var c map[string]any
		_ = json.NewDecoder(r.Body).Decode(&c)
		if r.Method != http.MethodPost || c["username"] != testUsername || c["password"] != f.password {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"code":"AUTHENTICATION_FAILED_INVALID_CREDENTIALS"}`)
			return
		}
		f.logins++
		f.token++
		f.session = "session-" + f.csrf()
		http.SetCookie(w, &http.Cookie{Name: "TOKEN", Value: f.session, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
		w.Header().Set("X-CSRF-Token", f.csrf())
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"username":"`+testUsername+`"}`)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/proxy/drive/api/v1/") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	cookie, _ := r.Cookie("TOKEN")
	if f.expire || cookie == nil || cookie.Value != f.session {
		f.expire = false
		if r.Header.Get("X-API-KEY") != "" {
			writeEnvelope(w, http.StatusForbidden, nil, map[string]string{"msg": "invalid auth user ID"})
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet && r.Header.Get("X-CSRF-Token") != f.csrf() {
		writeEnvelope(w, http.StatusForbidden, nil, map[string]string{"msg": "CSRF", "code": "ErrCSRF"})
		return
	}
	// A real NAS may renew the token on every response.
	f.token++
	w.Header().Set("X-Updated-Csrf-Token", f.csrf())

	path := strings.TrimPrefix(r.URL.Path, "/proxy/drive/api/v1")
	switch {
	case path == "/drives" && r.Method == http.MethodGet:
		if r.URL.Query().Get("includeNFSIsolated") != "true" {
			f.t.Errorf("includeNFSIsolated missing: isolated drives would be invisible")
		}
		if f.drivesBody != nil {
			_, _ = io.WriteString(w, *f.drivesBody)
			return
		}
		// Like a real NAS: no envelope.
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"drives": f.drives})
	case path == "/services/nfs/advanced-settings" && r.Method == http.MethodGet:
		if f.nfsBody != nil {
			_, _ = io.WriteString(w, *f.nfsBody)
			return
		}
		writeEnvelope(w, http.StatusOK, f.nfsView(), nil)
	case path == "/services/nfs/advanced-settings" && r.Method == http.MethodPatch:
		raw, _ := io.ReadAll(r.Body)
		if extra := outsideAllowList(raw); len(extra) > 0 {
			f.t.Errorf("PATCH outside the allow list: %v", extra)
		}
		var n NFSSettings
		if err := json.Unmarshal(raw, &n); err != nil {
			writeEnvelope(w, http.StatusBadRequest, nil, map[string]string{"msg": "json"})
			return
		}
		f.patches = append(f.patches, n)
		f.nfs = n
		writeEnvelope(w, http.StatusOK, nil, nil)
	case path == "/shared" && r.Method == http.MethodPost:
		var c map[string]any
		_ = json.NewDecoder(r.Body).Decode(&c)
		name, _ := c["name"].(string)
		if name == "reject_400" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"message":"invalid shared drive name"}`)
			return
		}
		pool, _ := c["storagePoolId"].(string)
		f.creates = append(f.creates, c)
		f.drives = append(f.drives, Drive{ID: "d-new-" + name, Name: name, Type: "shared", Status: "active",
			NFSIsolated: ptr(false), StoragePoolID: pool})
		writeEnvelope(w, http.StatusOK, nil, nil)
	case strings.HasPrefix(path, "/shared/") && r.Method == http.MethodPatch:
		oldName, _ := url.PathUnescape(strings.TrimPrefix(path, "/shared/"))
		var c map[string]any
		_ = json.NewDecoder(r.Body).Decode(&c)
		newName, _ := c["name"].(string)
		if len(c) != 1 || newName == "" {
			f.t.Errorf("PATCH /shared: unexpected body %v", c)
		}
		for i := range f.drives {
			if f.drives[i].Name == oldName && f.drives[i].Type == "shared" {
				f.drives[i].Name = newName
				f.renames = append(f.renames, oldName+"->"+newName)
				writeEnvelope(w, http.StatusOK, nil, nil)
				return
			}
		}
		writeEnvelope(w, http.StatusNotFound, nil, map[string]string{"msg": "shared drive not found"})
	default:
		writeEnvelope(w, http.StatusNotFound, nil, map[string]string{"msg": "route not found", "code": "ErrNotFound"})
	}
}

func newTestClient(t *testing.T, srv *httptest.Server, password string) *Client {
	t.Helper()
	c, err := New(Config{URL: srv.URL, Username: testUsername, Password: password, InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
