package bootdata

import (
	"strings"
	"testing"
	"time"

	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/sshkey"
)

func valid(t *testing.T) Data {
	t.Helper()
	k, err := sshkey.Ed25519("w-1")
	if err != nil {
		t.Fatal(err)
	}
	return Data{Version: Version, WorkerID: "w-1", HostKey: string(k.Private),
		AuthorizedKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample nixda-coordinator", MaxJobs: 4,
		HeartbeatMaxAge: config.Duration(15 * time.Minute), HardDeadline: time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)}
}

func TestRoundTrip(t *testing.T) {
	d := valid(t)
	b, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkerID != d.WorkerID || got.HostKey != d.HostKey || !got.HardDeadline.Equal(d.HardDeadline) ||
		got.HeartbeatMaxAge != d.HeartbeatMaxAge || got.MaxJobs != 4 {
		t.Fatalf("round trip: got %+v", got)
	}
}

func TestInvalid(t *testing.T) {
	cases := map[string]func(*Data){
		"version":    func(d *Data) { d.Version = 2 },
		"workerId":   func(d *Data) { d.WorkerID = "" },
		"hostKey":    func(d *Data) { d.HostKey = "ssh-ed25519 AAAA" },
		"authorized": func(d *Data) { d.AuthorizedKey = "ssh-ed25519 A\nssh-rsa B" },
		"maxJobs":    func(d *Data) { d.MaxJobs = 0 },
		"heartbeat":  func(d *Data) { d.HeartbeatMaxAge = 0 },
		"deadline":   func(d *Data) { d.HardDeadline = time.Time{} },
	}
	for name, f := range cases {
		d := valid(t)
		f(&d)
		if _, err := d.Encode(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestDecodeLimits(t *testing.T) {
	if _, err := Decode([]byte(`{"version":1,"unknown":true}`)); err == nil {
		t.Error("unknown field: no error")
	}
	if _, err := Decode([]byte(strings.Repeat(" ", MaxSize+1))); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("size limit: %v", err)
	}
}
