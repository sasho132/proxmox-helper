// Package snapshots is the Snapshots tab: per-guest snapshot tree
// (create, roll back, delete) and vzdump backups (run, list, delete).
package snapshots

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"proxmox-helper/internal/pve"
	"proxmox-helper/internal/ui/format"
)

const (
	refreshInterval = 10 * time.Second
	snapTimeout     = 30 * time.Minute // a VM snapshot with RAM can take a while
	backupTimeout   = 6 * time.Hour
	maxLogLines     = 3000
)

type mode int

const (
	modeList mode = iota
	modeConfirm
	modeCreate
	modeBackup
	modeLog
	modeRestore
)

type focus int

const (
	focusGuests focus = iota
	focusDetail
)

type itemKind int

const (
	itSection itemKind = iota
	itSnap
	itBackup
	itNote
)

// item is one line of the detail pane.
type item struct {
	kind   itemKind
	text   string // itSection, itNote
	prefix string // tree drawing for itSnap
	snap   pve.Snapshot
	backup pve.Backup
}

func (it item) selectable() bool { return it.kind == itSnap || it.kind == itBackup }

// guestState is what the tab knows about one guest beyond pve.Guest.
type guestState struct {
	snaps     []pve.Snapshot
	loaded    bool
	loading   bool
	err       error
	fetchedAt time.Time

	op        string // operation in flight, "" when idle
	opStarted time.Time
	lastLine  string
	log       []string
}

func (s *guestState) appendLog(l string) {
	s.log = append(s.log, l)
	if len(s.log) > maxLogLines {
		s.log = append(s.log[:0:0], s.log[len(s.log)-maxLogLines*3/4:]...)
	}
}

// snapCount excludes the "current" pseudo-snapshot.
func (s *guestState) snapCount() int {
	n := 0
	for _, x := range s.snaps {
		if !x.Current {
			n++
		}
	}
	return n
}

type confirmKind int

const (
	confirmRollback confirmKind = iota
	confirmDeleteSnap
	confirmDeleteBackup
	confirmAbort
	confirmRestore
)

// Messages owned by this screen.
type (
	tickMsg   struct{}
	guestsMsg struct {
		guests []pve.Guest
		err    error
	}
	snapsMsg struct {
		vmid  int
		snaps []pve.Snapshot
		err   error
	}
	backupsMsg struct {
		storages []pve.Storage
		disks    []pve.StorageStatus
		backups  []pve.Backup
		err      error
	}
	nextIDMsg struct {
		id  int
		err error
	}
	// backupCfgMsg carries the storages a backup's disks were on.
	backupCfgMsg struct {
		volid    string
		storages []string
		err      error
	}
	// opEvent carries output lines and, last, the result of an operation.
	// Both travel on one channel so the result never overtakes its output.
	opEvent struct {
		vmid  int
		line  string
		done  bool
		label string
		err   error
		after afterOp
	}
	eventsMsg []opEvent
)

// afterOp says what to reload when an operation finishes.
type afterOp struct {
	snaps, backups, guests bool
	restored               int // VMID whose disks a restore replaced (its snapshots are gone)
}

type Model struct {
	backend pve.Backend

	width, height int
	mode          mode
	focus         focus

	real    []pve.Guest // guests that exist on the node
	guests  []pve.Guest // real guests plus deleted ones that still have backups
	state   map[int]*guestState
	gcur    int
	goff    int
	loaded  bool
	loading bool
	listErr error

	storages       []pve.Storage
	disks          []pve.StorageStatus // all storages, for restore targets
	backups        map[int][]pve.Backup
	backupsLoaded  bool
	backupsLoading bool
	backupsErr     error

	items []item
	icur  int
	ioff  int

	events chan opEvent
	sem    chan struct{} // limits parallel pvesh calls while loading
	ctx    context.Context
	cancel context.CancelFunc
	active int

	spinner  spinner.Model
	spinning bool

	notice    string
	noticeErr bool
	noticeAt  time.Time

	confirm struct {
		kind   confirmKind
		vmid   int
		snap   pve.Snapshot
		backup pve.Backup
		text   string
	}
	create struct {
		name, desc textinput.Model
		vmstate    bool
		field      int
		err        string
	}
	backupForm struct {
		storage int
		mode    int
		field   int
	}
	restore restoreForm
	logView viewport.Model
	logID   int
}

// restoreForm is the state of the restore dialog.
type restoreForm struct {
	backup  pve.Backup
	source  int  // guest whose backup list it came from
	newID   bool // restore under a new VMID instead of the backup's own
	idInput textinput.Model
	idTyped bool // user edited the VMID, so don't overwrite it with nextid
	storage int  // 0 = original storages, else restoreStorages()[storage-1]
	// origin is where the backed-up disks were; missing are those of them
	// this node does not have, so "original storage" cannot work.
	origin, missing []string
	cfgErr          string
	unique          bool
	start           bool
	field           int
	err             string
	opt             pve.RestoreOptions // filled on submit, used on confirm
}

// missing marks a guest that no longer exists but still has backups.
const missing = "missing"

func isMissing(g pve.Guest) bool { return g.Status == missing }

func New(b pve.Backend) *Model {
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	ctx, cancel := context.WithCancel(context.Background())
	m := &Model{
		backend: b,
		state:   map[int]*guestState{},
		backups: map[int][]pve.Backup{},
		events:  make(chan opEvent, 1024),
		sem:     make(chan struct{}, 4),
		ctx:     ctx,
		cancel:  cancel,
		spinner: sp,
		logView: viewport.New(0, 0),
	}
	m.create.name = textinput.New()
	m.create.name.CharLimit = 40
	m.create.name.Prompt = ""
	m.create.desc = textinput.New()
	m.create.desc.CharLimit = 200
	m.create.desc.Prompt = ""
	m.create.desc.Placeholder = "optional"
	m.restore.idInput = textinput.New()
	m.restore.idInput.Prompt = ""
	m.restore.idInput.CharLimit = 9
	m.restore.idInput.Width = 10
	return m
}

func (m *Model) Title() string { return "Snapshots" }

func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.fetchGuests(), m.fetchBackups(), m.tick(), m.waitEvents(), m.startSpin())
}

func (m *Model) SetSize(w, h int) {
	m.width, m.height = w, h
	m.logView.Width = w
	m.logView.Height = max(h-2, 1)
	if m.mode == modeLog {
		m.refreshLog() // re-wrap for the new width
	}
	m.create.name.Width = min(w-24, 40)
	m.create.desc.Width = min(w-24, 70)
	m.clampGuests()
	m.clampItems()
}

func (m *Model) Capturing() bool { return m.mode != modeList }

func (m *Model) Busy() bool { return m.active > 0 }

// staleAfter is how old a guest's snapshot list may get before moving onto
// it reloads it. Other tabs (the updater) can create snapshots.
const staleAfter = 15 * time.Second

// Activate reloads the selected guest and the backup list when the tab is
// opened, since other tabs may have changed them.
func (m *Model) Activate() tea.Cmd {
	if !m.loaded {
		return nil
	}
	return tea.Batch(m.refreshCurrent(0), m.fetchBackups())
}

// refreshCurrent reloads the selected guest's snapshots if they are older than maxAge.
func (m *Model) refreshCurrent(maxAge time.Duration) tea.Cmd {
	g, ok := m.currentGuest()
	if !ok {
		return nil
	}
	if s := m.st(g.VMID); s.op == "" && time.Since(s.fetchedAt) >= maxAge {
		return m.fetchSnaps(g)
	}
	return nil
}

func (m *Model) Stop() { m.cancel() }

func (m *Model) st(vmid int) *guestState {
	s := m.state[vmid]
	if s == nil {
		s = &guestState{}
		m.state[vmid] = s
	}
	return s
}

func (m *Model) currentGuest() (pve.Guest, bool) {
	if m.gcur < 0 || m.gcur >= len(m.guests) {
		return pve.Guest{}, false
	}
	return m.guests[m.gcur], true
}

func (m *Model) currentItem() (item, bool) {
	if m.icur < 0 || m.icur >= len(m.items) || !m.items[m.icur].selectable() {
		return item{}, false
	}
	return m.items[m.icur], true
}

func (m *Model) setNotice(msg string, isErr bool) {
	m.notice, m.noticeErr, m.noticeAt = msg, isErr, time.Now()
}

// ---------------------------------------------------------------- commands

func (m *Model) tick() tea.Cmd {
	return tea.Tick(refreshInterval, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *Model) startSpin() tea.Cmd {
	if m.spinning {
		return nil
	}
	m.spinning = true
	return m.spinner.Tick
}

func (m *Model) needsSpinner() bool {
	if m.active > 0 || (m.loading && !m.loaded) || m.backupsLoading {
		return true
	}
	if g, ok := m.currentGuest(); ok && m.st(g.VMID).loading {
		return true
	}
	return false
}

func (m *Model) fetchGuests() tea.Cmd {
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

func (m *Model) fetchSnaps(g pve.Guest) tea.Cmd {
	s := m.st(g.VMID)
	if s.loading || isMissing(g) {
		return nil
	}
	s.loading = true
	b, sem := m.backend, m.sem
	return func() tea.Msg {
		sem <- struct{}{}
		defer func() { <-sem }()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		snaps, err := b.Snapshots(ctx, g)
		return snapsMsg{vmid: g.VMID, snaps: snaps, err: err}
	}
}

func (m *Model) fetchBackups() tea.Cmd {
	if m.backupsLoading {
		return nil
	}
	m.backupsLoading = true
	b := m.backend
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		storages, err := b.BackupStorages(ctx)
		if err != nil {
			return backupsMsg{err: err}
		}
		var all []pve.Backup
		var errs []string
		for _, s := range storages {
			if !s.Active {
				continue
			}
			list, err := b.Backups(ctx, s.Name)
			if err != nil {
				errs = append(errs, s.Name+": "+err.Error())
				continue
			}
			all = append(all, list...)
		}
		msg := backupsMsg{storages: storages, backups: all}
		if disks, err := b.Storages(ctx); err == nil {
			msg.disks = disks
		}
		if len(errs) > 0 {
			msg.err = fmt.Errorf("%s", strings.Join(errs, "; "))
		}
		return msg
	}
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

// runOp runs one operation on a guest in the background. fn may report
// output lines through onLine.
func (m *Model) runOp(g pve.Guest, label string, timeout time.Duration, after afterOp,
	fn func(ctx context.Context, onLine func(string)) error) tea.Cmd {
	s := m.st(g.VMID)
	s.op, s.opStarted, s.lastLine = label, time.Now(), ""
	s.appendLog(fmt.Sprintf("── %s · %s ──", label, time.Now().Format("2006-01-02 15:04:05")))
	m.active++
	ctx, ch, id := m.ctx, m.events, g.VMID
	run := func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		err := fn(ctx, func(l string) { ch <- opEvent{vmid: id, line: l} })
		if err != nil && ctx.Err() == context.Canceled {
			err = fmt.Errorf("aborted")
		}
		ch <- opEvent{vmid: id, done: true, label: label, err: err, after: after}
		return nil
	}
	return tea.Batch(run, m.startSpin())
}

// ------------------------------------------------------------------ update

func (m *Model) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tickMsg:
		return tea.Batch(m.fetchGuests(), m.tick(), m.refreshCurrent(staleAfter))

	case guestsMsg:
		m.loading = false
		if msg.err != nil {
			m.listErr = msg.err
			return nil
		}
		m.listErr = nil
		return m.mergeGuests(msg.guests)

	case snapsMsg:
		s := m.st(msg.vmid)
		s.loading = false
		s.err = msg.err
		s.fetchedAt = time.Now()
		if msg.err == nil {
			s.snaps, s.loaded = msg.snaps, true
		}
		m.rebuildItems()
		return nil

	case backupsMsg:
		m.backupsLoading = false
		m.backupsErr = msg.err
		if msg.storages != nil || msg.err == nil {
			m.storages = msg.storages
			m.backups = map[int][]pve.Backup{}
			for _, b := range msg.backups {
				m.backups[b.VMID] = append(m.backups[b.VMID], b)
			}
			for _, list := range m.backups {
				sort.Slice(list, func(i, j int) bool { return list[i].Time.After(list[j].Time) })
			}
			m.backupsLoaded = true
		}
		if msg.disks != nil {
			m.disks = msg.disks
		}
		m.rebuildGuestList()
		return nil

	case backupCfgMsg:
		m.applyBackupConfig(msg)
		return nil

	case nextIDMsg:
		if msg.err == nil && !m.restore.idTyped {
			m.restore.idInput.SetValue(fmt.Sprint(msg.id))
			m.restore.idInput.CursorEnd()
		}
		return nil

	case eventsMsg:
		cmds := []tea.Cmd{m.waitEvents()}
		for _, e := range msg {
			cmds = append(cmds, m.applyEvent(e))
		}
		return tea.Batch(cmds...)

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
		case modeCreate:
			return m.handleCreateKey(msg)
		case modeBackup:
			return m.handleBackupKey(msg)
		case modeLog:
			return m.handleLogKey(msg)
		case modeRestore:
			return m.handleRestoreKey(msg)
		default:
			return m.handleListKey(msg)
		}
	}
	return nil
}

func (m *Model) mergeGuests(guests []pve.Guest) tea.Cmd {
	m.real = m.real[:0]
	for _, g := range guests {
		if !g.Template {
			m.real = append(m.real, g)
		}
	}
	var cmds []tea.Cmd
	for _, g := range m.real {
		if s := m.st(g.VMID); !s.loaded && !s.loading && s.err == nil {
			cmds = append(cmds, m.fetchSnaps(g))
		}
	}
	m.loaded = true
	m.rebuildGuestList()
	return tea.Batch(cmds...)
}

// rebuildGuestList shows the real guests plus, for every VMID that only
// has backups left, a placeholder named after its newest backup.
func (m *Model) rebuildGuestList() {
	selID := -1
	if g, ok := m.currentGuest(); ok {
		selID = g.VMID
	}
	exists := map[int]bool{}
	list := append([]pve.Guest(nil), m.real...)
	for _, g := range m.real {
		exists[g.VMID] = true
	}
	for id, backups := range m.backups {
		if exists[id] || len(backups) == 0 {
			continue
		}
		newest := backups[0]
		name := newest.Notes
		if name == "" {
			name = fmt.Sprintf("vm-%d", id)
		}
		list = append(list, pve.Guest{VMID: id, Name: name, Kind: newest.GuestKind(), Status: missing})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].VMID < list[j].VMID })
	m.guests = list
	for i, g := range m.guests {
		if g.VMID == selID {
			m.gcur = i
		}
	}
	m.clampGuests()
	m.rebuildItems()
}

func (m *Model) applyEvent(e opEvent) tea.Cmd {
	s := m.st(e.vmid)
	if !e.done {
		s.appendLog(e.line)
		s.lastLine = timestampRE.ReplaceAllString(e.line, "")
		if m.mode == modeLog && m.logID == e.vmid {
			m.refreshLog()
		}
		return nil
	}
	m.active--
	elapsed := time.Since(s.opStarted)
	s.op, s.lastLine = "", ""
	name := m.guestLabel(e.vmid)
	if e.err != nil {
		s.appendLog("→ failed: " + e.err.Error())
		m.setNotice(fmt.Sprintf("%s: %s failed (L for the full log): %s", name, e.label, e.err), true)
	} else {
		s.appendLog(fmt.Sprintf("→ done in %s", format.Duration(elapsed)))
		m.setNotice(fmt.Sprintf("%s: %s done", name, e.label), false)
	}
	if m.mode == modeLog && m.logID == e.vmid {
		m.refreshLog()
	}
	var cmds []tea.Cmd
	if id := e.after.restored; id != 0 {
		rs := m.st(id)
		rs.snaps, rs.loaded, rs.err = nil, false, nil
	}
	if e.after.snaps {
		if g, ok := m.guestByID(e.vmid); ok {
			cmds = append(cmds, m.fetchSnaps(g))
		}
	}
	if e.after.backups {
		cmds = append(cmds, m.fetchBackups())
	}
	if e.after.guests {
		cmds = append(cmds, m.fetchGuests())
	}
	return tea.Batch(cmds...)
}

// timestampRE matches the "2026-12-06 03:00:01 " prefix of vzdump lines.
var timestampRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} `)

func (m *Model) guestByID(id int) (pve.Guest, bool) {
	for _, g := range m.guests {
		if g.VMID == id {
			return g, true
		}
	}
	return pve.Guest{}, false
}

func (m *Model) guestLabel(id int) string {
	if g, ok := m.guestByID(id); ok {
		return fmt.Sprintf("%s %d (%s)", g.KindLabel(), g.VMID, g.Name)
	}
	return fmt.Sprintf("%d", id)
}

// ----------------------------------------------------------------- items

// rebuildItems lays out the detail pane for the selected guest: the
// snapshot tree, then its backups.
func (m *Model) rebuildItems() {
	var prev item
	hadPrev := false
	if it, ok := m.currentItem(); ok {
		prev, hadPrev = it, true
	}
	m.items = m.items[:0]
	g, ok := m.currentGuest()
	if !ok {
		m.clampItems()
		return
	}
	s := m.st(g.VMID)

	if isMissing(g) {
		m.items = append(m.items, item{kind: itNote, text: "This guest no longer exists. Select a backup and press enter to restore it."})
	} else {
		m.items = append(m.items, item{kind: itSection, text: fmt.Sprintf("Snapshots (%d)", s.snapCount())})
	}
	switch {
	case isMissing(g):
	case s.err != nil && !s.loaded:
		m.items = append(m.items, item{kind: itNote, text: "✗ " + s.err.Error()})
	case !s.loaded:
		m.items = append(m.items, item{kind: itNote, text: "loading…"})
	default:
		m.items = append(m.items, snapshotTree(s.snaps)...)
	}

	list := m.backups[g.VMID]
	m.items = append(m.items, item{kind: itNote}, item{kind: itSection, text: fmt.Sprintf("Backups (%d)", len(list))})
	if len(list) > 0 && !isMissing(g) {
		m.items[len(m.items)-1].text += "  · enter on a backup to restore"
	}
	switch {
	case !m.backupsLoaded && m.backupsErr == nil:
		m.items = append(m.items, item{kind: itNote, text: "loading…"})
	case len(m.storages) == 0 && m.backupsLoaded:
		m.items = append(m.items, item{kind: itNote, text: "no storage on this node accepts backups"})
	case len(list) == 0:
		m.items = append(m.items, item{kind: itNote, text: "no backups (press b to make one)"})
	}
	for _, b := range list {
		m.items = append(m.items, item{kind: itBackup, backup: b})
	}
	if m.backupsErr != nil {
		m.items = append(m.items, item{kind: itNote, text: "✗ " + m.backupsErr.Error()})
	}

	// Keep the cursor on the same snapshot/backup if it still exists.
	m.icur = -1
	if hadPrev {
		for i, it := range m.items {
			if it.kind == prev.kind && ((it.kind == itSnap && it.snap.Name == prev.snap.Name) ||
				(it.kind == itBackup && it.backup.Volid == prev.backup.Volid)) {
				m.icur = i
				break
			}
		}
	}
	if m.icur < 0 {
		m.icur = m.firstSelectable()
	}
	m.clampItems()
}

// snapshotTree orders snapshots parent-first with tree drawing prefixes.
func snapshotTree(snaps []pve.Snapshot) []item {
	names := map[string]bool{}
	for _, s := range snaps {
		names[s.Name] = true
	}
	children := map[string][]pve.Snapshot{}
	var roots []pve.Snapshot
	for _, s := range snaps {
		if s.Parent == "" || !names[s.Parent] {
			roots = append(roots, s)
		} else {
			children[s.Parent] = append(children[s.Parent], s)
		}
	}
	var out []item
	var visit func(s pve.Snapshot, prefix string, last, root bool)
	visit = func(s pve.Snapshot, prefix string, last, root bool) {
		conn, next := "", prefix
		if !root {
			if last {
				conn, next = "└─ ", prefix+"   "
			} else {
				conn, next = "├─ ", prefix+"│  "
			}
		}
		out = append(out, item{kind: itSnap, snap: s, prefix: prefix + conn})
		kids := children[s.Name]
		for i, k := range kids {
			visit(k, next, i == len(kids)-1, false)
		}
	}
	for i, r := range roots {
		visit(r, "", i == len(roots)-1, true)
	}
	return out
}

func (m *Model) firstSelectable() int {
	for i, it := range m.items {
		if it.selectable() {
			return i
		}
	}
	return 0
}

func (m *Model) moveItem(d int) {
	i := m.icur
	for {
		i += d
		if i < 0 || i >= len(m.items) {
			return
		}
		if m.items[i].selectable() {
			m.icur = i
			m.clampItems()
			return
		}
	}
}

// paneHeight is the body minus the status line. Each pane's first line is
// its header, so paneHeight()-1 rows of content fit.
func (m *Model) paneHeight() int { return max(m.height-1, 2) }

func (m *Model) clampGuests() {
	if m.gcur >= len(m.guests) {
		m.gcur = len(m.guests) - 1
	}
	if m.gcur < 0 {
		m.gcur = 0
	}
	h := m.paneHeight() - 1
	if m.gcur < m.goff {
		m.goff = m.gcur
	}
	if m.gcur >= m.goff+h {
		m.goff = m.gcur - h + 1
	}
	m.goff = min(m.goff, max(len(m.guests)-h, 0))
}

func (m *Model) clampItems() {
	h := m.paneHeight() - 1
	if m.icur < m.ioff {
		m.ioff = m.icur
		// Show the section header above the first item.
		if m.ioff > 0 && m.items[m.ioff-1].kind == itSection {
			m.ioff--
		}
	}
	if m.icur >= m.ioff+h {
		m.ioff = m.icur - h + 1
	}
	m.ioff = max(min(m.ioff, max(len(m.items)-h, 0)), 0)
}
