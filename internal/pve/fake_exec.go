package pve

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// What the fake containers have installed, by VMID: the detect script's output.
var fakeDetect = map[int]string{
	100: "helper\tpihole\t/usr/bin/update\npkg\tapt-get\n",
	101: "update\t\t/usr/local/bin/update\npkg\tapt-get\n", // its own update script
	103: "helper\tjellyfin\t/usr/bin/update\npkg\tapt-get\n",
	104: "pkg\tapt-get\n", // its update fails: dpkg lock
	106: "pkg\tapk\n",
	107: "pkg\tapt-get\n",
}

func (f *Fake) ensureExecState() {
	if f.pkgPending == nil {
		f.pkgPending = map[int]int{}
		f.rebootReq = map[int]bool{}
		for id := range fakeDetect {
			f.pkgPending[id] = rand.IntN(30)
		}
		f.pkgPending[101] = 4
	}
}

func (f *Fake) guest(vmid int) (Guest, bool) {
	for _, g := range f.guests {
		if g.VMID == vmid {
			return g, true
		}
	}
	return Guest{}, false
}

func (f *Fake) Exec(ctx context.Context, vmid int, script string, onLine func(string)) (string, error) {
	f.mu.Lock()
	f.ensureExecState()
	g, ok := f.guest(vmid)
	f.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("CT %d does not exist", vmid)
	}
	if !g.Running() {
		return "", fmt.Errorf("CT %d is not running", vmid)
	}

	marker, _, _ := strings.Cut(script, "\n")
	switch marker {
	case "# ph:detect":
		if err := sleep(ctx, 200+rand.IntN(500)); err != nil {
			return "", err
		}
		return fakeDetect[vmid], nil

	case "# ph:check":
		if err := sleep(ctx, 600+rand.IntN(1500)); err != nil {
			return "", err
		}
		f.mu.Lock()
		n := f.pkgPending[vmid]
		f.mu.Unlock()
		return strconv.Itoa(n) + "\n", nil

	case "# ph:reboot":
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.rebootReq[vmid] {
			return "yes\n", nil
		}
		return "no\n", nil

	case "# ph:update":
		return f.fakeUpdate(ctx, vmid, script, onLine)
	}
	return "", nil
}

func (f *Fake) fakeUpdate(ctx context.Context, vmid int, script string, onLine func(string)) (string, error) {
	var out strings.Builder
	emit := func(s string) {
		out.WriteString(s + "\n")
		if onLine != nil {
			onLine(s)
		}
	}
	f.mu.Lock()
	n := f.pkgPending[vmid]
	f.mu.Unlock()

	helper := strings.Contains(script, "PHS_SILENT")
	osFirst := strings.Contains(script, "==> OS packages")
	if osFirst {
		emit("==> OS packages (apt-get)")
	}
	if helper && !osFirst {
		emit("  ✓ Checking for updates")
		emit("  ✓ Stopping service")
	} else {
		emit("Hit:1 http://deb.debian.org/debian bookworm InRelease")
		emit("Get:2 http://security.debian.org bookworm-security InRelease [48.0 kB]")
		emit("Reading package lists...")
	}
	if err := sleep(ctx, 400); err != nil {
		return out.String(), err
	}
	if vmid == 104 {
		emit("E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 4242 (apt-get)")
		return out.String(), fmt.Errorf("exit 100: E: Could not get lock /var/lib/dpkg/lock-frontend")
	}
	emit(fmt.Sprintf("%d upgraded, 0 newly installed, 0 to remove and 0 not upgraded.", n))
	for i := 1; i <= n; i++ {
		if err := sleep(ctx, 80+rand.IntN(200)); err != nil {
			return out.String(), err
		}
		emit(fmt.Sprintf("Unpacking libfake%d (1.%d.%d) over (1.%d.%d) ...", i, i, vmid%7, i, vmid%7-1))
		emit(fmt.Sprintf("Setting up libfake%d (1.%d.%d) ...", i, i, vmid%7))
	}
	if !helper && osFirst {
		emit("==> update+apt-get: app update")
		emit("Pulling latest config from git... done")
		emit("Reloading nginx... done")
	}
	if helper {
		if osFirst {
			emit("==> app update")
			emit("  ✓ Checking for updates")
			emit("  ✓ Stopping service")
		}
		emit("  ✓ Updated application")
		emit("  ✓ Started service")
	}
	f.mu.Lock()
	f.pkgPending[vmid] = 0
	if n > 10 {
		f.rebootReq[vmid] = true
	}
	f.mu.Unlock()
	return out.String(), nil
}

func (f *Fake) ExecInteractive(vmid int, script string) *exec.Cmd {
	return exec.Command("sh", "-c", fmt.Sprintf(
		"echo 'Fake interactive update in CT %d.'; printf 'Proceed? [y/N] '; read _; echo done", vmid))
}

func sleep(ctx context.Context, ms int) error {
	select {
	case <-time.After(time.Duration(ms) * time.Millisecond):
		return nil
	case <-ctx.Done():
		return fmt.Errorf("aborted")
	}
}
