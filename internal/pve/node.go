package pve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Node is the real backend: it shells out to pvesh, pct and qm.
type Node struct {
	name string
}

// NewNode checks that the Proxmox tools are present and finds the local node name.
func NewNode() (*Node, error) {
	for _, tool := range []string{"pvesh", "pct", "qm"} {
		if _, err := exec.LookPath(tool); err != nil {
			return nil, fmt.Errorf("%s not found: run this on a Proxmox VE node (or use --fake)", tool)
		}
	}
	name, err := localNodeName()
	if err != nil {
		return nil, err
	}
	return &Node{name: name}, nil
}

// localNodeName reads /etc/pve/local (a symlink to nodes/<name>), falling
// back to the short hostname.
func localNodeName() (string, error) {
	if target, err := os.Readlink("/etc/pve/local"); err == nil {
		return filepath.Base(target), nil
	}
	h, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("cannot determine node name: %w", err)
	}
	return strings.SplitN(h, ".", 2)[0], nil
}

func (n *Node) NodeName() string { return n.name }

// resource is one entry of `pvesh get /cluster/resources --type vm`.
// Numbers are decoded as float64 because pvesh is not consistent about them.
type resource struct {
	VMID     float64 `json:"vmid"`
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Status   string  `json:"status"`
	Lock     string  `json:"lock"`
	Node     string  `json:"node"`
	CPU      float64 `json:"cpu"`
	MaxCPU   float64 `json:"maxcpu"`
	Mem      float64 `json:"mem"`
	MaxMem   float64 `json:"maxmem"`
	Disk     float64 `json:"disk"`
	MaxDisk  float64 `json:"maxdisk"`
	Uptime   float64 `json:"uptime"`
	Tags     string  `json:"tags"`
	Template float64 `json:"template"`
}

func (n *Node) ListGuests(ctx context.Context) ([]Guest, error) {
	out, err := run(ctx, "pvesh", "get", "/cluster/resources", "--type", "vm", "--output-format", "json")
	if err != nil {
		return nil, err
	}
	return parseResources(out, n.name)
}

func parseResources(data []byte, node string) ([]Guest, error) {
	var res []resource
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("parse pvesh output: %w", err)
	}
	guests := make([]Guest, 0, len(res))
	for _, r := range res {
		if node != "" && r.Node != node {
			continue
		}
		var kind Kind
		switch r.Type {
		case "lxc":
			kind = KindLXC
		case "qemu":
			kind = KindQemu
		default:
			continue
		}
		guests = append(guests, Guest{
			VMID:     int(r.VMID),
			Name:     r.Name,
			Kind:     kind,
			Status:   r.Status,
			Lock:     r.Lock,
			Node:     r.Node,
			CPU:      r.CPU,
			MaxCPU:   r.MaxCPU,
			Mem:      int64(r.Mem),
			MaxMem:   int64(r.MaxMem),
			Disk:     int64(r.Disk),
			MaxDisk:  int64(r.MaxDisk),
			Uptime:   int64(r.Uptime),
			Tags:     splitTags(r.Tags),
			Template: r.Template != 0,
		})
	}
	sort.Slice(guests, func(i, j int) bool { return guests[i].VMID < guests[j].VMID })
	return guests, nil
}

func splitTags(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == ',' || r == ' ' })
	return parts
}

func (n *Node) Do(ctx context.Context, g Guest, a Action) error {
	_, err := run(ctx, g.Tool(), string(a), g.ID())
	return err
}

func (n *Node) Config(ctx context.Context, g Guest) (string, error) {
	out, err := run(ctx, g.Tool(), "config", g.ID())
	return string(out), err
}

func (n *Node) Console(g Guest) *exec.Cmd {
	if g.Kind == KindLXC {
		return exec.Command("pct", "enter", g.ID())
	}
	// Needs a serial port on the VM; detach with Ctrl+O.
	return exec.Command("qm", "terminal", g.ID())
}

// run executes a command and returns stdout. On failure the error carries
// the command's stderr so the UI can show something useful.
func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("%s %s: timed out", name, strings.Join(args, " "))
	}
	msg := lastLine(stderr.String())
	if msg == "" {
		msg = err.Error()
	}
	return nil, fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), msg)
}

// lastLine is the last line of a command's output that says what went
// wrong. Proxmox tools end a rejected call with their usage text
// ("qmrestore <archive> <vmid> [OPTIONS]"), so trailing usage lines are
// skipped in favour of the error above them.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l == "" || isUsageLine(lines[i]) {
			continue
		}
		return l
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

func isUsageLine(l string) bool {
	t := strings.TrimSpace(l)
	return strings.HasPrefix(t, "USAGE:") || strings.Contains(t, "[OPTIONS]") ||
		// option descriptions under the usage line are indented, e.g.
		// "       --storage <storage ID>"
		(t != l && strings.HasPrefix(t, "-"))
}
