package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/provider"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock               { return &clock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)} }
func drvN(i int) string              { return fmt.Sprintf("/nix/store/%032d-d%d.drv", i, i) }
func req(i int) api.AcquireRequest {
	return api.AcquireRequest{DrvPath: drvN(i), System: "x86_64-linux", Attempt: 1}
}
func reqF(i int, f ...string) api.AcquireRequest {
	r := req(i)
	r.Features = f
	return r
}

type fakeProvider struct {
	mu         sync.Mutex
	n          int
	capacity   int // -1: unlimited
	launched   []string
	terminated []string
	failWith   error
	listed     []provider.Instance
}

func (p *fakeProvider) Launch(_ context.Context, s provider.LaunchSpec) (provider.Instance, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failWith != nil {
		return provider.Instance{}, p.failWith
	}
	if p.capacity >= 0 && len(p.launched)-len(p.terminated) >= p.capacity {
		return provider.Instance{}, provider.ErrNoCapacity
	}
	p.n++
	id := fmt.Sprintf("i-%d", p.n)
	p.launched = append(p.launched, id)
	return provider.Instance{ID: id, Pool: s.Pool.Name, Address: "10.0.0." + fmt.Sprint(p.n),
		HostKey: "ssh-ed25519 AAAA" + id}, nil
}

func (p *fakeProvider) Terminate(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.terminated = append(p.terminated, id)
	return nil
}

func (p *fakeProvider) List(context.Context) ([]provider.Instance, error) { return p.listed, nil }

type fakeProber struct {
	mu   sync.Mutex
	down map[string]bool
}

func (p *fakeProber) Heartbeat(_ context.Context, inst provider.Instance) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down[inst.ID] {
		return errors.New("connection refused")
	}
	return nil
}

func (p *fakeProber) setDown(id string, down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down[id] = down
}

func testConfig() *config.Config {
	c := &config.Config{CoordinatorID: "test", SSHKeyFile: "/k", Pools: []config.Pool{{
		Name: "kvm", Provider: "fake", System: "x86_64-linux", Features: []string{"kvm", "nixos-test"},
		MaxWorkers: 2, MaxJobs: 2,
	}}}
	c.Defaults()
	return c
}

type env struct {
	d   *Daemon
	c   *clock
	p   *fakeProvider
	pr  *fakeProber
	ctx context.Context
}

func newEnv(t *testing.T, cfg *config.Config) *env {
	t.Helper()
	e := &env{c: newClock(), p: &fakeProvider{capacity: -1}, pr: &fakeProber{down: map[string]bool{}},
		ctx: context.Background()}
	e.d = New(cfg, map[string]provider.Provider{"fake": e.p}, e.pr, e.c.now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return e
}

// boot runs a tick (launches) and a boot probe (the new workers become ready).
func (e *env) boot() {
	e.d.Tick(e.ctx)
	e.d.ProbeBooting(e.ctx)
}

func (e *env) states() map[string]int {
	m := map[string]int{}
	for _, w := range e.d.Status().Workers {
		m[w.State]++
	}
	return m
}

func mustDecision(t *testing.T, got api.AcquireResponse, want api.Decision) api.AcquireResponse {
	t.Helper()
	if got.Decision != want {
		t.Fatalf("decision %s (%s), want %s", got.Decision, got.Reason, want)
	}
	return got
}

func TestScaleFromZero(t *testing.T) {
	e := newEnv(t, testConfig())
	mustDecision(t, e.d.Acquire(reqF(1, "kvm")), api.Postpone)
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v", e.p.launched)
	}
	mustDecision(t, e.d.Acquire(reqF(1, "kvm")), api.Postpone) // still booting
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 1 {
		t.Fatalf("a second launch for the same demand: %v", e.p.launched)
	}
	e.d.ProbeBooting(e.ctx)
	r := mustDecision(t, e.d.Acquire(reqF(1, "kvm")), api.Accept)
	if r.Worker.StoreURI != "ssh-ng://nixda@10.0.0.1" || r.Worker.HostKey != "ssh-ed25519 AAAAi-1" {
		t.Fatalf("worker %+v", r.Worker)
	}
	if len(e.d.Status().Queue) != 0 {
		t.Fatal("the accepted entry is still in the queue")
	}
}

func TestMaxWorkersAndSlots(t *testing.T) {
	e := newEnv(t, testConfig())
	for i := range 7 {
		e.d.Acquire(req(i))
	}
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 2 { // 7 waiting, 2 slots each, but at most 2 workers
		t.Fatalf("launched %v", e.p.launched)
	}
	e.d.ProbeBooting(e.ctx)
	accepted := 0
	for i := range 7 {
		if e.d.Acquire(req(i)).Decision == api.Accept {
			accepted++
		}
	}
	if accepted != 4 {
		t.Fatalf("accepted %d, want 4 (2 workers × 2 slots)", accepted)
	}
}

func TestGlobalLimit(t *testing.T) {
	cfg := testConfig()
	cfg.Limits.MaxWorkers = 1
	e := newEnv(t, cfg)
	for i := range 5 {
		e.d.Acquire(req(i))
	}
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v", e.p.launched)
	}
}

func TestOrderOldestFirst(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MaxJobs = 1
	cfg.Pools[0].MaxWorkers = 1
	e := newEnv(t, cfg)
	e.d.Acquire(req(1))
	e.c.add(time.Second)
	e.d.Acquire(req(2))
	e.boot()
	mustDecision(t, e.d.Acquire(req(2)), api.Postpone) // 1 is older and not stale
	mustDecision(t, e.d.Acquire(req(1)), api.Accept)
}

func TestStaleEntryDoesNotBlock(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MaxJobs = 1
	e := newEnv(t, cfg)
	e.d.Acquire(req(1))
	e.c.add(20 * time.Second) // 1 is not asked again: stale after 15 s
	e.d.Acquire(req(2))
	e.boot()
	mustDecision(t, e.d.Acquire(req(2)), api.Accept)
}

func TestDecline(t *testing.T) {
	e := newEnv(t, testConfig())
	mustDecision(t, e.d.Acquire(api.AcquireRequest{DrvPath: drvN(1), System: "aarch64-linux"}), api.Decline)
	mustDecision(t, e.d.Acquire(reqF(1, "big-parallel")), api.Decline)
}

func TestIdleTimeoutAndMinWorkers(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MinWorkers = 1
	cfg.Pools[0].MaxJobs = 1
	e := newEnv(t, cfg)
	e.boot() // minWorkers: one worker without demand
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v", e.p.launched)
	}
	r1 := mustDecision(t, e.d.Acquire(req(1)), api.Accept) // the minimum worker is ready
	mustDecision(t, e.d.Acquire(req(2)), api.Postpone)
	e.boot()
	r2 := mustDecision(t, e.d.Acquire(req(2)), api.Accept)
	e.d.Release(e.ctx, r1.LeaseID, api.Success)
	e.d.Release(e.ctx, r2.LeaseID, api.Success)
	e.c.add(11 * time.Minute)
	e.d.Tick(e.ctx) // one goes to draining and is terminated; the minimum stays
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 || e.states()["ready"] != 1 {
		t.Fatalf("terminated %v, states %v", e.p.terminated, e.states())
	}
}

func TestBusyWorkerIsNotIdle(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	for range 15 {
		e.c.add(time.Minute)
		if err := e.d.Renew(r.LeaseID); err != nil {
			t.Fatal(err)
		}
		e.d.Tick(e.ctx)
	}
	if len(e.p.terminated) != 0 {
		t.Fatalf("a busy worker was terminated")
	}
}

func TestReleaseFailureWorkerLost(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.d.Acquire(req(2))
	e.boot()
	r1 := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	r2 := mustDecision(t, e.d.Acquire(req(2)), api.Accept)
	e.pr.setDown("i-1", true)
	if v := e.d.Release(e.ctx, r1.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	// The second build on the lost worker also gets retry, without a new probe.
	if v := e.d.Release(e.ctx, r2.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 {
		t.Fatalf("terminated %v", e.p.terminated)
	}
	// The moved build gets a new worker.
	mustDecision(t, e.d.Acquire(req(1)), api.Postpone)
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	if r.Worker.StoreURI != "ssh-ng://nixda@10.0.0.2" {
		t.Fatalf("worker %+v", r.Worker)
	}
}

func TestReleaseFailureBuildFailure(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	if v := e.d.Release(e.ctx, r.LeaseID, api.Failure); v.Verdict != api.Final {
		t.Fatalf("verdict %+v", v)
	}
	if e.states()["ready"] != 1 {
		t.Fatalf("states %v", e.states())
	}
}

func TestDrainingWorkerGivesRetry(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	if err := e.d.WorkerAction(r.Worker.ID, "drain"); err != nil {
		t.Fatal(err)
	}
	mustDecision(t, e.d.Acquire(req(2)), api.Postpone) // no new builds on a draining worker
	if v := e.d.Release(e.ctx, r.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 {
		t.Fatalf("terminated %v", e.p.terminated)
	}
}

func TestLeaseExpires(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MaxJobs = 1
	cfg.Pools[0].MaxWorkers = 1
	e := newEnv(t, cfg)
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	mustDecision(t, e.d.Acquire(req(2)), api.Postpone)
	e.c.add(3 * time.Minute) // no renewal
	e.d.Tick(e.ctx)
	mustDecision(t, e.d.Acquire(req(2)), api.Accept)
	if err := e.d.Renew(r.LeaseID); !errors.Is(err, ErrUnknownLease) {
		t.Fatalf("renew of an expired lease: %v", err)
	}
}

func TestBootTimeout(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.d.Tick(e.ctx)
	e.pr.setDown("i-1", true)
	e.d.ProbeBooting(e.ctx)
	e.c.add(6 * time.Minute)
	e.d.Acquire(req(1)) // the build still waits
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 || len(e.p.launched) != 2 {
		t.Fatalf("launched %v terminated %v", e.p.launched, e.p.terminated)
	}
}

func TestMonitorMarksLost(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	e.pr.setDown("i-1", true)
	e.d.Monitor(e.ctx)
	e.d.Monitor(e.ctx)
	if e.states()["ready"] != 1 {
		t.Fatalf("lost too early: %v", e.states())
	}
	e.d.Monitor(e.ctx)
	if e.states()["lost"] != 1 {
		t.Fatalf("states %v", e.states())
	}
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 {
		t.Fatalf("terminated %v", e.p.terminated)
	}
}

func TestLaunchFailureBackoff(t *testing.T) {
	e := newEnv(t, testConfig())
	e.p.failWith = errors.New("api error")
	e.d.Acquire(req(1))
	e.d.Tick(e.ctx)
	e.d.Tick(e.ctx) // in the back-off: no second call
	if e.p.n != 0 {
		t.Fatal("launched despite the error")
	}
	e.p.failWith = nil
	e.c.add(6 * time.Second)
	e.d.Acquire(req(1))
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v", e.p.launched)
	}
}

func TestOperatorTerminate(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	if err := e.d.WorkerAction(r.Worker.ID, "terminate"); err != nil {
		t.Fatal(err)
	}
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 {
		t.Fatalf("terminated %v", e.p.terminated)
	}
	if v := e.d.Release(e.ctx, r.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	if err := e.d.WorkerAction("w-nothing", "drain"); err == nil {
		t.Fatal("no error for an unknown worker")
	}
}

func TestAdopt(t *testing.T) {
	e := newEnv(t, testConfig())
	e.p.listed = []provider.Instance{{ID: "i-old", Pool: "kvm", Address: "10.0.9.9", HostKey: "k"},
		{ID: "i-foreign", Pool: "removed-pool"}}
	e.d.Adopt(e.ctx)
	e.d.ProbeBooting(e.ctx)
	if e.states()["ready"] != 1 || len(e.p.terminated) != 1 || e.p.terminated[0] != "i-foreign" {
		t.Fatalf("states %v terminated %v", e.states(), e.p.terminated)
	}
}

func TestMaxLifetime(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	e.c.add(13 * time.Hour)
	_ = e.d.Renew(r.LeaseID)
	e.d.Tick(e.ctx)
	if e.states()["draining"] != 1 {
		t.Fatalf("states %v", e.states())
	}
	e.d.Release(e.ctx, r.LeaseID, api.Success)
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 {
		t.Fatalf("terminated %v", e.p.terminated)
	}
}

func TestAPIOverSocket(t *testing.T) {
	cfg := testConfig()
	cfg.Socket = filepath.Join(t.TempDir(), "nixda.sock")
	e := newEnv(t, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.d.Serve(ctx) }()
	c := api.NewClient(cfg.Socket)
	var r api.AcquireResponse
	var err error
	for range 100 {
		if r, err = c.Acquire(ctx, req(1)); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || r.Decision != api.Postpone {
		t.Fatalf("acquire: %+v %v", r, err)
	}
	e.boot()
	r, err = c.Acquire(ctx, req(1))
	if err != nil || r.Decision != api.Accept {
		t.Fatalf("acquire: %+v %v", r, err)
	}
	if err := c.Renew(ctx, r.LeaseID); err != nil {
		t.Fatal(err)
	}
	if err := c.Renew(ctx, "l-unknown"); err == nil {
		t.Fatal("renew of an unknown lease")
	}
	if rel, err := c.Release(ctx, r.LeaseID, api.Success); err != nil || rel.Verdict != "" {
		t.Fatalf("release: %+v %v", rel, err)
	}
	st, err := c.Status(ctx)
	if err != nil || len(st.Workers) != 1 || st.Pools[0].FreeSlots != 2 {
		t.Fatalf("status: %+v %v", st, err)
	}
	if err := c.WorkerAction(ctx, st.Workers[0].ID, "explode"); err == nil {
		t.Fatal("unknown action accepted")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestLostWorkerLeases(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	e.pr.setDown("i-1", true)
	for range 3 {
		e.d.Monitor(e.ctx)
	}
	if err := e.d.Renew(r.LeaseID); !errors.Is(err, ErrWorkerLost) {
		t.Fatalf("renew: %v", err)
	}
	e.d.Tick(e.ctx) // terminated; the lease stays, still lost
	if err := e.d.Renew(r.LeaseID); !errors.Is(err, ErrWorkerLost) {
		t.Fatalf("renew after the termination: %v", err)
	}
	if v := e.d.Release(e.ctx, r.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	if err := e.d.Renew(r.LeaseID); !errors.Is(err, ErrUnknownLease) {
		t.Fatalf("renew after the release: %v", err)
	}
}

func TestRenewLostOverSocket(t *testing.T) {
	cfg := testConfig()
	cfg.Socket = filepath.Join(t.TempDir(), "nixda.sock")
	e := newEnv(t, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = e.d.Serve(ctx) }()
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	if err := e.d.WorkerAction(r.Worker.ID, "terminate"); err != nil {
		t.Fatal(err)
	}
	c := api.NewClient(cfg.Socket)
	var err error
	for range 100 {
		if err = c.Renew(ctx, r.LeaseID); !isDial(err) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !errors.Is(err, api.ErrWorkerLost) {
		t.Fatalf("renew: %v", err)
	}
	if err := c.Renew(ctx, "l-unknown"); err == nil || errors.Is(err, api.ErrWorkerLost) {
		t.Fatalf("renew of an unknown lease: %v", err)
	}
}

func isDial(err error) bool {
	var he *api.HTTPError
	return err != nil && !errors.As(err, &he)
}
