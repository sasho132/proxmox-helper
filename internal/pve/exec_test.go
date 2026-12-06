package pve

import (
	"bufio"
	"context"
	"os"
	"strings"
	"testing"
)

func TestScanLines(t *testing.T) {
	sc := bufio.NewScanner(strings.NewReader("a\r\nb\rprogress 50%\rprogress 100%\nlast"))
	sc.Split(scanLines)
	var got []string
	for sc.Scan() {
		got = append(got, sc.Text())
	}
	want := "a|b|progress 50%|progress 100%|last"
	if strings.Join(got, "|") != want {
		t.Errorf("got %q, want %q", strings.Join(got, "|"), want)
	}
}

func TestLastLineSkipsUsage(t *testing.T) {
	out := "400 Parameter verification failed.\n" +
		"start: property is not defined in schema and the schema does not allow additional properties\n" +
		"qmrestore <archive> <vmid> [OPTIONS]\n"
	if got := lastLine(out); !strings.HasPrefix(got, "start: property is not defined") {
		t.Errorf("got %q", got)
	}
	if got := lastLine("unable to restore CT 101 - can't overwrite running container\n"); !strings.Contains(got, "overwrite running") {
		t.Errorf("got %q", got)
	}
}

// Runs RestoreBackup against stand-in pct/qmrestore/qm scripts that record
// their arguments and reject unknown options like the real ones do.
func TestRestoreBackupArgs(t *testing.T) {
	dir := t.TempDir()
	logf := dir + "/calls"
	stub := func(name, allowed string) {
		script := "#!/bin/sh\necho \"" + name + " $*\" >> " + logf + "\n" +
			"for a in \"$@\"; do case $a in --*) case \" " + allowed + " \" in *\" $a \"*) ;; *) " +
			"echo '400 Parameter verification failed.'; echo \"${a#--}: property is not defined in schema\"; echo '" + name + " <archive> <vmid> [OPTIONS]'; exit 255;; esac;; esac; done\n"
		if err := os.WriteFile(dir+"/"+name, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stub("pct", "--storage --force --unique --start")
	stub("qmrestore", "--storage --force --unique")
	stub("qm", "")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	n := &Node{name: "pve"}
	opt := RestoreOptions{VMID: 200, Storage: "local-lvm", Unique: true, Start: true}
	vm := Backup{Volid: "local:backup/vzdump-qemu-110-2026_12_01-02_00_00.vma.zst", VMID: 110}
	ct := Backup{Volid: "local:backup/vzdump-lxc-101-2026_12_01-02_00_00.tar.zst", VMID: 101}
	for _, b := range []Backup{vm, ct} {
		if err := n.RestoreBackup(context.Background(), b, opt, func(string) {}); err != nil {
			t.Errorf("%s: %v", b.Volid, err)
		}
	}
	calls, _ := os.ReadFile(logf)
	want := "qmrestore " + vm.Volid + " 200 --storage local-lvm --unique 1\n" +
		"qm start 200\n" +
		"pct restore 200 " + ct.Volid + " --storage local-lvm --unique 1 --start 1\n"
	if string(calls) != want {
		t.Errorf("calls\n%s\nwant\n%s", calls, want)
	}
}
