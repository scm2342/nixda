package daemon

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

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
func (p SSHProber) Heartbeat(ctx context.Context, inst provider.Instance) error {
	if inst.HostKey == "" {
		return fmt.Errorf("worker %s has no host key", inst.ID)
	}
	kh := filepath.Join(p.Dir, "known_hosts-"+sanitize(inst.ID))
	host := inst.Address
	if err := os.WriteFile(kh, []byte(host+" "+strings.TrimSpace(inst.HostKey)+"\n"), 0o600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, p.SSH,
		"-i", p.KeyFile,
		"-o", "IdentitiesOnly=yes",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile="+kh,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
		p.User+"@"+host,
		"nixda", "worker", "heartbeat")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, trimErr(out))
	}
	return nil
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, s)
}
