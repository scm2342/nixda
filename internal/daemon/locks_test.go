package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func TestDrvOutputs(t *testing.T) {
	drv := `Derive([("dev","/nix/store/aaaa-x-dev","",""),("out","/nix/store/bbbb-x","",""),` +
		`("doc","","r:sha256","")],[("/nix/store/cccc-y.drv",["out"])],[],"x86_64-linux","/bin/sh",["-c","echo \"a\\b\""],[])`
	outs, err := drvOutputs([]byte(drv))
	if err != nil {
		t.Fatal(err)
	}
	want := []drvOutput{{"dev", "/nix/store/aaaa-x-dev"}, {"out", "/nix/store/bbbb-x"}, {"doc", ""}}
	if !slices.Equal(outs, want) {
		t.Fatalf("outputs %v", outs)
	}
	for _, bad := range []string{"", "Derive(", `DrvWithVersion("xp-dyn-drv",[`, `Derive([("out","/nix/store/a"`} {
		if _, err := drvOutputs([]byte(bad)); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestLockFiles(t *testing.T) {
	dir := t.TempDir()
	drv := filepath.Join(dir, "x.drv")
	err := os.WriteFile(drv, []byte(`Derive([("out","/nix/store/bbbb-x","",""),("doc","","r:sha256","")],[],[],"x","b",[],[])`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := LockFiles(drv)
	if err != nil {
		t.Fatal(err)
	}
	// An output without a known path (floating content-addressed): nix-daemon locks "<drv>.<output>.lock".
	if want := []string{"/nix/store/bbbb-x.lock", drv + ".doc.lock"}; !slices.Equal(files, want) {
		t.Fatalf("files %v, want %v", files, want)
	}
}

func TestLockedInodes(t *testing.T) {
	m := lockedInodes([]byte("1: FLOCK  ADVISORY  WRITE 1234 00:1f:5678 0 EOF\n" +
		"1: -> FLOCK  ADVISORY  WRITE 1235 00:1f:9999 0 EOF\n" +
		"2: POSIX  ADVISORY  READ 99 fd:01:42 0 EOF\nbad line\n"))
	if !m[5678] || !m[42] || m[9999] || len(m) != 2 {
		t.Fatalf("inodes %v", m)
	}
}

// The real /proc/locks: a lock of this process.
func TestProcLocks(t *testing.T) {
	if _, err := os.ReadFile("/proc/locks"); err != nil {
		t.Skipf("no /proc/locks: %v", err)
	}
	f := filepath.Join(t.TempDir(), "out.lock")
	fd, err := os.OpenFile(f, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	w := ProcLocks("/proc/locks")
	files := []string{"/nonexistent.lock", f}
	if w.Held(files) {
		t.Fatal("held before the lock")
	}
	if err := syscall.Flock(int(fd.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if !w.Held(files) {
		t.Fatal("not held with the lock")
	}
	if err := syscall.Flock(int(fd.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if w.Held(files) {
		t.Fatal("held after the unlock")
	}
	if ProcLocks("/nonexistent").Held(files) {
		t.Fatal("held without /proc/locks")
	}
}
