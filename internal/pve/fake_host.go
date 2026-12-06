package pve

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os/exec"
	"time"
)

const fakeKernel = "6.8.12-4-pve"

func (f *Fake) ensureHostState() {
	if f.hostPkgs != nil {
		return
	}
	f.hostKernelNewest = fakeKernel
	f.hostListsUpdated = time.Now().Add(-26 * time.Hour)
	f.hostPkgs = []Package{
		{"pve-manager", "8.3.1", "8.3.2", "stable"},
		{"proxmox-kernel-6.8", "6.8.12-4", "6.8.12-5", "stable"},
		{"proxmox-kernel-6.8.12-5-pve-signed", "", "6.8.12-5", "stable"},
		{"pve-qemu-kvm", "9.0.2-4", "9.0.2-5", "stable"},
		{"libpve-storage-perl", "8.2.9", "8.3.0", "stable"},
		{"proxmox-backup-client", "3.2.13-1", "3.3.0-1", "stable"},
		{"zfsutils-linux", "2.2.6-pve1", "2.2.7-pve1", "stable"},
		{"openssl", "3.0.15-1~deb12u1", "3.0.15-1~deb12u2", "stable-security"},
		{"libc6", "2.36-9+deb12u8", "2.36-9+deb12u9", "stable"},
		{"curl", "7.88.1-10+deb12u7", "7.88.1-10+deb12u8", "stable-security"},
	}
	// Pretend the cache is a day old: only some packages are known yet.
	f.hostKnown = 6
}

func (f *Fake) NodeStatus(ctx context.Context) (NodeStatus, error) {
	if err := sleep(ctx, 80+rand.IntN(120)); err != nil {
		return NodeStatus{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureHostState()
	running := 0
	for _, g := range f.guests {
		if g.Running() {
			running++
		}
	}
	const gb = int64(gib)
	cpu := 0.05 + float64(running)*0.03 + rand.Float64()*0.1
	return NodeStatus{
		CPU: cpu, CPUs: 16, CPUModel: "Intel(R) Xeon(R) E-2236 CPU @ 3.40GHz", Sockets: 1,
		Load:     [3]float64{cpu * 16 * 0.8, cpu * 16 * 0.7, cpu * 16 * 0.65},
		MemTotal: 64 * gb, MemUsed: int64(float64(64*gb) * (0.35 + float64(running)*0.04)),
		SwapTotal: 8 * gb, SwapUsed: 120 << 20,
		RootTotal: 94 * gb, RootUsed: 21 * gb,
		BootTotal: 511 << 20, BootUsed: 467 << 20,
		Uptime:     int64(time.Since(f.start).Seconds()) + 12*86400 + 4*3600,
		PVEVersion: "8.3.1", Kernel: fakeKernel,
	}, nil
}

func (f *Fake) Storages(ctx context.Context) ([]StorageStatus, error) {
	if err := sleep(ctx, 100+rand.IntN(200)); err != nil {
		return nil, err
	}
	const gb = int64(gib)
	return []StorageStatus{
		{Name: "local", Type: "dir", Content: "backup,iso,vztmpl", Active: true, Enabled: true, Total: 94 * gb, Used: 21 * gb, Avail: 73 * gb},
		{Name: "local-lvm", Type: "lvmthin", Content: "images,rootdir", Active: true, Enabled: true, Total: 832 * gb, Used: 770 * gb, Avail: 62 * gb},
		{Name: "nfs-media", Type: "nfs", Content: "iso,backup", Active: false, Enabled: true, Shared: true},
		{Name: "pbs", Type: "pbs", Content: "backup", Active: true, Enabled: true, Shared: true, Total: 4000 * gb, Used: 1600 * gb, Avail: 2400 * gb},
		{Name: "tank", Type: "zfspool", Content: "images,rootdir", Active: true, Enabled: true, Total: 3600 * gb, Used: 1450 * gb, Avail: 2150 * gb},
	}, nil
}

func (f *Fake) Services(ctx context.Context) ([]Service, error) {
	if err := sleep(ctx, 100); err != nil {
		return nil, err
	}
	svc := func(name, desc, active, unit string) Service {
		return Service{Name: name, Description: desc, ActiveState: active, UnitState: unit}
	}
	return []Service{
		svc("chronyd", "NTP client/server", "active", "enabled"),
		svc("corosync", "Corosync Cluster Engine", "inactive", "disabled"),
		svc("cron", "Regular background program processing daemon", "active", "enabled"),
		svc("pve-cluster", "The Proxmox VE cluster filesystem", "active", "enabled"),
		svc("pve-firewall", "Proxmox VE firewall", "active", "enabled"),
		svc("pve-ha-crm", "PVE Cluster HA Resource Manager Daemon", "active", "enabled"),
		svc("pve-ha-lrm", "PVE Local HA Resource Manager Daemon", "failed", "enabled"),
		svc("pvedaemon", "PVE API Daemon", "active", "enabled"),
		svc("pvefw-logger", "Proxmox VE firewall logger", "active", "enabled"),
		svc("pveproxy", "PVE API Proxy Server", "active", "enabled"),
		svc("pvestatd", "PVE Status Daemon", "active", "enabled"),
		svc("spiceproxy", "PVE SPICE Proxy Server", "active", "enabled"),
		svc("sshd", "OpenBSD Secure Shell server", "active", "enabled"),
		svc("syslog", "System Logging Service", "active", "enabled"),
		svc("systemd-timesyncd", "Network Time Synchronization", "inactive", "masked"),
	}, nil
}

func (f *Fake) HostUpdates(ctx context.Context) (HostUpdates, error) {
	if err := sleep(ctx, 200); err != nil {
		return HostUpdates{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureHostState()
	return HostUpdates{
		Packages:      append([]Package(nil), f.hostPkgs[:f.hostKnown]...),
		ListsUpdated:  f.hostListsUpdated,
		KernelRunning: fakeKernel,
		KernelNewest:  f.hostKernelNewest,
	}, nil
}

func (f *Fake) RefreshHostPackages(ctx context.Context, onLine func(string)) error {
	lines := []string{
		"Hit:1 http://ftp.debian.org/debian bookworm InRelease",
		"Get:2 http://ftp.debian.org/debian bookworm-updates InRelease [55.4 kB]",
		"Get:3 http://security.debian.org bookworm-security InRelease [48.0 kB]",
		"Hit:4 http://download.proxmox.com/debian/pve bookworm InRelease",
		"Get:5 http://security.debian.org bookworm-security/main amd64 Packages [241 kB]",
		"Fetched 345 kB in 2s (172 kB/s)",
		"Reading package lists...",
	}
	for _, l := range lines {
		if err := sleep(ctx, 150+rand.IntN(250)); err != nil {
			return err
		}
		onLine(l)
	}
	f.mu.Lock()
	f.ensureHostState()
	f.hostKnown = len(f.hostPkgs)
	f.hostListsUpdated = time.Now()
	f.mu.Unlock()
	return nil
}

func (f *Fake) UpgradeHost(ctx context.Context, onLine func(string)) error {
	f.mu.Lock()
	f.ensureHostState()
	pkgs := append([]Package(nil), f.hostPkgs[:f.hostKnown]...)
	f.mu.Unlock()
	onLine("Reading package lists...")
	onLine("Building dependency tree...")
	onLine(fmt.Sprintf("%d upgraded, 1 newly installed, 0 to remove and 0 not upgraded.", len(pkgs)))
	for _, p := range pkgs {
		if err := sleep(ctx, 200+rand.IntN(400)); err != nil {
			return err
		}
		onLine(fmt.Sprintf("Unpacking %s (%s) over (%s) ...", p.Name, p.New, p.Old))
	}
	for _, p := range pkgs {
		if err := sleep(ctx, 100+rand.IntN(200)); err != nil {
			return err
		}
		onLine(fmt.Sprintf("Setting up %s (%s) ...", p.Name, p.New))
		if p.Name == "proxmox-kernel-6.8.12-5-pve-signed" {
			onLine("Generating grub configuration file ...")
			f.mu.Lock()
			f.hostKernelNewest = "6.8.12-5-pve"
			f.mu.Unlock()
		}
	}
	f.mu.Lock()
	f.hostPkgs = f.hostPkgs[f.hostKnown:]
	f.hostKnown = 0
	f.mu.Unlock()
	onLine("Processing triggers for man-db (2.11.2-2) ...")
	return nil
}

func (f *Fake) UpgradeHostInteractive() *exec.Cmd {
	return exec.Command("sh", "-c", "echo 'Fake apt-get dist-upgrade.'; printf 'Do you want to continue? [Y/n] '; read _")
}
