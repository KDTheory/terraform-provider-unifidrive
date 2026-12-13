package client

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

// Drive is a UniFi Drive shared or personal drive.
//
// Fields as returned by GET /drives on a real NAS. Only the ones useful to
// infrastructure as code are kept.
type Drive struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"type,omitempty"`   // "shared" or "personal"
	Status string `json:"status,omitempty"` // "active"...
	Quota  int64  `json:"quota,omitempty"`
	// NFSIsolated: NFS "Isolated" mode. PERMANENT on the NAS: it cannot be
	// turned off again. This client never writes it. Absent (nil) on a
	// personal drive: such a drive is never offered to NFS.
	NFSIsolated *bool       `json:"nfsIsolated,omitempty"`
	Protections Protections `json:"protections"`
	// Storage pool settings, copied from an existing shared drive on
	// creation (string values as returned by a real NAS).
	StoragePoolID    string `json:"storagePoolId,omitempty"`
	DataSync         string `json:"dataSync,omitempty"`
	RecordSize       string `json:"recordSize,omitempty"`
	CompressionLevel string `json:"compressionLevel,omitempty"`
	Deduplication    string `json:"deduplication,omitempty"`
}

// Protections: encryption, snapshots, remote backup.
type Protections struct {
	EncryptionStatus    string `json:"encryptionStatus,omitempty"`
	SnapshotEnabled     bool   `json:"snapshotEnabled"`
	RemoteBackupEnabled bool   `json:"remoteBackupEnabled"`
}

type drivesResponse struct {
	Drives []Drive `json:"drives"`
}

// ListDrives returns every drive, including those in NFS isolated mode.
// Same request as the web UI: GET /drives?expand=...&includeNFSIsolated=true.
// A real NAS answers {"drives":[...]} WITHOUT the {err,type,data} envelope.
func (c *Client) ListDrives(ctx context.Context) ([]Drive, error) {
	q := url.Values{}
	q.Set("expand", "*,groups")
	q.Set("includeNFSIsolated", "true")
	var r drivesResponse
	if err := c.call(ctx, "GET", "/drives?"+q.Encode(), nil, &r); err != nil {
		return nil, err
	}
	// Missing or null: a failed read, never "no drives at all".
	if r.Drives == nil {
		return nil, &APIError{Status: 200, Code: "read", Message: "response without drives: read rejected", Path: "/drives"}
	}
	return r.Drives, nil
}

// DriveByName returns the drive with this name, or an error if there is
// none or more than one.
func (c *Client) DriveByName(ctx context.Context, name string) (Drive, error) {
	ds, err := c.ListDrives(ctx)
	if err != nil {
		return Drive{}, err
	}
	var found []Drive
	for _, d := range ds {
		if d.Name == name {
			found = append(found, d)
		}
	}
	switch len(found) {
	case 0:
		return Drive{}, fmt.Errorf("unifidrive: no drive named %q", name)
	case 1:
		return found[0], nil
	default:
		return Drive{}, fmt.Errorf("unifidrive: %d drives named %q", len(found), name)
	}
}

// DriveByID returns the drive with this id, or ErrDriveNotFound.
func (c *Client) DriveByID(ctx context.Context, id string) (Drive, error) {
	ds, err := c.ListDrives(ctx)
	if err != nil {
		return Drive{}, err
	}
	for _, d := range ds {
		if d.ID == id {
			return d, nil
		}
	}
	return Drive{}, ErrDriveNotFound
}

// Name rules of the Drive web UI (the NAS itself answers HTTP 400 to a name
// with a hyphen; the UI forbids it up front):
//   - forbidden characters: PTN_INVALID_CHARS = [`~!@#$%^&*()\-=+[{\]}\\|;:'",<>\/?\s]
//   - no leading dot, no "..", at most 63 bytes (MAX_LEN);
//   - not a reserved name (GET /api/v1/blacklist, compared in lower case).
const (
	forbiddenChars = "`~!@#$%^&*()-=+[{]}\\|;:'\",<>/?"
	maxNameLen     = 63
)

// reservedNames: system user and group names returned by GET /api/v1/blacklist.
var reservedNames = map[string]bool{
	"_apt":                    true,
	"_chrony":                 true,
	"_dnscrypt-proxy":         true,
	"_lldpd":                  true,
	"_rpc":                    true,
	"_ssh":                    true,
	"adm":                     true,
	"apollo":                  true,
	"audio":                   true,
	"audit":                   true,
	"audit-shipper":           true,
	"avahi":                   true,
	"backup":                  true,
	"bin":                     true,
	"bluetooth":               true,
	"cdrom":                   true,
	"clock":                   true,
	"crontab":                 true,
	"daemon":                  true,
	"debian-inadyn":           true,
	"debian-snmp":             true,
	"dialout":                 true,
	"dip":                     true,
	"disk":                    true,
	"dnsmasq":                 true,
	"ds":                      true,
	"epmd":                    true,
	"fabric-agent":            true,
	"fax":                     true,
	"floppy":                  true,
	"freerad":                 true,
	"freeswitch":              true,
	"frr":                     true,
	"frrvty":                  true,
	"games":                   true,
	"global":                  true,
	"home":                    true,
	"homes":                   true,
	"i2c":                     true,
	"input":                   true,
	"iperf3":                  true,
	"irc":                     true,
	"kmem":                    true,
	"kvm":                     true,
	"list":                    true,
	"lp":                      true,
	"mail":                    true,
	"man":                     true,
	"messagebus":              true,
	"mongodb":                 true,
	"mosquitto":               true, //nolint:misspell // System user name of the MQTT broker.
	"ms":                      true,
	"netdev":                  true,
	"news":                    true,
	"nginx":                   true,
	"nobody":                  true,
	"nogroup":                 true,
	"ntp":                     true,
	"openvpn":                 true,
	"operator":                true,
	"personal-drive":          true,
	"plugdev":                 true,
	"postgres":                true,
	"printers":                true,
	"proxy":                   true,
	"rabbitmq":                true,
	"rdma":                    true,
	"render":                  true,
	"root":                    true,
	"sambashare":              true,
	"sasl":                    true,
	"sgx":                     true,
	"shadow":                  true,
	"src":                     true,
	"ssh":                     true,
	"sshd":                    true,
	"ssl-cert":                true,
	"staff":                   true,
	"statd":                   true,
	"strongswan":              true,
	"stunnel4":                true,
	"sudo":                    true,
	"sync":                    true,
	"sys":                     true,
	"systemd-bus-proxy":       true,
	"systemd-coredump":        true,
	"systemd-journal":         true,
	"systemd-network":         true,
	"systemd-oom":             true,
	"systemd-resolve":         true,
	"systemd-timesync":        true,
	"tape":                    true,
	"tcpdump":                 true,
	"tty":                     true,
	"ucs-agent":               true,
	"ucs-update":              true,
	"ui":                      true,
	"uid":                     true,
	"ulog":                    true,
	"ulp-go":                  true,
	"unifi":                   true,
	"unifi-access":            true,
	"unifi-base":              true,
	"unifi-connect":           true,
	"unifi-core":              true,
	"unifi-credential-server": true,
	"unifi-directory":         true,
	"unifi-drive":             true,
	"unifi-drive-admin":       true,
	"unifi-drive-backup":      true,
	"unifi-drive-nfs":         true,
	"unifi-drive-no-policy":   true,
	"unifi-drive-no-samba":    true,
	"unifi-drive-rsync":       true,
	"unifi-drive-samba-admin": true,
	"unifi-drive-ssh":         true,
	"unifi-homekit":           true,
	"unifi-innerspace":        true,
	"unifi-protect":           true,
	"unifi-protect-ai":        true,
	"unifi-streaming":         true,
	"unifi-talk":              true,
	"unifi-user-assets":       true,
	"uos-go":                  true,
	"users":                   true,
	"utmp":                    true,
	"uucp":                    true,
	"uuidd":                   true,
	"video":                   true,
	"voice":                   true,
	"winbindd_priv":           true,
	"www-data":                true,
}

// ValidateSharedDriveName applies the name rules of the Drive web UI, plus:
// no control character (the name ends up in a URL path,
// PATCH /shared/<name>, and in the NFS export path).
func ValidateSharedDriveName(name string) error {
	invalid := func(why string) error {
		return fmt.Errorf("unifidrive: invalid shared drive name %q: %s", name, why)
	}
	switch {
	case strings.TrimSpace(name) == "":
		return invalid("empty")
	case strings.HasPrefix(name, "."):
		return invalid("starts with a dot")
	case strings.Contains(name, ".."):
		return invalid(`contains ".."`)
	case len(name) > maxNameLen:
		return invalid(fmt.Sprintf("longer than %d bytes", maxNameLen))
	case strings.IndexFunc(name, unicode.IsSpace) >= 0:
		return invalid("contains a space")
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return invalid("contains a control character")
	case strings.ContainsAny(name, forbiddenChars):
		i := strings.IndexAny(name, forbiddenChars)
		return invalid(fmt.Sprintf("character %q forbidden by Drive (letters, digits, _ and . only are recommended)", name[i]))
	case reservedNames[strings.ToLower(name)]:
		return invalid("name reserved by the NAS operating system")
	}
	return nil
}

// ErrDriveNotFound: no drive has this id.
var ErrDriveNotFound = errors.New("unifidrive: drive not found")

// RenameSharedDrive renames a shared drive.
//
// Route used by the web UI: PATCH /api/v1/shared/<current name>
// {"name":"<new name>"}. The drive is addressed by its NAME, so it is read
// again by id right before, and the rename is rejected if it is not a shared
// drive or if the new name already exists.
//
// Warning: the NFS export path (/var/nfs/shared/<Name>) changes with the name.
func (c *Client) RenameSharedDrive(ctx context.Context, id, newName string) error {
	if err := ValidateSharedDriveName(newName); err != nil {
		return err
	}
	ds, err := c.ListDrives(ctx)
	if err != nil {
		return err
	}
	var current *Drive
	for i := range ds {
		if ds[i].ID == id {
			current = &ds[i]
		}
	}
	if current == nil {
		return ErrDriveNotFound
	}
	if current.Type != "shared" {
		return fmt.Errorf("unifidrive: %s is not a shared drive (type %q): rename rejected", id, current.Type)
	}
	if current.Name == newName {
		return nil
	}
	for _, d := range ds {
		if d.ID != id && strings.EqualFold(d.Name, newName) {
			return fmt.Errorf("unifidrive: a drive named %q already exists", d.Name)
		}
	}
	return c.call(ctx, "PATCH", "/shared/"+url.PathEscape(current.Name), map[string]string{"name": newName}, nil)
}

// createBody: ALLOW LIST of the POST /shared body, as sent by the creation
// screen of the Drive web UI. No encryption, no quota (-1 = pool size), no
// member or group, no WORM.
type createBody struct {
	Name                string   `json:"name"`
	StoragePoolID       string   `json:"storagePoolId"`
	Quota               int64    `json:"quota"`
	Members             []string `json:"members"`
	Groups              []string `json:"groups"`
	Security            string   `json:"security"`
	DataSync            string   `json:"dataSync,omitempty"`
	RecordSize          string   `json:"recordSize,omitempty"`
	CompressionLevel    string   `json:"compressionLevel,omitempty"`
	Deduplication       string   `json:"deduplication,omitempty"`
	SambaRecycleEnabled bool     `json:"sambaRecycleEnabled"`
	IsDuplicate         bool     `json:"isDuplicate"`
}

// PlanCreateSharedDrive checks that a shared drive can be created, without
// writing anything, and returns the chosen storage pool and the drive used
// as a template for the pool settings. It fails when the name is invalid or
// already taken (case-insensitively), when the pool is unknown, or when no
// pool is given while the existing shared drives use several.
func PlanCreateSharedDrive(ds []Drive, name, pool string) (string, Drive, error) {
	if err := ValidateSharedDriveName(name); err != nil {
		return "", Drive{}, err
	}
	pools := map[string]Drive{}
	var order []string
	for _, d := range ds {
		if strings.EqualFold(d.Name, name) {
			return "", Drive{}, fmt.Errorf("unifidrive: a drive named %q already exists (id %s): import it instead of creating it", d.Name, d.ID)
		}
		if d.Type == "shared" && d.StoragePoolID != "" {
			if _, seen := pools[d.StoragePoolID]; !seen {
				pools[d.StoragePoolID] = d
				order = append(order, d.StoragePoolID)
			}
		}
	}
	if pool == "" {
		if len(order) != 1 {
			return "", Drive{}, fmt.Errorf("unifidrive: %d storage pools found (%s): set storage_pool_id", len(order), strings.Join(order, ", "))
		}
		pool = order[0]
	}
	template, ok := pools[pool]
	if !ok {
		return "", Drive{}, fmt.Errorf("unifidrive: no shared drive on pool %q: unknown pool", pool)
	}
	return pool, template, nil
}

// CreateSharedDrive creates an empty shared drive, then reads it back by
// name. Route used by the web UI: POST /api/v1/shared. The pool settings
// (dataSync, recordSize, compression, deduplication) are copied from an
// existing shared drive on the same pool.
func (c *Client) CreateSharedDrive(ctx context.Context, name, pool string) (Drive, error) {
	ds, err := c.ListDrives(ctx)
	if err != nil {
		return Drive{}, err
	}
	pool, template, err := PlanCreateSharedDrive(ds, name, pool)
	if err != nil {
		return Drive{}, err
	}
	body := createBody{
		Name: name, StoragePoolID: pool, Quota: -1,
		Members: []string{}, Groups: []string{}, Security: "none",
		DataSync: template.DataSync, RecordSize: template.RecordSize,
		CompressionLevel: template.CompressionLevel, Deduplication: template.Deduplication,
	}
	if err := c.call(ctx, "POST", "/shared", body, nil); err != nil {
		return Drive{}, err
	}
	ds, err = c.ListDrives(ctx)
	if err != nil {
		return Drive{}, fmt.Errorf("unifidrive: shared drive %q created, but reading it back failed: %w", name, err)
	}
	for _, d := range ds {
		if d.Name == name && d.Type == "shared" {
			return d, nil
		}
	}
	return Drive{}, fmt.Errorf("unifidrive: shared drive %q created but not found when reading it back", name)
}
