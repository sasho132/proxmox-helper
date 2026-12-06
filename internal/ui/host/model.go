// Package host is the Host tab: node resources, storage, services, and
// host package updates (apt-get update / dist-upgrade).
package host

import (
	"context"
	"fmt"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"proxmox-helper/internal/pve"
	"proxmox-helper/internal/ui/format"
)

const (
	statusInterval = 5 * time.Second
	slowEvery      = 6 // storage and services refresh every 6th status tick (30s)
	opTimeout      = 2 * time.Hour
	maxLogLines    = 5000
)

type mode int

const (
	modeMain mode = iota
	modePackages
	modeLog
	modeConfirm
)

type confirmKind int

const (
	confirmUpgrade confirmKind = iota
	confirmUpgradeInteractive
	confirmAbort
)

// Messages owned by this screen.
type (
	tickMsg   struct{}
	statusMsg struct {
		st  pve.NodeStatus
		err error
	}
	storagesMsg struct {
		st  []pve.StorageStatus
		err error
	}
	servicesMsg struct {
		svc []pve.Service
		err error
	}
	updatesMsg struct {
		upd pve.HostUpdates
		err error
	}
	opEvent struct {
		line  string
		done  bool
		label string
		err   error
	}
	eventsMsg      []opEvent
	interactiveMsg struct{ err error }
)

type Model struct {
	backend pve.Backend
	node    string

	width, height int
	mode          mode
	scroll        int
	pkgScroll     int

	status        pve.NodeStatus
	statusLoaded  bool
	statusLoading bool
	statusErr     error

	storages     []pve.StorageStatus
	storLoading  bool
	storErr      error
	services     []pve.Service
	svcLoading   bool
	svcErr       error
	updates      pve.HostUpdates
	updLoaded    bool
	updLoading   bool
	updErr       error
	ticks        int
	lastStatusAt time.Time

	// One host operation at a time (apt-get update or dist-upgrade).
	op        string
	opStarted time.Time
	lastLine  string
	log       []string
	events    chan opEvent
	ctx       context.Context
	cancel    context.CancelFunc

	spinner  spinner.Model
	spinning bool

	notice    string
	noticeErr bool
	noticeAt  time.Time

	confirm struct {
		kind confirmKind
		text string
	}
	logView viewport.Model
}

func New(b pve.Backend) *Model {
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	ctx, cancel := context.WithCancel(context.Background())
	return &Model{
		backend: b,
		node:    b.NodeName(),
		events:  make(chan opEvent, 1024),
		ctx:     ctx,
		cancel:  cancel,
		spinner: sp,
		logView: viewport.New(0, 0),
	}
}

func (m *Model) Title() string { return "Host" }

func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.fetchStatus(), m.fetchStorages(), m.fetchServices(), m.fetchUpdates(),
		m.tick(), m.waitEvents(), m.startSpin())
}

func (m *Model) SetSize(w, h int) {
	m.width, m.height = w, h
	m.logView.Width = w
	m.logView.Height = max(h-2, 1)
	m.refreshLog() // re-wrap for the new width
}

func (m *Model) Capturing() bool { return m.mode != modeMain }

// Busy is true while apt runs on the host; quitting then asks first.
func (m *Model) Busy() bool { return m.op != "" }

func (m *Model) Stop() { m.cancel() }

// Activate refreshes the updates list when the tab is opened.
func (m *Model) Activate() tea.Cmd {
	return tea.Batch(m.fetchStatus(), m.fetchUpdates())
}

func (m *Model) setNotice(msg string, isErr bool) {
	m.notice, m.noticeErr, m.noticeAt = msg, isErr, time.Now()
}

// ---------------------------------------------------------------- commands

func (m *Model) tick() tea.Cmd {
	return tea.Tick(statusInterval, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *Model) startSpin() tea.Cmd {
	if m.spinning {
		return nil
	}
	m.spinning = true
	return m.spinner.Tick
}

func (m *Model) needsSpinner() bool {
	return m.op != "" || (!m.statusLoaded && m.statusLoading) || m.updLoading
}

func withTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

func (m *Model) fetchStatus() tea.Cmd {
	if m.statusLoading {
		return nil
	}
	m.statusLoading = true
	b := m.backend
	return func() tea.Msg {
		ctx, cancel := withTimeout(20 * time.Second)
		defer cancel()
		st, err := b.NodeStatus(ctx)
		return statusMsg{st, err}
	}
}

func (m *Model) fetchStorages() tea.Cmd {
	if m.storLoading {
		return nil
	}
	m.storLoading = true
	b := m.backend
	return func() tea.Msg {
		ctx, cancel := withTimeout(30 * time.Second)
		defer cancel()
		st, err := b.Storages(ctx)
		return storagesMsg{st, err}
	}
}

func (m *Model) fetchServices() tea.Cmd {
	if m.svcLoading {
		return nil
	}
	m.svcLoading = true
	b := m.backend
	return func() tea.Msg {
		ctx, cancel := withTimeout(20 * time.Second)
		defer cancel()
		s, err := b.Services(ctx)
		return servicesMsg{s, err}
	}
}

func (m *Model) fetchUpdates() tea.Cmd {
	if m.updLoading {
		return nil
	}
	m.updLoading = true
	b := m.backend
	return tea.Batch(func() tea.Msg {
		ctx, cancel := withTimeout(60 * time.Second)
		defer cancel()
		u, err := b.HostUpdates(ctx)
		return updatesMsg{u, err}
	}, m.startSpin())
}

func (m *Model) waitEvents() tea.Cmd {
	ch := m.events
	return func() tea.Msg {
		batch := eventsMsg{<-ch}
		for len(batch) < 512 {
			select {
			case e := <-ch:
				batch = append(batch, e)
			default:
				return batch
			}
		}
		return batch
	}
}

func (m *Model) appendLog(l string) {
	m.log = append(m.log, l)
	if len(m.log) > maxLogLines {
		m.log = append(m.log[:0:0], m.log[len(m.log)-maxLogLines*3/4:]...)
	}
	if m.mode == modeLog {
		m.refreshLog()
	}
}

// runOp runs a host operation in the background, streaming its output.
func (m *Model) runOp(label string, fn func(ctx context.Context, onLine func(string)) error) tea.Cmd {
	if m.op != "" {
		m.setNotice("busy: "+m.op, true)
		return nil
	}
	m.op, m.opStarted, m.lastLine = label, time.Now(), ""
	m.appendLog(fmt.Sprintf("── %s · %s ──", label, time.Now().Format("2006-01-02 15:04:05")))
	ctx, ch := m.ctx, m.events
	run := func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, opTimeout)
		defer cancel()
		err := fn(ctx, func(l string) { ch <- opEvent{line: l} })
		if err != nil && ctx.Err() == context.Canceled {
			err = fmt.Errorf("aborted")
		}
		ch <- opEvent{done: true, label: label, err: err}
		return nil
	}
	return tea.Batch(run, m.startSpin())
}

func (m *Model) startCheck() tea.Cmd {
	b := m.backend
	return m.runOp("apt-get update", b.RefreshHostPackages)
}

func (m *Model) startUpgrade() tea.Cmd {
	b := m.backend
	return m.runOp("apt-get dist-upgrade", b.UpgradeHost)
}

func (m *Model) startInteractiveUpgrade() tea.Cmd {
	if m.op != "" {
		m.setNotice("busy: "+m.op, true)
		return nil
	}
	m.op, m.opStarted = "apt-get dist-upgrade (terminal)", time.Now()
	m.appendLog(fmt.Sprintf("── %s · %s ──", m.op, time.Now().Format("2006-01-02 15:04:05")))
	return tea.ExecProcess(m.backend.UpgradeHostInteractive(), func(err error) tea.Msg { return interactiveMsg{err} })
}

// ------------------------------------------------------------------ update

func (m *Model) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tickMsg:
		m.ticks++
		cmds := []tea.Cmd{m.fetchStatus(), m.tick()}
		if m.ticks%slowEvery == 0 {
			cmds = append(cmds, m.fetchStorages(), m.fetchServices())
		}
		return tea.Batch(cmds...)

	case statusMsg:
		m.statusLoading = false
		m.statusErr = msg.err
		if msg.err == nil {
			m.status, m.statusLoaded, m.lastStatusAt = msg.st, true, time.Now()
		}
	case storagesMsg:
		m.storLoading = false
		m.storErr = msg.err
		if msg.err == nil {
			m.storages = msg.st
		}
	case servicesMsg:
		m.svcLoading = false
		m.svcErr = msg.err
		if msg.err == nil {
			m.services = msg.svc
		}
	case updatesMsg:
		m.updLoading = false
		m.updErr = msg.err
		if msg.err == nil {
			m.updates, m.updLoaded = msg.upd, true
			m.pkgScroll = min(m.pkgScroll, max(len(m.updates.Packages)-1, 0))
		}

	case eventsMsg:
		var cmds []tea.Cmd
		for _, e := range msg {
			cmds = append(cmds, m.applyEvent(e))
		}
		return tea.Batch(append(cmds, m.waitEvents())...)

	case interactiveMsg:
		elapsed := time.Since(m.opStarted)
		m.op = ""
		if msg.err != nil {
			m.appendLog("→ failed: " + msg.err.Error())
			m.setNotice("apt-get dist-upgrade failed: "+msg.err.Error(), true)
		} else {
			m.appendLog("→ done in " + format.Duration(elapsed))
			m.setNotice("apt-get dist-upgrade finished", false)
		}
		return tea.Batch(m.fetchUpdates(), m.fetchStatus(), m.fetchServices())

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
		case modeConfirm:
			return m.handleConfirmKey(msg)
		case modePackages:
			return m.handlePackagesKey(msg)
		case modeLog:
			return m.handleLogKey(msg)
		default:
			return m.handleMainKey(msg)
		}
	}
	return nil
}

func (m *Model) applyEvent(e opEvent) tea.Cmd {
	if !e.done {
		m.appendLog(e.line)
		m.lastLine = e.line
		return nil
	}
	elapsed := time.Since(m.opStarted)
	m.op, m.lastLine = "", ""
	if e.err != nil {
		m.appendLog("→ failed: " + e.err.Error())
		m.setNotice(e.label+" failed: "+e.err.Error()+" (L shows the log)", true)
	} else {
		m.appendLog("→ done in " + format.Duration(elapsed))
		m.setNotice(e.label+" done in "+format.Duration(elapsed), false)
	}
	return tea.Batch(m.fetchUpdates(), m.fetchStatus(), m.fetchServices())
}

// ------------------------------------------------------------------- keys

func (m *Model) handleMainKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "up", "k":
		m.scroll = max(m.scroll-1, 0)
	case "down", "j":
		m.scroll++
	case "pgup":
		m.scroll = max(m.scroll-m.height/2, 0)
	case "pgdown":
		m.scroll += m.height / 2
	case "home", "g":
		m.scroll = 0
	case "c":
		return m.startCheck()
	case "u", "U":
		if m.op != "" {
			m.setNotice("busy: "+m.op, true)
			return nil
		}
		kind := confirmUpgrade
		if msg.String() == "U" {
			kind = confirmUpgradeInteractive
		}
		m.confirm.kind, m.confirm.text = kind, m.upgradeConfirmText(kind == confirmUpgradeInteractive)
		m.mode = modeConfirm
	case "p", "enter":
		m.mode = modePackages
	case "L":
		m.mode = modeLog
		m.refreshLog()
		m.logView.GotoBottom()
	case "r", "f5":
		m.setNotice("refreshing…", false)
		return tea.Batch(m.fetchStatus(), m.fetchStorages(), m.fetchServices(), m.fetchUpdates())
	case "X":
		if m.op == "" {
			m.setNotice("nothing to abort", false)
			return nil
		}
		m.confirm.kind = confirmAbort
		m.confirm.text = "Abort " + m.op + "? Interrupting dpkg can leave packages half-configured (fix with dpkg --configure -a)."
		m.mode = modeConfirm
	}
	return nil
}

func (m *Model) upgradeConfirmText(interactive bool) string {
	n := len(m.updates.Packages)
	text := fmt.Sprintf("Run apt-get dist-upgrade on host %s (%d known package(s))", m.node, n)
	if interactive {
		text += " in this terminal"
	}
	text += "?"
	if n == 0 {
		text += " Nothing known to upgrade; press c to check first."
	}
	if w := m.diskWarnings(); w != "" {
		text += " ⚠ " + w
	}
	return text
}

// diskWarnings flags filesystems too full for a safe upgrade.
func (m *Model) diskWarnings() string {
	st := m.status
	var w []string
	if st.BootTotal > 0 && frac(st.BootUsed, st.BootTotal) > 0.85 {
		w = append(w, fmt.Sprintf("/boot is %.0f%% full, a new kernel may not fit", 100*frac(st.BootUsed, st.BootTotal)))
	}
	if st.RootTotal > 0 && st.RootTotal-st.RootUsed < 2<<30 {
		w = append(w, "less than 2G free on /")
	}
	return joinNonEmpty(w, "; ")
}

func (m *Model) handleConfirmKey(msg tea.KeyMsg) tea.Cmd {
	m.mode = modeMain
	if k := msg.String(); k != "y" && k != "Y" && k != "enter" {
		return nil
	}
	switch m.confirm.kind {
	case confirmUpgrade:
		return m.startUpgrade()
	case confirmUpgradeInteractive:
		return m.startInteractiveUpgrade()
	case confirmAbort:
		m.cancel()
		m.ctx, m.cancel = context.WithCancel(context.Background())
		m.setNotice("aborting…", true)
	}
	return nil
}

func (m *Model) handlePackagesKey(msg tea.KeyMsg) tea.Cmd {
	n := len(m.updates.Packages)
	switch msg.String() {
	case "esc", "q", "p", "enter":
		m.mode = modeMain
	case "up", "k":
		m.pkgScroll = max(m.pkgScroll-1, 0)
	case "down", "j":
		m.pkgScroll = min(m.pkgScroll+1, max(n-1, 0))
	case "pgup":
		m.pkgScroll = max(m.pkgScroll-m.height/2, 0)
	case "pgdown":
		m.pkgScroll = min(m.pkgScroll+m.height/2, max(n-1, 0))
	case "c", "u", "U":
		m.mode = modeMain
		return m.handleMainKey(msg)
	}
	return nil
}

func (m *Model) refreshLog() {
	follow := m.logView.AtBottom()
	m.logView.SetContent(format.Wrap(renderLog(m.log), m.logView.Width-1))
	if follow {
		m.logView.GotoBottom()
	}
}

func (m *Model) handleLogKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "q", "L":
		m.mode = modeMain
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

func frac(used, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return float64(used) / float64(total)
}

func joinNonEmpty(parts []string, sep string) string {
	out := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		if out != "" {
			out += sep
		}
		out += p
	}
	return out
}
