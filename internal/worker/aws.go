package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/bootdata"
	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/sshkey"
)

// Cloud is the part of the configuration for a cloud worker (plans/09 §2.2). The boot data comes from the metadata
// service; nixda worker boot writes it to these files.
type Cloud struct {
	// MetadataEndpoint is the metadata service (IMDSv2; default http://169.254.169.254).
	MetadataEndpoint string `json:"metadataEndpoint"`
	// HostKeyFile is the private host key of sshd (the .pub file is next to it).
	HostKeyFile string `json:"hostKeyFile"`
	// AuthorizedKeysFile has the key of the coordinator (sshd: AuthorizedKeysFile).
	AuthorizedKeysFile string `json:"authorizedKeysFile"`
	// NixConfFile has max-jobs and cores (nix.conf: !include).
	NixConfFile string `json:"nixConfFile"`
	// BootFile has the settings of the boot data for nixda worker run (the dead-man check).
	BootFile string `json:"bootFile"`
	// SpotFile has the spot events; nixda worker heartbeat gives it to the coordinator.
	SpotFile string `json:"spotFile"`
	// BootWait is the maximum time to get the boot data (default 2m).
	BootWait config.Duration `json:"bootWait"`
	// SpotInterval is the interval of the spot watcher (default 5s).
	SpotInterval config.Duration `json:"spotInterval"`
}

func (c *Cloud) defaults() {
	def := func(v *string, d string) {
		if *v == "" {
			*v = d
		}
	}
	def(&c.MetadataEndpoint, "http://169.254.169.254")
	def(&c.HostKeyFile, "/etc/ssh/ssh_host_ed25519_key")
	def(&c.AuthorizedKeysFile, "/run/nixda-worker/authorized_keys")
	def(&c.NixConfFile, "/run/nixda-worker/nix.conf")
	def(&c.BootFile, "/run/nixda-worker/boot.json")
	def(&c.SpotFile, "/run/nixda-worker/spot.json")
	if c.BootWait == 0 {
		c.BootWait = config.Duration(2 * time.Minute)
	}
	if c.SpotInterval == 0 {
		c.SpotInterval = config.Duration(5 * time.Second)
	}
}

// bootSettings is the content of Cloud.BootFile.
type bootSettings struct {
	WorkerID        string          `json:"workerId"`
	HeartbeatMaxAge config.Duration `json:"heartbeatMaxAge"`
	HardDeadline    time.Time       `json:"hardDeadline"`
}

// applyBoot reads the boot file (if there is one) into the configuration: a cloud worker gets its dead-man settings
// from the coordinator.
func (c *Config) applyBoot() error {
	if c.Cloud == nil {
		return nil
	}
	b, err := os.ReadFile(c.Cloud.BootFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var s bootSettings
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("%s: %w", c.Cloud.BootFile, err)
	}
	if s.HeartbeatMaxAge > 0 {
		c.HeartbeatMaxAge = s.HeartbeatMaxAge
	}
	if !s.HardDeadline.IsZero() {
		c.HardDeadline = s.HardDeadline
	}
	return nil
}

// IMDS is a small client of the EC2 instance metadata service, version 2 (a token for each session).
type IMDS struct {
	Endpoint string
	Client   *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

// ErrNotFound is the answer 404: the metadata service has no such item (for example no spot notice).
var ErrNotFound = errors.New("not found")

func (m *IMDS) client() *http.Client {
	if m.Client != nil {
		return m.Client
	}
	return &http.Client{Timeout: 5 * time.Second}
}

func (m *IMDS) getToken(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.token != "" && time.Now().Before(m.expires) {
		return m.token, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, m.Endpoint+"/latest/api/token", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", "21600")
	resp, err := m.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("metadata token: %s", resp.Status)
	}
	m.token, m.expires = strings.TrimSpace(string(b)), time.Now().Add(6*time.Hour-time.Minute)
	return m.token, nil
}

// Get returns an item of the metadata service, for example "/latest/user-data".
func (m *IMDS) Get(ctx context.Context, path string) ([]byte, error) {
	tok, err := m.getToken(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.Endpoint+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-aws-ec2-metadata-token", tok)
	resp, err := m.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return b, nil
	case http.StatusNotFound:
		return nil, ErrNotFound
	case http.StatusUnauthorized:
		m.mu.Lock()
		m.token = ""
		m.mu.Unlock()
	}
	return nil, fmt.Errorf("metadata %s: %s", path, resp.Status)
}

// writeFile writes a file atomically (a temporary file and a rename).
func writeFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Boot reads the boot data from the metadata service and writes the files of Cloud (plans/04 §4): the host key, the
// key of the coordinator, the settings of nix-daemon and of the dead-man check. It tries again until BootWait is
// over. Without boot data, the worker cannot be used; the dead-man check of the image then shuts it down.
func Boot(ctx context.Context, c *Config, m *IMDS, log *slog.Logger) error {
	if c.Cloud == nil {
		return errors.New("the worker has no cloud configuration")
	}
	cl := c.Cloud
	deadline := time.Now().Add(cl.BootWait.D())
	var raw []byte
	for {
		var err error
		raw, err = m.Get(ctx, "/latest/user-data")
		if err == nil {
			break
		}
		if errors.Is(err, ErrNotFound) || !time.Now().Before(deadline) {
			return fmt.Errorf("boot data: %w", err)
		}
		log.Warn("boot data not yet available", "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	d, err := bootdata.Decode(raw)
	if err != nil {
		return err
	}
	pub, err := sshkey.PublicOf([]byte(d.HostKey))
	if err != nil {
		return fmt.Errorf("boot data: host key: %w", err)
	}
	if err := writeFile(cl.HostKeyFile, []byte(d.HostKey), 0o600); err != nil {
		return err
	}
	if err := writeFile(cl.HostKeyFile+".pub", []byte(pub+"\n"), 0o644); err != nil {
		return err
	}
	if err := writeFile(cl.AuthorizedKeysFile, []byte(strings.TrimSpace(d.AuthorizedKey)+"\n"), 0o644); err != nil {
		return err
	}
	nixConf := fmt.Sprintf("max-jobs = %d\ncores = %d\n", d.MaxJobs, d.Cores)
	// The cache in the region (plans/13 §2.2): after the substituters of the image (cache.nixos.org).
	if len(d.Substituters) > 0 {
		nixConf += "extra-substituters = " + strings.Join(d.Substituters, " ") + "\n"
	}
	if len(d.TrustedPublicKeys) > 0 {
		nixConf += "extra-trusted-public-keys = " + strings.Join(d.TrustedPublicKeys, " ") + "\n"
	}
	if err := writeFile(cl.NixConfFile, []byte(nixConf), 0o644); err != nil {
		return err
	}
	s, err := json.Marshal(bootSettings{WorkerID: d.WorkerID, HeartbeatMaxAge: d.HeartbeatMaxAge,
		HardDeadline: d.HardDeadline})
	if err != nil {
		return err
	}
	if err := writeFile(cl.BootFile, s, 0o644); err != nil {
		return err
	}
	log.Info("boot data written", "worker", d.WorkerID, "hostKey", pub, "maxJobs", d.MaxJobs, "cores", d.Cores,
		"hardDeadline", d.HardDeadline, "substituters", d.Substituters)
	return nil
}

// SpotCheck reads the spot events of the metadata service once and writes Cloud.SpotFile when they change.
func SpotCheck(ctx context.Context, c *Config, m *IMDS) (api.HeartbeatReport, error) {
	var rep api.HeartbeatReport
	b, err := m.Get(ctx, "/latest/meta-data/spot/instance-action")
	switch {
	case err == nil:
		var a api.SpotAction
		if err := json.Unmarshal(b, &a); err != nil {
			return rep, fmt.Errorf("spot/instance-action %q: %w", b, err)
		}
		rep.InstanceAction = &a
	case !errors.Is(err, ErrNotFound):
		return rep, err
	}
	b, err = m.Get(ctx, "/latest/meta-data/events/recommendations/rebalance")
	switch {
	case err == nil:
		var r struct {
			NoticeTime time.Time `json:"noticeTime"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return rep, fmt.Errorf("rebalance %q: %w", b, err)
		}
		rep.Rebalance = &r.NoticeTime
	case !errors.Is(err, ErrNotFound):
		return rep, err
	}
	out, err := json.Marshal(rep)
	if err != nil {
		return rep, err
	}
	if old, err := os.ReadFile(c.Cloud.SpotFile); err == nil && bytes.Equal(old, out) {
		return rep, nil
	}
	return rep, writeFile(c.Cloud.SpotFile, out, 0o644)
}

// SpotWatch runs SpotCheck every SpotInterval until ctx ends (plans/09 §2.2; S-5: the notice comes about 2 minutes
// before the stop).
func SpotWatch(ctx context.Context, c *Config, m *IMDS, log *slog.Logger) error {
	if c.Cloud == nil {
		return errors.New("the worker has no cloud configuration")
	}
	t := time.NewTicker(c.Cloud.SpotInterval.D())
	defer t.Stop()
	var last api.HeartbeatReport
	for {
		rep, err := SpotCheck(ctx, c, m)
		if err != nil {
			log.Warn("spot check", "err", err)
		} else if (rep.InstanceAction != nil) != (last.InstanceAction != nil) || (rep.Rebalance != nil) != (last.Rebalance != nil) {
			log.Warn("spot event", "instanceAction", rep.InstanceAction, "rebalance", rep.Rebalance)
			last = rep
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}
