// Package config loads the YAML configuration file.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"

	"proxmox-helper/internal/updater"
)

// Duration is a time.Duration written as "5s", "2m" in YAML.
type Duration struct{ time.Duration }

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", n.Value, err)
	}
	d.Duration = v
	return nil
}

func (d Duration) MarshalYAML() (any, error) { return d.String(), nil }

type Config struct {
	// How often the guest list is refreshed.
	RefreshInterval Duration `yaml:"refresh_interval"`
	// How long a start/shutdown/stop/reboot may take before it is abandoned.
	ActionTimeout Duration `yaml:"action_timeout"`
	// Show VM/CT templates in the guest list.
	ShowTemplates bool `yaml:"show_templates"`
	// Ask before shutdown, stop and reboot.
	ConfirmActions bool `yaml:"confirm_actions"`

	Updater Updater `yaml:"updater"`
}

// Updater configures the LXC updater tab.
type Updater struct {
	// How many containers may be checked/updated at the same time (1-16).
	Concurrency   int      `yaml:"concurrency"`
	CheckTimeout  Duration `yaml:"check_timeout"`
	UpdateTimeout Duration `yaml:"update_timeout"`
	RebootTimeout Duration `yaml:"reboot_timeout"`
	// Restart containers automatically after an update that requires it.
	RebootAfterUpdate bool `yaml:"reboot_after_update"`
	// Snapshot each container before updating it; the update is skipped if
	// the snapshot fails. Only the newest SnapshotKeep pre-update snapshots
	// are kept (0 = keep all).
	SnapshotBeforeUpdate bool `yaml:"snapshot_before_update"`
	SnapshotKeep         int  `yaml:"snapshot_keep"`
	// Run helper-script updates without prompts (PHS_SILENT=1). When false
	// they run attached to the terminal, one container at a time.
	SilentHelper bool           `yaml:"silent_helper"`
	Containers   updater.Filter `yaml:"containers"`
	// Per-container method, keyed by VMID or name: auto, helper, update,
	// custom, or a package manager name.
	Methods map[string]string `yaml:"methods"`
	// Per-container custom update command, keyed by VMID or name.
	Overrides map[string]string `yaml:"overrides"`
	// Replace the built-in check/update commands of a package manager.
	Distros map[string]updater.Commands `yaml:"distros"`
}

func Default() Config {
	return Config{
		RefreshInterval: Duration{5 * time.Second},
		ActionTimeout:   Duration{3 * time.Minute},
		ShowTemplates:   false,
		ConfirmActions:  true,
		Updater: Updater{
			Concurrency:   4,
			CheckTimeout:  Duration{5 * time.Minute},
			UpdateTimeout: Duration{30 * time.Minute},
			RebootTimeout: Duration{2 * time.Minute},
			SilentHelper:  true,
			SnapshotKeep:  3,
		},
	}
}

// DefaultPath is $XDG_CONFIG_HOME/proxmox-helper/config.yaml (~/.config/... for root).
func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "proxmox-helper.yaml"
	}
	return filepath.Join(dir, "proxmox-helper", "config.yaml")
}

// Load reads the file at path. A missing file yields the defaults.
func Load(path string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	cfg.normalize()
	return cfg, cfg.Validate()
}

func (c *Config) normalize() {
	def := Default()
	if c.RefreshInterval.Duration < time.Second {
		c.RefreshInterval = def.RefreshInterval
	}
	if c.ActionTimeout.Duration <= 0 {
		c.ActionTimeout = def.ActionTimeout
	}
	u, du := &c.Updater, def.Updater
	u.Concurrency = min(max(u.Concurrency, 1), 16)
	u.SnapshotKeep = max(u.SnapshotKeep, 0)
	for _, d := range []struct{ v, def *Duration }{
		{&u.CheckTimeout, &du.CheckTimeout},
		{&u.UpdateTimeout, &du.UpdateTimeout},
		{&u.RebootTimeout, &du.RebootTimeout},
	} {
		if d.v.Duration <= 0 {
			*d.v = *d.def
		}
	}
}

// Validate reports settings that look like typos.
func (c Config) Validate() error {
	for m := range c.Updater.Distros {
		if _, ok := updater.DefaultCommands[m]; !ok {
			return fmt.Errorf("updater.distros: unsupported package manager %q", m)
		}
	}
	return nil
}

const template = `# proxmox-helper configuration
# Runs on the Proxmox VE node itself and drives pvesh/pct/qm. Run as root.

# How often the guest list is refreshed (minimum 1s).
refresh_interval: 5s

# How long a start/shutdown/stop/reboot may take before it is abandoned.
action_timeout: 3m

# Show VM/CT templates in the guest list.
show_templates: false

# Ask before shutdown, stop and reboot.
confirm_actions: true

# LXC updater tab.
updater:
  # How many containers may be checked/updated at the same time (1-16).
  concurrency: 4
  check_timeout: 5m
  update_timeout: 30m
  reboot_timeout: 2m

  # Restart containers automatically after an update that requires it.
  reboot_after_update: false

  # Take a snapshot (named preupd_<date>_<time>) of each container before
  # updating it. If the snapshot fails, that container is not updated.
  # Only the newest snapshot_keep of these are kept (0 = keep all); other
  # snapshots are never touched.
  snapshot_before_update: false
  snapshot_keep: 3

  # Run community-scripts helper updates without prompts (PHS_SILENT=1).
  # When false they run attached to the terminal, one container at a time.
  silent_helper: true

  # Optional glob filters, matched against the container name or VMID.
  # If "only" is non-empty, only matching containers are listed. "exclude" wins.
  containers:
    only: []
    exclude: []
  #  only: ["web-*", "105"]
  #  exclude: ["db-*"]

  # Per-container update method, keyed by VMID or name. Values: auto, helper,
  # helper-only, update, update-only, custom, or a package manager (apt-get,
  # dnf5, dnf, yum, pacman, apk, zypper). auto prefers: custom override >
  # helper script > update script (an "update" command on PATH, e.g.
  # /usr/local/bin/update) > package manager. Press m in the updater to
  # change it for a session.
  #
  # helper and update upgrade the container's OS packages with its package
  # manager first, then run the script, which usually only updates the app
  # (Jellyfin, Pi-hole, your own service, ...). helper-only and update-only
  # run just the script.
  methods: {}
  #  105: apt-get
  #  jellyfin: helper-only

  # Per-container custom update command, keyed by VMID or name. With method
  # auto (or custom) this command is used.
  overrides: {}
  #  105: "apt-get update && apt-get -y full-upgrade"
  #  my-app: "cd /opt/app && git pull && systemctl restart app"

  # Replace the built-in commands of a package manager. "check" must print
  # the number of pending updates as its last line.
  distros: {}
  #  apt-get:
  #    check: "apt-get update -qq >/dev/null 2>&1; apt-get -s upgrade | grep -c '^Inst' || true"
  #    update: "DEBIAN_FRONTEND=noninteractive apt-get update && apt-get -y full-upgrade"
`

// WriteTemplate writes a commented default config. It refuses to overwrite.
func WriteTemplate(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(template), 0o644)
}
