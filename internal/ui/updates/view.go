package updates

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"proxmox-helper/internal/ui/theme"
)

func (m *Model) Help() string {
	switch m.mode {
	case modeFilter:
		return theme.Help("enter", "keep filter", "esc", "clear")
	case modeConfirm:
		return theme.Help("y", "confirm", "n/esc", "cancel")
	case modePicker:
		return theme.Help("↑/↓", "choose", "enter", "apply", "esc", "cancel")
	case modeLogs:
		return theme.Help("↑/↓", "scroll", "[/]", "prev/next container", "G", "follow", "esc", "back")
	}
	pairs := []string{"space", "select", "a", "all", "c", "check", "u", "update", "R", "restart",
		"m", "method", "enter", "log", "/", "filter", "r", "refresh"}
	if m.active > 0 {
		pairs = append([]string{"X", "abort"}, pairs...)
	}
	return theme.Help(pairs...)
}

func (m *Model) View() string {
	switch m.mode {
	case modeLogs:
		return m.viewLogs()
	case modePicker:
		return m.viewPicker()
	}
	if !m.loaded {
		if m.listErr != nil {
			return "\n " + theme.Err.Render("Cannot list containers: "+m.listErr.Error())
		}
		return "\n " + m.spinner.View() + " Loading containers…"
	}

	var b strings.Builder
	b.WriteString(m.summaryLine())
	b.WriteByte('\n')
	cols := m.columns()
	b.WriteString(m.renderLine(cols, []cell{
		{"", theme.Header}, {"VMID", theme.Header}, {"NAME", theme.Header},
		{"METHOD", theme.Header}, {"UPDATES", theme.Header}, {"STATUS", theme.Header},
	}, false))
	b.WriteByte('\n')

	rows := m.pageSize()
	if len(m.visible) == 0 {
		msg := "No LXC containers on this node."
		if m.filter.Value() != "" {
			msg = "No containers match the filter."
		} else if len(m.cfg.Containers.Only)+len(m.cfg.Containers.Exclude) > 0 {
			msg = "No containers match updater.containers in the config."
		}
		b.WriteString(" " + theme.Faint.Render(msg) + "\n")
		rows--
	}
	end := min(m.offset+rows, len(m.visible))
	for i := m.offset; i < end; i++ {
		b.WriteString(m.renderRow(cols, m.rows[m.visible[i]], i == m.cursor))
		b.WriteByte('\n')
	}
	for i := end - m.offset; i < rows; i++ {
		b.WriteByte('\n')
	}
	b.WriteString(m.statusLine())
	return b.String()
}

func (m *Model) summaryLine() string {
	var running, withUpd, total int
	for _, r := range m.rows {
		if r.g.Running() {
			running++
		}
		if r.pending > 0 {
			withUpd++
			total += r.pending
		}
	}
	parts := []string{
		theme.Key.Render(fmt.Sprintf("%d containers", len(m.rows))),
		theme.OK.Render(fmt.Sprintf("● %d running", running)),
	}
	if withUpd > 0 {
		parts = append(parts, theme.Warn.Render(fmt.Sprintf("%d with %d updates", withUpd, total)))
	}
	if n := m.rebootCount(); n > 0 {
		parts = append(parts, theme.Warn.Render(fmt.Sprintf("↻ %d need a restart (R)", n)))
	}
	if n := m.selectedCount(); n > 0 {
		parts = append(parts, theme.Info.Render(fmt.Sprintf("%d selected", n)))
	}
	if f := m.filter.Value(); f != "" && m.mode != modeFilter {
		parts = append(parts, theme.Info.Render("filter: "+f))
	}
	left := " " + strings.Join(parts, theme.Faint.Render(" · "))

	right := fmt.Sprintf("parallel %d", m.cfg.Concurrency)
	if m.cfg.SnapshotBeforeUpdate {
		right = "snapshot first · " + right
	}
	if m.active > 0 {
		right = fmt.Sprintf("%s %d running/queued · %s", m.spinner.View(), m.active, right)
	}
	right = theme.Faint.Render(right + " ")
	if m.listErr != nil {
		right = theme.Err.Render("refresh failed ") + right
	}
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return left
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m *Model) statusLine() string {
	switch m.mode {
	case modeFilter:
		return " " + m.filter.View()
	case modeConfirm:
		return " " + theme.Warn.Render(m.confirm.text) + "  " + theme.Help("y", "yes", "n", "no")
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

// ------------------------------------------------------------------ table

type column struct {
	width int
	right bool
}

type cell struct {
	text  string
	style lipgloss.Style
}

const gap = 2

func (m *Model) columns() []column {
	nameW := 8
	for _, i := range m.visible {
		nameW = max(nameW, lipgloss.Width(m.rows[i].g.Name))
	}
	nameW = min(nameW, 24)
	methodW := 6
	for _, i := range m.visible {
		methodW = max(methodW, lipgloss.Width(m.methodText(m.rows[i])))
	}
	methodW = min(methodW, 28)
	cols := []column{{width: 3}, {width: 5, right: true}, {width: nameW}, {width: methodW}, {width: 7, right: true}}
	used := 1
	for _, c := range cols {
		used += c.width + gap
	}
	return append(cols, column{width: max(m.width-used-1, 10)})
}

func (m *Model) renderLine(cols []column, cells []cell, selected bool) string {
	space := lipgloss.NewStyle()
	if selected {
		space = space.Background(theme.CursorB)
	}
	var b strings.Builder
	b.WriteString(space.Render(" "))
	for i, c := range cols {
		text := ansi.Truncate(cells[i].text, c.width, "…")
		pad := strings.Repeat(" ", max(c.width-lipgloss.Width(text), 0))
		if c.right {
			text = pad + text
		} else {
			text += pad
		}
		st := cells[i].style
		if selected {
			st = st.Background(theme.CursorB)
		}
		b.WriteString(st.Render(text))
		if i < len(cols)-1 {
			b.WriteString(space.Render(strings.Repeat(" ", gap)))
		}
	}
	line := b.String()
	if w := lipgloss.Width(line); w < m.width {
		line += space.Render(strings.Repeat(" ", m.width-w))
	}
	return ansi.Truncate(line, m.width, "")
}

func (m *Model) renderRow(cols []column, r *row, cursor bool) string {
	plain := lipgloss.NewStyle()
	check := cell{"[ ]", theme.Faint}
	if r.selected {
		check = cell{"[x]", theme.Info.Bold(true)}
	}
	name := cell{r.g.Name, plain}
	if !r.g.Running() {
		name.style = theme.Faint
	}
	return m.renderLine(cols, []cell{
		check,
		{strconv.Itoa(r.g.VMID), plain.Bold(true)},
		name,
		m.methodCell(r),
		pendingCell(r),
		m.statusCell(r),
	}, cursor)
}

func (m *Model) methodText(r *row) string {
	switch {
	case !r.detected:
		return "-"
	case r.methodErr != nil:
		return "none"
	case r.choice != "":
		return r.method.Label() + "*"
	}
	return r.method.Label()
}

func (m *Model) methodCell(r *row) cell {
	t := m.methodText(r)
	switch {
	case !r.detected:
		return cell{t, theme.Faint}
	case r.methodErr != nil:
		return cell{t, theme.Err}
	}
	return cell{t, theme.Info}
}

func pendingCell(r *row) cell {
	switch {
	case r.pending < 0:
		return cell{"-", theme.Faint}
	case r.pending == 0:
		return cell{"0", theme.OK}
	}
	return cell{strconv.Itoa(r.pending), theme.Warn.Bold(true)}
}

func (m *Model) statusCell(r *row) cell {
	sp := m.spinner.View()
	elapsed := ""
	if !r.started.IsZero() {
		elapsed = " " + fmtDur(time.Since(r.started))
	}
	switch r.phase {
	case phQueued:
		return cell{"… queued (" + r.queued.String() + ")", theme.Faint}
	case phDetecting:
		return cell{sp + " detecting", theme.Faint}
	case phChecking:
		return cell{sp + " checking" + elapsed, theme.Warn}
	case phRebooting:
		return cell{sp + " restarting" + elapsed, theme.Warn}
	case phUpdating:
		text := sp + " updating" + elapsed
		if n := len(r.log); n > 0 && !strings.HasPrefix(r.log[n-1], "── ") {
			text += " · " + r.log[n-1]
		}
		return cell{text, theme.Warn}
	}

	var parts []string
	style, isErr := theme.Faint, false
	switch {
	case !r.g.Running():
		parts = append(parts, "○ "+r.g.Status)
	case r.detErr != nil:
		parts, style, isErr = append(parts, "✗ detect failed: "+r.detErr.Error()), theme.Err, true
	case r.methodErr != nil:
		parts, style, isErr = append(parts, "✗ "+r.methodErr.Error()), theme.Err, true
	case r.failed:
		parts, style, isErr = append(parts, "✗ "+r.result), theme.Err, true
	case r.result != "":
		parts, style = append(parts, "✓ "+r.result), theme.OK
	case r.pending == 0:
		parts, style = append(parts, "✓ up to date"), theme.OK
	case r.pending > 0:
		parts, style = append(parts, fmt.Sprintf("%d pending", r.pending)), theme.Warn
	}
	if r.needsReboot {
		parts = append(parts, "↻ restart needed")
		if !isErr {
			style = theme.Warn
		}
	}
	return cell{strings.Join(parts, " · "), style}
}

// ------------------------------------------------------------- sub-views

func (m *Model) viewPicker() string {
	r := m.byID[m.picker.vmid]
	if r == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(" " + theme.Title.Render("Update method") + theme.Faint.Render(fmt.Sprintf("  CT %d %s", r.g.VMID, r.g.Name)) + "\n\n")
	for i, label := range m.picker.labels {
		cur := "  "
		st := lipgloss.NewStyle()
		if i == m.picker.cursor {
			cur = theme.Title.Render("› ")
			st = st.Bold(true)
		}
		mark := "  "
		if (m.picker.keys[i] == "auto" && r.choice == "") || m.picker.keys[i] == r.choice {
			mark = theme.OK.Render("● ")
		}
		b.WriteString(" " + cur + mark + st.Render(label) + "\n")
	}
	b.WriteString("\n " + theme.Faint.Render("Applies to this session. Set it permanently with updater.methods in the config."))
	return b.String()
}

func (m *Model) viewLogs() string {
	r := m.byID[m.logID]
	if r == nil {
		return ""
	}
	st := m.statusCell(r)
	head := " " + theme.Title.Render(fmt.Sprintf("Log · CT %d %s", r.g.VMID, r.g.Name)) +
		theme.Faint.Render("  "+m.methodText(r)+"  ") + st.style.Render(ansi.Truncate(st.text, max(m.width/2, 10), "…"))
	body := m.logView.View()
	if len(r.log) == 0 {
		body = " " + theme.Faint.Render("Nothing yet. Check (c) or update (u) this container.")
	}
	return head + "\n\n" + body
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
		case strings.HasPrefix(l, "E:") || strings.HasPrefix(l, "Error") || strings.HasPrefix(l, "ERROR") || strings.Contains(l, "✗"):
			out[i] = " " + theme.Err.Render(l)
		case strings.HasPrefix(l, "W:") || strings.HasPrefix(l, "WARNING"):
			out[i] = " " + theme.Warn.Render(l)
		default:
			out[i] = " " + l
		}
	}
	return strings.Join(out, "\n")
}
