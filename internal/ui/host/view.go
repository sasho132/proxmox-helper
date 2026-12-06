package host

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"proxmox-helper/internal/pve"
	"proxmox-helper/internal/ui/format"
	"proxmox-helper/internal/ui/theme"
)

func (m *Model) Help() string {
	switch m.mode {
	case modeConfirm:
		return theme.Help("y", "confirm", "n/esc", "cancel")
	case modePackages:
		return theme.Help("↑/↓", "scroll", "c", "check", "u", "upgrade", "esc", "back")
	case modeLog:
		return theme.Help("↑/↓", "scroll", "G", "follow", "esc", "back")
	}
	pairs := []string{"c", "check updates", "u", "upgrade", "U", "upgrade in terminal", "p", "packages", "L", "log", "r", "refresh", "↑/↓", "scroll"}
	if m.op != "" {
		pairs = append([]string{"X", "abort"}, pairs...)
	}
	return theme.Help(pairs...)
}

func (m *Model) View() string {
	switch m.mode {
	case modePackages:
		return m.viewPackages()
	case modeLog:
		return m.viewLog()
	}
	if !m.statusLoaded {
		if m.statusErr != nil {
			return "\n " + theme.Err.Render("Cannot read node status: "+m.statusErr.Error())
		}
		return "\n " + m.spinner.View() + " Loading node status…"
	}

	lines := m.mainLines()
	h := max(m.height-1, 1)
	m.scroll = min(m.scroll, max(len(lines)-h, 0))
	end := min(m.scroll+h, len(lines))
	var b strings.Builder
	for _, l := range lines[m.scroll:end] {
		b.WriteString(ansi.Truncate(l, m.width, "…"))
		b.WriteByte('\n')
	}
	for i := end - m.scroll; i < h; i++ {
		b.WriteByte('\n')
	}
	b.WriteString(m.statusLine())
	return b.String()
}

func (m *Model) statusLine() string {
	line := ""
	switch {
	case m.mode == modeConfirm:
		line = theme.Warn.Render(m.confirm.text)
	case m.op != "":
		op := fmt.Sprintf("%s %s %s", m.spinner.View(), m.op, format.Duration(time.Since(m.opStarted)))
		if m.lastLine != "" {
			op += " · " + m.lastLine
		}
		line = theme.Warn.Render(op)
	case m.notice != "" && time.Since(m.noticeAt) < 10*time.Second:
		if m.noticeErr {
			line = theme.Err.Render("✗ " + m.notice)
		} else {
			line = theme.OK.Render("✓ " + m.notice)
		}
	case m.statusErr != nil:
		line = theme.Err.Render("status refresh failed: " + m.statusErr.Error())
	}
	return ansi.Truncate(" "+line, m.width, "…")
}

// ------------------------------------------------------------------ main

const barWidth = 20

func bar(f float64, w int) string {
	f = min(max(f, 0), 1)
	n := int(f*float64(w) + 0.5)
	return levelStyle(f).Render(strings.Repeat("█", n)) + theme.Faint.Render(strings.Repeat("░", w-n))
}

func levelStyle(f float64) lipgloss.Style {
	switch {
	case f >= 0.9:
		return theme.Err
	case f >= 0.75:
		return theme.Warn
	}
	return theme.OK
}

func pct(f float64) string {
	return levelStyle(f).Render(fmt.Sprintf("%3.0f%%", 100*f))
}

func usage(label string, used, total int64, note string) string {
	f := frac(used, total)
	line := fmt.Sprintf(" %-7s %s %s   %s", label, bar(f, barWidth), pct(f),
		theme.Faint.Render(format.Bytes(used)+" of "+format.Bytes(total)))
	if note != "" {
		line += "  " + note
	}
	return line
}

func (m *Model) mainLines() []string {
	st := m.status
	var l []string

	head := " " + theme.Title.Render(m.node) +
		theme.Faint.Render(fmt.Sprintf(" · Proxmox VE %s · kernel %s · up %s", st.PVEVersion, st.Kernel, uptime(st.Uptime)))
	l = append(l, head, "")

	cpuInfo := fmt.Sprintf("%d threads", st.CPUs)
	if st.Sockets > 1 {
		cpuInfo += fmt.Sprintf(" · %d sockets", st.Sockets)
	}
	cpuInfo += " · " + st.CPUModel
	l = append(l, fmt.Sprintf(" %-7s %s %s   %s", "CPU", bar(st.CPU, barWidth), pct(st.CPU),
		theme.Faint.Render(fmt.Sprintf("load %.2f %.2f %.2f · %s", st.Load[0], st.Load[1], st.Load[2], cpuInfo))))
	l = append(l, usage("Memory", st.MemUsed, st.MemTotal, ""))
	if st.SwapTotal > 0 {
		l = append(l, usage("Swap", st.SwapUsed, st.SwapTotal, ""))
	}
	l = append(l, usage("Root", st.RootUsed, st.RootTotal, ""))
	if st.BootTotal > 0 {
		note := ""
		if frac(st.BootUsed, st.BootTotal) > 0.85 {
			note = theme.Warn.Render("⚠ nearly full: remove old kernels (apt autoremove) before upgrading")
		}
		l = append(l, usage("/boot", st.BootUsed, st.BootTotal, note))
	}

	l = append(l, "")
	l = append(l, m.storageLines()...)
	l = append(l, "")
	l = append(l, m.serviceLine())
	l = append(l, "")
	l = append(l, m.updateLines()...)
	return l
}

func (m *Model) storageLines() []string {
	l := []string{" " + theme.Key.Render("Storage")}
	if m.storErr != nil {
		l = append(l, "  "+theme.Err.Render("✗ "+m.storErr.Error()))
	}
	if len(m.storages) == 0 {
		if m.storErr == nil {
			l = append(l, "  "+theme.Faint.Render("loading…"))
		}
		return l
	}
	nameW, typeW, contW := 4, 4, 7
	for _, s := range m.storages {
		nameW = max(nameW, len(s.Name))
		typeW = max(typeW, len(s.Type))
		contW = max(contW, len(s.Content))
	}
	contW = min(contW, 28)
	l = append(l, theme.Header.Render(fmt.Sprintf("  %-*s  %-*s  %-*s  %s", nameW, "NAME", typeW, "TYPE", contW, "CONTENT", "USAGE")))
	for _, s := range m.storages {
		content := s.Content
		if len(content) > contW {
			content = content[:contW-1] + "…"
		}
		line := fmt.Sprintf("  %-*s  %s  %s  ", nameW, s.Name,
			theme.Faint.Render(fmt.Sprintf("%-*s", typeW, s.Type)), theme.Faint.Render(fmt.Sprintf("%-*s", contW, content)))
		switch {
		case !s.Enabled:
			line += theme.Faint.Render("disabled")
		case !s.Active:
			line += theme.Err.Render("✗ not active (unreachable or misconfigured)")
		case s.Total == 0:
			line += theme.Faint.Render("-")
		default:
			f := frac(s.Used, s.Total)
			line += fmt.Sprintf("%s %s  %s", bar(f, 12), pct(f), theme.Faint.Render(format.Bytes(s.Used)+" of "+format.Bytes(s.Total)))
			if f >= 0.9 {
				line += "  " + theme.Err.Render("⚠ almost full")
			}
		}
		if s.Shared {
			line += theme.Faint.Render("  shared")
		}
		l = append(l, line)
	}
	return l
}

func (m *Model) serviceLine() string {
	if m.svcErr != nil {
		return " " + theme.Key.Render("Services") + "  " + theme.Err.Render("✗ "+m.svcErr.Error())
	}
	if m.services == nil {
		return " " + theme.Key.Render("Services") + "  " + theme.Faint.Render("loading…")
	}
	running := 0
	var broken []string
	for _, s := range m.services {
		if s.ActiveState == "active" {
			running++
		}
		if s.Broken() {
			broken = append(broken, s.Name+" "+s.ActiveState)
		}
	}
	line := " " + theme.Key.Render("Services") + "  " + theme.OK.Render(fmt.Sprintf("%d running", running))
	if len(broken) == 0 {
		return line + theme.Faint.Render(" · all enabled services are up")
	}
	return line + "  " + theme.Err.Render("✗ "+strings.Join(broken, ", "))
}

func (m *Model) updateLines() []string {
	u := m.updates
	title := " " + theme.Key.Render("Host updates") + "  "
	switch {
	case m.updErr != nil:
		return []string{title + theme.Err.Render("✗ "+m.updErr.Error())}
	case !m.updLoaded:
		return []string{title + theme.Faint.Render(m.spinner.View()+" reading apt cache…")}
	}
	age := "never"
	if !u.ListsUpdated.IsZero() {
		age = format.Ago(u.ListsUpdated)
	}
	var l []string
	n := len(u.Packages)
	if n == 0 {
		l = append(l, title+theme.OK.Render("✓ up to date")+theme.Faint.Render(" · package lists updated "+age+" (c to check now)"))
	} else {
		l = append(l, title+theme.Warn.Render(fmt.Sprintf("%d package(s) can be upgraded", n))+
			theme.Faint.Render(" · package lists updated "+age+" · p to list, u to upgrade"))
		names := make([]string, 0, 6)
		for i, p := range u.Packages {
			if i == 6 {
				names = append(names, fmt.Sprintf("… %d more", n-6))
				break
			}
			names = append(names, p.Name)
		}
		l = append(l, "   "+theme.Faint.Render(strings.Join(names, ", ")))
	}
	if !u.ListsUpdated.IsZero() && time.Since(u.ListsUpdated) > 24*time.Hour {
		l = append(l, "   "+theme.Warn.Render("package lists are over a day old; press c to check for new updates"))
	}
	kern := " " + theme.Key.Render("Kernel") + "  " + theme.Faint.Render("running "+u.KernelRunning)
	if u.RebootPending() {
		kern += "  " + theme.Warn.Render("↻ "+u.KernelNewest+" is installed: reboot the host to use it")
	} else if u.KernelRunning != "" {
		kern += theme.Faint.Render(" · newest installed")
	}
	return append(l, kern)
}

func uptime(s int64) string {
	d, h, mi := s/86400, (s%86400)/3600, (s%3600)/60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd %dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, mi)
	}
	return fmt.Sprintf("%dm", mi)
}

// ------------------------------------------------------------- sub-views

func (m *Model) viewPackages() string {
	pk := m.updates.Packages
	head := " " + theme.Title.Render(fmt.Sprintf("Upgradable packages (%d)", len(pk)))
	if !m.updates.ListsUpdated.IsZero() {
		head += theme.Faint.Render("  package lists updated " + format.Ago(m.updates.ListsUpdated))
	}
	if len(pk) == 0 {
		return head + "\n\n " + theme.Faint.Render("Nothing to upgrade. Press c to check for new updates.")
	}
	nameW, oldW := 7, 3
	for _, p := range pk {
		nameW = max(nameW, len(p.Name))
		oldW = max(oldW, len(p.Old))
	}
	nameW = min(nameW, 40)
	var b strings.Builder
	b.WriteString(head + "\n\n")
	b.WriteString(theme.Header.Render(fmt.Sprintf(" %-*s  %-*s    %s", nameW, "PACKAGE", oldW, "INSTALLED", "NEW")) + "\n")
	rows := max(m.height-4, 1)
	start := min(m.pkgScroll, max(len(pk)-rows, 0))
	for _, p := range pk[start:min(start+rows, len(pk))] {
		name := p.Name
		style := lipgloss.NewStyle()
		if isImportant(p) {
			style = style.Bold(true).Foreground(theme.Accent)
		}
		old := p.Old
		if old == "" {
			old = "(new)"
		}
		line := fmt.Sprintf(" %s  %s  → %s", style.Render(fmt.Sprintf("%-*s", nameW, name)),
			theme.Faint.Render(fmt.Sprintf("%-*s", oldW, old)), theme.OK.Render(p.New))
		if strings.Contains(p.Suite, "security") {
			line += "  " + theme.Warn.Render("security")
		}
		b.WriteString(ansi.Truncate(line, m.width, "…") + "\n")
	}
	return b.String()
}

// isImportant highlights packages that affect Proxmox itself.
func isImportant(p pve.Package) bool {
	for _, pre := range []string{"pve-", "proxmox-", "libpve-", "qemu-server", "lxc-pve", "zfs"} {
		if strings.HasPrefix(p.Name, pre) {
			return true
		}
	}
	return false
}

func (m *Model) viewLog() string {
	head := " " + theme.Title.Render("Host log")
	if m.op != "" {
		head += "  " + theme.Warn.Render(m.spinner.View()+" "+m.op)
	}
	if len(m.log) == 0 {
		return head + "\n\n " + theme.Faint.Render("Nothing yet. Check (c) or upgrade (u) the host.")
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
		case strings.HasPrefix(l, "E:") || strings.HasPrefix(l, "Err:"):
			out[i] = " " + theme.Err.Render(l)
		case strings.HasPrefix(l, "W:"):
			out[i] = " " + theme.Warn.Render(l)
		default:
			out[i] = " " + l
		}
	}
	return strings.Join(out, "\n")
}
