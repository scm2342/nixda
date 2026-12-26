package hook

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/scm2342/nixda/internal/api"
)

type fakeCache struct {
	mu     sync.Mutex
	pushed [][]string
	err    error
	// runsBefore: the number of runs of build-remote when Push started.
	runner     *fakeRunner
	runsBefore []int
	wait       time.Duration
}

func (c *fakeCache) Push(ctx context.Context, paths []string) (int, error) {
	c.mu.Lock()
	c.pushed = append(c.pushed, paths)
	c.runsBefore = append(c.runsBefore, len(c.runner.inputs))
	c.mu.Unlock()
	if c.wait > 0 {
		select {
		case <-time.After(c.wait):
		case <-ctx.Done():
		}
	}
	return len(paths), c.err
}

func TestCachePushBeforeBuildRemote(t *testing.T) {
	d := &fakeDaemon{acquire: []api.AcquireResponse{accept("w1")}}
	r := &fakeRunner{codes: []int{0}}
	c := &fakeCache{runner: r}
	h := newHook(d, r, &fakeSigner{})
	h.Cache = c
	var out bytes.Buffer
	if code := h.Run(context.Background(), bytes.NewReader(daemonInput(1, true)), &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if len(c.pushed) != 1 || !slices.Equal(c.pushed[0], []string{"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-in"}) ||
		c.runsBefore[0] != 0 || len(r.inputs) != 1 {
		t.Fatalf("pushed %v before %v runs %d", c.pushed, c.runsBefore, len(r.inputs))
	}
	if !strings.Contains(out.String(), "copied to the cache") {
		t.Fatalf("no message for the client: %q", out.String())
	}
}

func TestCacheFailureDoesNotStopTheBuild(t *testing.T) {
	d := &fakeDaemon{acquire: []api.AcquireResponse{accept("w1")}}
	r := &fakeRunner{codes: []int{0}}
	h := newHook(d, r, &fakeSigner{})
	h.Cache = &fakeCache{runner: r, err: errors.New("access denied")}
	var out bytes.Buffer
	if code := h.Run(context.Background(), bytes.NewReader(daemonInput(1, true)), &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(r.inputs) != 1 || !strings.Contains(out.String(), "access denied") {
		t.Fatalf("runs %d, output %q", len(r.inputs), out.String())
	}
}

type countingDaemon struct {
	fakeDaemon
	mu      sync.Mutex
	renewed []api.RenewRequest
}

func (d *countingDaemon) Renew(_ context.Context, _ string, from api.RenewRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.renewed = append(d.renewed, from)
	return nil
}

// A long copy to the cache must not let the lease expire.
func TestCachePushRenewsTheLease(t *testing.T) {
	d := &countingDaemon{fakeDaemon: fakeDaemon{acquire: []api.AcquireResponse{accept("w1")}}}
	r := &fakeRunner{codes: []int{0}}
	h := newHook(d, r, &fakeSigner{})
	h.RenewInterval = time.Millisecond
	h.Cache = &fakeCache{runner: r, wait: 50 * time.Millisecond}
	if code := h.Run(context.Background(), bytes.NewReader(daemonInput(1, true)), &bytes.Buffer{}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.renewed) < 5 || d.renewed[0].Worker != "w1" {
		t.Fatalf("renewals during the copy: %d %+v", len(d.renewed), d.renewed)
	}
}

// plans/13 §2.4: the phases go to the daemon at once, and the report of the copy goes with the first release only.
func TestCachePhasesAndReport(t *testing.T) {
	d := &countingDaemon{fakeDaemon: fakeDaemon{acquire: []api.AcquireResponse{accept("w1"), accept("w2")},
		verdicts: []api.Verdict{api.Retry}}}
	r := &fakeRunner{codes: []int{1, 0}} // the first worker fails, the build moves
	h := newHook(d, r, &fakeSigner{})
	h.Cache = &fakeCache{runner: r}
	if code := h.Run(context.Background(), bytes.NewReader(daemonInput(1, true)), &bytes.Buffer{}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var phases []string
	for _, rr := range d.renewed {
		if len(phases) == 0 || phases[len(phases)-1] != rr.Phase {
			phases = append(phases, rr.Phase)
		}
	}
	if !slices.Equal(phases, []string{api.PhaseCache, api.PhaseBuild}) {
		t.Fatalf("phases %v", phases)
	}
	if len(d.reports) != 2 || d.reports[0].Cache == nil || d.reports[0].Cache.Paths != 1 || d.reports[1].Cache != nil {
		t.Fatalf("reports %+v", d.reports)
	}
}

func TestNotUpstream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead && r.URL.Path == "/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.narinfo" {
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	c := NixCache{Upstream: []string{srv.URL}}
	got := c.notUpstream(context.Background(), []string{
		"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-upstream",
		"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-local",
	})
	if !slices.Equal(got, []string{"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-local"}) {
		t.Fatalf("got %v", got)
	}
	// An upstream cache that does not answer: the paths go to the cache.
	c.Upstream = []string{"http://127.0.0.1:1"}
	if got := c.notUpstream(context.Background(), []string{"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-x"}); len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

// NixCache with a fake nix: path-info gives the closure, copy gets only the paths that are not upstream, with
// --no-recursive and the signing key.
func TestNixCachePush(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.narinfo" {
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	nix := filepath.Join(dir, "nix")
	script := `#!/bin/sh
case "$*" in
*path-info*--store*) while read -r p; do :; done
  printf '{"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-in":null,"/nix/store/cccccccccccccccccccccccccccccccc-cached":{}}' ;;
*path-info*) printf '%s\n' /nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-glibc /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-in /nix/store/cccccccccccccccccccccccccccccccc-cached ;;
*copy*) printf 'args: %s\n' "$*" > "` + log + `"; while read -r p; do printf 'stdin: %s\n' "$p" >> "` + log + `"; done
  printf 'env: %s\n' "$AWS_PROFILE" >> "` + log + `" ;;
esac
`
	if err := os.WriteFile(nix, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := NixCache{Nix: nix, WriteURL: "s3://b?region=r", KeyFile: "/k", Upstream: []string{srv.URL},
		Env: map[string]string{"AWS_PROFILE": "nixda"}}
	n, err := c.Push(context.Background(), []string{"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-in"})
	if err != nil || n != 1 {
		t.Fatalf("push: %d %v", n, err)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	want := "args: --extra-experimental-features nix-command copy --no-recursive --no-check-sigs --stdin --to " +
		"s3://b?region=r&secret-key=/k\nstdin: /nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-in\nenv: nixda\n"
	if string(b) != want {
		t.Fatalf("got\n%s\nwant\n%s", b, want)
	}
}

// The Nix daemon of the host can have the credentials of another S3 cache in its environment (AWS_ACCESS_KEY_ID). The
// hook inherits them, and they take precedence over AWS_PROFILE: nix copy then signs with the wrong key.
func TestNixCacheEnvReplacesInheritedAWSCredentials(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "other-cache")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "other-secret")
	t.Setenv("AWS_SESSION_TOKEN", "other-token")
	t.Setenv("AWS_PROFILE", "other")
	t.Setenv("NIXDA_TEST_KEEP", "1")
	c := NixCache{Nix: "nix", Env: map[string]string{"AWS_PROFILE": "nixda", "AWS_CONFIG_FILE": "/c", "NIXDA_RA_CERT": "/k"}}
	env := c.command(context.Background(), "copy").Env
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case k == "AWS_PROFILE" && v != "nixda", k == "AWS_ACCESS_KEY_ID", k == "AWS_SECRET_ACCESS_KEY",
			k == "AWS_SESSION_TOKEN":
			t.Errorf("inherited %s", kv)
		}
	}
	for _, want := range []string{"AWS_PROFILE=nixda", "AWS_CONFIG_FILE=/c", "NIXDA_RA_CERT=/k", "NIXDA_TEST_KEEP=1"} {
		if !slices.Contains(env, want) {
			t.Errorf("no %s in the environment", want)
		}
	}

	// Without AWS variables in Env (no Roles Anywhere), nix copy keeps the credentials of the environment.
	env = NixCache{Nix: "nix"}.command(context.Background(), "copy").Env
	if !slices.Contains(env, "AWS_ACCESS_KEY_ID=other-cache") {
		t.Error("the credentials of the environment are gone without AWS variables in Env")
	}
}
