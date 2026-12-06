package pve

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// GuestKind tells whether a backup holds a container or a VM, from the
// storage's subtype or else from the archive name.
func (b Backup) GuestKind() Kind {
	switch b.Subtype {
	case "lxc":
		return KindLXC
	case "qemu":
		return KindQemu
	}
	if strings.Contains(b.Volid, "-lxc-") || strings.Contains(b.Volid, "backup/ct/") {
		return KindLXC
	}
	return KindQemu
}

// RestoreOptions controls a restore.
type RestoreOptions struct {
	VMID    int    // target VMID
	Storage string // target storage for the disks; "" keeps the original storages
	Force   bool   // overwrite an existing guest with this VMID
	Unique  bool   // give the restored guest new MAC addresses
	Start   bool   // start it when the restore finishes
}

func (n *Node) RestoreBackup(ctx context.Context, b Backup, opt RestoreOptions, onLine func(string)) error {
	var name string
	var args []string
	id := strconv.Itoa(opt.VMID)
	if b.GuestKind() == KindLXC {
		name, args = "pct", []string{"restore", id, b.Volid}
	} else {
		name, args = "qmrestore", []string{b.Volid, id}
	}
	if opt.Storage != "" {
		args = append(args, "--storage", opt.Storage)
	}
	lxc := b.GuestKind() == KindLXC
	for _, f := range []struct {
		flag string
		on   bool
	}{
		{"--force", opt.Force},
		{"--unique", opt.Unique},
		// pct restore can start the container; qmrestore has no such
		// option (it exits 255 on it), so VMs are started with qm below.
		{"--start", opt.Start && lxc},
	} {
		if f.on {
			args = append(args, f.flag, "1")
		}
	}
	if _, err := stream(ctx, onLine, name, args...); err != nil {
		return err
	}
	if opt.Start && !lxc {
		onLine(fmt.Sprintf("starting VM %d…", opt.VMID))
		if _, err := stream(ctx, onLine, "qm", "start", id); err != nil {
			return fmt.Errorf("restored, but the VM did not start: %w", err)
		}
	}
	return nil
}

// NextVMID returns the lowest free VMID in the cluster (want 0), or checks
// that want is free.
func (n *Node) NextVMID(ctx context.Context, want int) (int, error) {
	args := []string{"get", "/cluster/nextid", "--output-format", "json"}
	if want > 0 {
		args = append(args, "--vmid", strconv.Itoa(want))
	}
	out, err := run(ctx, "pvesh", args...)
	if err != nil {
		if want > 0 {
			return 0, fmt.Errorf("VMID %d is already in use", want)
		}
		return 0, err
	}
	id, err := strconv.Atoi(strings.Trim(strings.TrimSpace(string(out)), `"`))
	if err != nil {
		return 0, fmt.Errorf("unexpected nextid output %q", out)
	}
	return id, nil
}
