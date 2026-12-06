// Package theme holds the colors and styles shared by every screen.
package theme

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var (
	Accent  = lipgloss.AdaptiveColor{Light: "#5A4FCF", Dark: "#9D8CFF"}
	Muted   = lipgloss.AdaptiveColor{Light: "#6E7781", Dark: "#8B949E"}
	Green   = lipgloss.AdaptiveColor{Light: "#1A7F37", Dark: "#3FB950"}
	Yellow  = lipgloss.AdaptiveColor{Light: "#9A6700", Dark: "#D29922"}
	Red     = lipgloss.AdaptiveColor{Light: "#CF222E", Dark: "#F85149"}
	Blue    = lipgloss.AdaptiveColor{Light: "#0969DA", Dark: "#58A6FF"}
	CursorB = lipgloss.AdaptiveColor{Light: "#E7E4FB", Dark: "#2A2745"}

	Title       = lipgloss.NewStyle().Bold(true).Foreground(Accent)
	TabActive   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(Accent).Padding(0, 1)
	TabInactive = lipgloss.NewStyle().Foreground(Muted).Padding(0, 1)
	Faint       = lipgloss.NewStyle().Foreground(Muted)
	Header      = lipgloss.NewStyle().Bold(true).Foreground(Muted)
	OK          = lipgloss.NewStyle().Foreground(Green)
	Warn        = lipgloss.NewStyle().Foreground(Yellow)
	Err         = lipgloss.NewStyle().Foreground(Red)
	Info        = lipgloss.NewStyle().Foreground(Blue)
	Key         = lipgloss.NewStyle().Bold(true)
)

// Help renders key/description pairs: Help("s", "start", "q", "quit").
func Help(pairs ...string) string {
	parts := make([]string, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, Key.Render(pairs[i])+" "+Faint.Render(pairs[i+1]))
	}
	return strings.Join(parts, Faint.Render(" · "))
}
