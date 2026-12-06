package pve

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"time"
)

// Snapshot is one snapshot of a guest. The pseudo-entry Proxmox calls
// "current" (the live state) has Current set.
type Snapshot struct {
	Name        string
	Description string
	Parent      string
	Time        time.Time // zero for Current
	VMState     bool      // VM snapshot includes RAM
	Current     bool
}

// Storage is a storage that can hold backups.
type Storage struct {
	Name   string
	Type   string // dir, nfs, pbs, ...
	Active bool
	Avail  int64
	Total  int64
}

// Backup is one vzdump archive on a storage.
type Backup struct {
	Volid     string // storage:backup/vzdump-lxc-100-2026_12_01-03_00_02.tar.zst
	Storage   string
	VMID      int
	Size      int64
	Time      time.Time
	Format    string
	Notes     string
	Protected bool
	Subtype   string // lxc or qemu, when the storage reports it
}

// BackupModes are vzdump's --mode values, least disruptive first.
var BackupModes = []string{"snapshot", "suspend", "stop"}

var snapNameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{1,39}$`)

// ValidSnapshotName reports whether Proxmox accepts name: a letter, then
// letters, digits, _ or -, 2 to 40 characters.
func ValidSnapshotName(name string) error {
	if name == "current" {
		return fmt.Errorf(`"current" is reserved`)
	}
	if !snapNameRE.MatchString(name) {
		return fmt.Errorf("name must start with a letter and use only letters, digits, _ and - (2-40 chars)")
	}
	return nil
}

// ------------------------------------------------------------- real node

func (n *Node) Snapshots(ctx context.Context, g Guest) ([]Snapshot, error) {
	out, err := run(ctx, "pvesh", "get", fmt.Sprintf("/nodes/%s/%s/%d/snapshot", n.name, g.Kind, g.VMID), "--output-format", "json")
	if err != nil {
		return nil, err
	}
	return parseSnapshots(out)
}

func parseSnapshots(data []byte) ([]Snapshot, error) {
	var raw []struct {
		Name        string  `json:"name"`
		Description string  `json:"description"`
		Parent      string  `json:"parent"`
		SnapTime    float64 `json:"snaptime"`
		VMState     float64 `json:"vmstate"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse snapshots: %w", err)
	}
	out := make([]Snapshot, 0, len(raw))
	for _, r := range raw {
		s := Snapshot{Name: r.Name, Description: r.Description, Parent: r.Parent, VMState: r.VMState != 0}
		if r.Name == "current" {
			s.Current = true
		} else if r.SnapTime > 0 {
			s.Time = time.Unix(int64(r.SnapTime), 0)
		}
		out = append(out, s)
	}
	// Oldest first, the live state last.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Current != out[j].Current {
			return out[j].Current
		}
		return out[i].Time.Before(out[j].Time)
	})
	return out, nil
}

func (n *Node) CreateSnapshot(ctx context.Context, g Guest, name, desc string, vmstate bool) error {
	args := []string{"snapshot", g.ID(), name}
	if desc != "" {
		args = append(args, "--description", desc)
	}
	if g.Kind == KindQemu && vmstate {
		args = append(args, "--vmstate", "1")
	}
	_, err := run(ctx, g.Tool(), args...)
	return err
}

func (n *Node) RollbackSnapshot(ctx context.Context, g Guest, name string, start bool) error {
	args := []string{"rollback", g.ID(), name}
	if start {
		args = append(args, "--start", "1")
	}
	_, err := run(ctx, g.Tool(), args...)
	return err
}

func (n *Node) DeleteSnapshot(ctx context.Context, g Guest, name string) error {
	_, err := run(ctx, g.Tool(), "delsnapshot", g.ID(), name)
	return err
}

func (n *Node) BackupStorages(ctx context.Context) ([]Storage, error) {
	out, err := run(ctx, "pvesh", "get", "/nodes/"+n.name+"/storage", "--content", "backup", "--enabled", "1", "--output-format", "json")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Storage string  `json:"storage"`
		Type    string  `json:"type"`
		Active  float64 `json:"active"`
		Avail   float64 `json:"avail"`
		Total   float64 `json:"total"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parse storages: %w", err)
	}
	st := make([]Storage, 0, len(raw))
	for _, r := range raw {
		st = append(st, Storage{Name: r.Storage, Type: r.Type, Active: r.Active != 0, Avail: int64(r.Avail), Total: int64(r.Total)})
	}
	sort.Slice(st, func(i, j int) bool { return st[i].Name < st[j].Name })
	return st, nil
}

func (n *Node) Backups(ctx context.Context, storage string) ([]Backup, error) {
	out, err := run(ctx, "pvesh", "get", "/nodes/"+n.name+"/storage/"+storage+"/content", "--content", "backup", "--output-format", "json")
	if err != nil {
		return nil, err
	}
	return parseBackups(out, storage)
}

func parseBackups(data []byte, storage string) ([]Backup, error) {
	var raw []struct {
		Volid     string  `json:"volid"`
		VMID      float64 `json:"vmid"`
		Size      float64 `json:"size"`
		CTime     float64 `json:"ctime"`
		Format    string  `json:"format"`
		Notes     string  `json:"notes"`
		Protected float64 `json:"protected"`
		Subtype   string  `json:"subtype"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse backups: %w", err)
	}
	out := make([]Backup, 0, len(raw))
	for _, r := range raw {
		out = append(out, Backup{
			Volid: r.Volid, Storage: storage, VMID: int(r.VMID), Size: int64(r.Size),
			Time: time.Unix(int64(r.CTime), 0), Format: r.Format, Notes: r.Notes, Protected: r.Protected != 0, Subtype: r.Subtype,
		})
	}
	return out, nil
}

func (n *Node) DeleteBackup(ctx context.Context, b Backup) error {
	_, err := run(ctx, "pvesm", "free", b.Volid)
	return err
}

func (n *Node) RunBackup(ctx context.Context, g Guest, storage Storage, mode string, onLine func(string)) error {
	args := []string{g.ID(), "--storage", storage.Name, "--mode", mode, "--notes-template", "{{guestname}}"}
	if storage.Type != "pbs" {
		args = append(args, "--compress", "zstd")
	}
	_, err := stream(ctx, onLine, "vzdump", args...)
	return err
}
