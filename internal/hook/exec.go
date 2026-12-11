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
)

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
