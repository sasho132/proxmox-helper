// Package updates is the LXC updater screen: detect how each container is
// updated, check for pending updates, apply them in parallel, and restart
// the containers that ask for it.
package updates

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

	"proxmox-helper/internal/config"
	"proxmox-helper/internal/pve"
	upd "proxmox-helper/internal/updater"
)

type mode int

const (
	modeList mode = iota
	modeFilter
	modeConfirm
	modePicker
	modeLogs
)

// phase is what is happening to a container right now.
type phase int

const (
	phIdle phase = iota
	phQueued
	phDetecting
	phChecking
	phUpdating
	phRebooting
)

type opKind int

const (
	opDetect opKind = iota
	opCheck
	opUpdate
	opReboot
)

func (o opKind) phase() phase {
	return [...]phase{phDetecting, phChecking, phUpdating, phRebooting}[o]
}

func (o opKind) String() string {
	return [...]string{"detect", "check", "update", "restart"}[o]
}

const maxLogLines = 3000

// row is one container and everything the updater knows about it.
type row struct {
	g pve.Guest

	detected bool
	det      upd.Detection
	detErr   error

	choice    string // method picked with m this session ("" = config/auto)
	method    upd.Method
	methodErr error

	pending int // pending updates, -1 = not checked
	phase   phase
	queued  opKind
	started time.Time

	result      string // outcome of the last operation
	failed      bool
	needsReboot bool
	selected    bool

	log []string
}

func (r *row) appendLog(line string) {
	r.log = append(r.log, line)
	if len(r.log) > maxLogLines {
		r.log = append(r.log[:0:0], r.log[len(r.log)-maxLogLines*3/4:]...)
	}
}

func (r *row) busy() bool { return r.phase != phIdle }

func (r *row) label() string { return fmt.Sprintf("%d (%s)", r.g.VMID, r.g.Name) }

// Messages owned by this screen.
type (
	tickMsg struct{}
	listMsg struct {
		guests []pve.Guest
		err    error
	}
	eventsMsg      []event
	interactiveMsg struct{ e event }
	snapReadyMsg   struct {
		vmid   int
		script string
		lines  []string
		err    error
		start  time.Time
	}
)

type Model struct {
	backend  pve.Backend
	cfg      config.Updater
	settings upd.Settings

	width, height int
	mode          mode

	rows    []*row
	byID    map[int]*row
	visible []int // indices into rows
	cursor  int
	offset  int

	loading bool
	loaded  bool
	listErr error

	filter textinput.Model

	// Background work: jobs send events on a channel the UI drains.
	events   chan event
	sem      chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
	active   int // queued + running jobs
	mutating int // of those, updates and restarts
	batch    struct {
		op        opKind
		total, ok int
		updates   int
	}

	spinner  spinner.Model
	spinning bool

	notice    string
	noticeErr bool
	noticeAt  time.Time

	confirm struct {
		op   opKind
		ids  []int
		text string
	}
	picker struct {
		vmid   int
		keys   []string
		labels []string
		cursor int
	}
	logView viewport.Model
	logID   int
}

func New(b pve.Backend, cfg config.Updater) *Model {
	fi := textinput.New()
	fi.Prompt = "/ "
	fi.Placeholder = "name, id, method…"
	fi.CharLimit = 64

	sp := spinner.New()
	sp.Spinner = spinner.MiniDot

	ctx, cancel := context.WithCancel(context.Background())
	return &Model{
		backend:  b,
		cfg:      cfg,
		settings: upd.Settings{Commands: cfg.Distros, SilentHelper: cfg.SilentHelper},
		byID:     map[int]*row{},
		filter:   fi,
		events:   make(chan event, 1024),
		sem:      make(chan struct{}, cfg.Concurrency),
		ctx:      ctx,
		cancel:   cancel,
		spinner:  sp,
		logView:  viewport.New(0, 0),
	}
}

func (m *Model) Title() string { return "Updater" }

func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.fetch(), m.tick(), m.waitEvents(), m.startSpin())
}

func (m *Model) SetSize(w, h int) {
	m.width, m.height = w, h
	m.filter.Width = max(w-4, 10)
	m.logView.Width = w
	m.logView.Height = max(h-2, 1)
	m.refreshLog() // re-wrap for the new width
	m.clamp()
}

func (m *Model) Capturing() bool { return m.mode != modeList }

// Busy is true while updates or restarts run; the app asks before quitting.
func (m *Model) Busy() bool { return m.mutating > 0 }

// Stop aborts all running work (called when the app quits).
func (m *Model) Stop() { m.cancel() }

// ---------------------------------------------------------------- commands

const listInterval = 10 * time.Second

func (m *Model) tick() tea.Cmd {
	return tea.Tick(listInterval, func(time.Time) tea.Msg { return tickMsg{} })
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
		return listMsg{guests: g, err: err}
	}
}

// waitEvents blocks for the next job event, then drains whatever else is
// queued so a chatty update costs one redraw per batch, not per line.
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

func (m *Model) startSpin() tea.Cmd {
	if m.spinning {
		return nil
	}
	m.spinning = true
	return m.spinner.Tick
}

func (m *Model) setNotice(msg string, isErr bool) {
	m.notice, m.noticeErr, m.noticeAt = msg, isErr, time.Now()
}

// ------------------------------------------------------------------ update

func (m *Model) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tickMsg:
		return tea.Batch(m.fetch(), m.tick())

	case listMsg:
		m.loading = false
		if msg.err != nil {
			m.listErr = msg.err
			return nil
		}
		m.listErr = nil
		m.loaded = true
		return m.merge(msg.guests)

	case eventsMsg:
		var cmds []tea.Cmd
		for _, e := range msg {
			cmds = append(cmds, m.apply(e))
		}
		cmds = append(cmds, m.waitEvents())
		return tea.Batch(cmds...)

	case interactiveMsg:
		return m.apply(msg.e)

	case snapReadyMsg:
		r := m.byID[msg.vmid]
		if r == nil {
			return nil
		}
		for _, l := range msg.lines {
			r.appendLog(l)
		}
		if msg.err != nil {
			return m.apply(event{vmid: msg.vmid, kind: evUpdate, err: msg.err, dur: time.Since(msg.start)})
		}
		return m.execInteractive(msg.vmid, msg.script, msg.start)

	case spinner.TickMsg:
		if m.active == 0 && !(m.loading && !m.loaded) {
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
		case modePicker:
			return m.handlePickerKey(msg)
		case modeLogs:
			return m.handleLogsKey(msg)
		default:
			return m.handleListKey(msg)
		}
	}
	return nil
}

// merge folds a fresh guest list into the rows, keeping per-row state, and
// starts detection for running containers that have not been detected.
func (m *Model) merge(guests []pve.Guest) tea.Cmd {
	sel := m.selectedID()
	seen := map[int]bool{}
	var cmds []tea.Cmd
	for _, g := range guests {
		if g.Kind != pve.KindLXC || g.Template || !m.cfg.Containers.Allows(g) {
			continue
		}
		seen[g.VMID] = true
		r, ok := m.byID[g.VMID]
		if !ok {
			r = &row{pending: -1}
			m.byID[g.VMID] = r
			m.rows = append(m.rows, r)
		}
		wasRunning := r.g.Running()
		r.g = g
		if g.Running() && !r.busy() && (!r.detected && r.detErr == nil || !wasRunning && ok) {
			cmds = append(cmds, m.launchDetect(r))
		}
	}
	kept := m.rows[:0]
	for _, r := range m.rows {
		if seen[r.g.VMID] || r.busy() {
			kept = append(kept, r)
		} else {
			delete(m.byID, r.g.VMID)
		}
	}
	m.rows = kept
	sort.Slice(m.rows, func(i, j int) bool { return m.rows[i].g.VMID < m.rows[j].g.VMID })
	m.rebuild(sel)
	return tea.Batch(cmds...)
}

func (m *Model) resolve(r *row) {
	if !r.detected {
		return
	}
	want := r.choice
	if want == "" {
		want = upd.Lookup(m.cfg.Methods, r.g)
	}
	r.method, r.methodErr = upd.Resolve(r.det, want, upd.Lookup(m.cfg.Overrides, r.g))
}

// apply handles one event from a job.
func (m *Model) apply(e event) tea.Cmd {
	r := m.byID[e.vmid]
	if r == nil {
		return nil
	}
	switch e.kind {
	case evLog:
		r.appendLog(e.line)
		if m.mode == modeLogs && m.logID == r.g.VMID {
			m.refreshLog()
		}
		return nil
	case evPhase:
		r.phase, r.started = e.phase, time.Now()
		return nil
	}

	// Everything below is the final event of a job.
	m.active--
	r.phase = phIdle
	var cmd tea.Cmd
	switch e.kind {
	case evDetect:
		r.detErr = e.err
		if e.err == nil {
			r.detected, r.det = true, e.det
			m.resolve(r)
		}
		return nil

	case evCheck:
		if e.err != nil {
			r.failed, r.result = true, "check failed: "+e.err.Error()
		} else {
			r.failed, r.result, r.pending = false, "", e.count
			m.batch.ok++
			m.batch.updates += e.count
		}
		r.appendLog(fmt.Sprintf("→ %s", ifErr(e.err, fmt.Sprintf("%d pending updates", e.count))))

	case evUpdate:
		m.mutating--
		if e.err != nil {
			r.failed, r.result = true, "update failed: "+e.err.Error()
		} else {
			m.batch.ok++
			r.failed, r.result = false, "updated in "+fmtDur(e.dur)
			// The pending count is the package manager's, so it is only
			// known to be zero if the update ran the package manager.
			if r.method.Kind == upd.KindPkg || r.method.OS != "" {
				r.pending = 0
			} else {
				r.pending = -1
			}
			r.needsReboot = e.reboot
			if e.reboot && m.cfg.RebootAfterUpdate {
				cmd = m.launchReboot(r)
			}
		}
		r.appendLog(fmt.Sprintf("→ %s", ifErr(e.err, "updated in "+fmtDur(e.dur)+ifStr(e.reboot, ", restart needed"))))

	case evReboot:
		m.mutating--
		if e.err != nil {
			r.failed, r.result = true, "restart failed: "+e.err.Error()
		} else {
			m.batch.ok++
			r.failed, r.result, r.needsReboot = false, "restarted", false
		}
		r.appendLog(fmt.Sprintf("→ %s", ifErr(e.err, "restarted")))
		cmd = m.fetch()
	}
	if m.mode == modeLogs && m.logID == r.g.VMID {
		m.refreshLog()
	}
	if m.active == 0 {
		m.finishBatch()
	}
	return cmd
}

// finishBatch sets the summary notice once every job of an operation ended.
func (m *Model) finishBatch() {
	b := m.batch
	if b.total == 0 {
		return
	}
	failed := b.total - b.ok
	var msg string
	switch b.op {
	case opCheck:
		have := 0
		for _, r := range m.rows {
			if r.pending > 0 {
				have++
			}
		}
		if have == 0 && failed == 0 {
			msg = "all checked containers are up to date"
		} else {
			msg = fmt.Sprintf("checked %d/%d: %d have %d updates", b.ok, b.total, have, b.updates)
		}
	case opUpdate:
		msg = fmt.Sprintf("updated %d/%d containers", b.ok, b.total)
		if n := m.rebootCount(); n > 0 {
			msg += fmt.Sprintf(" · %d need a restart (press R)", n)
		}
	case opReboot:
		msg = fmt.Sprintf("restarted %d/%d containers", b.ok, b.total)
	}
	if failed > 0 {
		msg += fmt.Sprintf(" · %d failed (enter shows the log)", failed)
	}
	m.setNotice(msg, failed > 0)
	m.batch.total, m.batch.ok, m.batch.updates = 0, 0, 0
}

func (m *Model) rebootCount() int {
	n := 0
	for _, r := range m.rows {
		if r.needsReboot {
			n++
		}
	}
	return n
}

// --------------------------------------------------------------- selection

func (m *Model) current() *row {
	if m.cursor < 0 || m.cursor >= len(m.visible) {
		return nil
	}
	return m.rows[m.visible[m.cursor]]
}

func (m *Model) selectedID() int {
	if r := m.current(); r != nil {
		return r.g.VMID
	}
	return -1
}

// targets are the selected rows, or the row under the cursor if none are selected.
func (m *Model) targets() []*row {
	var out []*row
	for _, r := range m.rows {
		if r.selected {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		if r := m.current(); r != nil {
			out = append(out, r)
		}
	}
	return out
}

func (m *Model) selectedCount() int {
	n := 0
	for _, r := range m.rows {
		if r.selected {
			n++
		}
	}
	return n
}

func (m *Model) rebuild(vmid int) {
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	m.visible = m.visible[:0]
	for i, r := range m.rows {
		if q != "" && !matches(r, q) {
			continue
		}
		m.visible = append(m.visible, i)
	}
	for i, idx := range m.visible {
		if m.rows[idx].g.VMID == vmid {
			m.cursor = i
			break
		}
	}
	m.clamp()
}

func matches(r *row, q string) bool {
	hay := strings.ToLower(strings.Join([]string{
		strconv.Itoa(r.g.VMID), r.g.Name, r.g.Status, r.method.Label(), r.result,
		ifStr(r.needsReboot, "restart"), ifStr(r.pending > 0, "pending updates"),
	}, " "))
	for _, w := range strings.Fields(q) {
		if !strings.Contains(hay, w) {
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
	rows := m.pageSize()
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

// pageSize is how many table rows fit: height minus summary, header and status line.
func (m *Model) pageSize() int { return max(m.height-3, 1) }

func ifErr(err error, ok string) string {
	if err != nil {
		return "failed: " + err.Error()
	}
	return ok
}

func ifStr(c bool, s string) string {
	if c {
		return s
	}
	return ""
}

func fmtDur(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}
