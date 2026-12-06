package updater

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"proxmox-helper/internal/pve"
)

func TestParseDetection(t *testing.T) {
	out := "helper\t\"jellyfin\"\t/usr/bin/update\npkg\tdnf\npkg\tapt-get\nupdate\t\t\n"
	d := ParseDetection(out)
	if d.Helper == nil || d.Helper.Path != "/usr/bin/update" {
		t.Fatalf("helper: %+v", d.Helper)
	}
	if d.Update != nil {
		t.Errorf("update with empty path should be ignored: %+v", d.Update)
	}
	if strings.Join(d.Managers, ",") != "apt-get,dnf" {
		t.Errorf("managers should follow preference order: %v", d.Managers)
	}
}

func TestResolve(t *testing.T) {
	d := Detection{
		Helper:   &Method{Kind: KindHelper, Service: "pihole", Path: "/usr/bin/update"},
		Managers: []string{"apt-get"},
	}
	cases := []struct {
		want, override, key string
		err                 bool
	}{
		{"", "", "helper", false},
		{"auto", "echo hi", "custom", false},
		{"apt-get", "", "apt-get", false},
		{"custom", "", "", true},
		{"dnf", "", "", true},
		{"update", "", "", true},
	}
	for _, c := range cases {
		m, err := Resolve(d, c.want, c.override)
		if (err != nil) != c.err || (err == nil && m.Key() != c.key) {
			t.Errorf("Resolve(%q, %q) = %v, %v; want key %q err %v", c.want, c.override, m.Key(), err, c.key, c.err)
		}
	}
	if _, err := Resolve(Detection{}, "", ""); err == nil {
		t.Error("nothing detected should fail")
	}
}

func TestScripts(t *testing.T) {
	s := Settings{SilentHelper: true, Commands: map[string]Commands{"apt-get": {Update: "apt-get -y dist-upgrade"}}}
	d := Detection{Managers: []string{"apt-get"}}

	check, err := s.CheckScript(Method{Kind: KindHelper, Path: "/usr/bin/update"}, d)
	if err != nil || !strings.Contains(check, "apt-get -s upgrade") {
		t.Errorf("helper check should fall back to apt-get: %q %v", check, err)
	}
	if _, err := s.CheckScript(Method{Kind: KindHelper}, Detection{}); err == nil {
		t.Error("helper without package manager has no check mode")
	}

	upd, inter, _ := s.UpdateScript(Method{Kind: KindPkg, Manager: "apt-get"})
	if inter || !strings.Contains(upd, "apt-get -y dist-upgrade") {
		t.Errorf("config override not applied: %q", upd)
	}
	upd, inter, _ = s.UpdateScript(Method{Kind: KindHelper, Path: "/usr/bin/update"})
	if inter || !strings.Contains(upd, "PHS_SILENT=1") || !strings.HasSuffix(upd, "'/usr/bin/update'") {
		t.Errorf("silent helper: %q", upd)
	}
	s.SilentHelper = false
	if _, inter, _ = s.UpdateScript(Method{Kind: KindHelper, Path: "/usr/bin/update"}); !inter {
		t.Error("non-silent helper must be interactive")
	}
}

func TestParseCount(t *testing.T) {
	if n, err := ParseCount("Reading...\n 12 \n"); err != nil || n != 12 {
		t.Errorf("got %d %v", n, err)
	}
	if _, err := ParseCount("E: oops"); err == nil {
		t.Error("want error")
	}
}

func TestFilterAndLookup(t *testing.T) {
	g := pve.Guest{VMID: 105, Name: "web-1"}
	if !(Filter{Only: []string{"web-*"}}).Allows(g) {
		t.Error("only by name glob")
	}
	if (Filter{Only: []string{"105"}, Exclude: []string{"web-*"}}).Allows(g) {
		t.Error("exclude wins")
	}
	if Lookup(map[string]string{"web-1": "a", "105": "b"}, g) != "b" {
		t.Error("VMID key wins over name")
	}
}

func TestPruneList(t *testing.T) {
	now := time.Now()
	snaps := []pve.Snapshot{
		{Name: "manual", Time: now.Add(-10 * time.Hour)},
		{Name: "preupd_3", Time: now.Add(-1 * time.Hour)},
		{Name: "preupd_1", Time: now.Add(-3 * time.Hour)},
		{Name: "preupd_2", Time: now.Add(-2 * time.Hour)},
		{Name: "current", Current: true},
	}
	got := PruneList(snaps, 1)
	if len(got) != 2 || got[0].Name != "preupd_1" || got[1].Name != "preupd_2" {
		t.Errorf("want oldest two auto snapshots, got %+v", got)
	}
	if PruneList(snaps, 3) != nil {
		t.Error("nothing to prune when within keep")
	}
	if n := SnapshotName(now); pve.ValidSnapshotName(n) != nil {
		t.Errorf("%s is not a valid snapshot name", n)
	}
}

func TestHelperUpdatesOSFirst(t *testing.T) {
	d := Detection{
		Helper:   &Method{Kind: KindHelper, Service: "jellyfin", Path: "/usr/bin/update"},
		Managers: []string{"apt-get"},
	}
	m, err := Resolve(d, "", "")
	if err != nil || m.Key() != "helper" || m.OS != "apt-get" || m.Label() != "helper:jellyfin+apt-get" {
		t.Fatalf("auto should pick helper with the OS upgrade: %+v %v", m, err)
	}
	only, err := Resolve(d, KeyHelperOnly, "")
	if err != nil || only.OS != "" || only.Key() != KeyHelperOnly {
		t.Fatalf("helper-only: %+v %v", only, err)
	}
	// Without a package manager, helper-only is simply the helper.
	bare := Detection{Helper: d.Helper}
	if m, err := Resolve(bare, KeyHelperOnly, ""); err != nil || m.OS != "" {
		t.Errorf("helper-only without package manager: %+v %v", m, err)
	}
	if m, _ := Resolve(bare, "", ""); m.OS != "" {
		t.Errorf("no package manager, no OS step: %+v", m)
	}
}

func TestUpdateScriptUpdatesOSFirst(t *testing.T) {
	d := Detection{
		Update:   &Method{Kind: KindUpdate, Path: "/usr/local/bin/update"},
		Managers: []string{"apt-get"},
	}
	m, err := Resolve(d, "", "")
	if err != nil || m.Key() != "update" || m.OS != "apt-get" || m.Label() != "update+apt-get" {
		t.Fatalf("auto should pick the update script with the OS upgrade, not bare apt-get: %+v %v", m, err)
	}
	only, err := Resolve(d, KeyUpdateOnly, "")
	if err != nil || only.OS != "" || only.Key() != KeyUpdateOnly {
		t.Fatalf("update-only: %+v %v", only, err)
	}
	if m, err := Resolve(d, "apt-get", ""); err != nil || m.Kind != KindPkg {
		t.Errorf("the package manager alone must stay selectable: %+v %v", m, err)
	}
	if m, err := Resolve(Detection{Update: d.Update}, KeyUpdateOnly, ""); err != nil || m.OS != "" {
		t.Errorf("update-only without package manager: %+v %v", m, err)
	}
	// A helper still wins over a plain update script.
	d.Helper = &Method{Kind: KindHelper, Service: "pihole", Path: "/usr/bin/update"}
	if m, _ := Resolve(d, "", ""); m.Kind != KindHelper {
		t.Errorf("helper should come before the plain update script: %+v", m)
	}
}

// Runs the generated script with stand-ins for the package manager and the
// update script, to check the order and that a failed OS upgrade stops the
// app update. Covers both community-scripts helpers and plain update scripts.
func TestUpdateScriptsRun(t *testing.T) {
	dir := t.TempDir()
	script := dir + "/update"
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho app-updated PHS_SILENT=$PHS_SILENT\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, m := range []Method{
		{Kind: KindHelper, Service: "jellyfin", Path: script, OS: "apt-get"},
		{Kind: KindUpdate, Path: script, OS: "apt-get"},
	} {
		silent := ""
		if m.Kind == KindHelper {
			silent = "1"
		}
		for _, c := range []struct {
			name, osCmd, want string
			ok                bool
		}{
			{"os ok", "echo os-updated",
				"==> OS packages (apt-get)\nos-updated\n==> " + m.Label() + ": app update\napp-updated PHS_SILENT=" + silent + "\n", true},
			{"os fails", "echo os-failed; exit 100", "==> OS packages (apt-get)\nos-failed\n", false},
		} {
			s := Settings{SilentHelper: true, Commands: map[string]Commands{"apt-get": {Update: c.osCmd}}}
			sh, interactive, err := s.UpdateScript(m)
			if err != nil || interactive {
				t.Fatal(err, interactive)
			}
			sh = strings.ReplaceAll(sh, "/tmp/.nc", dir+"/nc") // keep the test out of /tmp
			cmd := exec.Command("sh", "-c", sh)
			cmd.Env = []string{"PATH=/usr/bin:/bin"}
			out, err := cmd.Output()
			if (err == nil) != c.ok {
				t.Errorf("%s/%s: exit error %v, want ok=%v", m.Kind, c.name, err, c.ok)
			}
			if string(out) != c.want {
				t.Errorf("%s/%s: output\n%q\nwant\n%q", m.Kind, c.name, out, c.want)
			}
		}
	}
}
