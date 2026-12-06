package pve

import "testing"

func TestParseNodeStatus(t *testing.T) {
	data := `{"cpu":0.25,"cpuinfo":{"cpus":16,"model":"Intel(R)  Xeon(R)   E-2236","sockets":1},
	 "loadavg":["0.52","0.61","0.70"],"memory":{"total":1000,"used":400,"free":600},
	 "swap":{"total":10,"used":1},"rootfs":{"total":100,"used":30,"avail":70},"uptime":3600,
	 "pveversion":"pve-manager/8.3.2/3e76eec21c4a14a7","kversion":"Linux 6.8.12-4-pve #1 SMP",
	 "current-kernel":{"release":"6.8.12-5-pve"}}`
	st, err := parseNodeStatus([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if st.PVEVersion != "8.3.2" || st.Kernel != "6.8.12-5-pve" || st.CPUs != 16 || st.Load[2] != 0.70 || st.MemUsed != 400 {
		t.Errorf("%+v", st)
	}
	if st.CPUModel != "Intel(R) Xeon(R) E-2236" {
		t.Errorf("model whitespace not collapsed: %q", st.CPUModel)
	}
	// PVE 7 has no current-kernel; fall back to kversion.
	st, _ = parseNodeStatus([]byte(`{"kversion":"Linux 5.15.158-2-pve #1 SMP"}`))
	if st.Kernel != "5.15.158-2-pve" {
		t.Errorf("kversion fallback: %q", st.Kernel)
	}
}

func TestParseHostUpdates(t *testing.T) {
	out := `kernel_running=6.8.12-4-pve
kernel_newest=6.8.12-5-pve
lists_mtime=1764900000
---
pve-manager/stable 8.3.2 amd64 [upgradable from: 8.3.1]
openssl/stable-security 3.0.15-1~deb12u2 amd64 [upgradable from: 3.0.15-1~deb12u1]
WARNING: apt does not have a stable CLI interface.
`
	h := parseHostUpdates(out)
	if len(h.Packages) != 2 {
		t.Fatalf("packages: %+v", h.Packages)
	}
	p := h.Packages[1]
	if p.Name != "openssl" || p.Suite != "stable-security" || p.New != "3.0.15-1~deb12u2" || p.Old != "3.0.15-1~deb12u1" {
		t.Errorf("%+v", p)
	}
	if !h.RebootPending() || h.ListsUpdated.Unix() != 1764900000 {
		t.Errorf("%+v", h)
	}
}

func TestParseStorages(t *testing.T) {
	data := `[{"storage":"local","type":"dir","content":"iso,backup","active":1,"enabled":1,"total":100,"used":40,"avail":60},
	 {"storage":"nfs","type":"nfs","content":"backup","active":0,"enabled":1,"shared":1}]`
	s, err := parseStorages([]byte(data))
	if err != nil || len(s) != 2 {
		t.Fatal(err, s)
	}
	if !s[0].Active || s[0].Used != 40 || s[1].Active || !s[1].Shared {
		t.Errorf("%+v", s)
	}
}
