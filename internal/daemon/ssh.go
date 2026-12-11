package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/provider"
)

// SSHProber writes the heartbeat with `ssh <user>@<worker> nixda worker heartbeat`. The host key of each worker is
// known before the first connection (plans/04 §4): it goes into a known_hosts file of this worker.
type SSHProber struct {
	SSH     string
	KeyFile string
	User    string
	Dir     string // for the known_hosts files
}

// Heartbeat implements Prober.
func (p SSHProber) Heartbeat(ctx context.Context, inst provider.Instance) (api.HeartbeatReport, error) {
	out, err := p.run(ctx, inst, "nixda", "worker", "heartbeat")
	if err != nil {
		return api.HeartbeatReport{}, err
	}
	return ParseReport(out)
}

// Journal implements Journaler: the journal of the nixda units, nix-daemon and sshd of the worker.
func (p SSHProber) Journal(ctx context.Context, inst provider.Instance, lines int) ([]byte, error) {
	return p.run(ctx, inst, "nixda", "worker", "journal", "--lines", strconv.Itoa(lines))
}

// run runs a command on the worker and returns its stdout.
func (p SSHProber) run(ctx context.Context, inst provider.Instance, args ...string) ([]byte, error) {
	if inst.HostKey == "" {
		return nil, fmt.Errorf("worker %s has no host key", inst.ID)
	}
	kh := filepath.Join(p.Dir, "known_hosts-"+sanitize(inst.ID))
	host := inst.Address
	if err := os.WriteFile(kh, []byte(host+" "+strings.TrimSpace(inst.HostKey)+"\n"), 0o600); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, p.SSH, append([]string{
		"-i", p.KeyFile,
		"-o", "IdentitiesOnly=yes",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + kh,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
		p.User + "@" + host}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, trimErr(append(stderr.Bytes(), stdout.Bytes()...)))
	}
	return stdout.Bytes(), nil
}

// ParseReport reads the output of `nixda worker heartbeat`: empty (a worker without spot events, or of Phase 1), or
// one JSON report.
func ParseReport(out []byte) (api.HeartbeatReport, error) {
	var rep api.HeartbeatReport
	out = bytes.TrimSpace(out)
	if len(out) == 0 {
		return rep, nil
	}
	if err := json.Unmarshal(out, &rep); err != nil {
		return rep, fmt.Errorf("heartbeat report: %w", err)
	}
	return rep, nil
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, s)
}
