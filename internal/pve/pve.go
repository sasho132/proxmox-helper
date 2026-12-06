// Package pve talks to the local Proxmox VE node by running its CLI tools
// (pvesh, pct, qm). It is meant to run on the node itself, as root.
package pve

import (
	"context"
	"os/exec"
	"strconv"
)

// Kind is the guest type as Proxmox names it.
type Kind string

const (
	KindLXC  Kind = "lxc"
	KindQemu Kind = "qemu"
)

// Guest is one container or virtual machine on the node.
type Guest struct {
	VMID     int
	Name     string
	Kind     Kind
	Status   string // running, stopped, paused, ...
	Lock     string // backup, snapshot, migrate, ... (empty when unlocked)
	Node     string
	CPU      float64 // fraction of MaxCPU in use, 0..1
	MaxCPU   float64
	Mem      int64
	MaxMem   int64
	Disk     int64
	MaxDisk  int64
	Uptime   int64 // seconds
	Tags     []string
	Template bool
}

func (g Guest) Running() bool { return g.Status == "running" }

// KindLabel is the short label shown in tables: CT or VM.
func (g Guest) KindLabel() string {
	if g.Kind == KindLXC {
		return "CT"
	}
	return "VM"
}

// Tool is the CLI that manages this guest: pct or qm.
func (g Guest) Tool() string {
	if g.Kind == KindLXC {
		return "pct"
	}
	return "qm"
}

func (g Guest) ID() string { return strconv.Itoa(g.VMID) }

// Action is a power action on a guest.
type Action string

const (
	ActionStart    Action = "start"
	ActionShutdown Action = "shutdown"
	ActionStop     Action = "stop"
	ActionReboot   Action = "reboot"
)

// Progressive is the "-ing" form shown while the action runs.
func (a Action) Progressive() string {
	switch a {
	case ActionStart:
		return "starting"
	case ActionShutdown:
		return "shutting down"
	case ActionStop:
		return "stopping"
	case ActionReboot:
		return "rebooting"
	}
	return string(a)
}

// Past is the past-tense form used in notices.
func (a Action) Past() string {
	switch a {
	case ActionStart:
		return "started"
	case ActionShutdown:
		return "shut down"
	case ActionStop:
		return "stopped"
	case ActionReboot:
		return "rebooted"
	}
	return string(a)
}

// Backend is everything the UI needs from the node.
type Backend interface {
	// NodeName is the Proxmox node this backend manages.
	NodeName() string
	// ListGuests returns the containers and VMs on this node.
	ListGuests(ctx context.Context) ([]Guest, error)
	// Do runs a power action and waits for it to finish.
	Do(ctx context.Context, g Guest, a Action) error
	// Config returns the guest's configuration as text (pct/qm config).
	Config(ctx context.Context, g Guest) (string, error)
	// Console returns the command that attaches to the guest's console.
	Console(g Guest) *exec.Cmd

	// Exec runs script with /bin/sh inside running container vmid (pct exec).
	// Each output line (stdout and stderr, ANSI stripped) goes to onLine if
	// it is not nil. It returns the whole output; a non-zero exit is an error.
	Exec(ctx context.Context, vmid int, script string, onLine func(string)) (string, error)
	// ExecInteractive is the command that runs script in the container
	// attached to the terminal, for scripts that ask questions.
	ExecInteractive(vmid int, script string) *exec.Cmd

	// Snapshots lists the guest's snapshots, the live state ("current") last.
	Snapshots(ctx context.Context, g Guest) ([]Snapshot, error)
	CreateSnapshot(ctx context.Context, g Guest, name, desc string, vmstate bool) error
	// RollbackSnapshot reverts the guest; with start it is started afterwards.
	RollbackSnapshot(ctx context.Context, g Guest, name string, start bool) error
	DeleteSnapshot(ctx context.Context, g Guest, name string) error

	// BackupStorages lists enabled storages that accept backups.
	BackupStorages(ctx context.Context) ([]Storage, error)
	// Backups lists the backup archives on one storage, for every guest.
	Backups(ctx context.Context, storage string) ([]Backup, error)
	DeleteBackup(ctx context.Context, b Backup) error
	// RunBackup runs vzdump for one guest, streaming its output.
	RunBackup(ctx context.Context, g Guest, storage Storage, mode string, onLine func(string)) error
	// RestoreBackup restores an archive (pct restore / qmrestore), streaming output.
	RestoreBackup(ctx context.Context, b Backup, opt RestoreOptions, onLine func(string)) error
	// BackupConfig returns the guest config stored in a backup archive.
	BackupConfig(ctx context.Context, b Backup) (string, error)
	// NextVMID returns the next free VMID (want 0) or checks that want is free.
	NextVMID(ctx context.Context, want int) (int, error)

	// NodeStatus is the host's resource usage and versions.
	NodeStatus(ctx context.Context) (NodeStatus, error)
	// Storages lists every storage configured on the node.
	Storages(ctx context.Context) ([]StorageStatus, error)
	Services(ctx context.Context) ([]Service, error)
	// HostUpdates reads pending host upgrades from the local apt cache.
	HostUpdates(ctx context.Context) (HostUpdates, error)
	// RefreshHostPackages runs apt-get update.
	RefreshHostPackages(ctx context.Context, onLine func(string)) error
	// UpgradeHost runs apt-get dist-upgrade without prompts.
	UpgradeHost(ctx context.Context, onLine func(string)) error
	// UpgradeHostInteractive is apt-get dist-upgrade attached to the terminal.
	UpgradeHostInteractive() *exec.Cmd
}
