package snapshots

import (
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"proxmox-helper/internal/pve"
	"proxmox-helper/internal/ui/format"
	"proxmox-helper/internal/ui/theme"
)

var (
	cursorStyle    = lipgloss.NewStyle().Background(theme.CursorB).Bold(true)
	cursorDimStyle = lipgloss.NewStyle().Background(theme.CursorB)
)

func (m *Model) Help() string {
	switch m.mode {
	case modeConfirm:
		if m.confirm.kind == confirmRollback {
			return theme.Help("y", "roll back", "s", "roll back + start", "n/esc", "cancel")
		}
		return theme.Help("y", "confirm", "n/esc", "cancel")
	case modeCreate:
		return theme.Help("tab", "next field", "space", "toggle", "enter", "create", "esc", "cancel")
	case modeBackup:
		return theme.Help("↑/↓", "field", "←/→", "change", "enter", "start backup", "esc", "cancel")
	case modeLog:
		return theme.Help("↑/↓", "scroll", "G", "follow", "esc", "back")
	case modeRestore:
		return theme.Help("↑/↓", "field", "←/→/space", "change", "enter", "restore…", "esc", "cancel")
	}
	pairs := []string{"n", "new snapshot", "b", "backup"}
	if m.focus == focusDetail {
		if it, ok := m.currentItem(); ok && it.kind == itBackup {
			pairs = append(pairs, "enter", "restore")
		}
		pairs = append(pairs, "z", "rollback", "d", "delete", "←", "guests")
	} else {
		pairs = append(pairs, "→", "snapshots")
	}
	pairs = append(pairs, "L", "log", "r", "refresh")
	if m.active > 0 {
		pairs = append([]string{"X", "abort"}, pairs...)
	}
	return theme.Help(pairs...)
}

func (m *Model) View() string {
	switch m.mode {
	case modeRestore:
		return m.viewRestore()
	case modeCreate:
		return m.viewCreate()
	case modeBackup:
		return m.viewBackup()
	case modeLog:
		return m.viewLog()
	}
	if !m.loaded {
		if m.listErr != nil {
			return "\n " + theme.Err.Render("Cannot list guests: "+m.listErr.Error())
		}
		return "\n " + m.spinner.View() + " Loading guests…"
	}

	lw := min(max(m.width*2/5, 30), 44)
	rw := max(m.width-lw-3, 10)
	left := m.leftPane(lw)
	right := m.rightPane(rw)
	sep := theme.Faint.Render(" │ ")

	var b strings.Builder
	for i := 0; i < m.paneHeight(); i++ {
		b.WriteString(padTo(left[i], lw))
		b.WriteString(sep)
		b.WriteString(right[i])
		b.WriteByte('\n')
	}
	b.WriteString(m.statusLine())
	return b.String()
}

func padTo(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(w-lipgloss.Width(s), 0))
}

// highlight re-renders a line as plain text on the cursor background.
func highlight(s string, w int, strong bool) string {
	plain := ansi.Strip(s)
	plain = ansi.Truncate(plain, w, "…")
	plain += strings.Repeat(" ", max(w-lipgloss.Width(plain), 0))
	if strong {
		return cursorStyle.Render(plain)
	}
	return cursorDimStyle.Render(plain)
}

// ----------------------------------------------------------------- left

func (m *Model) leftPane(w int) []string {
	h := m.paneHeight()
	lines := make([]string, 0, h)
	nameW := max(w-22, 6)
	lines = append(lines, theme.Header.Render(fmt.Sprintf(" %5s %-*s %-2s %1s %4s %4s", "VMID", nameW, "NAME", "", "", "SNAP", "BAK")))
	end := min(m.goff+h-1, len(m.guests))
	for i := m.goff; i < end; i++ {
		g := m.guests[i]
		s := m.st(g.VMID)
		dot := theme.Faint.Render("○")
		if g.Running() {
			dot = theme.OK.Render("●")
		}
		if isMissing(g) {
			dot = theme.Err.Render("✗")
		}
		if s.op != "" {
			dot = theme.Warn.Render(m.spinner.View())
		}
		snaps := theme.Faint.Render(fmt.Sprintf("%4s", "·"))
		if isMissing(g) {
			snaps = theme.Faint.Render(fmt.Sprintf("%4s", "-"))
		} else if s.loaded {
			snaps = fmt.Sprintf("%4d", s.snapCount())
		} else if s.err != nil {
			snaps = theme.Err.Render(fmt.Sprintf("%4s", "!"))
		}
		baks := theme.Faint.Render(fmt.Sprintf("%4s", "·"))
		if m.backupsLoaded {
			baks = fmt.Sprintf("%4d", len(m.backups[g.VMID]))
		}
		kind := theme.Info.Render("CT")
		if g.Kind == pve.KindQemu {
			kind = lipgloss.NewStyle().Foreground(theme.Accent).Render("VM")
		}
		name := padTo(g.Name, nameW)
		if isMissing(g) {
			name = theme.Faint.Italic(true).Render(name)
		}
		line := fmt.Sprintf(" %s %s %s %s %s %s",
			lipgloss.NewStyle().Bold(true).Render(fmt.Sprintf("%5d", g.VMID)),
			name, kind, dot, snaps, baks)
		if i == m.gcur {
			line = highlight(line, w, m.focus == focusGuests)
		}
		lines = append(lines, line)
	}
	if len(m.guests) == 0 {
		lines = append(lines, " "+theme.Faint.Render("No guests on this node."))
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines
}

// ---------------------------------------------------------------- right

func (m *Model) rightPane(w int) []string {
	h := m.paneHeight()
	lines := make([]string, 0, h)
	g, ok := m.currentGuest()
	if !ok {
		for len(lines) < h {
			lines = append(lines, "")
		}
		return lines
	}
	lines = append(lines, ansi.Truncate(m.detailTitle(g), w, "…"))

	nameW := 0
	for _, it := range m.items {
		if it.kind == itSnap {
			nameW = max(nameW, lipgloss.Width(it.prefix+it.snap.Name))
		}
	}
	nameW = min(max(nameW, 8), 36)
	storW := 0
	for _, s := range m.storages {
		storW = max(storW, len(s.Name))
	}

	end := min(m.ioff+h-1, len(m.items))
	for i := m.ioff; i < end; i++ {
		line := m.renderItem(m.items[i], nameW, storW)
		if i == m.icur && m.focus == focusDetail {
			line = highlight(line, w, true)
		} else {
			line = ansi.Truncate(line, w, "…")
		}
		lines = append(lines, line)
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines
}

func (m *Model) detailTitle(g pve.Guest) string {
	status := theme.Faint.Render("○ " + g.Status)
	if g.Running() {
		status = theme.OK.Render("● running")
	}
	if isMissing(g) {
		status = theme.Err.Render("✗ deleted") + theme.Faint.Render(" · only backups remain")
	}
	t := theme.Title.Render(fmt.Sprintf("%s %d %s", g.KindLabel(), g.VMID, g.Name)) + "  " + status
	if list := m.backups[g.VMID]; len(list) > 0 {
		t += theme.Faint.Render(" · last backup " + format.Ago(list[0].Time))
	}
	if s := m.st(g.VMID); s.op != "" {
		op := fmt.Sprintf("%s %s %s", m.spinner.View(), s.op, format.Duration(time.Since(s.opStarted)))
		if s.lastLine != "" {
			op += " · " + s.lastLine
		}
		t += "  " + theme.Warn.Render(op)
	}
	return t
}

func (m *Model) renderItem(it item, nameW, storW int) string {
	switch it.kind {
	case itSection:
		return theme.Header.Render(it.text)
	case itNote:
		if strings.HasPrefix(it.text, "✗") {
			return "  " + theme.Err.Render(it.text)
		}
		return "  " + theme.Faint.Render(it.text)
	case itSnap:
		s := it.snap
		tree := theme.Faint.Render(it.prefix)
		if s.Current {
			return " " + tree + theme.OK.Bold(true).Render("● NOW") + theme.Faint.Render("  you are here")
		}
		name := lipgloss.NewStyle().Foreground(theme.Blue).Bold(true).Render(s.Name)
		pad := strings.Repeat(" ", max(nameW-lipgloss.Width(it.prefix+s.Name), 0))
		line := " " + tree + name + pad + "  " + theme.Faint.Render(fmt.Sprintf("%s %9s", s.Time.Format("2006-01-02 15:04"), format.Ago(s.Time)))
		if s.VMState {
			line += " " + theme.Warn.Render("RAM")
		}
		if s.Description != "" {
			line += "  " + theme.Faint.Italic(true).Render(firstLine(s.Description))
		}
		return line
	case itBackup:
		b := it.backup
		line := fmt.Sprintf(" %s %9s  %6s  %-*s  ", b.Time.Format("2006-01-02 15:04"), format.Ago(b.Time),
			format.Bytes(b.Size), storW, b.Storage)
		label := b.Notes
		if label == "" {
			label = path.Base(b.Volid)
		}
		line += theme.Faint.Render(label)
		if b.Protected {
			line += " " + theme.Warn.Render("protected")
		}
		return line
	}
	return ""
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return l
}

func (m *Model) statusLine() string {
	if m.mode == modeConfirm {
		return " " + theme.Warn.Render(m.confirm.text)
	}
	if m.notice != "" && time.Since(m.noticeAt) < 10*time.Second {
		if m.noticeErr {
			return " " + theme.Err.Render("✗ "+m.notice)
		}
		return " " + theme.OK.Render("✓ "+m.notice)
	}
	if m.listErr != nil {
		return " " + theme.Err.Render(m.listErr.Error())
	}
	return ""
}

// ----------------------------------------------------------------- forms

func (m *Model) formTitle(title string) string {
	g, _ := m.guestByID(m.confirm.vmid)
	return " " + theme.Title.Render(title) + theme.Faint.Render(fmt.Sprintf("  %s %d %s", g.KindLabel(), g.VMID, g.Name)) + "\n\n"
}

func field(active bool, label, value string) string {
	cur := "   "
	l := theme.Faint.Render(fmt.Sprintf("%-13s", label))
	if active {
		cur = theme.Title.Render(" › ")
		l = lipgloss.NewStyle().Bold(true).Render(fmt.Sprintf("%-13s", label))
	}
	return cur + l + value + "\n"
}

func (m *Model) viewCreate() string {
	c := &m.create
	var b strings.Builder
	b.WriteString(m.formTitle("New snapshot"))
	b.WriteString(field(c.field == 0, "Name", c.name.View()))
	b.WriteString(field(c.field == 1, "Description", c.desc.View()))
	if m.createFields() == 3 {
		box := "[ ]"
		if c.vmstate {
			box = theme.OK.Render("[x]")
		}
		b.WriteString(field(c.field == 2, "Include RAM", box+theme.Faint.Render("  resume exactly where it was; slower and larger")))
	}
	b.WriteByte('\n')
	if c.err != "" {
		b.WriteString("   " + theme.Err.Render("✗ "+c.err) + "\n\n")
	}
	b.WriteString("   " + theme.Faint.Render("Snapshots live on the guest's disk storage (LVM-thin, ZFS, Ceph RBD or qcow2).") + "\n")
	b.WriteString("   " + theme.Faint.Render("Names: a letter first, then letters, digits, _ or - (2-40 characters).") + "\n")
	return b.String()
}

var modeHelp = map[string]string{
	"snapshot": "live, no downtime",
	"suspend":  "pauses the guest briefly",
	"stop":     "stops the guest for the backup, then starts it again",
}

func (m *Model) viewBackup() string {
	f := &m.backupForm
	st := m.usableStorages()
	var b strings.Builder
	b.WriteString(m.formTitle("Backup now"))
	if len(st) == 0 {
		return b.String() + "   " + theme.Err.Render("no active backup storage")
	}
	s := st[f.storage]
	free := ""
	if s.Total > 0 {
		free = fmt.Sprintf("  %s · %s free of %s", s.Type, format.Bytes(s.Avail), format.Bytes(s.Total))
	}
	b.WriteString(field(f.field == 0, "Storage", "‹ "+theme.Info.Render(s.Name)+" ›"+theme.Faint.Render(free)))
	mode := pve.BackupModes[f.mode]
	b.WriteString(field(f.field == 1, "Mode", "‹ "+theme.Info.Render(mode)+" ›"+theme.Faint.Render("  "+modeHelp[mode])))
	b.WriteString("\n   " + theme.Faint.Render("Runs vzdump (zstd, or PBS's own compression); the guest name becomes the backup note.") + "\n")
	b.WriteString("   " + theme.Faint.Render("Progress shows in the title line; press L for the full output.") + "\n")
	return b.String()
}

func (m *Model) viewLog() string {
	g, _ := m.guestByID(m.logID)
	head := " " + theme.Title.Render(fmt.Sprintf("Log · %s %d %s", g.KindLabel(), g.VMID, g.Name))
	if s := m.st(m.logID); s.op != "" {
		head += "  " + theme.Warn.Render(m.spinner.View()+" "+s.op)
	}
	if len(m.st(m.logID).log) == 0 {
		return head + "\n\n " + theme.Faint.Render("No operations on this guest yet.")
	}
	return head + "\n\n" + m.logView.View()
}

func renderLog(lines []string) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "── "):
			out[i] = " " + theme.Title.Render(l)
		case strings.HasPrefix(l, "→ failed"):
			out[i] = " " + theme.Err.Bold(true).Render(l)
		case strings.HasPrefix(l, "→ "):
			out[i] = " " + theme.OK.Bold(true).Render(l)
		case strings.Contains(l, "ERROR"):
			out[i] = " " + theme.Err.Render(l)
		case strings.Contains(l, "WARN"):
			out[i] = " " + theme.Warn.Render(l)
		default:
			out[i] = " " + l
		}
	}
	return strings.Join(out, "\n")
}

// ---------------------------------------------------------------- restore

func onOff(on bool) string {
	if on {
		return theme.OK.Render("[x]")
	}
	return "[ ]"
}

func (m *Model) viewRestore() string {
	r := &m.restore
	b := r.backup
	kind := map[pve.Kind]string{pve.KindLXC: "CT", pve.KindQemu: "VM"}[b.GuestKind()]
	var s strings.Builder
	s.WriteString(" " + theme.Title.Render("Restore backup") + theme.Faint.Render(fmt.Sprintf("  %s %d · %s (%s) · %s · %s",
		kind, b.VMID, b.Time.Format("2006-01-02 15:04"), format.Ago(b.Time), format.Bytes(b.Size), b.Storage)) + "\n")
	s.WriteString("   " + theme.Faint.Render(b.Volid) + "\n\n")

	fields := m.restoreFields()
	active := fields[min(r.field, len(fields)-1)]

	existing, exists := m.existingTarget()
	same := fmt.Sprintf("%d (same ID)", b.VMID)
	if exists {
		same = theme.Err.Render(fmt.Sprintf("overwrite %d %s", b.VMID, existing.Name))
	}
	target := "‹ " + same + " ›"
	if r.newID {
		target = "‹ " + theme.Info.Render("new VMID") + " ›"
	}
	s.WriteString(field(active == fieldTarget, "Restore to", target))
	if r.newID {
		s.WriteString(field(active == fieldID, "New VMID", r.idInput.View()))
	}

	st := m.restoreStorages()
	storage := "original storage"
	note := "  each disk goes back where it was"
	switch {
	case len(r.missing) > 0:
		note = "  " + theme.Err.Render("won't work: "+quoteList(r.missing)+" is not usable here")
	case b.GuestKind() == pve.KindLXC && len(r.origin) > 1:
		// pct restore takes one storage for all of a container's volumes.
		storage = "original: " + r.origin[0]
		note = "  all disks go here (they were on " + strings.Join(r.origin, ", ") + ")"
	case b.GuestKind() == pve.KindLXC && len(r.origin) == 1:
		storage = "original: " + r.origin[0]
		note = "  where the disks were"
	case b.GuestKind() == pve.KindLXC:
		note = "  " + theme.Err.Render("unknown for this backup: pick a storage")
	case len(r.origin) > 0:
		note += " (" + strings.Join(r.origin, ", ") + ")"
	}
	if r.storage > 0 && r.storage <= len(st) {
		x := st[r.storage-1]
		storage = x.Name
		note = fmt.Sprintf("  %s · %s free", x.Type, format.Bytes(x.Avail))
	}
	s.WriteString(field(active == fieldStorage, "Storage", "‹ "+theme.Info.Render(storage)+" ›"+theme.Faint.Render(note)))
	s.WriteString(field(active == fieldUnique, "New MACs", onOff(r.unique)+theme.Faint.Render("  avoids network clashes when the original still runs")))
	s.WriteString(field(active == fieldStart, "Start after", onOff(r.start)))
	s.WriteByte('\n')
	if r.err != "" {
		s.WriteString("   " + theme.Err.Render("✗ "+r.err) + "\n\n")
	}
	if len(r.missing) > 0 {
		s.WriteString("   " + theme.Warn.Render(fmt.Sprintf("⚠ The backup's disks were on %s, which is missing on this node, inactive,", quoteList(r.missing))) + "\n")
		s.WriteString("   " + theme.Warn.Render("  or not allowed to hold "+map[pve.Kind]string{pve.KindLXC: "container", pve.KindQemu: "VM"}[b.GuestKind()]+" disks.") + "\n")
		s.WriteString("   " + theme.Faint.Render("Pick the storage to restore to above.") + "\n")
	} else if r.cfgErr != "" {
		s.WriteString("   " + theme.Faint.Render("Could not read the backup's config: "+r.cfgErr) + "\n")
	}
	if exists && !r.newID {
		s.WriteString("   " + theme.Warn.Render("⚠ Overwriting replaces the current disks and config; its snapshots are lost.") + "\n")
		s.WriteString("   " + theme.Faint.Render("Take a backup first (esc, then b) if you might want the current state back.") + "\n")
	} else {
		s.WriteString("   " + theme.Faint.Render("You confirm on the next step.") + "\n")
	}
	return s.String()
}
