package pve

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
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

func (n *Node) BackupConfig(ctx context.Context, b Backup) (string, error) {
	out, err := run(ctx, "pvesh", "get", "/nodes/"+n.name+"/vzdump/extractconfig",
		"--volume", b.Volid, "--output-format", "json")
	if err != nil {
		return "", err
	}
	var cfg string
	if err := json.Unmarshal(out, &cfg); err != nil {
		return "", fmt.Errorf("parse backup config: %w", err)
	}
	return cfg, nil
}

var (
	lxcVolumeKey  = regexp.MustCompile(`^(rootfs|mp\d+)$`)
	qemuVolumeKey = regexp.MustCompile(`^(scsi|virtio|sata|ide|efidisk|tpmstate)\d+$`)
)

// ConfigStorages lists the storages a backed-up guest's disks were on, from
// its config (BackupConfig), in order and without duplicates. Bind mounts,
// CD-ROMs and snapshot sections are ignored. For VMs the "#qmdump#map"
// lines vzdump writes are used when present: qmrestore goes by those.
func ConfigStorages(cfg string, kind Kind) []string {
	var out []string
	seen := map[string]bool{}
	add := func(st string) {
		if st != "" && !seen[st] {
			seen[st] = true
			out = append(out, st)
		}
	}
	var fromMap, fromKeys []string
	for _, line := range strings.Split(cfg, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			break // snapshot sections follow the current config
		}
		if rest, ok := strings.CutPrefix(line, "#qmdump#map:"); ok {
			// #qmdump#map:<dev>:<drive>:<storage>:<format>:
			if f := strings.Split(rest, ":"); len(f) >= 3 {
				fromMap = append(fromMap, f[2])
			}
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(key, "#") {
			continue
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		isVol := lxcVolumeKey.MatchString(key)
		if kind == KindQemu {
			isVol = qemuVolumeKey.MatchString(key) && !strings.Contains(val, "media=cdrom")
		}
		if !isVol || strings.HasPrefix(val, "/") || strings.HasPrefix(val, "none") {
			continue
		}
		if st, _, ok := strings.Cut(val, ":"); ok {
			fromKeys = append(fromKeys, st)
		}
	}
	src := fromKeys
	if kind == KindQemu && len(fromMap) > 0 {
		src = fromMap
	}
	for _, st := range src {
		add(st)
	}
	return out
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
