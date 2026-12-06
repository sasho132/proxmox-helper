package format

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestWrap(t *testing.T) {
	long := " → failed: exit 255: unable to restore CT 108 - storage 'local' does not exist"
	got := Wrap("short\n"+long, 30)
	lines := strings.Split(got, "\n")
	if lines[0] != "short" || len(lines) < 3 {
		t.Fatalf("got %q", got)
	}
	for _, l := range lines {
		if w := ansi.StringWidth(l); w > 30 {
			t.Errorf("line %q is %d wide", l, w)
		}
	}
	joined := strings.Join(strings.Fields(got), " ")
	if !strings.Contains(joined, "storage 'local' does not exist") {
		t.Errorf("text lost: %q", joined)
	}
	if !strings.HasPrefix(lines[2], "   ") {
		t.Errorf("continuation not indented: %q", lines[2])
	}
}
