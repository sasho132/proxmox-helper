package snapshots

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"proxmox-helper/internal/pve"
)

// Restore form fields. fieldID only exists when restoring to a new VMID.
const (
	fieldTarget = iota
	fieldID
	fieldStorage
	fieldUnique
	fieldStart
)

func (m *Model) restoreFields() []int {
	if m.restore.newID {
		return []int{fieldTarget, fieldID, fieldStorage, fieldUnique, fieldStart}
	}
	return []int{fieldTarget, fieldStorage, fieldUnique, fieldStart}
}

// restoreStorages are active storages that can hold the backup's disks.
func (m *Model) restoreStorages() []pve.StorageStatus {
	want := "images"
	if m.restore.backup.GuestKind() == pve.KindLXC {
		want = "rootdir"
	}
	var out []pve.StorageStatus
	for _, s := range m.disks {
		if s.Active && s.Enabled && strings.Contains(","+s.Content+",", ","+want+",") {
			out = append(out, s)
		}
	}
	return out
}

// existingTarget is the real guest with the backup's own VMID, if any.
func (m *Model) existingTarget() (pve.Guest, bool) {
	for _, g := range m.real {
		if g.VMID == m.restore.backup.VMID {
			return g, true
		}
	}
	return pve.Guest{}, false
}

func (m *Model) openRestore(b pve.Backup) tea.Cmd {
	g, ok := m.busyGuest(true)
	if !ok {
		return nil
	}
	r := &m.restore
	r.backup, r.source = b, g.VMID // existingTarget reads r.backup: set it first
	_, exists := m.existingTarget()
	// A guest that still exists is more often restored as a copy than
	// overwritten, so default to a new VMID; a deleted one to its own ID.
	r.newID = exists
	r.unique = exists
	r.start = false
	r.storage = 0
	r.origin, r.missing, r.cfgErr = nil, nil, ""
	r.field = 0
	r.err = ""
	r.idTyped = false
	r.idInput.SetValue("")
	r.idInput.Blur()
	m.mode = modeRestore
	bk := m.backend
	return tea.Batch(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		id, err := bk.NextVMID(ctx, 0)
		return nextIDMsg{id: id, err: err}
	}, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cfg, err := bk.BackupConfig(ctx, b)
		return backupCfgMsg{volid: b.Volid, storages: pve.ConfigStorages(cfg, b.GuestKind()), err: err}
	})
}

// applyBackupConfig notes where the backup's disks were. If one of those
// storages is not on this node, or can't hold this kind of guest's disks
// (e.g. "local" without rootdir content), restoring to "original storage"
// fails, so a usable storage is preselected.
func (m *Model) applyBackupConfig(msg backupCfgMsg) {
	r := &m.restore
	if m.mode != modeRestore || msg.volid != r.backup.Volid {
		return
	}
	lxc := r.backup.GuestKind() == pve.KindLXC
	if msg.err != nil {
		r.cfgErr = msg.err.Error()
		if lxc && r.storage == 0 && len(m.restoreStorages()) > 0 {
			r.storage = 1 // a container restore needs an explicit storage
		}
		return
	}
	have := map[string]bool{}
	for _, s := range m.restoreStorages() {
		have[s.Name] = true
	}
	r.origin, r.missing = msg.storages, nil
	for _, st := range msg.storages {
		if !have[st] {
			r.missing = append(r.missing, st)
		}
	}
	if (len(r.missing) > 0 || lxc && len(r.origin) == 0) && r.storage == 0 && len(m.restoreStorages()) > 0 {
		r.storage = 1
	}
}

func (m *Model) handleRestoreKey(msg tea.KeyMsg) tea.Cmd {
	r := &m.restore
	fields := m.restoreFields()
	r.field = min(r.field, len(fields)-1)
	cur := fields[r.field]
	move := func(d int) tea.Cmd {
		r.field = (r.field + d + len(fields)) % len(fields)
		if fields[r.field] == fieldID {
			return r.idInput.Focus()
		}
		r.idInput.Blur()
		return nil
	}
	key := msg.String()
	switch key {
	case "esc":
		m.mode = modeList
		return nil
	case "tab", "down":
		return move(1)
	case "shift+tab", "up":
		return move(-1)
	case "enter":
		return m.submitRestore()
	}
	if cur == fieldID {
		var cmd tea.Cmd
		r.idInput, cmd = r.idInput.Update(msg)
		r.idTyped, r.err = true, ""
		return cmd
	}
	if key != "left" && key != "right" && key != "h" && key != "l" && key != " " {
		return nil
	}
	d := 1
	if key == "left" || key == "h" {
		d = -1
	}
	switch cur {
	case fieldTarget:
		r.newID = !r.newID
		r.unique = r.newID
		r.err = ""
	case fieldStorage:
		n := len(m.restoreStorages()) + 1
		r.storage = (r.storage + d + n) % n
	case fieldUnique:
		r.unique = !r.unique
	case fieldStart:
		r.start = !r.start
	}
	return nil
}

// submitRestore validates the form and asks for confirmation.
func (m *Model) submitRestore() tea.Cmd {
	r := &m.restore
	b := r.backup
	opt := pve.RestoreOptions{VMID: b.VMID, Unique: r.unique, Start: r.start}
	if r.newID {
		id, err := strconv.Atoi(strings.TrimSpace(r.idInput.Value()))
		if err != nil || id < 100 || id > 999999999 {
			r.err = "enter a VMID of 100 or more"
			return nil
		}
		for _, g := range m.guests {
			if g.VMID == id && !isMissing(g) {
				r.err = fmt.Sprintf("VMID %d is already used by %s", id, g.Name)
				return nil
			}
		}
		opt.VMID = id
	}
	if st := m.restoreStorages(); r.storage > 0 && r.storage <= len(st) {
		opt.Storage = st[r.storage-1].Name
	} else if len(r.missing) > 0 {
		r.err = fmt.Sprintf("storage %s can't take these disks here: pick a storage", quoteList(r.missing))
		return nil
	} else if b.GuestKind() == pve.KindLXC {
		// pct restore without --storage does not use the original storage:
		// it defaults to "local", which usually can't hold containers. So
		// "original" means the root disk's storage, passed explicitly.
		if len(r.origin) == 0 {
			r.err = "could not tell where the container's disks were: pick a storage"
			return nil
		}
		opt.Storage = r.origin[0]
	}
	kind := map[pve.Kind]string{pve.KindLXC: "CT", pve.KindQemu: "VM"}[b.GuestKind()]
	when := b.Time.Format("2006-01-02 15:04")
	where := "its original storage"
	if opt.Storage != "" {
		where = opt.Storage
	}

	var text string
	if existing, ok := m.existingTarget(); ok && !r.newID {
		if busy := m.st(existing.VMID).op; busy != "" {
			r.err = fmt.Sprintf("%s is busy: %s", existing.Name, busy)
			return nil
		}
		opt.Force = true
		text = fmt.Sprintf("OVERWRITE %s %d (%s) with the %s backup? Disks, config and snapshots are replaced.",
			kind, existing.VMID, existing.Name, when)
		if existing.Running() {
			text += " Stops it first."
		}
	} else {
		text = fmt.Sprintf("Restore the backup from %s as %s %d on %s?", when, kind, opt.VMID, where)
	}
	if opt.Start {
		text += " Starts it after."
	}
	r.opt = opt
	m.confirm.kind, m.confirm.text = confirmRestore, text
	m.mode = modeConfirm
	return nil
}

func (m *Model) startRestore() tea.Cmd {
	r := m.restore
	src, ok := m.guestByID(r.source)
	if !ok {
		return nil
	}
	b, bk, opt := r.backup, m.backend, r.opt
	existing, exists := m.existingTarget()
	stopFirst := opt.Force && exists && existing.Running()
	label := fmt.Sprintf("restore %s → %d", b.Time.Format("2006-01-02 15:04"), opt.VMID)
	return m.runOp(src, label, backupTimeout, afterOp{guests: true, backups: true, snaps: true, restored: opt.VMID},
		func(ctx context.Context, onLine func(string)) error {
			if !opt.Force {
				// The local list only knows this node; ask the cluster.
				if _, err := bk.NextVMID(ctx, opt.VMID); err != nil {
					return err
				}
			}
			if stopFirst {
				onLine(fmt.Sprintf("stopping %d (%s) before overwriting it…", existing.VMID, existing.Name))
				if err := bk.Do(ctx, existing, pve.ActionStop); err != nil {
					return fmt.Errorf("could not stop the guest: %w", err)
				}
			}
			return bk.RestoreBackup(ctx, b, opt, onLine)
		})
}

func quoteList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "'" + n + "'"
	}
	return strings.Join(q, ", ")
}
