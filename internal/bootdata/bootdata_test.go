package bootdata

import (
	"slices"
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
		// The cache (plans/13 §2.2): each value is one word in nix.conf.
		"substituter scheme": func(d *Data) { d.Substituters = []string{"s3://bucket"} },
		"substituter line":   func(d *Data) { d.Substituters = []string{"https://a\nbuild-hook = /x"} },
		"substituter space":  func(d *Data) { d.Substituters = []string{"https://a https://b"} },
		"substituter #":      func(d *Data) { d.Substituters = []string{"https://a#x"} },
		"key form":           func(d *Data) { d.TrustedPublicKeys = []string{"no-colon"} },
		"key name":           func(d *Data) { d.TrustedPublicKeys = []string{":abc"} },
		"key line":           func(d *Data) { d.TrustedPublicKeys = []string{"k:a\nsandbox = false"} },
	}
	for name, f := range cases {
		d := valid(t)
		f(&d)
		if _, err := d.Encode(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestCacheRoundTrip(t *testing.T) {
	d := valid(t)
	d.Substituters = []string{"https://nixda-c-cache-1.s3.eu-central-1.amazonaws.com"}
	d.TrustedPublicKeys = []string{"nixda-1:AAAA+/=="}
	b, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Substituters, d.Substituters) || !slices.Equal(got.TrustedPublicKeys, d.TrustedPublicKeys) {
		t.Fatalf("round trip: got %+v", got)
	}
	// Without a cache, the boot data has no new fields: a worker image older than the fields accepts it.
	d.Substituters, d.TrustedPublicKeys = nil, nil
	b, _ = d.Encode()
	if strings.Contains(string(b), "substituters") || strings.Contains(string(b), "trustedPublicKeys") {
		t.Fatalf("new fields without a cache: %s", b)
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
