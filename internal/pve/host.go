package pve

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// NodeStatus is the host's resource usage and versions.
type NodeStatus struct {
	CPU        float64 // 0..1
	CPUs       int
	CPUModel   string
	Sockets    int
	Load       [3]float64
	MemTotal   int64
	MemUsed    int64
	SwapTotal  int64
	SwapUsed   int64
	RootTotal  int64
	RootUsed   int64
	BootTotal  int64 // 0 when /boot is not a separate filesystem
	BootUsed   int64
	Uptime     int64
	PVEVersion string // e.g. 8.3.2
	Kernel     string // running kernel release
}

// StorageStatus is one storage as the node sees it.
type StorageStatus struct {
	Name    string
	Type    string
	Content string
	Active  bool
	Enabled bool
	Shared  bool
	Total   int64
	Used    int64
	Avail   int64
}

// Service is a Proxmox system service.
type Service struct {
	Name        string
	Description string
	ActiveState string // active, inactive, failed, ...
	UnitState   string // enabled, disabled, masked, ...
}

// Broken is true for services that should run but do not.
func (s Service) Broken() bool {
	return s.UnitState == "enabled" && s.ActiveState != "active"
}

// Package is one upgradable host package.
type Package struct {
	Name, Old, New, Suite string
}

// HostUpdates is the host's pending upgrades according to the local apt
// cache (no network access), plus kernel state.
type HostUpdates struct {
	Packages      []Package
	ListsUpdated  time.Time // when the apt cache was last refreshed
	KernelRunning string
	KernelNewest  string // newest installed kernel
}

// RebootPending is true when a newer kernel is installed than the one running.
func (h HostUpdates) RebootPending() bool {
	return h.KernelNewest != "" && h.KernelRunning != "" && h.KernelNewest != h.KernelRunning
}

// ------------------------------------------------------------- real node

func (n *Node) NodeStatus(ctx context.Context) (NodeStatus, error) {
	out, err := run(ctx, "pvesh", "get", "/nodes/"+n.name+"/status", "--output-format", "json")
	if err != nil {
		return NodeStatus{}, err
	}
	st, err := parseNodeStatus(out)
	if err != nil {
		return st, err
	}
	st.BootTotal, st.BootUsed = bootUsage()
	return st, nil
}

func parseNodeStatus(data []byte) (NodeStatus, error) {
	type usage struct {
		Total float64 `json:"total"`
		Used  float64 `json:"used"`
	}
	var raw struct {
		CPU     float64 `json:"cpu"`
		CPUInfo struct {
			CPUs    float64 `json:"cpus"`
			Model   string  `json:"model"`
			Sockets float64 `json:"sockets"`
		} `json:"cpuinfo"`
		LoadAvg       []string `json:"loadavg"`
		Memory        usage    `json:"memory"`
		Swap          usage    `json:"swap"`
		RootFS        usage    `json:"rootfs"`
		Uptime        float64  `json:"uptime"`
		PVEVersion    string   `json:"pveversion"`
		KVersion      string   `json:"kversion"`
		CurrentKernel struct {
			Release string `json:"release"`
		} `json:"current-kernel"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return NodeStatus{}, fmt.Errorf("parse node status: %w", err)
	}
	st := NodeStatus{
		CPU: raw.CPU, CPUs: int(raw.CPUInfo.CPUs), CPUModel: strings.Join(strings.Fields(raw.CPUInfo.Model), " "),
		Sockets:  int(raw.CPUInfo.Sockets),
		MemTotal: int64(raw.Memory.Total), MemUsed: int64(raw.Memory.Used),
		SwapTotal: int64(raw.Swap.Total), SwapUsed: int64(raw.Swap.Used),
		RootTotal: int64(raw.RootFS.Total), RootUsed: int64(raw.RootFS.Used),
		Uptime: int64(raw.Uptime),
		Kernel: raw.CurrentKernel.Release,
	}
	for i := 0; i < 3 && i < len(raw.LoadAvg); i++ {
		st.Load[i], _ = strconv.ParseFloat(raw.LoadAvg[i], 64)
	}
	// "pve-manager/8.3.2/3e76eec21c4a14a7" -> "8.3.2"
	if parts := strings.Split(raw.PVEVersion, "/"); len(parts) >= 2 {
		st.PVEVersion = parts[1]
	}
	// "Linux 6.8.12-4-pve #1 SMP ..." on PVE 7
	if st.Kernel == "" {
		if f := strings.Fields(raw.KVersion); len(f) >= 2 {
			st.Kernel = f[1]
		}
	}
	return st, nil
}

// bootUsage reports /boot's usage if it is its own filesystem.
func bootUsage() (total, used int64) {
	var root, boot syscall.Stat_t
	if syscall.Stat("/", &root) != nil || syscall.Stat("/boot", &boot) != nil || root.Dev == boot.Dev {
		return 0, 0
	}
	var fs syscall.Statfs_t
	if syscall.Statfs("/boot", &fs) != nil {
		return 0, 0
	}
	bs := int64(fs.Bsize)
	total = int64(fs.Blocks) * bs
	return total, total - int64(fs.Bfree)*bs
}

func (n *Node) Storages(ctx context.Context) ([]StorageStatus, error) {
	out, err := run(ctx, "pvesh", "get", "/nodes/"+n.name+"/storage", "--output-format", "json")
	if err != nil {
		return nil, err
	}
	return parseStorages(out)
}

func parseStorages(data []byte) ([]StorageStatus, error) {
	var raw []struct {
		Storage string  `json:"storage"`
		Type    string  `json:"type"`
		Content string  `json:"content"`
		Active  float64 `json:"active"`
		Enabled float64 `json:"enabled"`
		Shared  float64 `json:"shared"`
		Total   float64 `json:"total"`
		Used    float64 `json:"used"`
		Avail   float64 `json:"avail"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse storage: %w", err)
	}
	out := make([]StorageStatus, 0, len(raw))
	for _, r := range raw {
		out = append(out, StorageStatus{
			Name: r.Storage, Type: r.Type, Content: r.Content,
			Active: r.Active != 0, Enabled: r.Enabled != 0, Shared: r.Shared != 0,
			Total: int64(r.Total), Used: int64(r.Used), Avail: int64(r.Avail),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (n *Node) Services(ctx context.Context) ([]Service, error) {
	out, err := run(ctx, "pvesh", "get", "/nodes/"+n.name+"/services", "--output-format", "json")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Name        string `json:"name"`
		Service     string `json:"service"`
		Desc        string `json:"desc"`
		ActiveState string `json:"active-state"`
		UnitState   string `json:"unit-state"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parse services: %w", err)
	}
	svcs := make([]Service, 0, len(raw))
	for _, r := range raw {
		name := r.Service
		if name == "" {
			name = r.Name
		}
		svcs = append(svcs, Service{Name: name, Description: r.Desc, ActiveState: r.ActiveState, UnitState: r.UnitState})
	}
	sort.Slice(svcs, func(i, j int) bool { return svcs[i].Name < svcs[j].Name })
	return svcs, nil
}

// hostUpdatesScript reads the local apt cache only; it never hits the network.
const hostUpdatesScript = `echo "kernel_running=$(uname -r)"
echo "kernel_newest=$(ls -1 /boot/vmlinuz-* 2>/dev/null | sed 's|^/boot/vmlinuz-||' | sort -V | tail -n 1)"
echo "lists_mtime=$(stat -c %Y /var/cache/apt/pkgcache.bin 2>/dev/null || echo 0)"
echo "---"
apt list --upgradable 2>/dev/null | grep -v '^Listing' || true
`

func (n *Node) HostUpdates(ctx context.Context) (HostUpdates, error) {
	out, err := run(ctx, "sh", "-c", hostUpdatesScript)
	if err != nil {
		return HostUpdates{}, err
	}
	return parseHostUpdates(string(out)), nil
}

// parseHostUpdates reads hostUpdatesScript's output. Package lines look like
// "pve-manager/stable 8.3.2 amd64 [upgradable from: 8.3.1]".
func parseHostUpdates(out string) HostUpdates {
	var h HostUpdates
	head, body, _ := strings.Cut(out, "---\n")
	for _, l := range strings.Split(head, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
		switch k {
		case "kernel_running":
			h.KernelRunning = v
		case "kernel_newest":
			h.KernelNewest = v
		case "lists_mtime":
			if s, err := strconv.ParseInt(v, 10, 64); err == nil && s > 0 {
				h.ListsUpdated = time.Unix(s, 0)
			}
		}
	}
	for _, l := range strings.Split(body, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 || !strings.Contains(f[0], "/") {
			continue
		}
		name, suite, _ := strings.Cut(f[0], "/")
		p := Package{Name: name, Suite: suite, New: f[1]}
		if i := strings.Index(l, "upgradable from: "); i >= 0 {
			p.Old = strings.TrimSuffix(strings.TrimSpace(l[i+len("upgradable from: "):]), "]")
		}
		h.Packages = append(h.Packages, p)
	}
	return h
}

const hostUpgradeEnv = "export DEBIAN_FRONTEND=noninteractive APT_LISTCHANGES_FRONTEND=none; "

func (n *Node) RefreshHostPackages(ctx context.Context, onLine func(string)) error {
	_, err := stream(ctx, onLine, "apt-get", "update")
	return err
}

// UpgradeHost runs apt-get dist-upgrade, the upgrade Proxmox requires
// (plain "upgrade" can leave a broken install), keeping existing config files.
func (n *Node) UpgradeHost(ctx context.Context, onLine func(string)) error {
	_, err := stream(ctx, onLine, "sh", "-c", hostUpgradeEnv+
		"apt-get -y -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold dist-upgrade")
	return err
}

func (n *Node) UpgradeHostInteractive() *exec.Cmd {
	return exec.Command("apt-get", "dist-upgrade")
}
