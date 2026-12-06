package snapshots

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"proxmox-helper/internal/pve"
	"proxmox-helper/internal/ui/format"
)

func (m *Model) handleListKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	switch key {
	case "up", "k", "down", "j", "pgup", "pgdown", "home", "g", "end", "G":
		m.navigate(key)
		if m.focus == focusGuests {
			return m.refreshCurrent(staleAfter)
		}
	case "enter":
		if m.focus == focusDetail {
			if it, ok := m.currentItem(); ok && it.kind == itBackup {
				return m.openRestore(it.backup)
			}
			return nil
		}
		fallthrough
	case "right", "l":
		if m.focus == focusGuests {
			m.focus = focusDetail
			if _, ok := m.currentItem(); !ok {
				m.icur = m.firstSelectable()
			}
			m.clampItems()
		}
	case "left", "h", "esc":
		m.focus = focusGuests
	case "n":
		return m.openCreate()
	case "b":
		m.openBackup()
	case "z":
		m.requestRollback()
	case "d", "delete":
		m.requestDelete()
	case "L":
		if g, ok := m.currentGuest(); ok {
			m.openLog(g.VMID)
		}
	case "r", "f5":
		m.setNotice("refreshing…", false)
		cmds := []tea.Cmd{m.fetchGuests(), m.fetchBackups(), m.startSpin()}
		for _, g := range m.guests {
			cmds = append(cmds, m.fetchSnaps(g))
		}
		return tea.Batch(cmds...)
	case "X":
		if m.active == 0 {
			m.setNotice("nothing to abort", false)
			return nil
		}
		m.askConfirm(confirmAbort, fmt.Sprintf("Abort %d running operation(s)? A half-done snapshot or backup may need cleanup.", m.active))
	}
	return nil
}

func (m *Model) navigate(key string) {
	if m.focus == focusGuests {
		page := m.paneHeight() - 1
		switch key {
		case "up", "k":
			m.gcur--
		case "down", "j":
			m.gcur++
		case "pgup":
			m.gcur -= page
		case "pgdown":
			m.gcur += page
		case "home", "g":
			m.gcur = 0
		case "end", "G":
			m.gcur = len(m.guests) - 1
		}
		m.clampGuests()
		m.icur, m.ioff = -1, 0
		m.rebuildItems()
		return
	}
	switch key {
	case "up", "k":
		m.moveItem(-1)
	case "down", "j":
		m.moveItem(1)
	case "pgup", "home", "g":
		m.icur = m.firstSelectable()
		m.clampItems()
	case "pgdown", "end", "G":
		for i := len(m.items) - 1; i >= 0; i-- {
			if m.items[i].selectable() {
				m.icur = i
				break
			}
		}
		m.clampItems()
	}
}

// busyGuest returns the selected guest, or false (with a notice) if there
// is none, it already has an operation running, or it no longer exists and
// allowMissing is false.
func (m *Model) busyGuest(allowMissing bool) (pve.Guest, bool) {
	g, ok := m.currentGuest()
	if !ok {
		return g, false
	}
	if isMissing(g) && !allowMissing {
		m.setNotice(m.guestLabel(g.VMID)+" no longer exists; you can only restore or delete its backups", true)
		return g, false
	}
	if op := m.st(g.VMID).op; op != "" {
		m.setNotice(fmt.Sprintf("%s is busy: %s", m.guestLabel(g.VMID), op), true)
		return g, false
	}
	return g, true
}

func (m *Model) askConfirm(kind confirmKind, text string) {
	m.confirm.kind, m.confirm.text = kind, text
	m.mode = modeConfirm
}

// ------------------------------------------------------------- rollback

func (m *Model) requestRollback() {
	it, ok := m.currentItem()
	if m.focus != focusDetail || !ok || it.kind != itSnap || it.snap.Current {
		m.setNotice("select a snapshot on the right (→) to roll back to", true)
		return
	}
	g, ok := m.busyGuest(false)
	if !ok {
		return
	}
	s := it.snap
	text := fmt.Sprintf("Roll back %s to %q (%s)? Everything since then is lost.", m.guestLabel(g.VMID), s.Name, format.Ago(s.Time))
	if g.Running() && !s.VMState {
		text += " It will be stopped."
	}
	m.confirm.vmid, m.confirm.snap = g.VMID, s
	m.askConfirm(confirmRollback, text)
}

func (m *Model) startRollback(start bool) tea.Cmd {
	g, ok := m.guestByID(m.confirm.vmid)
	if !ok {
		return nil
	}
	name := m.confirm.snap.Name
	label := "rollback to " + name
	if start {
		label += " (+start)"
	}
	b := m.backend
	return m.runOp(g, label, snapTimeout, afterOp{snaps: true, guests: true}, func(ctx context.Context, _ func(string)) error {
		return b.RollbackSnapshot(ctx, g, name, start)
	})
}

// --------------------------------------------------------------- delete

func (m *Model) requestDelete() {
	it, ok := m.currentItem()
	if m.focus != focusDetail || !ok || (it.kind == itSnap && it.snap.Current) {
		m.setNotice("select a snapshot or backup on the right (→) to delete", true)
		return
	}
	g, ok := m.busyGuest(true)
	if !ok {
		return
	}
	m.confirm.vmid = g.VMID
	if it.kind == itSnap {
		m.confirm.snap = it.snap
		m.askConfirm(confirmDeleteSnap, fmt.Sprintf("Delete snapshot %q of %s?", it.snap.Name, m.guestLabel(g.VMID)))
		return
	}
	if it.backup.Protected {
		m.setNotice("this backup is protected; unprotect it in the Proxmox UI first", true)
		return
	}
	m.confirm.backup = it.backup
	m.askConfirm(confirmDeleteBackup, fmt.Sprintf("Delete backup %s (%s, %s)?",
		path.Base(it.backup.Volid), format.Bytes(it.backup.Size), it.backup.Time.Format("2006-01-02 15:04")))
}

func (m *Model) handleConfirmKey(msg tea.KeyMsg) tea.Cmd {
	m.mode = modeList
	key := msg.String()
	yes := key == "y" || key == "Y" || key == "enter"
	b := m.backend
	switch m.confirm.kind {
	case confirmRollback:
		if yes || key == "s" {
			return m.startRollback(key == "s")
		}
	case confirmDeleteSnap:
		if yes {
			g, ok := m.guestByID(m.confirm.vmid)
			if !ok {
				return nil
			}
			name := m.confirm.snap.Name
			return m.runOp(g, "delete snapshot "+name, snapTimeout, afterOp{snaps: true}, func(ctx context.Context, _ func(string)) error {
				return b.DeleteSnapshot(ctx, g, name)
			})
		}
	case confirmDeleteBackup:
		if yes {
			g, ok := m.guestByID(m.confirm.vmid)
			if !ok {
				return nil
			}
			bk := m.confirm.backup
			return m.runOp(g, "delete backup "+path.Base(bk.Volid), snapTimeout, afterOp{backups: true}, func(ctx context.Context, _ func(string)) error {
				return b.DeleteBackup(ctx, bk)
			})
		}
	case confirmRestore:
		if yes {
			return m.startRestore()
		}
	case confirmAbort:
		if yes {
			m.cancel()
			m.ctx, m.cancel = context.WithCancel(context.Background())
			m.setNotice("aborting…", true)
		}
	}
	return nil
}

// --------------------------------------------------------- create form

func (m *Model) openCreate() tea.Cmd {
	g, ok := m.busyGuest(false)
	if !ok {
		return nil
	}
	c := &m.create
	c.name.SetValue("snap_" + time.Now().Format("20060102_1504"))
	c.name.CursorEnd()
	c.desc.SetValue("")
	c.vmstate = false
	c.field = 0
	c.err = ""
	m.confirm.vmid = g.VMID
	m.mode = modeCreate
	c.desc.Blur()
	return c.name.Focus()
}

// createFields is 3 when the RAM option applies (a running VM), else 2.
func (m *Model) createFields() int {
	if g, ok := m.guestByID(m.confirm.vmid); ok && g.Kind == pve.KindQemu && g.Running() {
		return 3
	}
	return 2
}

func (m *Model) focusCreateField() tea.Cmd {
	c := &m.create
	c.name.Blur()
	c.desc.Blur()
	switch c.field {
	case 0:
		return c.name.Focus()
	case 1:
		return c.desc.Focus()
	}
	return nil
}

func (m *Model) handleCreateKey(msg tea.KeyMsg) tea.Cmd {
	c := &m.create
	n := m.createFields()
	switch msg.String() {
	case "esc":
		m.mode = modeList
		return nil
	case "tab", "down":
		c.field = (c.field + 1) % n
		return m.focusCreateField()
	case "shift+tab", "up":
		c.field = (c.field + n - 1) % n
		return m.focusCreateField()
	case " ":
		if c.field == 2 {
			c.vmstate = !c.vmstate
			return nil
		}
	case "enter":
		return m.submitCreate()
	}
	var cmd tea.Cmd
	switch c.field {
	case 0:
		c.name, cmd = c.name.Update(msg)
		c.err = ""
	case 1:
		c.desc, cmd = c.desc.Update(msg)
	}
	return cmd
}

func (m *Model) submitCreate() tea.Cmd {
	c := &m.create
	g, ok := m.guestByID(m.confirm.vmid)
	if !ok {
		m.mode = modeList
		return nil
	}
	name := strings.TrimSpace(c.name.Value())
	if err := pve.ValidSnapshotName(name); err != nil {
		c.err = err.Error()
		return nil
	}
	for _, s := range m.st(g.VMID).snaps {
		if s.Name == name {
			c.err = "a snapshot with this name already exists"
			return nil
		}
	}
	desc := strings.TrimSpace(c.desc.Value())
	vmstate := c.vmstate && m.createFields() == 3
	m.mode = modeList
	b := m.backend
	label := "snapshot " + name
	if vmstate {
		label += " (with RAM)"
	}
	return m.runOp(g, label, snapTimeout, afterOp{snaps: true}, func(ctx context.Context, _ func(string)) error {
		return b.CreateSnapshot(ctx, g, name, desc, vmstate)
	})
}

// --------------------------------------------------------- backup form

func (m *Model) openBackup() {
	g, ok := m.busyGuest(false)
	if !ok {
		return
	}
	if len(m.usableStorages()) == 0 {
		m.setNotice("no active storage on this node accepts backups", true)
		return
	}
	m.confirm.vmid = g.VMID
	m.backupForm.field = 0
	m.backupForm.storage = min(m.backupForm.storage, len(m.usableStorages())-1)
	m.mode = modeBackup
}

func (m *Model) usableStorages() []pve.Storage {
	var out []pve.Storage
	for _, s := range m.storages {
		if s.Active {
			out = append(out, s)
		}
	}
	return out
}

func (m *Model) handleBackupKey(msg tea.KeyMsg) tea.Cmd {
	f := &m.backupForm
	st := m.usableStorages()
	switch msg.String() {
	case "esc", "q":
		m.mode = modeList
	case "tab", "down", "j", "shift+tab", "up", "k":
		f.field = 1 - f.field
	case "left", "h":
		if f.field == 0 {
			f.storage = (f.storage + len(st) - 1) % len(st)
		} else {
			f.mode = (f.mode + len(pve.BackupModes) - 1) % len(pve.BackupModes)
		}
	case "right", "l", " ":
		if f.field == 0 {
			f.storage = (f.storage + 1) % len(st)
		} else {
			f.mode = (f.mode + 1) % len(pve.BackupModes)
		}
	case "enter":
		m.mode = modeList
		g, ok := m.guestByID(m.confirm.vmid)
		if !ok || len(st) == 0 {
			return nil
		}
		storage, bmode := st[f.storage], pve.BackupModes[f.mode]
		b := m.backend
		return m.runOp(g, fmt.Sprintf("backup to %s (%s)", storage.Name, bmode), backupTimeout, afterOp{backups: true, guests: true},
			func(ctx context.Context, onLine func(string)) error {
				return b.RunBackup(ctx, g, storage, bmode, onLine)
			})
	}
	return nil
}

// ------------------------------------------------------------------ log

func (m *Model) openLog(vmid int) {
	m.logID = vmid
	m.mode = modeLog
	m.refreshLog()
	m.logView.GotoBottom()
}

func (m *Model) refreshLog() {
	follow := m.logView.AtBottom()
	m.logView.SetContent(format.Wrap(renderLog(m.st(m.logID).log), m.logView.Width-1))
	if follow {
		m.logView.GotoBottom()
	}
}

func (m *Model) handleLogKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "q", "L":
		m.mode = modeList
		return nil
	case "end", "G":
		m.logView.GotoBottom()
		return nil
	case "home", "g":
		m.logView.GotoTop()
		return nil
	}
	var cmd tea.Cmd
	m.logView, cmd = m.logView.Update(msg)
	return cmd
}
