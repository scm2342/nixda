package hook

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"
)

// Cache copies store paths to the binary cache in the region of the workers (plans/13 §2.3).
type Cache interface {
	// Push copies the closure of paths without the paths that the upstream caches have. It returns the number of
	// paths that it gave to nix copy.
	Push(ctx context.Context, paths []string) (int, error)
}

// NixCache is the Cache with nix copy.
type NixCache struct {
	Nix string
	// WriteURL is the store URL of the cache (for example s3://bucket?region=eu-central-1).
	WriteURL string
	// KeyFile is the signing key: nix copy signs each path that it copies.
	KeyFile string
	// Upstream are the caches that the workers ask first (default: https://cache.nixos.org).
	Upstream []string
	// Env is added to the environment of nix copy (the AWS credentials, plans/13 §2.3).
	Env  map[string]string
	HTTP *http.Client
}

// UpstreamParallel is the number of parallel requests to the upstream caches.
const UpstreamParallel = 16

// Push implements Cache.
func (c NixCache) Push(ctx context.Context, paths []string) (int, error) {
	if len(paths) == 0 {
		return 0, nil
	}
	closure, err := c.closure(ctx, paths)
	if err != nil {
		return 0, err
	}
	missing := c.notInCache(ctx, c.notUpstream(ctx, closure))
	if len(missing) == 0 {
		return 0, nil
	}
	sep := "?"
	if strings.Contains(c.WriteURL, "?") {
		sep = "&"
	}
	cmd := c.command(ctx, "copy", "--no-recursive", "--no-check-sigs", "--stdin", "--to",
		c.WriteURL+sep+"secret-key="+c.KeyFile)
	cmd.Stdin = strings.NewReader(strings.Join(missing, "\n") + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		return 0, fmt.Errorf("nix copy: %w: %s", err, lastLines(out, 10))
	}
	return len(missing), nil
}

// command is nix with the environment of the cache (the AWS credentials). When Env has AWS variables, the inherited
// AWS variables go: the Nix daemon of the host can have the keys of another S3 cache (AWS_ACCESS_KEY_ID), and they
// take precedence over AWS_PROFILE.
func (c NixCache) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.Nix, append([]string{"--extra-experimental-features", "nix-command"}, args...)...)
	ownAWS := false
	for k := range c.Env {
		ownAWS = ownAWS || strings.HasPrefix(k, "AWS_")
	}
	for _, kv := range os.Environ() {
		if !ownAWS || !strings.HasPrefix(kv, "AWS_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	for k, v := range c.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	return cmd
}

// notInCache returns the paths that the cache does not have: then the count of the copied paths is correct, and nix
// copy does not ask again. substitute=false: else nix path-info fetches a missing path into the cache. An error
// gives all paths (nix copy then skips the paths that the cache has).
func (c NixCache) notInCache(ctx context.Context, paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	cmd := c.command(ctx, "path-info", "--json", "--option", "substitute", "false", "--stdin", "--store", c.WriteURL)
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return paths
	}
	var info map[string]json.RawMessage
	if err := json.Unmarshal(out, &info); err != nil {
		return paths
	}
	var missing []string
	for _, p := range paths {
		if v, ok := info[p]; !ok || string(v) == "null" {
			missing = append(missing, p)
		}
	}
	return missing
}

func (c NixCache) closure(ctx context.Context, paths []string) ([]string, error) {
	args := append([]string{"--extra-experimental-features", "nix-command", "path-info", "--recursive"}, paths...)
	out, err := exec.CommandContext(ctx, c.Nix, args...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("nix path-info: %w: %s", err, lastLines(ee.Stderr, 5))
		}
		return nil, fmt.Errorf("nix path-info: %w", err)
	}
	var cl []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if p := strings.TrimSpace(sc.Text()); p != "" {
			cl = append(cl, p)
		}
	}
	return cl, sc.Err()
}

// notUpstream returns the paths that no upstream cache has. An error of the request counts as "not there": the
// path then goes to the cache, which costs time but not correctness.
func (c NixCache) notUpstream(ctx context.Context, paths []string) []string {
	upstream := c.Upstream
	if upstream == nil {
		upstream = []string{"https://cache.nixos.org"}
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	has := make([]bool, len(paths))
	work := make(chan int)
	var wg sync.WaitGroup
	for range UpstreamParallel {
		wg.Go(func() {
			for i := range work {
				for _, u := range upstream {
					if narinfoExists(ctx, client, u, paths[i]) {
						has[i] = true
						break
					}
				}
			}
		})
	}
	for i := range paths {
		work <- i
	}
	close(work)
	wg.Wait()
	var missing []string
	for i, p := range paths {
		if !has[i] {
			missing = append(missing, p)
		}
	}
	return missing
}

func narinfoExists(ctx context.Context, client *http.Client, cache, storePath string) bool {
	hash, _, ok := strings.Cut(path.Base(storePath), "-")
	if !ok {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, strings.TrimSuffix(cache, "/")+"/"+hash+".narinfo", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func lastLines(b []byte, n int) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
