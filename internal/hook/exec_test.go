package hook

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A worker that stops sends no TCP reset: the ssh child of build-remote keeps the stderr pipe open. A cancel (the
// lease is lost) must stop build-remote with all its children at once (VM test worker-lost).
func TestBuildRemoteCancelStopsChildren(t *testing.T) {
	nix := filepath.Join(t.TempDir(), "nix")
	script := "#!/bin/sh\necho '# accept' >&2\nsleep 300 &\nwait\n"
	if err := os.WriteFile(nix, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(500 * time.Millisecond)
		cancel()
	}()
	done := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		_, _, _ = BuildRemote{Nix: nix, Verbosity: "0"}.Run(ctx, nil, io.Discard)
	}()
	select {
	case <-done:
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("build-remote stopped after %v", d)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("build-remote does not stop after the cancel")
	}
}
