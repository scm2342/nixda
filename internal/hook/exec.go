package hook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// SSHKeepalive are the SSH options for the connections of build-remote to a worker: no answer for one minute ends
// the connection.
const SSHKeepalive = "-o ServerAliveInterval=15 -o ServerAliveCountMax=4"

// BuildRemote runs `nix __build-remote` of the pinned Nix.
type BuildRemote struct {
	Nix       string // the path of the nix binary
	Verbosity string
	// ExtraFiles are the file descriptors 3, 4 and 5 of the child: nix-daemon gives the hook the log of the
	// builder on fd 4 and its read side on fd 5 (plans/spikes/s4-build-hook.md).
	ExtraFiles []*os.File
}

// Run implements Runner.
func (b BuildRemote) Run(ctx context.Context, input []byte, stderr io.Writer) (bool, int, error) {
	cmd := exec.CommandContext(ctx, b.Nix, "__build-remote", b.Verbosity)
	cmd.Args[0] = "nix"
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stdout = stderr
	cmd.ExtraFiles = b.ExtraFiles
	// A worker that stops (spot interruption, crash) sends no TCP reset: the keepalive ends the SSH connection.
	cmd.Env = append(os.Environ(), "NIX_SSHOPTS="+strings.TrimSpace(os.Getenv("NIX_SSHOPTS")+" "+SSHKeepalive))
	// build-remote gets an own process group, so that a cancel also stops its ssh child: the ssh child keeps the
	// stderr pipe open until the keepalive ends the connection. nix-daemon kills the process group of the hook, which
	// no longer contains build-remote: Pdeathsig stops build-remote when the hook dies (ssh then gets EOF).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	pipe, err := cmd.StderrPipe()
	if err != nil {
		return false, 1, err
	}
	if err := cmd.Start(); err != nil {
		return false, 1, err
	}
	accepted, ferr := FilterReply(pipe, stderr)
	err = cmd.Wait()
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		return accepted, ee.ExitCode(), nil
	case err != nil:
		return accepted, 1, err
	}
	return accepted, 0, ferr
}

// NixSigner signs the outputs with `nix store sign`.
type NixSigner struct {
	Nix     string
	KeyFile string
}

// Sign implements Signer.
func (s NixSigner) Sign(ctx context.Context, drvPath string) error {
	out, err := exec.CommandContext(ctx, s.Nix, "--extra-experimental-features", "nix-command",
		"derivation", "show", drvPath).Output()
	if err != nil {
		return fmt.Errorf("nix derivation show: %w", err)
	}
	paths, err := outputPaths(out)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return nil
	}
	args := append([]string{"--extra-experimental-features", "nix-command", "store", "sign", "--key-file", s.KeyFile},
		paths...)
	if out, err := exec.CommandContext(ctx, s.Nix, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("nix store sign: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
