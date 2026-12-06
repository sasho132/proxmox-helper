package snapshots

import (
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
