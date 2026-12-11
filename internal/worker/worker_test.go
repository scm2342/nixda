package worker

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/scm2342/nixda/internal/config"
)

func TestDecide(t *testing.T) {
	start := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	c := &Config{DeadMan: true, HeartbeatMaxAge: config.Duration(15 * time.Minute)}
	cases := []struct {
		name      string
		now, last time.Time
		deadline  time.Time
		deadMan   bool
		shutdown  bool
	}{
		{"boot grace", start.Add(10 * time.Minute), time.Time{}, time.Time{}, true, false},
		{"no heartbeat after boot", start.Add(16 * time.Minute), time.Time{}, time.Time{}, true, true},
		{"fresh heartbeat", start.Add(2 * time.Hour), start.Add(119 * time.Minute), time.Time{}, true, false},
		{"old heartbeat", start.Add(2 * time.Hour), start.Add(100 * time.Minute), time.Time{}, true, true},
		{"dead-man off", start.Add(2 * time.Hour), time.Time{}, time.Time{}, false, false},
		{"deadline", start.Add(time.Hour), start.Add(time.Hour), start.Add(time.Hour), false, true},
	}
	for _, tc := range cases {
		c.DeadMan, c.HardDeadline = tc.deadMan, tc.deadline
		if got := Decide(c, tc.now, tc.last, start) != ""; got != tc.shutdown {
			t.Errorf("%s: shutdown %v, want %v", tc.name, got, tc.shutdown)
		}
	}
}

func TestHeartbeat(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "socket")
	c := &Config{HeartbeatFile: filepath.Join(dir, "hb"), DaemonSocket: sock}
	if err := Heartbeat(c, io.Discard); err == nil {
		t.Fatal("no error without nix-daemon")
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := Heartbeat(c, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.HeartbeatFile); err != nil {
		t.Fatal(err)
	}
}
