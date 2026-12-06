package updater

import (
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
