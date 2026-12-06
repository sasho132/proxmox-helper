package snapshots

import (
	"errors"
	"testing"

	"proxmox-helper/internal/pve"
)

// Opening the restore form must judge "does the target exist" by the
// backup being opened, not the previously opened one: the default decides
// between overwriting a guest and restoring a copy.
func TestOpenRestoreDefaults(t *testing.T) {
	m := New(pve.NewFake())
	m.real = []pve.Guest{{VMID: 100, Name: "pihole", Kind: pve.KindLXC, Status: "running"}}
	m.guests = append(m.real, pve.Guest{VMID: 108, Name: "old-wiki", Kind: pve.KindLXC, Status: missing})

	m.gcur = 1 // deleted guest first
	m.openRestore(pve.Backup{VMID: 108, Volid: "local:backup/vzdump-lxc-108-x.tar.zst"})
	if m.restore.newID {
		t.Error("a deleted guest should default to its own VMID")
	}

	m.mode = modeList
	m.gcur = 0
	m.openRestore(pve.Backup{VMID: 100, Volid: "local:backup/vzdump-lxc-100-x.tar.zst"})
	if !m.restore.newID || !m.restore.unique {
		t.Error("an existing guest should default to a copy with new MACs, not an overwrite")
	}
	m.submitRestore()
	if m.restore.err == "" && m.restore.opt.Force {
		t.Error("the default must never be a forced overwrite")
	}
}

// A backup whose disks were on a storage that can't take container disks
// here (absent, or like "local" without rootdir content) must not default
// to "original storage", which Proxmox rejects with exit 255.
func TestRestoreUnusableOriginalStorage(t *testing.T) {
	m := New(pve.NewFake())
	m.real = []pve.Guest{{VMID: 100, Name: "pihole", Kind: pve.KindLXC, Status: "running"}}
	m.guests = m.real
	m.disks = []pve.StorageStatus{
		{Name: "local", Type: "dir", Content: "backup,iso,vztmpl", Active: true, Enabled: true},
		{Name: "local-lvm", Type: "lvmthin", Content: "images,rootdir", Active: true, Enabled: true},
	}
	b := pve.Backup{VMID: 100, Volid: "local:backup/vzdump-lxc-100-x.tar.zst"}
	for _, c := range []struct {
		origin  []string
		missing string
	}{
		{[]string{"local"}, "local"},     // exists, but no rootdir content
		{[]string{"old-zfs"}, "old-zfs"}, // not on this node
		{[]string{"local-lvm"}, ""},      // fine: keep "original storage"
	} {
		m.mode = modeList
		m.openRestore(b)
		m.applyBackupConfig(backupCfgMsg{volid: b.Volid, storages: c.origin})
		r := m.restore
		got := ""
		if len(r.missing) > 0 {
			got = r.missing[0]
		}
		if got != c.missing {
			t.Errorf("%v: missing %q, want %q", c.origin, got, c.missing)
		}
		wantStorage := 0
		if c.missing != "" {
			wantStorage = 1 // local-lvm preselected
		}
		if r.storage != wantStorage {
			t.Errorf("%v: storage choice %d, want %d", c.origin, r.storage, wantStorage)
		}
	}
}

// pct restore without --storage falls back to "local", not the original
// storage, and fails if local can't hold containers ("storage 'local' does
// not support container directories"). "Original" must pass the root
// disk's storage explicitly.
func TestRestoreContainerOriginalPassesStorage(t *testing.T) {
	m := New(pve.NewFake())
	m.real = []pve.Guest{{VMID: 100, Name: "pihole", Kind: pve.KindLXC, Status: "running"}}
	m.guests = m.real
	m.disks = []pve.StorageStatus{
		{Name: "local", Type: "dir", Content: "backup,iso,vztmpl", Active: true, Enabled: true},
		{Name: "local-lvm", Type: "lvmthin", Content: "images,rootdir", Active: true, Enabled: true},
		{Name: "tank", Type: "zfspool", Content: "images,rootdir", Active: true, Enabled: true},
	}
	b := pve.Backup{VMID: 100, Volid: "local:backup/vzdump-lxc-100-x.tar.zst"}

	m.openRestore(b)
	m.applyBackupConfig(backupCfgMsg{volid: b.Volid, storages: []string{"tank", "local-lvm"}})
	if m.restore.storage != 0 {
		t.Fatalf("usable original storage should stay selected, got %d", m.restore.storage)
	}
	m.restore.idInput.SetValue("200")
	m.submitRestore()
	if m.restore.err != "" || m.restore.opt.Storage != "tank" {
		t.Errorf("original should pass the root disk's storage: storage %q, err %q", m.restore.opt.Storage, m.restore.err)
	}

	// Config unreadable: a storage must be chosen, so one is preselected.
	m.mode = modeList
	m.openRestore(b)
	m.applyBackupConfig(backupCfgMsg{volid: b.Volid, err: errors.New("timeout")})
	if m.restore.storage != 1 {
		t.Errorf("unknown origin should preselect a storage, got %d", m.restore.storage)
	}
}
