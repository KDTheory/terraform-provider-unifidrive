package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// NFS permissions of UniFi Drive.
//
// Format used by the "Services > NFS" screen of the Drive web UI:
//
//	PATCH /services/nfs/advanced-settings
//	{"connections":[{"client":"192.0.2.20","async":false,
//	   "sharedDrives":[{"id":"<driveId>","permission":"rw","noRootSquash":false}]}]}
//
// The list sent REPLACES the whole list on the NAS: a forgotten client loses
// its access. The web UI always sends the whole list.
//
// noRootSquash = true is the "Isolated" choice of the web UI. On a drive that
// is not isolated yet, it triggers the PERMANENT switch to Isolated mode
// (dialog "This change is permanent and cannot be undone"). This client
// therefore never lets anyone choose noRootSquash: it copies the current
// nfsIsolated state of the drive.

// Permission of a client on a shared drive.
const (
	PermissionRW = "rw"
	PermissionRO = "ro"
)

// NFSSharedDrive is a shared drive as seen by an NFS client.
//
// A real NAS returns id, name, permission, status, encryptionStatus and
// errorCodes, and NOT noRootSquash. The extra fields are read-only: the PATCH
// only sends the allow list id, permission, noRootSquash (see MarshalJSON).
type NFSSharedDrive struct {
	ID           string `json:"id"`
	Permission   string `json:"permission"`
	NoRootSquash bool   `json:"noRootSquash"`
	// Read-only, never sent.
	Name   string `json:"name,omitempty"`
	Status string `json:"status,omitempty"`
}

// NFSConnection is an NFS client (IP address or host name) and its drives.
// Also returned, and ignored: errorCodes (read-only).
type NFSConnection struct {
	Client       string           `json:"client"`
	Async        bool             `json:"async"`
	SharedDrives []NFSSharedDrive `json:"sharedDrives"`
}

// MarshalJSON: allow list of the PATCH, nothing else is sent.
func (p NFSSharedDrive) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		ID           string `json:"id"`
		Permission   string `json:"permission"`
		NoRootSquash bool   `json:"noRootSquash"`
	}{p.ID, p.Permission, p.NoRootSquash})
}

// MarshalJSON: allow list of the PATCH, nothing else is sent.
func (c NFSConnection) MarshalJSON() ([]byte, error) {
	sd := c.SharedDrives
	if sd == nil {
		sd = []NFSSharedDrive{}
	}
	return json.Marshal(struct {
		Client       string           `json:"client"`
		Async        bool             `json:"async"`
		SharedDrives []NFSSharedDrive `json:"sharedDrives"`
	}{c.Client, c.Async, sd})
}

// NFSSettings is the complete list of NFS clients of the NAS.
// The NAS also returns domainName, maxProtocolVersion and security: they are
// neither read nor sent (the PATCH only carries connections).
type NFSSettings struct {
	Connections []NFSConnection `json:"connections"`
}

// ReadNFS returns the complete list of NFS clients.
func (c *Client) ReadNFS(ctx context.Context) (NFSSettings, error) {
	var r NFSSettings
	if err := c.call(ctx, "GET", "/services/nfs/advanced-settings", nil, &r); err != nil {
		return NFSSettings{}, err
	}
	// A truly empty list is []; missing or null is a failed read. Taking it
	// for "no clients" would wipe the whole NAS list on the next PATCH.
	if r.Connections == nil {
		return NFSSettings{}, &APIError{Status: 200, Code: "read", Message: "response without connections: read rejected (protects the NFS list)", Path: "/services/nfs/advanced-settings"}
	}
	return r, nil
}

// ApplyNFS is the ONLY NFS write path. It takes the complete declaration,
// reads the NAS state right before (clients and drives), builds the list with
// PlanNFS (which rejects any forgotten client and any isolation), then
// replaces the NAS list. It returns the list that was sent.
func (c *Client) ApplyNFS(ctx context.Context, declared []DeclaredClient) (NFSSettings, error) {
	current, err := c.ReadNFS(ctx)
	if err != nil {
		return NFSSettings{}, err
	}
	drives, err := c.ListDrives(ctx)
	if err != nil {
		return NFSSettings{}, err
	}
	payload, err := PlanNFS(current, drives, declared)
	if err != nil {
		return NFSSettings{}, err
	}
	if err := CheckNoIsolation(current, drives, payload); err != nil {
		return NFSSettings{}, err
	}
	return payload, c.call(ctx, "PATCH", "/services/nfs/advanced-settings", payload, nil)
}

// DeclaredClient is what the user declares for one NFS client.
// noRootSquash is deliberately absent.
type DeclaredClient struct {
	Client       string
	Async        bool
	SharedDrives map[string]string // drive id -> "rw" or "ro"
}

// NFSPlanError lists what makes an NFS plan unsafe.
type NFSPlanError struct {
	Problems []string
}

func (e *NFSPlanError) Error() string {
	return "unifidrive: NFS plan rejected:\n  - " + strings.Join(e.Problems, "\n  - ")
}

// PlanNFS builds the list to send to the NAS from the current state and the
// COMPLETE declaration. It fails (NFSPlanError) when:
//   - a client present on the NAS is not declared (it would lose its access);
//   - a declared drive does not exist;
//   - a permission is neither "rw" nor "ro";
//   - a client is declared twice.
//
// noRootSquash is copied from the nfsIsolated state of each drive: never a
// switch to Isolated mode.
func PlanNFS(current NFSSettings, drives []Drive, declared []DeclaredClient) (NFSSettings, error) {
	var problems []string
	isolated := isolationStates(drives)
	seen := map[string]bool{}
	for _, dc := range declared {
		key := normalize(dc.Client)
		if key == "" {
			problems = append(problems, "empty client")
			continue
		}
		if seen[key] {
			problems = append(problems, fmt.Sprintf("client %s declared twice", dc.Client))
		}
		seen[key] = true
		for id, perm := range dc.SharedDrives {
			if _, ok := isolated[id]; !ok {
				problems = append(problems, fmt.Sprintf("client %s: drive %s unknown on the NAS, or without an nfsIsolated state (personal drive?)", dc.Client, id))
			}
			if perm != PermissionRW && perm != PermissionRO {
				problems = append(problems, fmt.Sprintf("client %s: permission %q (expected rw or ro)", dc.Client, perm))
			}
		}
	}
	for _, c := range current.Connections {
		if !seen[normalize(c.Client)] {
			problems = append(problems, fmt.Sprintf("client %s exists on the NAS but is not declared: it would lose its access", c.Client))
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return NFSSettings{}, &NFSPlanError{Problems: problems}
	}

	out := NFSSettings{Connections: make([]NFSConnection, 0, len(declared))}
	for _, dc := range declared {
		conn := NFSConnection{Client: strings.TrimSpace(dc.Client), Async: dc.Async, SharedDrives: []NFSSharedDrive{}}
		ids := make([]string, 0, len(dc.SharedDrives))
		for id := range dc.SharedDrives {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			conn.SharedDrives = append(conn.SharedDrives, NFSSharedDrive{ID: id, Permission: dc.SharedDrives[id], NoRootSquash: isolated[id]})
		}
		out.Connections = append(out.Connections, conn)
	}
	if err := CheckNoIsolation(current, drives, out); err != nil {
		return NFSSettings{}, err
	}
	return out, nil
}

// CheckNoIsolation is the last lock before any write: no drive that is not
// isolated yet may receive noRootSquash = true.
func CheckNoIsolation(_ NFSSettings, drives []Drive, payload NFSSettings) error {
	isolated := isolationStates(drives)
	for _, c := range payload.Connections {
		for _, p := range c.SharedDrives {
			if p.NoRootSquash && !isolated[p.ID] {
				return errors.New("unifidrive: rejected: noRootSquash=true on drive " + p.ID +
					" would switch it to NFS Isolated mode PERMANENTLY")
			}
		}
	}
	return nil
}

// isolationStates: drive id -> nfsIsolated, only for shared drives whose
// state the NAS reports. A drive missing from the map is rejected by PlanNFS
// and can never receive noRootSquash = true.
func isolationStates(drives []Drive) map[string]bool {
	isolated := map[string]bool{}
	for _, d := range drives {
		if d.Type == "shared" && d.NFSIsolated != nil {
			isolated[d.ID] = *d.NFSIsolated
		}
	}
	return isolated
}

func normalize(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
