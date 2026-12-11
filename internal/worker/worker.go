// Package worker is the nixda service on a worker: the dead-man check and the heartbeat command (plans/02 §6,
// plans/08 §4).
package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/scm2342/nixda/internal/config"
)

// Config is the configuration of the worker (Phase 1: a file of the NixOS module; Phase 2: the boot data).
type Config struct {
	HeartbeatFile string `json:"heartbeatFile"`
	// DeadMan turns the shutdown without a heartbeat on. Off for static hosts (plans/08 §4).
	DeadMan         bool            `json:"deadMan"`
	HeartbeatMaxAge config.Duration `json:"heartbeatMaxAge"`
	// HardDeadline: the worker shuts down at this time, also with a heartbeat (optional).
	HardDeadline time.Time `json:"hardDeadline"`
	// Poweroff is the command of the shutdown.
	Poweroff []string `json:"poweroff"`
	// CheckInterval is the interval of the checks (default 15s).
	CheckInterval config.Duration `json:"checkInterval"`
	// DaemonSocket is the socket of nix-daemon that the heartbeat checks.
	DaemonSocket string `json:"daemonSocket"`
	// Cloud: a cloud worker that gets its boot data from the metadata service (nil: a static host).
	Cloud *Cloud `json:"cloud,omitempty"`
}

// Defaults sets the defaults.
func (c *Config) Defaults() {
	if c.HeartbeatFile == "" {
		c.HeartbeatFile = "/var/lib/nixda-worker/heartbeat"
	}
	if c.HeartbeatMaxAge == 0 {
		c.HeartbeatMaxAge = config.Duration(15 * time.Minute)
	}
	if len(c.Poweroff) == 0 {
		c.Poweroff = []string{"systemctl", "poweroff"}
	}
	if c.CheckInterval == 0 {
		c.CheckInterval = config.Duration(15 * time.Second)
	}
	if c.DaemonSocket == "" {
		c.DaemonSocket = "/nix/var/nix/daemon-socket/socket"
	}
	if c.Cloud != nil {
		c.Cloud.defaults()
	}
}

// Load reads the configuration; a missing file gives the defaults.
func Load(path string) (*Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	switch {
	case os.IsNotExist(err):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, &c); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	c.Defaults()
	if err := c.applyBoot(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Heartbeat checks the socket of nix-daemon and writes the heartbeat file (the coordinator calls it through SSH).
// A cloud worker writes the spot events to out (the heartbeat report, api.HeartbeatReport).
func Heartbeat(c *Config, out io.Writer) error {
	conn, err := net.DialTimeout("unix", c.DaemonSocket, 5*time.Second)
	if err != nil {
		return fmt.Errorf("nix-daemon: %w", err)
	}
	conn.Close()
	now := time.Now()
	if err := os.Chtimes(c.HeartbeatFile, now, now); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		if err := os.WriteFile(c.HeartbeatFile, nil, 0o644); err != nil {
			return err
		}
	}
	if c.Cloud != nil {
		b, err := os.ReadFile(c.Cloud.SpotFile)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if _, err := out.Write(b); err != nil {
			return err
		}
	}
	return nil
}

// JournalUnits are the units of `nixda worker journal`.
var JournalUnits = []string{"nixda-worker", "nixda-worker-boot", "nixda-worker-spot", "nix-daemon", "sshd"}

// Journal writes the last lines of the journal of JournalUnits to out (the coordinator calls it through SSH; the
// user nixda is in the group systemd-journal).
func Journal(ctx context.Context, lines int, out io.Writer) error {
	args := []string{"--no-pager", "--output", "short-iso", "--lines", strconv.Itoa(min(max(lines, 1), 2000))}
	for _, u := range JournalUnits {
		args = append(args, "--unit", u)
	}
	cmd := exec.CommandContext(ctx, "journalctl", args...)
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	return cmd.Run()
}

// Decide returns a reason for a shutdown, or "". start is the start of the service (the first heartbeat before a
// real one).
func Decide(c *Config, now, lastHeartbeat, start time.Time) string {
	if !c.HardDeadline.IsZero() && !now.Before(c.HardDeadline) {
		return "the hard deadline " + c.HardDeadline.Format(time.RFC3339) + " is over"
	}
	if !c.DeadMan {
		return ""
	}
	last := lastHeartbeat
	if last.Before(start) {
		last = start
	}
	if age := now.Sub(last); age > c.HeartbeatMaxAge.D() {
		return fmt.Sprintf("no heartbeat of the coordinator for %s", age.Round(time.Second))
	}
	return ""
}

// Run does the checks until ctx ends or the worker shuts down.
func Run(ctx context.Context, c *Config, log *slog.Logger) error {
	start := time.Now()
	if err := os.MkdirAll(filepath.Dir(c.HeartbeatFile), 0o755); err != nil {
		return err
	}
	log.Info("worker checks", "deadMan", c.DeadMan, "heartbeatMaxAge", c.HeartbeatMaxAge.D(),
		"hardDeadline", c.HardDeadline)
	t := time.NewTicker(c.CheckInterval.D())
	defer t.Stop()
	for {
		var last time.Time
		if fi, err := os.Stat(c.HeartbeatFile); err == nil {
			last = fi.ModTime()
		}
		if reason := Decide(c, time.Now(), last, start); reason != "" {
			log.Warn("shutdown of the worker", "reason", reason)
			out, err := exec.CommandContext(ctx, c.Poweroff[0], c.Poweroff[1:]...).CombinedOutput()
			if err != nil {
				log.Error("shutdown failed", "err", err, "output", string(out))
			} else {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}
