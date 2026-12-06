package pve

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Fake is an in-memory backend for developing the UI away from a Proxmox node.
type Fake struct {
	mu     sync.Mutex
	guests []Guest
	start  time.Time

	// Exec state for the updater, see fake_exec.go.
	pkgPending map[int]int
	rebootReq  map[int]bool

	// Snapshot and backup state, see fake_snapshot.go.
	snaps    map[int][]Snapshot
	parents  map[int]string // snapshot the live state descends from
	storages []Storage
	backups  []Backup

	// Host package state, see fake_host.go.
	hostPkgs         []Package
	hostKnown        int // how many of hostPkgs the "apt cache" knows about
	hostListsUpdated time.Time
	hostKernelNewest string
}

const gib = 1 << 30

func NewFake() *Fake {
	g := func(id int, name string, k Kind, running bool, mem, disk int64, tags ...string) Guest {
		st := "stopped"
		if running {
			st = "running"
		}
		return Guest{
			VMID: id, Name: name, Kind: k, Status: st, Node: "pve-fake",
			MaxCPU: 2, MaxMem: mem, MaxDisk: disk, Tags: tags,
		}
	}
	f := &Fake{start: time.Now(), guests: []Guest{
		g(100, "pihole", KindLXC, true, 512<<20, 4*gib, "dns", "infra"),
		g(101, "nginx-proxy", KindLXC, true, 1*gib, 8*gib, "web"),
		g(102, "homeassistant", KindQemu, true, 4*gib, 32*gib, "home"),
		g(103, "jellyfin", KindLXC, true, 4*gib, 16*gib, "media"),
		g(104, "postgres", KindLXC, true, 2*gib, 20*gib, "db"),
		g(105, "win11", KindQemu, false, 8*gib, 64*gib),
		g(106, "gitea", KindLXC, true, 1*gib, 10*gib, "dev"),
		g(107, "test-debian", KindLXC, false, 512<<20, 4*gib, "test"),
		g(110, "docker-host", KindQemu, true, 6*gib, 50*gib, "docker"),
		g(9000, "debian-12-template", KindQemu, false, 2*gib, 10*gib),
	}}
	f.guests[len(f.guests)-1].Template = true
	f.guests[3].Lock = "backup"
	for i := range f.guests {
		if f.guests[i].Running() {
			f.guests[i].Uptime = int64(3600 * (i + 1) * 7)
		}
	}
	return f
}

func (f *Fake) NodeName() string { return "pve-fake" }

func (f *Fake) ListGuests(ctx context.Context) ([]Guest, error) {
	time.Sleep(150 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Guest, len(f.guests))
	for i, g := range f.guests {
		if g.Running() {
			g.CPU = rand.Float64() * 0.4
			g.Mem = int64(float64(g.MaxMem) * (0.2 + rand.Float64()*0.6))
			g.Uptime += int64(time.Since(f.start).Seconds())
		} else {
			g.CPU, g.Mem, g.Uptime = 0, 0, 0
		}
		if g.Kind == KindLXC {
			g.Disk = g.MaxDisk / 3
		}
		out[i] = g
	}
	return out, nil
}

func (f *Fake) Do(ctx context.Context, g Guest, a Action) error {
	select {
	case <-time.After(time.Duration(800+rand.IntN(1500)) * time.Millisecond):
	case <-ctx.Done():
		return ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.guests {
		if f.guests[i].VMID != g.VMID {
			continue
		}
		if f.guests[i].Name == "win11" && a == ActionStart {
			return fmt.Errorf("qm start %d: fake failure: not enough memory", g.VMID)
		}
		switch a {
		case ActionStart, ActionReboot:
			f.guests[i].Status = "running"
			delete(f.rebootReq, g.VMID)
		case ActionShutdown, ActionStop:
			f.guests[i].Status = "stopped"
		}
		return nil
	}
	return fmt.Errorf("guest %d not found", g.VMID)
}

func (f *Fake) Config(ctx context.Context, g Guest) (string, error) {
	var b strings.Builder
	if g.Kind == KindLXC {
		fmt.Fprintf(&b, "arch: amd64\ncores: %d\nfeatures: nesting=1\nhostname: %s\n", int(g.MaxCPU), g.Name)
		fmt.Fprintf(&b, "memory: %d\nnet0: name=eth0,bridge=vmbr0,ip=dhcp,type=veth\n", g.MaxMem>>20)
		fmt.Fprintf(&b, "ostype: debian\nrootfs: local-lvm:vm-%d-disk-0,size=%dG\nswap: 512\nunprivileged: 1\n", g.VMID, g.MaxDisk/gib)
	} else {
		fmt.Fprintf(&b, "boot: order=scsi0\ncores: %d\ncpu: host\nmemory: %d\nname: %s\n", int(g.MaxCPU), g.MaxMem>>20, g.Name)
		fmt.Fprintf(&b, "net0: virtio=BC:24:11:00:00:%02X,bridge=vmbr0\nostype: l26\n", g.VMID%256)
		fmt.Fprintf(&b, "scsi0: local-lvm:vm-%d-disk-0,size=%dG\nscsihw: virtio-scsi-single\nserial0: socket\n", g.VMID, g.MaxDisk/gib)
	}
	if len(g.Tags) > 0 {
		fmt.Fprintf(&b, "tags: %s\n", strings.Join(g.Tags, ";"))
	}
	return b.String(), nil
}

func (f *Fake) Console(g Guest) *exec.Cmd {
	script := fmt.Sprintf("echo 'Fake console for %s %d (%s).'; printf 'Press enter to return... '; read _", g.KindLabel(), g.VMID, g.Name)
	return exec.Command("sh", "-c", script)
}
