// Package format renders sizes and times compactly for tables.
package format

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Bytes renders a size like 512M, 1.5G, 32G, 1.2T.
func Bytes(b int64) string {
	const (
		mib = 1 << 20
		gib = 1 << 30
		tib = 1 << 40
	)
	switch {
	case b >= tib:
		return fmt.Sprintf("%.1fT", float64(b)/tib)
	case b >= 10*gib:
		return fmt.Sprintf("%.0fG", float64(b)/gib)
	case b >= gib:
		return fmt.Sprintf("%.1fG", float64(b)/gib)
	}
	return fmt.Sprintf("%dM", b/mib)
}

// Ago renders how long ago t was: just now, 5m ago, 3h ago, 7d ago, 4mo ago.
func Ago(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	return fmt.Sprintf("%dmo ago", int(d.Hours()/24/30))
}

// Duration renders an elapsed time like 42s or 3m05s.
func Duration(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

// Wrap breaks lines wider than w (ANSI styling kept), indenting the
// continuation lines by two spaces, so long log lines stay readable instead
// of being cut off at the screen edge.
func Wrap(s string, w int) string {
	if w < 10 {
		return s
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if ansi.StringWidth(l) <= w {
			out = append(out, l)
			continue
		}
		parts := strings.Split(ansi.Wrap(l, w, ""), "\n")
		out = append(out, parts[0])
		if len(parts) > 1 {
			rest := strings.Join(parts[1:], " ")
			for _, p := range strings.Split(ansi.Wrap(rest, w-3, ""), "\n") {
				out = append(out, "   "+p)
			}
		}
	}
	return strings.Join(out, "\n")
}
