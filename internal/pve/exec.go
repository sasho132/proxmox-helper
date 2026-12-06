package pve

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// maxOutput caps how much output Exec keeps in memory (the tail is kept).
const maxOutput = 256 << 10

func (n *Node) Exec(ctx context.Context, vmid int, script string, onLine func(string)) (string, error) {
	return stream(ctx, onLine, "pct", "exec", strconv.Itoa(vmid), "--", "/bin/sh", "-c", script)
}

// stream runs a command, passing each output line (stdout and stderr, ANSI
// stripped, \r treated as a line break) to onLine. It returns the output
// (the tail if it is very long); a non-zero exit is an error carrying the
// last line.
func stream(ctx context.Context, onLine func(string), name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	// Stdin stays nil (/dev/null) so anything that prompts gets EOF instead of hanging.
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	// A daemon started by the script may keep the pipe open; don't wait forever.
	cmd.WaitDelay = 5 * time.Second

	var out bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		sc.Split(scanLines)
		for sc.Scan() {
			line := strings.TrimRight(ansi.Strip(sc.Text()), " \t")
			if line == "" {
				continue
			}
			if out.Len() > maxOutput {
				tail := out.Bytes()[out.Len()-maxOutput/2:]
				out.Reset()
				out.Write(tail)
			}
			out.WriteString(line)
			out.WriteByte('\n')
			if onLine != nil {
				onLine(line)
			}
		}
		_, _ = io.Copy(io.Discard, pr)
	}()

	err := cmd.Run()
	pw.Close()
	<-done
	text := out.String()
	if err == nil {
		return text, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return text, fmt.Errorf("timed out")
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return text, fmt.Errorf("aborted")
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if last := lastLine(text); last != "" {
			return text, fmt.Errorf("exit %d: %s", ee.ExitCode(), last)
		}
		return text, fmt.Errorf("exit %d", ee.ExitCode())
	}
	return text, err
}

func (n *Node) ExecInteractive(vmid int, script string) *exec.Cmd {
	return exec.Command("pct", "exec", strconv.Itoa(vmid), "--", "/bin/sh", "-c", script)
}

// scanLines splits on \n, \r\n and lone \r, so progress bars that redraw
// with \r become separate lines instead of one huge one.
func scanLines(data []byte, atEOF bool) (int, []byte, error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		adv := i + 1
		if data[i] == '\r' && i+1 < len(data) && data[i+1] == '\n' {
			adv++
		} else if data[i] == '\r' && i+1 == len(data) && !atEOF {
			return 0, nil, nil // might be \r\n split across reads
		}
		return adv, data[:i], nil
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}
