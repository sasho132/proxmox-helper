// Package updater knows how to find and run the update method of an LXC
// container: a community-scripts helper, a generic "update" command, a
// package manager, or a custom command from the config. It builds the shell
// scripts that run inside the container; running them is the backend's job.
package updater

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"proxmox-helper/internal/pve"
)

// Every script starts with a marker comment. It is harmless to sh and lets
// the fake backend tell the scripts apart.
const (
	markDetect = "# ph:detect\n"
	markCheck  = "# ph:check\n"
	markUpdate = "# ph:update\n"
	markReboot = "# ph:reboot\n"
)

// Kind is how a container gets updated.
type Kind string

const (
	KindHelper Kind = "helper" // community-scripts update script
	KindUpdate Kind = "update" // a plain "update" command found on PATH
	KindPkg    Kind = "pkg"    // a package manager
	KindCustom Kind = "custom" // command from the config's overrides
)

// Method is one concrete way to update a container.
type Method struct {
	Kind    Kind
	Manager string // KindPkg: apt-get, dnf, ...
	Path    string // KindHelper, KindUpdate: path of the update script
	Service string // KindHelper: app name from the script
	Command string // KindCustom
	// OS is the package manager whose upgrade runs before an update script
	// (KindHelper, KindUpdate). Those scripts update an app (Jellyfin,
	// Pi-hole, your own service, ...) but usually not the container's OS
	// packages. Empty for script-only updates.
	OS string
	// AppOnly marks a script update the user chose to run without the OS
	// upgrade although a package manager exists.
	AppOnly bool
}

// Method keys for update scripts run without the OS upgrade.
const (
	KeyHelperOnly = "helper-only"
	KeyUpdateOnly = "update-only"
)

// runsScript is true for the kinds that run an update script found in the
// container, the ones that get an OS upgrade first.
func (m Method) runsScript() bool { return m.Kind == KindHelper || m.Kind == KindUpdate }

// Key is the value used in the config's "methods" map and the picker.
func (m Method) Key() string {
	switch {
	case m.Kind == KindPkg:
		return m.Manager
	case m.runsScript() && m.AppOnly:
		return string(m.Kind) + "-only"
	}
	return string(m.Kind)
}

// Label is what the table shows.
func (m Method) Label() string {
	switch m.Kind {
	case KindHelper:
		l := "helper"
		if m.Service != "" {
			l += ":" + m.Service
		}
		if m.OS != "" {
			l += "+" + m.OS
		}
		return l
	case KindUpdate:
		if m.OS != "" {
			return "update+" + m.OS
		}
		return "update"
	case KindPkg:
		return m.Manager
	}
	return string(m.Kind)
}

// Managers lists the supported package managers in order of preference.
var Managers = []string{"apt-get", "dnf5", "dnf", "yum", "pacman", "apk", "zypper"}

// Commands are the check and update scripts for a package manager. Check
// prints the number of pending updates as its last line.
type Commands struct {
	Check  string `yaml:"check"`
	Update string `yaml:"update"`
}

// DefaultCommands are the built-in package manager commands.
var DefaultCommands = map[string]Commands{
	"apt-get": {
		Check:  `apt-get update -qq >/dev/null 2>&1; apt-get -s upgrade | grep -c '^Inst' || true`,
		Update: `export DEBIAN_FRONTEND=noninteractive; apt-get update && apt-get -y -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold upgrade`,
	},
	"dnf5": {
		Check:  `dnf5 -q check-update 2>/dev/null | awk 'NF>=3 && $1 != "Name" && $1 != "Package" && $1 != "Last" && $1 != "Obsoleting" && $1 !~ /:$/ {c++} END {print c+0}'`,
		Update: `dnf5 -y upgrade`,
	},
	"dnf": {
		Check:  `dnf -q check-update 2>/dev/null | awk 'NF==3 {c++} END {print c+0}'`,
		Update: `dnf -y upgrade`,
	},
	"yum": {
		Check:  `yum -q check-update 2>/dev/null | awk 'NF==3 {c++} END {print c+0}'`,
		Update: `yum -y update`,
	},
	"pacman": {
		Check:  `if command -v checkupdates >/dev/null 2>&1; then checkupdates 2>/dev/null | wc -l; else pacman -Qu 2>/dev/null | wc -l; fi`,
		Update: `pacman -Syu --noconfirm`,
	},
	"apk": {
		Check:  `apk update -q >/dev/null 2>&1; apk list -u 2>/dev/null | wc -l`,
		Update: `apk update && apk upgrade`,
	},
	"zypper": {
		Check:  `zypper -q refresh >/dev/null 2>&1; zypper -q list-updates 2>/dev/null | grep -c '^v ' || true`,
		Update: `zypper --non-interactive update`,
	},
}

// DetectScript prints one tab-separated line per method found:
//
//	helper <service> <path>
//	update <empty>   <path>
//	pkg    <manager>
const DetectScript = markDetect + `upd=$(command -v update 2>/dev/null || true)
if [ -z "$upd" ]; then
  for p in /usr/bin/update /usr/local/bin/update /usr/local/sbin/update /sbin/update /bin/update; do
    if [ -x "$p" ]; then upd=$p; break; fi
  done
fi
if [ -n "$upd" ]; then
  if [ -f "$upd" ] && grep -qE 'UPDATE_SCRIPT_NAME|SCRIPT_SLUG|git[.]community-scripts[.]org|community-scripts/ProxmoxVE|/ct/[A-Za-z0-9._-]+[.]sh' "$upd" 2>/dev/null; then
    svc=$(sed -n 's/^[[:space:]]*export[[:space:]]*UPDATE_SCRIPT_NAME=//p' "$upd" 2>/dev/null | head -n 1)
    [ -z "$svc" ] && svc=$(sed -n 's/^[[:space:]]*export[[:space:]]*SCRIPT_SLUG=//p' "$upd" 2>/dev/null | head -n 1)
    [ -z "$svc" ] && svc=$(grep -oE '/ct/[A-Za-z0-9._-]+[.]sh' "$upd" 2>/dev/null | head -n 1 | sed 's|.*/ct/||; s|[.]sh$||')
    svc=$(printf '%s' "$svc" | tr -d "\"' ")
    printf 'helper\t%s\t%s\n' "$svc" "$upd"
  else
    printf 'update\t\t%s\n' "$upd"
  fi
fi
for m in apt-get dnf5 dnf yum pacman apk zypper; do
  if command -v "$m" >/dev/null 2>&1; then printf 'pkg\t%s\n' "$m"; fi
done
`

// RebootCheckScript prints "yes" when the container asks for a restart.
const RebootCheckScript = markReboot + `if [ -f /var/run/reboot-required ]; then echo yes; else echo no; fi`

// Detection is what DetectScript found in a container.
type Detection struct {
	Helper   *Method
	Update   *Method
	Managers []string // in order of preference
}

// ParseDetection reads DetectScript's output.
func ParseDetection(out string) Detection {
	var d Detection
	found := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		switch {
		case f[0] == "helper" && len(f) >= 3 && f[2] != "":
			d.Helper = &Method{Kind: KindHelper, Service: sanitize(f[1]), Path: f[2]}
		case f[0] == "update" && len(f) >= 3 && f[2] != "":
			d.Update = &Method{Kind: KindUpdate, Path: f[2]}
		case f[0] == "pkg" && len(f) >= 2:
			found[f[1]] = true
		}
	}
	for _, m := range Managers {
		if found[m] {
			d.Managers = append(d.Managers, m)
		}
	}
	return d
}

func sanitize(s string) string {
	s = strings.TrimSpace(s)
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// Options are the methods the user can pick for this container, best first:
// custom (when the container has an override command), the helper script,
// the plain update script, then the package managers.
//
// An update script (helper or plain) comes first with the OS upgrade in front
// of it and, when there is a package manager, also on its own. It ranks above
// the bare package manager because it does everything that does, plus the app.
func (d Detection) Options(override string) []Method {
	var out []Method
	if override != "" {
		out = append(out, Method{Kind: KindCustom, Command: override})
	}
	for _, script := range []*Method{d.Helper, d.Update} {
		if script == nil {
			continue
		}
		if len(d.Managers) == 0 {
			out = append(out, *script)
			continue
		}
		withOS, only := *script, *script
		withOS.OS = d.Managers[0]
		only.AppOnly = true
		out = append(out, withOS, only)
	}
	for _, m := range d.Managers {
		out = append(out, Method{Kind: KindPkg, Manager: m})
	}
	return out
}

// Resolve picks the method for a container. want is "", "auto", or a Key
// ("helper", "helper-only", "update", "update-only", "custom", or a manager
// name). An override command wins in auto mode.
func Resolve(d Detection, want, override string) (Method, error) {
	opts := d.Options(override)
	if want == "" || want == "auto" {
		if len(opts) == 0 {
			return Method{}, fmt.Errorf("no update command or supported package manager found")
		}
		return opts[0], nil
	}
	if want == string(KindCustom) && override == "" {
		return Method{}, fmt.Errorf("custom command is not configured")
	}
	for _, o := range opts {
		if o.Key() == want {
			return o, nil
		}
	}
	// Without a package manager a script already runs on its own.
	if len(d.Managers) == 0 {
		if want == KeyHelperOnly && d.Helper != nil {
			return *d.Helper, nil
		}
		if want == KeyUpdateOnly && d.Update != nil {
			return *d.Update, nil
		}
	}
	return Method{}, fmt.Errorf("method %q is not available", want)
}

// Settings are the parts of the config the scripts depend on.
type Settings struct {
	Commands     map[string]Commands // per manager; empty fields fall back to defaults
	SilentHelper bool
}

func (s Settings) commands(manager string) (Commands, error) {
	def, ok := DefaultCommands[manager]
	if !ok {
		return Commands{}, fmt.Errorf("unsupported package manager %q", manager)
	}
	if c, ok := s.Commands[manager]; ok {
		if c.Check != "" {
			def.Check = c.Check
		}
		if c.Update != "" {
			def.Update = c.Update
		}
	}
	return def, nil
}

// CheckScript returns the script that counts pending updates. Helper,
// update and custom methods cannot count, so they fall back to the
// container's package manager when there is one.
func (s Settings) CheckScript(m Method, d Detection) (string, error) {
	manager := m.Manager
	if m.Kind != KindPkg {
		if len(d.Managers) == 0 {
			return "", fmt.Errorf("%s has no check mode", m.Label())
		}
		manager = d.Managers[0]
	}
	c, err := s.commands(manager)
	if err != nil {
		return "", err
	}
	return markCheck + "export LC_ALL=C LANG=C; " + c.Check, nil
}

// UpdateScript returns the script that applies updates. interactive is true
// when it must run attached to the terminal (a helper script without
// silent mode).
func (s Settings) UpdateScript(m Method) (script string, interactive bool, err error) {
	switch m.Kind {
	case KindPkg:
		c, err := s.commands(m.Manager)
		if err != nil {
			return "", false, err
		}
		return markUpdate + "export LC_ALL=C LANG=C; " + c.Update, false, nil
	case KindHelper:
		app := shellQuote(m.Path)
		if s.SilentHelper {
			// Helper scripts call clear and expect a terminal: give them a
			// no-op clear and a dumb TERM, and ask them not to prompt.
			app = `mkdir -p /tmp/.nc && printf '#!/bin/sh\n:\n' > /tmp/.nc/clear && chmod +x /tmp/.nc/clear && ` +
				`export PATH=/tmp/.nc:$PATH TERM=dumb PHS_SILENT=1; ` + app
		}
		pre, err := s.osFirst(m)
		if err != nil {
			return "", false, err
		}
		return markUpdate + pre + app, !s.SilentHelper, nil
	case KindUpdate:
		pre, err := s.osFirst(m)
		if err != nil {
			return "", false, err
		}
		return markUpdate + pre + "export LC_ALL=C LANG=C; " + shellQuote(m.Path), false, nil
	case KindCustom:
		if m.Command == "" {
			return "", false, fmt.Errorf("custom command is not configured")
		}
		return markUpdate + m.Command, false, nil
	}
	return "", false, fmt.Errorf("unknown method %q", m.Kind)
}

// osFirst is the script prefix that upgrades the OS packages before an
// update script, or "" when m has no OS step. It runs in a subshell so its
// locale settings don't leak into the script, and the script only runs if
// the upgrade worked.
func (s Settings) osFirst(m Method) (string, error) {
	if m.OS == "" {
		return "", nil
	}
	c, err := s.commands(m.OS)
	if err != nil {
		return "", err
	}
	return "echo '==> OS packages (" + m.OS + ")'; ( export LC_ALL=C LANG=C; " + c.Update + " ) || exit $?\n" +
		"echo '==> " + strings.ReplaceAll(m.Label(), "'", "") + ": app update'\n", nil
}

// ParseCount reads the number on the last non-empty line of a check's output.
func ParseCount(out string) (int, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	n, err := strconv.Atoi(last)
	if err != nil {
		return 0, fmt.Errorf("check printed %q, not a number", last)
	}
	return n, nil
}

// Filter limits which containers the updater shows. Patterns are globs
// matched against the name or the VMID. Exclude wins over Only.
type Filter struct {
	Only    []string `yaml:"only"`
	Exclude []string `yaml:"exclude"`
}

func (f Filter) Allows(g pve.Guest) bool {
	if matchAny(f.Exclude, g) {
		return false
	}
	return len(f.Only) == 0 || matchAny(f.Only, g)
}

func matchAny(patterns []string, g pve.Guest) bool {
	for _, p := range patterns {
		for _, s := range []string{g.Name, g.ID()} {
			if ok, _ := path.Match(p, s); ok {
				return true
			}
		}
	}
	return false
}

// Lookup finds a per-container setting keyed by VMID or name (VMID wins).
func Lookup(m map[string]string, g pve.Guest) string {
	if v, ok := m[g.ID()]; ok {
		return v
	}
	return m[g.Name]
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
