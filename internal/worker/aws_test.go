package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/bootdata"
	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/sshkey"
)

// fakeIMDS is the metadata service of EC2 with IMDSv2 (a token is necessary).
type fakeIMDS struct {
	mu    sync.Mutex
	items map[string]string
	gets  int
}

func (f *fakeIMDS) set(path, v string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v == "" {
		delete(f.items, path)
	} else {
		f.items[path] = v
	}
}

func (f *fakeIMDS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method == http.MethodPut && r.URL.Path == "/latest/api/token" {
		if r.Header.Get("X-aws-ec2-metadata-token-ttl-seconds") == "" {
			http.Error(w, "no ttl", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte("tok"))
		return
	}
	if r.Header.Get("X-aws-ec2-metadata-token") != "tok" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	f.gets++
	v, ok := f.items[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(v))
}

func cloudConfig(t *testing.T, endpoint string) *Config {
	dir := t.TempDir()
	c := &Config{HeartbeatFile: filepath.Join(dir, "heartbeat"), DeadMan: true,
		DaemonSocket: filepath.Join(dir, "sock"),
		Cloud: &Cloud{MetadataEndpoint: endpoint, HostKeyFile: filepath.Join(dir, "ssh", "host_key"),
			AuthorizedKeysFile: filepath.Join(dir, "run", "authorized_keys"),
			NixConfFile:        filepath.Join(dir, "run", "nix.conf"), BootFile: filepath.Join(dir, "run", "boot.json"),
			SpotFile: filepath.Join(dir, "run", "spot.json"), BootWait: config.Duration(time.Second)}}
	c.Defaults()
	return c
}

func TestBoot(t *testing.T) {
	key, err := sshkey.Ed25519("w-1")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	d := bootdata.Data{Version: bootdata.Version, WorkerID: "w-1", HostKey: string(key.Private),
		AuthorizedKey: "ssh-ed25519 AAAAcoordinator nixda", MaxJobs: 4, Cores: 8,
		HeartbeatMaxAge: config.Duration(7 * time.Minute), HardDeadline: deadline,
		Substituters: []string{"https://cache.example"}, TrustedPublicKeys: []string{"nixda-1:AAAA"}}
	ud, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIMDS{items: map[string]string{"/latest/user-data": string(ud)}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := cloudConfig(t, srv.URL)
	if err := Boot(context.Background(), c, &IMDS{Endpoint: srv.URL}, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if read(c.Cloud.HostKeyFile) != string(key.Private) || !strings.HasPrefix(key.Public, strings.TrimSpace(read(c.Cloud.HostKeyFile+".pub"))+" ") {
		t.Fatal("host key")
	}
	if fi, _ := os.Stat(c.Cloud.HostKeyFile); fi.Mode().Perm() != 0o600 {
		t.Fatalf("host key mode %v", fi.Mode())
	}
	if read(c.Cloud.AuthorizedKeysFile) != "ssh-ed25519 AAAAcoordinator nixda\n" {
		t.Fatal("authorized key")
	}
	if read(c.Cloud.NixConfFile) != "max-jobs = 4\ncores = 8\nextra-substituters = https://cache.example\n"+
		"extra-trusted-public-keys = nixda-1:AAAA\n" {
		t.Fatalf("nix.conf %q", read(c.Cloud.NixConfFile))
	}
	// nixda worker run reads the settings of the boot data.
	if err := c.applyBoot(); err != nil {
		t.Fatal(err)
	}
	if c.HeartbeatMaxAge.D() != 7*time.Minute || !c.HardDeadline.Equal(deadline) {
		t.Fatalf("boot settings %v %v", c.HeartbeatMaxAge, c.HardDeadline)
	}
}

func TestBootWithoutData(t *testing.T) {
	srv := httptest.NewServer(&fakeIMDS{items: map[string]string{}})
	defer srv.Close()
	c := cloudConfig(t, srv.URL)
	err := Boot(context.Background(), c, &IMDS{Endpoint: srv.URL}, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "boot data") {
		t.Fatalf("error %v", err)
	}
	if _, err := os.Stat(c.Cloud.HostKeyFile); !os.IsNotExist(err) {
		t.Fatal("a host key without boot data")
	}
	// Bad boot data: no files either.
	f := &fakeIMDS{items: map[string]string{"/latest/user-data": `{"version":1,"workerId":"w"}`}}
	srv2 := httptest.NewServer(f)
	defer srv2.Close()
	if err := Boot(context.Background(), c, &IMDS{Endpoint: srv2.URL}, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("bad boot data accepted")
	}
	if _, err := os.Stat(c.Cloud.HostKeyFile); !os.IsNotExist(err) {
		t.Fatal("a host key from bad boot data")
	}
}

func TestSpotCheckAndHeartbeat(t *testing.T) {
	f := &fakeIMDS{items: map[string]string{}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := cloudConfig(t, srv.URL)
	m := &IMDS{Endpoint: srv.URL}
	if rep, err := SpotCheck(context.Background(), c, m); err != nil || rep.InstanceAction != nil || rep.Rebalance != nil {
		t.Fatalf("%+v %v", rep, err)
	}
	f.set("/latest/meta-data/spot/instance-action", `{"action": "terminate", "time": "2026-12-11T12:02:00Z"}`)
	f.set("/latest/meta-data/events/recommendations/rebalance", `{"noticeTime": "2026-12-11T12:00:00Z"}`)
	if _, err := SpotCheck(context.Background(), c, m); err != nil {
		t.Fatal(err)
	}
	// The heartbeat gives the spot file to the coordinator (the daemon parses it: daemon.ParseReport).
	l, err := net.Listen("unix", c.DaemonSocket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var out bytes.Buffer
	if err := Heartbeat(c, &out); err != nil {
		t.Fatal(err)
	}
	var rep api.HeartbeatReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("%q: %v", out.String(), err)
	}
	if rep.InstanceAction == nil || rep.InstanceAction.Action != "terminate" ||
		!rep.InstanceAction.Time.Equal(time.Date(2026, 12, 11, 12, 2, 0, 0, time.UTC)) || rep.Rebalance == nil {
		t.Fatalf("report %+v", rep)
	}
}
