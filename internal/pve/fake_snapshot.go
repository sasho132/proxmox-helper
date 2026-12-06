package pve

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (f *Fake) ensureSnapState() {
	if f.snaps != nil {
		return
	}
	now := time.Now()
	day := 24 * time.Hour
	snap := func(name, parent, desc string, ago time.Duration) Snapshot {
		return Snapshot{Name: name, Parent: parent, Description: desc, Time: now.Add(-ago)}
	}
	f.snaps = map[int][]Snapshot{
		100: {
			snap("fresh_install", "", "clean Debian 12 + pihole", 120*day),
			snap("before_v6", "fresh_install", "before pihole v6 upgrade", 40*day),
			snap("preupd_20261129_031500", "before_v6", "before update by proxmox-helper", 7*day),
		},
		102: {
			snap("ha_2026_10", "", "Home Assistant 2026.10 working", 60*day),
			{Name: "ha_2026_11", Parent: "ha_2026_10", Description: "with RAM", Time: now.Add(-20 * day), VMState: true},
		},
		103: {snap("before_hwaccel", "", "before enabling iGPU passthrough", 15*day)},
		104: {snap("pg15", "", "PostgreSQL 15, before 16 migration", 90*day), snap("pg16", "pg15", "", 30*day)},
	}
	f.storages = []Storage{
		{Name: "local", Type: "dir", Active: true, Avail: 180 * gib, Total: 400 * gib},
		{Name: "pbs", Type: "pbs", Active: true, Avail: 2400 * gib, Total: 4000 * gib},
	}
	f.backups = nil
	for _, g := range f.guests {
		if g.Template {
			continue
		}
		for i := 0; i < 1+g.VMID%3; i++ {
			st := f.storages[i%2]
			t := now.Add(-time.Duration(i*7+1) * day).Truncate(time.Hour).Add(3 * time.Hour)
			f.backups = append(f.backups, Backup{
				Volid:   fakeVolid(st.Name, g, t),
				Storage: st.Name, VMID: g.VMID, Size: g.MaxDisk / 5, Time: t,
				Format: "tar.zst", Notes: g.Name, Protected: i == 2, Subtype: string(g.Kind),
			})
		}
	}
	// A container that was deleted; only its backups are left.
	wiki := Guest{VMID: 108, Name: "old-wiki", Kind: KindLXC, MaxDisk: 8 * gib}
	for i, st := range f.storages {
		t := now.Add(-time.Duration(30+i*14) * day).Truncate(time.Hour).Add(3 * time.Hour)
		f.backups = append(f.backups, Backup{
			Volid: fakeVolid(st.Name, wiki, t), Storage: st.Name, VMID: 108, Size: 1300 << 20, Time: t,
			Format: "tar.zst", Notes: "old-wiki", Subtype: "lxc",
		})
	}
}

func fakeVolid(storage string, g Guest, t time.Time) string {
	kind := "lxc"
	ext := "tar.zst"
	if g.Kind == KindQemu {
		kind, ext = "qemu", "vma.zst"
	}
	if storage == "pbs" {
		return fmt.Sprintf("pbs:backup/%s/%d/%s", map[Kind]string{KindLXC: "ct", KindQemu: "vm"}[g.Kind], g.VMID, t.UTC().Format("2006-01-02T15:04:05Z"))
	}
	return fmt.Sprintf("%s:backup/vzdump-%s-%d-%s.%s", storage, kind, g.VMID, t.Format("2006_01_02-15_04_05"), ext)
}

func (f *Fake) lockedGuest(vmid int) (*Guest, error) {
	for i := range f.guests {
		if f.guests[i].VMID == vmid {
			return &f.guests[i], nil
		}
	}
	return nil, fmt.Errorf("guest %d does not exist", vmid)
}

func (f *Fake) Snapshots(ctx context.Context, g Guest) ([]Snapshot, error) {
	if err := sleep(ctx, 100+rand.IntN(300)); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureSnapState()
	list := append([]Snapshot(nil), f.snaps[g.VMID]...)
	cur := Snapshot{Name: "current", Description: "You are here!", Current: true}
	if len(list) > 0 {
		cur.Parent = f.current(g.VMID)
	}
	return append(list, cur), nil
}

// current is the snapshot the live state descends from.
func (f *Fake) current(vmid int) string {
	if f.parents == nil {
		f.parents = map[int]string{}
	}
	if p, ok := f.parents[vmid]; ok {
		return p
	}
	list := f.snaps[vmid]
	if len(list) == 0 {
		return ""
	}
	return list[len(list)-1].Name
}

func (f *Fake) CreateSnapshot(ctx context.Context, g Guest, name, desc string, vmstate bool) error {
	if err := ValidSnapshotName(name); err != nil {
		return err
	}
	if err := sleep(ctx, 800+rand.IntN(1200)); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureSnapState()
	if g.VMID == 101 {
		return fmt.Errorf("pct snapshot 101 %s: snapshot feature is not available", name)
	}
	for _, s := range f.snaps[g.VMID] {
		if s.Name == name {
			return fmt.Errorf("snapshot name '%s' already used", name)
		}
	}
	f.snaps[g.VMID] = append(f.snaps[g.VMID], Snapshot{
		Name: name, Description: desc, Parent: f.current(g.VMID), Time: time.Now(), VMState: vmstate && g.Kind == KindQemu,
	})
	f.parents[g.VMID] = name
	return nil
}

func (f *Fake) RollbackSnapshot(ctx context.Context, g Guest, name string, start bool) error {
	if err := sleep(ctx, 1000+rand.IntN(1500)); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureSnapState()
	found := false
	vmstate := false
	for _, s := range f.snaps[g.VMID] {
		if s.Name == name {
			found, vmstate = true, s.VMState
		}
	}
	if !found {
		return fmt.Errorf("snapshot '%s' does not exist", name)
	}
	f.current(g.VMID)
	f.parents[g.VMID] = name
	gg, err := f.lockedGuest(g.VMID)
	if err != nil {
		return err
	}
	if start || vmstate {
		gg.Status = "running"
	} else {
		gg.Status = "stopped"
	}
	return nil
}

func (f *Fake) DeleteSnapshot(ctx context.Context, g Guest, name string) error {
	if err := sleep(ctx, 600+rand.IntN(800)); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureSnapState()
	list := f.snaps[g.VMID]
	for i, s := range list {
		if s.Name != name {
			continue
		}
		// Children are re-parented to the deleted snapshot's parent.
		for j := range list {
			if list[j].Parent == name {
				list[j].Parent = s.Parent
			}
		}
		if f.current(g.VMID) == name {
			f.parents[g.VMID] = s.Parent
		}
		f.snaps[g.VMID] = append(list[:i:i], list[i+1:]...)
		return nil
	}
	return fmt.Errorf("snapshot '%s' does not exist", name)
}

func (f *Fake) BackupStorages(ctx context.Context) ([]Storage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureSnapState()
	return append([]Storage(nil), f.storages...), nil
}

func (f *Fake) Backups(ctx context.Context, storage string) ([]Backup, error) {
	if err := sleep(ctx, 150+rand.IntN(250)); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureSnapState()
	var out []Backup
	for _, b := range f.backups {
		if b.Storage == storage {
			out = append(out, b)
		}
	}
	return out, nil
}

func (f *Fake) DeleteBackup(ctx context.Context, b Backup) error {
	if err := sleep(ctx, 500); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, x := range f.backups {
		if x.Volid == b.Volid {
			if x.Protected {
				return fmt.Errorf("pvesm free %s: unable to delete protected backup", b.Volid)
			}
			f.backups = append(f.backups[:i:i], f.backups[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("volume %s does not exist", b.Volid)
}

func (f *Fake) RunBackup(ctx context.Context, g Guest, st Storage, mode string, onLine func(string)) error {
	say := func(s string) {
		if onLine != nil {
			onLine(time.Now().Format("2006-01-02 15:04:05") + " " + s)
		}
	}
	kind := map[Kind]string{KindLXC: "lxc", KindQemu: "qemu"}[g.Kind]
	say(fmt.Sprintf("INFO: starting new backup job: vzdump %d --storage %s --mode %s", g.VMID, st.Name, mode))
	say(fmt.Sprintf("INFO: Starting Backup of VM %d (%s)", g.VMID, kind))
	say(fmt.Sprintf("INFO: CT Name: %s", g.Name))
	say(fmt.Sprintf("INFO: backup mode: %s", mode))
	if mode == "stop" && g.Running() {
		say("INFO: stopping virtual guest")
	}
	for p := 10; p <= 100; p += 10 + rand.IntN(15) {
		if err := sleep(ctx, 250+rand.IntN(300)); err != nil {
			say("ERROR: Backup of VM " + g.ID() + " failed - interrupted by signal")
			return err
		}
		say(fmt.Sprintf("INFO: %3d%% (%s of %s) in %ds", p, fmtGiB(g.MaxDisk*int64(p)/100), fmtGiB(g.MaxDisk), p/8))
	}
	if g.VMID == 106 && st.Name == "pbs" {
		say("ERROR: Backup of VM 106 failed - PBS: datastore 'main' is full")
		return fmt.Errorf("vzdump %d: exit 255: datastore 'main' is full", g.VMID)
	}
	now := time.Now()
	f.mu.Lock()
	f.ensureSnapState()
	f.backups = append(f.backups, Backup{
		Volid: fakeVolid(st.Name, g, now), Storage: st.Name, VMID: g.VMID, Size: g.MaxDisk / 5, Time: now, Format: "tar.zst", Notes: g.Name,
		Subtype: string(g.Kind),
	})
	f.mu.Unlock()
	say("INFO: archive file size: " + fmtGiB(g.MaxDisk/5))
	say(fmt.Sprintf("INFO: Finished Backup of VM %d (00:00:%02d)", g.VMID, 3+rand.IntN(20)))
	say("INFO: Backup job finished successfully")
	return nil
}

func fmtGiB(b int64) string {
	return strings.TrimSuffix(fmt.Sprintf("%.2f", float64(b)/gib), "0") + "GiB"
}

func (f *Fake) RestoreBackup(ctx context.Context, b Backup, opt RestoreOptions, onLine func(string)) error {
	f.mu.Lock()
	existing, _ := f.lockedGuest(opt.VMID)
	var old Guest
	if existing != nil {
		old = *existing
	}
	f.mu.Unlock()
	kind := b.GuestKind()
	label := map[Kind]string{KindLXC: "CT", KindQemu: "VM"}[kind]
	if existing != nil {
		if !opt.Force {
			return fmt.Errorf("unable to restore %s %d - %s %d already exists", label, opt.VMID, label, opt.VMID)
		}
		if old.Running() {
			return fmt.Errorf("unable to restore %s %d - %s is running", label, opt.VMID, label)
		}
	}
	storage := opt.Storage
	if storage == "" && kind == KindLXC {
		// Like pct restore: no --storage means "local", which can't hold
		// containers on this node.
		return fmt.Errorf("storage: storage 'local' does not support container directories")
	}
	if storage == "" {
		cfg, _ := f.BackupConfig(ctx, b)
		for _, st := range ConfigStorages(cfg, kind) {
			if !fakeStorageExists(st) {
				onLine(fmt.Sprintf("recovering backed-up configuration from '%s'", b.Volid))
				return fmt.Errorf("unable to restore %s %d - storage '%s' does not exist", label, opt.VMID, st)
			}
		}
		storage = "local-lvm"
	}
	if kind == KindLXC {
		onLine(fmt.Sprintf("recovering backed-up configuration from '%s'", b.Volid))
		onLine(fmt.Sprintf("  Logical volume \"vm-%d-disk-0\" created.", opt.VMID))
		onLine("extracting archive '" + b.Volid + "'")
	} else {
		onLine(fmt.Sprintf("restore vma archive: zstd -q -d -c %s | vma extract -v -r /var/tmp/vzdumptmp.fifo - /var/tmp/vzdumptmp", b.Volid))
		onLine(fmt.Sprintf("new volume ID is '%s:vm-%d-disk-0'", storage, opt.VMID))
	}
	for p := 5; p <= 100; p += 7 + rand.IntN(10) {
		if err := sleep(ctx, 150+rand.IntN(250)); err != nil {
			return err
		}
		onLine(fmt.Sprintf("progress %d%% (read %s of %s)", p, fmtGiB(b.Size*int64(p)/100), fmtGiB(b.Size)))
	}
	if kind == KindLXC {
		onLine("Total bytes read: " + strconv.FormatInt(b.Size, 10))
		onLine("Detected container architecture: amd64")
	}
	if opt.Unique {
		onLine("regenerating MAC addresses")
	}
	onLine("rescan volumes...")

	f.mu.Lock()
	defer f.mu.Unlock()
	status := "stopped"
	if opt.Start {
		status = "running"
	}
	name := b.Notes
	if name == "" {
		name = fmt.Sprintf("restored-%d", opt.VMID)
	}
	g := Guest{VMID: opt.VMID, Name: name, Kind: kind, Status: status, Node: "pve-fake", MaxCPU: 2,
		MaxMem: 2 * gib, MaxDisk: max(b.Size*4, 4*gib)}
	if existing != nil {
		g = old
		g.Status = status
	}
	if e, _ := f.lockedGuest(opt.VMID); e != nil {
		*e = g
	} else {
		f.guests = append(f.guests, g)
		sort.Slice(f.guests, func(i, j int) bool { return f.guests[i].VMID < f.guests[j].VMID })
	}
	// A restore replaces the disks, so old snapshots are gone.
	delete(f.snaps, opt.VMID)
	delete(f.parents, opt.VMID)
	return nil
}

// BackupConfig: the old-wiki container (108) was on a storage this node no
// longer has, so restoring it to its original storage fails.
func (f *Fake) BackupConfig(ctx context.Context, b Backup) (string, error) {
	if err := sleep(ctx, 150); err != nil {
		return "", err
	}
	if b.GuestKind() == KindLXC {
		st := "local-lvm"
		if b.VMID == 108 {
			st = "old-zfs"
		}
		return fmt.Sprintf("arch: amd64\ncores: 2\nhostname: ct%d\nmemory: 1024\nrootfs: %s:vm-%d-disk-0,size=8G\nmp0: /mnt/media,mp=/media\n", b.VMID, st, b.VMID), nil
	}
	return fmt.Sprintf("#qmdump#map:scsi0:drive-scsi0:local-lvm:raw:\nboot: order=scsi0\nide2: local:iso/debian-12.iso,media=cdrom\nmemory: 4096\nscsi0: local-lvm:vm-%d-disk-0,size=32G\n", b.VMID), nil
}

func fakeStorageExists(name string) bool {
	switch name {
	case "local", "local-lvm", "nfs-media", "pbs", "tank":
		return true
	}
	return false
}

func (f *Fake) NextVMID(ctx context.Context, want int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	used := map[int]bool{}
	for _, g := range f.guests {
		used[g.VMID] = true
	}
	if want > 0 {
		if used[want] {
			return 0, fmt.Errorf("VMID %d is already in use", want)
		}
		return want, nil
	}
	for id := 100; ; id++ {
		if !used[id] {
			return id, nil
		}
	}
}
