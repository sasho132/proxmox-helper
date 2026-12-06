package updates

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"proxmox-helper/internal/pve"
	"proxmox-helper/internal/ui/format"
	upd "proxmox-helper/internal/updater"
)

type evKind int

const (
	evLog    evKind = iota // a line of output
	evPhase                // a queued job started running
	evDetect               // final events below
	evCheck
	evUpdate
	evReboot
)

// event is sent by jobs to the UI.
type event struct {
	vmid   int
	kind   evKind
	line   string
	phase  phase
	det    upd.Detection
	count  int
	reboot bool
	err    error
	dur    time.Duration
}

func finalKind(op opKind) evKind {
	return [...]evKind{evDetect, evCheck, evUpdate, evReboot}[op]
}

// launch queues a job for r. It waits for a concurrency slot, runs work
// with the op's timeout, and reports through the events channel.
func (m *Model) launch(r *row, op opKind, timeout time.Duration, work func(ctx context.Context, emit func(event)) event) tea.Cmd {
	r.phase, r.queued = phQueued, op
	m.active++
	if op == opUpdate || op == opReboot {
		m.mutating++
	}
	if op != opDetect {
		if m.batch.total == 0 {
			m.batch.op = op
		}
		m.batch.total++
		r.appendLog(fmt.Sprintf("── %s · %s ──", op, time.Now().Format("15:04:05")))
	}

	ctx, sem, ch, vmid := m.ctx, m.sem, m.events, r.g.VMID
	go func() {
		emit := func(e event) {
			e.vmid = vmid
			ch <- e
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			emit(event{kind: finalKind(op), err: fmt.Errorf("aborted")})
			return
		}
		defer func() { <-sem }()
		emit(event{kind: evPhase, phase: op.phase()})

		jctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		start := time.Now()
		e := work(jctx, emit)
		e.kind, e.dur = finalKind(op), time.Since(start)
		emit(e)
	}()
	return m.startSpin()
}

func (m *Model) launchDetect(r *row) tea.Cmd {
	b := m.backend
	return m.launch(r, opDetect, 30*time.Second, func(ctx context.Context, _ func(event)) event {
		out, err := b.Exec(ctx, r.g.VMID, upd.DetectScript, nil)
		return event{det: upd.ParseDetection(out), err: err}
	})
}

func (m *Model) launchCheck(r *row, script string) tea.Cmd {
	b, id := m.backend, r.g.VMID
	return m.launch(r, opCheck, m.cfg.CheckTimeout.Duration, func(ctx context.Context, emit func(event)) event {
		out, err := b.Exec(ctx, id, script, nil)
		if err != nil {
			return event{err: err}
		}
		n, err := upd.ParseCount(out)
		return event{count: n, err: err}
	})
}

func (m *Model) launchUpdate(r *row, script string) tea.Cmd {
	b, g, id := m.backend, r.g, r.g.VMID
	snap, keep := m.cfg.SnapshotBeforeUpdate, m.cfg.SnapshotKeep
	return m.launch(r, opUpdate, m.cfg.UpdateTimeout.Duration, func(ctx context.Context, emit func(event)) event {
		logLine := func(line string) { emit(event{kind: evLog, line: line}) }
		if snap {
			if err := upd.SnapshotBeforeUpdate(ctx, b, g, keep, logLine); err != nil {
				return event{err: err}
			}
		}
		_, err := b.Exec(ctx, id, script, logLine)
		if err != nil {
			return event{err: err}
		}
		return event{reboot: needsReboot(ctx, b, id)}
	})
}

func (m *Model) launchReboot(r *row) tea.Cmd {
	b, g := m.backend, r.g
	return m.launch(r, opReboot, m.cfg.RebootTimeout.Duration, func(ctx context.Context, _ func(event)) event {
		return event{err: b.Do(ctx, g, pve.ActionReboot)}
	})
}

func needsReboot(ctx context.Context, b pve.Backend, vmid int) bool {
	out, err := b.Exec(ctx, vmid, upd.RebootCheckScript, nil)
	return err == nil && strings.TrimSpace(out) == "yes"
}

// runInteractive updates one container attached to the terminal (helper
// scripts without silent mode). The UI is suspended while it runs.
func (m *Model) runInteractive(r *row, script string) tea.Cmd {
	r.phase, r.started = phUpdating, time.Now()
	m.active++
	m.mutating++
	m.batch.op, m.batch.total = opUpdate, m.batch.total+1
	r.appendLog(fmt.Sprintf("── update (interactive) · %s ──", time.Now().Format("15:04:05")))
	if !m.cfg.SnapshotBeforeUpdate {
		return m.execInteractive(r.g.VMID, script, time.Now())
	}
	// Snapshot first, in the background; snapReadyMsg then starts the update.
	b, g, keep, start := m.backend, r.g, m.cfg.SnapshotKeep, time.Now()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 5*time.Minute)
		defer cancel()
		var lines []string
		err := upd.SnapshotBeforeUpdate(ctx, b, g, keep, func(l string) { lines = append(lines, l) })
		return snapReadyMsg{vmid: g.VMID, script: script, lines: lines, err: err, start: start}
	}
}

func (m *Model) execInteractive(id int, script string, start time.Time) tea.Cmd {
	b := m.backend
	return tea.ExecProcess(b.ExecInteractive(id, script), func(err error) tea.Msg {
		e := event{vmid: id, kind: evUpdate, err: err, dur: time.Since(start)}
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			e.reboot = needsReboot(ctx, b, id)
		}
		return interactiveMsg{e}
	})
}

// ---------------------------------------------------------- user actions

// actionable filters targets down to running, idle containers with a
// method, and says why the others were skipped.
func (m *Model) actionable(op opKind) ([]*row, string) {
	var ok []*row
	var why []string
	for _, r := range m.targets() {
		switch {
		case !r.g.Running():
			why = append(why, r.label()+" is not running")
		case r.busy():
			why = append(why, r.label()+" is busy")
		case op != opReboot && r.detErr != nil:
			why = append(why, r.label()+": detection failed")
		case op != opReboot && !r.detected:
			why = append(why, r.label()+" is still being detected")
		case op != opReboot && r.methodErr != nil:
			why = append(why, r.label()+": "+r.methodErr.Error())
		default:
			ok = append(ok, r)
		}
	}
	if len(why) > 2 {
		why = append(why[:2], fmt.Sprintf("%d more", len(why)-2))
	}
	return ok, strings.Join(why, "; ")
}

func (m *Model) startCheck() tea.Cmd {
	rows, why := m.actionable(opCheck)
	if len(rows) == 0 {
		m.setNotice(orDefault(why, "nothing to check"), true)
		return nil
	}
	var cmds []tea.Cmd
	for _, r := range rows {
		script, err := m.settings.CheckScript(r.method, r.det)
		if err != nil {
			r.failed, r.result = true, err.Error()
			continue
		}
		cmds = append(cmds, m.launchCheck(r, script))
	}
	if why != "" {
		m.setNotice("skipped: "+why, true)
	}
	return tea.Batch(cmds...)
}

func (m *Model) requestUpdate() tea.Cmd {
	rows, why := m.actionable(opUpdate)
	if len(rows) == 0 {
		m.setNotice(orDefault(why, "nothing to update"), true)
		return nil
	}
	ids := make([]int, len(rows))
	names := make([]string, len(rows))
	for i, r := range rows {
		ids[i], names[i] = r.g.VMID, r.g.Name
	}
	text := fmt.Sprintf("Update %d container(s): %s?", len(rows), strings.Join(names, ", "))
	if why != "" {
		text += "  (skipping: " + why + ")"
	}
	m.askConfirm(opUpdate, ids, text)
	return nil
}

func (m *Model) startUpdate(ids []int) tea.Cmd {
	var cmds []tea.Cmd
	for _, id := range ids {
		r := m.byID[id]
		if r == nil || r.busy() {
			continue
		}
		script, interactive, err := m.settings.UpdateScript(r.method)
		if err != nil {
			r.failed, r.result = true, err.Error()
			continue
		}
		if interactive {
			if len(ids) > 1 {
				r.failed, r.result = true, "helper script needs a terminal: update it alone, or set silent_helper: true"
				continue
			}
			return m.runInteractive(r, script)
		}
		cmds = append(cmds, m.launchUpdate(r, script))
	}
	return tea.Batch(cmds...)
}

// requestReboot restarts the selected containers, or, with nothing
// selected, every container that asked for a restart.
func (m *Model) requestReboot() tea.Cmd {
	var rows []*row
	why := ""
	if m.selectedCount() > 0 {
		rows, why = m.actionable(opReboot)
	} else {
		for _, r := range m.rows {
			if r.needsReboot && r.g.Running() && !r.busy() {
				rows = append(rows, r)
			}
		}
	}
	if len(rows) == 0 {
		m.setNotice(orDefault(why, "no container needs a restart (select some with space to restart them anyway)"), true)
		return nil
	}
	ids := make([]int, len(rows))
	names := make([]string, len(rows))
	for i, r := range rows {
		ids[i], names[i] = r.g.VMID, r.g.Name
	}
	m.askConfirm(opReboot, ids, fmt.Sprintf("Restart %d container(s): %s?", len(rows), strings.Join(names, ", ")))
	return nil
}

func (m *Model) startReboot(ids []int) tea.Cmd {
	var cmds []tea.Cmd
	for _, id := range ids {
		if r := m.byID[id]; r != nil && !r.busy() {
			cmds = append(cmds, m.launchReboot(r))
		}
	}
	return tea.Batch(cmds...)
}

// redetect re-runs detection on idle running containers (after installing
// a helper script, say).
func (m *Model) redetect() tea.Cmd {
	var cmds []tea.Cmd
	for _, r := range m.rows {
		if r.g.Running() && !r.busy() {
			r.detErr = nil
			cmds = append(cmds, m.launchDetect(r))
		}
	}
	return tea.Batch(cmds...)
}

// abort cancels every queued and running job.
func (m *Model) abort() {
	m.cancel()
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.setNotice("aborting running operations…", true)
}

func (m *Model) askConfirm(op opKind, ids []int, text string) {
	m.confirm.op, m.confirm.ids, m.confirm.text = op, ids, text
	m.mode = modeConfirm
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// ------------------------------------------------------------------- keys

func (m *Model) handleListKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup", "ctrl+u":
		m.move(-m.pageSize())
	case "pgdown", "ctrl+d":
		m.move(m.pageSize())
	case "home", "g":
		m.cursor = 0
		m.clamp()
	case "end", "G":
		m.cursor = len(m.visible) - 1
		m.clamp()
	case " ":
		if r := m.current(); r != nil {
			r.selected = !r.selected
			m.move(1)
		}
	case "a":
		m.toggleAll()
	case "/":
		m.mode = modeFilter
		return m.filter.Focus()
	case "esc":
		if m.filter.Value() != "" {
			m.filter.SetValue("")
			m.rebuild(m.selectedID())
		} else {
			for _, r := range m.rows {
				r.selected = false
			}
		}
	case "c":
		return m.startCheck()
	case "u":
		return m.requestUpdate()
	case "R":
		return m.requestReboot()
	case "m":
		m.openPicker()
	case "enter", "l":
		if r := m.current(); r != nil {
			m.openLogs(r.g.VMID)
		}
	case "r", "f5":
		m.setNotice("refreshing and re-detecting…", false)
		return tea.Batch(m.fetch(), m.redetect())
	case "X":
		if m.active == 0 {
			m.setNotice("nothing to abort", false)
			return nil
		}
		m.askConfirm(-1, nil, fmt.Sprintf("Abort %d running/queued operation(s)?", m.active))
	}
	return nil
}

// toggleAll selects every visible running container, or clears the
// selection if they are all selected already.
func (m *Model) toggleAll() {
	all := true
	for _, i := range m.visible {
		if r := m.rows[i]; r.g.Running() && !r.selected {
			all = false
		}
	}
	for _, i := range m.visible {
		r := m.rows[i]
		r.selected = !all && r.g.Running()
	}
}

func (m *Model) handleConfirmKey(msg tea.KeyMsg) tea.Cmd {
	m.mode = modeList
	if k := msg.String(); k != "y" && k != "Y" && k != "enter" {
		return nil
	}
	switch m.confirm.op {
	case opUpdate:
		return m.startUpdate(m.confirm.ids)
	case opReboot:
		return m.startReboot(m.confirm.ids)
	case -1:
		m.abort()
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
		m.rebuild(m.selectedID())
		return nil
	case "up", "down":
		m.mode = modeList
		m.filter.Blur()
		return m.handleListKey(msg)
	}
	var cmd tea.Cmd
	m.filter, cmd = m.filter.Update(msg)
	m.rebuild(m.selectedID())
	return cmd
}

// ----------------------------------------------------------------- picker

func (m *Model) openPicker() {
	r := m.current()
	if r == nil {
		return
	}
	if !r.detected {
		m.setNotice(r.label()+" has not been detected yet (is it running?)", true)
		return
	}
	override := upd.Lookup(m.cfg.Overrides, r.g)
	auto, err := upd.Resolve(r.det, "auto", override)
	autoLabel := "auto → " + auto.Label()
	if err != nil {
		autoLabel = "auto (nothing found)"
	}
	m.picker.vmid = r.g.VMID
	m.picker.keys = []string{"auto"}
	m.picker.labels = []string{autoLabel}
	m.picker.cursor = 0
	cur := r.method.Key()
	for _, o := range r.det.Options(override) {
		m.picker.keys = append(m.picker.keys, o.Key())
		m.picker.labels = append(m.picker.labels, describe(o))
		if r.choice != "" && o.Key() == cur {
			m.picker.cursor = len(m.picker.keys) - 1
		}
	}
	m.mode = modePicker
}

func describe(o upd.Method) string {
	switch o.Kind {
	case upd.KindHelper:
		if o.OS != "" {
			return fmt.Sprintf("%-24s OS packages (%s), then the app (%s)", o.Label(), o.OS, o.Path)
		}
		if o.AppOnly {
			return fmt.Sprintf("%-24s app only, OS packages are not upgraded (%s)", o.Key(), o.Path)
		}
		return fmt.Sprintf("%-24s community-scripts update (%s)", o.Label(), o.Path)
	case upd.KindPkg:
		return fmt.Sprintf("%-24s package manager", o.Label())
	case upd.KindUpdate:
		if o.OS != "" {
			return fmt.Sprintf("%-24s OS packages (%s), then your update script (%s)", o.Label(), o.OS, o.Path)
		}
		if o.AppOnly {
			return fmt.Sprintf("%-24s your update script only, OS packages are not upgraded (%s)", o.Key(), o.Path)
		}
		return fmt.Sprintf("%-24s update script (%s)", o.Label(), o.Path)
	case upd.KindCustom:
		return fmt.Sprintf("%-24s %s", o.Label(), o.Command)
	}
	return o.Label()
}

func (m *Model) handlePickerKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "up", "k":
		m.picker.cursor = max(m.picker.cursor-1, 0)
	case "down", "j":
		m.picker.cursor = min(m.picker.cursor+1, len(m.picker.keys)-1)
	case "esc", "q":
		m.mode = modeList
	case "enter":
		m.mode = modeList
		r := m.byID[m.picker.vmid]
		if r == nil {
			return nil
		}
		key := m.picker.keys[m.picker.cursor]
		if key == "auto" {
			r.choice = ""
		} else {
			r.choice = key
		}
		m.resolve(r)
		r.pending = -1
		if r.methodErr != nil {
			m.setNotice(r.label()+": "+r.methodErr.Error(), true)
		} else {
			m.setNotice(r.label()+": update method set to "+r.method.Label(), false)
		}
	}
	return nil
}

// ------------------------------------------------------------------- logs

func (m *Model) openLogs(vmid int) {
	m.logID = vmid
	m.mode = modeLogs
	m.refreshLog()
	m.logView.GotoBottom()
}

func (m *Model) refreshLog() {
	r := m.byID[m.logID]
	if r == nil {
		return
	}
	follow := m.logView.AtBottom()
	m.logView.SetContent(format.Wrap(renderLog(r.log), m.logView.Width-1))
	if follow {
		m.logView.GotoBottom()
	}
}

func (m *Model) handleLogsKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "q", "enter":
		m.mode = modeList
		return nil
	case "[", "]":
		d := 1
		if msg.String() == "[" {
			d = -1
		}
		m.move(d)
		if r := m.current(); r != nil {
			m.openLogs(r.g.VMID)
		}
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
