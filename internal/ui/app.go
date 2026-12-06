// Package ui is the root Bubble Tea model: a tab bar of screens.
package ui

import (
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"proxmox-helper/internal/ui/theme"
)

// Screen is one tab of the app. Screens mutate themselves in Update.
type Screen interface {
	Title() string
	Init() tea.Cmd
	Update(msg tea.Msg) tea.Cmd
	View() string
	SetSize(width, height int)
	// Capturing is true while the screen needs every key (text input,
	// confirm prompt, sub-view), so global keys like q and 1-9 are not taken.
	Capturing() bool
	// Help is the key hint line for the current state.
	Help() string
}

// Busy screens have work in flight; quitting asks for confirmation first.
type Busy interface{ Busy() bool }

// Stopper screens cancel their background work when the app quits.
type Stopper interface{ Stop() }

// Activator screens are told when they become the visible tab, e.g. to
// reload data another tab may have changed.
type Activator interface{ Activate() tea.Cmd }

// chrome is the number of lines the app uses around the screen body:
// tab bar, rule, footer.
const chrome = 3

type App struct {
	screens     []Screen
	active      int
	width       int
	height      int
	node        string
	fake        bool
	confirmQuit bool
}

func New(node string, fake bool, screens ...Screen) *App {
	return &App{screens: screens, node: node, fake: fake}
}

func (a *App) Init() tea.Cmd {
	cmds := make([]tea.Cmd, 0, len(a.screens))
	for _, s := range a.screens {
		cmds = append(cmds, s.Init())
	}
	return tea.Batch(cmds...)
}

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		for _, s := range a.screens {
			s.SetSize(msg.Width, max(msg.Height-chrome, 1))
		}
		return a, nil

	case tea.KeyMsg:
		key := msg.String()
		if key == "ctrl+c" {
			return a, a.quit()
		}
		if a.confirmQuit {
			a.confirmQuit = false
			if key == "y" || key == "Y" {
				return a, a.quit()
			}
			return a, nil
		}
		cur := a.screens[a.active]
		if !cur.Capturing() {
			switch key {
			case "q":
				if a.anyBusy() {
					a.confirmQuit = true
					return a, nil
				}
				return a, a.quit()
			case "tab":
				return a, a.switchTo((a.active + 1) % len(a.screens))
			case "shift+tab":
				return a, a.switchTo((a.active + len(a.screens) - 1) % len(a.screens))
			}
			if n, err := strconv.Atoi(key); err == nil && n >= 1 && n <= len(a.screens) {
				return a, a.switchTo(n - 1)
			}
		}
		return a, cur.Update(msg)
	}

	// Everything else (ticks, command results) goes to every screen; each
	// ignores the message types it does not own.
	cmds := make([]tea.Cmd, 0, len(a.screens))
	for _, s := range a.screens {
		cmds = append(cmds, s.Update(msg))
	}
	return a, tea.Batch(cmds...)
}

func (a *App) switchTo(i int) tea.Cmd {
	if i == a.active {
		return nil
	}
	a.active = i
	if act, ok := a.screens[i].(Activator); ok {
		return act.Activate()
	}
	return nil
}

func (a *App) quit() tea.Cmd {
	for _, s := range a.screens {
		if st, ok := s.(Stopper); ok {
			st.Stop()
		}
	}
	return tea.Quit
}

func (a *App) anyBusy() bool {
	for _, s := range a.screens {
		if b, ok := s.(Busy); ok && b.Busy() {
			return true
		}
	}
	return false
}

func (a *App) View() string {
	if a.width == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(a.tabBar())
	b.WriteByte('\n')
	b.WriteString(theme.Faint.Render(strings.Repeat("─", a.width)))
	b.WriteByte('\n')
	b.WriteString(fitHeight(a.screens[a.active].View(), a.width, a.height-chrome))
	b.WriteByte('\n')
	b.WriteString(a.footer())
	return b.String()
}

func (a *App) tabBar() string {
	left := theme.Title.Render(" proxmox-helper ")
	tabs := make([]string, len(a.screens))
	for i, s := range a.screens {
		label := strconv.Itoa(i+1) + " " + s.Title()
		if i == a.active {
			tabs[i] = theme.TabActive.Render(label)
		} else {
			tabs[i] = theme.TabInactive.Render(label)
		}
	}
	node := "node " + a.node
	if a.fake {
		node += theme.Warn.Render(" (fake)")
	}
	right := theme.Faint.Render(node + " ")
	mid := left + " " + strings.Join(tabs, " ")
	gap := a.width - lipgloss.Width(mid) - lipgloss.Width(right)
	if gap < 1 {
		return ansi.Truncate(mid, a.width, "")
	}
	return mid + strings.Repeat(" ", gap) + right
}

func (a *App) footer() string {
	if a.confirmQuit {
		return theme.Warn.Render(" Actions are still running. Quit anyway? ") + theme.Help("y", "quit", "any key", "stay")
	}
	cur := a.screens[a.active]
	if cur.Capturing() {
		return ansi.Truncate(" "+cur.Help(), a.width, "…")
	}
	// Global keys always stay visible on the right; the screen's hints are
	// cut to whatever space is left.
	global := theme.Help("tab/1-"+strconv.Itoa(len(a.screens)), "switch", "q", "quit") + " "
	room := a.width - lipgloss.Width(global) - 3
	local := ""
	if room > 0 {
		local = ansi.Truncate(" "+cur.Help(), room, "…")
	}
	gap := max(a.width-lipgloss.Width(local)-lipgloss.Width(global), 1)
	return local + strings.Repeat(" ", gap) + global
}

// fitHeight pads or cuts s to exactly h lines, each at most w wide, so a
// long line never wraps and pushes the layout down.
func fitHeight(s string, w, h int) string {
	if h < 1 {
		return ""
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for i, l := range lines {
		if lipgloss.Width(l) > w {
			lines[i] = ansi.Truncate(l, w, "…")
		}
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}
