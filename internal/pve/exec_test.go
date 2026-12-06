package pve

import (
	"bufio"
	"strings"
	"testing"
)

func TestScanLines(t *testing.T) {
	sc := bufio.NewScanner(strings.NewReader("a\r\nb\rprogress 50%\rprogress 100%\nlast"))
	sc.Split(scanLines)
	var got []string
	for sc.Scan() {
		got = append(got, sc.Text())
	}
	want := "a|b|progress 50%|progress 100%|last"
	if strings.Join(got, "|") != want {
		t.Errorf("got %q, want %q", strings.Join(got, "|"), want)
	}
}
