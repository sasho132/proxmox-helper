// Package guests is the guest overview screen: every CT and VM on the node,
// live stats, power actions, config view and console.
package guests

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"proxmox-helper/internal/config"
	"proxmox-helper/internal/pve"
	"proxmox-helper/internal/ui/theme"
)

type mode int

const (
	modeList mode = iota
	modeFilter
	modeConfirm
	modeConfig
)

type sortKey int

const (
	sortVMID sortKey = iota
	sortName
	sortStatus
	sortCPU
	sortMem
	sortCount
)

func (s sortKey) String() string {
	return [...]string{"vmid", "name", "status", "cpu", "mem"}[s]
}

// Messages owned by this screen.
type (
	tickMsg   struct{}
	guestsMsg struct {
		guests []pve.Guest
		err    error
	}
	actionDoneMsg struct {
		guest  pve.Guest
		action pve.Action
		err    error
	}
	configMsg struct {
		vmid int
		text string
		err  error
	}
	consoleDoneMsg struct {
		guest pve.Guest
		err   error
	}
)

type Model struct {
	backend pve.Backend
	cfg     config.Config

	width, height int
	mode          mode

	guests     []pve.Guest
	visible    []int // indices into guests, filtered and sorted
	cursor     int
	offset     int
	sortBy     sortKey
	loading    bool
	loaded     bool
	err        error
	lastUpdate time.Time

	filter textinput.Model

	pending map[int]pve.Action // vmid -> action in flight
	confirm struct {
		guest  pve.Guest
		action pve.Action
	}

	notice    string
	noticeErr bool
	noticeAt  time.Time

	spinner  spinner.Model
	spinning bool

	cfgView    viewport.Model
	cfgGuest   pve.Guest
	cfgLoading bool
}

func New(b pve.Backend, cfg config.Config) *Model {
	fi := textinput.New()
	fi.Prompt = "/ "
	fi.Placeholder = "name, id, tag, status…"
	fi.CharLimit = 64

	sp := spinner.New()
	sp.Spinner = spinner.MiniDot

	return &Model{
		backend: b,
		cfg:     cfg,
		filter:  fi,
		pending: map[int]pve.Action{},
		spinner: sp,
		cfgView: viewport.New(0, 0),
	}
}

func (m *Model) Title() string { return "Guests" }

func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.fetch(), m.tick(), m.startSpin())
}

func (m *Model) SetSize(w, h int) {
	m.width, m.height = w, h
	m.filter.Width = max(w-4, 10)
	m.cfgView.Width = w
	m.cfgView.Height = max(h-2, 1)
	m.clamp()
}

func (m *Model) Capturing() bool { return m.mode != modeList }

func (m *Model) Busy() bool { return len(m.pending) > 0 }

// ---------------------------------------------------------------- commands

func (m *Model) tick() tea.Cmd {
	return tea.Tick(m.cfg.RefreshInterval.Duration, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *Model) fetch() tea.Cmd {
	if m.loading {
		return nil
	}
	m.loading = true
	b := m.backend
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		g, err := b.ListGuests(ctx)
		return guestsMsg{guests: g, err: err}
	}
}

func (m *Model) runAction(g pve.Guest, a pve.Action) tea.Cmd {
	m.pending[g.VMID] = a
	b, timeout := m.backend, m.cfg.ActionTimeout.Duration
	do := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return actionDoneMsg{guest: g, action: a, err: b.Do(ctx, g, a)}
	}
	return tea.Batch(do, m.startSpin())
}

func (m *Model) loadConfig(g pve.Guest) tea.Cmd {
	m.mode = modeConfig
	m.cfgGuest = g
	m.cfgLoading = true
	m.cfgView.SetContent("")
	m.cfgView.GotoTop()
	b := m.backend
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		text, err := b.Config(ctx, g)
		return configMsg{vmid: g.VMID, text: text, err: err}
	}
}

func (m *Model) startSpin() tea.Cmd {
	if m.spinning {
		return nil
	}
	m.spinning = true
	return m.spinner.Tick
}

func (m *Model) needsSpinner() bool {
	return len(m.pending) > 0 || (m.loading && !m.loaded) || m.cfgLoading
}

func (m *Model) setNotice(msg string, isErr bool) {
	m.notice, m.noticeErr, m.noticeAt = msg, isErr, time.Now()
}

// ------------------------------------------------------------------ update

func (m *Model) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tickMsg:
		return tea.Batch(m.fetch(), m.tick())

	case guestsMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			return nil
		}
		m.err = nil
		m.loaded = true
		m.lastUpdate = time.Now()
		sel := m.selectedVMID()
		m.guests = msg.guests
		m.rebuild(sel)
		return nil

	case actionDoneMsg:
		delete(m.pending, msg.guest.VMID)
		name := fmt.Sprintf("%s %d (%s)", msg.guest.KindLabel(), msg.guest.VMID, msg.guest.Name)
		if msg.err != nil {
			m.setNotice(msg.err.Error(), true)
		} else {
			m.setNotice(name+" "+msg.action.Past(), false)
		}
		return m.fetch()

	case configMsg:
		if msg.vmid != m.cfgGuest.VMID {
			return nil
		}
		m.cfgLoading = false
		if msg.err != nil {
			m.cfgView.SetContent(theme.Err.Render(msg.err.Error()))
		} else {
			m.cfgView.SetContent(highlightConfig(msg.text))
		}
		return nil

	case consoleDoneMsg:
		if msg.err != nil {
			m.setNotice("console: "+msg.err.Error(), true)
		}
		return m.fetch()

	case spinner.TickMsg:
		if !m.needsSpinner() {
			m.spinning = false
			return nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return cmd

	case tea.KeyMsg:
		switch m.mode {
		case modeFilter:
			return m.handleFilterKey(msg)
		case modeConfirm:
			return m.handleConfirmKey(msg)
		case modeConfig:
			return m.handleConfigKey(msg)
		default:
			return m.handleListKey(msg)
		}
	}
	return nil
}

func (m *Model) handleListKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup", "ctrl+u":
		m.move(-m.rows())
	case "pgdown", "ctrl+d":
		m.move(m.rows())
	case "home", "g":
		m.cursor = 0
		m.clamp()
	case "end", "G":
		m.cursor = len(m.visible) - 1
		m.clamp()
	case "/":
		m.mode = modeFilter
		return m.filter.Focus()
	case "esc":
		if m.filter.Value() != "" {
			m.filter.SetValue("")
			m.rebuild(m.selectedVMID())
		}
	case "o":
		m.sortBy = (m.sortBy + 1) % sortCount
		m.rebuild(m.selectedVMID())
	case "r", "f5":
		m.setNotice("refreshing…", false)
		return m.fetch()
	case "s":
		return m.request(pve.ActionStart)
	case "S":
		return m.request(pve.ActionShutdown)
	case "x":
		return m.request(pve.ActionStop)
	case "R":
		return m.request(pve.ActionReboot)
	case "enter":
		if g, ok := m.selected(); ok {
			return tea.Batch(m.loadConfig(g), m.startSpin())
		}
	case "c":
		g, ok := m.selected()
		if !ok {
			return nil
		}
		if !g.Running() {
			m.setNotice(fmt.Sprintf("%d (%s) is not running", g.VMID, g.Name), true)
			return nil
		}
		return tea.ExecProcess(m.backend.Console(g), func(err error) tea.Msg {
			return consoleDoneMsg{guest: g, err: err}
		})
	}
	return nil
}

// request validates an action and either asks for confirmation or runs it.
func (m *Model) request(a pve.Action) tea.Cmd {
	g, ok := m.selected()
	if !ok {
		return nil
	}
	label := fmt.Sprintf("%d (%s)", g.VMID, g.Name)
	if p, busy := m.pending[g.VMID]; busy {
		m.setNotice(label+" is already "+p.Progressive(), true)
		return nil
	}
	if g.Template {
		m.setNotice(label+" is a template", true)
		return nil
	}
	if a == pve.ActionStart && g.Running() {
		m.setNotice(label+" is already running", true)
		return nil
	}
	if a != pve.ActionStart && !g.Running() {
		m.setNotice(label+" is not running", true)
		return nil
	}
	if a == pve.ActionStart || !m.cfg.ConfirmActions {
		return m.runAction(g, a)
	}
	m.confirm.guest, m.confirm.action = g, a
	m.mode = modeConfirm
	return nil
}

func (m *Model) handleConfirmKey(msg tea.KeyMsg) tea.Cmd {
	m.mode = modeList
	switch msg.String() {
	case "y", "Y", "enter":
		return m.runAction(m.confirm.guest, m.confirm.action)
	}
	return nil
}

func (m *Model) handleFilterKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "enter":
		m.mode = modeList
		m.filter.Blur()
		return nil
	case "esc":
		m.mode = modeList
		m.filter.Blur()
		m.filter.SetValue("")
		m.rebuild(m.selectedVMID())
		return nil
	case "up", "down":
		m.mode = modeList
		m.filter.Blur()
		return m.handleListKey(msg)
	}
	var cmd tea.Cmd
	m.filter, cmd = m.filter.Update(msg)
	m.rebuild(m.selectedVMID())
	return cmd
}

func (m *Model) handleConfigKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "q", "enter", "backspace":
		m.mode = modeList
		m.cfgLoading = false
		return nil
	}
	var cmd tea.Cmd
	m.cfgView, cmd = m.cfgView.Update(msg)
	return cmd
}

// --------------------------------------------------------------- selection

func (m *Model) selected() (pve.Guest, bool) {
	if m.cursor < 0 || m.cursor >= len(m.visible) {
		return pve.Guest{}, false
	}
	return m.guests[m.visible[m.cursor]], true
}

func (m *Model) selectedVMID() int {
	if g, ok := m.selected(); ok {
		return g.VMID
	}
	return -1
}

// rebuild recomputes the visible rows and keeps the cursor on vmid if it is still shown.
func (m *Model) rebuild(vmid int) {
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	m.visible = m.visible[:0]
	for i, g := range m.guests {
		if g.Template && !m.cfg.ShowTemplates {
			continue
		}
		if q != "" && !matches(g, q) {
			continue
		}
		m.visible = append(m.visible, i)
	}
	gs := m.guests
	sort.SliceStable(m.visible, func(a, b int) bool {
		x, y := gs[m.visible[a]], gs[m.visible[b]]
		switch m.sortBy {
		case sortName:
			return strings.ToLower(x.Name) < strings.ToLower(y.Name)
		case sortStatus:
			if x.Status != y.Status {
				return x.Running()
			}
		case sortCPU:
			if x.CPU != y.CPU {
				return x.CPU > y.CPU
			}
		case sortMem:
			if x.Mem != y.Mem {
				return x.Mem > y.Mem
			}
		}
		return x.VMID < y.VMID
	})
	for i, idx := range m.visible {
		if gs[idx].VMID == vmid {
			m.cursor = i
			break
		}
	}
	m.clamp()
}

func matches(g pve.Guest, q string) bool {
	hay := strings.ToLower(strings.Join(append([]string{
		strconv.Itoa(g.VMID), g.Name, g.Status, g.KindLabel(), g.Lock,
	}, g.Tags...), " "))
	for _, word := range strings.Fields(q) {
		if !strings.Contains(hay, word) {
			return false
		}
	}
	return true
}

func (m *Model) move(d int) {
	m.cursor += d
	m.clamp()
}

func (m *Model) clamp() {
	if m.cursor >= len(m.visible) {
		m.cursor = len(m.visible) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	rows := m.rows()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+rows {
		m.offset = m.cursor - rows + 1
	}
	if maxOff := max(len(m.visible)-rows, 0); m.offset > maxOff {
		m.offset = maxOff
	}
}

// rows is how many table rows fit: height minus summary, table header and status line.
func (m *Model) rows() int { return max(m.height-3, 1) }

// -------------------------------------------------------------------- view

func (m *Model) Help() string {
	switch m.mode {
	case modeFilter:
		return theme.Help("enter", "keep filter", "esc", "clear")
	case modeConfirm:
		return theme.Help("y", "confirm", "n/esc", "cancel")
	case modeConfig:
		return theme.Help("↑/↓", "scroll", "esc", "back")
	}
	return theme.Help("↑/↓", "move", "s", "start", "S", "shutdown", "x", "stop", "R", "reboot",
		"c", "console", "enter", "config", "/", "filter", "o", "sort", "r", "refresh")
}

func (m *Model) View() string {
	if m.mode == modeConfig {
		return m.viewConfig()
	}
	if !m.loaded {
		if m.err != nil {
			return "\n " + theme.Err.Render("Cannot list guests: "+m.err.Error()) +
				"\n\n " + theme.Faint.Render("Retrying every "+m.cfg.RefreshInterval.String()+"…")
		}
		return "\n " + m.spinner.View() + " Loading guests…"
	}

	var b strings.Builder
	b.WriteString(m.summaryLine())
	b.WriteByte('\n')
	cols := m.columns()
	b.WriteString(renderHeader(cols, m.width))
	b.WriteByte('\n')

	rows := m.rows()
	if len(m.visible) == 0 {
		msg := "No guests on this node."
		if m.filter.Value() != "" {
			msg = "No guests match the filter."
		}
		b.WriteString(" " + theme.Faint.Render(msg) + "\n")
		rows--
	}
	end := min(m.offset+rows, len(m.visible))
	for i := m.offset; i < end; i++ {
		g := m.guests[m.visible[i]]
		b.WriteString(m.renderRow(cols, g, i == m.cursor))
		b.WriteByte('\n')
	}
	for i := end - m.offset; i < rows; i++ {
		b.WriteByte('\n')
	}
	b.WriteString(m.statusLine())
	return b.String()
}

func (m *Model) summaryLine() string {
	var running, stopped, cts, vms int
	for _, g := range m.guests {
		if g.Template && !m.cfg.ShowTemplates {
			continue
		}
		if g.Running() {
			running++
		} else {
			stopped++
		}
		if g.Kind == pve.KindLXC {
			cts++
		} else {
			vms++
		}
	}
	left := fmt.Sprintf(" %s  %s  %s   %s",
		theme.Key.Render(strconv.Itoa(running+stopped)+" guests"),
		theme.OK.Render(fmt.Sprintf("● %d running", running)),
		theme.Faint.Render(fmt.Sprintf("○ %d stopped", stopped)),
		theme.Faint.Render(fmt.Sprintf("CT %d · VM %d", cts, vms)),
	)
	if f := m.filter.Value(); f != "" && m.mode != modeFilter {
		left += "   " + theme.Info.Render("filter: "+f)
	}
	right := theme.Faint.Render("sort " + m.sortBy.String())
	if m.err != nil {
		right = theme.Err.Render("refresh failed") + theme.Faint.Render(" · ") + right
	} else if !m.lastUpdate.IsZero() {
		right += theme.Faint.Render(" · " + m.lastUpdate.Format("15:04:05"))
	}
	right += " "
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
		g, a := m.confirm.guest, m.confirm.action
		return " " + theme.Warn.Render(fmt.Sprintf("%s %s %d (%s)?", capitalize(string(a)), g.KindLabel(), g.VMID, g.Name)) +
			"  " + theme.Help("y", "yes", "n", "no")
	}
	if m.notice != "" && time.Since(m.noticeAt) < 8*time.Second {
		if m.noticeErr {
			return " " + theme.Err.Render("✗ "+m.notice)
		}
		return " " + theme.OK.Render("✓ "+m.notice)
	}
	if m.err != nil {
		return " " + theme.Err.Render(m.err.Error())
	}
	return ""
}

func (m *Model) viewConfig() string {
	g := m.cfgGuest
	head := " " + theme.Title.Render(fmt.Sprintf("%s config %d", g.Tool(), g.VMID)) +
		theme.Faint.Render("  "+g.Name)
	if m.cfgLoading {
		return head + "\n\n " + m.spinner.View() + " Loading…"
	}
	return head + "\n\n" + m.cfgView.View()
}

// highlightConfig colors the keys of "key: value" lines.
func highlightConfig(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "#") {
			lines[i] = " " + theme.Faint.Render(l)
			continue
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			lines[i] = " " + theme.Info.Render(k) + theme.Faint.Render(":") + v
			continue
		}
		lines[i] = " " + l
	}
	return strings.Join(lines, "\n")
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
