package guests

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"proxmox-helper/internal/pve"
	"proxmox-helper/internal/ui/format"
	"proxmox-helper/internal/ui/theme"
)

type column struct {
	title string
	width int
	right bool
}

type cell struct {
	text  string
	style lipgloss.Style
}

const gap = 2

// columns sizes the table to the screen. Name gets what it needs (up to a
// cap); tags take whatever is left.
func (m *Model) columns() []column {
	nameW := 8
	for _, i := range m.visible {
		nameW = max(nameW, lipgloss.Width(m.guests[i].Name))
	}
	nameW = min(nameW, 28)

	cols := []column{
		{title: "VMID", width: 5, right: true},
		{title: "NAME", width: nameW},
		{title: "TYPE", width: 4},
		{title: "STATUS", width: 20},
		{title: "CPU", width: 6, right: true},
		{title: "MEMORY", width: 13, right: true},
		{title: "DISK", width: 11, right: true},
		{title: "UPTIME", width: 7, right: true},
	}
	used := 1 // left margin
	for _, c := range cols {
		used += c.width + gap
	}
	if rest := m.width - used - 1; rest >= 6 {
		cols = append(cols, column{title: "TAGS", width: rest})
	}
	return cols
}

func renderHeader(cols []column, width int) string {
	cells := make([]cell, len(cols))
	for i, c := range cols {
		cells[i] = cell{text: c.title, style: theme.Header}
	}
	return renderCells(cols, cells, width, nil)
}

func (m *Model) renderRow(cols []column, g pve.Guest, selected bool) string {
	plain := lipgloss.NewStyle()
	faint := theme.Faint

	nameStyle := plain
	if g.Template {
		nameStyle = faint.Italic(true)
	}

	cells := []cell{
		{strconv.Itoa(g.VMID), plain.Bold(true)},
		{g.Name, nameStyle},
		{g.KindLabel(), kindStyle(g)},
		m.statusCell(g),
		cpuCell(g),
		memCell(g),
		diskCell(g),
		{fmtUptime(g), faint},
	}
	if len(cols) > len(cells) {
		cells = append(cells, cell{"", plain})
		if len(g.Tags) > 0 {
			cells[len(cells)-1] = cell{strings.Join(g.Tags, " "), theme.Info}
		}
	}

	var bg *lipgloss.AdaptiveColor
	if selected {
		bg = &theme.CursorB
	}
	return renderCells(cols, cells, m.width, bg)
}

func renderCells(cols []column, cells []cell, width int, bg *lipgloss.AdaptiveColor) string {
	space := lipgloss.NewStyle()
	if bg != nil {
		space = space.Background(*bg)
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
		if bg != nil {
			st = st.Background(*bg)
		}
		b.WriteString(st.Render(text))
		if i < len(cols)-1 {
			b.WriteString(space.Render(strings.Repeat(" ", gap)))
		}
	}
	line := b.String()
	if w := lipgloss.Width(line); w < width {
		line += space.Render(strings.Repeat(" ", width-w))
	}
	return ansi.Truncate(line, width, "")
}

func kindStyle(g pve.Guest) lipgloss.Style {
	if g.Kind == pve.KindLXC {
		return theme.Info
	}
	return lipgloss.NewStyle().Foreground(theme.Accent)
}

func (m *Model) statusCell(g pve.Guest) cell {
	if a, ok := m.pending[g.VMID]; ok {
		return cell{m.spinner.View() + " " + a.Progressive(), theme.Warn}
	}
	var c cell
	switch {
	case g.Template:
		c = cell{"◇ template", theme.Faint}
	case g.Running():
		c = cell{"● running", theme.OK}
	case g.Status == "paused" || g.Status == "suspended":
		c = cell{"◐ " + g.Status, theme.Warn}
	case g.Status == "stopped":
		c = cell{"○ stopped", theme.Faint}
	default:
		c = cell{"? " + g.Status, theme.Warn}
	}
	if g.Lock != "" {
		c.text += " 🔒" + g.Lock
		c.style = theme.Warn
	}
	return c
}

func cpuCell(g pve.Guest) cell {
	if !g.Running() {
		return cell{"-", theme.Faint}
	}
	pct := g.CPU * 100
	return cell{fmt.Sprintf("%.1f%%", pct), levelStyle(g.CPU)}
}

func memCell(g pve.Guest) cell {
	if g.MaxMem == 0 {
		return cell{"-", theme.Faint}
	}
	if !g.Running() {
		return cell{format.Bytes(g.MaxMem), theme.Faint}
	}
	frac := float64(g.Mem) / float64(g.MaxMem)
	return cell{format.Bytes(g.Mem) + "/" + format.Bytes(g.MaxMem), levelStyle(frac)}
}

// diskCell: Proxmox only reports disk usage for containers.
func diskCell(g pve.Guest) cell {
	if g.MaxDisk == 0 {
		return cell{"-", theme.Faint}
	}
	if g.Disk == 0 {
		return cell{format.Bytes(g.MaxDisk), theme.Faint}
	}
	frac := float64(g.Disk) / float64(g.MaxDisk)
	return cell{format.Bytes(g.Disk) + "/" + format.Bytes(g.MaxDisk), levelStyle(frac)}
}

func levelStyle(frac float64) lipgloss.Style {
	switch {
	case frac >= 0.9:
		return theme.Err
	case frac >= 0.7:
		return theme.Warn
	}
	return lipgloss.NewStyle()
}

func fmtUptime(g pve.Guest) string {
	s := g.Uptime
	if !g.Running() || s <= 0 {
		return "-"
	}
	d, h, m := s/86400, (s%86400)/3600, (s%3600)/60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd%dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh%dm", h, m)
	}
	return fmt.Sprintf("%dm", m)
}
