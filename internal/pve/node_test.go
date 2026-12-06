package pve

import "testing"

// Trimmed real-world output of `pvesh get /cluster/resources --type vm --output-format json`.
const sample = `[
 {"cpu":0.0123,"disk":1342177280,"diskread":1,"diskwrite":2,"id":"lxc/100","maxcpu":2,"maxdisk":4294967296,"maxmem":536870912,"mem":201326592,"name":"pihole","netin":1,"netout":2,"node":"pve","status":"running","tags":"dns;infra","template":0,"type":"lxc","uptime":3600,"vmid":100},
 {"cpu":0,"disk":0,"id":"qemu/105","maxcpu":4,"maxdisk":68719476736,"maxmem":8589934592,"mem":0,"name":"win11","node":"pve","status":"stopped","template":0,"type":"qemu","uptime":0,"vmid":105},
 {"cpu":0,"disk":0,"id":"qemu/9000","maxcpu":2,"maxdisk":10737418240,"maxmem":2147483648,"mem":0,"name":"tmpl","node":"pve","status":"stopped","template":1,"type":"qemu","uptime":0,"vmid":9000},
 {"cpu":0.5,"id":"lxc/200","maxcpu":1,"maxmem":1,"mem":1,"name":"other-node","node":"pve2","status":"running","type":"lxc","vmid":200,"lock":"backup"}
]`

func TestParseResources(t *testing.T) {
	gs, err := parseResources([]byte(sample), "pve")
	if err != nil {
		t.Fatal(err)
	}
	if len(gs) != 3 {
		t.Fatalf("want 3 guests on node pve, got %d", len(gs))
	}
	g := gs[0]
	if g.VMID != 100 || g.Kind != KindLXC || !g.Running() || g.Mem != 201326592 {
		t.Errorf("unexpected first guest: %+v", g)
	}
	if len(g.Tags) != 2 || g.Tags[0] != "dns" || g.Tags[1] != "infra" {
		t.Errorf("tags: %v", g.Tags)
	}
	if gs[1].Kind != KindQemu || gs[1].Tool() != "qm" || gs[1].Running() {
		t.Errorf("unexpected VM: %+v", gs[1])
	}
	if !gs[2].Template {
		t.Error("9000 should be a template")
	}

	all, _ := parseResources([]byte(sample), "")
	if len(all) != 4 || all[2].VMID != 200 || all[2].Lock != "backup" {
		t.Errorf("empty node filter should keep all guests: %+v", all)
	}
}

func TestParseSnapshots(t *testing.T) {
	data := `[{"name":"current","description":"You are here!","parent":"b","running":1},
	 {"name":"b","parent":"a","snaptime":1764000000,"description":"second","vmstate":1},
	 {"name":"a","snaptime":1760000000,"description":"first"}]`
	s, err := parseSnapshots([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 3 || s[0].Name != "a" || s[1].Name != "b" || !s[2].Current {
		t.Fatalf("want a, b, current in order: %+v", s)
	}
	if !s[1].VMState || s[1].Parent != "a" || s[1].Time.Unix() != 1764000000 {
		t.Errorf("snapshot b: %+v", s[1])
	}
}

func TestParseBackups(t *testing.T) {
	data := `[{"volid":"local:backup/vzdump-lxc-100-2026_12_01-03_00_02.tar.zst","vmid":100,"size":123456,"ctime":1764558002,"format":"tar.zst","notes":"pihole","protected":1}]`
	b, err := parseBackups([]byte(data), "local")
	if err != nil || len(b) != 1 {
		t.Fatal(err, b)
	}
	if b[0].VMID != 100 || b[0].Storage != "local" || !b[0].Protected || b[0].Notes != "pihole" {
		t.Errorf("%+v", b[0])
	}
}

func TestValidSnapshotName(t *testing.T) {
	for name, ok := range map[string]bool{"preupd_20261206_0650": true, "a-b": true, "1abc": false, "x": false, "current": false, "has space": false} {
		if (ValidSnapshotName(name) == nil) != ok {
			t.Errorf("%q: want valid=%v", name, ok)
		}
	}
}
